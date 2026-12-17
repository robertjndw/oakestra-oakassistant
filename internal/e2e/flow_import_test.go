package e2e

import (
	"encoding/json"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/fixplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/legacyimport"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// The tests below write what the fixed features left in the database
// (repo_features, jobs of the owner "features", fix_runs) and run the
// import against the whole system, then go on with the forge.

func (f *flow) featureRow(feature, mode, options string) {
	f.t.Helper()
	if _, err := f.db.ExecContext(f.t.Context(), `INSERT INTO repo_features (repository_id, feature, mode, options, updated_at)
		VALUES (?, ?, ?, ?, 1)`, f.repo.ID, feature, mode, options); err != nil {
		f.t.Fatal(err)
	}
}

// legacyJob writes a job of the fixed features on s whose trigger key is
// key, and returns its id.
func (f *flow) legacyJob(feature string, s forge.Subject, key, state, phase string) string {
	f.t.Helper()
	id := store.NewID(store.PrefixJob)
	kind := "issue"
	if s.Pull {
		kind = "pull"
	}
	now := store.Millis(f.fake.Now())
	var finished any
	if state == "done" || state == "failed" || state == "cancelled" {
		finished = now
	}
	dedupe := strings.Join([]string{kind, f.repo.ConnectionID, repoA.FullName(), feature, strconv.Itoa(s.Number), key}, "|")
	if _, err := f.db.ExecContext(f.t.Context(), `INSERT INTO jobs (id, repository_id, feature, dedupe_key, number, state,
		state_since, created_at, updated_at, finished_at, subject_kind, subject_title, subject_url, mode, author, phase, owner)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'Old title', 'https://forge.test/x', 'apply', 'erin', ?, 'features')`,
		id, f.repo.ID, feature, dedupe, s.Number, state, now, now, now, finished, kind, phase); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// fixRunRow is a fix_runs row as the feature wrote it.
type fixRunRow struct {
	issue              int
	state              string
	plan               featurekit.FixPlan
	commentID          int64
	postedAt           time.Time
	approvedBy, branch string
	commit             string
	pr, rounds         int
	answered           []string
}

func (f *flow) fixRun(r fixRunRow) {
	f.t.Helper()
	plan := ""
	if r.state != "planning" {
		b, _ := json.Marshal(r.plan)
		plan = string(b)
	}
	answered, _ := json.Marshal(append([]string{}, r.answered...))
	now := store.Millis(f.fake.Now())
	if _, err := f.db.ExecContext(f.t.Context(), `INSERT INTO fix_runs (repository_id, issue, state, plan, plan_comment_id,
		plan_posted_at, approved_by, branch, commit_sha, pr_number, feedback_rounds, answered, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, f.repo.ID, r.issue, r.state, plan, r.commentID,
		store.Millis(r.postedAt), r.approvedBy, r.branch, r.commit, r.pr, r.rounds, string(answered), now, now); err != nil {
		f.t.Fatal(err)
	}
}

func (f *flow) importLegacy() legacyimport.Report {
	f.t.Helper()
	// The rows carry the forge's clock (plan_posted_at, the reactions'
	// times); the engine reads its own, which here starts at the forge's
	// so that a deadline counted from a posted plan is not long past.
	if f.skew.Load() == 0 {
		f.skew.Store(int64(time.Until(f.fake.Now())))
	}
	rep, err := legacyimport.Run(f.t.Context(), legacyimport.Options{DB: f.db, Repos: f.repos, Engine: f.eng,
		Logger: slog.New(slog.NewTextHandler(f.logs, nil)), Now: f.fake.Now})
	if err != nil {
		f.t.Fatal(err)
	}
	return rep
}

// newJobs are the jobs the engine queued, not the features' old ones.
func (f *flow) newJobs() []jobs.Job {
	var out []jobs.Job
	for _, j := range f.jobs() {
		if j.Owner != "features" {
			out = append(out, j)
		}
	}
	return out
}

// liveRuns are the runs that are not records of what the features did.
func (f *flow) liveRuns() []engine.Run {
	var out []engine.Run
	for _, r := range f.runs() {
		if !r.Imported {
			out = append(out, r)
		}
	}
	return out
}

var demoPlan = featurekit.FixPlan{Summary: "Print what main does.", Steps: []featurekit.FixStep{
	{Path: "main.go", Change: "Print a line."}, {Path: "fakefix_test.go", Change: "Test it."}}}

// postPlan puts the bot's plan comment on issue n, as fix_issue left it.
func (f *flow) postPlan(n int) forge.Comment {
	body := fixplan.PlanComment(demoPlan, fixplan.Footer("", fixplan.NextApprove, f.fake.Capabilities()))
	return f.fake.AddComment(repoA, forge.IssueSubject(n), "oak-bot[bot]", forge.WithMarker(fixMarker, body))
}

func TestImportSkipsWhatTheFeaturesHandled(t *testing.T) {
	f := newFlow(t, func(string, string) []agenttest.Turn { return nil }, flowOpts{})
	f.featureRow("pr_review", "apply", `{"auto_review":true}`)
	f.featureRow("issue_triage", "apply", `{}`)
	f.featureRow("bug_enrichment", "apply", `{}`)
	f.featureRow("fix_issue", "off", `{}`)
	f.fake.SetLabels(repoA, forge.Label{Name: "bug"})

	// What the features handled before the update, and whose events the
	// poller has not moved past yet: they come to the engine now.
	pull := f.fake.AddPull(repoA, forge.PullRequest{Title: "Feature", Author: forge.User{Login: "erin"}, HeadSHA: f.head})
	f.legacyJob("pr_review", forge.PullSubject(pull.Number), f.head, "done", "")
	bug := f.fake.AddIssue(repoA, "erin", "It crashes", "Always.")
	f.fake.UpdateIssue(repoA, bug.Number, func(i *forge.Issue) { i.Labels = []string{"bug"} })
	f.legacyJob("issue_triage", forge.IssueSubject(bug.Number), "auto", "done", "")
	f.legacyJob("bug_enrichment", forge.IssueSubject(bug.Number), "bug", "failed", "")
	fresh := f.fake.AddIssue(repoA, "erin", "A question", "How?")
	// A dry run and a manual run handle nothing.
	f.legacyJob("issue_triage", forge.IssueSubject(fresh.Number), "auto", "done", "")
	if _, err := f.db.ExecContext(t.Context(), `UPDATE jobs SET dry_run = 1 WHERE number = ?`, fresh.Number); err != nil {
		t.Fatal(err)
	}
	f.legacyJob("issue_triage", forge.IssueSubject(fresh.Number), "manual:1", "done", "")

	rep := f.importLegacy()
	if len(rep.Workflows) != 3 || rep.HandledItems != 3 || len(rep.Problems) != 0 {
		t.Fatalf("report = %+v", rep)
	}

	f.poll()
	live := f.liveRuns()
	if len(live) != 1 || live[0].Subject.Number != fresh.Number {
		t.Fatalf("runs after the poll = %+v", live)
	}
	// The same events again (a poller that could not move its cursor)
	// start nothing more.
	f.poll()
	if n := len(f.liveRuns()); n != 1 {
		t.Fatalf("runs after a second poll = %d", n)
	}
	// A new head is new work.
	f.fake.PushPull(repoA, pull.Number, "cafe")
	f.poll()
	if n := len(f.liveRuns()); n != 2 {
		t.Fatalf("runs after a push = %d", n)
	}
	// A person may run a failed enrichment again.
	f.fake.AddComment(repoA, forge.IssueSubject(bug.Number), "writer", "/oak enrich")
	f.poll()
	if n := len(f.liveRuns()); n != 3 {
		t.Fatalf("runs after /oak enrich = %d\nlog:\n%s", n, f.logs.String())
	}
}

func TestImportedFixRunAwaitingApproval(t *testing.T) {
	for _, how := range []string{"thumbs-up", "approve"} {
		t.Run(how, func(t *testing.T) {
			f := newFixFlow(t, flowOpts{})
			f.featureRow("fix_issue", "apply", `{}`)
			is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
			f.assign(is.Number)
			f.poll() // the feature saw the assignment
			plan := f.postPlan(is.Number)
			f.legacyJob("fix_issue", forge.IssueSubject(is.Number), string(forge.EventIssueAssigned)+":1", "done", featurekit.PhasePlan)
			f.fixRun(fixRunRow{issue: is.Number, state: "awaiting_approval", plan: demoPlan, commentID: plan.ID, postedAt: plan.CreatedAt})

			rep := f.importLegacy()
			if rep.WaitingRuns != 1 {
				t.Fatalf("report = %+v", rep)
			}
			run := f.only()
			if run.State != engine.StateWaiting {
				t.Fatalf("imported run = %+v", run)
			}
			f.settle()
			if n := len(f.newJobs()); n != 0 {
				t.Fatalf("jobs before the approval = %d", n)
			}
			// A reader approves nothing.
			f.fake.React(repoA, plan.ID, "reader", forge.ReactionThumbsUp)
			f.poll()
			f.settle()
			if n := len(f.newJobs()); n != 0 {
				t.Fatalf("jobs after a reader's thumbs-up = %d", n)
			}
			if how == "thumbs-up" {
				f.fake.React(repoA, plan.ID, "maintainer", forge.ReactionThumbsUp)
			} else {
				f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak approve")
			}
			f.poll()
			f.settle()
			byPhase := f.fixJobs()
			if len(byPhase[featurekit.PhaseImplement]) != 1 {
				t.Fatalf("jobs after the approval = %+v\nlog:\n%s", byPhase, f.logs.String())
			}
			f.doneJob(byPhase[featurekit.PhaseImplement][0])
			pulls := f.fake.OpenedPulls(repoA)
			if len(pulls) != 1 || pulls[0].HeadRef != fixBranch1 {
				t.Fatalf("opened pulls = %+v", pulls)
			}
			f.endsWith(is.Number, "Opened #"+strconv.Itoa(pulls[0].Number)+".")
			if len(f.runs()) != 1 {
				t.Fatalf("runs = %+v", f.runs())
			}
		})
	}
}

// openFixPull makes the state fix_issue left behind with a pull request
// open: a commit on the bot's branch, the pull request and the plan
// comment with its status.
func (f *flow) openFixPull(is forge.Issue) (forge.Comment, forge.PullRequest) {
	f.t.Helper()
	sha, err := commitInRepo(f.t.Context(), f.src, f.t.TempDir(), forgetest.FakeCommit{Parent: f.base, Branch: fixBranch1,
		Message: "fix: handle the reported case", Changed: []forge.FileChange{{Path: "main.go", Mode: "100644",
			Content: []byte("package main\n\n" + agenttest.DemoFixLine)}}})
	if err != nil {
		f.t.Fatal(err)
	}
	f.fake.SetBranch(repoA, fixBranch1, sha)
	pr := f.fake.AddPull(repoA, forge.PullRequest{Title: "fix: handle the reported case", Body: "Closes #1\n",
		Author: forge.User{Login: "oak-bot[bot]"}, HeadSHA: sha, BaseSHA: f.base, HeadRef: fixBranch1, Draft: true})
	body := fixplan.PlanComment(demoPlan, fixplan.StatusOpened(pr.Number))
	plan := f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "oak-bot[bot]", forge.WithMarker(fixMarker, body))
	f.legacyJob("fix_issue", forge.IssueSubject(is.Number), string(forge.EventIssueAssigned)+":1", "done", featurekit.PhasePlan)
	return plan, pr
}

func TestImportedFixRunPullOpen(t *testing.T) {
	setup := func(t *testing.T, state string, rounds int) (*flow, forge.Issue, forge.PullRequest, engine.Run) {
		f := newFixFlow(t, flowOpts{})
		f.featureRow("fix_issue", "apply", `{"max_feedback_rounds":2}`)
		is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
		f.assign(is.Number)
		f.poll()
		plan, pr := f.openFixPull(is)
		// The round the feature answered: its item is not answered again.
		old := f.fake.AddFeedback(repoA, pr.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maintainer",
			Body: "Old remark.", Path: "main.go", Line: 1})
		f.fixRun(fixRunRow{issue: is.Number, state: state, plan: demoPlan, commentID: plan.ID, postedAt: plan.CreatedAt,
			approvedBy: "maintainer", branch: fixBranch1, commit: pr.HeadSHA, pr: pr.Number, rounds: rounds,
			answered: []string{fixplan.ItemID(string(forge.FeedbackInline), old.ID)}})
		rep := f.importLegacy()
		if rep.WaitingRuns != 1 || len(rep.Problems) != 0 {
			t.Fatalf("report = %+v", rep)
		}
		run := f.only()
		f.poll()
		f.settle()
		if n := len(f.newJobs()); n != 0 {
			t.Fatalf("jobs right after the import = %d\nlog:\n%s", n, f.logs.String())
		}
		return f, is, pr, run
	}

	t.Run("feedback then stop", func(t *testing.T) {
		f, is, pr, run := setup(t, "pr_open", 1)
		f.fake.AddFeedback(repoA, pr.Number, forge.Feedback{Kind: forge.FeedbackReview, Author: "maintainer",
			State: forge.ReviewChangesRequested, Body: "Is a test file needed?"})
		f.poll()
		f.settle()
		byPhase := f.fixJobs()
		if len(byPhase[featurekit.PhaseFeedback]) != 1 {
			t.Fatalf("jobs after the review = %+v\nlog:\n%s", byPhase, f.logs.String())
		}
		f.doneJob(byPhase[featurekit.PhaseFeedback][0])
		if fbPrompt := strings.Join(f.prompts(featurekit.PhaseFeedback), "\n"); strings.Contains(fbPrompt, "Old remark.") {
			t.Error("the answered remark was asked again")
		}
		commits := f.fake.Commits(repoA)
		if len(commits) != 1 || commits[0].Branch != fixBranch1 {
			t.Fatalf("commits after feedback = %+v", commits)
		}
		// The second published round reaches max_feedback_rounds 2: the
		// next feedback hands over.
		f.fake.AddFeedback(repoA, pr.Number, forge.Feedback{Kind: forge.FeedbackReview, Author: "maintainer",
			State: forge.ReviewChangesRequested, Body: "And one more."})
		f.poll()
		f.settle()
		if n := len(f.fixJobs()[featurekit.PhaseFeedback]); n != 1 {
			t.Fatalf("feedback jobs after the hand-over = %d", n)
		}
		if !slices.ContainsFunc(f.fake.Comments(repoA, forge.PullSubject(pr.Number)), func(c forge.Comment) bool {
			return strings.Contains(c.Body, "2 rounds")
		}) {
			t.Errorf("no hand-over comment:\n%s", f.logs.String())
		}
		f.fake.AddComment(repoA, forge.PullSubject(pr.Number), "maintainer", "/oak stop")
		f.poll()
		f.settle()
		f.wantRun(run, engine.StateCancelled)
		if body := f.planComment(is.Number).Body; !strings.Contains(body, "Stopped by `maintainer`.") {
			t.Errorf("plan comment after the stop:\n%s", body)
		}
	})

	for _, merged := range []bool{true, false} {
		t.Run("merged "+map[bool]string{true: "yes", false: "no"}[merged], func(t *testing.T) {
			f, is, pr, run := setup(t, "handed_over", 2)
			// Feedback after the hand-over starts nothing.
			f.fake.AddFeedback(repoA, pr.Number, forge.Feedback{Kind: forge.FeedbackReview, Author: "maintainer",
				State: forge.ReviewChangesRequested, Body: "Please go on."})
			f.poll()
			f.settle()
			if n := len(f.newJobs()); n != 0 {
				t.Fatalf("jobs after feedback on a handed-over run = %d", n)
			}
			f.fake.UpdatePull(repoA, pr.Number, func(p *forge.PullRequest) { p.State, p.Merged = forge.StateClosed, merged })
			f.poll()
			f.settle()
			f.wantRun(run, engine.StateDone)
			want := fixplan.StatusClosed("", pr.Number)
			if merged {
				want = fixplan.StatusMerged(pr.Number)
			}
			f.endsWith(is.Number, want)
		})
	}
}

func TestImportEndsFixRunsThatWereWorking(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	f.featureRow("fix_issue", "apply", `{}`)
	planning := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Nothing at all.")
	building := f.fake.AddIssue(repoA, "erin", "Main does too little", "Almost nothing.")
	f.assign(planning.Number)
	f.assign(building.Number)
	f.poll()
	planJob := f.legacyJob("fix_issue", forge.IssueSubject(planning.Number), string(forge.EventIssueAssigned)+":1", "running", featurekit.PhasePlan)
	f.fixRun(fixRunRow{issue: planning.Number, state: "planning"})
	plan := f.postPlan(building.Number)
	f.legacyJob("fix_issue", forge.IssueSubject(building.Number), string(forge.EventIssueAssigned)+":2", "done", featurekit.PhasePlan)
	implJob := f.legacyJob("fix_issue", forge.IssueSubject(building.Number), "implement:1", "queued", featurekit.PhaseImplement)
	f.fixRun(fixRunRow{issue: building.Number, state: "implementing", plan: demoPlan, commentID: plan.ID, postedAt: plan.CreatedAt,
		approvedBy: "maintainer"})

	// The forge is down for the first try of the status.
	f.fake.FailNext("UpsertComment", forge.ErrUnavailable)
	f.fake.FailNext("UpsertComment", forge.ErrUnavailable)
	rep := f.importLegacy()
	if rep.EndedRuns != 2 || rep.CancelledJobs != 2 {
		t.Fatalf("report = %+v", rep)
	}
	for _, id := range []string{planJob, implJob} {
		j, err := f.m.Get(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if j.State != jobs.StateCancelled || !strings.Contains(j.Error, "workflows") {
			t.Errorf("job %s = %s %q", id, j.State, j.Error)
		}
	}
	// The status is retried with backoff until the forge answers.
	for range 8 {
		f.settle()
		f.skew.Add(int64(5 * time.Minute))
	}
	f.settle()
	if body := f.planComment(planning.Number).Body; !strings.Contains(body, "No plan: OakAssistant was updated while it was writing this plan.") ||
		!strings.Contains(body, "/oak fix") {
		t.Errorf("planning issue comment:\n%s", body)
	}
	if body := f.planComment(building.Number).Body; !strings.Contains(body, "No pull request: OakAssistant was updated while it was writing the change.") ||
		!strings.Contains(body, "Print a line.") {
		t.Errorf("implementing issue comment:\n%s", body)
	}
	for _, r := range f.runs() {
		if r.State != engine.StateCancelled || r.FinallyState != "done" {
			t.Errorf("run %+v", r)
		}
	}
	// A rerun of the import changes nothing.
	again := f.importLegacy()
	if again.At != rep.At {
		t.Errorf("the import ran twice")
	}
	f.settle()
	if n := len(f.fake.Comments(repoA, forge.IssueSubject(planning.Number))); n != 1 {
		t.Errorf("comments on the planning issue = %d", n)
	}
}
