package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps/createissue"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps/httpreq"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps/notify"
)

// countingIntegrations counts the calls that reached each service.
type countingIntegrations struct {
	fakeIntegrations
	mu       sync.Mutex
	requests int
	messages []string
}

func (c *countingIntegrations) Request(context.Context, string, steps.HTTPRequest) (steps.HTTPResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests++
	return steps.HTTPResponse{Status: 201, ContentType: "application/json", Body: []byte(`{"ticket":"T-1"}`),
		JSON: map[string]any{"ticket": "T-1"}}, nil
}

func (c *countingIntegrations) Send(_ context.Context, _, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.messages = append(c.messages, text)
	return nil
}

const outsideFlow = `
name: Outside
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: go
          on: issue
steps:
  - id: call
    uses: http.request
    with:
      integration: api
      method: POST
      path: /tickets
      body: {title: "{{ item.title }}", number: "{{ item.number }}"}
  - id: route
    branch:
      cases:
        - name: made
          if: {field: steps.call.ok, is: true}
          steps:
            - id: open
              uses: forge.create_issue
              with:
                title: "Ticket for {{ item.title }}"
                body: "Ticket {{ steps.call.body.ticket }}"
            - id: tell
              uses: notify.send
              with:
                integration: chat
                text: "Opened {{ steps.open.url }}"
`

// outsideHarness is a harness whose http.request, notify.send and
// forge.create_issue are the real step types.
func outsideHarness(t *testing.T) (*harness, *countingIntegrations) {
	h := newHarness(t)
	ci := &countingIntegrations{}
	h.integrations = ci
	for id, impl := range map[string]any{httpreq.Step: httpreq.Request{}, notify.Step: notify.Send{}, createissue.Step: createissue.CreateIssue{}} {
		if err := h.reg.Register(id, impl); err != nil {
			t.Fatal(err)
		}
	}
	return h, ci
}

func outsideScenario(h *harness) string {
	h.save(yamlDef(h.t, outsideFlow))
	return h.goCommand()
}

// botIssues counts the issues the assistant opened.
func (h *harness) botIssues() int {
	n := 0
	for i := 1; i < 20; i++ {
		if is, err := h.forge.GetIssue(h.t.Context(), repoA, i); err == nil && is.Author.Login == "oak-bot[bot]" {
			n++
		}
	}
	return n
}

// wantOutsideDone accepts the run done with each write made once, or, when
// a crash fell between a write that is not sent twice and the claim of its
// result, failed at that step with nothing sent twice.
func (h *harness) wantOutsideDone(runID string, ci *countingIntegrations) {
	h.t.Helper()
	ci.mu.Lock()
	requests, messages := ci.requests, len(ci.messages)
	ci.mu.Unlock()
	if requests > 1 || messages > 1 || h.botIssues() > 1 {
		h.t.Fatalf("%d requests, %d messages, %d issues: something was sent twice", requests, messages, h.botIssues())
	}
	r := h.run(runID)
	if r.State == StateFailed {
		for _, s := range h.steps(runID) {
			if s.State == StateFailed && (s.StepID == "call" || s.StepID == "tell") && strings.Contains(s.Error, "not sent twice") {
				return
			}
		}
		h.t.Fatalf("run failed: %s", h.describe(runID))
	}
	h.wantRun(runID, StateDone, StateDone)
	if requests != 1 || messages != 1 || h.botIssues() != 1 {
		h.t.Fatalf("%d requests, %d messages, %d issues", requests, messages, h.botIssues())
	}
	h.wantStep(runID, "route", StateDone, "made")
}

func TestOutsideWithoutCrash(t *testing.T) {
	h, ci := outsideHarness(t)
	h.rebuild()
	runID := outsideScenario(h)
	h.wantOutsideDone(runID, ci)
	h.wantRun(runID, StateDone, StateDone)
	if !strings.Contains(ci.messages[0], "https://forge.test/") {
		t.Errorf("message %q", ci.messages[0])
	}
}

func TestCrashAtEveryPointOutside(t *testing.T) {
	probe, _ := outsideHarness(t)
	var points []string
	var mu sync.Mutex
	probe.hook = func(p string) { mu.Lock(); points = append(points, p); mu.Unlock() }
	probe.rebuild()
	outsideScenario(probe)
	kinds := map[string]bool{}
	for _, p := range points {
		kinds[p] = true
	}
	for _, want := range []string{"db:claim", "db:start-branch", "step:http.request:ran", "step:notify.send:ran", "step:forge.create_issue:ran"} {
		if !kinds[want] {
			t.Errorf("the scenario never reaches %s", want)
		}
	}
	for i, point := range points {
		t.Run(fmt.Sprintf("%03d %s", i, point), func(t *testing.T) {
			t.Parallel()
			h, ci := outsideHarness(t)
			var mu sync.Mutex
			n := 0
			h.hook = func(p string) {
				mu.Lock()
				n++
				hit := n == i+1
				mu.Unlock()
				if hit {
					panic(crash{point: p})
				}
			}
			h.rebuild()
			h.wantOutsideDone(outsideScenario(h), ci)
		})
	}
}

// A dry run reaches no service and opens no issue.
func TestOutsideDryRun(t *testing.T) {
	h, ci := outsideHarness(t)
	h.rebuild()
	w := h.save(yamlDef(t, outsideFlow))
	is := h.issue("maint", "Dry", "")
	h.do(func(e *Engine) error {
		_, err := e.Start(h.t.Context(), StartRequest{WorkflowID: w.ID, RepositoryID: h.repo.ID, Subject: forge.IssueSubject(is.Number), By: "admin", DryRun: true})
		return err
	})
	h.settle()
	if ci.requests != 0 || len(ci.messages) != 0 || h.botIssues() != 0 {
		t.Fatalf("dry run wrote: %d requests, %d messages, %d issues", ci.requests, len(ci.messages), h.botIssues())
	}
}
