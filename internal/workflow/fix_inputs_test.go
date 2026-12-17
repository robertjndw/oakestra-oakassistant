package workflow_test

import (
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// TestFixStepInputs holds the bounds of fix_issue's old option check
// (TestValidateOptions of the fixissue feature) to the inputs that carry
// those options now: max_feedback_rounds is fix.hand_over's max_rounds,
// plan_expiry_days the expired status's days, pr_labels, draft and
// request_review forge.open_pull's.
func TestFixStepInputs(t *testing.T) {
	// Only the input under test is judged: the others are references a
	// one-step workflow cannot give.
	for _, tt := range []struct {
		step, with, input string
		ok                bool
	}{
		{"fix.hand_over", `{pull: "{{ item }}", branch: b, max_rounds: 0}`, "max_rounds", true},
		{"fix.hand_over", `{pull: "{{ item }}", branch: b, max_rounds: 20}`, "max_rounds", true},
		{"fix.hand_over", `{pull: "{{ item }}", branch: b, max_rounds: 21}`, "max_rounds", false},
		{"fix.post_status", `{status: expired, days: 1}`, "days", true},
		{"fix.post_status", `{status: expired, days: 90}`, "days", true},
		{"fix.post_status", `{status: expired, days: 0}`, "days", false},
		{"fix.post_status", `{status: expired, days: 91}`, "days", false},
		{"fix.post_status", `{status: lost}`, "status", false},
		{"fix.implement", `{plan: "{{ item }}", instructions: "` + strings.Repeat("x", 4001) + `"}`, "instructions", false},
		{"fix.implement", `{plan: "{{ item }}", instructions: Keep it small.}`, "instructions", true},
	} {
		t.Run(tt.step+" "+tt.with, func(t *testing.T) {
			ps := problemsOf(t, tt.step, tt.with)
			bad := false
			for _, p := range ps {
				bad = bad || p.Path == "steps[0].with."+tt.input
			}
			if bad == tt.ok {
				t.Errorf("%s valid = %v, want %v: %v", tt.input, !bad, tt.ok, ps)
			}
		})
	}
}

// Approvers become from on commands, which takes logins only.
func TestFromTakesLogins(t *testing.T) {
	for _, tt := range []struct {
		from string
		ok   bool
	}{
		{`[alice, bob, "dependabot[bot]"]`, true},
		{"[alice smith]", false},
		{"['']", false},
	} {
		d, err := workflow.DecodeYAML([]byte("name: T\ntriggers: [{repository: {repositories: [], events: [{command: fix, on: issue, from: " + tt.from + "}]}}]\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n"))
		if err != nil {
			if tt.ok {
				t.Fatalf("%s: %v", tt.from, err)
			}
			continue
		}
		if got := len(workflow.Validate(d, blocks.MustCatalog())) == 0; got != tt.ok {
			t.Errorf("from %s: valid %v, want %v: %v", tt.from, got, tt.ok, workflow.Validate(d, blocks.MustCatalog()))
		}
	}
}
