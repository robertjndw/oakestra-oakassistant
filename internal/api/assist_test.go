package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/auth"
	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

const assistKey = "sk-assist-api-key-0123456789"

// withAssistModel serves e's routes again with an LLM endpoint store whose
// default endpoint is the model at base ("" for no endpoint).
func withAssistModel(t *testing.T, e *flowEnv, base string) {
	t.Helper()
	box, err := store.NewSecretBox(bytes.Repeat([]byte{7}, store.SecretKeyLen))
	if err != nil {
		t.Fatal(err)
	}
	eps := llm.NewEndpointStore(e.db, box)
	if base != "" {
		if _, err := eps.Create(t.Context(), llm.EndpointInput{Name: "local", BaseURL: base, APIKey: assistKey,
			DefaultModel: "fake-model", MakeDefault: true}); err != nil {
			t.Fatal(err)
		}
	}
	a := New(Options{DB: e.db, Forges: e.forges, Factory: e.factory, Jobs: e.m, Engine: e.eng, LLM: eps, AuthMode: config.AdminAuthNone})
	e.h = a.Handler()
}

func assistRequest(text string) string {
	return mustJSON(map[string]any{"messages": []map[string]string{{"role": "user", "content": text}}})
}

func TestAssistHappyPath(t *testing.T) {
	e := newFlowEnv(t)
	srv := agenttest.New(t)
	srv.Respond = agenttest.Demo(agenttest.DemoOptions{})
	withAssistModel(t, e, srv.BaseURL())

	var out assistJSON
	e.call(http.MethodPost, Prefix+"/workflows/assist", assistRequest("answer questions from a form"), http.StatusOK, &out)
	if len(out.Definition) == 0 || out.YAML == "" || len(out.Problems) != 0 || len(out.Questions) != 1 || out.Attempts != 1 || out.Model != "fake-model" {
		t.Fatalf("reply = %+v", out)
	}
	if !strings.Contains(out.YAML, "manual.started") {
		t.Fatalf("yaml = %s", out.YAML)
	}

	reqs := srv.Requests()
	if len(reqs) != 1 {
		t.Fatalf("%d model calls", len(reqs))
	}
	raw, _ := json.Marshal(reqs[0].Messages)
	prompt := string(raw)
	if !strings.Contains(prompt, "fake:oak/app") {
		t.Fatal("the repository's name did not reach the model")
	}
	for _, secret := range []string{assistKey, "forge.example", `"token"`} {
		if strings.Contains(prompt, secret) {
			t.Fatalf("the prompt holds %q", secret)
		}
	}

	// The answer's definition goes back as the draft of the next turn.
	body := mustJSON(map[string]any{
		"messages": []map[string]string{
			{"role": "user", "content": "answer questions from a form"},
			{"role": "assistant", "content": out.Message},
			{"role": "user", "content": "post it to the chat"},
		},
		"definition": out.Definition,
	})
	e.call(http.MethodPost, Prefix+"/workflows/assist", body, http.StatusOK, &out)
	if last := lastAssistUser(srv.Requests()[1]); !strings.Contains(last, "<<<BEGIN UNTRUSTED") || !strings.Contains(last, "Answer a question") {
		t.Fatalf("the draft did not reach the model fenced: %s", last)
	}
}

func lastAssistUser(r agenttest.Request) string {
	ms := r.Decoded()
	return ms[len(ms)-1].Content
}

func TestAssistRequestLimits(t *testing.T) {
	e := newFlowEnv(t)
	srv := agenttest.New(t)
	withAssistModel(t, e, srv.BaseURL())
	many := make([]map[string]string, 21)
	for i := range many {
		many[i] = map[string]string{"role": "user", "content": "x"}
	}
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"no messages", `{"messages": []}`, http.StatusBadRequest},
		{"too many", mustJSON(map[string]any{"messages": many}), http.StatusBadRequest},
		{"too long", assistRequest(strings.Repeat("a", 33<<10)), http.StatusBadRequest},
		{"empty content", `{"messages": [{"role": "user", "content": " "}]}`, http.StatusBadRequest},
		{"system role", `{"messages": [{"role": "system", "content": "x"}, {"role": "user", "content": "y"}]}`, http.StatusBadRequest},
		{"last is assistant", `{"messages": [{"role": "user", "content": "x"}, {"role": "assistant", "content": "y"}]}`, http.StatusBadRequest},
		{"unknown field", `{"messages": [{"role": "user", "content": "x"}], "extra": 1}`, http.StatusBadRequest},
		{"definition not a workflow", `{"messages": [{"role": "user", "content": "x"}], "definition": {"bogus": 1}}`, http.StatusUnprocessableEntity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, raw := e.do(http.MethodPost, Prefix+"/workflows/assist", tc.body, "")
			if code != tc.want {
				t.Fatalf("= %d %s, want %d", code, raw, tc.want)
			}
		})
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d model calls for refused requests", n)
	}
}

func TestAssistWithoutModel(t *testing.T) {
	e := newFlowEnv(t)
	withAssistModel(t, e, "")
	code, raw := e.do(http.MethodPost, Prefix+"/workflows/assist", assistRequest("x"), "")
	if code != http.StatusConflict || errCode(t, raw) != "invalid_state" || !strings.Contains(string(raw), "Models page") {
		t.Fatalf("= %d %s", code, raw)
	}
}

func TestAssistModelFails(t *testing.T) {
	e := newFlowEnv(t)
	srv := agenttest.New(t, agenttest.Turn{Status: http.StatusUnauthorized, ErrCode: "invalid_api_key", ErrMessage: "Incorrect API key " + assistKey})
	withAssistModel(t, e, srv.BaseURL())
	code, raw := e.do(http.MethodPost, Prefix+"/workflows/assist", assistRequest("x"), "")
	if code != http.StatusBadGateway || !strings.Contains(string(raw), "API key") || strings.Contains(string(raw), assistKey) ||
		strings.Contains(string(raw), "Incorrect") {
		t.Fatalf("= %d %s", code, raw)
	}
}

func TestAssistAdminOnly(t *testing.T) {
	sm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/user/bob" {
			_, _ = w.Write([]byte(`{"name":"bob","roles":["Application_Provider"]}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(sm.Close)
	e := newFlowEnvAuth(t, config.AdminAuthIntrospect, auth.NewIntrospector(sm.URL+"/api", sm.Client()))
	code, raw := e.do(http.MethodPost, Prefix+"/workflows/assist", assistRequest("x"), jwt("bob"))
	if code != http.StatusForbidden {
		t.Fatalf("= %d %s", code, raw)
	}
}
