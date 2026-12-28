package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// fakeIntegrations knows an HTTP integration "api" and a chat one "chat".
type fakeIntegrations struct{}

func (fakeIntegrations) Lookup(_ context.Context, name string) (steps.IntegrationInfo, error) {
	switch strings.ToLower(name) {
	case "api":
		return steps.IntegrationInfo{Name: "api", Kind: "http"}, nil
	case "chat":
		return steps.IntegrationInfo{Name: "chat", Kind: "slack", Chat: true}, nil
	}
	return steps.IntegrationInfo{}, steps.ErrNoIntegration
}

func (fakeIntegrations) Request(context.Context, string, steps.HTTPRequest) (steps.HTTPResponse, error) {
	return steps.HTTPResponse{Status: 200}, nil
}

func (fakeIntegrations) Send(context.Context, string, string) error { return nil }

const notifyFlow = `
name: Tell
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: tell
          on: issue
          once_per: event
steps:
  - id: send
    uses: notify.send
    with:
      integration: %s
      text: Hello.
  - id: call
    uses: http.request
    with:
      integration: %s
      path: /x
`

func (h *harness) trySave(src string) (Saved, error) {
	h.t.Helper()
	d := yamlDef(h.t, src)
	if !strings.Contains(src, "webhook.received") {
		d.SetRepositories(repoRefA)
	}
	return h.e.Save(h.t.Context(), SaveRequest{Definition: d, By: "admin"})
}

func problemPaths(err error) []string {
	var ps workflow.Problems
	if !errors.As(err, &ps) {
		return nil
	}
	var out []string
	for _, p := range ps {
		out = append(out, p.Path)
	}
	return out
}

func TestSaveChecksIntegrations(t *testing.T) {
	h := newHarness(t)
	h.integrations = fakeIntegrations{}
	h.rebuild()
	for _, tc := range []struct {
		chat, api string
		bad       []string
	}{
		{"chat", "api", nil},
		{"CHAT", "Api", nil},
		{"nobody", "api", []string{"steps[0].with.integration"}},
		{"api", "chat", []string{"steps[0].with.integration", "steps[1].with.integration"}},
	} {
		src := fmt.Sprintf(notifyFlow, tc.chat, tc.api)
		if tc.chat != "chat" {
			src = strings.Replace(src, "name: Tell", "name: Tell "+tc.chat+tc.api, 1)
		}
		_, err := h.trySave(src)
		got := problemPaths(err)
		if len(tc.bad) == 0 && err != nil || !slices.Equal(got, tc.bad) {
			t.Errorf("%s/%s: %v, want problems at %v", tc.chat, tc.api, err, tc.bad)
		}
	}
	users, err := h.e.IntegrationUsers(t.Context(), "Chat")
	if err != nil || !slices.Equal(users, []string{"Tell", "Tell CHATApi"}) {
		t.Errorf("users of chat = %v, %v", users, err)
	}
	if users, _ := h.e.IntegrationUsers(t.Context(), "other"); len(users) != 0 {
		t.Errorf("users of other = %v", users)
	}
}

// A run that reads a private repository and sends to an integration is
// saved with a warning, which allow_private_to_public silences.
func TestSaveWarnsOfPrivateToIntegration(t *testing.T) {
	h := newHarness(t)
	h.integrations = fakeIntegrations{}
	h.rebuild()
	h.forge.SetPrivate(repoA, true)
	s, err := h.trySave(fmt.Sprintf(notifyFlow, "chat", "api"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(s.Warnings, func(w string) bool { return strings.Contains(w, "allow_private_to_public") }) {
		t.Errorf("warnings %v", s.Warnings)
	}
	s, err = h.trySave("allow_private_to_public: true\n" + fmt.Sprintf(strings.Replace(notifyFlow, "name: Tell", "name: Tell2", 1), "chat", "api"))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Warnings) != 0 {
		t.Errorf("warnings with allow_private_to_public: %v", s.Warnings)
	}
}

func TestStartWorkflowRefusesATargetWithoutItem(t *testing.T) {
	h := newHarness(t)
	if _, err := h.trySave("name: Hook\ntriggers:\n  - id: hook\n    event: webhook.received\nsteps:\n  - id: a\n    uses: agent.run\n    with:\n      workspace: none\n      prompt: Go.\n"); err != nil {
		t.Fatal(err)
	}
	_, err := h.trySave("name: Caller\ntriggers:\n  - repository: {repositories: [fake:oak/app], events: [{command: go, on: issue}]}\nsteps:\n  - id: start\n    uses: workflow.start\n    with:\n      workflow: Hook\n")
	if got := problemPaths(err); !slices.Equal(got, []string{"steps[0].with.workflow"}) {
		t.Errorf("save: %v", err)
	}
}

// An issue a run of the workflow opened (the assistant's own issue, with
// the run's marker) does not start that workflow again; somebody else's
// issue carrying the same marker does.
func TestCreatedIssueDoesNotStartItsWorkflowAgain(t *testing.T) {
	h := newHarness(t)
	h.save(yamlDef(t, "name: Opened\ntriggers:\n  - repository: {repositories: [fake:oak/app], events: [{event: issue.opened}]}\nsteps:\n  - id: a\n    uses: forge.add_labels\n    with:\n      labels: [x]\n"))
	is := h.issue("alice", "First", "")
	h.handle(issueEvent(forge.EventIssueOpened, is))
	h.settle()
	first := h.only()
	body := "Text\n\n<!-- " + steps.CreatedMarker(first.ID, "steps[0]", "0") + " -->"
	own := h.issue("oak-bot[bot]", "Made by the run", body)
	h.handle(issueEvent(forge.EventIssueOpened, own))
	h.settle()
	if n := len(h.runs()); n != 1 {
		t.Fatalf("%d runs after the assistant's own issue, want 1", n)
	}
	// Commands in an issue's text are never read: only comments carry them.
	cmd := h.issue("oak-bot[bot]", "Made", body+"\n/oak go")
	h.handle(issueEvent(forge.EventIssueOpened, cmd))
	h.settle()
	if n := len(h.runs()); n != 1 {
		t.Fatalf("%d runs, want 1", n)
	}
	copied := h.issue("alice", "Copied", body)
	h.handle(issueEvent(forge.EventIssueOpened, copied))
	h.settle()
	if n := len(h.runs()); n != 2 {
		t.Fatalf("%d runs after someone else's issue with the marker, want 2", n)
	}
}

// Two workflows that both open an issue for every opened issue would keep
// each other going: the guard follows the whole chain of runs, not only
// the run that opened the issue at hand.
func TestWorkflowsCannotStartEachOtherThroughIssues(t *testing.T) {
	h := newHarness(t)
	for _, name := range []string{"Ping", "Pong"} {
		h.save(yamlDef(t, "name: "+name+"\ntriggers:\n  - repository: {repositories: [fake:oak/app], events: [{event: issue.opened}]}\nsteps:\n  - id: a\n    uses: forge.add_labels\n    with:\n      labels: [x]\n"))
	}
	is := h.issue("alice", "First", "")
	h.handle(issueEvent(forge.EventIssueOpened, is))
	h.settle()
	seen := map[string]bool{}
	// Each run opens an issue, as forge.open_issue would.
	for range 6 {
		for _, r := range h.runs() {
			if seen[r.ID] {
				continue
			}
			seen[r.ID] = true
			own := h.issue("oak-bot[bot]", "Made by "+r.ID, "Text\n\n<!-- "+steps.CreatedMarker(r.ID, "steps[0]", "0")+" -->")
			h.handle(issueEvent(forge.EventIssueOpened, own))
			h.settle()
		}
	}
	// Both on the first issue, then each once on the other's issue.
	if n := len(h.runs()); n != 4 {
		t.Fatalf("%d runs, want 4", n)
	}
}

func TestStartedBy(t *testing.T) {
	for _, tc := range []struct {
		r    Run
		want StartedBy
	}{
		{Run{Data: map[string]any{"event": map[string]any{"name": "issue.opened"}}}, StartedBy{Kind: StartedByEvent, Name: "issue.opened"}},
		{Run{Data: map[string]any{"event": map[string]any{"name": "comment.created", "command": map[string]any{"name": "fix"}}}},
			StartedBy{Kind: StartedByCommand, Name: "fix"}},
		{Run{Data: map[string]any{"event": map[string]any{"name": "manual"}}}, StartedBy{Kind: StartedByManual, Name: "manual"}},
		{Run{Data: map[string]any{"event": map[string]any{"name": "backfill"}}}, StartedBy{Kind: StartedByBackfill, Name: "backfill"}},
		{Run{ParentRunID: "run_1", Data: map[string]any{"event": map[string]any{"name": "workflow.started"}}},
			StartedBy{Kind: StartedByWorkflow, Name: workflowStarted}},
		{Run{ItemLess: true, DedupeKey: "wf|wf_1|-|trigger:hook|abc", Data: map[string]any{"event": map[string]any{"name": "webhook.received"}}},
			StartedBy{Kind: StartedByWebhook, Name: "webhook.received", Trigger: "hook"}},
		{Run{ItemLess: true, Data: map[string]any{"event": map[string]any{"name": "schedule.due"}}},
			StartedBy{Kind: StartedBySchedule, Name: "schedule.due"}},
		{Run{}, StartedBy{Kind: StartedByEvent}},
	} {
		if got := StartedByOf(tc.r); got != tc.want {
			t.Errorf("%+v: %+v, want %+v", tc.r.Data, got, tc.want)
		}
	}
}
