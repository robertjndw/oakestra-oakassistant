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
// as JSON (a flow mapping), the way a saved workflow carries what the old
// feature options held.
func problemsOf(t *testing.T, step, with string) []workflow.Problem {
	t.Helper()
	d, err := workflow.DecodeYAML([]byte(doc(onIssue, "  - {uses: "+step+", with: "+with+"}\n")))
	if err != nil {
		t.Fatalf("%s: %v", with, err)
	}
	return workflow.Validate(d, blocks.MustCatalog())
}

// TestIssueStepInputs holds the bounds the old features' option validation
// had (TestValidateOptions of the triage and enrich features) to the
// inputs of the triage and enrich step types.
func TestIssueStepInputs(t *testing.T) {
	tests := []struct {
		step, with string
		ok         bool
	}{
		{"triage", `{}`, true},
		{"triage", `{label_allowlist: [bug, docs], max_labels: 10, min_confidence: 0}`, true},
		{"triage", `{label_allowlist: [bug], label_denylist: [docs]}`, false},
		{"triage", `{max_labels: 11}`, false},
		{"triage", `{max_labels: -1}`, false},
		{"triage", `{min_confidence: 1.5}`, false},
		// What other steps write is theirs to say: the triage has no
		// switches for it.
		{"triage", `{assign: false}`, false},
		{"triage", `{issue_type: false}`, false},
		{"triage", `{apply: true}`, false},
		{"triage", `{label_denylist: [""]}`, false},
		{"triage", `{label_denylist: ["a\nb"]}`, false},
		{"triage", `{labels: [bug]}`, false},
		{"triage", `{depth: fast}`, true},
		{"triage", `{depth: thorough}`, true},
		{"triage", `{depth: deep}`, false},
		{"triage", `{depth: 1}`, false},
		{"triage", `{label_instructions: {}}`, true},
		{"triage", `{label_instructions: {bug: "Something that used to work is broken.\n\tNot for typos."}}`, true},
		{"triage", `{label_instructions: {bug: "` + strings.Repeat("a", 501) + `"}}`, false},
		{"triage", `{label_instructions: {bug: "  "}}`, false},
		{"triage", `{label_instructions: {bug: "a\u0000b"}}`, false},
		{"triage", `{label_instructions: {bug: "a\rb"}}`, false},
		{"triage", `{label_instructions: {"": rule}}`, false},
		{"triage", `{label_instructions: [bug]}`, false},
		{"triage", `{label_instructions: {bug: 1}}`, false},
		{"triage", `{needs_info_label: needs-info}`, true},
		{"triage", `{needs_info_label: ""}`, true},
		{"triage", `{needs_info_label: " "}`, false},
		{"triage", `{needs_info_label: "a\tb"}`, false},
		{"triage", `{needs_info_label: true}`, false},
		{"triage", `{comment: always}`, false},
		{"enrich", `{}`, true},
		{"enrich", `{reproduced_label: "", cannot_reproduce_label: ""}`, true},
		{"enrich", `{reproduced_label: "kind/bug"}`, true},
		{"enrich", `{reproduced_label: "  "}`, false},
		{"enrich", `{reproduced_label: "a\u0007"}`, false},
		{"enrich", `{reproduced_label: 3}`, false},
		{"enrich", `{reproduced_labels: [bug]}`, false},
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
		d, err := workflow.DecodeYAML([]byte(doc(onIssue, "  - {id: t, uses: triage}\n  - {uses: triage.post, with: "+tt.post+"}\n")))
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
	if len(problemsOf(t, "triage", with())) == 0 {
		t.Error("accepted 101 label instructions")
	}
	delete(m, "label0")
	if ps := problemsOf(t, "triage", with()); len(ps) != 0 {
		t.Errorf("100 label instructions: %v", ps)
	}
}
