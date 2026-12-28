package blocks

import (
	"fmt"

	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	agentstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/agent"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps/decide"
	enrichstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/enrich"
	fixstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/fix"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps/forgeact"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps/httpreq"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps/notify"
	reviewstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/review"
	triagestep "github.com/robertjndw/oakestra-oakassistant/internal/steps/triage"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers/manual"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers/schedule"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers/webhook"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Steps returns every step block the server ships, in the order the
// catalog lists them (the admin API serves that order, and Validate names
// the step types in it): grouped by category, in the order of
// workflow.StepCategories, so a builder can list them as they come. Blocks that write comment commands into what they
// post get "", the default trigger.
func Steps() []steps.Block {
	return []steps.Block{
		agentstep.Block(),
		decide.Block(),
		httpreq.Block(),
		notify.Block(),
		steps.StartWorkflowBlock(),
		steps.CallWorkflowBlock(),
		forgeact.ListItemsBlock(),
		forgeact.GetItemBlock(),
		forgeact.ChangedFilesBlock(),
		forgeact.CommentBlock(),
		forgeact.AddLabelsBlock(),
		forgeact.AssignBlock(),
		forgeact.UnassignBlock(),
		forgeact.SetIssueTypeBlock(),
		forgeact.OpenIssueBlock(),
		forgeact.OpenPullBlock(),
		reviewstep.Block(),
		reviewstep.PostBlock(),
		triagestep.Block(),
		triagestep.PostBlock(),
		enrichstep.Block(),
		fixstep.PlanBlock(),
		fixstep.PostPlanBlock(),
		fixstep.ImplementBlock(),
		fixstep.FeedbackBlock(),
		fixstep.PushBlock(),
		fixstep.HandOverBlock(),
		fixstep.PostStatusBlock(),
	}
}

// Triggers returns every trigger without an item the server ships, in the
// order the catalog lists their events after the forge's.
func Triggers() []triggers.Block {
	return []triggers.Block{
		webhook.Block(),
		schedule.Block(),
		manual.Block(),
	}
}

// Catalog returns the catalog of bs: the events, object types and setting
// types of the workflow package, the step type of each block and the event
// of each trigger in Triggers(). A duplicate id or an unknown kind is an
// error.
func Catalog(bs []steps.Block) (*workflow.Catalog, error) {
	types := make([]workflow.StepType, len(bs))
	for i, b := range bs {
		types[i] = b.Type
	}
	ts := Triggers()
	events := make([]workflow.EventType, len(ts))
	for i, t := range ts {
		events[i] = t.Event
	}
	return workflow.NewCatalogWithEvents(types, events)
}

// DefaultTriggers is the registry of Triggers(): what the server fires.
func DefaultTriggers() (*triggers.Registry, error) { return triggers.NewRegistry(Triggers()) }

// Registry returns the registry of bs over their catalog. Every block
// needs an implementation that fits its kind, except the step types the
// engine implements itself, which must have none.
func Registry(bs []steps.Block) (*steps.Registry, error) {
	c, err := Catalog(bs)
	if err != nil {
		return nil, err
	}
	r := steps.NewRegistry(c)
	for _, b := range bs {
		id := b.Type.ID
		switch {
		case steps.EngineImplemented(id) && b.Impl != nil:
			return nil, fmt.Errorf("blocks: the engine implements %q itself, so its block must carry no implementation", id)
		case steps.EngineImplemented(id):
			continue
		case b.Impl == nil:
			return nil, fmt.Errorf("blocks: %q has no implementation", id)
		}
		if err := r.Register(id, b.Impl); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// Default is the registry of Steps(): what the server runs.
func Default() (*steps.Registry, error) { return Registry(Steps()) }

// MustCatalog is the catalog of Steps(), for tests and other callers that
// need it without the implementations. It panics on a broken block list,
// which this package's tests rule out.
func MustCatalog() *workflow.Catalog {
	c, err := Catalog(Steps())
	if err != nil {
		panic(err)
	}
	return c
}
