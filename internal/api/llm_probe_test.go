package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/auth"
	"github.com/robertjndw/oakestra-oakassistant/internal/config"
)

func TestProbeModels(t *testing.T) {
	e := newFullEnv(t, envConfig{})
	stored := e.createEndpoint("good")
	base := e.model.BaseURL()
	type probeResp struct {
		Models []string `json:"models"`
	}
	body := func(m map[string]string) string { b, _ := json.Marshal(m); return string(b) }
	path := Prefix + "/llm-endpoints/probe-models"

	t.Run("typed key", func(t *testing.T) {
		var got probeResp
		e.call(http.MethodPost, path, body(map[string]string{"base_url": base + "/", "api_key": llmTestKey}), http.StatusOK, &got)
		if strings.Join(got.Models, ",") != "good,other" {
			t.Fatalf("models = %v", got.Models)
		}
	})
	t.Run("stored key of the endpoint", func(t *testing.T) {
		var got probeResp
		e.call(http.MethodPost, path, body(map[string]string{"base_url": base, "endpoint_id": stored.ID}), http.StatusOK, &got)
		if strings.Join(got.Models, ",") != "good,other" {
			t.Fatalf("models = %v", got.Models)
		}
	})
	t.Run("typed key wins over the stored one", func(t *testing.T) {
		code, raw := e.do(http.MethodPost, path, body(map[string]string{"base_url": base, "api_key": "wrong-key", "endpoint_id": stored.ID}), "")
		if code != http.StatusBadGateway || !strings.Contains(string(raw), "rejected the API key") {
			t.Fatalf("= %d %s", code, raw)
		}
	})

	failures := []struct {
		name string
		body map[string]string
		want int
		text string
	}{
		{"rejected key", map[string]string{"base_url": base, "api_key": "wrong-key-SECRETVALUE"}, http.StatusBadGateway, "rejected the API key"},
		{"no key at all", map[string]string{"base_url": base}, http.StatusBadGateway, "rejected the API key"},
		{"wrong path", map[string]string{"base_url": strings.TrimSuffix(base, "/v1"), "api_key": llmTestKey}, http.StatusBadGateway, "/v1"},
		{"unreachable", map[string]string{"base_url": "http://127.0.0.1:1/v1", "api_key": llmTestKey}, http.StatusBadGateway, "cannot be reached"},
		{"bad url", map[string]string{"base_url": "ftp://x"}, http.StatusUnprocessableEntity, "base_url"},
		{"missing url", map[string]string{"api_key": "k"}, http.StatusUnprocessableEntity, "base_url"},
		{"unknown endpoint", map[string]string{"base_url": base, "endpoint_id": "l_missing"}, http.StatusNotFound, "does not exist"},
	}
	for _, tt := range failures {
		t.Run(tt.name, func(t *testing.T) {
			code, raw := e.do(http.MethodPost, path, body(tt.body), "")
			if code != tt.want || !strings.Contains(string(raw), tt.text) {
				t.Fatalf("= %d %s, want %d containing %q", code, raw, tt.want, tt.text)
			}
			errCode(t, raw)
			for _, key := range []string{llmTestKey, "wrong-key-SECRETVALUE"} {
				if strings.Contains(string(raw), key) {
					t.Fatalf("error carries the key: %s", raw)
				}
			}
		})
	}

	t.Run("stored key that does not open", func(t *testing.T) {
		if _, err := e.db.ExecContext(t.Context(), `UPDATE llm_endpoints SET api_key = 'v1:AAAA' WHERE id = ?`, stored.ID); err != nil {
			t.Fatal(err)
		}
		code, raw := e.do(http.MethodPost, path, body(map[string]string{"base_url": base, "endpoint_id": stored.ID}), "")
		if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "cannot be decrypted") || strings.Contains(string(raw), "v1:") {
			t.Fatalf("= %d %s", code, raw)
		}
	})

	// Creating an endpoint still names the model.
	code, raw := e.do(http.MethodPost, Prefix+"/llm-endpoints", body(map[string]string{"name": "x", "base_url": base}), "")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "default_model") {
		t.Fatalf("create without model = %d %s", code, raw)
	}
	for _, b := range e.bodies {
		if strings.Contains(b, llmTestKey) {
			t.Fatalf("a response carries the key: %s", b)
		}
	}
}

func TestProbeModelsIsAdminOnly(t *testing.T) {
	sm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/user/bob" {
			_, _ = w.Write([]byte(`{"name":"bob","roles":["Application_Provider"]}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(sm.Close)
	e := newEnv(t, config.AdminAuthIntrospect, auth.NewIntrospector(sm.URL+"/api", sm.Client()))
	code, raw := e.do(http.MethodPost, Prefix+"/llm-endpoints/probe-models", `{"base_url":"http://x/v1"}`, jwt("bob"))
	if code != http.StatusForbidden {
		t.Fatalf("user = %d %s", code, raw)
	}
}
