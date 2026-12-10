package llm_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
)

func TestDecisionModelEndpoints(t *testing.T) {
	s, db := newStore(t)
	ctx := t.Context()

	if _, err := s.Create(ctx, llm.EndpointInput{Name: "none", BaseURL: "http://x/v1"}); !errors.Is(err, llm.ErrNoModel) {
		t.Fatalf("no model at all: %v", err)
	}
	if _, err := s.Create(ctx, llm.EndpointInput{Name: "x", BaseURL: "http://x/v1", DecisionModel: "j", MakeDefault: true}); !errors.Is(err, llm.ErrDecisionsOnlyDefault) {
		t.Fatalf("decisions-only default: %v", err)
	}
	// A decisions-only endpoint created first does not become the default,
	// so the first chat endpoint after it does.
	only := mustCreate(t, s, llm.EndpointInput{Name: "only", BaseURL: "http://only/v1", DecisionModel: "judge"})
	if only.IsDefault || only.ServesChat() || only.DecisionModel != "judge" {
		t.Fatalf("decisions-only = %+v", only)
	}
	if _, err := s.Resolve(ctx, "", "", "x"); !errors.Is(err, llm.ErrNoEndpoint) {
		t.Fatalf("Resolve with only a decisions-only endpoint: %v", err)
	}
	if _, err := s.Resolve(ctx, only.ID, "", "x"); !errors.Is(err, llm.ErrNoEndpoint) {
		t.Fatalf("Resolve of a decisions-only endpoint: %v", err)
	}
	chat := mustCreate(t, s, llm.EndpointInput{Name: "chat", BaseURL: "http://chat/v1", DefaultModel: "m"})
	if !chat.IsDefault {
		t.Fatal("the first chat endpoint is not the default")
	}
	if _, err := s.Update(ctx, only.ID, llm.EndpointPatch{MakeDefault: true}); !errors.Is(err, llm.ErrDecisionsOnlyDefault) {
		t.Fatalf("make decisions-only default: %v", err)
	}
	empty := ""
	if _, err := s.Update(ctx, chat.ID, llm.EndpointPatch{DefaultModel: &empty}); !errors.Is(err, llm.ErrNoModel) {
		t.Fatalf("clear the only model: %v", err)
	}
	other := mustCreate(t, s, llm.EndpointInput{Name: "other", BaseURL: "http://other/v1", DefaultModel: "m"})
	if _, err := db.ExecContext(ctx, `INSERT INTO connections (id, name, kind, base_url, created_at, updated_at) VALUES ('c1','c','github','u',0,0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO repositories (id, connection_id, owner, name, llm_endpoint_id, created_at, updated_at) VALUES ('r1','c1','o','n',?,0,0)`, other.ID); err != nil {
		t.Fatal(err)
	}
	judge := "judge2"
	if _, err := s.Update(ctx, other.ID, llm.EndpointPatch{DefaultModel: &empty, DecisionModel: &judge}); !errors.Is(err, llm.ErrDecisionsOnlyInUse) {
		t.Fatalf("decisions-only while a repository chats with it: %v", err)
	}

	// Moving the decision model to the chat endpoint deletes the
	// decisions-only endpoint, which has nothing left to serve.
	moved, err := s.Update(ctx, chat.ID, llm.EndpointPatch{DecisionModel: &judge})
	if err != nil || moved.DecisionModel != "judge2" {
		t.Fatalf("move = %+v, %v", moved, err)
	}
	if _, err := s.Get(ctx, only.ID); !errors.Is(err, llm.ErrEndpointNotFound) {
		t.Fatalf("decisions-only endpoint survived losing its model: %v", err)
	}
	// Moving it again clears it on the chat endpoint, which stays.
	if _, err := s.Update(ctx, other.ID, llm.EndpointPatch{DecisionModel: &judge}); err != nil {
		t.Fatal(err)
	}
	if e, err := s.Get(ctx, chat.ID); err != nil || e.DecisionModel != "" {
		t.Fatalf("old holder = %+v, %v", e, err)
	}
	if e, err := s.DecisionEndpoint(ctx); err != nil || e.ID != other.ID {
		t.Fatalf("DecisionEndpoint = %+v, %v", e, err)
	}
	// Creating one with a decision model takes it too.
	third := mustCreate(t, s, llm.EndpointInput{Name: "third", BaseURL: "http://t/v1", DefaultModel: "m", DecisionModel: "j3"})
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM llm_endpoints WHERE decision_model != ''`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d endpoints with a decision model, %v", n, err)
	}
	if e, _ := s.DecisionEndpoint(ctx); e.ID != third.ID {
		t.Fatalf("decision endpoint = %+v", e)
	}
	// The index holds even when the store is bypassed.
	if _, err := db.ExecContext(ctx, `UPDATE llm_endpoints SET decision_model = 'x' WHERE id = ?`, chat.ID); err == nil {
		t.Fatal("a second decision model was stored")
	}
}

func TestDeletePromotesOnlyChatEndpoints(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	def := mustCreate(t, s, llm.EndpointInput{Name: "def", BaseURL: "http://d/v1", DefaultModel: "m"})
	mustCreate(t, s, llm.EndpointInput{Name: "only", BaseURL: "http://o/v1", DecisionModel: "judge"})
	later := mustCreate(t, s, llm.EndpointInput{Name: "later", BaseURL: "http://l/v1", DefaultModel: "m"})
	if err := s.Delete(ctx, def.ID); err != nil {
		t.Fatal(err)
	}
	if d, err := s.Default(ctx); err != nil || d.ID != later.ID {
		t.Fatalf("Default = %+v, %v", d, err)
	}
}

// A decisions-only endpoint set up first is not the default; when it gains
// a chat model it has to become one, or nothing would resolve.
func TestChatModelOnDecisionsOnlyEndpointMakesDefault(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	only := mustCreate(t, s, llm.EndpointInput{Name: "only", BaseURL: "http://o/v1", DecisionModel: "judge"})
	if _, err := s.Default(ctx); !errors.Is(err, llm.ErrNoEndpoint) {
		t.Fatalf("Default before = %v, want ErrNoEndpoint", err)
	}
	chat := "m"
	if _, err := s.Update(ctx, only.ID, llm.EndpointPatch{DefaultModel: &chat}); err != nil {
		t.Fatal(err)
	}
	if d, err := s.Default(ctx); err != nil || d.ID != only.ID {
		t.Fatalf("Default = %+v, %v", d, err)
	}

	// With a default in place, another endpoint gaining a chat model stays
	// what it was.
	other := mustCreate(t, s, llm.EndpointInput{Name: "other", BaseURL: "http://x/v1", DefaultModel: "m"})
	name := "renamed"
	if e, err := s.Update(ctx, other.ID, llm.EndpointPatch{Name: &name}); err != nil || e.IsDefault {
		t.Fatalf("other = %+v, %v", e, err)
	}
}

func TestVerifyDecision(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(d *decisionServer)
		model   string
		failID  string
		wantMsg string
		wantAPI string
	}{
		{"systemone", nil, "judge", "", "via /v1/systemone", llm.DecisionAPISystemOne},
		{"decisions after a missing systemone", func(d *decisionServer) {
			d.decisions, d.systemOne = d.systemOne, nil
		}, "judge", "", "via /v1/decisions", llm.DecisionAPIDecisions},
		{"decisions after a 501", func(d *decisionServer) {
			d.decisions = d.systemOne
			d.systemOne = func([]byte) (int, string) { return 501, `{"detail":"not supported"}` }
		}, "judge", "", "via /v1/decisions", llm.DecisionAPIDecisions},
		{"neither route", func(d *decisionServer) {
			d.systemOne = func([]byte) (int, string) { return 501, `{}` }
		}, "judge", llm.CheckDecision, "neither /v1/systemone nor /v1/decisions", ""},
		{"refused", func(d *decisionServer) {
			d.systemOne = func([]byte) (int, string) {
				return 400, `{"error":{"message":"model_not_supported ` + verifyKey + `"}}`
			}
		}, "judge", llm.CheckDecision, "refused the test decision", ""},
		{"unreadable", func(d *decisionServer) {
			d.systemOne = func([]byte) (int, string) { return 200, `{"answers":"nope"}` }
		}, "judge", llm.CheckDecision, "cannot read", ""},
		{"wrong key", func(d *decisionServer) { d.key = "other" }, "judge", llm.CheckEndpoint, "rejected the API key", ""},
		{"model missing", nil, "ghost", llm.CheckModel, `"ghost" is not offered`, ""},
		{"chat only by capabilities", func(d *decisionServer) {
			d.caps = map[string][]string{"judge": {"chat"}, "chat": {"chat", "decisions"}}
		}, "judge", llm.CheckModel, "does not serve decisions", ""},
		{"serves decisions by capabilities", func(d *decisionServer) {
			d.caps = map[string][]string{"judge": {"decisions"}}
		}, "judge", "", "via /v1/systemone", llm.DecisionAPISystemOne},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := newDecisionServer(t)
			if tc.prepare != nil {
				tc.prepare(d)
			}
			s, _ := newStore(t)
			e := mustCreate(t, s, llm.EndpointInput{Name: "e", BaseURL: d.baseURL(), APIKey: verifyKey, DecisionModel: tc.model})
			res, err := s.VerifyDecision(t.Context(), e.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Checks) != 3 {
				t.Fatalf("checks = %+v", res.Checks)
			}
			failed, msgs := "", ""
			for _, c := range res.Checks {
				msgs += c.Message + " " + c.Hint + " "
				if !c.OK && failed == "" {
					failed = c.ID
					if !strings.Contains(c.Message, tc.wantMsg) {
						t.Errorf("message = %q, want %q", c.Message, tc.wantMsg)
					}
				}
			}
			if strings.Contains(msgs, verifyKey) {
				t.Fatalf("checks leak the key: %s", msgs)
			}
			if failed != tc.failID {
				t.Fatalf("first failure = %q, want %q: %+v", failed, tc.failID, res.Checks)
			}
			if res.API != tc.wantAPI {
				t.Fatalf("API = %q, want %q", res.API, tc.wantAPI)
			}
			got, _ := s.Get(t.Context(), e.ID)
			if got.DecisionAPI != tc.wantAPI {
				t.Fatalf("stored API = %q, want %q", got.DecisionAPI, tc.wantAPI)
			}
			if tc.failID == "" {
				if !strings.Contains(res.Checks[2].Message, tc.wantMsg) || res.Latency <= 0 {
					t.Fatalf("decision check = %+v, latency %v", res.Checks[2], res.Latency)
				}
				if res.Sample == nil || res.Sample.Answers[0].Label != "bug" || !near(res.Sample.Answers[0].Probability, 0.9) {
					t.Fatalf("sample = %+v", res.Sample)
				}
				// Decision 3.0 and Clef answer 400 to top-level instructions.
				for _, b := range d.calls("/v1/" + tc.wantAPI) {
					var top map[string]json.RawMessage
					if err := json.Unmarshal(b, &top); err != nil {
						t.Fatal(err)
					}
					if _, ok := top["instructions"]; ok {
						t.Fatalf("top-level instructions sent: %s", b)
					}
				}
			}
		})
	}
}

func TestVerifyDecisionErrors(t *testing.T) {
	s, _ := newStore(t)
	chat := mustCreate(t, s, llm.EndpointInput{Name: "chat", BaseURL: "http://x/v1", DefaultModel: "m"})
	if _, err := s.VerifyDecision(t.Context(), chat.ID); !errors.Is(err, llm.ErrNoDecisionModel) {
		t.Fatalf("no decision model: %v", err)
	}
	if _, err := s.VerifyDecision(t.Context(), "l_missing"); !errors.Is(err, llm.ErrEndpointNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

func TestResolveDecision(t *testing.T) {
	d := newDecisionServer(t)
	s, _ := newStore(t)
	ctx := t.Context()
	if target, err := s.ResolveDecision(ctx); target != nil || err != nil {
		t.Fatalf("none configured = %+v, %v", target, err)
	}
	e := mustCreate(t, s, llm.EndpointInput{Name: "e", BaseURL: d.baseURL(), APIKey: verifyKey, DefaultModel: "chat", DecisionModel: "judge"})

	// Never checked: available, on the default route.
	target, err := s.ResolveDecision(ctx)
	if err != nil || target == nil || target.API != llm.DecisionAPISystemOne || target.Model != "judge" ||
		target.Config.Model != "judge" || target.Config.APIKey != verifyKey || target.EndpointID != e.ID {
		t.Fatalf("unchecked = %+v, %v", target, err)
	}

	// A current failed check: unavailable.
	d.systemOne = func([]byte) (int, string) { return 500, `{}` }
	if _, err := s.VerifyDecision(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	if target, err := s.ResolveDecision(ctx); target != nil || err != nil {
		t.Fatalf("after a failed check = %+v, %v", target, err)
	}
	if v, ok, err := s.LastDecisionVerification(ctx, e.ID); err != nil || !ok || !v.Current {
		t.Fatalf("verification = %+v, %v, %v", v, ok, err)
	}

	// A changed decision model makes the failure stale: available again.
	judge := "judge"
	other := "chat"
	if _, err := s.Update(ctx, e.ID, llm.EndpointPatch{DecisionModel: &other}); err != nil {
		t.Fatal(err)
	}
	if v, ok, _ := s.LastDecisionVerification(ctx, e.ID); !ok || v.Current {
		t.Fatalf("after a change = %+v, %v", v, ok)
	}
	if target, err := s.ResolveDecision(ctx); target == nil || err != nil || target.Model != "chat" {
		t.Fatalf("stale failure = %+v, %v", target, err)
	}

	// A passing check on /decisions is remembered.
	if _, err := s.Update(ctx, e.ID, llm.EndpointPatch{DecisionModel: &judge}); err != nil {
		t.Fatal(err)
	}
	d.decisions, d.systemOne = func([]byte) (int, string) { return 200, systemOneAnswer }, nil
	if _, err := s.VerifyDecision(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	if target, err := s.ResolveDecision(ctx); target == nil || err != nil || target.API != llm.DecisionAPIDecisions {
		t.Fatalf("after /decisions passed = %+v, %v", target, err)
	}
	// A new address forgets the route.
	addr := d.baseURL() + "/"
	if got, err := s.Update(ctx, e.ID, llm.EndpointPatch{BaseURL: &addr}); err != nil || got.DecisionAPI != "" {
		t.Fatalf("after moving = %+v, %v", got, err)
	}
	// The chat check is not the decision check: changing the chat model
	// keeps the decision result current.
	if _, err := s.Update(ctx, e.ID, llm.EndpointPatch{BaseURL: new(d.baseURL())}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.VerifyDecision(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, e.ID, llm.EndpointPatch{DefaultModel: new("judge")}); err != nil {
		t.Fatal(err)
	}
	if v, ok, _ := s.LastDecisionVerification(ctx, e.ID); !ok || !v.Current {
		t.Fatalf("after a chat model change = %+v, %v", v, ok)
	}
}

// Verify on a decisions-only endpoint checks the listing and the decision
// model and never asks it to chat.
func TestVerifyDecisionsOnlyEndpoint(t *testing.T) {
	d := newDecisionServer(t)
	s, _ := newStore(t)
	e := mustCreate(t, s, llm.EndpointInput{Name: "e", BaseURL: d.baseURL(), APIKey: verifyKey, DecisionModel: "judge"})
	checks, err := s.Verify(t.Context(), e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(checks) != 2 || !checks[0].OK || !checks[1].OK || !strings.Contains(checks[1].Message, "never asked to chat") {
		t.Fatalf("checks = %+v", checks)
	}
	if n := len(d.calls("/v1/chat/completions")); n != 0 {
		t.Fatalf("%d chat requests", n)
	}
}

func TestDecisionTargetFor(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	e := mustCreate(t, s, llm.EndpointInput{Name: "e", BaseURL: "http://judge/v1", APIKey: verifyKey, DefaultModel: "chat", DecisionModel: "judge"})
	target, err := s.DecisionTargetFor(ctx, e.ID, "judge-at-launch")
	if err != nil || target.Model != "judge-at-launch" || target.Config.Model != "judge-at-launch" ||
		target.Config.APIKey != verifyKey || target.API != llm.DecisionAPISystemOne || target.EndpointID != e.ID {
		t.Fatalf("target = %+v, %v", target, err)
	}
	if _, err := s.DecisionTargetFor(ctx, "nope", "judge"); !errors.Is(err, llm.ErrNoDecisionModel) {
		t.Errorf("unknown endpoint: %v", err)
	}
	if _, err := s.Update(ctx, e.ID, llm.EndpointPatch{DecisionModel: new("")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DecisionTargetFor(ctx, e.ID, "judge"); !errors.Is(err, llm.ErrNoDecisionModel) {
		t.Errorf("endpoint without a decision model: %v", err)
	}
}
