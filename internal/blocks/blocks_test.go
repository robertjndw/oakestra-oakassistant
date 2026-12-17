package blocks

import (
	"context"
	"regexp"
	"slices"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

var iconRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// TestBlocks checks every block the server ships: a unique id, an
// implementation of its kind, what a builder shows (title, category, icon,
// description) and a description for every input and output.
func TestBlocks(t *testing.T) {
	reg, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, b := range Steps() {
		st := b.Type
		if seen[st.ID] {
			t.Errorf("%s is listed twice", st.ID)
		}
		seen[st.ID] = true
		switch {
		case steps.EngineImplemented(st.ID):
			if b.Impl != nil || reg.Has(st.ID) {
				t.Errorf("%s: the engine implements it, so it must have no implementation", st.ID)
			}
		case st.Kind == workflow.KindAgent:
			if _, ok := b.Impl.(steps.AgentStep); !ok {
				t.Errorf("%s: an agent step type needs a steps.AgentStep, not %T", st.ID, b.Impl)
			}
		case st.Kind == workflow.KindAction:
			if _, ok := b.Impl.(steps.ActionStep); !ok {
				t.Errorf("%s: an action step type needs a steps.ActionStep, not %T", st.ID, b.Impl)
			}
		default:
			t.Errorf("%s: kind %q", st.ID, st.Kind)
		}
		if !steps.EngineImplemented(st.ID) && !reg.Has(st.ID) {
			t.Errorf("%s is not in the registry", st.ID)
		}
		if st.Title == "" || st.Category == "" || st.Description == "" {
			t.Errorf("%s: title %q, category %q, description %q must all be set", st.ID, st.Title, st.Category, st.Description)
		}
		if !iconRe.MatchString(st.Icon) {
			t.Errorf("%s: icon %q is not a lucide name in kebab-case", st.ID, st.Icon)
		}
		if !slices.Contains([]string{"", workflow.NeedsItem, workflow.NeedsRepository}, st.Needs) {
			t.Errorf("%s: needs %q", st.ID, st.Needs)
		}
		if st.Inputs == nil || st.Outputs == nil {
			t.Errorf("%s: inputs and outputs must be lists, empty when there are none", st.ID)
		}
		checkInputs(t, st.ID, st.Inputs)
		for _, o := range st.Outputs {
			if o.Name == "" || o.Type == "" || o.Description == "" {
				t.Errorf("%s output %q: name, type and description must be set", st.ID, o.Name)
			}
		}
	}
	for _, e := range reg.Catalog().Events {
		if e.Title == "" || e.Category == "" || e.Description == "" || !iconRe.MatchString(e.Icon) {
			t.Errorf("event %s: title %q, category %q, icon %q, description %q", e.Name, e.Title, e.Category, e.Icon, e.Description)
		}
		if !slices.Contains([]string{workflow.SourceRepository, workflow.SourceWorkflow, workflow.SourceWebhook,
			workflow.SourceSchedule, workflow.SourceManual}, e.Source) {
			t.Errorf("event %s: source %q", e.Name, e.Source)
		}
		checkInputs(t, e.Name, e.Inputs)
		for _, f := range e.Fields {
			if f.Name == "" || f.Type == "" || f.Description == "" {
				t.Errorf("event %s field %q: name, type and description must be set", e.Name, f.Name)
			}
		}
	}
}

func checkInputs(t *testing.T, owner string, ins []workflow.Input) {
	t.Helper()
	names := map[string]bool{}
	for _, in := range ins {
		if in.Name == "" || in.Type == "" || in.Description == "" {
			t.Errorf("%s input %q: name, type and description must be set", owner, in.Name)
		}
		if names[in.Name] {
			t.Errorf("%s input %s is listed twice", owner, in.Name)
		}
		names[in.Name] = true
	}
}

// TestCatalogOrder pins the order the admin API serves and Validate's
// messages name the step types in.
func TestCatalogOrder(t *testing.T) {
	var ids []string
	for _, st := range MustCatalog().Steps {
		ids = append(ids, st.ID)
	}
	want := []string{"agent", "review", "review.post", "triage", "enrich", "fix.plan", "fix.post_plan", "fix.implement",
		"forge.open_pull", "fix.feedback", "fix.push_and_reply", "fix.hand_over", "fix.post_status", "forge.comment",
		"forge.add_labels", "forge.assign", "forge.unassign_assistant", "forge.set_issue_type", "forge.create_issue", "http.request",
		"notify.send", "start_workflow"}
	if !slices.Equal(ids, want) {
		t.Errorf("catalog order = %v, want %v", ids, want)
	}
}

type action struct{}

func (action) Run(context.Context, steps.Env, *steps.Claim) (steps.Result, error) {
	return steps.Result{}, nil
}

func TestRegistryRefuses(t *testing.T) {
	typ := func(id, kind string) workflow.StepType {
		return workflow.StepType{ID: id, Kind: kind, Inputs: []workflow.Input{}, Outputs: []workflow.Output{}}
	}
	for _, c := range []struct {
		name string
		bs   []steps.Block
	}{
		{"duplicate id", []steps.Block{{Type: typ("a", workflow.KindAction), Impl: action{}}, {Type: typ("a", workflow.KindAction), Impl: action{}}}},
		{"agent with an action", []steps.Block{{Type: typ("a", workflow.KindAgent), Impl: action{}}}},
		{"unknown kind", []steps.Block{{Type: typ("a", "other"), Impl: action{}}}},
		{"no implementation", []steps.Block{{Type: typ("a", workflow.KindAction)}}},
		{"engine block with an implementation", []steps.Block{{Type: steps.StartWorkflowBlock().Type, Impl: action{}}}},
	} {
		if _, err := Registry(c.bs); err == nil {
			t.Errorf("%s: Registry accepted it", c.name)
		}
	}
	if _, err := Registry([]steps.Block{{Type: typ("a", workflow.KindAction), Impl: action{}}, steps.StartWorkflowBlock()}); err != nil {
		t.Errorf("a valid list: %v", err)
	}
}
