package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// A step the settings switched off shows as skipped with a sentence that
// says so, apart from a step whose condition on the run's data did not hold.
func TestSwitchedOffStepShowsSkipped(t *testing.T) {
	h := newHarness(t)
	h.save(template(t, "triage"))
	h.results["triage"] = func(int) string {
		return `{"outputs":{"result":{},"type":"feature","confidence":0.9,"labels":[],"comment":"Triage.","post_comment":true}}`
	}
	is := h.issue("alice", "Idea", "Add a thing.")
	h.handle(issueEvent(forge.EventIssueOpened, is))
	h.settle()
	r := h.wantRun(h.only().ID, StateDone, StateDone)
	for _, id := range []string{"issue_type", "labels", "assign", "comment_refused"} {
		if s := h.wantStep(r.ID, id, StateSkipped, ""); s.Error != SkipSwitchedOff {
			t.Errorf("%s: %q, want %q", id, s.Error, SkipSwitchedOff)
		}
	}
	if s := h.wantStep(r.ID, "enrich", StateSkipped, ""); s.Error != SkipCondition {
		t.Errorf("enrich: %q, want %q", s.Error, SkipCondition)
	}
	h.wantStep(r.ID, "comment", StateDone, "")
}

// An automatic trigger whose if is false is not there at all: the event
// stores no run, not even a skipped one; switched on, it starts one.
func TestSwitchedOffTriggerStoresNoRun(t *testing.T) {
	for _, auto := range []bool{false, true} {
		h := newHarness(t)
		d := template(t, "review")
		if err := d.SetSetting("auto_review", auto); err != nil {
			t.Fatal(err)
		}
		h.save(d)
		p := h.pull("alice")
		h.handle(pullEvent(forge.EventPullOpened, p))
		h.settle()
		want := 0
		if auto {
			want = 1
		}
		if got := len(h.runs()); got != want {
			t.Errorf("auto_review %v: %d runs, want %d", auto, got, want)
		}
	}
}

// A run keeps the settings of the version it started with: lowering the
// plan's expiry afterwards does not end a waiting run sooner, while a run
// started after the change uses the new value.
func TestRunKeepsItsVersionSettings(t *testing.T) {
	h := newHarness(t)
	_, r := h.startFix("fix-issue-apply")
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
    uses: agent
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
