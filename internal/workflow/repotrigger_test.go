package workflow_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

const commentStep = "steps:\n  - {uses: forge.comment, with: {body: x}}\n"

func rtDoc(triggers string) string {
	return "name: T\ntriggers:\n" + triggers + commentStep
}

func TestRepositoryTriggerProblems(t *testing.T) {
	c := blocks.MustCatalog()
	for _, tc := range []struct {
		name, triggers, path, msg string
	}{
		{"no events", "  - {repository: {repositories: [github:o/r], events: []}}\n", "triggers[0].repository.events", "at least one event"},
		{"bad ref", "  - {repository: {repositories: [github:o/r, nope], events: [{event: issue.opened}]}}\n",
			"triggers[0].repository.repositories[1]", "not a repository"},
		{"duplicate ref", "  - {repository: {repositories: [github:o/r, github:O/R], events: [{event: issue.opened}]}}\n",
			"triggers[0].repository.repositories[1]", "listed twice"},
		{"item-less event among repository events", "  - {repository: {repositories: [github:o/r], events: [{event: issue.opened}, {event: webhook.received}]}}\n",
			"triggers[0].repository.events[1].event", "a trigger of its own"},
		{"id on a repository event", "  - {repository: {repositories: [github:o/r], events: [{id: a, event: issue.opened}]}}\n",
			"triggers[0].repository.events[0].id", "not a key"},
		{"command outside a repository trigger", "  - {repository: {repositories: [github:o/r], events: [{event: issue.opened}]}}\n  - {command: go}\n",
			"triggers[1]", "belongs among the events of a repository trigger"},
		{"item event outside a repository trigger", "  - {repository: {repositories: [github:o/r], events: [{event: issue.opened}]}}\n  - {event: pull.opened}\n",
			"triggers[1]", "belongs among the events of a repository trigger"},
		{"second trigger's bad ref has its own index", "  - {repository: {repositories: [github:o/r], events: [{event: issue.opened}]}}\n  - {repository: {repositories: [x], events: [{command: go}]}}\n",
			"triggers[1].repository.repositories[0]", "not a repository"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantProblem(t, problemsWith(t, c, rtDoc(tc.triggers)), tc.path, tc.msg)
		})
	}
}

func TestRepositoryTriggerAccepted(t *testing.T) {
	c := blocks.MustCatalog()
	for name, triggers := range map[string]string{
		"no repositories": "  - {repository: {repositories: [], events: [{event: issue.opened}]}}\n",
		"two repository triggers": "  - {repository: {repositories: [github:o/r], events: [{event: issue.opened}]}}\n" +
			"  - {repository: {repositories: [github:o/s], events: [{command: go, on: issue}]}}\n",
	} {
		t.Run(name, func(t *testing.T) {
			d := mustDecode(t, rtDoc(triggers))
			if ps := workflow.Validate(d, c); len(ps) > 0 {
				t.Fatalf("validate: %v", ps)
			}
			workflow.AssertRoundTrip(t, d)
		})
	}
}

func TestListenersAndListenedRepositories(t *testing.T) {
	d := mustDecode(t, rtDoc(`  - repository:
      repositories: [github:o/r, github:o/s]
      events: [{event: issue.opened}, {command: go, on: issue}]
  - repository:
      repositories: [github:O/R, github:o/t]
      events: [{event: pull.opened}]
`))
	var got []string
	for _, l := range d.Listeners() {
		got = append(got, l.Path+"@"+string(rune('0'+l.Trigger))+":"+strings.Join(l.Repositories, ","))
	}
	want := []string{
		"triggers[0].repository.events[0]@0:github:o/r,github:o/s",
		"triggers[0].repository.events[1]@0:github:o/r,github:o/s",
		"triggers[1].repository.events[0]@1:github:O/R,github:o/t",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("listeners = %v, want %v", got, want)
	}
	if got := d.ListenedRepositories(); !reflect.DeepEqual(got, []string{"github:o/r", "github:o/s", "github:o/t"}) {
		t.Errorf("listened = %v", got)
	}
	if !d.ListensTo("pull.opened") || d.ListensTo("issue.closed") {
		t.Error("ListensTo is wrong")
	}
}

// TestSwitchesAreProblems: an if on a trigger or a matcher, and a condition
// on a setting itself, are problems at their paths that say to delete the step or the event instead; a
// setting compared with a field stays fine.
func TestSwitchesAreProblems(t *testing.T) {
	const head = "name: S\nsettings:\n  on: false\n  label: bug\n"
	const trig = "triggers:\n  - repository:\n      repositories: [github:o/r]\n      events: [{event: issue.opened}]\n"
	for _, tc := range []struct {
		name, src, path, msg string
	}{
		{"if on a repository trigger", head + trig + "    if: {field: settings.on, is: true}\n" + commentStep,
			"triggers[0].if", "Delete the event or the matcher instead"},
		{"if on an event", head + "triggers:\n  - repository:\n      repositories: [github:o/r]\n      events:\n        - {event: issue.opened, if: {field: settings.on, is: true}}\n" + commentStep,
			"triggers[0].repository.events[0].if", "cannot have an if"},
		{"if on an event trigger", head + "triggers:\n  - {event: manual.started, if: {field: settings.on, is: true}}\n" +
			"steps:\n  - {uses: agent.run, with: {prompt: x, workspace: none}}\n", "triggers[0].if", "cannot have an if"},
		{"if on a cancel case", head + trig + "cancel_on:\n  stopped:\n    - {command: stop, if: {field: settings.on, is: true}}\n" + commentStep,
			"cancel_on.stopped[0].if", "cannot have an if"},
		{"if on a wait case", head + trig + "steps:\n  - id: w\n    wait:\n      for:\n        ok:\n          - {command: go, if: {field: settings.on, is: true}}\n      timeout: 1d\n",
			"steps[0].wait.for.ok[0].if", "cannot have an if"},
		{"step on a setting", head + trig + "steps:\n  - {uses: forge.comment, if: {field: settings.on, is: true}, with: {body: x}}\n",
			"steps[0].if.field", "Delete the step or the event instead"},
		{"nested in all", head + trig + "steps:\n  - uses: forge.comment\n    if: {all: [{field: item.state, is: open}, {not: {field: settings.on, is: true}}]}\n    with: {body: x}\n",
			"steps[0].if.all[1].not.field", "cannot look at a setting"},
		{"workflow condition", head + trig + "if: {field: settings, exists: true}\n" + commentStep, "if.field", "cannot look at a setting"},
		{"repeat until", head + trig + "steps:\n  - id: r\n    repeat:\n      max: 2\n      until: {field: settings.on, is: true}\n      steps:\n        - {uses: forge.comment, with: {body: x}}\n",
			"steps[0].repeat.until.field", "cannot look at a setting"},
		{"branch case", head + trig + "steps:\n  - id: b\n    branch:\n      cases:\n        - {name: a, if: {field: settings.on, is: true}, steps: [{uses: forge.comment, with: {body: x}}]}\n",
			"steps[0].branch.cases[0].if.field", "cannot look at a setting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantProblem(t, settingProblems(t, tc.src), tc.path, tc.msg)
		})
	}
	// A condition built in code is refused by the expansion just the same.
	d := mustDecode(t, head+trig+commentStep)
	d.Steps[0].If = &workflow.Condition{Field: "settings.on", Is: &workflow.Value{V: true}}
	if _, err := workflow.Expand(d, blocks.MustCatalog()); err == nil || !strings.Contains(err.Error(), "cannot look at a setting") {
		t.Errorf("expand: %v", err)
	}
	// A setting is still a value a field is compared with.
	ok := head + trig + "if: {field: item.labels, contains: \"{{ settings.label }}\"}\n" + commentStep
	if ps := settingProblems(t, ok); len(ps) > 0 {
		t.Errorf("a setting as a value: %v", ps)
	}
}

func TestSetAndRemoveRepository(t *testing.T) {
	d := mustDecode(t, rtDoc("  - {repository: {repositories: [], events: [{event: issue.opened}]}}\n"))
	if !d.SetRepositories("github:o/a", "github:o/b") {
		t.Fatal("no repository trigger found")
	}
	if got := d.ListenedRepositories(); !reflect.DeepEqual(got, []string{"github:o/a", "github:o/b"}) {
		t.Errorf("after set = %v", got)
	}
	if d.RemoveRepository("github:o/c") {
		t.Error("removing an unlisted repository reported a change")
	}
	if !d.RemoveRepository("GITHUB:O/A") {
		t.Error("removal ignoring case reported no change")
	}
	if got := d.ListenedRepositories(); !reflect.DeepEqual(got, []string{"github:o/b"}) {
		t.Errorf("after remove = %v", got)
	}
	hook := mustDecode(t, "name: T\ntriggers: [{id: h, event: webhook.received}]\nsteps:\n  - {uses: agent.run, with: {workspace: none, prompt: x}}\n")
	if hook.SetRepositories("github:o/a") {
		t.Error("SetRepositories on a workflow without a repository trigger reported success")
	}
}
