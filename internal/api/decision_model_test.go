package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// decisionFake is a model server with the decision routes: GET /v1/models
// with capabilities and POST /v1/systemone answering status and body.
type decisionFake struct {
	srv *httptest.Server

	mu     sync.Mutex
	status int
	body   string
	caps   map[string][]string
	calls  int
}

const decisionAnswer = `{"model":"judge","answers":{
	"kind":{"choice":"bug","probabilities":{"bug":0.94,"feature":0.04,"question":0.02},"confidence":0.9},
	"crash":{"noul":0.9,"probabilities":{"yes":0.9,"no":0.1}}},"usage":{"input_tokens":50,"output_tokens":2}}`

func newDecisionFake(t *testing.T) *decisionFake {
	t.Helper()
	d := &decisionFake{status: 200, body: decisionAnswer, caps: map[string][]string{"judge": {"decisions"}, "chat": {"chat", "embeddings"}}}
	d.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+llmTestKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			data := []map[string]any{{"id": "judge", "capabilities": d.caps["judge"]}, {"id": "chat", "capabilities": d.caps["chat"]}, {"id": "plain"}}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		case "/v1/systemone":
			d.calls++
			w.WriteHeader(d.status)
			_, _ = w.Write([]byte(d.body))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(d.srv.Close)
	return d
}

func (d *decisionFake) set(status int, body string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.status, d.body = status, body
}

func (d *decisionFake) decides() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

// createDecisionsOnly adds a decisions-only endpoint for judge on d.
func (e *fullEnv) createDecisionsOnly(d *decisionFake) llmEndpointJSON {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"name": "judges", "base_url": d.srv.URL + "/v1", "api_key": llmTestKey, "decision_model": "judge"})
	var out llmEndpointJSON
	e.call(http.MethodPost, Prefix+"/llm-endpoints", string(body), http.StatusCreated, &out)
	return out
}

type decisionVerifyResult struct {
	Checks    []checkJSON `json:"checks"`
	API       string      `json:"api"`
	LatencyMS *int64      `json:"latency_ms"`
	Sample    *struct {
		Question string `json:"question"`
		Answers  []struct {
			Label       string  `json:"label"`
			Probability float64 `json:"probability"`
		} `json:"answers"`
	} `json:"sample"`
}

func TestDecisionModelEndpointJSON(t *testing.T) {
	e := newFullEnv(t, envConfig{})
	d := newDecisionFake(t)
	chat := e.createEndpoint("good")
	if !chat.ServesChat || chat.DecisionModel != "" || chat.DecisionAPI != "" || chat.DecisionVerification != nil {
		t.Fatalf("chat endpoint = %+v", chat)
	}
	only := e.createDecisionsOnly(d)
	if only.ServesChat || only.IsDefault || only.DecisionModel != "judge" || only.DefaultModel != "" {
		t.Fatalf("decisions-only = %+v", only)
	}
	// The raw JSON carries every contract field, null verification included.
	code, raw := e.do(http.MethodGet, Prefix+"/llm-endpoints/"+only.ID, "", "")
	for _, f := range []string{`"decision_model":"judge"`, `"decision_api":""`, `"decision_verification":null`, `"serves_chat":false`} {
		if code != http.StatusOK || !strings.Contains(string(raw), f) {
			t.Fatalf("GET = %d %s, missing %s", code, raw, f)
		}
	}

	var v decisionVerifyResult
	e.call(http.MethodPost, Prefix+"/llm-endpoints/"+only.ID+"/verify-decision", "", http.StatusOK, &v)
	var ids []string
	for _, c := range v.Checks {
		ids = append(ids, c.ID)
		if !c.OK {
			t.Fatalf("check failed: %+v", c)
		}
	}
	if strings.Join(ids, ",") != "endpoint,model,decision" || v.API != "systemone" || v.LatencyMS == nil {
		t.Fatalf("verify-decision = %+v", v)
	}
	if v.Sample == nil || v.Sample.Question == "" || len(v.Sample.Answers) != 3 || v.Sample.Answers[0].Label != "bug" || v.Sample.Answers[0].Probability != 0.94 {
		t.Fatalf("sample = %+v", v.Sample)
	}
	var got llmEndpointJSON
	e.call(http.MethodGet, Prefix+"/llm-endpoints/"+only.ID, "", http.StatusOK, &got)
	if got.DecisionAPI != "systemone" || got.DecisionVerification == nil || !got.DecisionVerification.Current ||
		len(got.DecisionVerification.Checks) != 3 || got.DecisionVerification.CheckedAt == 0 {
		t.Fatalf("after the check = %+v %+v", got, got.DecisionVerification)
	}
	// The chat checks of a decisions-only endpoint never ask it to chat.
	var vc verifyChecksJSON
	e.call(http.MethodPost, Prefix+"/llm-endpoints/"+only.ID+"/verify", "", http.StatusOK, &vc)
	if len(vc.Checks) != 2 || !vc.Checks[1].OK {
		t.Fatalf("verify of a decisions-only endpoint = %+v", vc)
	}

	// Moving the decision model to the chat endpoint deletes the
	// decisions-only one and starts unchecked.
	e.call(http.MethodPatch, Prefix+"/llm-endpoints/"+chat.ID, `{"decision_model":"judge"}`, http.StatusOK, &got)
	if got.DecisionModel != "judge" || !got.ServesChat || got.DecisionVerification != nil {
		t.Fatalf("moved = %+v", got)
	}
	e.call(http.MethodGet, Prefix+"/llm-endpoints/"+only.ID, "", http.StatusNotFound, nil)
	if n := len(e.listEndpoints()); n != 1 {
		t.Fatalf("%d endpoints", n)
	}
	// verify-decision of an endpoint without a decision model is a 422.
	e.call(http.MethodPatch, Prefix+"/llm-endpoints/"+chat.ID, `{"decision_model":""}`, http.StatusOK, &got)
	code, raw = e.do(http.MethodPost, Prefix+"/llm-endpoints/"+chat.ID+"/verify-decision", "", "")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "decision_model") {
		t.Fatalf("verify-decision without a model = %d %s", code, raw)
	}
	e.call(http.MethodPost, Prefix+"/llm-endpoints/l_missing/verify-decision", "", http.StatusNotFound, nil)

	for _, b := range e.bodies {
		if strings.Contains(b, llmTestKey) {
			t.Fatalf("response contains the key: %s", b)
		}
	}
}

func TestDecisionModelVerificationGoesStale(t *testing.T) {
	e := newFullEnv(t, envConfig{})
	d := newDecisionFake(t)
	only := e.createDecisionsOnly(d)
	e.call(http.MethodPost, Prefix+"/llm-endpoints/"+only.ID+"/verify-decision", "", http.StatusOK, nil)
	var got llmEndpointJSON
	e.call(http.MethodPatch, Prefix+"/llm-endpoints/"+only.ID, `{"decision_model":"chat"}`, http.StatusOK, &got)
	if got.DecisionVerification == nil || got.DecisionVerification.Current || got.DecisionAPI != "" {
		t.Fatalf("after a model change = %+v %+v", got, got.DecisionVerification)
	}
	var v decisionVerifyResult
	e.call(http.MethodPost, Prefix+"/llm-endpoints/"+only.ID+"/verify-decision", "", http.StatusOK, &v)
	if v.Checks[1].OK || !strings.Contains(v.Checks[1].Message, "does not serve decisions") || v.API != "" || v.Sample != nil {
		t.Fatalf("chat-only model = %+v", v)
	}
}

func TestDecisionModelValidation(t *testing.T) {
	e := newFullEnv(t, envConfig{})
	d := newDecisionFake(t)
	chat := e.createEndpoint("good")
	only := e.createDecisionsOnly(d)
	long := strings.Repeat("m", maxModelLen+1)
	tests := []struct {
		name, method, path, body string
		want                     int
		field                    string
	}{
		{"no model at all", "POST", "", `{"name":"n","base_url":"http://x/v1"}`, 422, "default_model"},
		{"decisions-only default", "POST", "", `{"name":"n","base_url":"http://x/v1","decision_model":"j","is_default":true}`, 422, "is_default"},
		{"decision model too long", "POST", "", `{"name":"n","base_url":"http://x/v1","decision_model":"` + long + `"}`, 422, "decision_model"},
		{"make decisions-only default", "PATCH", "/" + only.ID, `{"is_default":true}`, 422, "is_default"},
		{"default loses its chat model", "PATCH", "/" + chat.ID, `{"default_model":"","decision_model":"j"}`, 422, "is_default"},
		{"decisions-only loses its decision model", "PATCH", "/" + only.ID, `{"decision_model":""}`, 422, "decision_model"},
		{"chat model cleared without a decision model", "PATCH", "/" + chat.ID, `{"default_model":""}`, 422, "default_model"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, raw := e.do(tc.method, Prefix+"/llm-endpoints"+tc.path, tc.body, "")
			if code != tc.want {
				t.Fatalf("status = %d, want %d: %s", code, tc.want, raw)
			}
			errCode(t, raw)
			if !strings.Contains(string(raw), tc.field+":") {
				t.Fatalf("error does not name %q: %s", tc.field, raw)
			}
		})
	}

	// A repository cannot chat with a decisions-only endpoint, and an
	// endpoint a repository chats with cannot become decisions-only.
	c := e.createConnection("gh")
	code, raw := e.do(http.MethodPost, Prefix+"/repositories", `{"connection_id":"`+c.ID+`","full_name":"o/r","llm_endpoint_id":"`+only.ID+`"}`, "")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "llm_endpoint_id:") {
		t.Fatalf("create with a decisions-only endpoint = %d %s", code, raw)
	}
	other := e.createOtherEndpoint("other")
	r := e.createRepo(c.ID, "o/r")
	code, raw = e.do(http.MethodPatch, Prefix+"/repositories/"+r.ID, `{"llm_endpoint_id":"`+only.ID+`"}`, "")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "llm_endpoint_id:") {
		t.Fatalf("patch to a decisions-only endpoint = %d %s", code, raw)
	}
	e.call(http.MethodPatch, Prefix+"/repositories/"+r.ID, `{"llm_endpoint_id":"`+other.ID+`"}`, http.StatusOK, nil)
	code, raw = e.do(http.MethodPatch, Prefix+"/llm-endpoints/"+other.ID, `{"default_model":"","decision_model":"judge"}`, "")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "default_model:") {
		t.Fatalf("decisions-only while a repository uses it = %d %s", code, raw)
	}
}

func (e *fullEnv) createOtherEndpoint(name string) llmEndpointJSON {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"name": name, "base_url": e.model.BaseURL(), "api_key": llmTestKey, "default_model": "other"})
	var out llmEndpointJSON
	e.call(http.MethodPost, Prefix+"/llm-endpoints", string(body), http.StatusCreated, &out)
	return out
}

func TestProbeModelsCapabilities(t *testing.T) {
	e := newFullEnv(t, envConfig{})
	d := newDecisionFake(t)
	var m modelsJSON
	e.call(http.MethodPost, Prefix+"/llm-endpoints/probe-models", `{"base_url":"`+d.srv.URL+`/v1","api_key":"`+llmTestKey+`"}`, http.StatusOK, &m)
	if strings.Join(m.Models, ",") != "chat,judge,plain" {
		t.Fatalf("models = %v", m.Models)
	}
	if !slices.Equal(m.Capabilities["judge"], []string{"decisions"}) || !slices.Equal(m.Capabilities["chat"], []string{"chat"}) {
		t.Fatalf("capabilities = %v", m.Capabilities)
	}
	if _, ok := m.Capabilities["plain"]; ok {
		t.Fatalf("a model without reported capabilities got some: %v", m.Capabilities)
	}
	// A server that reports none leaves the field out.
	code, raw := e.do(http.MethodPost, Prefix+"/llm-endpoints/probe-models", `{"base_url":"`+e.model.BaseURL()+`","api_key":"`+llmTestKey+`"}`, "")
	if code != http.StatusOK || strings.Contains(string(raw), "capabilities") {
		t.Fatalf("probe without capabilities = %d %s", code, raw)
	}
}

func TestSetupDecisionModelStep(t *testing.T) {
	e := newFullEnv(t, envConfig{publicURL: "http://" + publicHost})
	d := newDecisionFake(t)
	e.readyUntil("done")
	e.runs.done = true
	step := func() (setupJSON, stepJSON) {
		e.t.Helper()
		e.clock.Advance(time.Hour)
		s := e.setup()
		return s, s.Steps[slices.Index(stepOrder, StepDecisionModel)]
	}

	// Not configured: todo, optional, and the checklist is complete anyway.
	s, st := step()
	if !st.Optional || st.Status != stepTodo || !strings.Contains(st.Message, "No decision model") || !s.Complete {
		t.Fatalf("unconfigured = %+v, complete %v", st, s.Complete)
	}
	for _, other := range s.Steps {
		if other.ID != StepDecisionModel && other.ID != StepConnection && other.ID != StepAccess && other.Optional {
			t.Fatalf("%s is optional", other.ID)
		}
	}

	// Configured but unchecked: still todo, and loading never decides.
	only := e.createDecisionsOnly(d)
	_, st = step()
	if st.Status != stepTodo || !strings.Contains(st.Hint, "Press Check") || d.decides() != 0 {
		t.Fatalf("unchecked = %+v, %d decisions", st, d.decides())
	}

	// The verify route decides once and the step is done.
	if v := e.verifyStep(StepDecisionModel); v.Status != stepDone || v.CheckedAt == nil ||
		v.Message != "judge on judges answers decisions via /v1/systemone." {
		t.Fatalf("verify = %+v", v)
	}
	for range 3 {
		if _, st := step(); st.Status != stepDone {
			t.Fatalf("after a check = %+v", st)
		}
	}
	if n := d.decides(); n != 1 {
		t.Fatalf("%d decisions, want 1", n)
	}

	// A failing check is failing, but blocks nothing and leaves the
	// checklist complete.
	d.set(500, `{}`)
	e.call(http.MethodPost, Prefix+"/llm-endpoints/"+only.ID+"/verify-decision", "", http.StatusOK, nil)
	s, st = step()
	if st.Status != stepFailing || !strings.Contains(st.Hint, "language model") || !s.Complete ||
		statuses(s) != "done,done,done,done,done,failing,done,done" {
		t.Fatalf("failing = %+v, complete %v, statuses %s", st, s.Complete, statuses(s))
	}
}

// The decision step is blocked like any other step while the required
// step before it is not done, and does not block the steps after it.
func TestSetupOptionalStepBlocking(t *testing.T) {
	e := newFullEnv(t, envConfig{publicURL: "http://" + publicHost})
	e.readyUntil(StepLLMEndpoint)
	if st := e.verifyStep(StepDecisionModel); st.Status != stepBlocked || !strings.Contains(st.Message, "Connect a language model") {
		t.Fatalf("decision step before the LLM step = %+v", st)
	}
	e = newFullEnv(t, envConfig{publicURL: "http://" + publicHost})
	e.readyUntil(StepDecisionModel)
	s := e.setup()
	if statuses(s) != "done,done,done,done,done,todo,todo,blocked" || s.Complete {
		t.Fatalf("statuses = %s", statuses(s))
	}
}
