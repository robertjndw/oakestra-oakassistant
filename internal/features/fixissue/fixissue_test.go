package fixissue

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

var repoA = forge.Repo{Owner: "oak", Name: "app"}

const (
	bot    = "oak-bot[bot]"
	handle = "oak-helper"
	base   = forgetest.DefaultHeadSHA
)

// env is one repository with the feature, a fake forge and a database.
type env struct {
	t    *testing.T
	f    *Feature
	fake *forgetest.Fake
	repo forge.Repository
	opts json.RawMessage
	jobs int
}

func setup(t *testing.T) *env {
	t.Helper()
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, q := range []string{
		`INSERT INTO connections (id, name, kind, base_url, created_at, updated_at) VALUES ('c1', 'c', 'fake', 'x', 0, 0)`,
		`INSERT INTO repositories (id, connection_id, owner, name, created_at, updated_at) VALUES ('r1', 'c1', 'oak', 'app', 0, 0)`,
	} {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	fake := forgetest.New(bot)
	fake.AddRepo(repoA)
	fake.SetHandle(handle)
	fake.SetPermission(repoA, "maint", forge.PermissionWrite)
	fake.SetPermission(repoA, "other", forge.PermissionWrite)
	fake.SetPermission(repoA, "reader", forge.PermissionRead)
	fake.SetLabels(repoA, forge.Label{Name: "Bot"})
	f := New(db)
	f.Now = fake.Now
	return &env{t: t, f: f, fake: fake, repo: forge.Repository{ID: "r1", ConnectionID: "c1", Repo: repoA}, opts: json.RawMessage(`{}`)}
}

func (e *env) job(phase string, s forge.Subject, mode features.Mode) features.Job {
	e.jobs++
	return features.Job{ID: fmt.Sprintf("j%d", e.jobs), Feature: features.FixIssue, Mode: mode, Options: e.opts, Subject: s, Phase: phase}
}

func (e *env) run(issue int) run {
	e.t.Helper()
	r, ok, err := e.f.get(e.t.Context(), e.repo.ID, issue)
	if err != nil || !ok {
		e.t.Fatalf("run of #%d: found %v, %v", issue, ok, err)
	}
	return r
}

func (e *env) planComment(issue int) forge.Comment {
	e.t.Helper()
	for _, c := range e.fake.Comments(repoA, forge.IssueSubject(issue)) {
		if c.Author.Login == bot && forge.HasMarker(c.Body, Marker) {
			return c
		}
	}
	e.t.Fatalf("no plan comment on #%d", issue)
	return forge.Comment{}
}

const planResult = `{"phase":"plan","plan":{"summary":"Stop the retry loop when the token has expired instead of retrying forever.",` +
	`"steps":[{"path":"internal/auth/retry.go","change":"check expiry before each attempt"},` +
	`{"path":"internal/auth/retry_test.go","change":"cover the expired token case"}],` +
	`"questions":["should an expired token count as a failed attempt in metrics?"]}}`

// plan runs a plan job on issue through Prepare and Publish.
func (e *env) plan(issue int, mode features.Mode, ev forge.Event) features.Preview {
	e.t.Helper()
	j := e.job(features.PhasePlan, forge.IssueSubject(issue), mode)
	j.Event = ev
	if _, err := e.f.Prepare(e.t.Context(), e.fake, e.repo, j); err != nil {
		e.t.Fatalf("Prepare plan: %v", err)
	}
	p, err := e.f.Publish(e.t.Context(), e.fake, e.repo, j, json.RawMessage(planResult), false)
	if err != nil {
		e.t.Fatalf("Publish plan: %v", err)
	}
	return p
}

// approved plans issue and has maint approve it by command.
func (e *env) approved(issue int) {
	e.t.Helper()
	e.plan(issue, features.ModeApply, forge.Event{})
	ts := e.command(forge.IssueSubject(issue), "maint", "/oak approve", features.ModeApply)
	if len(ts) != 1 || ts[0].Phase != features.PhaseImplement {
		e.t.Fatalf("approve triggers = %+v", ts)
	}
}

const changeResult = `{"phase":"implement","change":{"title":"fix: stop retrying once the token has expired.",` +
	`"summary":"Retry now stops once the token has expired; before, it looped until the job timed out.",` +
	`"bullets":["check expiry before each attempt","test for the expired token case"],` +
	`"tests":{"status":"passed","command":"make test"}}}`

func changes(paths ...string) *jobapi.ChangeSet {
	cs := &jobapi.ChangeSet{BaseSHA: base}
	for _, p := range paths {
		cs.Files = append(cs.Files, jobapi.FileChange{Path: p, Mode: jobapi.ModeFile, Content: []byte("package x\n")})
	}
	return cs
}

// implementJob prepares an implement job on issue and returns it ready to
// publish.
func (e *env) implementJob(issue int, cs *jobapi.ChangeSet) features.Job {
	e.t.Helper()
	j := e.job(features.PhaseImplement, forge.IssueSubject(issue), features.ModeApply)
	if _, err := e.f.Prepare(e.t.Context(), e.fake, e.repo, j); err != nil {
		e.t.Fatalf("Prepare implement: %v", err)
	}
	j.Changes = cs
	j.Runner = features.RunnerReport{RunTool: true, RunCalls: 2}
	return j
}

// opened takes issue all the way to an open pull request and returns it.
func (e *env) opened(issue int) forge.PullRequest {
	e.t.Helper()
	e.approved(issue)
	j := e.implementJob(issue, changes("internal/auth/retry.go"))
	if _, err := e.f.Publish(e.t.Context(), e.fake, e.repo, j, json.RawMessage(changeResult), false); err != nil {
		e.t.Fatalf("Publish implement: %v", err)
	}
	pulls := e.fake.OpenedPulls(repoA)
	if len(pulls) != 1 {
		e.t.Fatalf("opened pulls = %d", len(pulls))
	}
	return pulls[0]
}

// command posts body as author on s and hands the event to Triggers.
func (e *env) command(s forge.Subject, author, body string, mode features.Mode) []features.Trigger {
	e.t.Helper()
	c := e.fake.AddComment(repoA, s, author, body)
	ts, err := e.f.Triggers(e.t.Context(), e.fake, e.repo, e.commentEvent(c), mode, e.opts)
	if err != nil {
		e.t.Fatalf("Triggers(%q): %v", body, err)
	}
	return ts
}

func (e *env) commentEvent(c forge.Comment) forge.Event {
	return forge.Event{Kind: forge.EventCommentCreated, Repo: repoA, Subject: c.Subject, Comment: &c, At: c.CreatedAt}
}

// reacted reports whether the bot reacted with re on the newest comment of s.
func (e *env) reacted(s forge.Subject, re forge.Reaction) bool {
	cs := e.fake.Comments(repoA, s)
	last := cs[len(cs)-1]
	return slices.ContainsFunc(e.fake.Reactions(repoA), func(r forgetest.Reaction) bool {
		return r.Target.CommentID == last.ID && r.Reaction == re
	})
}

func (e *env) watch(mode features.Mode) []features.Trigger {
	e.t.Helper()
	ts, err := e.f.Watch(e.t.Context(), e.fake, e.repo, mode, e.opts)
	if err != nil {
		e.t.Fatalf("Watch: %v", err)
	}
	return ts
}

func TestValidateOptions(t *testing.T) {
	long := strings.Repeat("x", MaxInstructions+1)
	tests := []struct {
		name, opts, wantErr string
	}{
		{"empty", `{}`, ""},
		{"defaults", DefaultOptions, ""},
		{"everything set", `{"require_approval":false,"approvers":["alice","@bob","dependabot[bot]"],"draft":false,"request_review":false,
			"pr_labels":["bot"],"branch_prefix":"bot-","max_changed_files":100,"max_feedback_rounds":0,"protected_paths":[".github/","go.mod","deploy"],
			"plan_expiry_days":90,"instructions":"Keep it small."}`, ""},
		{"no protected paths", `{"protected_paths":[]}`, ""},
		{"unknown key", `{"aprovers":[]}`, "unknown field"},
		{"wrong type", `{"draft":"yes"}`, "draft must be a boolean"},
		{"approver with a space", `{"approvers":["alice smith"]}`, "approvers must be logins"},
		{"too many approvers", `{"approvers":[` + strings.TrimSuffix(strings.Repeat(`"a",`, MaxApprovers+1), ",") + `]}`, "at most 50 logins"},
		{"blank label", `{"pr_labels":[" "]}`, "pr_labels must be label names"},
		{"prefix with a space", `{"branch_prefix":"my bot/"}`, "branch_prefix must make a valid branch name"},
		{"prefix with dots", `{"branch_prefix":"../"}`, "branch_prefix must make a valid branch name"},
		{"prefix too long", `{"branch_prefix":"` + strings.Repeat("a", MaxBranchPrefixLen+1) + `"}`, "at most 50 characters"},
		{"no files", `{"max_changed_files":0}`, "max_changed_files must be between 1 and 100"},
		{"too many files", `{"max_changed_files":101}`, "max_changed_files must be between 1 and 100"},
		{"too many rounds", `{"max_feedback_rounds":21}`, "max_feedback_rounds must be between 0 and 20"},
		{"expiry zero", `{"plan_expiry_days":0}`, "plan_expiry_days must be between 1 and 90"},
		{"absolute path", `{"protected_paths":["/etc"]}`, "protected_paths must be paths relative"},
		{"path climbing out", `{"protected_paths":["a/../b"]}`, "protected_paths must be paths relative"},
		{"long instructions", `{"instructions":"` + long + `"}`, "instructions may be at most 4000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := New(nil).ValidateOptions(json.RawMessage(tt.opts))
			if tt.wantErr == "" && err != nil {
				t.Fatalf("ValidateOptions = %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("ValidateOptions = %v, want %q", err, tt.wantErr)
			}
		})
	}
	if err := New(nil).ValidateOptions(json.RawMessage(DefaultOptions)); err != nil {
		t.Fatal(err)
	}
	// Stored options out of range must not stop the feature.
	o := features.ParseOptions[Options](json.RawMessage(`{"max_changed_files":9999,"branch_prefix":"a b","plan_expiry_days":-1}`))
	if o.maxChangedFiles() != DefaultMaxChangedFiles || o.branchPrefix() != DefaultBranchPrefix || o.planExpiry() != 14*24*time.Hour {
		t.Errorf("out of range options = %d %q %v", o.maxChangedFiles(), o.branchPrefix(), o.planExpiry())
	}
	var def Options
	if err := json.Unmarshal([]byte(DefaultOptions), &def); err != nil {
		t.Fatal(err)
	}
	if !def.requireApproval() || !def.draft() || !def.requestReview() || def.maxFeedbackRounds() != 5 ||
		!slices.Equal(def.protectedPaths(), []string{".github/"}) || !slices.Equal(Options{}.protectedPaths(), []string{".github/"}) {
		t.Errorf("defaults = %+v", def)
	}
}

func TestPlanComment(t *testing.T) {
	const want = "<!-- oakassistant:fix_issue -->\n**OakAssistant plan**\n\n" +
		"Stop the retry loop when the token has expired instead of retrying forever.\n\n" +
		"1. `internal/auth/retry.go`: check expiry before each attempt\n" +
		"2. `internal/auth/retry_test.go`: cover the expired token case\n\n" +
		"**Open question:** should an expired token count as a failed attempt in metrics?\n\n"
	tests := []struct {
		name   string
		mode   features.Mode
		opts   string
		caps   func(*forge.Capabilities)
		footer string
	}{
		{"apply with approval", features.ModeApply, `{}`, nil,
			"\U0001F44D to start · `/oak fix <change>` to revise · `/oak stop` to cancel\n"},
		{"apply without reaction users", features.ModeApply, `{}`, func(c *forge.Capabilities) { c.ReactionUsers = false },
			"`/oak approve` to start · `/oak fix <change>` to revise · `/oak stop` to cancel\n"},
		{"apply without approval", features.ModeApply, `{"require_approval":false}`, nil,
			"Starting on this without waiting for approval · `/oak stop` to cancel\n"},
		{"suggest", features.ModeSuggest, `{}`, nil,
			"This is a plan only: set Fix issue to apply for this repository and OakAssistant can build it · `/oak fix <change>` to revise\n"},
		{"apply on a forge without commits", features.ModeApply, `{}`, func(c *forge.Capabilities) { c.Commits = false },
			"This is a plan only: set Fix issue to apply for this repository and OakAssistant can build it · `/oak fix <change>` to revise\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := setup(t)
			e.opts = json.RawMessage(tt.opts)
			if tt.caps != nil {
				c := e.fake.Capabilities()
				tt.caps(&c)
				e.fake.SetCapabilities(c)
			}
			is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
			p := e.plan(is.Number, tt.mode, forge.Event{})
			if got := e.planComment(is.Number).Body; got != want+tt.footer {
				t.Errorf("comment =\n%s\nwant\n%s", got, want+tt.footer)
			}
			if p.Kind != "plan" || !p.Posted || p.URL == "" {
				t.Errorf("preview = %+v", p)
			}
			r := e.run(is.Number)
			if r.state != stateAwaiting || r.planRevision != 1 || r.planCommentID == 0 || r.planPostedAt == 0 {
				t.Errorf("run = %+v", r)
			}
		})
	}
}

func TestPlanCommentIsSafe(t *testing.T) {
	p := featurekit.FixPlan{Summary: "Ping @alice\nand <!-- oakassistant:pr_review --> now",
		Steps:     []featurekit.FixStep{{Path: "./a`b.go", Change: "tell @team/all\n\n# heading"}},
		Questions: []string{"one?", "two?"}}
	got := planComment(p, "last")
	for _, bad := range []string{"@alice", "@team", "<!--", "\n# heading"} {
		if strings.Contains(got, bad) {
			t.Errorf("comment holds %q:\n%s", bad, got)
		}
	}
	if !strings.Contains(got, "**Open questions:**\n- one?\n- two?\n") || !strings.HasSuffix(got, "\nlast\n") {
		t.Errorf("comment =\n%s", got)
	}
}

func TestCannotPlan(t *testing.T) {
	e := setup(t)
	is := e.fake.AddIssue(repoA, "alice", "It is broken", "")
	j := e.job(features.PhasePlan, forge.IssueSubject(is.Number), features.ModeApply)
	if _, err := e.f.Prepare(t.Context(), e.fake, e.repo, j); err != nil {
		t.Fatal(err)
	}
	res := `{"phase":"plan","plan":{"summary":"","steps":[],"cannot_plan":"The issue does not say which command fails."}}`
	if _, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(res), false); err != nil {
		t.Fatal(err)
	}
	want := "<!-- oakassistant:fix_issue -->\n**OakAssistant could not plan a fix:** The issue does not say which command fails.\n\n" +
		"Add what is missing to the issue, then `/oak fix` to try again.\n"
	if got := e.planComment(is.Number).Body; got != want {
		t.Errorf("comment =\n%s", got)
	}
	if r := e.run(is.Number); r.state != stateStopped {
		t.Errorf("state = %s", r.state)
	}
	// Nothing to approve.
	if ts := e.command(forge.IssueSubject(is.Number), "maint", "/oak approve", features.ModeApply); len(ts) != 0 {
		t.Errorf("approve after cannot_plan = %+v", ts)
	}

	for _, bad := range []string{
		`{"phase":"plan","plan":{"summary":"","steps":[]}}`,
		`{"phase":"plan"}`,
		`{"phase":"implement","change":{"title":"t","summary":"s","bullets":[],"tests":{"status":"not_run"}}}`,
		`{"phase":"plan","plan":{"summary":"s","steps":[]},"extra":1}`,
	} {
		_, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(bad), true)
		if _, ok := errors.AsType[*features.PermanentError](err); !ok {
			t.Errorf("Publish(%s) = %v, want a permanent error", bad, err)
		}
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	e := setup(t)
	is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	j := e.job(features.PhasePlan, forge.IssueSubject(is.Number), features.ModeApply)
	j.DryRun = true
	if _, err := e.f.Prepare(t.Context(), e.fake, e.repo, j); err != nil {
		t.Fatal(err)
	}
	p, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(planResult), true)
	if err != nil || p.Posted || !strings.Contains(p.Body, "1. `internal/auth/retry.go`") {
		t.Fatalf("preview = %+v, %v", p, err)
	}
	if _, ok, _ := e.f.get(t.Context(), e.repo.ID, is.Number); ok || e.fake.Calls("UpsertComment") != 0 {
		t.Error("a dry run wrote a run or a comment")
	}
}

func TestAssignment(t *testing.T) {
	e := setup(t)
	is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	assigned := func() []features.Trigger {
		t.Helper()
		cur := e.fake.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Assignees = []string{handle} })
		ev := forge.Event{Kind: forge.EventIssueAssigned, Repo: repoA, Subject: forge.IssueSubject(is.Number), Issue: &cur, At: cur.UpdatedAt}
		ts, err := e.f.Triggers(t.Context(), e.fake, e.repo, ev, features.ModeSuggest, e.opts)
		if err != nil {
			t.Fatal(err)
		}
		return ts
	}
	ts := assigned()
	if len(ts) != 1 {
		t.Fatalf("triggers = %+v", ts)
	}
	// The event does not say who assigned, so the job stays under the caps
	// for automatic jobs, but assigning again may rerun a failed plan.
	if tr := ts[0]; tr.Manual || !tr.Rerun || tr.Phase != features.PhasePlan || !strings.HasPrefix(tr.Key, "issue_assigned:") ||
		tr.Subject != forge.IssueSubject(is.Number) || tr.Title != is.Title {
		t.Errorf("trigger = %+v", tr)
	}
	e.plan(is.Number, features.ModeApply, forge.Event{})
	if ts := assigned(); len(ts) != 0 {
		t.Errorf("assignment while a plan waits = %+v", ts)
	}

	closed := e.fake.AddIssue(repoA, "alice", "Closed", "")
	closed = e.fake.UpdateIssue(repoA, closed.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
	ev := forge.Event{Kind: forge.EventIssueAssigned, Repo: repoA, Subject: forge.IssueSubject(closed.Number), Issue: &closed}
	if ts, err := e.f.Triggers(t.Context(), e.fake, e.repo, ev, features.ModeApply, e.opts); err != nil || len(ts) != 0 {
		t.Errorf("assignment of a closed issue = %+v, %v", ts, err)
	}

	// Closing the issue ends a plan that waits.
	cur := e.fake.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
	ev = forge.Event{Kind: forge.EventIssueClosed, Repo: repoA, Subject: forge.IssueSubject(is.Number), Issue: &cur}
	if _, err := e.f.Triggers(t.Context(), e.fake, e.repo, ev, features.ModeApply, e.opts); err != nil {
		t.Fatal(err)
	}
	if r := e.run(is.Number); r.state != stateStopped {
		t.Errorf("state after close = %s", r.state)
	}
}

// A queued assignment gets a thumbs-up on the issue. Commands react in
// onCommand, so a queued command must not react a second time.
func TestAssignmentAcknowledged(t *testing.T) {
	e := setup(t)
	is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	subject := forge.IssueSubject(is.Number)
	e.f.TriggerQueued(t.Context(), e.fake, e.repo, forge.Event{Kind: forge.EventCommentCreated, Repo: repoA, Subject: subject}, features.Trigger{})
	if rs := e.fake.Reactions(repoA); len(rs) != 0 {
		t.Fatalf("a queued command reacted again: %+v", rs)
	}
	e.f.TriggerQueued(t.Context(), e.fake, e.repo, forge.Event{Kind: forge.EventIssueAssigned, Repo: repoA, Subject: subject, Issue: &is}, features.Trigger{})
	rs := e.fake.Reactions(repoA)
	if len(rs) != 1 || rs[0].Target != (forge.ReactionTarget{Subject: subject}) || rs[0].Reaction != forge.ReactionThumbsUp {
		t.Errorf("reactions = %+v, want one thumbs-up on the issue", rs)
	}
}

func TestFixCommand(t *testing.T) {
	tests := []struct {
		name, author, body, opts string
		before                   func(e *env, issue int)
		want                     bool
		reaction                 forge.Reaction
	}{
		{"writer", "maint", "/oak fix", `{}`, nil, true, forge.ReactionEyes},
		{"handle mention", "maint", "@" + handle + " fix", `{}`, nil, true, forge.ReactionEyes},
		{"reader", "reader", "/oak fix", `{}`, nil, false, ""},
		{"bot", bot, "/oak fix", `{}`, nil, false, ""},
		{"another command", "maint", "/oak triage", `{}`, nil, false, ""},
		{"on the approvers list", "maint", "/oak fix", `{"approvers":["Maint"]}`, nil, true, forge.ReactionEyes},
		{"writer not on the list", "other", "/oak fix", `{"approvers":["maint"]}`, nil, false, ""},
		{"listed without write access", "reader", "/oak fix", `{"approvers":["reader"]}`, nil, false, ""},
		{"waiting plan is revised", "maint", "/oak fix use a context instead", `{}`,
			func(e *env, n int) { e.plan(n, features.ModeApply, forge.Event{}) }, true, forge.ReactionEyes},
		{"while implementing", "maint", "/oak fix", `{}`, func(e *env, n int) { e.approved(n) }, false, forge.ReactionConfused},
		{"with a pull request open", "maint", "/oak fix", `{}`, func(e *env, n int) { e.opened(n) }, false, forge.ReactionConfused},
		{"closed issue", "maint", "/oak fix", `{}`, func(e *env, n int) {
			e.fake.UpdateIssue(repoA, n, func(i *forge.Issue) { i.State = forge.StateClosed })
		}, false, forge.ReactionConfused},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := setup(t)
			e.opts = json.RawMessage(tt.opts)
			is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
			if tt.before != nil {
				e.opts = json.RawMessage(`{}`)
				tt.before(e, is.Number)
				e.opts = json.RawMessage(tt.opts)
			}
			s := forge.IssueSubject(is.Number)
			ts := e.command(s, tt.author, tt.body, features.ModeApply)
			if (len(ts) == 1) != tt.want {
				t.Fatalf("triggers = %+v, want one %v", ts, tt.want)
			}
			if tt.want {
				tr := ts[0]
				if !tr.Manual || tr.Phase != features.PhasePlan || !strings.HasPrefix(tr.Key, "comment_created:") || tr.Author != tt.author || tr.Subject != s {
					t.Errorf("trigger = %+v", tr)
				}
			}
			for _, re := range []forge.Reaction{forge.ReactionEyes, forge.ReactionConfused} {
				if got := e.reacted(s, re); got != (re == tt.reaction) {
					t.Errorf("reaction %s = %v, want %q", re, got, tt.reaction)
				}
			}
		})
	}
}

func TestRevision(t *testing.T) {
	e := setup(t)
	is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	e.plan(is.Number, features.ModeApply, forge.Event{})
	first := e.planComment(is.Number)
	// Approval of the first text, given before the revision.
	e.fake.React(repoA, first.ID, "maint", forge.ReactionThumbsUp)

	c := e.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maint", "Thanks.\n/oak fix use a context instead\nand keep the old signature")
	ev := e.commentEvent(c)
	j := e.job(features.PhasePlan, forge.IssueSubject(is.Number), features.ModeApply)
	j.Event = ev
	prep, err := e.f.Prepare(t.Context(), e.fake, e.repo, j)
	if err != nil {
		t.Fatal(err)
	}
	var in featurekit.FixInputs
	if err := json.Unmarshal(prep.Inputs, &in); err != nil {
		t.Fatal(err)
	}
	if in.Note != "use a context instead\nand keep the old signature" || in.NoteAuthor != "maint" || in.Previous == nil ||
		len(in.Previous.Plan.Steps) != 2 || in.MaxChangedFiles != 20 || !slices.Equal(in.ProtectedPaths, []string{".github/"}) {
		t.Errorf("inputs = %+v", in)
	}
	if prep.ToolSet != jobapi.ToolSetReadOnly || prep.Refs.HeadSHA != base || prep.Subject.Number != is.Number {
		t.Errorf("prepared = %+v", prep)
	}
	// While the plan is rewritten nothing can be approved.
	if r := e.run(is.Number); r.state != statePlanning {
		t.Errorf("state while revising = %s", r.state)
	}
	if ts := e.watch(features.ModeApply); len(ts) != 0 {
		t.Errorf("watch while revising = %+v", ts)
	}
	if _, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(planResult), false); err != nil {
		t.Fatal(err)
	}
	// A retried publish of the same job is the same revision.
	if _, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(planResult), false); err != nil {
		t.Fatal(err)
	}
	r := e.run(is.Number)
	if r.planRevision != 2 || r.state != stateAwaiting || r.planCommentID != first.ID {
		t.Errorf("run after revision = %+v", r)
	}
	if n := len(e.fake.Comments(repoA, forge.IssueSubject(is.Number))); n != 2 {
		t.Errorf("comments on the issue = %d, want the plan and the command", n)
	}
	// The thumbs-up is older than the revised text.
	if ts := e.watch(features.ModeApply); len(ts) != 0 {
		t.Fatalf("an old thumbs-up approved the revised plan: %+v", ts)
	}
	e.fake.React(repoA, first.ID, "maint", forge.ReactionThumbsUp)
	ts := e.watch(features.ModeApply)
	if len(ts) != 1 || ts[0].Key != "implement:2" {
		t.Fatalf("watch after a new thumbs-up = %+v", ts)
	}
}

func TestApproveCommand(t *testing.T) {
	tests := []struct {
		name, author string
		mode         features.Mode
		before       func(e *env, issue int)
		want         bool
		reaction     forge.Reaction
	}{
		{"approver", "maint", features.ModeApply, nil, true, forge.ReactionEyes},
		{"reader", "reader", features.ModeApply, nil, false, ""},
		{"suggest mode", "maint", features.ModeSuggest, nil, false, forge.ReactionConfused},
		{"again while implementing", "maint", features.ModeApply, func(e *env, n int) { e.command(forge.IssueSubject(n), "other", "/oak approve", features.ModeApply) },
			true, forge.ReactionEyes},
		{"stopped", "maint", features.ModeApply, func(e *env, n int) { e.command(forge.IssueSubject(n), "other", "/oak stop", features.ModeApply) },
			false, forge.ReactionConfused},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := setup(t)
			is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
			e.plan(is.Number, features.ModeApply, forge.Event{})
			if tt.before != nil {
				tt.before(e, is.Number)
			}
			s := forge.IssueSubject(is.Number)
			ts := e.command(s, tt.author, "/oak approve", tt.mode)
			if (len(ts) == 1) != tt.want {
				t.Fatalf("triggers = %+v", ts)
			}
			if tt.want {
				tr := ts[0]
				if !tr.Manual || tr.Phase != features.PhaseImplement || tr.Key != "implement:1" || tr.Author != tt.author || tr.Subject != s {
					t.Errorf("trigger = %+v", tr)
				}
				if r := e.run(is.Number); r.state != stateImplement || r.approvedBy == "" {
					t.Errorf("run = %+v", r)
				}
			}
			for _, re := range []forge.Reaction{forge.ReactionEyes, forge.ReactionConfused} {
				if got := e.reacted(s, re); got != (re == tt.reaction) {
					t.Errorf("reaction %s = %v, want %q", re, got, tt.reaction)
				}
			}
		})
	}
	t.Run("no run", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		if ts := e.command(forge.IssueSubject(is.Number), "maint", "/oak approve", features.ModeApply); len(ts) != 0 {
			t.Errorf("triggers = %+v", ts)
		}
	})
}

func TestStopCommand(t *testing.T) {
	e := setup(t)
	is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	e.fake.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Assignees = []string{"alice", handle, bot} })
	s := forge.IssueSubject(is.Number)
	if ts := e.command(s, "maint", "/oak stop", features.ModeApply); len(ts) != 0 || !e.reacted(s, forge.ReactionConfused) {
		t.Errorf("stop without a run: %+v", ts)
	}
	e.plan(is.Number, features.ModeApply, forge.Event{})
	if ts := e.command(s, "reader", "/oak stop", features.ModeApply); len(ts) != 0 || e.run(is.Number).state != stateAwaiting {
		t.Error("a reader stopped the run")
	}
	if ts := e.command(s, "maint", "/oak stop", features.ModeApply); len(ts) != 0 {
		t.Errorf("stop made jobs: %+v", ts)
	}
	if !e.reacted(s, forge.ReactionThumbsUp) {
		t.Error("no thumbs-up on the stop command")
	}
	if r := e.run(is.Number); r.state != stateStopped {
		t.Errorf("state = %s", r.state)
	}
	if body := e.planComment(is.Number).Body; !strings.HasSuffix(body, "\nStopped by `maint`. `/oak fix` starts over.\n") ||
		!strings.Contains(body, "1. `internal/auth/retry.go`") || strings.Contains(body, "to start") {
		t.Errorf("comment =\n%s", body)
	}
	got, err := e.fake.GetIssue(t.Context(), repoA, is.Number)
	if err != nil || !slices.Equal(got.Assignees, []string{"alice"}) {
		t.Errorf("assignees = %v, %v", got.Assignees, err)
	}
	// A thumbs-up on a stopped plan starts nothing.
	e.fake.React(repoA, e.planComment(is.Number).ID, "maint", forge.ReactionThumbsUp)
	if ts := e.watch(features.ModeApply); len(ts) != 0 {
		t.Errorf("watch after stop = %+v", ts)
	}
	// A new request starts over in the same row and keeps counting.
	if ts := e.command(s, "maint", "/oak fix", features.ModeApply); len(ts) != 1 {
		t.Fatalf("fix after stop = %+v", ts)
	}
	e.plan(is.Number, features.ModeApply, forge.Event{})
	if r := e.run(is.Number); r.state != stateAwaiting || r.planRevision != 2 {
		t.Errorf("run after restart = %+v", r)
	}
}

func TestStopWithPullRequest(t *testing.T) {
	e := setup(t)
	is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	pull := e.opened(is.Number)
	ps := forge.PullSubject(pull.Number)
	if ts := e.command(ps, "maint", "/oak stop", features.ModeApply); len(ts) != 0 || !e.reacted(ps, forge.ReactionThumbsUp) {
		t.Errorf("stop on the pull request: %+v", ts)
	}
	if r := e.run(is.Number); r.state != stateStopped {
		t.Errorf("state = %s", r.state)
	}
	want := fmt.Sprintf("\nStopped by `maint`. #%d stays open for people to finish.\n", pull.Number)
	if body := e.planComment(is.Number).Body; !strings.HasSuffix(body, want) {
		t.Errorf("comment =\n%s", body)
	}
	if p, _ := e.fake.GetPull(t.Context(), repoA, pull.Number); p.State != forge.StateOpen {
		t.Error("the pull request was closed")
	}
	// The stopped run no longer answers its reviewers.
	e.fake.AddFeedback(repoA, pull.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "rename", Path: "a.go", Line: 1})
	if ts := e.watch(features.ModeApply); len(ts) != 0 {
		t.Errorf("watch after stop = %+v", ts)
	}
}

func TestWatchApproval(t *testing.T) {
	tests := []struct {
		name   string
		opts   string
		mode   features.Mode
		react  func(e *env, id int64)
		want   bool
		manual bool
		author string
	}{
		{"approver", `{}`, features.ModeApply, func(e *env, id int64) { e.fake.React(repoA, id, "maint", forge.ReactionThumbsUp) }, true, true, "maint"},
		{"reader", `{}`, features.ModeApply, func(e *env, id int64) { e.fake.React(repoA, id, "reader", forge.ReactionThumbsUp) }, false, false, ""},
		{"stranger", `{}`, features.ModeApply, func(e *env, id int64) { e.fake.React(repoA, id, "nobody", forge.ReactionThumbsUp) }, false, false, ""},
		{"another reaction", `{}`, features.ModeApply, func(e *env, id int64) { e.fake.React(repoA, id, "maint", forge.ReactionRocket) }, false, false, ""},
		{"writer not on the list", `{"approvers":["maint"]}`, features.ModeApply,
			func(e *env, id int64) { e.fake.React(repoA, id, "other", forge.ReactionThumbsUp) }, false, false, ""},
		{"reader first, approver second", `{}`, features.ModeApply, func(e *env, id int64) {
			e.fake.React(repoA, id, "reader", forge.ReactionThumbsUp)
			e.fake.React(repoA, id, "other", forge.ReactionThumbsUp)
		}, true, true, "other"},
		{"nobody yet", `{}`, features.ModeApply, func(*env, int64) {}, false, false, ""},
		{"no approval needed", `{"require_approval":false}`, features.ModeApply, func(*env, int64) {}, true, false, ""},
		{"suggest mode", `{}`, features.ModeSuggest, func(e *env, id int64) { e.fake.React(repoA, id, "maint", forge.ReactionThumbsUp) }, false, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := setup(t)
			e.opts = json.RawMessage(tt.opts)
			is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
			e.plan(is.Number, tt.mode, forge.Event{})
			tt.react(e, e.planComment(is.Number).ID)
			ts := e.watch(tt.mode)
			if (len(ts) == 1) != tt.want {
				t.Fatalf("triggers = %+v", ts)
			}
			if !tt.want {
				if r := e.run(is.Number); r.state != stateAwaiting {
					t.Errorf("state = %s", r.state)
				}
				return
			}
			tr := ts[0]
			if tr.Manual != tt.manual || tr.Author != tt.author || tr.Key != "implement:1" || tr.Phase != features.PhaseImplement ||
				tr.Subject != forge.IssueSubject(is.Number) || tr.Title != is.Title {
				t.Errorf("trigger = %+v", tr)
			}
			again := e.watch(tt.mode)
			if tt.manual {
				// A manual trigger reruns a failed job, so it is returned
				// exactly once.
				if r := e.run(is.Number); r.state != stateImplement || r.approvedBy != tt.author || len(again) != 0 {
					t.Errorf("run = %+v, second watch = %+v", r, again)
				}
			} else if len(again) != 1 || again[0].Manual {
				t.Errorf("second watch = %+v", again)
			}
		})
	}
}

func TestWatchIsQuietWithoutRuns(t *testing.T) {
	e := setup(t)
	e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	if ts := e.watch(features.ModeApply); len(ts) != 0 {
		t.Fatalf("triggers = %+v", ts)
	}
	for _, m := range []string{"Self", "GetIssue", "ListCommentReactions", "GetPull", "ListPullFeedback", "UserPermission"} {
		if n := e.fake.Calls(m); n != 0 {
			t.Errorf("%s was called %d times with nothing to watch", m, n)
		}
	}
	// Suggest mode writes the plan and then looks at nothing.
	is := e.fake.AddIssue(repoA, "alice", "Another", "boom")
	e.plan(is.Number, features.ModeSuggest, forge.Event{})
	e.fake.React(repoA, e.planComment(is.Number).ID, "maint", forge.ReactionThumbsUp)
	if ts := e.watch(features.ModeSuggest); len(ts) != 0 || e.fake.Calls("ListCommentReactions") != 0 {
		t.Errorf("suggest mode watched: %+v", ts)
	}
	if e.fake.Calls("CommitFiles")+e.fake.Calls("OpenPull")+e.fake.Calls("AddLabels")+e.fake.Calls("SetAssignees") != 0 ||
		len(e.fake.Comments(repoA, forge.IssueSubject(is.Number))) != 1 {
		t.Error("suggest mode wrote more than the plan comment")
	}
}

func TestPlanExpiry(t *testing.T) {
	e := setup(t)
	e.opts = json.RawMessage(`{"plan_expiry_days":3}`)
	is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	e.plan(is.Number, features.ModeApply, forge.Event{})
	e.fake.Advance(2 * 24 * time.Hour)
	if ts := e.watch(features.ModeApply); len(ts) != 0 || e.run(is.Number).state != stateAwaiting {
		t.Fatal("the plan expired early")
	}
	e.fake.Advance(2 * 24 * time.Hour)
	e.fake.React(repoA, e.planComment(is.Number).ID, "maint", forge.ReactionThumbsUp)
	if ts := e.watch(features.ModeApply); len(ts) != 0 {
		t.Fatalf("an expired plan was approved: %+v", ts)
	}
	if r := e.run(is.Number); r.state != stateStopped {
		t.Errorf("state = %s", r.state)
	}
	if body := e.planComment(is.Number).Body; !strings.HasSuffix(body, "\nExpired: nobody approved this plan in 3 days. `/oak fix` starts over.\n") {
		t.Errorf("comment =\n%s", body)
	}
}

func TestPrepareImplement(t *testing.T) {
	e := setup(t)
	e.opts = json.RawMessage(`{"max_changed_files":7,"instructions":"Keep it small."}`)
	is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	j := e.job(features.PhaseImplement, forge.IssueSubject(is.Number), features.ModeApply)
	if _, err := e.f.Prepare(t.Context(), e.fake, e.repo, j); !isSkip(err) {
		t.Fatalf("Prepare without a plan = %v", err)
	}
	e.approved(is.Number)
	suggest := j
	suggest.Mode = features.ModeSuggest
	if _, err := e.f.Prepare(t.Context(), e.fake, e.repo, suggest); !isSkip(err) {
		t.Fatalf("Prepare in suggest mode = %v", err)
	}
	prep, err := e.f.Prepare(t.Context(), e.fake, e.repo, j)
	if err != nil {
		t.Fatal(err)
	}
	var in featurekit.FixInputs
	if err := json.Unmarshal(prep.Inputs, &in); err != nil {
		t.Fatal(err)
	}
	if prep.ToolSet != jobapi.ToolSetEditRun || prep.MaxChangedFiles != 7 || prep.Refs.HeadSHA != base || prep.Refs.DefaultRef != "main" ||
		in.Plan == nil || len(in.Plan.Steps) != 2 || in.Instructions != "Keep it small." || in.MaxChangedFiles != 7 {
		t.Errorf("prepared = %+v, inputs = %+v", prep, in)
	}
	if r := e.run(is.Number); r.state != stateImplement || r.baseSHA != base {
		t.Errorf("run = %+v", r)
	}
	if body := e.planComment(is.Number).Body; !strings.HasSuffix(body, "\nApproved by `maint`, working on it.\n") {
		t.Errorf("comment =\n%s", body)
	}

	e.fake.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
	if _, err := e.f.Prepare(t.Context(), e.fake, e.repo, j); !isSkip(err) {
		t.Errorf("Prepare on a closed issue = %v", err)
	}
}

func isSkip(err error) bool {
	_, ok := errors.AsType[*features.SkipError](err)
	return ok
}

func isPermanent(err error) bool {
	_, ok := errors.AsType[*features.PermanentError](err)
	return ok
}

func TestPublishPullRequest(t *testing.T) {
	e := setup(t)
	e.opts = json.RawMessage(`{"pr_labels":["bot","nope"]}`)
	is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	e.approved(is.Number)
	cs := changes("internal/auth/retry.go", "internal/auth/retry_test.go")
	j := e.implementJob(is.Number, cs)

	// The first try gets as far as the commit; the retry must not commit
	// again or open a second pull request.
	e.fake.FailNext("OpenPull", forge.ErrUnavailable)
	if _, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(changeResult), false); err == nil || isSkip(err) || isPermanent(err) {
		t.Fatalf("first publish = %v, want a retryable error", err)
	}
	if r := e.run(is.Number); r.state != stateImplement || r.commitSHA == "" || r.branch != "oakassistant/issue-1" {
		t.Fatalf("run after the cut = %+v", r)
	}
	p, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(changeResult), false)
	if err != nil {
		t.Fatal(err)
	}
	// And once more, as after a crash right behind the last step.
	if _, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(changeResult), false); err != nil {
		t.Fatal(err)
	}

	commits := e.fake.Commits(repoA)
	if len(commits) != 1 {
		t.Fatalf("commits = %d", len(commits))
	}
	c := commits[0]
	if c.Branch != "oakassistant/issue-1" || c.Parent != base || len(c.Changed) != 2 ||
		c.Message != "fix: stop retrying once the token has expired\n\nCloses #1\n" {
		t.Errorf("commit = %+v", c)
	}
	pulls := e.fake.OpenedPulls(repoA)
	if len(pulls) != 1 {
		t.Fatalf("pull requests = %d", len(pulls))
	}
	pull := pulls[0]
	wantBody := "Closes #1\n\n" +
		"Retry now stops once the token has expired; before, it looped until the job timed out.\n\n" +
		"- check expiry before each attempt\n- test for the expired token case\n\n" +
		"Tested: `make test` passed\n\n" +
		"`/oak fix <change>` or a review to ask for changes · `/oak stop` to end\n"
	if pull.Title != "fix: stop retrying once the token has expired" || pull.Body != wantBody || !pull.Draft ||
		pull.HeadRef != "oakassistant/issue-1" || pull.BaseRef != "main" || pull.HeadSHA != c.SHA {
		t.Errorf("pull request = %+v", pull)
	}
	if !slices.Equal(pull.Labels, []string{"Bot"}) || !slices.Equal(pull.RequestedReviewers, []string{"maint"}) {
		t.Errorf("labels = %v, reviewers = %v", pull.Labels, pull.RequestedReviewers)
	}
	if p.Kind != "pull" || !p.Posted || p.URL != pull.URL || p.Branch != c.Branch || p.Commit != c.SHA || len(p.Files) != 2 ||
		p.Title != pull.Title || p.Body != wantBody || !slices.Equal(p.Labels, []string{"Bot"}) ||
		len(p.Notes) != 1 || !strings.Contains(p.Notes[0], `"nope"`) {
		t.Errorf("preview = %+v", p)
	}
	if r := e.run(is.Number); r.state != statePROpen || r.prNumber != pull.Number || r.commitSHA != c.SHA {
		t.Errorf("run = %+v", r)
	}
	if body := e.planComment(is.Number).Body; !strings.HasSuffix(body, fmt.Sprintf("\nOpened #%d.\n", pull.Number)) {
		t.Errorf("comment =\n%s", body)
	}
	if branches := e.fake.Branches(repoA); branches["main"] != base || len(branches) != 2 {
		t.Errorf("branches = %v", branches)
	}
}

func TestPublishPullRequestOptions(t *testing.T) {
	e := setup(t)
	e.opts = json.RawMessage(`{"draft":false,"request_review":false,"branch_prefix":"bot-"}`)
	is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	pull := e.opened(is.Number)
	if pull.Draft || len(pull.RequestedReviewers) != 0 || pull.HeadRef != "bot-issue-1" {
		t.Errorf("pull request = %+v", pull)
	}
}

func TestTestedLine(t *testing.T) {
	withTests := forge.Repository{Reproduce: true, TestCommand: "make test"}
	ran := features.RunnerReport{RunTool: true, RunCalls: 3}
	tests := []struct {
		name   string
		tests  featurekit.FixTests
		runner features.RunnerReport
		repo   forge.Repository
		want   string
	}{
		{"passed", featurekit.FixTests{Status: "passed", Command: "make test"}, ran, withTests, "Tested: `make test` passed"},
		{"failed with a note", featurekit.FixTests{Status: "failed", Command: "go test ./...", Note: "TestOld fails on main too"}, ran, withTests,
			"Tested: `go test ./...` failed (TestOld fails on main too)"},
		{"not run by choice", featurekit.FixTests{Status: "not_run", Note: "the suite needs a database"}, ran, withTests, "Not run: the suite needs a database"},
		{"claims a pass without the run tool", featurekit.FixTests{Status: "passed", Command: "make test"}, features.RunnerReport{}, forge.Repository{},
			"Not run: no test command configured"},
		{"claims a pass, runner could not run", featurekit.FixTests{Status: "passed", Command: "make test"}, features.RunnerReport{}, withTests,
			"Not run: the job runner could not run commands"},
		{"claims a pass without a run call", featurekit.FixTests{Status: "passed", Command: "make test"}, features.RunnerReport{RunTool: true}, withTests,
			"Not run: no command was run in this job"},
		{"mention in the note", featurekit.FixTests{Status: "not_run", Note: "ask @alice"}, ran, withTests, "Not run: ask @\u200balice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := testedLine(tt.tests, tt.runner, tt.repo); got != tt.want {
				t.Errorf("testedLine = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPullTitle(t *testing.T) {
	tests := []struct{ in, want string }{
		{"fix: stop the retry loop.", "fix: stop the retry loop"},
		{"feat(auth)!: add expiry check", "feat(auth)!: add expiry check"},
		{"Stop the retry loop", "fix: Stop the retry loop"},
		{"fix: a\nsecond line", "fix: a second line"},
		{"", "fix: resolve issue #4"},
		{"fix: ping @alice", "fix: ping @\u200balice"},
		{"fix: " + strings.Repeat("x", 100), "fix: " + strings.Repeat("x", 67)},
	}
	for _, tt := range tests {
		if got := pullTitle(tt.in, 4); got != tt.want {
			t.Errorf("pullTitle(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestPublishRefusedChanges(t *testing.T) {
	many := make([]string, 0, 4)
	for i := range 4 {
		many = append(many, fmt.Sprintf("f%d.go", i))
	}
	tests := []struct {
		name   string
		opts   string
		cs     *jobapi.ChangeSet
		result string
		reason string
	}{
		{"nothing changed", `{}`, &jobapi.ChangeSet{BaseSHA: base}, changeResult, "The job ended without changing a file."},
		{"no upload", `{}`, nil, changeResult, "The job ended without changing a file."},
		{"protected path", `{}`, changes("a.go", ".github/workflows/ci.yml"), changeResult,
			"The change touches `.github/workflows/ci.yml`, which is protected in this repository."},
		{"protected path in another case", `{}`, changes(".GitHub/x.yml"), changeResult, "which is protected in this repository."},
		{"protected file", `{"protected_paths":["go.mod"]}`, changes("go.mod"), changeResult, "The change touches `go.mod`, which is protected"},
		{"too many files", `{"max_changed_files":3}`, changes(many...), changeResult, "The change touches 4 files, more than the 3 allowed here."},
		{"wrong base", `{}`, &jobapi.ChangeSet{BaseSHA: strings.Repeat("a", 40), Files: changes("a.go").Files}, changeResult,
			"The change was made on another commit than the one the job was started on."},
		{"path out of the tree", `{}`, changes("../etc/passwd"), changeResult, "The change names a path that cannot be committed"},
		{"git directory", `{}`, changes(".git/config"), changeResult, "The change names a path that cannot be committed"},
		{"symlink mode", `{}`, &jobapi.ChangeSet{BaseSHA: base, Files: []jobapi.FileChange{{Path: "a", Mode: "120000", Content: []byte("b")}}}, changeResult,
			"The change holds something other than a regular file (`a`)."},
		{"blocked", `{}`, changes("a.go"),
			`{"phase":"implement","change":{"title":"","summary":"","bullets":[],"tests":{"status":"not_run"},"blocked":"retry.go has no loop any more, ask @alice."}}`,
			"The plan could not be implemented as written: retry.go has no loop any more, ask @\u200balice."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := setup(t)
			is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
			e.approved(is.Number)
			e.opts = json.RawMessage(tt.opts)
			j := e.implementJob(is.Number, tt.cs)
			p, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(tt.result), false)
			if err != nil {
				t.Fatal(err)
			}
			if e.fake.Calls("CommitFiles") != 0 || e.fake.Calls("OpenPull") != 0 || len(e.fake.Branches(repoA)) != 1 {
				t.Error("a refused change reached the forge")
			}
			if r := e.run(is.Number); r.state != stateStopped {
				t.Errorf("state = %s", r.state)
			}
			body := e.planComment(is.Number).Body
			if !strings.Contains(body, "\nNo pull request: ") || !strings.Contains(body, tt.reason) ||
				!strings.HasSuffix(body, " `/oak fix <change>` to try again.\n") || !strings.Contains(body, "1. `internal/auth/retry.go`") {
				t.Errorf("comment =\n%s", body)
			}
			if p.Kind != "plan" || !p.Posted || len(p.Notes) != 1 || !strings.Contains(p.Notes[0], tt.reason) {
				t.Errorf("preview = %+v", p)
			}
		})
	}
}

func TestPublishForeignBranchAndForbidden(t *testing.T) {
	t.Run("taken name", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		e.approved(is.Number)
		theirs := strings.Repeat("b", 40)
		e.fake.SetBranch(repoA, "oakassistant/issue-1", theirs)
		j := e.implementJob(is.Number, changes("a.go"))
		p, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(changeResult), false)
		if err != nil {
			t.Fatal(err)
		}
		if e.fake.Branches(repoA)["oakassistant/issue-1"] != theirs {
			t.Error("the bot wrote to a branch it did not make")
		}
		pulls := e.fake.OpenedPulls(repoA)
		if len(pulls) != 1 || pulls[0].HeadRef != "oakassistant/issue-1-2" || p.Branch != "oakassistant/issue-1-2" {
			t.Fatalf("pulls = %+v, preview branch %q", pulls, p.Branch)
		}
		if r := e.run(is.Number); r.branch != "oakassistant/issue-1-2" || r.state != statePROpen {
			t.Errorf("run = %+v", r)
		}
	})
	t.Run("all names taken", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		e.approved(is.Number)
		theirs := strings.Repeat("b", 40)
		for _, n := range branchNames(Options{}, is.Number) {
			e.fake.SetBranch(repoA, n, theirs)
		}
		j := e.implementJob(is.Number, changes("a.go"))
		_, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(changeResult), false)
		if !isPermanent(err) || !strings.Contains(err.Error(), "all exist already") {
			t.Fatalf("Publish = %v", err)
		}
		if e.fake.Calls("CommitFiles") != 0 {
			t.Error("the bot wrote to a branch it did not make")
		}
		if r := e.run(is.Number); r.state != stateStopped || r.branch != "" {
			t.Errorf("run = %+v", r)
		}
		if body := e.planComment(is.Number).Body; !strings.Contains(body,
			"No pull request: The branches `oakassistant/issue-1` to `oakassistant/issue-1-9` all exist already;") {
			t.Errorf("comment =\n%s", body)
		}
	})
	t.Run("retry keeps its claim", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		e.approved(is.Number)
		e.fake.SetBranch(repoA, "oakassistant/issue-1", strings.Repeat("b", 40))
		j := e.implementJob(is.Number, changes("a.go"))
		e.fake.FailNext("OpenPull", errors.New("connection reset"))
		if _, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(changeResult), false); err == nil {
			t.Fatal("Publish went through despite the failed OpenPull")
		}
		claimed := e.run(is.Number)
		if claimed.branch != "oakassistant/issue-1-2" || claimed.commitSHA == "" {
			t.Fatalf("run after the cut = %+v", claimed)
		}
		// The second free name must not tempt the retry: the claim decides.
		if _, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(changeResult), false); err != nil {
			t.Fatal(err)
		}
		pulls := e.fake.OpenedPulls(repoA)
		if e.fake.Calls("CommitFiles") != 1 || len(pulls) != 1 || pulls[0].HeadRef != "oakassistant/issue-1-2" || pulls[0].HeadSHA != claimed.commitSHA {
			t.Errorf("commits = %d, pulls = %+v", e.fake.Calls("CommitFiles"), pulls)
		}
	})
	t.Run("restart after a closed pull request", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		first := e.opened(is.Number)
		old := e.run(is.Number).commitSHA
		e.fake.UpdatePull(repoA, first.Number, func(p *forge.PullRequest) { p.State = forge.StateClosed })
		e.watch(features.ModeApply)
		if r := e.run(is.Number); r.state != stateDone {
			t.Fatalf("state after close = %s", r.state)
		}
		if ts := e.command(forge.IssueSubject(is.Number), "maint", "/oak fix", features.ModeApply); len(ts) != 1 {
			t.Fatalf("fix triggers = %+v", ts)
		}
		e.approved(is.Number)
		if r := e.run(is.Number); r.branch != "" || r.commitSHA != "" || r.prNumber != 0 {
			t.Fatalf("the restarted run kept the old claim: %+v", r)
		}
		j := e.implementJob(is.Number, changes("b.go"))
		if _, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(changeResult), false); err != nil {
			t.Fatal(err)
		}
		pulls := e.fake.OpenedPulls(repoA)
		if len(pulls) != 2 || pulls[1].HeadRef != "oakassistant/issue-1-2" {
			t.Fatalf("pulls = %+v", pulls)
		}
		r := e.run(is.Number)
		if r.branch != "oakassistant/issue-1-2" || r.commitSHA == old || r.commitSHA != pulls[1].HeadSHA || r.prNumber != pulls[1].Number {
			t.Errorf("run = %+v", r)
		}
		if e.fake.Branches(repoA)["oakassistant/issue-1"] != old {
			t.Error("the old branch was written to")
		}
	})
	t.Run("no write access", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		e.approved(is.Number)
		j := e.implementJob(is.Number, changes("a.go"))
		e.fake.FailNext("CommitFiles", forge.ErrForbidden)
		_, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(changeResult), false)
		if !isSkip(err) || !strings.Contains(err.Error(), "may not push code") {
			t.Fatalf("Publish = %v", err)
		}
		if r := e.run(is.Number); r.state != stateStopped {
			t.Errorf("state = %s", r.state)
		}
	})
	t.Run("stopped while the job ran", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		e.approved(is.Number)
		j := e.implementJob(is.Number, changes("a.go"))
		e.command(forge.IssueSubject(is.Number), "maint", "/oak stop", features.ModeApply)
		if _, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(changeResult), false); !isSkip(err) {
			t.Fatalf("Publish = %v", err)
		}
		if e.fake.Calls("CommitFiles") != 0 {
			t.Error("a stopped run committed")
		}
	})
	t.Run("mode changed to suggest", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		e.approved(is.Number)
		j := e.implementJob(is.Number, changes("a.go"))
		j.Mode = features.ModeSuggest
		if _, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(changeResult), false); !isSkip(err) || e.fake.Calls("CommitFiles") != 0 {
			t.Fatalf("Publish = %v", err)
		}
	})
}

func TestWatchPullRequest(t *testing.T) {
	t.Run("merged", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		pull := e.opened(is.Number)
		if ts := e.watch(features.ModeApply); len(ts) != 0 || e.run(is.Number).state != statePROpen {
			t.Fatalf("watch of a quiet pull request = %+v", ts)
		}
		e.fake.UpdatePull(repoA, pull.Number, func(p *forge.PullRequest) { p.State, p.Merged = forge.StateClosed, true })
		if ts := e.watch(features.ModeApply); len(ts) != 0 {
			t.Fatalf("triggers = %+v", ts)
		}
		if r := e.run(is.Number); r.state != stateDone {
			t.Errorf("state = %s", r.state)
		}
		if body := e.planComment(is.Number).Body; !strings.HasSuffix(body, fmt.Sprintf("\nMerged in #%d.\n", pull.Number)) {
			t.Errorf("comment =\n%s", body)
		}
		calls := e.fake.Calls("GetPull")
		e.watch(features.ModeApply)
		if e.fake.Calls("GetPull") != calls {
			t.Error("a finished run is still watched")
		}
	})
	t.Run("closed", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		pull := e.opened(is.Number)
		e.fake.UpdatePull(repoA, pull.Number, func(p *forge.PullRequest) { p.State = forge.StateClosed })
		e.watch(features.ModeApply)
		if body := e.planComment(is.Number).Body; e.run(is.Number).state != stateDone ||
			!strings.HasSuffix(body, fmt.Sprintf("\n#%d was closed without merging. `/oak fix` starts over.\n", pull.Number)) {
			t.Errorf("comment =\n%s", body)
		}
	})
	t.Run("feedback", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		pull := e.opened(is.Number)
		e.fake.AddFeedback(repoA, pull.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "reader", Body: "why?", Path: "a.go", Line: 1})
		e.fake.AddFeedback(repoA, pull.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: bot, Body: "Done.", Path: "a.go", Line: 1})
		e.fake.AddFeedback(repoA, pull.Number, forge.Feedback{Kind: forge.FeedbackReview, Author: "maint", Body: "LGTM", State: forge.ReviewApproved})
		if ts := e.watch(features.ModeApply); len(ts) != 0 {
			t.Fatalf("feedback of a reader, the bot or an approval started a job: %+v", ts)
		}
		fb := e.fake.AddFeedback(repoA, pull.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "rename this", Path: "a.go", Line: 1})
		ts := e.watch(features.ModeApply)
		if len(ts) != 1 {
			t.Fatalf("triggers = %+v", ts)
		}
		tr := ts[0]
		if !tr.Manual || tr.Phase != features.PhaseFeedback || tr.Subject != forge.PullSubject(pull.Number) || tr.HeadSHA != pull.HeadSHA ||
			tr.Key != fmt.Sprintf("feedback:%s:%d", pull.HeadSHA, fb.ID) || tr.Author != "maint" || tr.Title != pull.Title {
			t.Errorf("trigger = %+v", tr)
		}
		// The same feedback on the same head is asked for once: the trigger
		// is manual and would rerun a failed job after every poll.
		if ts := e.watch(features.ModeApply); len(ts) != 0 {
			t.Errorf("second watch = %+v", ts)
		}
		// One permission lookup per person, however much they wrote.
		before := e.fake.Calls("UserPermission")
		for range 3 {
			e.fake.AddFeedback(repoA, pull.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "other", Body: "and this", Path: "a.go", Line: 2})
		}
		if ts := e.watch(features.ModeApply); len(ts) != 1 || ts[0].Key == tr.Key {
			t.Errorf("watch after new feedback = %+v", ts)
		}
		if got := e.fake.Calls("UserPermission") - before; got != 3 {
			t.Errorf("permission lookups = %d, want one each for reader, maint and other", got)
		}
	})
	t.Run("round cap", func(t *testing.T) {
		e := setup(t)
		e.opts = json.RawMessage(`{"max_feedback_rounds":0}`)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		pull := e.opened(is.Number)
		e.fake.AddFeedback(repoA, pull.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "rename this", Path: "a.go", Line: 1})
		for range 2 {
			if ts := e.watch(features.ModeApply); len(ts) != 0 {
				t.Fatalf("triggers at the cap = %+v", ts)
			}
		}
		if r := e.run(is.Number); r.state != stateHandedOver {
			t.Errorf("state = %s", r.state)
		}
		cs := e.fake.Comments(repoA, forge.PullSubject(pull.Number))
		if len(cs) != 1 || !strings.Contains(cs[0].Body, "OakAssistant stops here after 0 rounds of feedback. The pull request is yours: push to `oakassistant/issue-1`") {
			t.Errorf("pull request comments = %+v", cs)
		}
		if body := e.planComment(is.Number).Body; !strings.Contains(body, "Handed over to people") {
			t.Errorf("comment =\n%s", body)
		}
		if ts := e.command(forge.PullSubject(pull.Number), "maint", "/oak fix rename it", features.ModeApply); len(ts) != 0 {
			t.Errorf("fix after the hand-over = %+v", ts)
		}
		// A handed-over pull request is still followed to its end.
		e.fake.UpdatePull(repoA, pull.Number, func(p *forge.PullRequest) { p.State, p.Merged = forge.StateClosed, true })
		e.watch(features.ModeApply)
		if r := e.run(is.Number); r.state != stateDone {
			t.Errorf("state after merge = %s", r.state)
		}
	})
}

func TestFixCommandOnPullRequest(t *testing.T) {
	e := setup(t)
	is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	pull := e.opened(is.Number)
	ps := forge.PullSubject(pull.Number)
	if ts := e.command(ps, "reader", "/oak fix rename it", features.ModeApply); len(ts) != 0 {
		t.Errorf("a reader's command = %+v", ts)
	}
	if ts := e.command(ps, "maint", "/oak fix", features.ModeApply); len(ts) != 0 || !e.reacted(ps, forge.ReactionConfused) {
		t.Errorf("fix without a request = %+v", ts)
	}
	if ts := e.command(ps, "maint", "/oak fix rename it", features.ModeSuggest); len(ts) != 0 || !e.reacted(ps, forge.ReactionConfused) {
		t.Errorf("fix in suggest mode = %+v", ts)
	}
	ts := e.command(ps, "maint", "/oak fix rename it", features.ModeApply)
	if len(ts) != 1 || !e.reacted(ps, forge.ReactionEyes) {
		t.Fatalf("triggers = %+v", ts)
	}
	if tr := ts[0]; !tr.Manual || tr.Phase != features.PhaseFeedback || tr.Subject != ps || tr.HeadSHA != pull.HeadSHA ||
		!strings.HasPrefix(tr.Key, "comment_created:") || tr.Author != "maint" {
		t.Errorf("trigger = %+v", tr)
	}
	// Somebody else's pull request is none of this feature's business.
	foreign := e.fake.AddPull(repoA, forge.PullRequest{Title: "Other", Author: forge.User{Login: "alice"}})
	fs := forge.PullSubject(foreign.Number)
	if ts := e.command(fs, "maint", "/oak fix rename it", features.ModeApply); len(ts) != 0 || len(e.fake.Reactions(repoA)) != reactionsOn(e, fs) {
		t.Errorf("command on a foreign pull request = %+v", ts)
	}
}

// reactionsOn counts all reactions except those on s, so a test can say
// "none was added there".
func reactionsOn(e *env, s forge.Subject) int {
	n := 0
	for _, r := range e.fake.Reactions(repoA) {
		if r.Target.Subject != s {
			n++
		}
	}
	return n
}

// feedbackJob prepares a feedback job on pull and returns it with its
// inputs.
func (e *env) feedbackJob(pull forge.PullRequest, ev forge.Event) (features.Job, featurekit.FixInputs, features.Prepared) {
	e.t.Helper()
	j := e.job(features.PhaseFeedback, forge.PullSubject(pull.Number), features.ModeApply)
	j.Event = ev
	prep, err := e.f.Prepare(e.t.Context(), e.fake, e.repo, j)
	if err != nil {
		e.t.Fatalf("Prepare feedback: %v", err)
	}
	var in featurekit.FixInputs
	if err := json.Unmarshal(prep.Inputs, &in); err != nil {
		e.t.Fatal(err)
	}
	return j, in, prep
}

func TestFeedback(t *testing.T) {
	e := setup(t)
	is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	pull := e.opened(is.Number)
	inline := e.fake.AddFeedback(repoA, pull.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "rename this",
		Path: "internal/auth/retry.go", Line: 3, DiffHunk: "@@ -1 +1 @@\n+package x"})
	wrong := e.fake.AddFeedback(repoA, pull.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "other", Body: "this leaks",
		Path: "internal/auth/retry.go", Line: 1})
	review := e.fake.AddFeedback(repoA, pull.Number, forge.Feedback{Kind: forge.FeedbackReview, Author: "maint", Body: "Please add a test.",
		State: forge.ReviewChangesRequested})
	e.fake.AddFeedback(repoA, pull.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "reader", Body: "nit", Path: "a.go", Line: 1})
	cmd := e.fake.AddComment(repoA, forge.PullSubject(pull.Number), "maint", "/oak fix also handle nil")

	j, in, prep := e.feedbackJob(pull, e.commentEvent(cmd))
	ids := []string{fmt.Sprintf("inline:%d", inline.ID), fmt.Sprintf("inline:%d", wrong.ID), fmt.Sprintf("review:%d", review.ID), fmt.Sprintf("comment:%d", cmd.ID)}
	var got []string
	for _, fb := range in.Feedback {
		got = append(got, fb.ID)
	}
	if !slices.Equal(got, ids) {
		t.Fatalf("feedback ids = %v, want %v", got, ids)
	}
	if fb := in.Feedback[0]; fb.Kind != "inline" || fb.Author != "maint" || fb.Path != "internal/auth/retry.go" || fb.Line != 3 ||
		fb.DiffHunk == "" || fb.Body != "rename this" {
		t.Errorf("inline item = %+v", fb)
	}
	if fb := in.Feedback[3]; fb.Kind != "comment" || fb.Body != "also handle nil" {
		t.Errorf("command item = %+v", fb)
	}
	if in.Plan == nil || in.Issue == nil || in.Issue.Number != is.Number || in.Issue.Title != is.Title {
		t.Errorf("inputs = %+v", in)
	}
	if prep.ToolSet != jobapi.ToolSetEditRun || prep.Subject.Kind != jobapi.SubjectPull || prep.Subject.Fork ||
		prep.Refs.HeadSHA != pull.HeadSHA || prep.Refs.HeadRef != "oakassistant/issue-1" || prep.Refs.BaseRef != "main" {
		t.Errorf("prepared = %+v", prep)
	}

	long := strings.Repeat("word ", 200)
	result := fmt.Sprintf(`{"phase":"feedback","replies":[
		{"id":%q,"action":"fixed"},
		{"id":%q,"action":"declined","reply":"The handle is closed by the defer two lines up, ask @alice. %s"},
		{"id":%q,"action":"fixed"},
		{"id":%q,"action":"fixed_differently","reply":"Nil is rejected in the caller instead, where the other checks are."},
		{"id":"inline:999999","action":"fixed"},
		{"id":%q,"action":"answered","reply":"twice"}]}`, ids[0], ids[1], long, ids[2], ids[3], ids[0])
	j.Changes = &jobapi.ChangeSet{BaseSHA: pull.HeadSHA, Files: changes("internal/auth/retry.go").Files}

	// Cut after the first answer: the retry must neither commit nor answer
	// that comment again.
	e.fake.FailNext("ReplyFeedback", forge.ErrUnavailable)
	if _, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(result), false); err == nil || isSkip(err) {
		t.Fatalf("first publish = %v", err)
	}
	p, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(result), false)
	if err != nil {
		t.Fatal(err)
	}
	commits := e.fake.Commits(repoA)
	if len(commits) != 2 {
		t.Fatalf("commits = %d, want the pull request's and one for the feedback", len(commits))
	}
	c := commits[1]
	if c.Parent != pull.HeadSHA || c.Branch != "oakassistant/issue-1" || c.Message != "fix: address review feedback\n\nRefs #1\n" {
		t.Errorf("commit = %+v", c)
	}
	var thumbs int
	for _, r := range e.fake.Reactions(repoA) {
		if r.Target.Inline && r.Reaction == forge.ReactionThumbsUp {
			thumbs++
			if r.Target.CommentID != inline.ID || r.Target.Subject != forge.PullSubject(pull.Number) {
				t.Errorf("thumbs-up on %+v", r.Target)
			}
		}
	}
	if thumbs != 1 {
		t.Errorf("thumbs-up reactions = %d", thumbs)
	}
	replies := e.fake.Replies(repoA)
	if len(replies) != 3 {
		t.Fatalf("replies = %+v", replies)
	}
	short := c.SHA[:7]
	if r := replies[0]; r.To.ID != wrong.ID || !strings.HasPrefix(r.Body, "The handle is closed by the defer two lines up, ask @\u200balice.") ||
		len([]rune(r.Body)) > featurekit.MaxFixReply {
		t.Errorf("declined reply = %+v", r)
	}
	if r := replies[1]; r.To.Kind != forge.FeedbackReview || r.Body != "Done in `"+short+"`." {
		t.Errorf("review reply = %+v", r)
	}
	if r := replies[2]; r.Body != "Nil is rejected in the caller instead, where the other checks are." {
		t.Errorf("command reply = %+v", r)
	}
	if p.Kind != "feedback" || !p.Posted || p.Commit != c.SHA || p.Branch != c.Branch || len(p.Files) != 1 || p.URL != pull.URL {
		t.Errorf("preview = %+v", p)
	}
	r := e.run(is.Number)
	if r.feedbackRounds != 1 || len(r.answered) != 4 || r.commitSHA != c.SHA {
		t.Errorf("run = %+v", r)
	}
	// Everything is answered: the watcher has nothing left, and the bot's
	// own replies are not feedback.
	if ts := e.watch(features.ModeApply); len(ts) != 0 {
		t.Errorf("watch after answering = %+v", ts)
	}
	if _, err := e.f.Prepare(t.Context(), e.fake, e.repo, e.job(features.PhaseFeedback, forge.PullSubject(pull.Number), features.ModeApply)); !isSkip(err) {
		t.Errorf("Prepare with nothing to answer = %v", err)
	}
}

func TestFeedbackWithoutCommit(t *testing.T) {
	tests := []struct {
		name    string
		cs      func(head string) *jobapi.ChangeSet
		want    string
		skipped bool
	}{
		{"nothing changed", func(string) *jobapi.ChangeSet { return nil }, "No change was committed for this.", false},
		{"protected path", func(head string) *jobapi.ChangeSet {
			return &jobapi.ChangeSet{BaseSHA: head, Files: changes(".github/ci.yml").Files}
		}, "Nothing was committed: The change touches `.github/ci.yml`, which is protected in this repository.", false},
		{"someone pushed", func(string) *jobapi.ChangeSet {
			return &jobapi.ChangeSet{BaseSHA: base, Files: changes("a.go").Files}
		}, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := setup(t)
			is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
			pull := e.opened(is.Number)
			fb := e.fake.AddFeedback(repoA, pull.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "rename this", Path: "a.go", Line: 1})
			q := e.fake.AddFeedback(repoA, pull.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "thanks", Path: "a.go", Line: 2})
			j, _, _ := e.feedbackJob(pull, forge.Event{})
			j.Changes = tt.cs(pull.HeadSHA)
			result := fmt.Sprintf(`{"phase":"feedback","replies":[{"id":"inline:%d","action":"fixed"},{"id":"inline:%d","action":"ignored"}]}`, fb.ID, q.ID)
			_, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(result), false)
			if tt.skipped {
				if !isSkip(err) || !strings.Contains(err.Error(), "Someone pushed") || len(e.fake.Replies(repoA)) != 0 || len(e.run(is.Number).answered) != 0 {
					t.Fatalf("Publish = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			replies := e.fake.Replies(repoA)
			if len(e.fake.Commits(repoA)) != 1 || len(replies) != 1 || replies[0].Body != tt.want || replies[0].To.ID != fb.ID {
				t.Errorf("replies = %+v", replies)
			}
			// The ignored comment got nothing and is done all the same.
			if r := e.run(is.Number); len(r.answered) != 2 || r.feedbackRounds != 1 {
				t.Errorf("run = %+v", r)
			}
		})
	}
}

func TestFeedbackSkips(t *testing.T) {
	e := setup(t)
	is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	pull := e.opened(is.Number)
	e.fake.AddFeedback(repoA, pull.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "rename", Path: "a.go", Line: 1})
	j := e.job(features.PhaseFeedback, forge.PullSubject(pull.Number), features.ModeApply)

	foreign := e.fake.AddPull(repoA, forge.PullRequest{Title: "Other", Author: forge.User{Login: "alice"}})
	other := e.job(features.PhaseFeedback, forge.PullSubject(foreign.Number), features.ModeApply)
	if _, err := e.f.Prepare(t.Context(), e.fake, e.repo, other); !isSkip(err) {
		t.Errorf("Prepare on a foreign pull request = %v", err)
	}
	onIssue := e.job(features.PhaseFeedback, forge.IssueSubject(is.Number), features.ModeApply)
	if _, err := e.f.Prepare(t.Context(), e.fake, e.repo, onIssue); !isPermanent(err) {
		t.Errorf("Prepare feedback on an issue = %v", err)
	}
	e.fake.UpdatePull(repoA, pull.Number, func(p *forge.PullRequest) { p.State, p.Merged = forge.StateClosed, true })
	if _, err := e.f.Prepare(t.Context(), e.fake, e.repo, j); !isSkip(err) {
		t.Errorf("Prepare on a merged pull request = %v", err)
	}
	res := `{"phase":"feedback","replies":[]}`
	if _, err := e.f.Publish(t.Context(), e.fake, e.repo, j, json.RawMessage(res), false); !isSkip(err) {
		t.Errorf("Publish on a merged pull request = %v", err)
	}
}

func TestManualTrigger(t *testing.T) {
	e := setup(t)
	is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	tr, err := e.f.ManualTrigger(t.Context(), e.fake, e.repo, is.Number)
	if err != nil || tr.Phase != features.PhasePlan || !tr.Manual || !strings.HasPrefix(tr.Key, "manual:") || tr.Subject != forge.IssueSubject(is.Number) {
		t.Errorf("trigger = %+v, %v", tr, err)
	}
	if _, err := e.f.ManualTrigger(t.Context(), e.fake, e.repo, 99); !errors.Is(err, forge.ErrNotFound) {
		t.Errorf("unknown issue = %v", err)
	}
	// A manual plan on an issue that is being built is skipped, not run
	// over the work in progress.
	e.approved(is.Number)
	j := e.job(features.PhasePlan, forge.IssueSubject(is.Number), features.ModeApply)
	if _, err := e.f.Prepare(t.Context(), e.fake, e.repo, j); !isSkip(err) {
		t.Errorf("Prepare plan while implementing = %v", err)
	}
}

func TestInfoAndRegistry(t *testing.T) {
	f := New(nil)
	info := f.Info()
	if info.ID != features.FixIssue || !json.Valid(info.DefaultOptions) {
		t.Errorf("info = %+v", info)
	}
	reg := features.Builtin(f)
	if !reg.Implemented(features.FixIssue) {
		t.Error("the registry does not hold the feature")
	}
	if err := reg.ValidateOptions(features.FixIssue, json.RawMessage(DefaultOptions)); err != nil {
		t.Error(err)
	}
	if string(f.ResultSchema()) != string(featurekit.FixIssueSchema()) {
		t.Error("the feature and the kit disagree on the schema")
	}
}
