package workflow_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// withEvents is the full catalog plus an item-less event that declares
// inputs of the kinds the shipped ones do not.
func withEvents() *workflow.Catalog {
	c := blocks.MustCatalog()
	c.Events = append(c.Events, workflow.EventType{Name: "test.timer", Title: "Timer", Category: "Test", Icon: "timer",
		Description: "A test event with inputs.", Source: workflow.SourceSchedule,
		Inputs: []workflow.Input{
			{Name: "cron", Type: workflow.TypeString, Literal: true, Required: true, MaxLength: 20, Description: "When."},
			{Name: "note", Type: workflow.TypeString, Default: "", MaxLength: 10, Description: "A note."},
		}})
	return c
}

// triggerDoc is a workflow with one repository trigger (carrying id when it
// is not empty) holding the given events.
func triggerDoc(id, events string) string {
	if id != "" {
		id = "id: " + id + ", "
	}
	return "name: T\ntriggers: [{" + id + "repository: {repositories: [github:o/r], events: " + events + "}}]\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n"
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

// hookDoc is an item-less workflow with the given triggers.
func hookDoc(triggers string) string {
	return "name: T\ntriggers: " + triggers + "\nsteps:\n  - {uses: agent.run, with: {workspace: none, prompt: x}}\n"
}

func TestTriggerIDAndWith(t *testing.T) {
	c := withEvents()
	const steps = "\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n"
	for _, tc := range []struct {
		name, src, path, msg string
	}{
		{"bad id", triggerDoc("Alert-1", "[{event: issue.opened}]"), "triggers[0].id", "not an id"},
		{"duplicate id", "name: T\ntriggers:\n  - {id: a, repository: {repositories: [github:o/r], events: [{event: issue.opened}]}}\n" +
			"  - {id: a, repository: {repositories: [github:o/s], events: [{command: go}]}}" + steps, "triggers[1].id", "used by triggers[0] already"},
		{"bad id on an event trigger", hookDoc("[{id: Alert-1, event: webhook.received}]"), "triggers[0].id", "not an id"},
		{"duplicate id across kinds", hookDoc("[{id: a, event: webhook.received}, {id: a, event: test.timer, with: {cron: x}}]"), "triggers[1].id", "used by triggers[0] already"},
		{"id on a repository event", triggerDoc("", "[{id: a, event: issue.opened}]"), "triggers[0].repository.events[0].id", "not a key"},
		{"with on a repository event", triggerDoc("", "[{event: issue.opened, with: {x: 1}}]"), "triggers[0].repository.events[0].with", "not a key"},
		{"with on an event without inputs", hookDoc("[{id: a, event: webhook.received, with: {x: 1}}]"), "triggers[0].with", "takes no inputs"},
		{"with that is no mapping", hookDoc("[{event: test.timer, with: [1]}]"), "triggers[0].with", "with must map input names"},
		{"missing input", hookDoc("[{event: test.timer}]"), "triggers[0].with", "test.timer needs the input cron"},
		{"unknown input", hookDoc("[{event: test.timer, with: {cron: x, cronn: y}}]"), "triggers[0].with.cronn", `"cronn" is not an input of test.timer`},
		{"templated literal", hookDoc("[{event: test.timer, with: {cron: '{{ item.title }}'}}]"), "triggers[0].with.cron", "must be written out"},
		{"too long", hookDoc("[{event: test.timer, with: {cron: x, note: abcdefghijklmnop}}]"), "triggers[0].with.note", "at most 10"},
		{"no steps in a trigger", hookDoc("[{event: test.timer, with: {cron: x, note: '{{ steps.a.url }}'}}]"), "triggers[0].with.note", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantProblem(t, problemsWith(t, c, tc.src), tc.path, tc.msg)
		})
	}
	for _, src := range []string{
		triggerDoc("", "[{event: issue.opened}]") + "cancel_on: {x: [{id: a, event: issue.closed}]}\n",
		triggerDoc("", "[{event: issue.opened}]") + "cancel_on: {x: [{event: test.timer, with: {cron: x}}]}\n",
	} {
		if _, err := workflow.DecodeYAML([]byte(src)); err == nil {
			t.Errorf("id or with outside a trigger was decoded:\n%s", src)
		}
	}
	// Definitions built in code meet the same rule.
	d := mustDecode(t, triggerDoc("", "[{event: issue.opened}]"))
	d.CancelOn = workflow.Cases{"x": {{ID: "a", Event: "issue.closed", With: map[string]any{"cron": "x"}}}}
	ps := workflow.Validate(d, c)
	wantProblem(t, ps, "cancel_on.x[0].id", "id only names triggers")
	wantProblem(t, ps, "cancel_on.x[0].with", "with only goes with triggers")
}

func TestTriggerIDAndWithAccepted(t *testing.T) {
	c := withEvents()
	src := "name: T\nsettings:\n  when: '0 6 * * 1'\n" +
		"triggers:\n  - {id: weekly, event: test.timer, with: {cron: '{{ settings.when }}'}}\n  - {id: hook, event: webhook.received}\n" +
		"steps:\n  - {uses: agent.run, with: {workspace: none, prompt: x}}\n"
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
