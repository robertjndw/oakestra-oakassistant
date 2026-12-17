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

func TestRepositoryTriggerSwitchedOff(t *testing.T) {
	const src = `name: S
settings:
  on: false
triggers:
  - repository:
      repositories: [github:o/r]
      events: [{event: issue.opened}]
    if: {field: settings.on, is: true}
  - repository:
      repositories: [github:o/s]
      events: [{command: go, on: issue}]
` + commentStep
	d := mustDecode(t, src)
	c := blocks.MustCatalog()
	if ps := workflow.Validate(d, c); len(ps) > 0 {
		t.Fatalf("validate: %v", ps)
	}
	x, err := workflow.Expand(d, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(x.Triggers) != 2 || !x.Triggers[0].Off || x.Triggers[1].Off {
		t.Fatalf("triggers after expand: %+v", x.Triggers)
	}
	ls := x.Listeners()
	if len(ls) != 1 || ls[0].Trigger != 1 || ls[0].Path != "triggers[1].repository.events[0]" {
		t.Errorf("listeners keep the index of what is left: %+v", ls)
	}
	if got := x.ListenedRepositories(); !reflect.DeepEqual(got, []string{"github:o/s"}) {
		t.Errorf("listened = %v", got)
	}

	// Every trigger off leaves nothing that starts the workflow.
	all := strings.Replace(src, "  - repository:\n      repositories: [github:o/s]\n      events: [{command: go, on: issue}]\n",
		"  - repository:\n      repositories: [github:o/s]\n      events: [{command: go, on: issue}]\n    if: {field: settings.on, is: true}\n", 1)
	ps := settingProblems(t, all)
	wantProblem(t, ps, "triggers", "switch every trigger off")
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
	hook := mustDecode(t, "name: T\ntriggers: [{id: h, event: webhook.received}]\nsteps:\n  - {uses: agent, with: {workspace: none, prompt: x}}\n")
	if hook.SetRepositories("github:o/a") {
		t.Error("SetRepositories on a workflow without a repository trigger reported success")
	}
}
