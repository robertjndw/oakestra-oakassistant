package e2e

import (
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

func TestPullRequestReviewEndToEnd(t *testing.T) {
	review := `{"verdict":"request_changes","summary":"b() duplicates a().","findings":[
		{"path":"main.go","line":3,"severity":"major","title":"Duplicate","body":"b does what a does.","suggestion":"func b() { a() }"},
		{"path":"README.md","line":1,"severity":"nit","title":"Docs","body":"Mention the new functions."}]}`
	e := newEnv(t, map[string]features.Mode{features.PRReview: features.ModeApply,
		features.IssueTriage: features.ModeOff, features.BugEnrichment: features.ModeOff},
		func(base, _ string) []agenttest.Turn {
			return []agenttest.Turn{agenttest.ToolTurn("git_diff", `{"base":"`+base+`","head":"HEAD"}`), agenttest.FinishTurn(review)}
		})

	pr := e.fake.AddPull(repoA, forge.PullRequest{Title: "Add functions", Author: forge.User{Login: "alice"},
		HeadSHA: e.head, BaseSHA: e.base, HeadRef: "feature", BaseRef: "main"})
	e.fake.SetDiff(repoA, pr.Number, forge.Diff{Files: []forge.FilePatch{{Path: "main.go", Status: forge.FileModified,
		Additions: 2, Patch: "@@ -1 +1,3 @@\n package main\n+func a() {}\n+func b() {}"}}})
	e.poll()
	e.settle()
	j := e.done(features.PRReview)

	reviews := e.fake.Reviews(repoA, pr.Number)
	if len(reviews) != 1 {
		t.Fatalf("reviews = %+v", reviews)
	}
	rv := reviews[0]
	if rv.HeadSHA != e.head || rv.Verdict != forge.VerdictRequestChanges {
		t.Errorf("review head %s verdict %s", rv.HeadSHA, rv.Verdict)
	}
	if len(rv.Comments) != 1 || rv.Comments[0].Path != "main.go" || rv.Comments[0].Line != 3 ||
		!strings.Contains(rv.Comments[0].Body, "```suggestion") {
		t.Errorf("inline comments = %+v", rv.Comments)
	}
	if !strings.Contains(rv.Body, "Mention the new functions.") || !strings.Contains(rv.Body, "oakassistant:pr_review:"+e.head) {
		t.Errorf("body = %s", rv.Body)
	}

	reqs := e.llm.Requests()
	if len(reqs) != 2 {
		t.Fatalf("LLM requests = %d", len(reqs))
	}
	if got := reqs[1].LastToolContent(); !strings.Contains(got, "+func b() {}") {
		t.Errorf("git_diff in the checkout did not show the change: %q", got)
	}
	for _, r := range reqs {
		if r.Model != "review-model" || r.Header.Get("Authorization") != "Bearer "+secretKey {
			t.Errorf("upstream request model %q auth %q", r.Model, r.Header.Get("Authorization"))
		}
	}
	if len(e.oakF.Services()) != 0 {
		t.Errorf("services left in Oakestra: %d", len(e.oakF.Services()))
	}
	if j.LLMRequests != 2 || len(j.Transcript) == 0 || len(j.Preview) == 0 {
		t.Errorf("usage %d, transcript %d bytes, preview %d bytes", j.LLMRequests, len(j.Transcript), len(j.Preview))
	}
	e.noSecrets()
}
