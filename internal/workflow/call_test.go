package workflow_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

const hookCaller = "name: Caller\ntriggers: [{id: hook, event: webhook.received}]\nsteps:\n" +
	"  - {id: sum, uses: agent.run, with: {workspace: none, prompt: x, output: {answer: string, n: integer}}}\n"

func TestValidateCall(t *testing.T) {
	c := blocks.MustCatalog()
	for _, tc := range []struct {
		name, src, path, msg string
	}{
		{"works without an item", hookCaller + "  - {uses: workflow.call, with: {workflow: Tell, inputs: {title: '{{ event.body.msg }}'}}}\n", "", ""},
		{"works on an item", doc(onIssue, "  - {uses: workflow.call, with: {workflow: Tell, inputs: {title: '{{ item.title }}'}}}\n"), "", ""},
		{"calls itself", hookCaller + "  - {uses: workflow.call, with: {workflow: caller}}\n", "steps[1].with.workflow", "cannot start itself"},
		{"templated target", hookCaller + "  - {uses: workflow.call, with: {workflow: '{{ event.body.w }}'}}\n", "steps[1].with.workflow", "must be written out"},
		{"key that is no field name", hookCaller + "  - {uses: workflow.call, with: {workflow: Tell, inputs: {Title: x}}}\n", "steps[1].with.inputs.Title", "not a field name"},
		{"no target", hookCaller + "  - {uses: workflow.call}\n", "steps[1].with.workflow", "input workflow is required"},
		{"object inside text", hookCaller + "  - {uses: workflow.call, with: {workflow: Tell, inputs: {title: 'x {{ steps.sum.output }}'}}}\n", "steps[1].with.inputs.title", "cannot be placed inside text"},
	} {
		d, err := workflow.DecodeYAML([]byte(tc.src))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		ps := workflow.Validate(d, c)
		if tc.path == "" {
			if len(ps) > 0 {
				t.Errorf("%s: %v", tc.name, ps)
			}
			continue
		}
		if !slices.ContainsFunc(ps, func(p workflow.Problem) bool { return p.Path == tc.path && strings.Contains(p.Message, tc.msg) }) {
			t.Errorf("%s: %v, want %s: %q", tc.name, ps, tc.path, tc.msg)
		}
	}
}

func TestCallsAndCheckCall(t *testing.T) {
	c := blocks.MustCatalog()
	src := hookCaller + "  - {id: c, uses: workflow.call, with: {workflow: Tell, inputs: {" +
		"title: '{{ steps.sum.output.answer }}', body: 'From {{ event.body.who }}', level: '{{ event.body.level }}', " +
		"n: '{{ steps.sum.output.n }}', ok: true, ratio: '{{ event.body.ratio }}', count: 'x{{ steps.sum.output.n }}', extra: 1}}}\n"
	d, err := workflow.DecodeYAML([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if ps := workflow.Validate(d, c); len(ps) > 0 {
		t.Fatal(ps)
	}
	calls := workflow.Calls(d, c)
	if len(calls) != 1 || calls[0].Workflow != "Tell" || calls[0].Path != "steps[1]" || len(calls[0].Inputs) != 8 {
		t.Fatalf("calls = %+v", calls)
	}
	byField := map[string]workflow.CallValue{}
	for _, v := range calls[0].Inputs {
		byField[v.Field] = v
	}
	for field, want := range map[string]workflow.CallValue{
		"title": {Ref: "steps.sum.output.answer", Type: workflow.TypeString},
		"body":  {Type: workflow.TypeString, Data: true},
		"level": {Ref: "event.body.level", Type: workflow.TypeData, Data: true},
		"n":     {Ref: "steps.sum.output.n", Type: workflow.TypeInteger},
		"ok":    {Literal: true},
	} {
		got := byField[field]
		if got.Ref != want.Ref || got.Type != want.Type || got.Data != want.Data || got.Literal != want.Literal {
			t.Errorf("%s = %+v, want %+v", field, got, want)
		}
	}
	fields, fps := workflow.ParseFields(map[string]any{
		"title": map[string]any{"type": "text", "required": true},
		"body":  map[string]any{"type": "longtext"},
		"level": map[string]any{"type": "choice", "enum": []any{"low", "high"}},
		"n":     map[string]any{"type": "number"},
		"ok":    map[string]any{"type": "text"},
		"ratio": map[string]any{"type": "number"},
		"count": map[string]any{"type": "integer"},
		"must":  map[string]any{"type": "text", "required": true},
		"fine":  map[string]any{"type": "text", "required": true, "default": "x"},
	}, "fields")
	if len(fps) > 0 {
		t.Fatal(fps)
	}
	ps := workflow.CheckCall(calls[0], fields)
	want := map[string]string{
		"steps[1].with.inputs.level": "data from outside",
		"steps[1].with.inputs.ok":    "must be text",
		"steps[1].with.inputs.count": "only text",
		"steps[1].with.inputs.extra": `no field "extra"`,
		"steps[1].with.inputs":       "needs must",
	}
	for path, msg := range want {
		if !slices.ContainsFunc(ps, func(p workflow.Problem) bool { return p.Path == path && strings.Contains(p.Message, msg) }) {
			t.Errorf("no problem at %s saying %q in %v", path, msg, ps)
		}
	}
	if len(ps) != len(want) {
		t.Errorf("%d problems, want %d: %v", len(ps), len(want), ps)
	}
	// A number output fills a number field, data a number field; an integer
	// output never fills a text field.
	text, _ := workflow.ParseFields(map[string]any{"n": map[string]any{"type": "text"}}, "fields")
	ps = workflow.CheckCall(workflow.Call{Path: "steps[0]", Workflow: "T", Inputs: []workflow.CallValue{
		{Field: "n", Path: "steps[0].with.inputs.n", Ref: "steps.a.n", Type: workflow.TypeInteger}}}, text)
	if len(ps) != 1 || !strings.Contains(ps[0].Message, "expects text") {
		t.Errorf("integer into text: %v", ps)
	}
	if ps := workflow.CheckCall(workflow.Call{Workflow: "T", Inputs: []workflow.CallValue{{Field: "x", Path: "p", Literal: true, Value: "y"}}}, nil); len(ps) != 1 ||
		!strings.Contains(ps[0].Message, "has no fields") {
		t.Errorf("no form fields: %v", ps)
	}
}
