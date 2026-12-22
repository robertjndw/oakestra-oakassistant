package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// A repository that turned private after the save stops a run that would
// carry its content into a public one: the check at the start of each run
// repeats the save's, with today's visibility, before any model call.
func TestVisibilityIsCheckedWhenARunStarts(t *testing.T) {
	h := newHarness(t)
	docs := h.addDocs()
	d := yamlDef(t, `
name: Look and tell
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: look
          on: issue
steps:
  - id: look
    uses: agent.run
    with:
      repository: fake:oak/app
      prompt: Look.
      output:
        summary: string
  - uses: forge.comment
    with:
      body: "{{ steps.look.output.summary }}"
`)
	d.SetRepositories("fake:oak/docs")
	h.do(func(e *Engine) error {
		_, err := e.Save(t.Context(), SaveRequest{Definition: d, By: "admin"})
		return err
	})

	h.forge.SetPrivate(repoA, true)
	is := h.forge.AddIssue(repoDocs, "maint", "Where is it?", "")
	cm := h.forge.AddComment(repoDocs, forge.IssueSubject(is.Number), "maint", "/oak look")
	h.handleIn(docs, forge.Event{Kind: forge.EventCommentCreated, Subject: forge.IssueSubject(is.Number), Comment: &cm})
	h.settle()
	r := h.only()
	h.wantRun(r.ID, StateFailed, StateFailed)
	reason := h.run(r.ID).Reason
	if !strings.Contains(reason, "The run did not start") || !strings.Contains(reason, "allow_private_to_public") {
		t.Errorf("reason = %q", reason)
	}
	if n := len(h.decider.asked); n != 0 {
		t.Errorf("%d questions asked", n)
	}
	for _, row := range h.steps(r.ID) {
		if row.JobID != "" || row.State == StateDone || row.State == StateRunning {
			t.Errorf("step %s is %s with job %q", row.Path, row.State, row.JobID)
		}
	}

	// With the repository public again the same run is retried and goes on.
	h.forge.SetPrivate(repoA, false)
	h.do(func(e *Engine) error { _, err := e.Retry(t.Context(), r.ID); return err })
	h.settle()
	if got := h.runs(); len(got) == 0 || got[0].State == StateFailed && strings.Contains(got[0].Reason, "did not start") {
		t.Errorf("after the retry: %+v", got)
	}
}

// A forge that does not answer while a run's visibility is checked says
// nothing about the repositories: the run waits and goes on once it does.
func TestVisibilityWaitsForTheForge(t *testing.T) {
	h := newHarness(t)
	docs := h.addDocs()
	d := yamlDef(t, `
name: Look and tell
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: look
          on: issue
steps:
  - id: look
    uses: agent.run
    with:
      repository: fake:oak/app
      prompt: Look.
      output:
        summary: string
  - uses: forge.comment
    with:
      body: "{{ steps.look.output.summary }}"
`)
	d.SetRepositories("fake:oak/docs")
	h.do(func(e *Engine) error {
		_, err := e.Save(t.Context(), SaveRequest{Definition: d, By: "admin"})
		return err
	})
	is := h.forge.AddIssue(repoDocs, "maint", "Where is it?", "")
	cm := h.forge.AddComment(repoDocs, forge.IssueSubject(is.Number), "maint", "/oak look")
	h.handleIn(docs, forge.Event{Kind: forge.EventCommentCreated, Subject: forge.IssueSubject(is.Number), Comment: &cm})
	h.forge.FailNext("Discover", forge.ErrUnavailable)
	h.tickEngine(1)
	r := h.only()
	if r.State != StateRunning || len(h.prepared) != 0 {
		t.Fatalf("after the forge failed the run is %s (%s)", r.State, r.Reason)
	}
	for _, row := range h.steps(r.ID) {
		if row.JobID != "" {
			t.Errorf("step %s has a job before the check passed", row.Path)
		}
	}
	h.clock.Advance(time.Hour)
	h.tickEngine(1)
	h.settle()
	if r := h.only(); r.State == StateFailed || len(h.steps(r.ID)) == 0 {
		t.Errorf("once the forge answered the run is %s (%s)", r.State, r.Reason)
	}
}

// A pull request's question carries its changed paths, which the stored
// item does not hold; a language model's answer is stored with its source
// and the skip says which model decided.
func TestQuestionShowsChangedPathsAndNamesTheModel(t *testing.T) {
	h := newHarness(t)
	d := yamlDef(t, `
name: Docs follow-up
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: docs
          on: pull
if:
  ask: Does this change behaviour the docs describe?
steps:
  - uses: forge.comment
    with:
      body: Docs needed.
`)
	h.save(d)
	pr := h.forge.AddPull(repoA, forge.PullRequest{Title: "Retry", Body: "Adds retries.", Author: forge.User{Login: "maint"}, HeadRef: "x"})
	h.forge.SetDiff(repoA, pr.Number, forge.Diff{Files: []forge.FilePatch{{Path: "api/retry.go"}, {Path: "README.md"}}})
	h.decider.answers = map[string]Answer{"Does this change behaviour the docs describe?": {Yes: false, Probability: 0,
		Reason: "Only tests changed.", Source: SourceLanguageModel, Model: "review-model", Fallback: true}}
	h.handle(h.command(forge.PullSubject(pr.Number), "maint", "/oak docs"))
	h.settle()
	if len(h.decider.asked) != 1 || !strings.Contains(h.decider.asked[0].Subject, "changed paths:\n  api/retry.go\n  README.md\n") ||
		!strings.Contains(h.decider.asked[0].Subject, "title: Retry") {
		t.Fatalf("asked %+v", h.decider.asked)
	}
	r := h.only()
	h.wantRun(r.ID, StateSkipped, StateSkipped)
	got := h.run(r.ID)
	want := `The workflow's condition did not hold; the language model answered no to "Does this change behaviour the docs describe?". ` +
		"The decision model did not answer, so the language model decided. Only tests changed."
	if got.Reason != want {
		t.Errorf("reason = %q", got.Reason)
	}
	dec := got.Decisions["Does this change behaviour the docs describe?"]
	if dec.Source != SourceLanguageModel || dec.Model != "review-model" || !dec.Fallback {
		t.Errorf("stored %+v", dec)
	}
}

// docsFollowUp is the docs follow-up example workflow (workflow/testdata) on the
// harness's repositories.
func docsFollowUp(t *testing.T) *workflow.Definition {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "workflow", "testdata", "docs-follow-up.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	y := strings.ReplaceAll(string(raw), "github:oakestra/oakestra", repoRefA)
	return yamlDef(t, strings.ReplaceAll(y, "github:oakestra/docs", "fake:oak/docs"))
}

// docsScenario opens a pull request the decider says yes to and lets the
// run finish: one docs pull request, one link comment.
func docsScenario(h *harness) (runID string) {
	h.t.Helper()
	h.addDocs()
	h.decider.answers = map[string]Answer{"Does this pull request change behaviour that the Oakestra docs describe?": {Yes: true, Probability: 0.9}}
	h.results["agent.run"] = func(int) string { return `{"changes":true,"outputs":{"output":{"title":"Docs","summary":"Updated."}}}` }
	h.save(docsFollowUp(h.t))
	pr := h.forge.AddPull(repoA, forge.PullRequest{Title: "Retry", Author: forge.User{Login: "alice"}, HeadRef: "x"})
	h.handle(pullEvent(forge.EventPullOpened, pr))
	h.settle()
	// A replayed event is the same trigger.
	h.handle(pullEvent(forge.EventPullOpened, pr))
	h.settle()
	return h.only().ID
}

// wantDocsDone checks the end of docsScenario. crashed is the point a
// crash stopped the engine at, "" for none: a crash before an answer or a
// step's result was stored asks or finalizes once more, which writes
// nothing, since nothing acted on the lost one.
func (h *harness) wantDocsDone(runID, crashed string) {
	h.t.Helper()
	h.wantRun(runID, StateDone, StateDone)
	h.wantEffectsOnce()
	again := 0
	if crashed == "step:agent.run:finalized" || crashed == "db:complete-step" {
		again = 1
	}
	if n := h.callCount("agent.run"); n < 1 || n > 1+again {
		h.t.Errorf("the agent finished %d times", n)
	}
	var jobsN int
	if err := h.db.QueryRowContext(h.t.Context(), `SELECT COUNT(*) FROM jobs WHERE owner = 'engine'`).Scan(&jobsN); err != nil {
		h.t.Fatal(err)
	}
	if jobsN != 1 {
		h.t.Errorf("%d jobs, want 1", jobsN)
	}
	again = 0
	if crashed == "db:store-answer" {
		again = 1
	}
	if n := len(h.decider.asked); n < 1 || n > 1+again {
		h.t.Errorf("the question was asked %d times", n)
	}
	if d := h.run(runID).Decisions; len(d) != 1 {
		h.t.Errorf("stored answers %+v", d)
	}
	n := 0
	for i := 1; i < 10; i++ {
		if p, err := h.forge.GetPull(h.t.Context(), repoDocs, i); err == nil && p.Author.Login == "oak-bot[bot]" {
			n++
		}
	}
	if n != 1 {
		h.t.Errorf("%d docs pull requests, want 1", n)
	}
}

// TestDocsFollowUpCrashAtEveryPoint stops the engine at each database
// write and step call of the docs follow-up in turn and rebuilds it on
// the same database: one question, one job, one docs pull request and one
// comment whatever the point.
func TestDocsFollowUpCrashAtEveryPoint(t *testing.T) {
	probe := newHarness(t)
	var points []string
	var mu sync.Mutex
	probe.hook = func(p string) { mu.Lock(); points = append(points, p); mu.Unlock() }
	probe.rebuild()
	probe.wantDocsDone(docsScenario(probe), "")
	if len(points) < 15 {
		t.Fatalf("only %d crash points", len(points))
	}
	for i, point := range points {
		t.Run(fmt.Sprintf("%03d %s", i, point), func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			var mu sync.Mutex
			n := 0
			crashed := ""
			h.hook = func(p string) {
				mu.Lock()
				n++
				hit := n == i+1
				if hit {
					crashed = p
				}
				mu.Unlock()
				if hit {
					panic(crash{point: p})
				}
			}
			h.rebuild()
			runID := docsScenario(h)
			if crashed == "" {
				t.Fatalf("never crashed at %s", point)
			}
			h.wantDocsDone(runID, crashed)
		})
	}
}

// An unknown repository is named with its place and what to do: the
// accounts there are, or that the account cannot see it.
func TestUnknownRepositoryWording(t *testing.T) {
	h := newHarness(t)
	for _, tt := range []struct{ ref, path, want string }{
		{"fake:oak/nope", "steps[0].with.repository",
			"The account fake cannot see the repository oak/nope. Correct the name, or give the account access to it where it is set up on the code host, then try again."},
		{"github:oak/app", "steps[0].with.repository", `No account is named "github". Write the name of one of the accounts under Integrations: fake.`},
	} {
		d := yamlDef(t, `
name: Look
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: look
          on: issue
steps:
  - id: look
    uses: agent.run
    with:
      repository: `+tt.ref+`
      prompt: Look.
`)
		d.SetRepositories(repoRefA)
		_, err := h.e.Save(t.Context(), SaveRequest{Definition: d})
		ps, _ := errors.AsType[workflow.Problems](err)
		found := false
		for _, p := range ps {
			if p.Path == tt.path && p.Message == tt.want {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: problems %v", tt.ref, ps)
		}
	}
}
