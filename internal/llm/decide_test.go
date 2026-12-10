package llm_test

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
)

// decisionServer is a fake model server with the decision routes. Each
// route answers with its handler's status and body; a nil handler is 404.
type decisionServer struct {
	srv *httptest.Server
	// models is the model list; caps, when set for a model, is reported as
	// its capabilities.
	models []string
	caps   map[string][]string
	key    string

	mu        sync.Mutex
	systemOne func(body []byte) (int, string)
	decisions func(body []byte) (int, string)
	bodies    map[string][]string
}

func newDecisionServer(t *testing.T) *decisionServer {
	t.Helper()
	d := &decisionServer{models: []string{"judge", "chat"}, key: verifyKey, bodies: map[string][]string{}}
	d.systemOne = func([]byte) (int, string) { return 200, systemOneAnswer }
	d.srv = httptest.NewServer(http.HandlerFunc(d.serve))
	t.Cleanup(d.srv.Close)
	return d
}

func (d *decisionServer) baseURL() string { return d.srv.URL + "/v1" }

func (d *decisionServer) calls(path string) [][]byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out [][]byte
	for _, b := range d.bodies[path] {
		out = append(out, []byte(b))
	}
	return out
}

func (d *decisionServer) serve(w http.ResponseWriter, r *http.Request) {
	if d.key != "" && r.Header.Get("Authorization") != "Bearer "+d.key {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key","code":"invalid_api_key"}}`))
		return
	}
	body, _ := io.ReadAll(r.Body)
	d.mu.Lock()
	d.bodies[r.URL.Path] = append(d.bodies[r.URL.Path], string(body))
	var h func([]byte) (int, string)
	switch r.URL.Path {
	case "/v1/systemone":
		h = d.systemOne
	case "/v1/decisions":
		h = d.decisions
	}
	d.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/v1/models" {
		data := []map[string]any{}
		for _, m := range d.models {
			e := map[string]any{"id": m, "object": "model"}
			if c, ok := d.caps[m]; ok {
				e["capabilities"] = c
			}
			data = append(data, e)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
		return
	}
	if h == nil {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"detail":"Not Found"}`))
		return
	}
	status, out := h(body)
	w.WriteHeader(status)
	_, _ = w.Write([]byte(out))
}

const systemOneAnswer = `{"object":"structured_decision","model":"judge","answers":{
	"kind":{"type":"choice","choice":"bug","probabilities":{"bug":0.9,"feature":0.06,"question":0.04},"confidence":0.8},
	"crash":{"type":"noul","noul":0.97,"probabilities":{"yes":0.97,"no":0.03},"confidence":0.9}},
	"usage":{"input_tokens":120,"output_tokens":3}}`

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

var questions = []llm.DecisionQuestion{
	{ID: "kind", Type: llm.QuestionChoice, Instructions: "What kind?", Options: []llm.DecisionOption{
		{Name: "question", Description: "asks how"}, {Name: "bug"}, {Name: "feature", Description: "wants more"}}},
	{ID: "crash", Type: llm.QuestionYesNo, Instructions: "Crash?", Yes: "it crashes"},
	{ID: "sev", Type: llm.QuestionScore, Instructions: "How bad?", Levels: []string{"low", "medium", "high"}},
}

func TestDecideRequestShapes(t *testing.T) {
	tests := []struct {
		api, path, want string
	}{
		{llm.DecisionAPISystemOne, "/v1/systemone", `{"model":"judge","state":"issue text","questions":{` +
			`"kind":{"type":"choice","instructions":"What kind?","criteria":{"question":"asks how","bug":null,"feature":"wants more"}},` +
			`"crash":{"type":"noul","instructions":"Crash?","criteria":{"true":"it crashes"}},` +
			`"sev":{"type":"score","instructions":"How bad?","criteria":["low","medium","high"]}}}`},
		{"", "/v1/systemone", ""},
		{llm.DecisionAPIDecisions, "/v1/decisions", `{"model":"judge","input":"issue text","questions":[` +
			`{"name":"kind","type":"choice","instructions":"What kind?","criteria":{"question":"asks how","bug":null,"feature":"wants more"}},` +
			`{"name":"crash","type":"predicate","instructions":"Crash?","criteria":{"true":"it crashes"}},` +
			`{"name":"sev","type":"score","instructions":"How bad?","criteria":["low","medium","high"]}]}`},
	}
	for _, tc := range tests {
		t.Run(tc.path+tc.api, func(t *testing.T) {
			d := newDecisionServer(t)
			d.decisions = d.systemOne
			c := llm.New(llm.Config{BaseURL: d.baseURL(), APIKey: verifyKey, Model: "judge"})
			if _, err := c.Decide(t.Context(), tc.api, llm.DecideRequest{Input: "issue text", Questions: questions}); err != nil {
				t.Fatal(err)
			}
			got := d.calls(tc.path)
			if len(got) != 1 {
				t.Fatalf("%s called %d times", tc.path, len(got))
			}
			if tc.want != "" && string(got[0]) != tc.want {
				t.Fatalf("body =\n%s\nwant\n%s", got[0], tc.want)
			}
		})
	}
	c := llm.New(llm.Config{BaseURL: "http://127.0.0.1:1/v1"})
	if _, err := c.Decide(t.Context(), "magic", llm.DecideRequest{}); err == nil {
		t.Fatal("an unknown API was accepted")
	}
}

func TestDecideNormalisesAnswers(t *testing.T) {
	tests := []struct {
		name, body string
		check      func(t *testing.T, r *llm.DecideResponse)
	}{
		{"systemone object", `{"model":"judge","answers":{
			"kind":{"choice":"bug","probabilities":{"bug":0.9,"feature":0.1},"confidence":0.7},
			"crash":{"noul":0.8,"probabilities":{"true":0.8,"false":0.2}},
			"sev":{"score":1.4,"legend":{"0":"low","1":"medium","2":"high"},"probabilities":{"0":0.1,"1":0.4,"2":0.5}}},
			"usage":{"input_tokens":10,"output_tokens":3}}`,
			func(t *testing.T, r *llm.DecideResponse) {
				k, c, s := r.Answers["kind"], r.Answers["crash"], r.Answers["sev"]
				if k.Choice != "bug" || !near(k.Probabilities["feature"], 0.1) || !near(k.Confidence, 0.7) {
					t.Errorf("kind = %+v", k)
				}
				if !near(c.Yes, 0.8) || !near(c.Probabilities["yes"], 0.8) || !near(c.Probabilities["no"], 0.2) {
					t.Errorf("crash = %+v", c)
				}
				if !near(s.Score, 1.4) || !near(s.Probabilities["high"], 0.5) || !near(s.Probabilities["low"], 0.1) {
					t.Errorf("sev = %+v", s)
				}
				if r.Usage.InputTokens != 10 || r.Usage.OutputTokens != 3 || r.Model != "judge" {
					t.Errorf("usage = %+v, model %q", r.Usage, r.Model)
				}
			}},
		{"decisions array with names and predicate", `{"answers":[
			{"name":"kind","choice":"feature","probabilities":{"bug":0.2,"feature":0.8}},
			{"name":"crash","predicate":0.1},
			{"id":"sev","probabilities":{"low":0.5,"medium":0.5}}]}`,
			func(t *testing.T, r *llm.DecideResponse) {
				if r.Answers["kind"].Choice != "feature" {
					t.Errorf("kind = %+v", r.Answers["kind"])
				}
				c := r.Answers["crash"]
				if !near(c.Yes, 0.1) || !near(c.Probabilities["no"], 0.9) {
					t.Errorf("crash = %+v", c)
				}
				if s := r.Answers["sev"]; !near(s.Score, 0.5) {
					t.Errorf("sev = %+v", s)
				}
			}},
		{"values derived from probabilities", `{"answers":{
			"kind":{"probabilities":{"bug":0.3,"question":0.6,"feature":0.1,"odd":"x"}},
			"crash":{"noul":"yes","probabilities":{"Yes":0.65,"No":0.35}},
			"sev":{"probabilities":{"0":0.0,"1":0.0,"2":1.0}}}}`,
			func(t *testing.T, r *llm.DecideResponse) {
				if r.Answers["kind"].Choice != "question" {
					t.Errorf("kind = %+v", r.Answers["kind"])
				}
				if !near(r.Answers["crash"].Yes, 0.65) {
					t.Errorf("crash = %+v", r.Answers["crash"])
				}
				if !near(r.Answers["sev"].Score, 2) {
					t.Errorf("sev = %+v", r.Answers["sev"])
				}
			}},
		{"unreadable answers are left out", `{"answers":{"kind":{"choice":"bug"},"crash":{"noul":"maybe"},"sev":7,"extra":{"choice":"x"}}}`,
			func(t *testing.T, r *llm.DecideResponse) {
				if len(r.Answers) != 1 || r.Answers["kind"].Choice != "bug" {
					t.Errorf("answers = %+v", r.Answers)
				}
			}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := newDecisionServer(t)
			d.systemOne = func([]byte) (int, string) { return 200, tc.body }
			r, err := llm.New(llm.Config{BaseURL: d.baseURL(), APIKey: verifyKey, Model: "judge"}).
				Decide(t.Context(), "", llm.DecideRequest{Input: "x", Questions: questions})
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, r)
		})
	}
}

func TestDecideFailures(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		body     string
		wantKind llm.Kind
		calls    int
	}{
		{"no readable answer", 200, `{"answers":{}}`, llm.KindOther, 1},
		{"not JSON", 200, `<html>`, llm.KindOther, 1},
		{"not implemented is not retried", 501, `{"detail":"logprobs mode required"}`, llm.KindBadRequest, 1},
		{"bad request", 400, `{"error":{"message":"instructions not allowed ` + verifyKey + `"}}`, llm.KindBadRequest, 1},
		{"server error is retried", 503, `{}`, llm.KindTransient, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := newDecisionServer(t)
			d.systemOne = func([]byte) (int, string) { return tc.status, tc.body }
			c := llm.New(llm.Config{BaseURL: d.baseURL(), APIKey: verifyKey, Model: "judge", MaxRetries: 1, RetryDelay: 1})
			_, err := c.Decide(t.Context(), "", llm.DecideRequest{Input: "x", Questions: questions})
			e, ok := errors.AsType[*llm.Error](err)
			if !ok || e.Kind != tc.wantKind {
				t.Fatalf("err = %v, want kind %v", err, tc.wantKind)
			}
			if strings.Contains(err.Error(), verifyKey) {
				t.Fatalf("error leaks the key: %v", err)
			}
			if n := len(d.calls("/v1/systemone")); n != tc.calls {
				t.Fatalf("%d calls, want %d", n, tc.calls)
			}
		})
	}
}

func TestListModelInfo(t *testing.T) {
	d := newDecisionServer(t)
	d.caps = map[string][]string{"judge": {"decisions"}}
	infos, err := llm.New(llm.Config{BaseURL: d.baseURL(), APIKey: verifyKey}).ListModelInfo(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 2 || infos[0].ID != "chat" || infos[0].Capabilities != nil ||
		infos[1].ID != "judge" || len(infos[1].Capabilities) != 1 || infos[1].Capabilities[0] != llm.CapabilityDecisions {
		t.Fatalf("infos = %+v", infos)
	}
}
