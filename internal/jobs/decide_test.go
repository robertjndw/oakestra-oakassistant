package jobs

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

const decideBody = `{"input":"Title: crash","questions":[
	{"id":"type","type":"choice","instructions":"What kind?","options":[{"name":"bug"},{"name":"feature"}]},
	{"id":"label_0","type":"yesno","instructions":"Does \"bug\" fit?"}]}`

// decideJob launches a job and gives it the decision model judge, as a
// launch with one available does.
func decideJob(t *testing.T, h *harness, judge string) (j Job, session string) {
	t.Helper()
	h.llm.mu.Lock()
	h.llm.judge = "judge-now"
	h.llm.mu.Unlock()
	j, session = h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	if _, err := h.db.ExecContext(t.Context(), `UPDATE jobs SET decision_model = ?, decision_endpoint_id = 'ep1' WHERE id = ?`,
		judge, j.ID); err != nil {
		t.Fatal(err)
	}
	return h.job(j.ID), session
}

func TestDecideProxy(t *testing.T) {
	h := newHarness(t, nil)
	h.llmSrv.Decide = func(agenttest.DecideRequest) agenttest.DecideTurn {
		return agenttest.DecideTurn{Answers: map[string]any{
			"type":    map[string]any{"choice": "bug", "probabilities": map[string]float64{"bug": 0.9, "feature": 0.1}},
			"label_0": map[string]any{"noul": 0.8},
		}, InputTokens: 40, OutputTokens: 2}
	}
	j, tok := decideJob(t, h, "judge-at-launch")
	path := jobapi.PathPrefix + j.ID + jobapi.RouteDecide

	status, body := h.call(http.MethodPost, path, tok, decideBody)
	if status != http.StatusOK {
		t.Fatalf("decide: %d %s", status, body)
	}
	var resp jobapi.DecideResponse
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Model != "judge-at-launch" || resp.Answers["type"].Choice != "bug" || resp.Answers["label_0"].Yes != 0.8 {
		t.Errorf("answer = %+v", resp)
	}
	reqs := h.llmSrv.DecideRequests()
	if len(reqs) != 1 {
		t.Fatalf("upstream decide requests = %d", len(reqs))
	}
	// The model the job was launched with, not the one configured now.
	if reqs[0].Model != "judge-at-launch" || reqs[0].Route != "systemone" || len(reqs[0].Questions) != 2 {
		t.Errorf("upstream = %+v", reqs[0])
	}
	if got := reqs[0].Header.Get("Authorization"); got != "Bearer "+secretKey {
		t.Errorf("upstream auth = %q", got)
	}
	if strings.Contains(body, secretKey) {
		t.Error("the key reached the runner")
	}
	j = h.job(j.ID)
	if j.LLMRequests != 1 || j.LLMPromptTokens != 40 || j.LLMCompletionTokens != 2 {
		t.Errorf("usage = %d requests, %d+%d tokens", j.LLMRequests, j.LLMPromptTokens, j.LLMCompletionTokens)
	}

	if status, _ := h.call(http.MethodPost, path, "", decideBody); status != http.StatusUnauthorized {
		t.Errorf("without a token: %d", status)
	}
	if status, _ := h.call(http.MethodPost, path, "oasjob_wrong", decideBody); status != http.StatusUnauthorized {
		t.Errorf("with a wrong token: %d", status)
	}
}

func TestDecideProxyRefuses(t *testing.T) {
	var many strings.Builder
	many.WriteString(`{"input":"x","questions":[`)
	for i := range jobapi.MaxDecisionQuestions + 1 {
		if i > 0 {
			many.WriteString(",")
		}
		fmt.Fprintf(&many, `{"id":"q%d","type":"yesno","instructions":"?"}`, i)
	}
	many.WriteString("]}")
	tests := []struct {
		name, body string
		want       int
	}{
		{"too many questions", many.String(), http.StatusBadRequest},
		{"unknown type", `{"input":"x","questions":[{"id":"a","type":"freetext","instructions":"Write a poem"}]}`, http.StatusBadRequest},
		{"unknown field", `{"input":"x","model":"other","questions":[{"id":"a","type":"yesno","instructions":"?"}]}`, http.StatusBadRequest},
		{"no questions", `{"input":"x","questions":[]}`, http.StatusBadRequest},
		{"duplicate ids", `{"input":"x","questions":[{"id":"a","type":"yesno","instructions":"?"},{"id":"a","type":"yesno","instructions":"?"}]}`, http.StatusBadRequest},
		{"choice with one option", `{"input":"x","questions":[{"id":"a","type":"choice","instructions":"?","options":[{"name":"x"}]}]}`, http.StatusBadRequest},
	}
	h := newHarness(t, nil)
	h.llmSrv.Decide = func(agenttest.DecideRequest) agenttest.DecideTurn { return agenttest.DecideTurn{} }
	j, tok := decideJob(t, h, "judge")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if status, body := h.call(http.MethodPost, jobapi.PathPrefix+j.ID+jobapi.RouteDecide, tok, tt.body); status != tt.want {
				t.Errorf("status = %d, want %d: %s", status, tt.want, body)
			}
		})
	}
	if n := len(h.llmSrv.DecideRequests()); n != 0 {
		t.Errorf("refused requests reached upstream: %d", n)
	}
	if h.job(j.ID).LLMRequests != 0 {
		t.Error("refused requests were counted")
	}
}

func TestDecideProxyWithoutDecisionModel(t *testing.T) {
	h := newHarness(t, nil)
	j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	status, body := h.call(http.MethodPost, jobapi.PathPrefix+j.ID+jobapi.RouteDecide, tok, decideBody)
	if status != http.StatusNotFound || !strings.Contains(body, "no decision model") {
		t.Errorf("decide without a decision model: %d %s", status, body)
	}
	// A decision model taken away after the launch is not reached either.
	j, tok = decideJob(t, h, "judge")
	h.llm.mu.Lock()
	h.llm.judge = ""
	h.llm.mu.Unlock()
	if status, body := h.call(http.MethodPost, jobapi.PathPrefix+j.ID+jobapi.RouteDecide, tok, decideBody); status != http.StatusNotFound {
		t.Errorf("decide after removal: %d %s", status, body)
	}
}

func TestDecideProxyUpstreamFailureAndScrub(t *testing.T) {
	h := newHarness(t, nil)
	h.llmSrv.Decide = func(agenttest.DecideRequest) agenttest.DecideTurn {
		// An engine that echoes the key it got, and reports no usage.
		return agenttest.DecideTurn{Answers: map[string]any{"type": map[string]any{"choice": secretKey}}}
	}
	j, tok := decideJob(t, h, "judge")
	path := jobapi.PathPrefix + j.ID + jobapi.RouteDecide
	status, body := h.call(http.MethodPost, path, tok, decideBody)
	if status != http.StatusOK || strings.Contains(body, secretKey) || !strings.Contains(body, "***") {
		t.Errorf("echoed key: %d %s", status, body)
	}
	if j = h.job(j.ID); j.LLMPromptTokens == 0 || j.LLMCompletionTokens == 0 {
		t.Errorf("an answer without usage was not charged: %d+%d", j.LLMPromptTokens, j.LLMCompletionTokens)
	}

	h.llmSrv.SetDecideStatus(http.StatusNotImplemented)
	status, body = h.call(http.MethodPost, path, tok, decideBody)
	if status != http.StatusNotImplemented || !strings.Contains(body, "HTTP 501") || strings.Contains(body, "switched off") {
		t.Errorf("upstream 501: %d %s", status, body)
	}
	if strings.Contains(h.logText(), secretKey) {
		t.Error("the key reached the log")
	}
}

func TestDecideProxyBudget(t *testing.T) {
	h := newHarness(t, nil)
	h.llmSrv.Decide = func(agenttest.DecideRequest) agenttest.DecideTurn {
		return agenttest.DecideTurn{Answers: map[string]any{"label_0": map[string]any{"noul": 0.5}}}
	}
	j, tok := decideJob(t, h, "judge")
	setLimits(t, h.db, j.ID, Limits{MaxSteps: 5, RequestCeiling: 1, TokenCeiling: 1 << 30, ContextTokens: 32000, MaxCompletionTokens: 8192})
	path := jobapi.PathPrefix + j.ID + jobapi.RouteDecide
	if status, body := h.call(http.MethodPost, path, tok, decideBody); status != http.StatusOK {
		t.Fatalf("first: %d %s", status, body)
	}
	status, body := h.call(http.MethodPost, path, tok, decideBody)
	if status != http.StatusTooManyRequests || !strings.Contains(body, "job_limit_reached") || !strings.Contains(body, "request ceiling") {
		t.Errorf("over the request ceiling: %d %s", status, body)
	}
	if n := len(h.llmSrv.DecideRequests()); n != 1 {
		t.Errorf("upstream decide requests = %d", n)
	}
}
