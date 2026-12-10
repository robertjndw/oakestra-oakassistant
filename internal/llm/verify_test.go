package llm_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
)

const verifyKey = "sk-very-secret-key-123"

// toolServer answers chat requests that offer a tool with a tool call and
// the others with text, like a model served with tool calling enabled.
func toolServer(t *testing.T) *agenttest.Server {
	t.Helper()
	srv := agenttest.New(t)
	srv.Models = []string{"good", "other"}
	srv.Respond = func(req agenttest.Request, _ int) agenttest.Turn {
		if len(req.Tools) > 0 {
			return agenttest.ToolTurn("ping", "{}")
		}
		return agenttest.TextTurn("ok")
	}
	return srv
}

func byID(checks []llm.Check, id string) llm.Check {
	for _, c := range checks {
		if c.ID == id {
			return c
		}
	}
	return llm.Check{}
}

func TestVerifyConfig(t *testing.T) {
	ok := func(t *testing.T) llm.Config {
		return llm.Config{BaseURL: toolServer(t).BaseURL(), Model: "good", APIKey: verifyKey}
	}
	tests := []struct {
		name     string
		cfg      func(t *testing.T) llm.Config
		models   []string
		failID   string // first failing check, "" when all pass
		wantMsg  string // substring of the failing message
		wantHint string
	}{
		{"all pass", ok, []string{"other"}, "", "", ""},
		{"wrong key", func(t *testing.T) llm.Config {
			s := toolServer(t)
			s.RequireKey = "different"
			return llm.Config{BaseURL: s.BaseURL(), Model: "good", APIKey: verifyKey}
		}, nil, llm.CheckEndpoint, "rejected the API key", "enter the API key again"},
		{"missing /v1", func(t *testing.T) llm.Config {
			return llm.Config{BaseURL: strings.TrimSuffix(toolServer(t).BaseURL(), "/v1"), Model: "good", APIKey: verifyKey}
		}, nil, llm.CheckEndpoint, "does not look like an OpenAI-compatible API", "/v1"},
		{"not an API at all", func(t *testing.T) llm.Config {
			h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("<html>login</html>"))
			}))
			t.Cleanup(h.Close)
			return llm.Config{BaseURL: h.URL, Model: "good", APIKey: verifyKey}
		}, nil, llm.CheckEndpoint, "does not look like an OpenAI-compatible API", "/v1"},
		{"unreachable host", func(t *testing.T) llm.Config {
			h := httptest.NewServer(http.NotFoundHandler())
			addr := h.URL
			h.Close()
			return llm.Config{BaseURL: addr + "/v1", Model: "good", APIKey: verifyKey}
		}, nil, llm.CheckEndpoint, "cannot be reached", "host name and port"},
		{"server error", func(t *testing.T) llm.Config {
			h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "boom "+verifyKey, http.StatusInternalServerError)
			}))
			t.Cleanup(h.Close)
			return llm.Config{BaseURL: h.URL + "/v1", Model: "good", APIKey: verifyKey}
		}, nil, llm.CheckEndpoint, "internal error", "log"},
		{"model missing", func(t *testing.T) llm.Config {
			return llm.Config{BaseURL: toolServer(t).BaseURL(), Model: "nope", APIKey: verifyKey}
		}, nil, llm.CheckModel, `"nope" is not offered`, "Available models: good, other"},
		{"feature model missing", ok, []string{"ghost"}, llm.CheckModel, `"ghost" is not offered`, "Available models"},
		{"not a chat model", func(t *testing.T) llm.Config {
			s := toolServer(t)
			s.DecisionModels = []string{"judge"}
			return llm.Config{BaseURL: s.BaseURL(), Model: "judge", APIKey: verifyKey}
		}, nil, llm.CheckModel, `"judge" serves only decisions on this server, not chat`, "Available models: good, other"},
		{"chat refused", func(t *testing.T) llm.Config {
			s := toolServer(t)
			s.Respond = func(agenttest.Request, int) agenttest.Turn {
				return agenttest.Turn{Status: 400, ErrMessage: "bad " + verifyKey}
			}
			return llm.Config{BaseURL: s.BaseURL(), Model: "good", APIKey: verifyKey}
		}, nil, llm.CheckChat, "refused the test question", "chat model"},
		{"chat server error", func(t *testing.T) llm.Config {
			s := toolServer(t)
			s.Respond = func(agenttest.Request, int) agenttest.Turn { return agenttest.Turn{Status: 500} }
			return llm.Config{BaseURL: s.BaseURL(), Model: "good", APIKey: verifyKey}
		}, nil, llm.CheckChat, "internal error", "log"},
		{"no tool calls", func(t *testing.T) llm.Config {
			s := toolServer(t)
			s.Respond = func(agenttest.Request, int) agenttest.Turn { return agenttest.TextTurn("I would call ping") }
			return llm.Config{BaseURL: s.BaseURL(), Model: "good", APIKey: verifyKey}
		}, nil, llm.CheckToolCalling, "plain text instead of calling", "--enable-auto-tool-choice"},
		{"tools rejected", func(t *testing.T) llm.Config {
			s := toolServer(t)
			s.Respond = func(req agenttest.Request, _ int) agenttest.Turn {
				if len(req.Tools) > 0 {
					return agenttest.Turn{Status: 400, ErrMessage: "\"auto\" tool choice requires --enable-auto-tool-choice"}
				}
				return agenttest.TextTurn("ok")
			}
			return llm.Config{BaseURL: s.BaseURL(), Model: "good", APIKey: verifyKey}
		}, nil, llm.CheckToolCalling, "refused a request that offers tools", "--tool-call-parser"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			checks := llm.VerifyConfig(t.Context(), tc.cfg(t), tc.models)
			if len(checks) != 4 {
				t.Fatalf("got %d checks: %+v", len(checks), checks)
			}
			failed := ""
			for _, c := range checks {
				if strings.Contains(c.Message, verifyKey) || strings.Contains(c.Hint, verifyKey) {
					t.Fatalf("check %s leaks the key: %+v", c.ID, c)
				}
				if !c.OK && failed == "" {
					failed = c.ID
				}
			}
			if failed != tc.failID {
				t.Fatalf("first failing check = %q, want %q: %+v", failed, tc.failID, checks)
			}
			if failed == "" {
				return
			}
			c := byID(checks, failed)
			if !strings.Contains(c.Message, tc.wantMsg) || !strings.Contains(c.Hint, tc.wantHint) {
				t.Fatalf("check = %+v, want message %q and hint %q", c, tc.wantMsg, tc.wantHint)
			}
			for _, later := range checks[indexOf(checks, failed)+1:] {
				if later.OK || !strings.HasPrefix(later.Message, "Skipped") {
					t.Fatalf("check after the failure is not skipped: %+v", later)
				}
			}
		})
	}
}

func indexOf(cs []llm.Check, id string) int {
	for i, c := range cs {
		if c.ID == id {
			return i
		}
	}
	return -1
}

func TestVerifyStored(t *testing.T) {
	srv := toolServer(t)
	srv.RequireKey = verifyKey
	s, _ := newStore(t)
	e := mustCreate(t, s, llm.EndpointInput{Name: "a", BaseURL: srv.BaseURL(), APIKey: verifyKey, DefaultModel: "good",
		FeatureModels: map[string]string{"pr_review": "other"}})
	checks, err := s.Verify(t.Context(), e.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range checks {
		if !c.OK {
			t.Fatalf("check failed: %+v", c)
		}
	}
	if _, err := s.Verify(t.Context(), "l_missing"); err == nil {
		t.Fatal("Verify of a missing endpoint succeeded")
	}
}

// The result of Verify outlives the process and is marked stale once the
// checked settings change, so the setup checklist never needs a model call
// to show it.
func TestVerifyStoresTheResult(t *testing.T) {
	srv := toolServer(t)
	srv.RequireKey = verifyKey
	s, _ := newStore(t)
	e := mustCreate(t, s, llm.EndpointInput{Name: "a", BaseURL: srv.BaseURL(), APIKey: verifyKey, DefaultModel: "good"})
	if _, ok, err := s.LastVerification(t.Context(), e.ID); err != nil || ok {
		t.Fatalf("before any check: ok = %v, err = %v", ok, err)
	}
	if _, err := s.Verify(t.Context(), e.ID); err != nil {
		t.Fatal(err)
	}
	v, ok, err := s.LastVerification(t.Context(), e.ID)
	if err != nil || !ok || !v.Current || v.At.IsZero() || len(v.Checks) != 4 || !byID(v.Checks, llm.CheckToolCalling).OK {
		t.Fatalf("after a check: %+v ok = %v err = %v", v, ok, err)
	}

	name := "renamed"
	if _, err := s.Update(t.Context(), e.ID, llm.EndpointPatch{Name: &name}); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := s.LastVerification(t.Context(), e.ID); !v.Current {
		t.Fatal("a rename made the result stale")
	}
	for _, p := range []llm.EndpointPatch{
		{DefaultModel: new("other")},
		{APIKey: new(verifyKey)},
		{BaseURL: new(srv.BaseURL() + "/")},
		{SetFeatureModels: true, FeatureModels: map[string]string{"pr_review": "good"}},
	} {
		if _, err := s.Verify(t.Context(), e.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Update(t.Context(), e.ID, p); err != nil {
			t.Fatal(err)
		}
		if v, ok, _ := s.LastVerification(t.Context(), e.ID); !ok || v.Current {
			t.Fatalf("after %+v: ok = %v current = %v", p, ok, v.Current)
		}
	}

	// A check its caller gave up on keeps the last real result.
	if _, err := s.Verify(t.Context(), e.ID); err != nil {
		t.Fatal(err)
	}
	before, _, _ := s.LastVerification(t.Context(), e.ID)
	ctx, cancel := context.WithCancel(t.Context())
	srv.Respond = func(agenttest.Request, int) agenttest.Turn {
		cancel()
		return agenttest.TextTurn("ok")
	}
	if _, err := s.Verify(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	if after, _, _ := s.LastVerification(t.Context(), e.ID); !after.At.Equal(before.At) || !after.Current {
		t.Fatalf("a cancelled check replaced the result: %+v", after)
	}
}
