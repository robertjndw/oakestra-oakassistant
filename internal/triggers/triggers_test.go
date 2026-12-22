package triggers_test

import (
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/triggers"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers/manual"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers/schedule"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers/webhook"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

func TestRegistry(t *testing.T) {
	r, err := triggers.NewRegistry([]triggers.Block{webhook.Block(), schedule.Block(), manual.Block()})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Events()) != 3 {
		t.Fatalf("events = %v", r.Events())
	}
	for _, e := range r.Events() {
		if e.HasItem() {
			t.Errorf("%s has an item", e.Name)
		}
	}
	if _, ok := r.Lookup(webhook.Event); !ok {
		t.Error("webhook missing")
	}
	bad := webhook.Block()
	bad.Event.Source = workflow.SourceRepository
	for name, bs := range map[string][]triggers.Block{
		"twice":    {webhook.Block(), webhook.Block()},
		"no impl":  {{Event: webhook.Block().Event}},
		"has item": {bad},
	} {
		if _, err := triggers.NewRegistry(bs); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestManualForm(t *testing.T) {
	with := map[string]any{"fields": map[string]any{
		"topic": map[string]any{"type": "text", "required": true},
		"kind":  map[string]any{"type": "choice", "enum": []any{"bug", "idea"}, "default": "bug"},
	}}
	f, ps := manual.Manual{}.Manual(triggers.ManualStart{With: with, Inputs: map[string]any{"topic": "x", "kind": "nope", "extra": 1}, By: "admin"})
	if len(ps) != 2 {
		t.Fatalf("problems = %v, fields %v", ps, f)
	}
	for _, p := range ps {
		if p.Field != "inputs.kind" && p.Field != "inputs.extra" {
			t.Errorf("problem at %s", p.Field)
		}
	}
	f, ps = manual.Manual{}.Manual(triggers.ManualStart{With: with, Inputs: map[string]any{"topic": "x"}, By: "admin"})
	in, _ := f["inputs"].(map[string]any)
	if len(ps) > 0 || f["by"] != "admin" || in["kind"] != "bug" {
		t.Fatalf("fields = %v, %v", f, ps)
	}
}
