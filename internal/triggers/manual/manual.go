package manual

import (
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/triggers"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Event is the name of the trigger's event.
const Event = workflow.EventManualStarted

// Manual is the trigger an admin fires from the workflow's page, filling in
// the form its fields input declares.
type Manual struct{}

var _ triggers.Trigger = Manual{}

// CheckInputs implements triggers.Trigger: Validate checks the fields
// already (workflow.ParseFields).
func (Manual) CheckInputs(map[string]any) []triggers.Problem { return nil }

// Manual implements triggers.Trigger: the form's values, checked against
// the declared fields, defaults filled in, and who started the run.
func (Manual) Manual(m triggers.ManualStart) (map[string]any, []triggers.Problem) {
	fields, ps := workflow.ParseFields(fieldsOf(m.With), "fields")
	if len(ps) > 0 {
		return nil, []triggers.Problem{{Field: "trigger", Message: "The trigger's form is not valid; save the workflow again."}}
	}
	values, ps := workflow.FillForm(fields, m.Inputs)
	if len(ps) > 0 {
		out := make([]triggers.Problem, 0, len(ps))
		for _, p := range ps {
			out = append(out, triggers.Problem{Field: p.Path, Message: p.Message})
		}
		return nil, out
	}
	ev := map[string]any{"inputs": values}
	if by := strings.TrimSpace(m.By); by != "" {
		ev["by"] = by
	}
	return ev, nil
}

func fieldsOf(with map[string]any) any {
	if f, ok := with["fields"]; ok {
		return f
	}
	return map[string]any{}
}

// Block is the catalog entry and implementation of manual.started.
func Block() triggers.Block {
	return triggers.Block{Impl: Manual{}, Event: workflow.EventType{
		Name: Event, Title: "Form submitted", Category: workflow.CategoryGeneral, Icon: "play", Source: workflow.SourceManual,
		// The trigger node is the form an admin fills; the event keeps
		// saying how the run started.
		TriggerTitle:   "Form",
		TriggerSummary: "Starts when someone fills in a form on the workflow's page.",
		Description: "An admin starts a run from the workflow's page and fills in the form its fields declare. " +
			"Runs started by hand are never capped; event.inputs holds the form's values and event.by who started it.",
		Inputs: []workflow.Input{
			{Name: "fields", Type: workflow.TypeFields, Literal: true, Default: map[string]any{},
				Description: "The form's fields: each name maps to its type (text, longtext, choice, boolean, number or integer) " +
					"and optionally label, description, required, default, enum (the values of a choice), min, max and max_length."},
		},
		Fields: []workflow.Output{
			{Name: "inputs", Type: workflow.TypeForm, Description: "The form's values, each typed as its field declares."},
			{Name: "by", Type: workflow.TypeLogin, Description: "The login of the admin who started the run."},
		},
	}}
}
