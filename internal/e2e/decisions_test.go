package e2e

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// TestFastTriageByDecisionModel runs an opened issue through a Fast triage
// (the decision model alone, no checkout and no agent) and the bug
// enrichment it queues, which runs the agent with the severity already
// decided.
func TestFastTriageByDecisionModel(t *testing.T) {
	e := newEnv(t, map[string]features.Mode{features.PRReview: features.ModeOff,
		features.IssueTriage: features.ModeSuggest, features.BugEnrichment: features.ModeSuggest},
		func(string, string) []agenttest.Turn {
			// Only the enrichment talks to the language model; it claims a
			// severity the decision model overrides.
			return []agenttest.Turn{agenttest.ToolTurn("grep", `{"pattern":"package"}`), agenttest.FinishTurn(enrichResult)}
		}, withJudge("judge"))
	e.fake.SetLabels(repoA, forge.Label{Name: "bug", Description: "Something is broken"}, forge.Label{Name: "docs"})
	e.fake.SetAssignable(repoA, "alice")
	is := e.fake.AddIssue(repoA, "erin", "Panic on start", "Running it panics.")
	e.poll()
	e.settle()

	tj := e.done(features.IssueTriage)
	if tj.DecisionModel != "judge" {
		t.Errorf("triage decision model = %q", tj.DecisionModel)
	}
	var res featurekit.TriageResult
	if err := json.Unmarshal(tj.Result, &res); err != nil {
		t.Fatal(err)
	}
	if res.Type != featurekit.TypeBug || !slices.Equal(res.Labels, []string{"bug"}) || res.Decisions == nil ||
		res.Decisions.Depth != featurekit.DepthFast || res.Decisions.Model != "judge" || len(res.SuspectedArea) != 0 ||
		!slices.Equal(res.MissingInformation, []string{"Version and environment"}) {
		t.Errorf("triage result = %+v decisions %+v", res, res.Decisions)
	}
	evs := e.events(tj.ID)
	if !hasEvent(evs, "Decision model judge answered") || hasEvent(evs, "Checked out") || hasEvent(evs, "Agent started") {
		t.Errorf("triage events = %q", evs)
	}

	ej := e.done(features.BugEnrichment)
	var er featurekit.EnrichResult
	if err := json.Unmarshal(ej.Result, &er); err != nil {
		t.Fatal(err)
	}
	if er.Severity != featurekit.BugSeverityMedium || er.Decisions == nil || er.Decisions.Depth != featurekit.DepthThorough ||
		er.Restatement != "Starting the program panics." {
		t.Errorf("enrichment result = %+v decisions %+v", er, er.Decisions)
	}

	comments := e.fake.Comments(repoA, forge.IssueSubject(is.Number))
	var tc, ec string
	for _, c := range comments {
		switch {
		case forge.HasMarker(c.Body, "oakassistant:issue_triage"):
			tc = c.Body
		case forge.HasMarker(c.Body, "oakassistant:bug_enrichment"):
			ec = c.Body
		}
	}
	if !strings.Contains(tc, "Quick triage by a decision model") || !strings.Contains(tc, "`/oak triage thorough`") ||
		!strings.Contains(tc, "Suggested labels:** `bug`") {
		t.Errorf("triage comment:\n%s", tc)
	}
	if !strings.Contains(ec, "medium") {
		t.Errorf("enrichment comment does not carry the decided severity:\n%s", ec)
	}
	// Only the enrichment reached the language model; both asked the
	// decision model once.
	if n := len(e.llm.Requests()); n != 2 {
		t.Errorf("chat requests = %d", n)
	}
	decides := e.llm.DecideRequests()
	if len(decides) != 2 || decides[0].Model != "judge" || decides[0].Header.Get("Authorization") != "Bearer "+secretKey {
		t.Errorf("decide requests = %d", len(decides))
	}
	e.noSecrets()
}

// TestDecisionModelNotAnsweringFallsBack has the decision model answer 501:
// the triage falls back to the language model and still finishes.
func TestDecisionModelNotAnsweringFallsBack(t *testing.T) {
	e := newEnv(t, map[string]features.Mode{features.PRReview: features.ModeOff,
		features.IssueTriage: features.ModeApply, features.BugEnrichment: features.ModeOff},
		func(string, string) []agenttest.Turn {
			return []agenttest.Turn{agenttest.ToolTurn("read_file", `{"path":"main.go"}`), agenttest.FinishTurn(triageResult)}
		}, withJudge("judge"))
	e.llm.SetDecideStatus(http.StatusNotImplemented)
	e.fake.SetLabels(repoA, forge.Label{Name: "Bug"})
	e.fake.SetAssignable(repoA, "alice")
	is := e.fake.AddIssue(repoA, "erin", "Panic on start", "Running it panics.")
	e.poll()
	e.settle()

	tj := e.done(features.IssueTriage)
	evs := e.events(tj.ID)
	if !hasEvent(evs, "The decision model did not answer (the decision model answered HTTP 501); the language model decides instead.") ||
		!hasEvent(evs, "Agent started") {
		t.Errorf("events = %q", evs)
	}
	var res featurekit.TriageResult
	if err := json.Unmarshal(tj.Result, &res); err != nil {
		t.Fatal(err)
	}
	if res.Decisions != nil || !slices.Equal(res.SuspectedArea, []string{"main.go"}) {
		t.Errorf("result = %+v", res)
	}
	got, _ := e.fake.GetIssue(t.Context(), repoA, is.Number)
	if !slices.Equal(got.Labels, []string{"Bug"}) {
		t.Errorf("labels = %v", got.Labels)
	}
	for _, c := range e.fake.Comments(repoA, forge.IssueSubject(is.Number)) {
		if strings.Contains(c.Body, "Quick triage") {
			t.Errorf("a fallback triage says it was quick:\n%s", c.Body)
		}
	}
	e.noSecrets()
}

// TestThoroughCommandRunsTheAgent asks for "/oak triage thorough" on a
// repository whose depth is fast: the agent runs, with the decided fields
// handed in and written over its result.
func TestThoroughCommandRunsTheAgent(t *testing.T) {
	e := newEnv(t, map[string]features.Mode{features.PRReview: features.ModeOff,
		features.IssueTriage: features.ModeSuggest, features.BugEnrichment: features.ModeOff},
		func(string, string) []agenttest.Turn {
			return []agenttest.Turn{agenttest.FinishTurn(triageResult)}
		}, withJudge("judge"))
	e.fake.SetLabels(repoA, forge.Label{Name: "bug"}, forge.Label{Name: "docs"})
	e.fake.SetAssignable(repoA, "alice")
	e.fake.SetPermission(repoA, "maintainer", forge.PermissionWrite)
	is := e.fake.AddIssue(repoA, "erin", "Panic", "It panics.")
	e.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak triage thorough")
	e.poll()
	e.settle()

	var triages []string
	for _, j := range e.jobs() {
		if j.Feature == features.IssueTriage {
			triages = append(triages, j.ID)
		}
	}
	// The opened issue and the command are two jobs.
	if len(triages) != 2 {
		t.Fatalf("triage jobs = %d", len(triages))
	}
	var depths []string
	for _, id := range triages {
		j, err := e.m.Get(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		var res featurekit.TriageResult
		if err := json.Unmarshal(j.Result, &res); err != nil || res.Decisions == nil {
			t.Fatalf("job %s: result %s (%v)", id, j.Result, err)
		}
		depths = append(depths, res.Decisions.Depth)
		if res.Decisions.Depth == featurekit.DepthThorough {
			// The agent said labels bug and invented; the decision model's
			// labels win, the agent's area stays.
			if !slices.Equal(res.Labels, []string{"bug"}) || !slices.Equal(res.SuspectedArea, []string{"main.go"}) {
				t.Errorf("thorough result = %+v", res)
			}
		}
	}
	slices.Sort(depths)
	if !slices.Equal(depths, []string{featurekit.DepthFast, featurekit.DepthThorough}) {
		t.Errorf("depths = %v", depths)
	}
	if n := len(e.llm.Requests()); n != 1 {
		t.Errorf("chat requests = %d, want the thorough run's one", n)
	}
}

// TestFastTriageAppliesDecidedLabels runs a Fast triage in apply mode whose
// type the decision model is unsure of (55%, below the 70% threshold) while
// it is sure the bug label fits. The label is still set, because the
// type's probability says nothing about the label.
func TestFastTriageAppliesDecidedLabels(t *testing.T) {
	demo := agenttest.DemoDecide("bug")
	unsureType := func(req agenttest.DecideRequest) agenttest.DecideTurn {
		turn := demo(req)
		if a, ok := turn.Answers["type"].(map[string]any); ok {
			probs := map[string]float64{"bug": 0.55, "feature": 0.25, "question": 0.05, "docs": 0.05, "chore": 0.05, "other": 0.05}
			a["probabilities"], a["confidence"] = probs, 0.55
		}
		return turn
	}
	e := newEnv(t, map[string]features.Mode{features.PRReview: features.ModeOff,
		features.IssueTriage: features.ModeApply, features.BugEnrichment: features.ModeOff},
		func(string, string) []agenttest.Turn { return nil }, withJudge("judge"), withDecide(unsureType))
	e.fake.SetLabels(repoA, forge.Label{Name: "bug", Description: "Something is broken"}, forge.Label{Name: "docs"})
	e.fake.SetAssignable(repoA, "alice")
	e.fake.SetIssueTypes(repoA, forge.IssueType{Name: "Bug"})
	is := e.fake.AddIssue(repoA, "erin", "Panic on start", "Running it panics.")
	e.poll()
	e.settle()

	tj := e.done(features.IssueTriage)
	var res featurekit.TriageResult
	if err := json.Unmarshal(tj.Result, &res); err != nil {
		t.Fatal(err)
	}
	if res.Decisions == nil || res.Decisions.Depth != featurekit.DepthFast || res.Confidence != 0.55 {
		t.Fatalf("triage result = %+v decisions %+v", res, res.Decisions)
	}
	got, _ := e.fake.GetIssue(t.Context(), repoA, is.Number)
	// The issue type rests on the type's probability, so it stays unset.
	if !slices.Equal(got.Labels, []string{"bug"}) || len(got.Assignees) != 0 || got.Type != "" {
		t.Errorf("issue labels %v assignees %v type %q", got.Labels, got.Assignees, got.Type)
	}
	if n := len(e.llm.Requests()); n != 0 {
		t.Errorf("chat requests = %d, want none for a Fast triage", n)
	}
}

// TestFastTriageSetsIssueType runs a confident Fast triage in apply mode on
// a repository with GitHub's default issue types: the issue gets the type
// Bug next to its label.
func TestFastTriageSetsIssueType(t *testing.T) {
	e := newEnv(t, map[string]features.Mode{features.PRReview: features.ModeOff,
		features.IssueTriage: features.ModeApply, features.BugEnrichment: features.ModeOff},
		func(string, string) []agenttest.Turn { return nil }, withJudge("judge"))
	e.fake.SetLabels(repoA, forge.Label{Name: "bug"})
	e.fake.SetIssueTypes(repoA, forge.IssueType{Name: "Task"}, forge.IssueType{Name: "Bug"}, forge.IssueType{Name: "Feature"})
	is := e.fake.AddIssue(repoA, "erin", "Panic on start", "Running it panics.")
	e.poll()
	e.settle()

	e.done(features.IssueTriage)
	got, _ := e.fake.GetIssue(t.Context(), repoA, is.Number)
	if got.Type != "Bug" || !slices.Equal(got.Labels, []string{"bug"}) {
		t.Errorf("issue type %q labels %v", got.Type, got.Labels)
	}
	var body string
	for _, c := range e.fake.Comments(repoA, forge.IssueSubject(is.Number)) {
		if forge.HasMarker(c.Body, "oakassistant:issue_triage") {
			body = c.Body
		}
	}
	if !strings.Contains(body, "issue type set to `Bug`") {
		t.Errorf("triage comment:\n%s", body)
	}
}
