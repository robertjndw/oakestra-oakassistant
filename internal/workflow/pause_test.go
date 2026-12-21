package workflow_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

const issueTrigger = "[{repository: {repositories: [github:o/r], events: [{event: issue.opened}]}}]"

func TestDelayAndDashboardAccepted(t *testing.T) {
	c := blocks.MustCatalog()
	for name, src := range map[string]string{
		"delay in a run without an item": itemLessDoc(hookTrigger,
			"  - {id: cool_down, delay: 2h}\n"+
				"  - {uses: notify.send, if: {field: steps.cool_down.outcome, is: elapsed}, with: {integration: chat, text: done}}\n"),
		"delay from a setting": "name: T\nsettings: {hours: 3}\ntriggers: " + hookTrigger + "\nsteps:\n" +
			"  - {id: cool_down, delay: '{{ settings.hours }}h'}\n",
		"delay in a repeat and a branch": itemLessDoc(hookTrigger,
			"  - id: again\n    repeat:\n      max: 3\n      steps:\n        - {id: pause, delay: 1m}\n"+
				"  - id: b\n    branch:\n      cases: [{name: slow, if: {field: event.name, is: webhook.received}, steps: [{id: later, delay: 1d}]}]\n"),
		"dashboard approval without an item": itemLessDoc(hookTrigger,
			"  - {id: draft, uses: agent.run, with: {workspace: none, prompt: 'Draft {{ event.body }}', output: {title: string}}}\n"+
				"  - id: approve\n    wait:\n      message: 'Open {{ steps.draft.output.title }}?'\n      timeout: 2d\n"+
				"      for: {approved: [{event: dashboard.answered}], rejected: [{event: dashboard.answered}]}\n"+
				"  - {uses: notify.send, if: {field: steps.approve.outcome, is: approved}, with: {integration: chat, text: 'By {{ steps.approve.event.by }}: {{ steps.approve.event.note }}'}}\n"),
		"dashboard case beside a command on an item": "name: T\ntriggers: " + issueTrigger + "\nsteps:\n" +
			"  - id: go\n    wait: {timeout: 1d, for: {yes: [{event: dashboard.answered}, {command: approve}], no: [{event: dashboard.answered}]}}\n" +
			"  - {uses: forge.comment, with: {body: 'Answer: {{ steps.go.event.note }}'}}\n",
		"message from a setting": "name: T\nsettings: {ask: 'Ship it'}\ntriggers: " + hookTrigger + "\nsteps:\n" +
			"  - id: approve\n    wait: {message: '{{ settings.ask }}', timeout: 1h, for: {ok: [{event: dashboard.answered}]}}\n",
	} {
		t.Run(name, func(t *testing.T) {
			d := mustDecode(t, src)
			if ps := workflow.Validate(d, c); len(ps) > 0 {
				t.Fatalf("validate: %v", ps)
			}
		})
	}
}

func TestDelayAndDashboardRefused(t *testing.T) {
	c := blocks.MustCatalog()
	approve := "  - id: approve\n    wait: {timeout: 1d, for: {ok: [%s]}}\n"
	for _, tc := range []struct {
		name, src, path, msg string
	}{
		{"delay without an id", itemLessDoc(hookTrigger, "  - {delay: 2h}\n"), "steps[0]", "Give this step an id: wait, delay"},
		{"delay too short", itemLessDoc(hookTrigger, "  - {id: d, delay: 0m}\n"), "steps[0].delay", "not a duration"},
		{"delay too long", itemLessDoc(hookTrigger, "  - {id: d, delay: 366d}\n"), "steps[0].delay", "between 1m and 365d"},
		{"delay not text", itemLessDoc(hookTrigger, "  - {id: d, delay: {for: 2h}}\n"), "steps[0].delay", "delay is a duration"},
		{"delay with uses", itemLessDoc(hookTrigger, "  - {id: d, delay: 2h, uses: notify.send, with: {integration: c, text: x}}\n"), "steps[0]", "exactly one of uses, wait, delay"},
		{"delay in finally", itemLessDoc(hookTrigger, "  - {id: a, delay: 1h}\nfinally:\n  - {id: d, delay: 2h}\n"), "finally[0]", "nothing left to wait for, delay"},
		{"delay in a lane", itemLessDoc(hookTrigger,
			"  - parallel:\n      lanes:\n        - {name: a, steps: [{id: d, delay: 1h}]}\n        - {name: b, steps: [{uses: notify.send, with: {integration: c, text: x}}]}\n"),
			"steps[0].parallel.lanes[0].steps[0]", "cannot pause with a delay"},
		{"delay from a setting that reads the run", "name: T\nsettings: {hours: '{{ event.body }}'}\ntriggers: " + hookTrigger + "\nsteps:\n  - {id: d, delay: '{{ settings.hours }}h'}\n",
			"settings.hours.value", "would read as a template"},
		{"dashboard event as a trigger", itemLessDoc("[{event: dashboard.answered}]", "  - {id: d, delay: 1h}\n"), "triggers[0].event", "only works in a wait's cases"},
		{"dashboard event among repository events", itemLessDoc("[{repository: {repositories: [github:o/r], events: [{event: dashboard.answered}]}}]", "  - {id: d, delay: 1h}\n"),
			"triggers[0].repository.events[0].event", "only works in a wait's cases"},
		{"dashboard event in cancel_on", "name: T\ntriggers: " + issueTrigger + "\ncancel_on: {stop: [{event: dashboard.answered}]}\nsteps:\n  - {id: d, delay: 1h}\n",
			"cancel_on.stop[0].event", "cancel it there"},
		{"dashboard event with of", itemLessDoc(hookTrigger,
			"  - {id: p, uses: forge.open_issue, with: {repository: 'github:o/r', title: t}}\n"+strings.Replace(approve, "%s", "{event: dashboard.answered, of: p}", 1)),
			"steps[1].wait.for.ok[0].of", "leave of out"},
		{"dashboard event with from", itemLessDoc(hookTrigger, strings.Replace(approve, "%s", "{event: dashboard.answered, from: [alice]}", 1)),
			"steps[0].wait.for.ok[0].from", "leave from out"},
		{"message without a dashboard case", "name: T\ntriggers: " + issueTrigger + "\nsteps:\n  - id: w\n    wait: {message: hi, timeout: 1d, for: {ok: [{command: ok}]}}\n",
			"steps[0].wait.message", "this wait has none"},
		{"message too long", itemLessDoc(hookTrigger, "  - id: w\n    wait: {message: '"+strings.Repeat("x", workflow.MaxWaitMessage+1)+"', timeout: 1d, for: {ok: [{event: dashboard.answered}]}}\n"),
			"steps[0].wait.message", "at most 1000 characters"},
		{"message reading a later step", itemLessDoc(hookTrigger,
			"  - id: w\n    wait: {message: '{{ steps.later.output.x }}', timeout: 1d, for: {ok: [{event: dashboard.answered}]}}\n"+
				"  - {id: later, uses: agent.run, with: {workspace: none, prompt: x, output: {x: string}}}\n"),
			"steps[0].wait.message", "comes later"},
		{"other wait cases still need of without an item", itemLessDoc(hookTrigger,
			"  - id: w\n    wait: {timeout: 1d, for: {ok: [{event: dashboard.answered}], go: [{command: go}]}}\n"),
			"steps[0].wait.for.go[0]", "add of"},
		{"note is not a login", "name: T\ntriggers: " + issueTrigger + "\nsteps:\n" + strings.Replace(approve, "%s", "{event: dashboard.answered}", 1) +
			"  - {uses: forge.assign, with: {assignees: ['{{ steps.approve.event.note }}']}}\n",
			"steps[1].with.assignees[0]", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := workflow.DecodeYAML([]byte(tc.src))
			var ps workflow.Problems
			if err != nil {
				var ok bool
				if ps, ok = errors.AsType[workflow.Problems](err); !ok {
					t.Fatalf("decode: %v", err)
				}
			} else {
				ps = workflow.Validate(d, c)
			}
			for _, p := range ps {
				if p.Path == tc.path && strings.Contains(p.Message, tc.msg) {
					return
				}
			}
			t.Fatalf("no problem at %s containing %q in %v", tc.path, tc.msg, ps)
		})
	}
}

func TestDelayRoundTrip(t *testing.T) {
	c := blocks.MustCatalog()
	src := "name: T\nsettings: {hours: 3}\ntriggers: " + hookTrigger + "\nsteps:\n" +
		"  - {id: a, delay: 48h}\n  - {id: b, delay: '{{ settings.hours }}h'}\n" +
		"  - id: w\n    wait: {message: 'Go?', timeout: 1d, for: {ok: [{event: dashboard.answered}]}}\n"
	d := mustDecode(t, src)
	raw, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"delay":"2d"`, `"delay":"{{ settings.hours }}h"`, `"message":"Go?"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("canonical JSON lacks %s: %s", want, raw)
		}
	}
	again, err := workflow.DecodeJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if raw2, _ := again.Encode(); string(raw2) != string(raw) {
		t.Errorf("JSON round trip changed it:\n%s\n%s", raw, raw2)
	}
	y, err := d.EncodeYAML()
	if err != nil {
		t.Fatal(err)
	}
	fromYAML := mustDecode(t, string(y))
	if raw3, _ := fromYAML.Encode(); string(raw3) != string(raw) {
		t.Errorf("YAML round trip changed it:\n%s\n%s", raw, raw3)
	}
	x, err := workflow.Expand(d, c)
	if err != nil {
		t.Fatal(err)
	}
	if got := time.Duration(x.Steps[1].Delay.Duration); got != 3*time.Hour || x.Steps[1].Delay.Template != "" {
		t.Errorf("expanded delay %v %q", got, x.Steps[1].Delay.Template)
	}
	if got := d.Steps[2].Wait.DashboardCases(); len(got) != 1 || got[0] != "ok" {
		t.Errorf("dashboard cases %v", got)
	}
}
