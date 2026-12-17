package workflow_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// withEvents is the full catalog plus an event that declares inputs, as
// the triggers of later phases will; none of the shipped events has any.
func withEvents() *workflow.Catalog {
	c := blocks.MustCatalog()
	c.Events = append(c.Events, workflow.EventType{Name: "test.timer", Title: "Timer", Category: "Test", Icon: "timer",
		Description: "A test event with inputs.", Source: workflow.SourceRepository, Item: "any",
		Inputs: []workflow.Input{
			{Name: "cron", Type: workflow.TypeString, Literal: true, Required: true, MaxLength: 20, Description: "When."},
			{Name: "note", Type: workflow.TypeString, Default: "", MaxLength: 10, Description: "A note."},
		}})
	return c
}

func triggerDoc(triggers string) string {
	return "name: T\nrepositories: [github:o/r]\ntriggers: " + triggers + "\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n"
}

func problemsWith(t *testing.T, c *workflow.Catalog, src string) workflow.Problems {
	t.Helper()
	d, err := workflow.DecodeYAML([]byte(src))
	if err != nil {
		ps, ok := errors.AsType[workflow.Problems](err)
		if !ok {
			t.Fatal(err)
		}
		return ps
	}
	return workflow.Validate(d, c)
}

func TestTriggerIDAndWith(t *testing.T) {
	c := withEvents()
	for _, tc := range []struct {
		name, triggers, path, msg string
	}{
		{"bad id", "[{id: Alert-1, event: issue.opened}]", "triggers[0].id", "not an id"},
		{"duplicate id", "[{id: a, event: issue.opened}, {id: a, command: go}]", "triggers[1].id", "used by triggers[0] already"},
		{"with on an event without inputs", "[{event: issue.opened, with: {x: 1}}]", "triggers[0].with", "issue.opened takes no inputs"},
		{"with on a command", "[{command: go, with: {x: 1}}]", "triggers[0].with", "A command takes no inputs"},
		{"with that is no mapping", "[{event: test.timer, with: [1]}]", "triggers[0].with", "with must map input names"},
		{"missing input", "[{event: test.timer}]", "triggers[0].with", "test.timer needs the input cron"},
		{"unknown input", "[{event: test.timer, with: {cron: x, cronn: y}}]", "triggers[0].with.cronn", `"cronn" is not an input of test.timer`},
		{"templated literal", "[{event: test.timer, with: {cron: '{{ item.title }}'}}]", "triggers[0].with.cron", "must be written out"},
		{"too long", "[{event: test.timer, with: {cron: x, note: abcdefghijklmnop}}]", "triggers[0].with.note", "at most 10"},
		{"no steps in a trigger", "[{event: test.timer, with: {cron: x, note: '{{ steps.a.url }}'}}]", "triggers[0].with.note", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantProblem(t, problemsWith(t, c, triggerDoc(tc.triggers)), tc.path, tc.msg)
		})
	}
	for _, src := range []string{
		"name: T\nrepositories: [github:o/r]\ntriggers: [{event: issue.opened}]\ncancel_on: {x: [{id: a, event: issue.closed}]}\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n",
		"name: T\nrepositories: [github:o/r]\ntriggers: [{event: issue.opened}]\ncancel_on: {x: [{event: test.timer, with: {cron: x}}]}\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n",
	} {
		if _, err := workflow.DecodeYAML([]byte(src)); err == nil {
			t.Errorf("id or with outside a trigger was decoded:\n%s", src)
		}
	}
	// Definitions built in code meet the same rule.
	d := mustDecode(t, triggerDoc("[{event: issue.opened}]"))
	d.CancelOn = workflow.Cases{"x": {{ID: "a", Event: "issue.closed", With: map[string]any{"cron": "x"}}}}
	ps := workflow.Validate(d, c)
	wantProblem(t, ps, "cancel_on.x[0].id", "id only names triggers")
	wantProblem(t, ps, "cancel_on.x[0].with", "with only goes with triggers")
}

func TestTriggerIDAndWithAccepted(t *testing.T) {
	c := withEvents()
	src := "name: T\nsettings:\n  when: '0 6 * * 1'\nrepositories: [github:o/r]\n" +
		"triggers:\n  - {id: weekly, event: test.timer, with: {cron: '{{ settings.when }}'}}\n  - {id: go, command: go}\n" +
		"steps:\n  - {uses: forge.comment, with: {body: x}}\n"
	d := mustDecode(t, src)
	if ps := workflow.Validate(d, c); len(ps) > 0 {
		t.Fatalf("validate: %v", ps)
	}
	if d.Triggers[0].ID != "weekly" || d.Triggers[0].With["cron"] != "{{ settings.when }}" {
		t.Errorf("decoded trigger = %+v", d.Triggers[0])
	}
	x, err := workflow.Expand(d, c)
	if err != nil {
		t.Fatal(err)
	}
	if x.Triggers[0].With["cron"] != "0 6 * * 1" {
		t.Errorf("expanded with = %v", x.Triggers[0].With)
	}
	if d.Triggers[0].With["cron"] != "{{ settings.when }}" {
		t.Error("Expand changed the definition it was given")
	}
	j, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(j), `{"id":"weekly","event":"test.timer","with":{"cron":"{{ settings.when }}"}}`) {
		t.Errorf("canonical JSON = %s", j)
	}
	workflow.AssertRoundTrip(t, d)
}
