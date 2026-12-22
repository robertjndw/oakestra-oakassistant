package workflow_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// problemsOf validates a one-step workflow whose step has the inputs given
// as JSON (a flow mapping), the way a saved workflow carries them.
func problemsOf(t *testing.T, step, with string) []workflow.Problem {
	t.Helper()
	d, err := workflow.DecodeYAML([]byte(doc(onIssue, "  - {uses: "+step+", with: "+with+"}\n")))
	if err != nil {
		t.Fatalf("%s: %v", with, err)
	}
	return workflow.Validate(d, blocks.MustCatalog())
}

// TestIssueStepInputs holds the bounds of the inputs of the triage and enrich
// step types.
func TestIssueStepInputs(t *testing.T) {
	tests := []struct {
		step, with string
		ok         bool
	}{
		{"triage.run", `{}`, true},
		{"triage.run", `{label_allowlist: [bug, docs], max_labels: 10, min_confidence: 0}`, true},
		{"triage.run", `{label_allowlist: [bug], label_denylist: [docs]}`, false},
		{"triage.run", `{max_labels: 11}`, false},
		{"triage.run", `{max_labels: -1}`, false},
		{"triage.run", `{min_confidence: 1.5}`, false},
		// What other steps write is theirs to say: the triage has no
		// switches for it.
		{"triage.run", `{assign: false}`, false},
		{"triage.run", `{issue_type: false}`, false},
		{"triage.run", `{apply: true}`, false},
		{"triage.run", `{label_denylist: [""]}`, false},
		{"triage.run", `{label_denylist: ["a\nb"]}`, false},
		{"triage.run", `{labels: [bug]}`, false},
		{"triage.run", `{depth: fast}`, true},
		{"triage.run", `{depth: thorough}`, true},
		{"triage.run", `{depth: deep}`, false},
		{"triage.run", `{depth: 1}`, false},
		{"triage.run", `{label_instructions: {}}`, true},
		{"triage.run", `{label_instructions: {bug: "Something that used to work is broken.\n\tNot for typos."}}`, true},
		{"triage.run", `{label_instructions: {bug: "` + strings.Repeat("a", 501) + `"}}`, false},
		{"triage.run", `{label_instructions: {bug: "  "}}`, false},
		{"triage.run", `{label_instructions: {bug: "a\u0000b"}}`, false},
		{"triage.run", `{label_instructions: {bug: "a\rb"}}`, false},
		{"triage.run", `{label_instructions: {"": rule}}`, false},
		{"triage.run", `{label_instructions: [bug]}`, false},
		{"triage.run", `{label_instructions: {bug: 1}}`, false},
		{"triage.run", `{needs_info_label: needs-info}`, true},
		{"triage.run", `{needs_info_label: ""}`, true},
		{"triage.run", `{needs_info_label: " "}`, false},
		{"triage.run", `{needs_info_label: "a\tb"}`, false},
		{"triage.run", `{needs_info_label: true}`, false},
		{"triage.run", `{comment: always}`, false},
		{"enrich.run", `{}`, true},
		{"enrich.run", `{reproduced_label: "", not_reproduced_label: ""}`, true},
		{"enrich.run", `{reproduced_label: "kind/bug"}`, true},
		{"enrich.run", `{reproduced_label: "  "}`, false},
		{"enrich.run", `{reproduced_label: "a\u0007"}`, false},
		{"enrich.run", `{reproduced_label: 3}`, false},
		{"enrich.run", `{reproduced_labels: [bug]}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.step+" "+tt.with, func(t *testing.T) {
			if got := len(problemsOf(t, tt.step, tt.with)) == 0; got != tt.ok {
				t.Errorf("valid = %v, want %v: %v", got, tt.ok, problemsOf(t, tt.step, tt.with))
			}
		})
	}
}

// TestTriagePostInputs: when is always or when_needed, never "never" (one
// deletes the step), and the draft comes from a triage step only.
func TestTriagePostInputs(t *testing.T) {
	for _, tt := range []struct {
		post string
		ok   bool
	}{
		{`{draft: "{{ steps.t.draft }}"}`, true},
		{`{draft: "{{ steps.t.draft }}", when: always}`, true},
		{`{draft: "{{ steps.t.draft }}", when: when_needed}`, true},
		{`{draft: "{{ steps.t.draft }}", when: never}`, false},
		{`{draft: "{{ steps.t.draft }}", when: "{{ steps.t.type }}"}`, false},
		{`{draft: "{{ steps.t.result }}"}`, false},
		{`{draft: {type: bug}}`, false},
		{`{}`, false},
	} {
		d, err := workflow.DecodeYAML([]byte(doc(onIssue, "  - {id: t, uses: triage.run}\n  - {uses: triage.post, with: "+tt.post+"}\n")))
		if err != nil {
			t.Fatalf("%s: %v", tt.post, err)
		}
		if ps := workflow.Validate(d, blocks.MustCatalog()); (len(ps) == 0) != tt.ok {
			t.Errorf("%s: valid = %v, want %v: %v", tt.post, len(ps) == 0, tt.ok, ps)
		}
	}
}

// TestIssueStepInstructionCount: at most 100 label instructions, as the old
// option check had.
func TestIssueStepInstructionCount(t *testing.T) {
	m := map[string]string{}
	for i := range 101 {
		m["label"+strconv.Itoa(i)] = "rule"
	}
	with := func() string {
		raw, _ := json.Marshal(map[string]any{"label_instructions": m})
		return string(raw)
	}
	if len(problemsOf(t, "triage.run", with())) == 0 {
		t.Error("accepted 101 label instructions")
	}
	delete(m, "label0")
	if ps := problemsOf(t, "triage.run", with()); len(ps) != 0 {
		t.Errorf("100 label instructions: %v", ps)
	}
}
