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

// StartWorkflow is the id of the one step type the engine implements
// itself: it starts runs, which only the engine may, so its entry lives
// here, beside the contract, instead of in a step package.
const StartWorkflow = "workflow.start"

// EngineImplemented reports whether the engine implements step type id
// itself, so its block carries no implementation.
func EngineImplemented(id string) bool { return id == StartWorkflow }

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
