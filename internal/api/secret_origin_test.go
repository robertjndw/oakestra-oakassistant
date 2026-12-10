package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// A stored secret only ever goes to the host it was entered for: moving an
// endpoint or a connection to another scheme, host or port needs the secret
// again, and probing another server never borrows the stored key.
func TestStoredSecretsStayWithTheirHost(t *testing.T) {
	e := newFullEnv(t, envConfig{})
	ep := e.createEndpoint("good")
	conn := e.createConnection("gh")
	base := e.model.BaseURL()
	body := func(m map[string]string) string { b, _ := json.Marshal(m); return string(b) }

	refused := []struct {
		name, method, path, body, field string
	}{
		{"probe another host with the stored key", http.MethodPost, "/llm-endpoints/probe-models",
			body(map[string]string{"base_url": "http://attacker.example/v1", "endpoint_id": ep.ID}), "api_key"},
		{"probe another port with the stored key", http.MethodPost, "/llm-endpoints/probe-models",
			body(map[string]string{"base_url": strings.Replace(base, "127.0.0.1:", "127.0.0.1:1", 1), "endpoint_id": ep.ID}), "api_key"},
		{"move an endpoint keeping its key", http.MethodPatch, "/llm-endpoints/" + ep.ID,
			body(map[string]string{"base_url": "http://attacker.example/v1"}), "api_key"},
		{"move an endpoint to https keeping its key", http.MethodPatch, "/llm-endpoints/" + ep.ID,
			body(map[string]string{"base_url": strings.Replace(base, "http://", "https://", 1)}), "api_key"},
		{"move a connection keeping its key", http.MethodPatch, "/connections/" + conn.ID,
			body(map[string]string{"base_url": "https://attacker.example/api/v3"}), "private_key"},
	}
	for _, tt := range refused {
		t.Run(tt.name, func(t *testing.T) {
			code, raw := e.do(tt.method, Prefix+tt.path, tt.body, "")
			if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), tt.field+":") || !strings.Contains(string(raw), "again") {
				t.Fatalf("= %d %s, want 422 naming %s", code, raw, tt.field)
			}
		})
	}
	if got := e.model.ModelListings(); got != 0 {
		t.Fatalf("the model server was asked %d times", got)
	}

	allowed := []struct {
		name, method, path, body string
		want                     int
	}{
		{"probe the same host with the stored key", http.MethodPost, "/llm-endpoints/probe-models",
			body(map[string]string{"base_url": base + "/", "endpoint_id": ep.ID}), http.StatusOK},
		{"move an endpoint with a new key", http.MethodPatch, "/llm-endpoints/" + ep.ID,
			body(map[string]string{"base_url": "http://other.example/v1", "api_key": "sk-new"}), http.StatusOK},
		{"move a connection with a new key", http.MethodPatch, "/connections/" + conn.ID,
			body(map[string]string{"base_url": "https://ghe.example/api/v3", "private_key": testKey}), http.StatusOK},
		{"change the path on the same host", http.MethodPatch, "/connections/" + conn.ID,
			body(map[string]string{"base_url": "https://ghe.example:443/api/v4"}), http.StatusOK},
	}
	for _, tt := range allowed {
		t.Run(tt.name, func(t *testing.T) {
			if code, raw := e.do(tt.method, Prefix+tt.path, tt.body, ""); code != tt.want {
				t.Fatalf("= %d %s, want %d", code, raw, tt.want)
			}
		})
	}
}
