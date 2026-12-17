package fix

import (
	"bytes"
	"slices"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

func TestPromptInputs(t *testing.T) {
	for _, tt := range []struct {
		block steps.Block
		def   string
	}{
		{PlanBlock(), featurekit.FixPlanPrompt},
		{ImplementBlock(""), featurekit.FixImplementPrompt},
		{FeedbackBlock(), featurekit.FixFeedbackPrompt},
	} {
		in := tt.block.Type.Inputs[0]
		if in.Name != "prompt" || in.Default != tt.def || !in.Fenced {
			t.Errorf("%s: first input = %+v", tt.block.Type.ID, in)
		}
	}
}

func TestPlanPreparePrompt(t *testing.T) {
	for _, tt := range []struct {
		name   string
		prompt any
		custom bool
	}{
		{"left out", nil, false},
		{"as built in", featurekit.FixPlanPrompt, false},
		{"own", []workflow.Part{{Kind: workflow.PartText, Text: "Plan the smallest change for "},
			{Kind: workflow.PartValue, Path: "item.title", Value: "Retry loops forever"}}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, env, _ := setup(t)
			if tt.prompt != nil {
				env.Inputs["prompt"] = tt.prompt
			}
			p, err := (&Plan{}).Prepare(t.Context(), env)
			if err != nil {
				t.Fatal(err)
			}
			has := bytes.Contains(p.Inputs, []byte(`"prompt"`))
			if has != tt.custom || slices.Contains(p.Needs, jobapi.CapabilityCustomPrompt) != tt.custom {
				t.Errorf("inputs %s needs %v", p.Inputs, p.Needs)
			}
		})
	}
}
