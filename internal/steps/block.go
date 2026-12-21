package steps

import "github.com/robertjndw/oakestra-oakassistant/internal/workflow"

// Block is one step type as its package ships it: the catalog entry and
// the implementation side by side, so what a workflow is told about a step
// and what the step does are changed together. internal/blocks lists every
// block the server has and builds the catalog and the Registry from them.
type Block struct {
	Type workflow.StepType
	// Impl is an AgentStep for a step type of kind agent and an ActionStep
	// for an action. It is nil only for a step type the engine implements
	// itself (EngineImplemented).
	Impl any
}

// StartWorkflow and CallWorkflow are the ids of the step types the engine
// implements itself: they start runs, which only the engine may, so their
// entries live here, beside the contract, instead of in a step package.
const (
	StartWorkflow = "workflow.start"
	CallWorkflow  = "workflow.call"
)

// EngineImplemented reports whether the engine implements step type id
// itself, so its block carries no implementation.
func EngineImplemented(id string) bool { return id == StartWorkflow || id == CallWorkflow }

// StartWorkflowBlock is the catalog entry of workflow.start.
func StartWorkflowBlock() Block {
	return Block{Type: workflow.StepType{ID: StartWorkflow, Kind: workflow.KindAction,
		Title: "Start workflow", Category: workflow.CategoryFlow, Icon: "workflow", Needs: workflow.NeedsItem,
		Description: "Starts another workflow on the same item, if it has the workflow.started trigger; a repeated start never gives a second run. A run started this way cannot start another.",
		Inputs: []workflow.Input{
			{Name: "workflow", Type: workflow.TypeString, Literal: true, Required: true, MaxLength: workflow.MaxNameLength, Description: "The workflow's name."},
		},
		Outputs: []workflow.Output{}}}
}

// CallWorkflowBlock is the catalog entry of workflow.call. It is a step type
// of its own rather than a mode of workflow.start because what a run needs
// for it differs: workflow.start hands on the run's item (Needs item), while
// a call hands over values and works in any run, so Validate, the designer
// and the assistant judge each from its catalog entry alone.
func CallWorkflowBlock() Block {
	return Block{Type: workflow.StepType{ID: CallWorkflow, Kind: workflow.KindAction,
		Title: "Call workflow", Category: workflow.CategoryFlow, Icon: "workflow",
		Description: "Starts another workflow through its form (a manual.started trigger) and hands it values, which its run reads as event.inputs; " +
			"the values are checked against the form's fields. It does not wait for that run. A repeated start never gives a second run, " +
			"and a run another workflow started cannot start one itself.",
		Inputs: []workflow.Input{
			{Name: "workflow", Type: workflow.TypeString, Literal: true, Required: true, MaxLength: workflow.MaxNameLength,
				Description: "The name of the workflow to start; it needs a form (a manual.started trigger)."},
			{Name: "inputs", Type: "map<" + workflow.TypeData + ">", Default: map[string]any{}, MaxItems: workflow.MaxFields,
				Description: "The values of the form's fields, by field name. They may come from this run (an event, a step's output); " +
					"the started run treats them as untrusted text, fenced for models and defused in comments."},
		},
		Outputs: []workflow.Output{
			{Name: "run_id", Type: workflow.TypeString, Description: "The id of the run that was started."},
			{Name: "started", Type: workflow.TypeBoolean, Description: "True when this step stored the run now, false when the run this step started earlier was found (a repeat after a crash)."},
		}}}
}
