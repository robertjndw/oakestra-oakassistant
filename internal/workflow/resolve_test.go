package workflow_test

import (
	"errors"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

func TestResolveInputs(t *testing.T) {
	st, _ := blocks.MustCatalog().Step("forge.open_pull")
	data := workflow.SampleData()
	got, err := workflow.ResolveInputs(st, map[string]any{
		"changes":  "{{ steps.plan.plan }}",
		"title":    "Fix #{{ item.number }}",
		"reviewer": "{{ steps.skipped.author }}",
		"draft":    false,
	}, data)
	if err != nil {
		t.Fatal(err)
	}
	if got["title"] != "Fix #7" || got["draft"] != false || got["max_changed_files"] != int64(20) {
		t.Errorf("resolved = %v", got)
	}
	if _, ok := got["reviewer"]; ok {
		t.Error("an optional input whose value is missing must stay unset")
	}
	_, err = workflow.ResolveInputs(st, map[string]any{"changes": "{{ steps.skipped.changes }}", "title": "t"}, data)
	var m *workflow.MissingError
	if !errors.As(err, &m) || !m.Skipped {
		t.Errorf("a required input from a skipped step must report it: %v", err)
	}
	rp, _ := blocks.MustCatalog().Step("review.post")
	got, err = workflow.ResolveInputs(rp, map[string]any{"review": "{{ steps.plan.plan }}", "summary_template": "{{findings}}"}, data)
	if err != nil || got["summary_template"] != "{{findings}}" {
		t.Errorf("verbatim input = %v, %v", got["summary_template"], err)
	}
}

func TestResolveInputsFencesPrompts(t *testing.T) {
	cat := blocks.MustCatalog()
	agent, _ := cat.Step("agent.run")
	got, err := workflow.ResolveInputs(agent, map[string]any{"prompt": "Summarise {{ item.title }}"}, workflow.SampleData())
	if err != nil {
		t.Fatal(err)
	}
	parts, ok := got["prompt"].([]workflow.Part)
	if !ok || len(parts) != 2 || parts[1].Kind != workflow.PartValue || parts[1].Value != "Crash on start" {
		t.Errorf("prompt = %#v", got["prompt"])
	}
	plan, _ := cat.Step("fix.plan")
	got, err = workflow.ResolveInputs(plan, map[string]any{"note": "{{ event.author }}", "change_request": "{{ steps.skipped.x }}"}, workflow.SampleData())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["note"].([]workflow.Part); !ok {
		t.Errorf("note = %#v", got["note"])
	}
	if _, ok := got["change_request"]; ok {
		t.Error("a missing optional fenced input must stay unset")
	}
}
