package review

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/reviewfmt"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

var repoA = forge.Repo{Owner: "oak", Name: "app"}

const bot = "oak-bot[bot]"

func setup(t *testing.T) (*forgetest.Fake, forge.Repository) {
	t.Helper()
	f := forgetest.New(bot)
	f.AddRepo(repoA)
	f.SetPermission(repoA, "writer", forge.PermissionWrite)
	f.SetPermission(repoA, "reader", forge.PermissionRead)
	return f, forge.Repository{ID: "r1", ConnectionID: "c1", Repo: repoA}
}

func addPull(f *forgetest.Fake, p forge.PullRequest) forge.PullRequest {
	if p.Author.Login == "" {
		p.Author = forge.User{Login: "alice"}
	}
	pr := f.AddPull(repoA, p)
	f.SetDiff(repoA, pr.Number, forge.Diff{Files: []forge.FilePatch{{Path: "main.go", Status: forge.FileModified,
		Additions: 3, Patch: "@@ -0,0 +1,3 @@\n+package main\n+func a() {}\n+func b() {}"}}})
	return pr
}

// inputs resolves a step's inputs as the engine does: written values, then
// the catalog's defaults.
func inputs(t *testing.T, uses string, with, data map[string]any) map[string]any {
	t.Helper()
	typ, ok := testCatalog(t).Step(uses)
	if !ok {
		t.Fatalf("no step type %s", uses)
	}
	in, err := workflow.ResolveInputs(typ, with, data)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

// stepEnv is the Env of a step on pull request pr.
func stepEnv(f forge.Forge, repo forge.Repository, pr forge.PullRequest, uses string, in map[string]any) steps.Env {
	return steps.Env{Run: steps.Run{ID: "run1"}, Step: steps.Info{ID: "s", Uses: uses, Attempt: 1}, Repository: repo, Forge: f,
		Target: repo, TargetForge: f, Item: steps.Item{Subject: forge.PullSubject(pr.Number), Data: map[string]any{"head_sha": pr.HeadSHA}},
		Inputs: in, Now: time.Now}
}

// valueMap is the review output of a review step for raw, about head.
func valueMap(t *testing.T, raw, head string) map[string]any {
	t.Helper()
	var r featurekit.ReviewResult
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		t.Fatal(err)
	}
	if r.Findings == nil {
		r.Findings = []featurekit.ReviewFinding{}
	}
	b, err := json.Marshal(Value{Verdict: r.Verdict, Summary: r.Summary, Findings: r.Findings, HeadSHA: head})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// claims is the step row's claim, kept between tries.
type claims struct {
	raw  json.RawMessage
	save func() error
}

func (c *claims) claim() *steps.Claim {
	return steps.NewClaim(c.raw, func(_ context.Context, raw json.RawMessage) error {
		if c.save != nil {
			if err := c.save(); err != nil {
				return err
			}
		}
		c.raw = raw
		return nil
	})
}

// post runs review.post on pr with the review value rv and the inputs
// with; request_changes is on unless with says otherwise, as in the
// catalog.
func post(t *testing.T, f forge.Forge, repo forge.Repository, pr forge.PullRequest, rv any, with map[string]any, dry bool) (steps.Result, error) {
	t.Helper()
	return postWith(t, f, repo, pr, rv, with, dry, &claims{})
}

func postWith(t *testing.T, f forge.Forge, repo forge.Repository, pr forge.PullRequest, rv any, with map[string]any, dry bool, c *claims) (steps.Result, error) {
	t.Helper()
	w := map[string]any{"review": "{{ steps.review.result }}"}
	maps.Copy(w, with)
	in := inputs(t, PostStep, w, map[string]any{"steps": map[string]any{"review": map[string]any{"result": rv}}})
	env := stepEnv(f, repo, pr, PostStep, in)
	env.Run.DryRun = dry
	return NewPost().Run(t.Context(), env, c.claim())
}

func mustPost(t *testing.T, f forge.Forge, repo forge.Repository, pr forge.PullRequest, rv any, with map[string]any, dry bool) steps.Result {
	t.Helper()
	res, err := post(t, f, repo, pr, rv, with, dry)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func isFail(err error) bool {
	_, ok := errors.AsType[*steps.FailError](err)
	return ok
}

func isSkip(err error) bool {
	_, ok := errors.AsType[*steps.SkipError](err)
	return ok
}

func TestPrepare(t *testing.T) {
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{IsFork: true, Body: "Fixes the thing."})
	prevResult := `{"verdict":"comment","summary":"old round","findings":[]}`
	env := stepEnv(f, repo, pr, ReviewStep, inputs(t, ReviewStep, map[string]any{"instructions": "  Focus on error handling.\n  "}, nil))
	env.Previous = &steps.Previous{RunID: "run0", Outputs: map[string]any{"result": valueMap(t, prevResult, "older")}}
	p, err := NewReview().Prepare(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	if p.ToolSet != jobapi.ToolSetReadOnly {
		t.Errorf("tool set = %q, a fork must never get run", p.ToolSet)
	}
	if p.Checkout != jobs.CheckoutForkHead {
		t.Errorf("checkout = %q, fork code stays fork_head so the run tool is never granted on it", p.Checkout)
	}
	if !p.Subject.Fork || p.Subject.Body != "Fixes the thing." || p.Refs.BaseSHA != pr.BaseSHA || p.Refs.HeadSHA != pr.HeadSHA {
		t.Errorf("prepared = %+v", p)
	}
	var in featurekit.ReviewInputs
	if err := json.Unmarshal(p.Inputs, &in); err != nil {
		t.Fatal(err)
	}
	if len(in.ChangedFiles) != 1 || in.Previous == nil || in.Previous.Result.Summary != "old round" || in.Previous.HeadSHA != "older" || !in.RequestChangesPosted {
		t.Errorf("inputs = %+v", in)
	}
	if in.Instructions != "Focus on error handling." {
		t.Errorf("instructions = %q, want the trimmed input", in.Instructions)
	}

	f.PushPull(repoA, pr.Number, "newer")
	if _, err := NewReview().Prepare(t.Context(), env); !isSkip(err) {
		t.Errorf("prepare after a new push: %v, want a skip", err)
	}
	f.UpdatePull(repoA, pr.Number, func(p *forge.PullRequest) { p.State = forge.StateClosed; p.HeadSHA = pr.HeadSHA })
	if _, err := NewReview().Prepare(t.Context(), env); !isSkip(err) {
		t.Errorf("prepare of a closed pull: %v, want a skip", err)
	}
	// A dry run reviews whatever the pull request is now.
	env.Run.DryRun = true
	if _, err := NewReview().Prepare(t.Context(), env); err != nil {
		t.Errorf("prepare of a closed pull in a dry run: %v", err)
	}
}

func TestPrepareVariants(t *testing.T) {
	tests := []struct {
		name     string
		pull     forge.PullRequest
		with     map[string]any
		previous *steps.Previous
		checkout jobs.CheckoutRef
		posted   bool
		prevHead string // "" for no previous review in the prompt
	}{
		{"own branch, request_changes on", forge.PullRequest{}, nil, nil, jobs.CheckoutOwnHead, true, ""},
		{"request_changes off tells the model it only comments", forge.PullRequest{}, map[string]any{"request_changes": false}, nil,
			jobs.CheckoutOwnHead, false, ""},
		{"fork", forge.PullRequest{IsFork: true}, nil, nil, jobs.CheckoutForkHead, true, ""},
		{"previous review of the same head is not shown", forge.PullRequest{}, nil, &steps.Previous{Outputs: map[string]any{}}, jobs.CheckoutOwnHead, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
			pr := addPull(f, tt.pull)
			env := stepEnv(f, repo, pr, ReviewStep, inputs(t, ReviewStep, tt.with, nil))
			env.Previous = tt.previous
			if tt.previous != nil {
				env.Previous.Outputs = map[string]any{"result": valueMap(t, `{"verdict":"comment","summary":"s","findings":[]}`, pr.HeadSHA)}
			}
			p, err := NewReview().Prepare(t.Context(), env)
			if err != nil {
				t.Fatal(err)
			}
			var in featurekit.ReviewInputs
			if err := json.Unmarshal(p.Inputs, &in); err != nil {
				t.Fatal(err)
			}
			if p.Checkout != tt.checkout || in.RequestChangesPosted != tt.posted || in.Previous != nil {
				t.Errorf("checkout %q, request changes posted %v, previous %+v", p.Checkout, in.RequestChangesPosted, in.Previous)
			}
		})
	}
}

func TestPrepareNeedsAPullRequest(t *testing.T) {
	f, repo := setup(t)
	env := stepEnv(f, repo, forge.PullRequest{}, ReviewStep, inputs(t, ReviewStep, nil, nil))
	env.Item.Subject = forge.IssueSubject(1)
	if _, err := NewReview().Prepare(t.Context(), env); !isSkip(err) {
		t.Errorf("prepare on an issue: %v, want a skip", err)
	}
}

func TestResultSchemaAndWording(t *testing.T) {
	got, err := NewReview().ResultSchema(steps.Env{})
	if err != nil || string(got) != string(featurekit.PRReviewSchema()) {
		t.Errorf("schema differs from the kit's: %v", err)
	}
	what, setting := NewReview().StepsWording()
	if what != "review" || setting != "pull request reviews" {
		t.Errorf("wording = %q, %q", what, setting)
	}
}

func TestFinalize(t *testing.T) {
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{})
	env := stepEnv(f, repo, pr, ReviewStep, nil)
	res, err := NewReview().Finalize(t.Context(), env, steps.AgentResult{JobID: "j1", Result: json.RawMessage(reviewJSON)})
	if err != nil {
		t.Fatal(err)
	}
	v, ok := res.Outputs["result"].(Value)
	if !ok || v.HeadSHA != pr.HeadSHA || v.Verdict != "request_changes" || len(v.Findings) != 3 {
		t.Fatalf("outputs = %+v", res.Outputs)
	}
	if res.Outputs["verdict"] != "request_changes" || res.Outputs["findings"] != int64(3) || res.Outcome != "" {
		t.Errorf("outputs = %+v, outcome %q", res.Outputs, res.Outcome)
	}
	// Every output is one the catalog declares, and every declared one is there.
	typ, _ := testCatalog(t).Step(ReviewStep)
	for _, o := range typ.Outputs {
		if _, ok := res.Outputs[o.Name]; !ok {
			t.Errorf("output %s is declared but missing", o.Name)
		}
	}
	if len(res.Outputs) != len(typ.Outputs) {
		t.Errorf("outputs %v, catalog declares %d", res.Outputs, len(typ.Outputs))
	}
	// A review without findings keeps an empty list, so it reads back.
	res, err = NewReview().Finalize(t.Context(), env, steps.AgentResult{Result: json.RawMessage(`{"verdict":"comment","summary":"x","findings":[]}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeValue(res.Outputs["result"]); err != nil {
		t.Errorf("the empty review cannot be read back: %v", err)
	}
}

const reviewJSON = `{"verdict":"request_changes","summary":"Two problems.","findings":[
	{"path":"main.go","line":2,"severity":"major","title":"Bug","body":"This breaks.","suggestion":"func a() { return }"},
	{"path":"main.go","start_line":1,"line":3,"severity":"minor","title":"Range","body":"Spans lines.","suggestion":"x"},
	{"path":"docs/README.md","line":9,"severity":"nit","title":"Elsewhere","body":"Not in the diff."}]}`

func TestPost(t *testing.T) {
	tests := []struct {
		name        string
		with        map[string]any
		dry         bool
		wantVerdict forge.Verdict
		wantPosted  bool
	}{
		{"apply requests changes", nil, false, forge.VerdictRequestChanges, true},
		{"apply with option off comments", map[string]any{"request_changes": false}, false, forge.VerdictComment, true},
		// The suggest template is the same step with request_changes off.
		{"suggest never requests changes", map[string]any{"request_changes": false}, false, forge.VerdictComment, true},
		{"dry run writes nothing", nil, true, forge.VerdictRequestChanges, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
			pr := addPull(f, forge.PullRequest{})
			res := mustPost(t, f, repo, pr, valueMap(t, reviewJSON, pr.HeadSHA), tt.with, tt.dry)
			prev := res.Preview
			if prev == nil || prev.Verdict != string(tt.wantVerdict) || prev.Kind != "review" {
				t.Fatalf("preview = %+v, want verdict %q", prev, tt.wantVerdict)
			}
			if len(prev.Comments) != 2 || prev.Comments[1].StartLine != 1 {
				t.Errorf("inline comments = %+v", prev.Comments)
			}
			if !strings.Contains(prev.Body, "Elsewhere") || !strings.Contains(prev.Body, "<!-- oakassistant:pr_review:"+pr.HeadSHA) {
				t.Errorf("body misses the folded finding or the marker:\n%s", prev.Body)
			}
			if !strings.Contains(prev.Comments[0].Body, "```suggestion\nfunc a() { return }\n```") {
				t.Errorf("single-line suggestion block missing:\n%s", prev.Comments[0].Body)
			}
			if !strings.Contains(prev.Comments[1].Body, "```suggestion\nx\n```") {
				t.Errorf("a range within one hunk must carry a suggestion block for the range:\n%s", prev.Comments[1].Body)
			}
			reviews := f.Reviews(repoA, pr.Number)
			if !tt.wantPosted {
				if len(reviews) != 0 || f.Calls("PostReview") != 0 || prev.Posted || res.Outputs["posted"] != false {
					t.Fatalf("dry run posted %d reviews, preview posted %v, outputs %v", len(reviews), prev.Posted, res.Outputs)
				}
				return
			}
			if len(reviews) != 1 || reviews[0].Verdict != tt.wantVerdict || reviews[0].HeadSHA != pr.HeadSHA {
				t.Fatalf("reviews = %+v", reviews)
			}
			if !prev.Posted || prev.AlreadyPosted || res.Outputs["posted"] != true || res.Outputs["url"] != prev.URL || prev.URL == "" {
				t.Errorf("preview %+v, outputs %v", prev, res.Outputs)
			}
			if tt.wantVerdict == forge.VerdictComment && !strings.Contains(reviews[0].Body, "does not block the merge") {
				t.Error("a downgraded request_changes must say so")
			}
		})
	}
}

func TestPostOncePerHead(t *testing.T) {
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{})
	for i := range 2 {
		res := mustPost(t, f, repo, pr, valueMap(t, reviewJSON, pr.HeadSHA), nil, false)
		if res.Preview.AlreadyPosted != (i == 1) || res.Outputs["posted"] != (i == 0) {
			t.Errorf("post %d: already posted = %v, outputs %v", i, res.Preview.AlreadyPosted, res.Outputs)
		}
	}
	if n := len(f.Reviews(repoA, pr.Number)); n != 1 {
		t.Errorf("reviews = %d, want one per head", n)
	}
}

// A step tried again after a crash finds its own review on the forge and
// says it wrote it; a review of an earlier run reads as already there.
func TestPostRetryAfterACrash(t *testing.T) {
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{})
	rv := valueMap(t, reviewJSON, pr.HeadSHA)
	c := &claims{}
	// The crash comes after the write and before the result is stored.
	if _, err := postWith(t, f, repo, pr, rv, nil, false, c); err != nil {
		t.Fatal(err)
	}
	if len(c.raw) == 0 {
		t.Fatal("no claim was saved before the write")
	}
	res, err := postWith(t, f, repo, pr, rv, nil, false, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Reviews(repoA, pr.Number)) != 1 || f.Calls("PostReview") != 2 {
		t.Errorf("reviews = %d, PostReview calls = %d", len(f.Reviews(repoA, pr.Number)), f.Calls("PostReview"))
	}
	if !res.Preview.Posted || res.Preview.AlreadyPosted || res.Outputs["posted"] != true ||
		!strings.Contains(strings.Join(res.Preview.Notes, " "), "had been posted already") {
		t.Errorf("a retried step must report its own review as posted: %+v", res)
	}
	// Another run's claim for another head does not count.
	f.PushPull(repoA, pr.Number, "sha2")
	pr2, _ := f.GetPull(t.Context(), repoA, pr.Number)
	res, err = postWith(t, f, repo, pr2, valueMap(t, reviewJSON, "sha2"), nil, false, c)
	if err != nil || !res.Preview.Posted {
		t.Fatalf("new head: %v %+v", err, res)
	}
}

// A run that was replaced or cancelled has its claim refused, so it writes
// nothing.
func TestPostStoppedWritesNothing(t *testing.T) {
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{})
	c := &claims{save: func() error { return steps.ErrStopped }}
	_, err := postWith(t, f, repo, pr, valueMap(t, reviewJSON, pr.HeadSHA), nil, false, c)
	if !errors.Is(err, steps.ErrStopped) {
		t.Fatalf("error = %v, want ErrStopped", err)
	}
	if f.Calls("PostReview") != 0 || len(f.Reviews(repoA, pr.Number)) != 0 {
		t.Error("a stopped run posted a review")
	}
	// A dry run needs no claim at all.
	if _, err := postWith(t, f, repo, pr, valueMap(t, reviewJSON, pr.HeadSHA), nil, true, c); err != nil {
		t.Errorf("dry run: %v", err)
	}
}

// The bot reviews in place of the handle, so the handle's request would
// otherwise stay open on the pull request for good.
func TestPostClearsTheHandlesRequest(t *testing.T) {
	f, repo := setup(t)
	f.SetHandle("OakAssistant")
	pr := addPull(f, forge.PullRequest{RequestedReviewers: []string{"dave", "oakassistant"}})
	rv := valueMap(t, reviewJSON, pr.HeadSHA)

	mustPost(t, f, repo, pr, rv, map[string]any{"request_changes": false}, true)
	if n := f.Calls("RemoveReviewRequest"); n != 0 {
		t.Fatalf("a dry run removed %d review requests", n)
	}

	res := mustPost(t, f, repo, pr, rv, map[string]any{"request_changes": false}, false)
	got, err := f.GetPull(t.Context(), repoA, pr.Number)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.RequestedReviewers, []string{"dave"}) {
		t.Errorf("requested reviewers = %v, want only dave", got.RequestedReviewers)
	}
	if slices.ContainsFunc(res.Preview.Notes, func(n string) bool { return strings.Contains(n, "review request") }) {
		t.Errorf("notes = %v", res.Preview.Notes)
	}

	// A failure does not undo the review; it is only a note.
	f.FailNext("RemoveReviewRequest", forge.ErrForbidden)
	f.PushPull(repoA, pr.Number, "sha2")
	f.UpdatePull(repoA, pr.Number, func(p *forge.PullRequest) { p.RequestedReviewers = append(p.RequestedReviewers, "OakAssistant") })
	pr2, _ := f.GetPull(t.Context(), repoA, pr.Number)
	res = mustPost(t, f, repo, pr2, valueMap(t, reviewJSON, "sha2"), map[string]any{"request_changes": false}, false)
	if !res.Preview.Posted || !slices.ContainsFunc(res.Preview.Notes, func(n string) bool { return strings.Contains(n, "review request for OakAssistant") }) {
		t.Errorf("posted = %v, notes = %v", res.Preview.Posted, res.Preview.Notes)
	}
}

// Nothing is written to a pull request that does not ask the handle.
func TestPostLeavesOtherRequestsAlone(t *testing.T) {
	f, repo := setup(t)
	f.SetHandle("OakAssistant")
	pr := addPull(f, forge.PullRequest{RequestedReviewers: []string{"dave"}})
	mustPost(t, f, repo, pr, valueMap(t, reviewJSON, pr.HeadSHA), map[string]any{"request_changes": false}, false)
	if n := f.Calls("RemoveReviewRequest"); n != 0 {
		t.Errorf("RemoveReviewRequest called %d times although the handle was not requested", n)
	}
}

// A request for a head whose review is over gets no second review, so the
// request is taken off instead of staying open; while the run is still on
// its way, the post step will do that.
func TestRequestForAReviewedHeadIsCleared(t *testing.T) {
	f, repo := setup(t)
	f.SetHandle("OakAssistant")
	pr := addPull(f, forge.PullRequest{RequestedReviewers: []string{"dave", "oakassistant"}})
	requested := forge.Event{Kind: forge.EventPullReviewRequested, Repo: repoA, Subject: forge.PullSubject(pr.Number), Pull: &pr}
	settled := func(ev forge.Event, v steps.Verdict, state string) {
		NewPost().TriggerSettled(t.Context(), steps.Trigger{Verdict: v, Workflow: "w", Repository: repo, Forge: f, Event: ev, RunState: state})
	}

	settled(requested, steps.VerdictExists, "running")
	settled(requested, steps.VerdictExists, "waiting")
	settled(requested, steps.VerdictQueued, "running")
	settled(requested, steps.VerdictRefused, "")
	settled(requested, steps.VerdictExists, "skipped")
	opened := requested
	opened.Kind = forge.EventPullOpened
	settled(opened, steps.VerdictExists, "done")
	if n := f.Calls("RemoveReviewRequest"); n != 0 {
		t.Fatalf("%d requests removed for a run that still goes on or an event that asks nothing", n)
	}

	settled(requested, steps.VerdictExists, "done")
	got, err := f.GetPull(t.Context(), repoA, pr.Number)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.RequestedReviewers, []string{"dave"}) {
		t.Errorf("requested reviewers = %v, want only dave", got.RequestedReviewers)
	}
	for _, state := range []string{"failed", "cancelled"} {
		f.UpdatePull(repoA, pr.Number, func(p *forge.PullRequest) { p.RequestedReviewers = []string{"OakAssistant"} })
		p2, _ := f.GetPull(t.Context(), repoA, pr.Number)
		ev := requested
		ev.Pull = &p2
		settled(ev, steps.VerdictExists, state)
		if got, _ := f.GetPull(t.Context(), repoA, pr.Number); len(got.RequestedReviewers) != 0 {
			t.Errorf("a %s run left the request open: %v", state, got.RequestedReviewers)
		}
	}
}

func TestPostWithoutHandleLeavesRequests(t *testing.T) {
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{RequestedReviewers: []string{"dave"}})
	mustPost(t, f, repo, pr, valueMap(t, reviewJSON, pr.HeadSHA), map[string]any{"request_changes": false}, false)
	if n := f.Calls("RemoveReviewRequest"); n != 0 {
		t.Errorf("RemoveReviewRequest called %d times without a handle", n)
	}
}

func TestPostCapsAndRejects(t *testing.T) {
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{})
	with := map[string]any{"inline_min_severity": "nit", "max_inline_comments": int64(25)}

	var many []string
	for range featurekit.MaxFindings + 5 {
		many = append(many, `{"path":"main.go","line":1,"severity":"nit","title":"t","body":"b"}`)
	}
	raw := `{"verdict":"comment","summary":"` + strings.Repeat("s", featurekit.MaxSummaryLen+50) + `","findings":[` + strings.Join(many, ",") + `]}`
	res := mustPost(t, f, repo, pr, valueMap(t, raw, pr.HeadSHA), with, true)
	if len(res.Preview.Comments) != featurekit.MaxFindings || len(res.Preview.Notes) < 2 {
		t.Errorf("comments = %d, notes = %q", len(res.Preview.Comments), res.Preview.Notes)
	}

	// What the job API let through is checked again by Finalize, and what a
	// post step is handed is checked once more before anything is written.
	for _, bad := range []string{`{"verdict":"approve","summary":"x","findings":[]}`, `{"verdict":"comment","summary":"x","findings":[],"extra":1}`, `nope`} {
		_, err := NewReview().Finalize(t.Context(), stepEnv(f, repo, pr, ReviewStep, nil), steps.AgentResult{Result: json.RawMessage(bad)})
		if !isFail(err) {
			t.Errorf("finalize %s: %v, want a failed step", bad, err)
		}
	}
	good := valueMap(t, `{"verdict":"comment","summary":"x","findings":[]}`, pr.HeadSHA)
	withExtra := valueMap(t, `{"verdict":"comment","summary":"x","findings":[]}`, pr.HeadSHA)
	withExtra["extra"] = 1.0
	badVerdict := valueMap(t, `{"verdict":"approve","summary":"x","findings":[]}`, pr.HeadSHA)
	noHead := valueMap(t, `{"verdict":"comment","summary":"x","findings":[]}`, "")
	for name, rv := range map[string]any{"unknown field": withExtra, "verdict": badVerdict, "no head": noHead, "not an object": "nope", "missing": nil} {
		if _, err := post(t, f, repo, pr, rv, nil, false); !isFail(err) {
			t.Errorf("post with %s: %v, want a failed step", name, err)
		}
	}
	if f.Calls("PostReview") != 0 {
		t.Error("an invalid result reached the forge")
	}
	if _, err := post(t, f, repo, pr, good, nil, false); err != nil {
		t.Fatal(err)
	}
}

func TestPostNeedsAPullRequest(t *testing.T) {
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{})
	in := inputs(t, PostStep, map[string]any{"review": "{{ steps.review.result }}"},
		map[string]any{"steps": map[string]any{"review": map[string]any{"result": valueMap(t, reviewJSON, pr.HeadSHA)}}})
	env := stepEnv(f, repo, pr, PostStep, in)
	env.Item.Subject = forge.IssueSubject(1)
	if _, err := NewPost().Run(t.Context(), env, (&claims{}).claim()); !isFail(err) {
		t.Errorf("post on an issue: %v, want a failed step", err)
	}
}

func TestPostDefusesModelText(t *testing.T) {
	const zw = "@\u200b"
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{})
	res := featurekit.ReviewResult{Verdict: "comment", Summary: "cc @summary <!-- oakassistant:issue_triage -->",
		Findings: []featurekit.ReviewFinding{
			{Path: "main.go", Line: 2, Severity: "major", Title: "ping @title", Body: "cc @body\n```\nopen fence",
				Suggestion: "@keep(x)\n<!-- oakassistant:pr_review:other -->"},
			{Path: "main.go", Line: 2, Severity: "minor", Title: "t", Body: "b", Suggestion: "x\n```\n@escaped"},
			{Path: "docs/a`b.md\n@path", Line: 9, Severity: "nit", Title: "folded @folded", Body: "cc @foldedbody"},
		}}
	raw, _ := json.Marshal(res)
	prev := mustPost(t, f, repo, pr, valueMap(t, string(raw), pr.HeadSHA), nil, true).Preview
	if len(prev.Comments) != 2 {
		t.Fatalf("inline comments = %+v", prev.Comments)
	}
	tests := []struct {
		name, text, want string
		present          bool
	}{
		{"summary mention", prev.Body, zw + "summary", true},
		{"summary marker", prev.Body, "<!-- oakassistant:issue_triage", false},
		{"folded title", prev.Body, zw + "folded", true},
		{"folded body", prev.Body, zw + "foldedbody", true},
		{"folded path is code", prev.Body, "``docs/a`b.md " + zw + "path:9``", false},
		{"folded path is one code span", prev.Body, "``docs/a`b.md @path:9``", true},
		{"title", prev.Comments[0].Body, zw + "title", true},
		{"body", prev.Comments[0].Body, zw + "body", true},
		{"suggestion kept intact", prev.Comments[0].Body, "```suggestion\n@keep(x)\n", true},
		{"suggestion cannot carry the review marker", prev.Comments[0].Body, "<!-- oakassistant:pr_review:other", false},
		{"fence-like suggestion is not a suggestion", prev.Comments[1].Body, "suggestion\n", false},
		{"fence-like suggestion is defused", prev.Comments[1].Body, zw + "escaped", true},
	}
	for _, tt := range tests {
		if strings.Contains(tt.text, tt.want) != tt.present {
			t.Errorf("%s: contains %q = %v, want %v in:\n%s", tt.name, tt.want, !tt.present, tt.present, tt.text)
		}
	}
	if len(prev.Notes) == 0 || !strings.Contains(strings.Join(prev.Notes, " "), "code fence line") {
		t.Errorf("notes = %q, want the plain suggestion named", prev.Notes)
	}
}

// twoHunks has new-side lines 1-4 in its first hunk and 12-14 in its
// second; gen.bin has no patch at all.
var twoHunks = forge.Diff{Files: []forge.FilePatch{
	{Path: "main.go", Status: forge.FileModified, Additions: 3,
		Patch: "@@ -1,2 +1,4 @@\n package main\n+func a() {}\n+func b() {}\n import \"x\"\n@@ -10,2 +12,3 @@\n func c() {}\n+func d() {}\n func e() {}"},
	{Path: "gen.bin", Status: forge.FileModified},
}}

func setupTwoHunks(t *testing.T) (*forgetest.Fake, forge.Repository, forge.PullRequest) {
	t.Helper()
	f, repo := setup(t)
	pr := f.AddPull(repoA, forge.PullRequest{Author: forge.User{Login: "alice"}})
	f.SetDiff(repoA, pr.Number, twoHunks)
	return f, repo, pr
}

func postFindings(t *testing.T, f forge.Forge, repo forge.Repository, pr forge.PullRequest, with map[string]any, dry bool, fs ...featurekit.ReviewFinding) *steps.Preview {
	t.Helper()
	raw, err := json.Marshal(featurekit.ReviewResult{Verdict: "comment", Summary: "Summary.", Findings: fs})
	if err != nil {
		t.Fatal(err)
	}
	return mustPost(t, f, repo, pr, valueMap(t, string(raw), pr.HeadSHA), with, dry).Preview
}

func TestPlacement(t *testing.T) {
	long := strings.Repeat("x", featurekit.MaxSuggestionLen+10)
	tests := []struct {
		name    string
		finding featurekit.ReviewFinding
		// inline is the expected comment's line and start line; line 0
		// means the finding must land in the body under section.
		line, start int
		section     string
		// in are texts the comment or body must contain, out texts it
		// must not.
		in, out []string
		note    string
	}{
		{name: "line on the diff", finding: featurekit.ReviewFinding{Path: "main.go", Line: 2, Suggestion: "func a() { return }"},
			line: 2, in: []string{"```suggestion\nfunc a() { return }\n```"}},
		{name: "range in one hunk", finding: featurekit.ReviewFinding{Path: "./main.go", StartLine: 2, Line: 3, Suggestion: "func a() {}\nfunc b() {}\n"},
			line: 3, start: 2, in: []string{"```suggestion\nfunc a() {}\nfunc b() {}\n```"}},
		{name: "range across hunks is demoted", finding: featurekit.ReviewFinding{Path: "main.go", StartLine: 3, Line: 13, Suggestion: "y"},
			line: 13, in: []string{"Suggested replacement for lines 3-13:\n\n```\ny\n```"}, out: []string{"```suggestion"}, note: "separate parts of the diff"},
		{name: "range ending off the diff", finding: featurekit.ReviewFinding{Path: "main.go", StartLine: 2, Line: 8, Suggestion: "y"},
			section: "Outside the diff", in: []string{"`main.go:2-8`", "Suggested replacement for lines 2-8:"}, out: []string{"```suggestion"}},
		{name: "start line not before line", finding: featurekit.ReviewFinding{Path: "main.go", StartLine: 3, Line: 3, Suggestion: "y"},
			line: 3, in: []string{"```suggestion\ny\n```"}},
		{name: "whole file", finding: featurekit.ReviewFinding{Path: "main.go"},
			section: "Files", in: []string{"`main.go`"}},
		{name: "general", finding: featurekit.ReviewFinding{Line: 4},
			section: "General", out: []string{"`:4`"}},
		{name: "line not on the diff", finding: featurekit.ReviewFinding{Path: "main.go", Line: 7, Suggestion: "y"},
			section: "Outside the diff", in: []string{"`main.go:7`", "Suggested replacement:\n\n```\ny\n```"}, out: []string{"```suggestion"},
			note: "not on a changed line"},
		{name: "file without patch", finding: featurekit.ReviewFinding{Path: "gen.bin", Line: 1},
			section: "Outside the diff", in: []string{"`gen.bin:1`"}},
		{name: "below the threshold", finding: featurekit.ReviewFinding{Path: "main.go", Line: 2, Severity: "nit", Suggestion: "y"},
			section: "<details>", in: []string{"`main.go:2`", "**Nit: Problem**", "</details>", "Suggested replacement:\n\n```\ny\n```"},
			out: []string{"```suggestion"}, note: "below the inline severity threshold"},
		{name: "clipped suggestion", finding: featurekit.ReviewFinding{Path: "main.go", Line: 2, Suggestion: long},
			line: 2, in: []string{"(shortened to the length limit):\n\n```\nxxx"}, out: []string{"```suggestion"}, note: "cut at the length limit"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo, pr := setupTwoHunks(t)
			fd := tt.finding
			if fd.Severity == "" {
				fd.Severity = "major"
			}
			fd.Title, fd.Body = "Problem", "What goes wrong."
			prev := postFindings(t, f, repo, pr, nil, true, fd)
			text := prev.Body
			if tt.line > 0 {
				if len(prev.Comments) != 1 {
					t.Fatalf("comments = %+v, want one on line %d", prev.Comments, tt.line)
				}
				c := prev.Comments[0]
				if c.Path != "main.go" || c.Line != tt.line || c.StartLine != tt.start {
					t.Errorf("comment at %s:%d-%d, want main.go:%d-%d", c.Path, c.StartLine, c.Line, tt.start, tt.line)
				}
				if strings.Contains(prev.Body, "Problem") {
					t.Errorf("an inline finding is repeated in the body:\n%s", prev.Body)
				}
				text = c.Body
			} else {
				if len(prev.Comments) != 0 {
					t.Fatalf("comments = %+v, want none", prev.Comments)
				}
				head := tt.section
				if head != "<details>" {
					head = "#### " + head
				}
				i, j := strings.Index(prev.Body, head), strings.Index(prev.Body, "**Major: Problem**")
				if tt.section == "<details>" {
					j = strings.Index(prev.Body, "**Nit: Problem**")
				}
				if i < 0 || j < i || strings.Count(prev.Body, "#### ") > 1 {
					t.Errorf("finding not in section %q:\n%s", tt.section, prev.Body)
				}
			}
			for _, want := range tt.in {
				if !strings.Contains(text, want) {
					t.Errorf("missing %q in:\n%s", want, text)
				}
			}
			for _, bad := range tt.out {
				if strings.Contains(text, bad) {
					t.Errorf("unexpected %q in:\n%s", bad, text)
				}
			}
			if tt.note != "" && !strings.Contains(strings.Join(prev.Notes, " "), tt.note) {
				t.Errorf("notes = %q, want one about %q", prev.Notes, tt.note)
			}
			if !strings.HasSuffix(prev.Body, "<!-- oakassistant:pr_review:"+pr.HeadSHA+" -->") {
				t.Errorf("the marker is not last:\n%s", prev.Body)
			}
		})
	}
}

func TestPostPostsWhatThePreviewShows(t *testing.T) {
	f, repo, pr := setupTwoHunks(t)
	prev := postFindings(t, f, repo, pr, nil, false,
		featurekit.ReviewFinding{Path: "main.go", Line: 13, Severity: "minor", Title: "Later", Body: "b"},
		featurekit.ReviewFinding{Path: "main.go", StartLine: 2, Line: 3, Severity: "critical", Title: "Range", Body: "b", Suggestion: "a\nb"},
		featurekit.ReviewFinding{Path: "gen.bin", Line: 4, Severity: "major", Title: "Off", Body: "b"},
		featurekit.ReviewFinding{Severity: "nit", Title: "General", Body: "b"},
	)
	reviews := f.Reviews(repoA, pr.Number)
	if len(reviews) != 1 {
		t.Fatalf("reviews = %+v", reviews)
	}
	rv := reviews[0]
	if rv.Body != prev.Body {
		t.Errorf("preview body differs from the posted one:\n%s\n---\n%s", prev.Body, rv.Body)
	}
	if len(rv.Comments) != 2 || len(prev.Comments) != 2 {
		t.Fatalf("posted %+v, preview %+v", rv.Comments, prev.Comments)
	}
	for i, c := range rv.Comments {
		p := prev.Comments[i]
		if c.Path != p.Path || c.Line != p.Line || c.StartLine != p.StartLine || c.Body != p.Body {
			t.Errorf("comment %d: posted %+v, preview %+v", i, c, p)
		}
	}
	if c := rv.Comments[0]; c.StartLine != 2 || c.Line != 3 || !strings.Contains(c.Body, "```suggestion\na\nb\n```") {
		t.Errorf("the critical range comes first with its suggestion block: %+v", c)
	}
	if !strings.Contains(rv.Body, "#### General") || !strings.Contains(rv.Body, "#### Outside the diff") {
		t.Errorf("body sections missing:\n%s", rv.Body)
	}
}

// staleDiff hands the step a diff with a line the forge does not have, so
// the forge folds that comment.
type staleDiff struct{ *forgetest.Fake }

func (s staleDiff) GetPullDiff(ctx context.Context, r forge.Repo, n int) (forge.Diff, error) {
	d, err := s.Fake.GetPullDiff(ctx, r, n)
	d.Files = append(slices.Clone(d.Files), forge.FilePatch{Path: "extra.go", Patch: "@@ -0,0 +1 @@\n+x"})
	return d, err
}

func TestPostPreviewAfterForgeFallback(t *testing.T) {
	f, repo, pr := setupTwoHunks(t)
	prev := postFindings(t, staleDiff{f}, repo, pr, nil, false,
		featurekit.ReviewFinding{Path: "main.go", Line: 2, Severity: "major", Title: "Kept", Body: "b"},
		featurekit.ReviewFinding{Path: "extra.go", Line: 1, Severity: "major", Title: "Refused", Body: "b"},
	)
	rv := f.Reviews(repoA, pr.Number)[0]
	if rv.Body != prev.Body || len(prev.Comments) != 1 || len(rv.Comments) != 1 || prev.Comments[0].Line != 2 {
		t.Errorf("preview %+v does not match the posted review %+v", prev, rv)
	}
	if !strings.Contains(prev.Body, "Refused") || !strings.Contains(strings.Join(prev.Notes, " "), "did not accept 1 inline comment") {
		t.Errorf("the folded comment is not in the body or the notes:\n%s\n%q", prev.Body, prev.Notes)
	}
}

func TestInlineThresholdAndCap(t *testing.T) {
	findings := []featurekit.ReviewFinding{
		{Path: "main.go", Line: 13, Severity: "minor", Title: "Minor13", Body: "b"},
		{Path: "main.go", Line: 12, Severity: "major", Title: "Major12", Body: "b"},
		{Path: "main.go", Line: 3, Severity: "major", Title: "Major3", Body: "b"},
		{Path: "main.go", Line: 2, Severity: "critical", Title: "Critical2", Body: "b"},
		{Path: "main.go", Line: 4, Severity: "nit", Title: "Nit4", Body: "b"},
	}
	tests := []struct {
		name      string
		with      map[string]any
		inline    []int
		collapsed []string
	}{
		{"defaults", nil, []int{2, 3, 12, 13}, []string{"Nit4"}},
		{"everything", map[string]any{"inline_min_severity": "nit"}, []int{2, 3, 12, 13, 4}, nil},
		{"threshold major, cap 2", map[string]any{"inline_min_severity": "major", "max_inline_comments": int64(2)}, []int{2, 3}, []string{"Major12", "Minor13", "Nit4"}},
		{"cap 0", map[string]any{"max_inline_comments": int64(0)}, nil, []string{"Critical2", "Major3", "Major12", "Minor13", "Nit4"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo, pr := setupTwoHunks(t)
			prev := postFindings(t, f, repo, pr, tt.with, true, findings...)
			var got []int
			for _, c := range prev.Comments {
				got = append(got, c.Line)
			}
			if !slices.Equal(got, tt.inline) {
				t.Errorf("inline lines = %v, want %v", got, tt.inline)
			}
			details := ""
			if i := strings.Index(prev.Body, "<details>"); i >= 0 {
				details = prev.Body[i:]
			}
			if (details != "") != (len(tt.collapsed) > 0) {
				t.Fatalf("collapsed section present = %v:\n%s", details != "", prev.Body)
			}
			last := -1
			for _, title := range tt.collapsed {
				i := strings.Index(details, title)
				if i < last {
					t.Errorf("collapsed finding %q missing or out of order:\n%s", title, details)
				}
				last = i
			}
		})
	}
}

func TestDefaultLayout(t *testing.T) {
	f, repo, pr := setupTwoHunks(t)
	raw := `{"verdict":"request_changes","summary":"Adds a and b.","findings":[
		{"path":"main.go","line":2,"severity":"major","title":"Inline","body":"Inline body.","suggestion":"func a() { return }"},
		{"severity":"minor","title":"General point","body":"Add a migration."},
		{"path":"main.go","severity":"minor","title":"File point","body":"Split the file."},
		{"path":"docs/a.md","line":9,"severity":"minor","title":"Off diff","body":"Not changed here."},
		{"path":"main.go","line":3,"severity":"nit","title":"Small","body":"Rename."}]}`
	prev := mustPost(t, f, repo, pr, valueMap(t, raw, pr.HeadSHA), map[string]any{"request_changes": false}, true).Preview
	wantBody := "**OakAssistant review** of " + featurekit.ShortSHA(pr.HeadSHA) + " · Findings: 1 major, 3 minor, 1 nit\n\nAdds a and b.\n\n" +
		"_The reviewer asked for changes before merging. This repository only lets OakAssistant comment, so the review does not block the merge._\n\n" +
		"#### General\n\n**Minor: General point**\n\nAdd a migration.\n\n" +
		"#### Files\n\n`main.go`\n\n**Minor: File point**\n\nSplit the file.\n\n" +
		"#### Outside the diff\n\n`docs/a.md:9`\n\n**Minor: Off diff**\n\nNot changed here.\n\n" +
		"<details>\n<summary>1 more finding (lower severity or over the inline limit)</summary>\n\n`main.go:3`\n\n**Nit: Small**\n\nRename.\n\n</details>\n\n" +
		"<!-- oakassistant:pr_review:" + pr.HeadSHA + " -->"
	if prev.Body != wantBody {
		t.Errorf("body =\n%s\nwant\n%s", prev.Body, wantBody)
	}
	if len(prev.Comments) != 1 || prev.Comments[0].Body != "**Major: Inline**\n\nInline body.\n\n```suggestion\nfunc a() { return }\n```" {
		t.Errorf("comments = %+v", prev.Comments)
	}
}

func TestCustomTemplates(t *testing.T) {
	f, repo, pr := setupTwoHunks(t)
	prev := postFindings(t, f, repo, pr, map[string]any{
		"comment_template": "[{{severity}}] {{title}} ({{lines}} of {{path}})\n\n{{body}}",
		"summary_template": "Review of {{sha}}: {{stats}}\n\n\n\n{{verdict_note}}\n\n{{summary}}"}, true,
		featurekit.ReviewFinding{Path: "main.go", StartLine: 2, Line: 3, Severity: "major", Title: "T {{body}}", Body: "B", Suggestion: "s"},
		featurekit.ReviewFinding{Path: "docs/a.md", Line: 9, Severity: "minor", Title: "Off", Body: "b"},
	)
	if len(prev.Comments) != 1 {
		t.Fatalf("comments = %+v", prev.Comments)
	}
	if got, want := prev.Comments[0].Body, "[Major] T {{body}} (lines 2-3 of `main.go`)\n\nB\n\n```suggestion\ns\n```"; got != want {
		t.Errorf("comment =\n%q\nwant\n%q", got, want)
	}
	wantStart := "Review of " + featurekit.ShortSHA(pr.HeadSHA) + ": Findings: 1 major, 1 minor\n\nSummary.\n\n#### Outside the diff\n\n[Minor] Off (line 9 of `docs/a.md`)\n\nb\n\n<!--"
	if !strings.HasPrefix(prev.Body, wantStart) {
		t.Errorf("body =\n%q\nwant prefix\n%q", prev.Body, wantStart)
	}
}

// A workflow stored by an older server, or written around the save checks,
// still reviews: the layout falls back to the default and says so.
func TestInvalidTemplateFallsBack(t *testing.T) {
	f, repo, pr := setupTwoHunks(t)
	prev := postFindings(t, f, repo, pr, map[string]any{"comment_template": "{{nope}}", "summary_template": "<!-- oakassistant:x {{findings}}"}, true,
		featurekit.ReviewFinding{Path: "main.go", Line: 2, Severity: "major", Title: "T", Body: "B"})
	if len(prev.Comments) != 1 || !strings.HasPrefix(prev.Comments[0].Body, "**Major: T**") ||
		!strings.HasPrefix(prev.Body, "**OakAssistant review**") {
		t.Errorf("did not fall back to the defaults: %+v", prev)
	}
	notes := strings.Join(prev.Notes, " ")
	if !strings.Contains(notes, "comment_template") || !strings.Contains(notes, "summary_template") {
		t.Errorf("notes = %q, want both invalid templates named", prev.Notes)
	}
}

// noSuggestions is a forge that does not apply suggestion blocks.
type noSuggestions struct{ *forgetest.Fake }

func (n noSuggestions) Capabilities() forge.Capabilities {
	c := n.Fake.Capabilities()
	c.Suggestions = false
	return c
}

func TestPostWithoutSuggestionBlocks(t *testing.T) {
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{})
	prev := mustPost(t, noSuggestions{f}, repo, pr, valueMap(t, reviewJSON, pr.HeadSHA), map[string]any{"request_changes": false}, true).Preview
	if len(prev.Comments) != 2 {
		t.Fatalf("inline comments = %+v", prev.Comments)
	}
	for _, c := range prev.Comments {
		if strings.Contains(c.Body, "```suggestion") || !strings.Contains(c.Body, "Suggested replacement") {
			t.Errorf("a forge without suggestions got a suggestion block:\n%s", c.Body)
		}
	}
}

// A forge that cannot request changes gets a comment, whatever the input
// says.
func TestPostWithoutRequestChangesSupport(t *testing.T) {
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{})
	prev := mustPost(t, noRequestChanges{f}, repo, pr, valueMap(t, reviewJSON, pr.HeadSHA), nil, true).Preview
	if prev.Verdict != string(forge.VerdictComment) || !strings.Contains(prev.Body, "does not block the merge") {
		t.Errorf("preview = %+v", prev)
	}
}

type noRequestChanges struct{ *forgetest.Fake }

func (n noRequestChanges) Capabilities() forge.Capabilities {
	c := n.Fake.Capabilities()
	c.RequestChanges = false
	return c
}

// CheckInputs keeps the checks the review feature's options had: layouts
// only use the review's placeholders and carry no marker.
func TestCheckInputs(t *testing.T) {
	tests := []struct {
		with map[string]any
		want string // "" means valid
	}{
		{nil, ""},
		{map[string]any{"comment_template": "{{severity}} {{title}}", "summary_template": "{{summary}}"}, ""},
		{map[string]any{"comment_template": "{{sha}}"}, "comment_template uses the unknown placeholder(s) {{sha}}"},
		{map[string]any{"summary_template": "{{title}}"}, "summary_template uses the unknown placeholder(s) {{title}}"},
		{map[string]any{"summary_template": strings.Repeat("a", reviewfmt.MaxSummaryTemplate+1)}, "summary_template may be at most 4000 characters"},
		{map[string]any{"comment_template": "Fix: {{suggestion}}"}, "must have {{suggestion}} on a line of its own"},
		{map[string]any{"summary_template": "x <!-- oakassistant:pr_review:abc -->"}, "must not contain"},
	}
	for _, tt := range tests {
		got := NewPost().CheckInputs(tt.with)
		if (len(got) == 0) != (tt.want == "") || (len(got) > 0 && !strings.Contains(got[0].Message, tt.want)) {
			t.Errorf("CheckInputs(%v) = %+v, want %q", tt.with, got, tt.want)
		}
	}
}

// The inputs that replaced the options keep their names, defaults and
// bounds.
func TestDefaultInputs(t *testing.T) {
	in := inputs(t, PostStep, nil, nil)
	if in["request_changes"] != true || in["inline_min_severity"] != reviewfmt.DefaultInlineMinSeverity ||
		intInput(in, "max_inline_comments", -1) != reviewfmt.DefaultMaxInlineComments ||
		in["comment_template"] != "" || in["summary_template"] != "" {
		t.Errorf("defaults = %v", in)
	}
	typ, _ := testCatalog(t).Step(PostStep)
	if mi, _ := typ.Input("max_inline_comments"); mi.Max == nil || int(*mi.Max) != featurekit.MaxFindings {
		t.Errorf("max_inline_comments bound = %+v, want %d", mi.Max, featurekit.MaxFindings)
	}
	r := inputs(t, ReviewStep, nil, nil)
	if r["instructions"] != "" || r["request_changes"] != true {
		t.Errorf("review defaults = %v", r)
	}
	rt, _ := testCatalog(t).Step(ReviewStep)
	if ins, _ := rt.Input("instructions"); ins.MaxLength != reviewfmt.MaxInstructions {
		t.Errorf("instructions bound = %d, want %d", ins.MaxLength, reviewfmt.MaxInstructions)
	}
}

func TestBlocks(t *testing.T) {
	r := steps.NewRegistry(testCatalog(t))
	for _, b := range []steps.Block{Block(), PostBlock()} {
		if err := r.Register(b.Type.ID, b.Impl); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := r.Agent(ReviewStep); !ok {
		t.Error("review is not registered as an agent step")
	}
	if _, ok := r.Action(PostStep); !ok {
		t.Error("review.post is not registered as an action step")
	}
}

// testCatalog is the catalog of this package's own blocks: the package
// cannot import internal/blocks, which imports it.
func testCatalog(t *testing.T) *workflow.Catalog {
	t.Helper()
	c, err := workflow.NewCatalog([]workflow.StepType{Block().Type, PostBlock().Type})
	if err != nil {
		t.Fatal(err)
	}
	return c
}
