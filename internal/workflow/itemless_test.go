package workflow_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

func itemLessDoc(triggers, steps string) string {
	return "name: T\ntriggers: " + triggers + "\nsteps:\n" + steps
}

const hookTrigger = "[{id: alerts, event: webhook.received}]"

func TestItemLessAccepted(t *testing.T) {
	c := blocks.MustCatalog()
	for name, src := range map[string]string{
		"decide about the event": itemLessDoc(hookTrigger, "  - {id: d, uses: decide.ask, with: {question: 'Is it urgent?', about: '{{ event.body }}'}}\n"),
		"webhook to agent without workspace": itemLessDoc(hookTrigger,
			"  - {id: a, uses: agent.run, with: {workspace: none, prompt: 'Summarize {{ event.body }} from {{ event.delivery }}', output: {summary: string}}}\n"),
		"labels off without a workspace": itemLessDoc(hookTrigger, "  - {uses: agent.run, with: {workspace: none, repository_labels: false, prompt: x}}\n"),
		"labels of a named repository":   itemLessDoc(hookTrigger, "  - {uses: agent.run, with: {repository: 'github:o/r', repository_labels: true, prompt: x}}\n"),
		"schedule to agent in a named repository": itemLessDoc("[{event: schedule.due, with: {cron: '0 6 * * 1', timezone: Europe/Berlin}}]",
			"  - {id: a, uses: agent.run, with: {repository: 'github:o/r', tools: edit, prompt: 'Tidy up, due {{ event.scheduled_at }}'}}\n"+
				"  - {uses: forge.open_pull, with: {repository: 'github:o/r', changes: '{{ steps.a.changes }}', title: Tidy}}\n"),
		"manual form": itemLessDoc("[{event: manual.started, with: {fields: {topic: {type: text, required: true}, n: {type: integer, default: 3}}}}]",
			"  - {uses: agent.run, with: {workspace: none, prompt: 'Write {{ event.inputs.n }} lines on {{ event.inputs.topic }} for {{ event.by }}'}}\n"),
		"webhook data into a comment body": itemLessDoc(hookTrigger,
			"  - {id: a, uses: agent.run, with: {repository: 'github:o/r', tools: edit, prompt: 'Fix {{ event.body }}'}}\n"+
				"  - {id: p, uses: forge.open_pull, with: {repository: 'github:o/r', changes: '{{ steps.a.changes }}', title: Fix}}\n"+
				"  - {uses: forge.comment, with: {on: '{{ steps.p.pull }}', body: 'Called with {{ event.body }}'}}\n"),
	} {
		t.Run(name, func(t *testing.T) {
			d := mustDecode(t, src)
			if d.IfRunning != workflow.IfRunningAllow || d.OncePer != workflow.OncePerEvent {
				t.Errorf("defaults: if_running %q, once_per %q", d.IfRunning, d.OncePer)
			}
			if !workflow.IsItemLess(d, c) {
				t.Error("not item-less")
			}
			if ps := workflow.Validate(d, c); len(ps) > 0 {
				t.Fatalf("validate: %v", ps)
			}
		})
	}
}

func TestItemLessRefused(t *testing.T) {
	c := blocks.MustCatalog()
	agentNone := "  - {uses: agent.run, with: {workspace: none, prompt: x}}\n"
	for _, tc := range []struct {
		name, src, path, msg string
	}{
		{"mixed triggers", itemLessDoc("[{repository: {repositories: [github:o/r], events: [{event: issue.opened}]}}, {event: schedule.due, with: {cron: '0 6 * * *'}}]", agentNone),
			"triggers", "Split this workflow in two"},
		{"item-less event among repository events", itemLessDoc("[{repository: {repositories: [github:o/r], events: [{event: webhook.received}]}}]", agentNone),
			"triggers[0].repository.events[0].event", "a trigger of its own"},
		{"command outside a repository trigger", itemLessDoc("[{repository: {repositories: [github:o/r], events: [{event: issue.opened}]}}, {command: go}, {event: pull.opened}]", agentNone), "triggers[1]", "belongs among the events of a repository trigger"},
		{"item event outside a repository trigger", itemLessDoc("[{repository: {repositories: [github:o/r], events: [{event: issue.opened}]}}, {event: pull.opened}]", agentNone),
			"triggers[1]", "belongs among the events of a repository trigger"},
		{"cancel_on", "name: T\ntriggers: " + hookTrigger + "\ncancel_on: {x: [{event: issue.closed}]}\nsteps:\n" + agentNone,
			"cancel_on", "runs of this workflow have none"},
		{"once_per item", itemLessDoc("[{id: alerts, event: webhook.received, once_per: item}]", agentNone),
			"triggers[0].once_per", "needs an item"},
		{"webhook without id", itemLessDoc("[{event: webhook.received}]", agentNone), "triggers[0].id", "needs an id"},
		{"step needs the item", itemLessDoc(hookTrigger, "  - {uses: triage.run}\n"), "steps[0].uses", "have none"},
		{"step needs a repository", itemLessDoc(hookTrigger, "  - {uses: agent.run, with: {prompt: x}}\n"), "steps[0].with", "workspace: none"},
		{"item is gone", itemLessDoc(hookTrigger, "  - {uses: agent.run, with: {workspace: none, prompt: '{{ item.title }}'}}\n"),
			"steps[0].with.prompt", "have no item"},
		{"data as a label", itemLessDoc(hookTrigger,
			"  - {uses: forge.add_labels, with: {repository: 'github:o/r', number: 1, labels: ['{{ event.body }}']}}\n"),
			"steps[0].with.labels[0]", "data from outside"},
		{"data as a login", itemLessDoc(hookTrigger,
			"  - {uses: forge.assign, with: {repository: 'github:o/r', number: 1, assignees: ['{{ event.body }}']}}\n"),
			"steps[0].with.assignees[0]", ""},
		{"data as a repository", itemLessDoc(hookTrigger,
			"  - {uses: agent.run, with: {repository: '{{ event.body }}', prompt: x}}\n"), "steps[0].with.repository", ""},
		{"tools without a workspace", itemLessDoc(hookTrigger, "  - {uses: agent.run, with: {workspace: none, tools: edit, prompt: x}}\n"),
			"steps[0].with.tools", "no tools but finish"},
		{"labels without a repository", itemLessDoc(hookTrigger, "  - {uses: agent.run, with: {workspace: none, repository_labels: true, prompt: x}}\n"),
			"steps[0].with.repository_labels", "no repository to read labels from"},
		{"wait without of", itemLessDoc(hookTrigger, "  - {wait: {for: {x: [{event: issue.closed}]}}}\n"),
			"steps[0].wait.for.x[0]", "add of"},
		{"bad form", itemLessDoc("[{event: manual.started, with: {fields: {n: {type: color}}}}]", agentNone),
			"triggers[0].with.fields.n.type", "type is one of"},
		{"unknown form field", itemLessDoc("[{event: manual.started, with: {fields: {n: {type: text}}}}]",
			"  - {uses: agent.run, with: {workspace: none, prompt: '{{ event.inputs.m }}'}}\n"), "steps[0].with.prompt", ""},
		{"decide context", itemLessDoc(hookTrigger, "  - {uses: decide.ask, with: {question: 'Is it ok?', context: [item]}}\n"),
			"steps[0].with.context", "no context to fetch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantProblem(t, problemsWith(t, c, tc.src), tc.path, tc.msg)
		})
	}
}

func TestDataMismatchAtRunTime(t *testing.T) {
	st := workflow.StepType{ID: "x", Inputs: []workflow.Input{
		{Name: "title", Type: workflow.TypeString, Required: true},
		{Name: "count", Type: workflow.TypeInteger},
		{Name: "draft", Type: workflow.TypeBoolean},
	}}
	data := map[string]any{"event": map[string]any{"body": map[string]any{"obj": map[string]any{"a": 1}, "n": int64(3), "f": 2.5, "s": "yes", "b": true}}}
	for _, tc := range []struct {
		name  string
		with  map[string]any
		input string
	}{
		{"object as text", map[string]any{"title": "{{ event.body.obj }}"}, "title"},
		{"text as a number", map[string]any{"title": "t", "count": "{{ event.body.s }}"}, "count"},
		{"fraction as an integer", map[string]any{"title": "t", "count": "{{ event.body.f }}"}, "count"},
		{"text as a boolean", map[string]any{"title": "t", "draft": "{{ event.body.s }}"}, "draft"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := workflow.ResolveInputs(st, tc.with, data)
			me, ok := errors.AsType[*workflow.MismatchError](err)
			if !ok || me.Input != tc.input || !strings.Contains(me.Error(), "The input "+tc.input+" needs") {
				t.Fatalf("err = %v", err)
			}
		})
	}
	got, err := workflow.ResolveInputs(st, map[string]any{"title": "{{ event.body.n }}", "count": "{{ event.body.n }}", "draft": "{{ event.body.b }}"}, data)
	if err != nil || got["title"] != "3" || got["count"] != int64(3) || got["draft"] != true {
		t.Fatalf("resolved = %v, %v", got, err)
	}
}
