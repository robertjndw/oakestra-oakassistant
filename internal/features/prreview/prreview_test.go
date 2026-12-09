package prreview

import (
	"encoding/json"
	"errors"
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
	tests := []struct {
		name    string
		pull    forge.PullRequest
		kind    forge.EventKind
		options string
		want    bool
	}{
		{"opened", forge.PullRequest{}, forge.EventPullOpened, "", true},
		{"new head", forge.PullRequest{}, forge.EventPullHeadChanged, "", true},
		{"reopened", forge.PullRequest{}, forge.EventPullReopened, "", true},
		{"ready for review", forge.PullRequest{}, forge.EventPullReadyForReview, "", true},
		{"draft skipped", forge.PullRequest{Draft: true}, forge.EventPullOpened, "", false},
		{"draft with option", forge.PullRequest{Draft: true}, forge.EventPullOpened, `{"review_drafts":true}`, true},
		{"bot's own pull skipped", forge.PullRequest{Author: forge.User{Login: bot}}, forge.EventPullOpened, "", false},
		{"bot's own pull skipped, any case", forge.PullRequest{Author: forge.User{Login: "Oak-Bot[bot]"}}, forge.EventPullOpened, "", false},
		{"closed is ignored", forge.PullRequest{}, forge.EventPullClosed, "", false},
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
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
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
			if strings.Contains(prev.Comments[1].Body, "```suggestion") {
				t.Error("a multi-line finding must not become a suggestion block")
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

func TestPublishCapsAndRejects(t *testing.T) {
	f, repo := setup(t)
	pr := addPull(f, forge.PullRequest{})
	job := features.Job{ID: "j1", Mode: features.ModeApply, Subject: forge.PullSubject(pr.Number), HeadSHA: pr.HeadSHA}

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
