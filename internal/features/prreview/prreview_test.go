package prreview

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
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

func TestPullTriggers(t *testing.T) {
	const auto = `{"auto_review":true}`
	tests := []struct {
		name    string
		pull    forge.PullRequest
		kind    forge.EventKind
		options string
		want    bool
	}{
		// Nobody asked: nothing happens unless auto_review is on.
		{"opened", forge.PullRequest{}, forge.EventPullOpened, "", false},
		{"new head", forge.PullRequest{}, forge.EventPullHeadChanged, `{"auto_review":false}`, false},
		{"reopened", forge.PullRequest{}, forge.EventPullReopened, "", false},
		{"ready for review", forge.PullRequest{}, forge.EventPullReadyForReview, "", false},
		{"auto: opened", forge.PullRequest{}, forge.EventPullOpened, auto, true},
		{"auto: new head", forge.PullRequest{}, forge.EventPullHeadChanged, auto, true},
		{"auto: reopened", forge.PullRequest{}, forge.EventPullReopened, auto, true},
		{"auto: ready for review", forge.PullRequest{}, forge.EventPullReadyForReview, auto, true},
		{"auto: draft skipped", forge.PullRequest{Draft: true}, forge.EventPullOpened, auto, false},
		{"auto: draft with option", forge.PullRequest{Draft: true}, forge.EventPullOpened, `{"auto_review":true,"review_drafts":true}`, true},
		{"drafts alone do not switch reviews on", forge.PullRequest{Draft: true}, forge.EventPullOpened, `{"review_drafts":true}`, false},
		{"auto: bot's own pull skipped", forge.PullRequest{Author: forge.User{Login: bot}}, forge.EventPullOpened, auto, false},
		{"auto: bot's own pull skipped, any case", forge.PullRequest{Author: forge.User{Login: "Oak-Bot[bot]"}}, forge.EventPullOpened, auto, false},
		{"auto: closed is ignored", forge.PullRequest{}, forge.EventPullClosed, auto, false},
		// A review request is someone asking: no option needed, drafts too.
		{"requested", forge.PullRequest{}, forge.EventPullReviewRequested, "", true},
		{"requested on a draft", forge.PullRequest{Draft: true}, forge.EventPullReviewRequested, "", true},
		{"requested with auto", forge.PullRequest{}, forge.EventPullReviewRequested, auto, true},
		{"requested on the bot's own pull", forge.PullRequest{Author: forge.User{Login: bot}}, forge.EventPullReviewRequested, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
			pr := addPull(f, tt.pull)
			ev := forge.Event{Kind: tt.kind, Repo: repoA, Subject: forge.PullSubject(pr.Number), Pull: &pr}
			got, err := New().Triggers(t.Context(), f, repo, ev, features.ModeApply, json.RawMessage(tt.options))
			if err != nil {
				t.Fatal(err)
			}
			if (len(got) == 1) != tt.want {
				t.Fatalf("triggers = %+v, want trigger %v", got, tt.want)
			}
			if tt.want && (got[0].Key != pr.HeadSHA || got[0].HeadSHA != pr.HeadSHA || got[0].Manual) {
				t.Errorf("trigger = %+v", got[0])
			}
			// Only a request may run a failed review of the head again.
			if tt.want && got[0].Rerun != (tt.kind == forge.EventPullReviewRequested) {
				t.Errorf("rerun = %v for %s", got[0].Rerun, tt.kind)
			}
		})
	}
}

func TestReviewCommand(t *testing.T) {
	tests := []struct {
		name     string
		author   string
		body     string
		onIssue  bool
		want     bool
		reaction bool
	}{
		{"writer", "writer", "/oak review", false, true, true},
		{"writer, draft too", "writer", "please\n/oak review\nthanks", false, true, true},
		{"reader ignored", "reader", "/oak review", false, false, false},
		{"stranger ignored", "mallory", "/oak review", false, false, false},
		{"bot ignored", bot, "/oak review", false, false, false},
		{"other command", "writer", "/oak triage", false, false, false},
		{"on an issue", "writer", "/oak review", true, false, false},
		{"quoted in code", "writer", "```\n/oak review\n```", false, false, false},
		{"mention of the handle", "writer", "@OakAssistant review", false, true, true},
		{"mention of the handle by a reader", "reader", "@OakAssistant review", false, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
			f.SetHandle("OakAssistant")
			pr := addPull(f, forge.PullRequest{Draft: true})
			subject := forge.PullSubject(pr.Number)
			if tt.onIssue {
				subject = forge.Subject{Number: f.AddIssue(repoA, "alice", "bug", "").Number}
			}
			c := f.AddComment(repoA, subject, tt.author, tt.body)
			ev := forge.Event{Kind: forge.EventCommentCreated, Repo: repoA, Subject: subject, Comment: &c}
			got, err := New().Triggers(t.Context(), f, repo, ev, features.ModeSuggest, nil)
			if err != nil {
				t.Fatal(err)
			}
			if (len(got) == 1) != tt.want {
				t.Fatalf("triggers = %+v, want trigger %v", got, tt.want)
			}
			if tt.want && (!got[0].Manual || got[0].Key != pr.HeadSHA) {
				t.Errorf("trigger = %+v", got[0])
			}
			if n := len(f.Reactions(repoA)); (n == 1) != tt.reaction {
				t.Errorf("reactions = %d, want reaction %v", n, tt.reaction)
			}
		})
	}
}

func TestPrepare(t *testing.T) {
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{IsFork: true, Body: "Fixes the thing."})
	prevResult := `{"verdict":"comment","summary":"old round","findings":[]}`
	job := features.Job{ID: "j1", Mode: features.ModeApply, Subject: forge.PullSubject(pr.Number), HeadSHA: pr.HeadSHA,
		Options:  json.RawMessage(`{"instructions":"  Focus on error handling.\n  "}`),
		Previous: &features.PreviousRun{JobID: "j0", HeadSHA: "older", Result: json.RawMessage(prevResult)}}
	p, err := New().Prepare(t.Context(), f, repo, job)
	if err != nil {
		t.Fatal(err)
	}
	if p.ToolSet != jobapi.ToolSetReadOnly {
		t.Errorf("tool set = %q, a fork must never get run", p.ToolSet)
	}
	if !p.Subject.Fork || p.Subject.Body != "Fixes the thing." || p.Refs.BaseSHA != pr.BaseSHA || p.Refs.HeadSHA != pr.HeadSHA {
		t.Errorf("prepared = %+v", p)
	}
	var in featurekit.ReviewInputs
	if err := json.Unmarshal(p.Inputs, &in); err != nil {
		t.Fatal(err)
	}
	if len(in.ChangedFiles) != 1 || in.Previous == nil || in.Previous.Result.Summary != "old round" || !in.RequestChangesPosted {
		t.Errorf("inputs = %+v", in)
	}
	if in.Instructions != "Focus on error handling." {
		t.Errorf("instructions = %q, want the trimmed option", in.Instructions)
	}

	f.PushPull(repoA, pr.Number, "newer")
	if _, err := New().Prepare(t.Context(), f, repo, job); !isSkip(err) {
		t.Errorf("prepare after a new push: %v, want a skip", err)
	}
	f.UpdatePull(repoA, pr.Number, func(p *forge.PullRequest) { p.State = forge.StateClosed; p.HeadSHA = pr.HeadSHA })
	if _, err := New().Prepare(t.Context(), f, repo, job); !isSkip(err) {
		t.Errorf("prepare of a closed pull: %v, want a skip", err)
	}
}

func isSkip(err error) bool {
	var s *features.SkipError
	return errors.As(err, &s)
}

const reviewJSON = `{"verdict":"request_changes","summary":"Two problems.","findings":[
	{"path":"main.go","line":2,"severity":"major","title":"Bug","body":"This breaks.","suggestion":"func a() { return }"},
	{"path":"main.go","start_line":1,"line":3,"severity":"minor","title":"Range","body":"Spans lines.","suggestion":"x"},
	{"path":"docs/README.md","line":9,"severity":"nit","title":"Elsewhere","body":"Not in the diff."}]}`

func TestPublish(t *testing.T) {
	tests := []struct {
		name        string
		mode        features.Mode
		options     string
		dry         bool
		wantVerdict forge.Verdict
		wantPosted  bool
	}{
		{"apply requests changes", features.ModeApply, "", false, forge.VerdictRequestChanges, true},
		{"apply with option off comments", features.ModeApply, `{"request_changes":false}`, false, forge.VerdictComment, true},
		{"suggest never requests changes", features.ModeSuggest, "", false, forge.VerdictComment, true},
		{"dry run writes nothing", features.ModeApply, "", true, forge.VerdictRequestChanges, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
			pr := addPull(f, forge.PullRequest{})
			job := features.Job{ID: "j1", Mode: tt.mode, Options: json.RawMessage(tt.options),
				Subject: forge.PullSubject(pr.Number), HeadSHA: pr.HeadSHA, DryRun: tt.dry}
			prev, err := New().Publish(t.Context(), f, repo, job, json.RawMessage(reviewJSON), tt.dry)
			if err != nil {
				t.Fatal(err)
			}
			if prev.Verdict != string(tt.wantVerdict) {
				t.Errorf("preview verdict = %q, want %q", prev.Verdict, tt.wantVerdict)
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
				if len(reviews) != 0 || f.Calls("PostReview") != 0 {
					t.Fatalf("dry run posted %d reviews", len(reviews))
				}
				return
			}
			if len(reviews) != 1 || reviews[0].Verdict != tt.wantVerdict || reviews[0].HeadSHA != pr.HeadSHA {
				t.Fatalf("reviews = %+v", reviews)
			}
			if tt.wantVerdict == forge.VerdictComment && !strings.Contains(reviews[0].Body, "does not block the merge") {
				t.Error("a downgraded request_changes must say so")
			}
		})
	}
}

func TestPublishOncePerHead(t *testing.T) {
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{})
	job := features.Job{ID: "j1", Mode: features.ModeApply, Subject: forge.PullSubject(pr.Number), HeadSHA: pr.HeadSHA}
	for i := range 2 {
		prev, err := New().Publish(t.Context(), f, repo, job, json.RawMessage(reviewJSON), false)
		if err != nil {
			t.Fatal(err)
		}
		if prev.AlreadyPosted != (i == 1) {
			t.Errorf("publish %d: already posted = %v", i, prev.AlreadyPosted)
		}
	}
	if n := len(f.Reviews(repoA, pr.Number)); n != 1 {
		t.Errorf("reviews = %d, want one per head", n)
	}
}

// The bot reviews in place of the handle, so the handle's request would
// otherwise stay open on the pull request for good.
func TestPublishClearsTheHandlesRequest(t *testing.T) {
	f, repo := setup(t)
	f.SetHandle("OakAssistant")
	pr := addPull(f, forge.PullRequest{RequestedReviewers: []string{"dave", "oakassistant"}})
	job := features.Job{ID: "j1", Mode: features.ModeSuggest, Subject: forge.PullSubject(pr.Number), HeadSHA: pr.HeadSHA}

	if _, err := New().Publish(t.Context(), f, repo, job, json.RawMessage(reviewJSON), true); err != nil {
		t.Fatal(err)
	}
	if n := f.Calls("RemoveReviewRequest"); n != 0 {
		t.Fatalf("a dry run removed %d review requests", n)
	}

	prev, err := New().Publish(t.Context(), f, repo, job, json.RawMessage(reviewJSON), false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.GetPull(t.Context(), repoA, pr.Number)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.RequestedReviewers, []string{"dave"}) {
		t.Errorf("requested reviewers = %v, want only dave", got.RequestedReviewers)
	}
	if slices.ContainsFunc(prev.Notes, func(n string) bool { return strings.Contains(n, "review request") }) {
		t.Errorf("notes = %v", prev.Notes)
	}

	// A failure does not undo the review; it is only a note.
	f.FailNext("RemoveReviewRequest", forge.ErrForbidden)
	job.HeadSHA = "sha2"
	f.PushPull(repoA, pr.Number, "sha2")
	f.UpdatePull(repoA, pr.Number, func(p *forge.PullRequest) { p.RequestedReviewers = append(p.RequestedReviewers, "OakAssistant") })
	prev, err = New().Publish(t.Context(), f, repo, job, json.RawMessage(reviewJSON), false)
	if err != nil {
		t.Fatal(err)
	}
	if !prev.Posted || !slices.ContainsFunc(prev.Notes, func(n string) bool { return strings.Contains(n, "review request for OakAssistant") }) {
		t.Errorf("posted = %v, notes = %v", prev.Posted, prev.Notes)
	}
}

// Nothing is written to a pull request that does not ask the handle.
func TestPublishLeavesOtherRequestsAlone(t *testing.T) {
	f, repo := setup(t)
	f.SetHandle("OakAssistant")
	pr := addPull(f, forge.PullRequest{RequestedReviewers: []string{"dave"}})
	job := features.Job{ID: "j1", Mode: features.ModeSuggest, Subject: forge.PullSubject(pr.Number), HeadSHA: pr.HeadSHA}
	if _, err := New().Publish(t.Context(), f, repo, job, json.RawMessage(reviewJSON), false); err != nil {
		t.Fatal(err)
	}
	if n := f.Calls("RemoveReviewRequest"); n != 0 {
		t.Errorf("RemoveReviewRequest called %d times although the handle was not requested", n)
	}
}

// A request for a head whose review is over gets no second review, so the
// request is taken off instead of staying open; while the job is still on
// its way, Publish will do that.
func TestRequestForAReviewedHeadIsCleared(t *testing.T) {
	f, repo := setup(t)
	f.SetHandle("OakAssistant")
	pr := addPull(f, forge.PullRequest{RequestedReviewers: []string{"dave", "oakassistant"}})
	requested := forge.Event{Kind: forge.EventPullReviewRequested, Repo: repoA, Subject: forge.PullSubject(pr.Number), Pull: &pr}

	New().TriggerExists(t.Context(), f, repo, requested, false)
	opened := requested
	opened.Kind = forge.EventPullOpened
	New().TriggerExists(t.Context(), f, repo, opened, true)
	if n := f.Calls("RemoveReviewRequest"); n != 0 {
		t.Fatalf("%d requests removed for a job that still runs or an event that asks nothing", n)
	}

	New().TriggerExists(t.Context(), f, repo, requested, true)
	got, err := f.GetPull(t.Context(), repoA, pr.Number)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.RequestedReviewers, []string{"dave"}) {
		t.Errorf("requested reviewers = %v, want only dave", got.RequestedReviewers)
	}
}

func TestPublishWithoutHandleLeavesRequests(t *testing.T) {
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{RequestedReviewers: []string{"dave"}})
	job := features.Job{ID: "j1", Mode: features.ModeSuggest, Subject: forge.PullSubject(pr.Number), HeadSHA: pr.HeadSHA}
	if _, err := New().Publish(t.Context(), f, repo, job, json.RawMessage(reviewJSON), false); err != nil {
		t.Fatal(err)
	}
	if n := f.Calls("RemoveReviewRequest"); n != 0 {
		t.Errorf("RemoveReviewRequest called %d times without a handle", n)
	}
}

func TestPublishCapsAndRejects(t *testing.T) {
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{})
	job := features.Job{ID: "j1", Mode: features.ModeApply, Subject: forge.PullSubject(pr.Number), HeadSHA: pr.HeadSHA,
		Options: json.RawMessage(`{"inline_min_severity":"nit","max_inline_comments":25}`)}

	var many []string
	for range featurekit.MaxFindings + 5 {
		many = append(many, `{"path":"main.go","line":1,"severity":"nit","title":"t","body":"b"}`)
	}
	raw := `{"verdict":"comment","summary":"` + strings.Repeat("s", featurekit.MaxSummaryLen+50) + `","findings":[` + strings.Join(many, ",") + `]}`
	prev, err := New().Publish(t.Context(), f, repo, job, json.RawMessage(raw), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(prev.Comments) != featurekit.MaxFindings || len(prev.Notes) < 2 {
		t.Errorf("comments = %d, notes = %q", len(prev.Comments), prev.Notes)
	}

	for _, bad := range []string{`{"verdict":"approve","summary":"x","findings":[]}`, `{"verdict":"comment","summary":"x","findings":[],"extra":1}`, `nope`} {
		if _, err := New().Publish(t.Context(), f, repo, job, json.RawMessage(bad), false); !errors.As(err, new(*features.PermanentError)) {
			t.Errorf("publish %s: %v, want a permanent error", bad, err)
		}
	}
	if f.Calls("PostReview") != 0 {
		t.Error("an invalid result reached the forge")
	}
}

func TestCodeFenceOutlastsBackticks(t *testing.T) {
	if got := codeFence("a ```` b"); got != "`````" {
		t.Errorf("fence = %q", got)
	}
	if got := codeFence("plain"); got != "```" {
		t.Errorf("fence = %q", got)
	}
}

func TestPublishDefusesModelText(t *testing.T) {
	const zw = "@\u200b"
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{})
	job := features.Job{ID: "j1", Mode: features.ModeApply, Subject: forge.PullSubject(pr.Number), HeadSHA: pr.HeadSHA}
	res := featurekit.ReviewResult{Verdict: "comment", Summary: "cc @summary <!-- oakassistant:issue_triage -->",
		Findings: []featurekit.ReviewFinding{
			{Path: "main.go", Line: 2, Severity: "major", Title: "ping @title", Body: "cc @body\n```\nopen fence",
				Suggestion: "@keep(x)\n<!-- oakassistant:pr_review:other -->"},
			{Path: "main.go", Line: 2, Severity: "minor", Title: "t", Body: "b", Suggestion: "x\n```\n@escaped"},
			{Path: "docs/a`b.md\n@path", Line: 9, Severity: "nit", Title: "folded @folded", Body: "cc @foldedbody"},
		}}
	raw, _ := json.Marshal(res)
	prev, err := New().Publish(t.Context(), f, repo, job, raw, true)
	if err != nil {
		t.Fatal(err)
	}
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

func setupTwoHunks(t *testing.T) (*forgetest.Fake, forge.Repository, features.Job) {
	t.Helper()
	f, repo := setup(t)
	pr := f.AddPull(repoA, forge.PullRequest{Author: forge.User{Login: "alice"}})
	f.SetDiff(repoA, pr.Number, twoHunks)
	job := features.Job{ID: "j1", Mode: features.ModeApply, Subject: forge.PullSubject(pr.Number), HeadSHA: pr.HeadSHA}
	return f, repo, job
}

func publishFindings(t *testing.T, f forge.Forge, repo forge.Repository, job features.Job, dry bool, fs ...featurekit.ReviewFinding) features.Preview {
	t.Helper()
	raw, err := json.Marshal(featurekit.ReviewResult{Verdict: "comment", Summary: "Summary.", Findings: fs})
	if err != nil {
		t.Fatal(err)
	}
	prev, err := New().Publish(t.Context(), f, repo, job, raw, dry)
	if err != nil {
		t.Fatal(err)
	}
	return prev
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
			f, repo, job := setupTwoHunks(t)
			fd := tt.finding
			if fd.Severity == "" {
				fd.Severity = "major"
			}
			fd.Title, fd.Body = "Problem", "What goes wrong."
			prev := publishFindings(t, f, repo, job, true, fd)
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
			if !strings.HasSuffix(prev.Body, "<!-- oakassistant:pr_review:"+job.HeadSHA+" -->") {
				t.Errorf("the marker is not last:\n%s", prev.Body)
			}
		})
	}
}

func TestPublishPostsWhatThePreviewShows(t *testing.T) {
	f, repo, job := setupTwoHunks(t)
	prev := publishFindings(t, f, repo, job, false,
		featurekit.ReviewFinding{Path: "main.go", Line: 13, Severity: "minor", Title: "Later", Body: "b"},
		featurekit.ReviewFinding{Path: "main.go", StartLine: 2, Line: 3, Severity: "critical", Title: "Range", Body: "b", Suggestion: "a\nb"},
		featurekit.ReviewFinding{Path: "gen.bin", Line: 4, Severity: "major", Title: "Off", Body: "b"},
		featurekit.ReviewFinding{Severity: "nit", Title: "General", Body: "b"},
	)
	reviews := f.Reviews(repoA, job.Subject.Number)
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

// staleDiff hands Publish a diff with a line the forge does not have, so
// the forge folds that comment.
type staleDiff struct{ *forgetest.Fake }

func (s staleDiff) GetPullDiff(ctx context.Context, r forge.Repo, n int) (forge.Diff, error) {
	d, err := s.Fake.GetPullDiff(ctx, r, n)
	d.Files = append(slices.Clone(d.Files), forge.FilePatch{Path: "extra.go", Patch: "@@ -0,0 +1 @@\n+x"})
	return d, err
}

func TestPublishPreviewAfterForgeFallback(t *testing.T) {
	f, repo, job := setupTwoHunks(t)
	prev := publishFindings(t, staleDiff{f}, repo, job, false,
		featurekit.ReviewFinding{Path: "main.go", Line: 2, Severity: "major", Title: "Kept", Body: "b"},
		featurekit.ReviewFinding{Path: "extra.go", Line: 1, Severity: "major", Title: "Refused", Body: "b"},
	)
	rv := f.Reviews(repoA, job.Subject.Number)[0]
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
		options   string
		inline    []int
		collapsed []string
	}{
		{"defaults", ``, []int{2, 3, 12, 13}, []string{"Nit4"}},
		{"everything", `{"inline_min_severity":"nit"}`, []int{2, 3, 12, 13, 4}, nil},
		{"threshold major, cap 2", `{"inline_min_severity":"major","max_inline_comments":2}`, []int{2, 3}, []string{"Major12", "Minor13", "Nit4"}},
		{"cap 0", `{"max_inline_comments":0}`, nil, []string{"Critical2", "Major3", "Major12", "Minor13", "Nit4"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo, job := setupTwoHunks(t)
			job.Options = json.RawMessage(tt.options)
			prev := publishFindings(t, f, repo, job, true, findings...)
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

func TestStats(t *testing.T) {
	got := stats([]featurekit.ReviewFinding{{Severity: "nit"}, {Severity: "critical"}, {Severity: "nit"}, {Severity: "odd"}})
	if got != "Findings: 1 critical, 2 nit, 1 other" {
		t.Errorf("stats = %q", got)
	}
	if got := stats(nil); got != "No findings." {
		t.Errorf("stats = %q", got)
	}
}

func TestDefaultLayout(t *testing.T) {
	f, repo, job := setupTwoHunks(t)
	job.Mode = features.ModeSuggest
	raw := `{"verdict":"request_changes","summary":"Adds a and b.","findings":[
		{"path":"main.go","line":2,"severity":"major","title":"Inline","body":"Inline body.","suggestion":"func a() { return }"},
		{"severity":"minor","title":"General point","body":"Add a migration."},
		{"path":"main.go","severity":"minor","title":"File point","body":"Split the file."},
		{"path":"docs/a.md","line":9,"severity":"minor","title":"Off diff","body":"Not changed here."},
		{"path":"main.go","line":3,"severity":"nit","title":"Small","body":"Rename."}]}`
	prev, err := New().Publish(t.Context(), f, repo, job, json.RawMessage(raw), true)
	if err != nil {
		t.Fatal(err)
	}
	wantBody := "**OakAssistant review** of " + featurekit.ShortSHA(job.HeadSHA) + " · Findings: 1 major, 3 minor, 1 nit\n\nAdds a and b.\n\n" +
		"_The reviewer asked for changes before merging. This repository only lets OakAssistant comment, so the review does not block the merge._\n\n" +
		"#### General\n\n**Minor: General point**\n\nAdd a migration.\n\n" +
		"#### Files\n\n`main.go`\n\n**Minor: File point**\n\nSplit the file.\n\n" +
		"#### Outside the diff\n\n`docs/a.md:9`\n\n**Minor: Off diff**\n\nNot changed here.\n\n" +
		"<details>\n<summary>1 more finding (lower severity or over the inline limit)</summary>\n\n`main.go:3`\n\n**Nit: Small**\n\nRename.\n\n</details>\n\n" +
		"<!-- oakassistant:pr_review:" + job.HeadSHA + " -->"
	if prev.Body != wantBody {
		t.Errorf("body =\n%s\nwant\n%s", prev.Body, wantBody)
	}
	if len(prev.Comments) != 1 || prev.Comments[0].Body != "**Major: Inline**\n\nInline body.\n\n```suggestion\nfunc a() { return }\n```" {
		t.Errorf("comments = %+v", prev.Comments)
	}
}

func TestCustomTemplates(t *testing.T) {
	f, repo, job := setupTwoHunks(t)
	job.Options = json.RawMessage(`{"comment_template":"[{{severity}}] {{title}} ({{lines}} of {{path}})\n\n{{body}}",` +
		`"summary_template":"Review of {{sha}}: {{stats}}\n\n\n\n{{verdict_note}}\n\n{{summary}}"}`)
	prev := publishFindings(t, f, repo, job, true,
		featurekit.ReviewFinding{Path: "main.go", StartLine: 2, Line: 3, Severity: "major", Title: "T {{body}}", Body: "B", Suggestion: "s"},
		featurekit.ReviewFinding{Path: "docs/a.md", Line: 9, Severity: "minor", Title: "Off", Body: "b"},
	)
	if len(prev.Comments) != 1 {
		t.Fatalf("comments = %+v", prev.Comments)
	}
	if got, want := prev.Comments[0].Body, "[Major] T {{body}} (lines 2-3 of `main.go`)\n\nB\n\n```suggestion\ns\n```"; got != want {
		t.Errorf("comment =\n%q\nwant\n%q", got, want)
	}
	wantStart := "Review of " + featurekit.ShortSHA(job.HeadSHA) + ": Findings: 1 major, 1 minor\n\nSummary.\n\n#### Outside the diff\n\n[Minor] Off (line 9 of `docs/a.md`)\n\nb\n\n<!--"
	if !strings.HasPrefix(prev.Body, wantStart) {
		t.Errorf("body =\n%q\nwant prefix\n%q", prev.Body, wantStart)
	}
}

func TestInvalidStoredTemplateFallsBack(t *testing.T) {
	f, repo, job := setupTwoHunks(t)
	job.Options = json.RawMessage(`{"comment_template":"{{nope}}","summary_template":"<!-- oakassistant:x {{findings}}"}`)
	prev := publishFindings(t, f, repo, job, true, featurekit.ReviewFinding{Path: "main.go", Line: 2, Severity: "major", Title: "T", Body: "B"})
	if len(prev.Comments) != 1 || !strings.HasPrefix(prev.Comments[0].Body, "**Major: T**") ||
		!strings.HasPrefix(prev.Body, "**OakAssistant review**") {
		t.Errorf("did not fall back to the defaults: %+v", prev)
	}
	notes := strings.Join(prev.Notes, " ")
	if !strings.Contains(notes, "comment_template") || !strings.Contains(notes, "summary_template") {
		t.Errorf("notes = %q, want both invalid templates named", prev.Notes)
	}
}

func TestTemplateValidation(t *testing.T) {
	tests := []struct {
		name, tmpl string
		summary    bool
		want       string // "" means valid
	}{
		{"empty", "", false, ""},
		{"default comment", DefaultCommentTemplate, false, ""},
		{"default summary", DefaultSummaryTemplate, true, ""},
		{"spaces in braces", "{{ title }}", false, ""},
		{"unknown named", "{{title}} {{author}} {{who}} {{author}}", false, "{{author}}, {{who}};"},
		{"summary name in a comment", "{{findings}}", false, "{{findings}}"},
		{"unclosed", "{{title}} {{body", false, "without a closing"},
		{"marker", "x <!-- oakassistant:pr_review:abc -->", true, "must not contain"},
		{"too long", strings.Repeat("é", MaxCommentTemplate+1), false, "at most 2000 characters"},
		{"lone closing braces are text", "a }} b {{title}}", false, ""},
		{"suggestion after text", "Fix: {{suggestion}}", false, "must have {{suggestion}} on a line of its own"},
		{"findings in a quote", "> {{findings}}", true, "must have {{findings}} on a line of its own"},
		{"suggestion indented alone", "{{title}}\n  {{ suggestion }}  ", false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			field, allowed, limit := "comment_template", CommentPlaceholders, MaxCommentTemplate
			if tt.summary {
				field, allowed, limit = "summary_template", SummaryPlaceholders, MaxSummaryTemplate
			}
			err := validateTemplate(field, tt.tmpl, allowed, limit)
			if (err == nil) != (tt.want == "") {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
			if err != nil && (!strings.Contains(err.Error(), tt.want) || !strings.HasPrefix(err.Error(), field)) {
				t.Errorf("error = %q, want it to name %s and contain %q", err, field, tt.want)
			}
		})
	}
}

func TestTemplateRender(t *testing.T) {
	tests := []struct {
		name, tmpl, required string
		values               map[string]string
		want                 string
	}{
		{"one pass", "{{title}}|{{body}}", "body", map[string]string{"title": "{{body}}", "body": "b"}, "{{body}}|b"},
		{"empty placeholder lines collapse", "A\n\n{{verdict_note}}\n\n\n{{summary}}\n\n{{findings}}\n", "findings",
			map[string]string{"summary": "S"}, "A\n\nS"},
		{"blank lines inside a value stay", "{{summary}}\n\n{{findings}}", "findings",
			map[string]string{"summary": "S", "findings": "```\na\n\n\n\nb\n```"}, "S\n\n```\na\n\n\n\nb\n```"},
		{"missing required is appended", "Head {{sha}}", "findings",
			map[string]string{"sha": "abc", "findings": "F"}, "Head abc\n\nF"},
		{"blocks get blank lines around them", "<details>\n  {{suggestion}}\n</details>", "suggestion",
			map[string]string{"suggestion": "```suggestion\n@x\n```"}, "<details>\n\n```suggestion\n@x\n```\n\n</details>"},
		{"text next to an empty value stays", "Lines: {{lines}}\n{{title}}", "suggestion",
			map[string]string{"title": "T"}, "Lines:\nT"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			allowed := append(slices.Clone(CommentPlaceholders), SummaryPlaceholders...)
			ct, err := compileTemplate("x", tt.tmpl, tt.tmpl, allowed, 10000, tt.required)
			if err != nil {
				t.Fatal(err)
			}
			if got := ct.render(tt.values); got != tt.want {
				t.Errorf("render = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestValidateOptions(t *testing.T) {
	tests := []struct {
		options string
		want    string // "" means valid
	}{
		{``, ""},
		{`{}`, ""},
		{string(New().Info().DefaultOptions), ""},
		{`{"inline_min_severity":"critical","max_inline_comments":0}`, ""},
		{`{"max_inline_comments":25,"instructions":"Focus on SQL."}`, ""},
		{`{"comment_template":"{{severity}} {{title}}","summary_template":"{{summary}}"}`, ""},
		{`{"inline_min_severity":"blocker"}`, "inline_min_severity must be one of critical, major, minor or nit"},
		{`{"max_inline_comments":-1}`, "max_inline_comments must be between 0 and 25"},
		{`{"max_inline_comments":26}`, "max_inline_comments must be between 0 and 25"},
		{`{"max_inline_comments":"3"}`, "max_inline_comments must be a"},
		{`{"instructions":"` + strings.Repeat("a", MaxInstructions+1) + `"}`, "instructions may be at most 4000 characters"},
		{`{"comment_template":"{{sha}}"}`, "comment_template uses the unknown placeholder(s) {{sha}}"},
		{`{"summary_template":"{{title}}"}`, "summary_template uses the unknown placeholder(s) {{title}}"},
		{`{"summary_template":"` + strings.Repeat("a", MaxSummaryTemplate+1) + `"}`, "summary_template may be at most 4000 characters"},
		{`{"template":"x"}`, "unknown field"},
	}
	for _, tt := range tests {
		err := New().ValidateOptions(json.RawMessage(tt.options))
		if (err == nil) != (tt.want == "") || (err != nil && !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("ValidateOptions(%.60s) = %v, want %q", tt.options, err, tt.want)
		}
	}
}

func TestDefaultOptions(t *testing.T) {
	var got map[string]any
	if err := json.Unmarshal(New().Info().DefaultOptions, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"auto_review": false, "review_drafts": false, "request_changes": true, "inline_min_severity": "minor",
		"max_inline_comments": float64(15), "instructions": "", "comment_template": "", "summary_template": ""}
	if len(got) != len(want) {
		t.Fatalf("defaults = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("default %s = %v, want %v", k, got[k], v)
		}
	}
	o := features.ParseOptions[Options](nil)
	if o.inlineMinRank() != severityRank[DefaultInlineMinSeverity] || o.maxInline() != DefaultMaxInlineComments {
		t.Errorf("absent options do not mean the defaults: %+v", o)
	}
}

// noSuggestions is a forge that does not apply suggestion blocks.
type noSuggestions struct{ *forgetest.Fake }

func (n noSuggestions) Capabilities() forge.Capabilities {
	c := n.Fake.Capabilities()
	c.Suggestions = false
	return c
}

func TestPublishWithoutSuggestionBlocks(t *testing.T) {
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{})
	job := features.Job{ID: "j1", Mode: features.ModeSuggest, Subject: forge.PullSubject(pr.Number), HeadSHA: pr.HeadSHA}
	prev, err := New().Publish(t.Context(), noSuggestions{f}, repo, job, json.RawMessage(reviewJSON), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(prev.Comments) != 2 {
		t.Fatalf("inline comments = %+v", prev.Comments)
	}
	for _, c := range prev.Comments {
		if strings.Contains(c.Body, "```suggestion") || !strings.Contains(c.Body, "Suggested replacement") {
			t.Errorf("a forge without suggestions got a suggestion block:\n%s", c.Body)
		}
	}
}
