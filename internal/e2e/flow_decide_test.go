package e2e

import (
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// decideYesNoFlow asks one question about every opened pull request and
// comments only when the answer is yes.
const decideYesNoFlow = `
name: Decide then comment
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - event: pull.opened
steps:
  - id: check
    uses: decide.ask
    with:
      question: Does this pull request need a docs update?
      context: [item]
  - id: note
    uses: forge.comment
    if: {field: steps.check.yes, is: true}
    with:
      body: "Docs needed, said {{ steps.check.model }}"
`

// decideChoiceFlow picks one of two answers and comments only on docs.
const decideChoiceFlow = `
name: Decide a choice
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - event: pull.opened
steps:
  - id: check
    uses: decide.ask
    with:
      question: Which kind of follow-up does this pull request need?
      kind: choice
      choices: [docs, none]
      context: [item]
  - id: note
    uses: forge.comment
    if: {field: steps.check.choice, is: docs}
    with:
      body: "Follow-up: {{ steps.check.choice }}"
`

func choiceAnswer(choice string, p float64) func(agenttest.DecideRequest) agenttest.DecideTurn {
	return func(req agenttest.DecideRequest) agenttest.DecideTurn {
		answers := map[string]any{}
		for _, q := range req.Questions {
			answers[q.ID] = map[string]any{"choice": choice, "probabilities": map[string]any{choice: p}}
		}
		return agenttest.DecideTurn{Answers: answers}
	}
}

// TestDecideAskYesNo runs decide.ask as a step: a yes lets the step that
// reads steps.check.yes comment, a no skips it and writes nothing. The
// decision model's answer, its name and its source are on the step's row.
func TestDecideAskYesNo(t *testing.T) {
	for _, tc := range []struct {
		name     string
		p        float64
		wantYes  bool
		comments int
	}{
		{"yes", 0.9, true, 1},
		{"no", 0.2, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDocsFlow(t, flowOpts{judge: "judge", decide: decideYes(tc.p)})
			f.save(defFrom(t, decideYesNoFlow))
			src := f.openDocsPull("Add retries", "Retries the call three times.")
			r := f.wantRun(f.only(), engine.StateDone)
			out := f.step(r, "check").Outputs
			if out["yes"] != tc.wantYes || out["source"] != steps.SourceDecisionModel || out["model"] != "judge" || out["probability"] != tc.p {
				t.Errorf("check outputs %+v", out)
			}
			note := f.step(r, "note")
			cs := f.fake.Comments(repoA, forge.PullSubject(src.Number))
			if len(cs) != tc.comments {
				t.Fatalf("%d comments, want %d: %+v; note %+v", len(cs), tc.comments, cs, note)
			}
			if tc.wantYes {
				if note.State != engine.StateDone || !strings.Contains(cs[0].Body, "Docs needed, said judge") {
					t.Errorf("note %s, comment %q", note.State, cs[0].Body)
				}
				return
			}
			if note.State != engine.StateSkipped {
				t.Errorf("note state %q, want skipped", note.State)
			}
			if w := writes(f.fake); len(w) != 0 {
				t.Errorf("writes %v", w)
			}
			// The question reached the model and the item was fenced data.
			reqs := f.llm.DecideRequests()
			if len(reqs) != 1 || !strings.Contains(reqs[0].Input, "Retries the call three times.") {
				t.Errorf("decide requests %+v", reqs)
			}
		})
	}
}

// TestDecideAskChoice branches on the chosen answer.
func TestDecideAskChoice(t *testing.T) {
	for _, tc := range []struct {
		choice   string
		comments int
	}{{"docs", 1}, {"none", 0}} {
		t.Run(tc.choice, func(t *testing.T) {
			f := newDocsFlow(t, flowOpts{judge: "judge", decide: choiceAnswer(tc.choice, 0.8)})
			f.save(defFrom(t, decideChoiceFlow))
			src := f.openDocsPull("Add retries", "Retries the call three times.")
			r := f.wantRun(f.only(), engine.StateDone)
			out := f.step(r, "check").Outputs
			if out["choice"] != tc.choice || out["source"] != steps.SourceDecisionModel || out["model"] != "judge" || out["probability"] != 0.8 {
				t.Errorf("check outputs %+v", out)
			}
			if n := len(f.fake.Comments(repoA, forge.PullSubject(src.Number))); n != tc.comments {
				t.Errorf("%d comments, want %d", n, tc.comments)
			}
		})
	}
}

// TestDecideAskLanguageModel answers through the language model when no
// decision model is set up; the step's outputs say so.
func TestDecideAskLanguageModel(t *testing.T) {
	f := newDocsFlow(t, flowOpts{})
	f.save(defFrom(t, decideYesNoFlow))
	src := f.openDocsPull("Add retries", "Retries the call three times.")
	r := f.wantRun(f.only(), engine.StateDone)
	out := f.step(r, "check").Outputs
	if out["yes"] != true || out["source"] != steps.SourceLanguageModel || out["model"] != "review-model" ||
		out["reason"] != "It changes how retries behave." {
		t.Errorf("check outputs %+v", out)
	}
	cs := f.fake.Comments(repoA, forge.PullSubject(src.Number))
	if len(cs) != 1 || !strings.Contains(cs[0].Body, "said review-model") {
		t.Errorf("comments %+v", cs)
	}
	f.noSecrets()
}
