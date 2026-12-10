package e2e

import (
	"fmt"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

func TestPullRequestReviewEndToEnd(t *testing.T) {
	review := `{"verdict":"request_changes","summary":"b() duplicates a().","findings":[
		{"path":"main.go","line":3,"severity":"major","title":"Duplicate","body":"b does what a does.","suggestion":"func b() { a() }"},
		{"path":"main.go","start_line":1,"line":2,"severity":"major","title":"Empty a","body":"a does nothing.","suggestion":"package main\nfunc a() { return }"},
		{"severity":"minor","title":"Changelog","body":"Add a changelog entry."},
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
	// Both majors are inline, ordered by line; the range carries a
	// suggestion block that replaces exactly lines 1-2.
	if len(rv.Comments) != 2 {
		t.Fatalf("inline comments = %+v", rv.Comments)
	}
	if c := rv.Comments[0]; c.Path != "main.go" || c.StartLine != 1 || c.Line != 2 ||
		!strings.Contains(c.Body, "```suggestion\npackage main\nfunc a() { return }\n```") {
		t.Errorf("range comment = %+v", c)
	}
	if c := rv.Comments[1]; c.Path != "main.go" || c.StartLine != 0 || c.Line != 3 ||
		!strings.Contains(c.Body, "```suggestion\nfunc b() { a() }\n```") {
		t.Errorf("line comment = %+v", c)
	}
	general, outside := strings.Index(rv.Body, "#### General"), strings.Index(rv.Body, "#### Outside the diff")
	if general < 0 || outside < general ||
		!strings.Contains(rv.Body[general:outside], "Add a changelog entry.") ||
		!strings.Contains(rv.Body[outside:], "`README.md:1`") || !strings.Contains(rv.Body[outside:], "Mention the new functions.") ||
		!strings.HasSuffix(rv.Body, "<!-- oakassistant:pr_review:"+e.head+" -->") {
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

func TestReviewOutOfStepsSaysWhichLimit(t *testing.T) {
	e := newEnv(t, map[string]features.Mode{features.PRReview: features.ModeApply,
		features.IssueTriage: features.ModeOff, features.BugEnrichment: features.ModeOff},
		func(string, string) []agenttest.Turn { return nil })
	// A model that keeps reading and never finishes.
	e.llm.Respond = func(_ agenttest.Request, i int) agenttest.Turn {
		return agenttest.ToolTurn("read_file", fmt.Sprintf(`{"path":"main.go","start_line":%d}`, i+1))
	}
	if err := store.PutSetting(t.Context(), e.db, store.SettingJobMaxSteps, map[string]int{features.PRReview: 5}); err != nil {
		t.Fatal(err)
	}

	pr := e.fake.AddPull(repoA, forge.PullRequest{Title: "Add functions", Author: forge.User{Login: "alice"},
		HeadSHA: e.head, BaseSHA: e.base, HeadRef: "feature", BaseRef: "main"})
	e.fake.SetDiff(repoA, pr.Number, forge.Diff{Files: []forge.FilePatch{{Path: "main.go", Status: forge.FileModified,
		Additions: 2, Patch: "@@ -1 +1,3 @@\n package main\n+func a() {}\n+func b() {}"}}})
	e.poll()
	e.settle()

	list := e.jobs()
	if len(list) != 1 {
		t.Fatalf("jobs = %d", len(list))
	}
	j := list[0]
	want := "The review was not finished after 5 steps. Raise the steps for pull request reviews under Settings, then retry."
	if j.State != jobs.StateFailed || j.Error != want || j.ErrorKind != jobapi.ErrorSteps || j.Attempt != 1 {
		t.Errorf("state %s, attempt %d, kind %q, error %q", j.State, j.Attempt, j.ErrorKind, j.Error)
	}
	if j.Limits.MaxSteps != 5 || j.Steps() != 5 || len(e.llm.Requests()) != 5 {
		t.Errorf("limits %+v, steps %d, LLM requests %d", j.Limits, j.Steps(), len(e.llm.Requests()))
	}
	if len(e.fake.Reviews(repoA, pr.Number)) != 0 {
		t.Error("a job out of steps published a review")
	}
	e.noSecrets()
}
