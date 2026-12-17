package triage

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps/forgeact"
	"github.com/robertjndw/oakestra-oakassistant/internal/triageplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

var repoA = forge.Repo{Owner: "oak", Name: "app"}

const bot = "oak-bot[bot]"

func setup(t *testing.T) (*forgetest.Fake, forge.Repository) {
	t.Helper()
	f := forgetest.New(bot)
	f.AddRepo(repoA)
	f.SetPermission(repoA, "writer", forge.PermissionWrite)
	f.SetPermission(repoA, "triager", forge.PermissionTriage)
	f.SetLabels(repoA, forge.Label{Name: "bug", Description: "Something is broken"}, forge.Label{Name: "Area/Jobs"},
		forge.Label{Name: "wontfix"}, forge.Label{Name: "docs"})
	f.SetAssignable(repoA, "alice", "bob", "carol", bot)
	f.SetCodeowners(repoA, "* @carol\n/internal/jobs/ @bob\n")
	return f, forge.Repository{ID: "r1", ConnectionID: "c1", Repo: repoA}
}

func publishSetup(t *testing.T) (*forgetest.Fake, forge.Repository, forge.Issue) {
	t.Helper()
	f, repo := setup(t)
	f.AddIssue(repoA, "dave", "Old crash", "") // #1, a duplicate candidate
	is := f.AddIssue(repoA, "erin", "Crash", "boom")
	return f, repo, is
}

// run is one step of a workflow as the tests drive it: the forge, the
// repository, the item and the step's inputs.
type run struct {
	t      *testing.T
	f      *forgetest.Fake
	repo   forge.Repository
	number int
	dry    bool
	// comment is the comment that started the run, "" for none.
	comment string
}

// inputs resolves the triage step's inputs from options given as JSON (the
// keys of the options are the step's input names), as the engine does.
func inputs(t *testing.T, opts string) map[string]any {
	t.Helper()
	typ, ok := testCatalog(t).Step(StepType)
	if !ok {
		t.Fatal("no triage step type")
	}
	with := map[string]any{}
	if opts != "" {
		if err := json.Unmarshal([]byte(opts), &with); err != nil {
			t.Fatal(err)
		}
	}
	in, err := workflow.ResolveInputs(typ, with, nil)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func (r run) env(in map[string]any) steps.Env {
	r.t.Helper()
	var fg forge.Forge = r.f
	env := steps.Env{
		Run:           steps.Run{ID: "run1", DryRun: r.dry},
		Step:          steps.Info{ID: "triage", Path: "steps[0]", Uses: StepType},
		Repository:    r.repo,
		RepositoryRef: "fake:oak/app",
		Forge:         fg,
		Item:          steps.Item{Subject: forge.IssueSubject(r.number)},
		Inputs:        in,
		Data:          map[string]any{},
	}
	if r.comment != "" {
		if cmd, ok := forge.ParseCommandFor(r.comment, forge.DefaultTrigger, r.f.Handle()); ok {
			env.Data["event"] = map[string]any{"command": map[string]any{"name": cmd.Name, "args": cmd.Args}}
		}
	}
	return env
}

// writers are the steps a test workflow has after its triage, as an author
// adds them in the designer: the writing steps first, then triage.post.
type writers struct {
	issueType, labels, assign bool
	// when is triage.post's when input, "" for its default.
	when string
	// noComment leaves triage.post out.
	noComment bool
	// between runs after the writing steps and before triage.post, as a
	// person changing the issue in between.
	between func()
}

var (
	commentOnly = writers{}
	allWriters  = writers{issueType: true, labels: true, assign: true}
)

// published is what a triage left on the forge, gathered from the steps that
// wrote it.
type published struct {
	body      string
	labels    []string
	assignees []string
	issueType string
	notes     []string
	posted    bool
	url       string
	// skipped is why triage.post left the comment out, "" when it did not.
	skipped string
	bug     bool
}

// publish runs the triage step's Finalize on a result and then the steps of
// w in order, each as its own step type, the way a workflow does.
func (r run) publish(opts string, w writers, raw string) (published, error) {
	r.t.Helper()
	env := r.env(inputs(r.t, opts))
	res, err := New("").Finalize(r.t.Context(), env, steps.AgentResult{Result: json.RawMessage(raw)})
	if err != nil {
		return published{}, err
	}
	return r.write(env, res, w), nil
}

// stored is a value as the engine stores a step's output and hands it to the
// next step: through JSON.
func stored(t *testing.T, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func noClaim() *steps.Claim {
	return steps.NewClaim(nil, func(context.Context, json.RawMessage) error { return nil })
}

func (r run) write(env steps.Env, res steps.Result, w writers) published {
	r.t.Helper()
	out := res.Outputs
	p := published{notes: slices.Clone(res.Preview.Notes), bug: out["type"] == featurekit.TypeBug}
	step := func(impl steps.ActionStep, id string, in map[string]any) (steps.Result, error) {
		e := env
		e.Step = steps.Info{ID: id, Path: "steps[" + id + "]"}
		e.Inputs = in
		got, err := impl.Run(r.t.Context(), e, noClaim())
		if err != nil {
			return got, err
		}
		if got.Preview != nil {
			p.notes = append(p.notes, got.Preview.Notes...)
			p.posted = p.posted || got.Preview.Posted
		}
		return got, nil
	}
	must := func(got steps.Result, err error) steps.Result {
		r.t.Helper()
		if err != nil {
			r.t.Fatal(err)
		}
		return got
	}
	// A missing output skips the step that needs it, as the engine does.
	if it, ok := out["issue_type"].(string); ok && w.issueType {
		p.issueType = must(step(forgeact.NewSetIssueType(), "issue_type", map[string]any{"issue_type": it, "only_if_unset": true})).Preview.IssueType
	}
	if w.labels {
		p.labels = must(step(forgeact.NewAddLabels(), "labels", map[string]any{"labels": toAny(out["labels"])})).Preview.Labels
	}
	if a, ok := out["assignee"].(string); ok && w.assign {
		p.assignees = must(step(forgeact.NewAssign(), "assign", map[string]any{"assignees": []any{a}, "only_if_unassigned": true})).Preview.Assignees
	}
	if w.between != nil {
		w.between()
	}
	if w.noComment {
		return p
	}
	in := map[string]any{"draft": stored(r.t, out["draft"]), "when": WhenAlways}
	if w.when != "" {
		in["when"] = w.when
	}
	got, err := step(NewPost(), "comment", in)
	var skip *steps.SkipError
	switch {
	case errors.As(err, &skip):
		p.skipped = skip.Reason
	case err != nil:
		r.t.Fatal(err)
	default:
		p.body, p.url = got.Preview.Body, got.Preview.URL
	}
	return p
}

func toAny(v any) []any {
	var out []any
	switch t := v.(type) {
	case []string:
		for _, s := range t {
			out = append(out, s)
		}
	case []any:
		out = t
	}
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// result is a triage result that tries everything the step must refuse:
// unknown labels, unassignable users, a mention, a fake marker.
func result(confidence float64) string {
	r := featurekit.TriageResult{
		Type: featurekit.TypeBug, Confidence: confidence,
		Summary: "Crash in the job runner; @alice and @org/team should look. <!-- oakassistant:bug_enrichment -->",
		Labels:  []string{"BUG", "area/jobs", "made-up", "wontfix", "docs"},
		Duplicates: []featurekit.TriageDuplicate{
			{Number: 1, Reason: "same panic"}, {Number: 999, Reason: "invented"},
		},
		SuspectedArea: []string{"internal/jobs/run.go", "../etc/passwd"},
		AssigneeCandidates: []featurekit.AssigneeCandidate{
			{Login: "alice", Reason: featurekit.ReasonRecentAuthor, Detail: "changed run.go last week, ping @alice"},
			{Login: "mallory", Reason: featurekit.ReasonOther},
			{Login: "@BOB", Reason: featurekit.ReasonAreaExpert},
		},
		MissingInformation: []string{"The exact version"},
	}
	raw, _ := json.Marshal(r)
	return string(raw)
}

func TestPrepare(t *testing.T) {
	f, repo := setup(t)
	f.SetDefaultBranch(repoA, forge.Branch{Name: "main", SHA: "cafe"})
	other := f.AddIssue(repoA, "dave", "Old crash", "")
	is := f.AddIssue(repoA, "alice", "Crash in jobs", "panic in run.go")
	f.AddComment(repoA, forge.IssueSubject(is.Number), "bob", "seen it too")
	if _, err := f.UpsertComment(t.Context(), repoA, forge.IssueSubject(is.Number), triageplan.Marker, "old triage"); err != nil {
		t.Fatal(err)
	}
	r := run{t: t, f: f, repo: repo, number: is.Number}
	env := r.env(inputs(t, `{"label_denylist":["WONTFIX"],"max_labels":2}`))
	p, err := New("").Prepare(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	if p.ToolSet != jobapi.ToolSetReadOnly || p.Refs.HeadSHA != "cafe" || p.Refs.HeadRef != "main" ||
		p.Subject.Kind != jobapi.SubjectIssue || p.Subject.Title != "Crash in jobs" || p.Mode != "" {
		t.Fatalf("prepared = %+v", p)
	}
	if len(p.Comments) != 1 || p.Comments[0].Author != "bob" {
		t.Errorf("comments = %+v (the bot's own must be left out)", p.Comments)
	}
	var in featurekit.TriageInputs
	if err := json.Unmarshal(p.Inputs, &in); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, l := range in.Labels {
		names = append(names, l.Name)
	}
	if !slices.Equal(names, []string{"bug", "Area/Jobs", "docs"}) || in.Labels[0].Description == "" || in.MaxLabels != 2 {
		t.Errorf("labels = %+v max %d", in.Labels, in.MaxLabels)
	}
	if !slices.Equal(in.Assignable, []string{"alice", "bob", "carol"}) || !strings.Contains(in.Codeowners, "@bob") {
		t.Errorf("assignable = %v codeowners %q", in.Assignable, in.Codeowners)
	}
	if len(in.RecentIssues) != 1 || in.RecentIssues[0].Number != other.Number {
		t.Errorf("recent issues = %+v (the issue itself must be left out)", in.RecentIssues)
	}

	f.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
	if _, err := New("").Prepare(t.Context(), env); !isSkip(err) {
		t.Errorf("closed issue: %v, want a skip", err)
	}
	r.dry = true
	if _, err := New("").Prepare(t.Context(), r.env(inputs(t, `{}`))); err != nil {
		t.Errorf("dry run on a closed issue: %v", err)
	}
	pull := env
	pull.Item.Subject = forge.PullSubject(is.Number)
	if _, err := New("").Prepare(t.Context(), pull); !isSkip(err) {
		t.Errorf("a pull request: %v, want a skip", err)
	}
}

func isSkip(err error) bool {
	var s *steps.SkipError
	return errors.As(err, &s)
}

func TestPrepareDepth(t *testing.T) {
	tests := []struct {
		name, opts, comment string
		want                string
		threshold           float64
	}{
		{"default is fast", `{}`, "", featurekit.DepthFast, 0.7},
		{"repository thorough", `{"depth":"thorough","min_confidence":0.8}`, "", featurekit.DepthThorough, 0.8},
		{"plain command keeps the repository's depth", `{}`, "/oak triage", featurekit.DepthFast, 0.7},
		{"thorough command", `{}`, "/oak triage thorough", featurekit.DepthThorough, 0.7},
		{"thorough command, any case and punctuation", `{"depth":"fast"}`, "/oak triage Thorough!", featurekit.DepthThorough, 0.7},
		{"other words are not thorough", `{}`, "/oak triage please", featurekit.DepthFast, 0.7},
		{"quoted thorough is not a command", `{}`, "> /oak triage thorough", featurekit.DepthFast, 0.7},
		{"thorough through the handle", `{}`, "@OakAssistant, triage thorough", featurekit.DepthThorough, 0.7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
			f.SetHandle("OakAssistant")
			f.SetDefaultBranch(repoA, forge.Branch{Name: "main", SHA: "cafe"})
			is := f.AddIssue(repoA, "alice", "Crash", "boom")
			r := run{t: t, f: f, repo: repo, number: is.Number, comment: tt.comment}
			p, err := New("").Prepare(t.Context(), r.env(inputs(t, tt.opts)))
			if err != nil {
				t.Fatal(err)
			}
			var in featurekit.TriageInputs
			if err := json.Unmarshal(p.Inputs, &in); err != nil {
				t.Fatal(err)
			}
			if in.Depth != tt.want || in.MinConfidence == nil || *in.MinConfidence != tt.threshold {
				t.Errorf("depth %q threshold %v, want %q %v", in.Depth, in.MinConfidence, tt.want, tt.threshold)
			}
		})
	}
}

func prepareInputs(t *testing.T, f *forgetest.Fake, repo forge.Repository, is forge.Issue, opts string) featurekit.TriageInputs {
	t.Helper()
	r := run{t: t, f: f, repo: repo, number: is.Number}
	p, err := New("").Prepare(t.Context(), r.env(inputs(t, opts)))
	if err != nil {
		t.Fatal(err)
	}
	var in featurekit.TriageInputs
	if err := json.Unmarshal(p.Inputs, &in); err != nil {
		t.Fatal(err)
	}
	return in
}

func TestPrepareLabelInstructions(t *testing.T) {
	f, repo := setup(t)
	is := f.AddIssue(repoA, "alice", "Crash", "boom")
	in := prepareInputs(t, f, repo, is, `{"label_instructions":{" AREA/jobs ":" When the job runner is involved. ","ghost":"no such label"},`+
		`"label_denylist":["docs"]}`)
	got := map[string]string{}
	for _, l := range in.Labels {
		got[l.Name] = l.Instructions
	}
	if got["Area/Jobs"] != "When the job runner is involved." || got["bug"] != "" || len(got) != 3 {
		t.Errorf("labels = %+v", in.Labels)
	}
}

func TestPrepareDuplicateSearch(t *testing.T) {
	f, repo := setup(t)
	old := f.AddIssue(repoA, "dave", "Old crash", "")
	closed := f.AddIssue(repoA, "dave", "Scheduler deadlock on restart", "")
	f.UpdateIssue(repoA, closed.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
	other := f.AddIssue(repoA, "dave", "Deadlock in the UI", "")
	is := f.AddIssue(repoA, "alice", "Scheduler deadlock when a node restarts", "")

	in := prepareInputs(t, f, repo, is, `{}`)
	want := []featurekit.IssueRef{{Number: closed.Number, Title: closed.Title, Closed: true}, {Number: other.Number, Title: other.Title},
		{Number: old.Number, Title: old.Title}}
	if !slices.Equal(in.RecentIssues, want) {
		t.Errorf("recent issues = %+v, want %+v", in.RecentIssues, want)
	}

	// The search and the label history are hints: their failures cost
	// nothing but the hints, unless the job's context ended.
	f.FailNext("SearchIssues", errors.New("search is rate limited"))
	f.FailNext("ListLabelEvents", forge.ErrForbidden)
	in = prepareInputs(t, f, repo, is, `{}`)
	if want := []featurekit.IssueRef{{Number: other.Number, Title: other.Title}, {Number: old.Number, Title: old.Title}}; !slices.Equal(in.RecentIssues, want) {
		t.Errorf("without the search: %+v, want %+v", in.RecentIssues, want)
	}
	for _, m := range []string{"SearchIssues", "ListLabelEvents"} {
		f.FailNext(m, context.DeadlineExceeded)
		r := run{t: t, f: f, repo: repo, number: is.Number}
		if _, err := New("").Prepare(t.Context(), r.env(inputs(t, `{}`))); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s timed out: %v", m, err)
		}
	}
}

func TestPrepareLabelHistory(t *testing.T) {
	f, repo := setup(t)
	labeled := f.AddIssue(repoA, "dave", "Docs typo", "")
	f.AddLabelAs(repoA, labeled.Number, "carol", "docs")
	f.AddLabelAs(repoA, labeled.Number, "carol", "wontfix") // denied below
	corrected := f.AddIssue(repoA, "dave", "Slow page", "")
	if err := f.AddLabels(t.Context(), repoA, forge.IssueSubject(corrected.Number), []string{"bug", "Area/Jobs"}); err != nil {
		t.Fatal(err)
	}
	f.RemoveLabelAs(repoA, corrected.Number, "carol", "bug")
	f.RemoveLabelAs(repoA, corrected.Number, "carol", "Area/Jobs")
	f.AddLabelAs(repoA, corrected.Number, "carol", "Area/Jobs") // put back: neither an example of a fix nor a correction
	pr := f.AddPull(repoA, forge.PullRequest{Author: forge.User{Login: "alice"}})
	if err := f.AddLabels(t.Context(), repoA, forge.PullSubject(pr.Number), []string{"docs"}); err != nil {
		t.Fatal(err)
	}
	is := f.AddIssue(repoA, "alice", "Crash", "")
	f.AddLabelAs(repoA, is.Number, "carol", "bug")

	in := prepareInputs(t, f, repo, is, `{"label_denylist":["wontfix"]}`)
	wantEx := []featurekit.LabelExample{{Number: corrected.Number, Title: "Slow page", Labels: []string{"Area/Jobs"}},
		{Number: labeled.Number, Title: "Docs typo", Labels: []string{"docs"}}}
	if !slices.EqualFunc(in.Examples, wantEx, func(a, b featurekit.LabelExample) bool {
		return a.Number == b.Number && a.Title == b.Title && slices.Equal(a.Labels, b.Labels)
	}) {
		t.Errorf("examples = %+v, want %+v", in.Examples, wantEx)
	}
	if want := []featurekit.LabelCorrection{{Number: corrected.Number, Title: "Slow page", Label: "bug"}}; !slices.Equal(in.Corrections, want) {
		t.Errorf("corrections = %+v, want %+v", in.Corrections, want)
	}
}

func TestPublishSanitizes(t *testing.T) {
	f, repo, is := publishSetup(t)
	r := run{t: t, f: f, repo: repo, number: is.Number}
	p, err := r.publish(`{"label_denylist":["wontfix"],"max_labels":2}`, commentOnly, result(0.9))
	if err != nil {
		t.Fatal(err)
	}
	notes := strings.Join(p.notes, "\n")
	for _, want := range []string{`"made-up": the repository has no such label`, `"wontfix": the repository's label allow or deny list`,
		`"docs": at most 2 labels`, `#999`, `"../etc/passwd"`, `"mallory": not assignable`} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q:\n%s", want, notes)
		}
	}
	body := p.body
	// Labels in the repository's spelling, logins as code spans.
	for _, want := range []string{"**Suggested labels:** `bug`, `Area/Jobs`", "#1: same panic", "`internal/jobs/run.go`", "- [ ] The exact version",
		"`bob` (code owner: owns internal/jobs/run.go)", "`alice` (recent author", "Suggestions only: nothing named here is set on the issue."} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "mallory") || strings.Contains(body, "#999") || strings.Contains(body, "made-up") {
		t.Errorf("dropped items reached the body:\n%s", body)
	}
	// No mention survives outside code: "@alice" becomes "@\u200balice".
	for _, m := range []string{"@alice", "@org/team", "@bob", "@BOB"} {
		if strings.Contains(body, m) {
			t.Errorf("body notifies %s:\n%s", m, body)
		}
	}
	if strings.Contains(body, "<!-- oakassistant") {
		t.Errorf("body carries a marker another feature would match:\n%s", body)
	}
	// Ranking: bob is a code owner of the suspected path and was named,
	// carol owns everything but only by the catch-all rule, which loses to
	// /internal/jobs/; alice comes in the model's order.
	if !strings.Contains(body, "- `bob`") || strings.Index(body, "`bob`") > strings.Index(body, "`alice` (") {
		t.Errorf("bob must rank first:\n%s", body)
	}
	if !p.bug {
		t.Errorf("a bug triage must offer the follow-up")
	}

	// Without writing steps nothing but the comment is written.
	for _, m := range []string{"AddLabels", "SetAssignees", "RemoveLabel", "SetIssueType"} {
		if n := f.Calls(m); n != 0 {
			t.Errorf("the comment alone called %s %d times", m, n)
		}
	}
	got, _ := f.GetIssue(t.Context(), repoA, is.Number)
	if len(got.Labels) != 0 || len(got.Assignees) != 0 {
		t.Errorf("issue changed without writing steps: %+v", got)
	}
	cs := f.Comments(repoA, forge.IssueSubject(is.Number))
	if len(cs) != 1 || cs[0].Author.Login != bot || !forge.HasMarker(cs[0].Body, triageplan.Marker) || !p.posted || p.url == "" {
		t.Fatalf("comments = %+v published %+v", cs, p)
	}

	// A rerun edits the comment in place.
	if _, err := r.publish(`{}`, commentOnly, result(0.5)); err != nil {
		t.Fatal(err)
	}
	cs = f.Comments(repoA, forge.IssueSubject(is.Number))
	if len(cs) != 1 || !strings.Contains(cs[0].Body, "confidence 50%") {
		t.Fatalf("after a rerun: %d comments: %+v", len(cs), cs)
	}
}

func TestPublishApply(t *testing.T) {
	tests := []struct {
		name          string
		confidence    float64
		opts          string
		assigned      []string
		wantLabels    []string
		wantAssignees []string
		note          string
	}{
		{"above threshold", 0.9, `{}`, nil, []string{"bug", "Area/Jobs", "wontfix"}, []string{"bob"}, `"docs": at most 3 labels`},
		{"below threshold", 0.6, `{}`, nil, nil, nil, "below the threshold of 70%"},
		{"own threshold", 0.6, `{"min_confidence":0.5}`, nil, []string{"bug", "Area/Jobs", "wontfix"}, []string{"bob"}, ""},
		{"assigned already", 0.9, `{}`, []string{"zed"}, []string{"bug", "Area/Jobs", "wontfix"}, []string{"zed"}, "assigned already"},
		{"denylist", 0.9, `{"label_denylist":["wontfix"]}`, nil, []string{"bug", "Area/Jobs", "docs"}, []string{"bob"}, ""},
		{"allowlist", 0.9, `{"label_allowlist":["docs"]}`, nil, []string{"docs"}, []string{"bob"}, ""},
		{"no labels", 0.9, `{"max_labels":0}`, nil, nil, []string{"bob"}, "at most 0 labels"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo, is := publishSetup(t)
			if tt.assigned != nil {
				f.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Assignees = tt.assigned })
			}
			r := run{t: t, f: f, repo: repo, number: is.Number}
			p, err := r.publish(tt.opts, allWriters, result(tt.confidence))
			if err != nil {
				t.Fatal(err)
			}
			got, _ := f.GetIssue(t.Context(), repoA, is.Number)
			if !slices.Equal(got.Labels, nonNil(tt.wantLabels)) || !slices.Equal(p.labels, tt.wantLabels) {
				t.Errorf("labels = %v (preview %v), want %v", got.Labels, p.labels, tt.wantLabels)
			}
			wantSet := tt.wantAssignees
			if tt.assigned != nil {
				wantSet = nil
			}
			if !slices.Equal(got.Assignees, nonNil(tt.wantAssignees)) || !slices.Equal(p.assignees, wantSet) {
				t.Errorf("assignees = %v (preview %v), want %v", got.Assignees, p.assignees, tt.wantAssignees)
			}
			if tt.note != "" && !strings.Contains(strings.Join(p.notes, "\n")+p.body, tt.note) {
				t.Errorf("notes %q and body lack %q", p.notes, tt.note)
			}
			if n := len(f.Comments(repoA, forge.IssueSubject(is.Number))); n != 1 {
				t.Errorf("comments = %d", n)
			}
		})
	}
}

// TestCommentIsTrue: the comment says a label, the assignee or the issue type
// is set only when the issue has it when the comment is posted, whichever
// writing steps the workflow has, whatever the forge refused and whatever a
// person changed in between.
func TestCommentIsTrue(t *testing.T) {
	const (
		allOn    = "**Labels:** `bug`, `Area/Jobs`, `wontfix`"
		assigned = "**Assigned `bob`. Candidates:**"
		typed    = "issue type set to `Bug`"
		lowConf  = "The confidence is below this workflow's threshold of 70%."
		nothing  = "Suggestions only: nothing named here is set on the issue."
	)
	tests := []struct {
		name       string
		w          writers
		confidence float64
		refuse     bool
		// between changes the issue after the writing steps.
		between func(f *forgetest.Fake, n int)
		has     []string
		lacks   []string
	}{
		{"every writing step", allWriters, 0.9, false, nil,
			[]string{allOn, assigned, typed}, []string{"Suggested labels", "Who could look", lowConf, nothing}},
		{"no writing step", commentOnly, 0.9, false, nil,
			[]string{"**Suggested labels:** `bug`, `Area/Jobs`, `wontfix`", "**Who could look at it:**", nothing},
			[]string{"**Labels:**", "Assigned", "issue type set", lowConf}},
		{"label step deleted", writers{issueType: true, assign: true}, 0.9, false, nil,
			[]string{"**Suggested labels:** `bug`, `Area/Jobs`, `wontfix`", assigned, typed}, []string{"**Labels:**", nothing}},
		{"assign step deleted", writers{issueType: true, labels: true}, 0.9, false, nil,
			[]string{allOn, "**Who could look at it:**", typed}, []string{"Assigned", nothing}},
		{"type step deleted", writers{labels: true, assign: true}, 0.9, false, nil,
			[]string{allOn, assigned}, []string{"issue type set", nothing}},
		{"type refused by the forge", allWriters, 0.9, true, nil,
			[]string{allOn, assigned}, []string{"issue type set", nothing}},
		{"label removed by a person in between", allWriters, 0.9, false,
			func(f *forgetest.Fake, n int) { f.RemoveLabelAs(repoA, n, "writer", "wontfix") },
			[]string{"**Labels:** `bug`, `Area/Jobs`\n", "**Suggested labels:** `wontfix`", assigned, typed}, []string{allOn}},
		{"assignee replaced by a person in between", allWriters, 0.9, false,
			func(f *forgetest.Fake, n int) {
				f.UpdateIssue(repoA, n, func(i *forge.Issue) { i.Assignees = []string{"zed"} })
			},
			[]string{allOn, "**Who could look at it:**", typed}, []string{"Assigned", nothing}},
		{"low confidence", allWriters, 0.5, false, nil,
			[]string{"**Suggested labels:** `bug`, `Area/Jobs`, `wontfix`", "**Who could look at it:**", lowConf, nothing},
			[]string{"**Labels:**", "Assigned", "issue type set"}},
		{"low confidence, a person labeled it", commentOnly, 0.5, false,
			func(f *forgetest.Fake, n int) { f.AddLabelAs(repoA, n, "writer", "bug") },
			[]string{"**Labels:** `bug`\n", "**Suggested labels:** `Area/Jobs`, `wontfix`", lowConf}, []string{nothing}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo, is := publishSetup(t)
			f.SetIssueTypes(repoA, forge.IssueType{Name: "Bug"})
			if tt.refuse {
				f.FailNext("SetIssueType", forge.ErrForbidden)
			}
			w := tt.w
			if tt.between != nil {
				w.between = func() { tt.between(f, is.Number) }
			}
			r := run{t: t, f: f, repo: repo, number: is.Number}
			p, err := r.publish(`{}`, w, result(tt.confidence))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tt.has {
				if !strings.Contains(p.body, want) {
					t.Errorf("body lacks %q:\n%s", want, p.body)
				}
			}
			for _, bad := range tt.lacks {
				if strings.Contains(p.body, bad) {
					t.Errorf("body has %q:\n%s", bad, p.body)
				}
			}
			if strings.Contains(p.body, "changed nothing") {
				t.Errorf("body claims what it cannot know:\n%s", p.body)
			}
		})
	}
}

func TestPublishDryRunWritesNothing(t *testing.T) {
	f, repo, is := publishSetup(t)
	r := run{t: t, f: f, repo: repo, number: is.Number, dry: true}
	p, err := r.publish(`{}`, allWriters, result(0.95))
	if err != nil {
		t.Fatal(err)
	}
	if p.posted || !slices.Equal(p.labels, []string{"bug", "Area/Jobs", "wontfix"}) || !slices.Equal(p.assignees, []string{"bob"}) ||
		!strings.Contains(p.body, "OakAssistant triage") {
		t.Fatalf("published = %+v", p)
	}
	// Nothing was set, so the preview of the comment does not say it was.
	if !strings.Contains(p.body, "**Suggested labels:**") || strings.Contains(p.body, "Assigned") ||
		!strings.Contains(strings.Join(p.notes, "\n"), "Dry run: the comment is only shown") {
		t.Errorf("dry run preview:\n%s\nnotes %q", p.body, p.notes)
	}
	for _, m := range []string{"UpsertComment", "AddLabels", "SetAssignees", "SetIssueType"} {
		if n := f.Calls(m); n != 0 {
			t.Errorf("dry run called %s", m)
		}
	}
}

func TestPublishRejects(t *testing.T) {
	f, repo, is := publishSetup(t)
	r := run{t: t, f: f, repo: repo, number: is.Number}
	for _, raw := range []string{`{"type":"bug"}x`, `{"type":"bug","extra":1}`} {
		if _, err := r.publish(`{}`, commentOnly, raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	env := r.env(inputs(t, `{}`))
	env.Item.Subject = forge.PullSubject(is.Number)
	if _, err := New("").Finalize(t.Context(), env, steps.AgentResult{Result: json.RawMessage(result(0.9))}); err == nil {
		t.Error("finalized on a pull request")
	}
}

func TestPublishFastTriage(t *testing.T) {
	f, repo, is := publishSetup(t)
	res := featurekit.TriageResult{Type: featurekit.TypeBug, Confidence: 0.92, Summary: "Looks like a bug (92%). Labels: bug.",
		Labels: []string{"bug"}, Duplicates: []featurekit.TriageDuplicate{}, SuspectedArea: []string{},
		AssigneeCandidates: []featurekit.AssigneeCandidate{}, MissingInformation: []string{},
		Decisions: &featurekit.Decisions{Model: "judge", Depth: featurekit.DepthFast, Threshold: 0.7}}
	raw, _ := json.Marshal(res)
	r := run{t: t, f: f, repo: repo, number: is.Number, dry: true}
	p, err := r.publish(`{}`, allWriters, string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.body, "Quick triage by a decision model. Comment `/oak triage thorough` for a look at the code.") ||
		strings.Contains(p.body, "Suspected area") || strings.Contains(p.body, "Who could look") || strings.Contains(p.body, "Looks like") ||
		!slices.Equal(p.labels, []string{"bug"}) || len(p.assignees) != 0 || !p.bug {
		t.Errorf("published = %+v", p)
	}
	res.Decisions.Depth = featurekit.DepthThorough
	raw, _ = json.Marshal(res)
	if p, _ := r.publish(`{}`, allWriters, string(raw)); strings.Contains(p.body, "Quick triage") || !strings.Contains(p.body, "Looks like a bug") {
		t.Errorf("a thorough triage says it was quick or lost its summary: %s", p.body)
	}
	res.Decisions.Depth = featurekit.DepthFast
	raw, _ = json.Marshal(res)
	env := r.env(inputs(t, `{}`))
	out, err := New("/bot").Finalize(t.Context(), env, steps.AgentResult{Result: raw})
	if err != nil {
		t.Fatal(err)
	}
	d, err := triageplan.DecodeDraft(stored(t, out.Outputs["draft"]))
	if body := triageplan.Render(d, is); err != nil || !strings.Contains(body, "`/bot triage thorough`") {
		t.Errorf("the footer ignores the trigger: %s %v", body, err)
	}
}

// TestPublishApplyDecidedLabels covers a triage whose labels the decision
// model chose: a type probability below min_confidence must not hold back
// labels that each passed it, but it still keeps the assignee off and keeps
// labels the model rated below the threshold.
func TestPublishApplyDecidedLabels(t *testing.T) {
	tests := []struct {
		name       string
		decided    map[string]float64
		confidence float64
		wantLabels []string
		wantAssign []string
		body       []string
	}{
		{"type below threshold", map[string]float64{"bug": 0.91, "docs": 0.2}, 0.55, []string{"bug"}, nil,
			[]string{"**Labels:** `bug`", "below this workflow's threshold of 70%", "**Who could look at it:**"}},
		{"label below threshold", map[string]float64{"bug": 0.6}, 0.55, nil, nil,
			[]string{"**Suggested labels:** `bug`", "below this workflow's threshold of 70%"}},
		{"no decisions", nil, 0.55, nil, nil, []string{"**Suggested labels:** `bug`", "below this workflow's threshold of 70%"}},
		{"confident", map[string]float64{"bug": 0.91}, 0.9, []string{"bug"}, []string{"alice"}, []string{"**Labels:** `bug`", "Assigned `alice`"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo, is := publishSetup(t)
			res := featurekit.TriageResult{Type: featurekit.TypeBug, Confidence: tt.confidence, Summary: "s",
				Labels: []string{"bug"}, Duplicates: []featurekit.TriageDuplicate{}, SuspectedArea: []string{},
				AssigneeCandidates: []featurekit.AssigneeCandidate{{Login: "alice", Reason: featurekit.ReasonOther}},
				MissingInformation: []string{}}
			if tt.decided != nil {
				res.Decisions = &featurekit.Decisions{Model: "judge", Depth: featurekit.DepthThorough, Threshold: 0.7, Labels: tt.decided}
			}
			raw, _ := json.Marshal(res)
			r := run{t: t, f: f, repo: repo, number: is.Number}
			p, err := r.publish(`{}`, allWriters, string(raw))
			if err != nil {
				t.Fatal(err)
			}
			got, _ := f.GetIssue(t.Context(), repoA, is.Number)
			if !slices.Equal(got.Labels, nonNil(tt.wantLabels)) || !slices.Equal(p.labels, tt.wantLabels) {
				t.Errorf("labels = %v (preview %v), want %v", got.Labels, p.labels, tt.wantLabels)
			}
			if !slices.Equal(got.Assignees, nonNil(tt.wantAssign)) {
				t.Errorf("assignees = %v, want %v", got.Assignees, tt.wantAssign)
			}
			for _, want := range tt.body {
				if !strings.Contains(p.body, want) {
					t.Errorf("body lacks %q:\n%s", want, p.body)
				}
			}
		})
	}
}

func TestPublishIssueType(t *testing.T) {
	std := []forge.IssueType{{Name: "Task"}, {Name: "Bug"}, {Name: "Feature"}}
	tests := []struct {
		name       string
		w          writers
		types      []forge.IssueType
		typ        string
		confidence float64
		existing   string
		want       string
		note       string
	}{
		{"bug", allWriters, std, featurekit.TypeBug, 0.9, "", "Bug", ""},
		{"chore is a task", allWriters, std, featurekit.TypeChore, 0.9, "", "Task", ""},
		{"custom names", allWriters, []forge.IssueType{{Name: "enhancement"}}, featurekit.TypeFeature, 0.9, "", "enhancement", ""},
		{"nothing fits", allWriters, std, featurekit.TypeQuestion, 0.9, "", "", `triage type "question"`},
		{"no types", allWriters, nil, featurekit.TypeBug, 0.9, "", "", ""},
		{"kept", allWriters, std, featurekit.TypeBug, 0.9, "Feature", "Feature", `type "Feature" already`},
		{"same already", allWriters, std, featurekit.TypeBug, 0.9, "Bug", "Bug", ""},
		{"below threshold", allWriters, std, featurekit.TypeBug, 0.5, "", "", ""},
		{"no type step", commentOnly, std, featurekit.TypeBug, 0.9, "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo, is := publishSetup(t)
			f.SetIssueTypes(repoA, tt.types...)
			if tt.existing != "" {
				f.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Type = tt.existing })
			}
			var res featurekit.TriageResult
			_ = json.Unmarshal([]byte(result(tt.confidence)), &res)
			res.Type = tt.typ
			raw, _ := json.Marshal(res)
			r := run{t: t, f: f, repo: repo, number: is.Number}
			p, err := r.publish(`{}`, tt.w, string(raw))
			if err != nil {
				t.Fatal(err)
			}
			got, _ := f.GetIssue(t.Context(), repoA, is.Number)
			if got.Type != tt.want {
				t.Errorf("issue type = %q, want %q", got.Type, tt.want)
			}
			set := tt.want != "" && tt.existing == ""
			if (p.issueType != "") != set || strings.Contains(p.body, "issue type set to `"+tt.want+"`") != set {
				t.Errorf("published type %q, body:\n%s", p.issueType, p.body)
			}
			if tt.note != "" && !strings.Contains(strings.Join(p.notes, "\n"), tt.note) {
				t.Errorf("notes %q lack %q", p.notes, tt.note)
			}
			if tt.confidence < 0.7 {
				if n := f.Calls("ListIssueTypes"); n != 0 {
					t.Errorf("ListIssueTypes called %d times below the threshold", n)
				}
			}
		})
	}
}

// TestPublishIssueTypeRefused: when the forge refuses the type, the write step
// notes it and does not fail, the labels are still set, and the comment,
// worded after it from the issue, does not claim the type.
func TestPublishIssueTypeRefused(t *testing.T) {
	f, repo, is := publishSetup(t)
	f.SetIssueTypes(repoA, forge.IssueType{Name: "Bug"})
	f.FailNext("SetIssueType", forge.ErrForbidden)
	r := run{t: t, f: f, repo: repo, number: is.Number}
	p, err := r.publish(`{}`, allWriters, result(0.9))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := f.GetIssue(t.Context(), repoA, is.Number)
	if got.Type != "" || p.issueType != "" || len(got.Labels) == 0 || strings.Contains(p.body, "issue type set") ||
		!strings.Contains(strings.Join(p.notes, "\n"), `did not accept the issue type "Bug"`) {
		t.Errorf("issue %+v published %+v", got, p)
	}
}

func TestPublishDuplicates(t *testing.T) {
	f, repo, is := publishSetup(t) // #1 open, #2 the subject
	closed := f.AddIssue(repoA, "dave", "Crash on start", "")
	f.UpdateIssue(repoA, closed.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
	pr := f.AddPull(repoA, forge.PullRequest{Author: forge.User{Login: "alice"}})
	var res featurekit.TriageResult
	_ = json.Unmarshal([]byte(result(0.9)), &res)
	res.Duplicates = []featurekit.TriageDuplicate{{Number: closed.Number, Reason: "fixed already"}, {Number: pr.Number, Reason: "a pull"},
		{Number: is.Number, Reason: "itself"}, {Number: 999, Reason: "invented"}, {Number: 1, Reason: "same panic"}, {Number: 1, Reason: "again"}}
	raw, _ := json.Marshal(res)
	r := run{t: t, f: f, repo: repo, number: is.Number, dry: true}
	p, err := r.publish(`{}`, commentOnly, string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if want := "**Possible duplicates:**\n- #3 (closed): fixed already\n- #1: same panic\n\n"; !strings.Contains(p.body, want) {
		t.Errorf("body lacks %q:\n%s", want, p.body)
	}
	notes := strings.Join(p.notes, "\n")
	for _, want := range []string{"#4: the repository has no such issue", "#2: it is the issue itself", "#999: the repository has no such issue"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q:\n%s", want, notes)
		}
	}

	// A lookup that fails for another reason fails the step, so it is
	// retried rather than dropping a real duplicate.
	f.FailNext("GetIssue", nil) // the subject
	f.FailNext("GetIssue", errors.New("forge is down"))
	if _, err := r.publish(`{}`, commentOnly, string(raw)); err == nil {
		t.Error("a failed duplicate lookup was ignored")
	}
}

func TestPublishNeedsInfo(t *testing.T) {
	const line = "Labeled `needs-info` until the report is complete."
	tests := []struct {
		name       string
		w          writers
		opts       string
		typ        string
		confidence float64
		labels     []string
		missing    []string
		decided    map[string]float64
		repoLacks  bool
		onIssue    bool
		want       []string
		line       bool
		note       string
	}{
		{"set", allWriters, `{"needs_info_label":"Needs-Info"}`, featurekit.TypeBug, 0.9, []string{"bug"}, []string{"Version"}, nil,
			false, false, []string{"bug", "needs-info"}, true, ""},
		{"option off", allWriters, `{}`, featurekit.TypeBug, 0.9, []string{"bug"}, []string{"Version"}, nil,
			false, false, []string{"bug"}, false, ""},
		{"no label step", commentOnly, `{"needs_info_label":"needs-info"}`, featurekit.TypeBug, 0.9, []string{"bug"}, []string{"Version"}, nil,
			false, false, nil, false, ""},
		{"not a bug", allWriters, `{"needs_info_label":"needs-info"}`, featurekit.TypeFeature, 0.9, []string{"docs"}, []string{"Version"}, nil,
			false, false, []string{"docs"}, false, ""},
		{"nothing missing", allWriters, `{"needs_info_label":"needs-info"}`, featurekit.TypeBug, 0.9, []string{"bug"}, []string{" "}, nil,
			false, false, []string{"bug"}, false, ""},
		{"not confident", allWriters, `{"needs_info_label":"needs-info"}`, featurekit.TypeBug, 0.5, []string{"bug"}, []string{"Version"}, nil,
			false, false, nil, false, ""},
		{"not confident, missing decided", allWriters, `{"needs_info_label":"needs-info"}`, featurekit.TypeBug, 0.5, []string{"bug"},
			[]string{"Version"}, map[string]float64{"Version": 0.8}, false, false, []string{"needs-info"}, true, ""},
		{"not confident, missing unlikely", allWriters, `{"needs_info_label":"needs-info"}`, featurekit.TypeBug, 0.5, []string{"bug"},
			[]string{"Version"}, map[string]float64{"Version": 0.6}, false, false, nil, false, ""},
		{"repository lacks it", allWriters, `{"needs_info_label":"needs-info"}`, featurekit.TypeBug, 0.9, []string{"bug"}, []string{"Version"}, nil,
			true, false, []string{"bug"}, false, `"needs-info" is not a label of the repository`},
		{"past max_labels and the denylist", allWriters, `{"needs_info_label":"needs-info","max_labels":1,"label_denylist":["needs-info"]}`,
			featurekit.TypeBug, 0.9, []string{"bug", "docs"}, []string{"Version"}, nil, false, false, []string{"bug", "needs-info"}, true, ""},
		{"on the issue already", allWriters, `{"needs_info_label":"needs-info"}`, featurekit.TypeBug, 0.9, []string{"bug"}, []string{"Version"}, nil,
			false, true, []string{"bug"}, true, ""},
		{"on the issue already, no label step", commentOnly, `{"needs_info_label":"needs-info"}`, featurekit.TypeBug, 0.9, []string{"bug"},
			[]string{"Version"}, nil, false, true, nil, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo, is := publishSetup(t)
			if !tt.repoLacks {
				f.SetLabels(repoA, forge.Label{Name: "bug"}, forge.Label{Name: "docs"}, forge.Label{Name: "needs-info"})
			}
			if tt.onIssue {
				f.AddLabelAs(repoA, is.Number, "carol", "needs-info")
			}
			res := featurekit.TriageResult{Type: tt.typ, Confidence: tt.confidence, Summary: "s", Labels: tt.labels,
				Duplicates: []featurekit.TriageDuplicate{}, SuspectedArea: []string{}, AssigneeCandidates: []featurekit.AssigneeCandidate{},
				MissingInformation: tt.missing}
			if tt.decided != nil {
				res.Decisions = &featurekit.Decisions{Model: "judge", Depth: featurekit.DepthThorough, Threshold: 0.7, Missing: tt.decided}
			}
			raw, _ := json.Marshal(res)
			r := run{t: t, f: f, repo: repo, number: is.Number}
			p, err := r.publish(tt.opts, tt.w, string(raw))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(p.labels, tt.want) {
				t.Errorf("labels = %v, want %v", p.labels, tt.want)
			}
			got, _ := f.GetIssue(t.Context(), repoA, is.Number)
			if tt.w.labels && !tt.onIssue && !slices.Equal(got.Labels, nonNil(tt.want)) {
				t.Errorf("issue labels = %v, want %v", got.Labels, tt.want)
			}
			if strings.Contains(p.body, line) != tt.line {
				t.Errorf("body has the needs-info line: %v, want %v:\n%s", !tt.line, tt.line, p.body)
			}
			if tt.note != "" && !strings.Contains(strings.Join(p.notes, "\n"), tt.note) {
				t.Errorf("notes %q lack %q", p.notes, tt.note)
			}
			if f.Calls("RemoveLabel") != 0 {
				t.Error("a label was removed")
			}
		})
	}
}

// TestPostWhen: when_needed posts what the issue does not show by itself,
// and also when it shows nothing of the triage; always always posts; a
// workflow that never wants the comment has no triage.post at all.
func TestPostWhen(t *testing.T) {
	type variant int
	const (
		labelsOnly variant = iota
		duplicates
		missing
		held
		onAlready
		empty
	)
	tests := []struct {
		name    string
		w       writers
		variant variant
		dryRun  bool
		// existing is an earlier triage comment on the issue.
		existing bool
		// posted is whether anything was written to the forge.
		posted bool
		labels []string
		// skipped is part of why the comment was left out; "" when it was
		// posted (or rendered, in a dry run).
		skipped string
	}{
		{"always, labels written", allWriters, labelsOnly, false, false, true, []string{"bug"}, ""},
		{"default, labels written", writers{labels: true, when: ""}, labelsOnly, false, false, true, []string{"bug"}, ""},
		{"when_needed, labels written", writers{labels: true, when: WhenNeeded}, labelsOnly, false, false, true, []string{"bug"},
			"posted only when needed"},
		{"when_needed, labels not written", writers{when: WhenNeeded}, labelsOnly, false, false, true, nil, ""},
		{"when_needed, duplicates", writers{labels: true, when: WhenNeeded}, duplicates, false, false, true, []string{"bug"}, ""},
		{"when_needed, missing information", writers{labels: true, when: WhenNeeded}, missing, false, false, true, []string{"bug"}, ""},
		{"when_needed, labels held back", writers{labels: true, when: WhenNeeded}, held, false, false, true, nil, ""},
		{"when_needed, label on already", writers{labels: true, when: WhenNeeded}, onAlready, false, false, false, nil, "posted only when needed"},
		{"when_needed, nothing to show", writers{labels: true, when: WhenNeeded}, empty, false, false, true, nil, ""},
		{"comment step deleted", writers{labels: true, noComment: true}, labelsOnly, false, false, true, []string{"bug"}, ""},
		{"comment step deleted keeps an earlier comment", writers{labels: true, noComment: true}, labelsOnly, false, true, true, []string{"bug"}, ""},
		{"dry run, when_needed", writers{labels: true, when: WhenNeeded}, labelsOnly, true, false, false, []string{"bug"}, ""},
		{"dry run, always", writers{labels: true}, labelsOnly, true, false, false, []string{"bug"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo, is := publishSetup(t)
			s := forge.IssueSubject(is.Number)
			if tt.existing {
				f.AddComment(repoA, s, bot, forge.MarkerText(triageplan.Marker)+"\nold triage")
			}
			res := featurekit.TriageResult{Type: featurekit.TypeBug, Confidence: 0.9, Summary: "s", Labels: []string{"bug"},
				Duplicates: []featurekit.TriageDuplicate{}, SuspectedArea: []string{}, AssigneeCandidates: []featurekit.AssigneeCandidate{},
				MissingInformation: []string{}}
			switch tt.variant {
			case duplicates:
				res.Duplicates = []featurekit.TriageDuplicate{{Number: 1, Reason: "same panic"}}
			case missing:
				res.MissingInformation = []string{"The exact version"}
			case held:
				res.Confidence = 0.5
			case onAlready:
				f.AddLabelAs(repoA, is.Number, "carol", "bug")
			case empty:
				res.Labels = []string{}
			case labelsOnly:
			}
			raw, _ := json.Marshal(res)
			r := run{t: t, f: f, repo: repo, number: is.Number, dry: tt.dryRun}
			p, err := r.publish(`{}`, tt.w, string(raw))
			if err != nil {
				t.Fatal(err)
			}
			if p.posted != tt.posted || (p.skipped != "") != (tt.skipped != "") || !strings.Contains(p.skipped, tt.skipped) {
				t.Errorf("posted %v skipped %q, want %v and %q", p.posted, p.skipped, tt.posted, tt.skipped)
			}
			commented := !tt.w.noComment && tt.skipped == ""
			if commented != strings.Contains(p.body, "OakAssistant triage") {
				t.Errorf("body = %q", p.body)
			}
			if !slices.Equal(p.labels, tt.labels) {
				t.Errorf("published labels = %v, want %v", p.labels, tt.labels)
			}
			if tt.dryRun {
				for _, m := range []string{"UpsertComment", "AddLabels", "SetAssignees", "SetIssueType"} {
					if n := f.Calls(m); n != 0 {
						t.Errorf("dry run called %s", m)
					}
				}
				return
			}
			if n := f.Calls("UpsertComment"); (n == 1) != commented {
				t.Errorf("UpsertComment called %d times, want the comment posted %v", n, commented)
			}
			cs := f.Comments(repoA, s)
			switch {
			case tt.existing:
				if len(cs) != 1 || !strings.HasSuffix(cs[0].Body, "\nold triage") {
					t.Errorf("the earlier comment changed: %+v", cs)
				}
			case commented && (len(cs) != 1 || p.url == ""):
				t.Errorf("comments = %+v url %q", cs, p.url)
			case !commented && (len(cs) != 0 || p.url != ""):
				t.Errorf("comments = %+v url %q", cs, p.url)
			}
		})
	}
}

// TestRefusedIssueTypeIsNotClaimed: the forge refuses the type (either way it
// says no). The comment must not say it was set, and a triage whose only
// change was that type shows nothing on the issue, so when_needed posts too.
func TestRefusedIssueTypeIsNotClaimed(t *testing.T) {
	for _, refusal := range []error{forge.ErrForbidden, forge.ErrInvalid} {
		for _, when := range []string{WhenAlways, WhenNeeded} {
			t.Run(refusal.Error()+"/"+when, func(t *testing.T) {
				f, repo, is := publishSetup(t)
				f.SetIssueTypes(repoA, forge.IssueType{Name: "Bug"})
				f.FailNext("SetIssueType", refusal)
				res := featurekit.TriageResult{Type: featurekit.TypeBug, Confidence: 0.9, Summary: "s",
					Duplicates: []featurekit.TriageDuplicate{}, SuspectedArea: []string{}, Labels: []string{},
					AssigneeCandidates: []featurekit.AssigneeCandidate{}, MissingInformation: []string{}}
				raw, _ := json.Marshal(res)
				r := run{t: t, f: f, repo: repo, number: is.Number}
				w := allWriters
				w.when = when
				p, err := r.publish(`{}`, w, string(raw))
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(p.body, "issue type set") || !strings.Contains(p.body, "**Type:** Bug") {
					t.Errorf("the comment claims the refused type:\n%s", p.body)
				}
				got, _ := f.GetIssue(t.Context(), repoA, is.Number)
				if got.Type != "" || p.issueType != "" {
					t.Errorf("type %q preview %q", got.Type, p.issueType)
				}
				if !p.posted || p.skipped != "" || len(f.Comments(repoA, forge.IssueSubject(is.Number))) != 1 {
					t.Errorf("posted %v skipped %q", p.posted, p.skipped)
				}
			})
		}
	}
}

// An issue that carries the triage comment is not triaged again by a trigger;
// one without it, a pull request and a failing forge are as they say.
func TestCheckStart(t *testing.T) {
	f, repo := setup(t)
	is := f.AddIssue(repoA, "erin", "Crash", "boom")
	s := forge.IssueSubject(is.Number)
	chk := func(subject forge.Subject) (string, error) {
		return New("").CheckStart(t.Context(), steps.StartCheck{Repository: repo, Forge: f, Subject: subject})
	}
	if why, err := chk(s); why != "" || err != nil {
		t.Errorf("a fresh issue: %q %v", why, err)
	}
	f.AddComment(repoA, s, "carol", forge.MarkerText(triageplan.Marker)+"\nnot the bot's")
	if why, err := chk(s); why != "" || err != nil {
		t.Errorf("a person's comment with the marker counts: %q %v", why, err)
	}
	if _, err := f.UpsertComment(t.Context(), repoA, s, triageplan.Marker, "triage"); err != nil {
		t.Fatal(err)
	}
	if why, err := chk(s); why == "" || err != nil {
		t.Errorf("a triaged issue: %q %v", why, err)
	}
	if why, err := chk(forge.PullSubject(is.Number)); why != "" || err != nil {
		t.Errorf("a pull request: %q %v", why, err)
	}
	f.FailNext("ListSubjectComments", errors.New("forge is down"))
	if _, err := chk(s); err == nil {
		t.Error("a failing forge was taken as no triage comment")
	}
}

// testCatalog is the catalog of this package's own blocks: the package
// cannot import internal/blocks, which imports it.
func testCatalog(t *testing.T) *workflow.Catalog {
	t.Helper()
	c, err := workflow.NewCatalog([]workflow.StepType{Block("").Type})
	if err != nil {
		t.Fatal(err)
	}
	return c
}
