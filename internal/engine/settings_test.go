package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// A definition built in code with a
// condition on a setting is refused at the condition's field, like a
// decoded one, and nothing is saved.
func TestSaveRefusesASwitch(t *testing.T) {
	h := newHarness(t)
	d := yamlDef(t, "settings:\n  on: false\n"+noteFlow)
	d.Steps[0].If = &workflow.Condition{Field: "settings.on", Is: &workflow.Value{V: true}}
	if _, err := h.e.Save(t.Context(), SaveRequest{Definition: d}); !hasProblem(err, "steps[0].if.field") || !hasProblem(err, "cannot look at a setting") {
		t.Errorf("save: %v", err)
	}
	if ws, err := h.e.Workflows(t.Context()); err != nil || len(ws) != 0 {
		t.Errorf("%d workflows saved (%v)", len(ws), err)
	}
}

// A run keeps the settings of the version it started with: lowering the
// plan's expiry afterwards does not end a waiting run sooner, while a run
// started after the change uses the new value.
func TestRunKeepsItsVersionSettings(t *testing.T) {
	h := newHarness(t)
	_, r := h.startFix("fix-with-approval")
	h.wantRun(r.ID, StateWaiting, "")
	w, err := h.e.Workflow(t.Context(), r.WorkflowID)
	if err != nil {
		t.Fatal(err)
	}
	d := w.Definition
	if err := d.SetSetting("plan_expiry_days", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := h.e.Save(t.Context(), SaveRequest{ID: w.ID, Definition: d, By: "admin"}); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(2 * 24 * time.Hour)
	h.settle()
	h.wantRun(r.ID, StateWaiting, "")

	other := h.issue("bob", "Other", "Also broken.")
	other = h.forge.UpdateIssue(repoA, other.Number, func(i *forge.Issue) { i.Assignees = []string{"oak-bot[bot]"} })
	h.handle(issueEvent(forge.EventIssueAssigned, other))
	h.settle()
	var second Run
	for _, x := range h.runs() {
		if x.Subject.Number == other.Number {
			second = x
		}
	}
	h.wantRun(second.ID, StateWaiting, "")
	h.clock.Advance(2 * 24 * time.Hour)
	h.settle()
	h.wantRun(second.ID, StateCancelled, "timeout")
	h.wantRun(r.ID, StateWaiting, "")

	h.clock.Advance(11 * 24 * time.Hour)
	h.settle()
	h.wantRun(r.ID, StateCancelled, "timeout")
}

// A setting that names a repository is that repository for the privacy
// check: a run on a public repository whose agent reads the private one
// through a setting is refused like one that names it.
func TestSettingRepositoryObeysPrivacy(t *testing.T) {
	h := newHarness(t)
	h.addDocs()
	h.forge.SetPrivate(repoA, true)
	def := func(target string) *workflow.Definition {
		d := yamlDef(t, `
name: Reads a setting
settings:
  target: fake:oak/docs
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: look
          on: issue
steps:
  - id: look
    uses: agent.run
    with:
      repository: "{{ settings.target }}"
      prompt: Look.
      output:
        summary: string
  - uses: forge.comment
    with:
      body: "{{ steps.look.output.summary }}"
`)
		d.SetRepositories("fake:oak/docs")
		if err := d.SetSetting("target", target); err != nil {
			t.Fatal(err)
		}
		return d
	}
	if _, err := h.e.Save(t.Context(), SaveRequest{Definition: def("fake:oak/docs")}); err != nil {
		t.Errorf("a public setting: %v", err)
	}
	d := def(repoRefA)
	d.Name = "Reads private"
	if _, err := h.e.Save(t.Context(), SaveRequest{Definition: d}); !hasProblem(err, "allow_private_to_public") {
		t.Errorf("public run reading private through a setting: %v", err)
	}
	d.Name = "Unknown"
	if err := d.SetSetting("target", "fake:oak/nowhere"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.e.Save(t.Context(), SaveRequest{Definition: d}); !hasProblem(err, "settings.target") {
		t.Errorf("an unknown repository in a setting is not traced to it: %v", err)
	}
}

// A setting nothing uses is a warning on save, never a refusal.
func TestUnusedSettingWarns(t *testing.T) {
	h := newHarness(t)
	d := yamlDef(t, "settings:\n  spare: x\n"+noteFlow)
	d.SetRepositories(repoRefA)
	s, err := h.e.Save(t.Context(), SaveRequest{Definition: d})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range s.Warnings {
		if strings.HasPrefix(w, "settings.spare:") {
			found = true
		}
	}
	if !found {
		t.Errorf("warnings = %+v", s.Warnings)
	}
}
