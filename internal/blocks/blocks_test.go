package blocks

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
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
			workflow.SourceSchedule, workflow.SourceManual, workflow.SourceDashboard}, e.Source) {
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

// TestChangesFlag pins which writing step types are marked as changing the
// repository: every step type that writes is either marked or listed here
// as one that only writes a comment or a review, so a new one has to
// decide.
func TestChangesFlag(t *testing.T) {
	notChanges := []string{
		"forge.comment", "review.post", "triage.post", "fix.post_plan", "fix.post_status", "fix.hand_over",
		// Takes only the assistant's own account off an issue.
		"forge.unassign_assistant",
	}
	changes := []string{"forge.add_labels", "forge.assign", "forge.set_issue_type", "forge.open_pull", "forge.open_issue", "fix.push_and_reply"}
	for _, st := range MustCatalog().Steps {
		switch {
		case st.Changes && !st.Writes:
			t.Errorf("%s changes the repository but does not write", st.ID)
		case st.Changes != slices.Contains(changes, st.ID):
			t.Errorf("%s: changes = %v", st.ID, st.Changes)
		case st.Writes && !st.Changes && !slices.Contains(notChanges, st.ID):
			t.Errorf("%s writes: mark it Changes, or list it here as writing only a comment or a review", st.ID)
		case !st.Writes && slices.Contains(notChanges, st.ID):
			t.Errorf("%s is listed as writing a comment but does not write", st.ID)
		}
	}
}

// TestCatalogOrder pins the order the admin API serves and Validate's
// messages name the step types in.
func TestCatalogOrder(t *testing.T) {
	var ids []string
	for _, st := range MustCatalog().Steps {
		ids = append(ids, st.ID)
	}
	want := []string{"agent.run", "decide.ask", "http.request", "notify.send", "workflow.start", "workflow.call", "forge.list_items", "forge.get_item", "forge.changed_files", "forge.comment", "forge.add_labels", "forge.assign",
		"forge.unassign_assistant", "forge.set_issue_type", "forge.open_issue", "forge.open_pull", "review.run", "review.post", "triage.run",
		"triage.post", "enrich.run", "fix.plan", "fix.post_plan", "fix.implement", "fix.answer_feedback", "fix.push_and_reply", "fix.hand_over", "fix.post_status"}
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

// TestStepCategoryOrder: the catalog lists the step types grouped by
// category, in the order of workflow.StepCategories, since a builder shows
// them as they come.
func TestStepCategoryOrder(t *testing.T) {
	cats := workflow.StepCategories()
	last := 0
	for _, b := range Steps() {
		i := slices.Index(cats, b.Type.Category)
		if i < 0 {
			t.Errorf("%s: category %q is not one of %v", b.Type.ID, b.Type.Category, cats)
			continue
		}
		if i < last {
			t.Errorf("%s (%s) comes after a step of %s", b.Type.ID, b.Type.Category, cats[last])
		}
		last = i
	}
}

// TestCatalogTriggers: the trigger nodes are the repository trigger first,
// with every event with an item that starts runs, then one node per
// trigger without an item, each with its one event.
func TestCatalogTriggers(t *testing.T) {
	c := MustCatalog()
	var ids []string
	for _, tt := range c.Triggers {
		ids = append(ids, tt.ID)
		if tt.Title == "" || tt.Description == "" || tt.Category == "" || !iconRe.MatchString(tt.Icon) {
			t.Errorf("trigger %s: title %q, category %q, icon %q, description %q", tt.ID, tt.Title, tt.Category, tt.Icon, tt.Description)
		}
		for _, name := range tt.Events {
			ev, ok := c.Event(name)
			if !ok {
				t.Errorf("trigger %s: unknown event %s", tt.ID, name)
				continue
			}
			if ev.HasItem() != (tt.ID == workflow.TriggerRepository) || ev.Watched {
				t.Errorf("trigger %s offers %s (source %s, watched %v)", tt.ID, name, ev.Source, ev.Watched)
			}
		}
	}
	if want := []string{"repository", "webhook", "schedule", "manual"}; !slices.Equal(ids, want) {
		t.Fatalf("trigger ids = %v, want %v", ids, want)
	}
	repo := c.Triggers[0]
	if repo.Requires != workflow.RequiresConnection || repo.Category != workflow.CategoryRepository {
		t.Errorf("repository trigger = %+v", repo)
	}
	for _, name := range []string{"issue.opened", "pull.review_requested", "comment.created", "workflow.started"} {
		if !slices.Contains(repo.Events, name) {
			t.Errorf("the repository trigger does not offer %s: %v", name, repo.Events)
		}
	}
	for _, name := range []string{"comment.thumbs_up", "pull.feedback", "webhook.received"} {
		if slices.Contains(repo.Events, name) {
			t.Errorf("the repository trigger offers %s", name)
		}
	}
	for _, tt := range c.Triggers[1:] {
		if len(tt.Events) != 1 || tt.Requires != "" || tt.Category != workflow.CategoryGeneral {
			t.Errorf("trigger %s = %+v", tt.ID, tt)
		}
		// The picker shows one plain sentence; the event keeps its full
		// reference.
		if ev, _ := c.Event(tt.Events[0]); tt.Description == ev.Description || strings.Count(tt.Description, ". ") > 0 {
			t.Errorf("trigger %s describes itself with %q", tt.ID, tt.Description)
		}
	}
	if c.Triggers[3].Title != "Form" {
		t.Errorf("the manual trigger is titled %q", c.Triggers[3].Title)
	}
}

// TestStepCategoriesAreGrouped: a step type whose category is in no group
// would be missing from the picker.
func TestStepCategoriesAreGrouped(t *testing.T) {
	c := MustCatalog()
	for _, st := range c.Steps {
		n := 0
		for _, g := range c.Groups {
			if slices.Contains(g.Categories, st.Category) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s: category %q is in %d groups, want 1", st.ID, st.Category, n)
		}
	}
	for _, cat := range workflow.StepCategories() {
		if !slices.ContainsFunc(c.Groups, func(g workflow.StepGroup) bool { return slices.Contains(g.Categories, cat) }) {
			t.Errorf("category %q is in no group", cat)
		}
	}
	want := []string{"ai", "flow", "code", "messages"}
	var got []string
	for _, g := range c.Groups {
		got = append(got, g.ID)
	}
	if !slices.Equal(got, want) {
		t.Errorf("groups %v, want %v", got, want)
	}
}

// TestPresetsValidate: every preset is a valid step on its own, on an
// issue or (when it reads a diff) a pull request, with an icon of the
// designer's set.
func TestPresetsValidate(t *testing.T) {
	c := MustCatalog()
	icons := knownIcons(t)
	total := 0
	for _, st := range c.Steps {
		seen := map[string]bool{}
		for _, p := range st.Presets {
			total++
			if p.ID == "" || p.Title == "" || p.Description == "" || len(p.With) == 0 || seen[p.ID] {
				t.Errorf("%s preset %q: id, title, description and with must be set, ids unique", st.ID, p.ID)
			}
			seen[p.ID] = true
			if !icons[p.Icon] {
				t.Errorf("%s preset %s: the designer has no icon %q", st.ID, p.ID, p.Icon)
			}
			event, on := "issue.opened", "issue"
			if ctx, _ := p.With["context"].([]any); slices.Contains(ctx, any(workflow.ContextDiff)) {
				event, on = "pull.opened", "pull"
			}
			with, err := json.Marshal(p.With)
			if err != nil {
				t.Fatal(err)
			}
			src := fmt.Sprintf("name: Preset\ntriggers:\n  - repository:\n      repositories: []\n      events:\n        - event: %s\n        - command: go\n          on: %s\nsteps:\n  - id: step\n    uses: %s\n    with: %s\n", event, on, st.ID, with)
			d, err := workflow.DecodeYAML([]byte(src))
			if err != nil {
				t.Errorf("%s preset %s: %v", st.ID, p.ID, err)
				continue
			}
			if ps := workflow.Validate(d, c); len(ps) > 0 {
				t.Errorf("%s preset %s: %v", st.ID, p.ID, ps)
			}
		}
	}
	if total < 7 {
		t.Errorf("%d presets, want at least 7 for the agent step", total)
	}
}

// knownIcons are the lucide names the designer's icon table has.
func knownIcons(t *testing.T) map[string]bool {
	t.Helper()
	b, err := os.ReadFile("../../frontend/addon/src/designer/icons.tsx")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^\s+'?([a-z0-9-]+)'?: \w+Icon,`).FindAllStringSubmatch(string(b), -1) {
		out[m[1]] = true
	}
	if len(out) < 10 {
		t.Fatalf("found %d icons in icons.tsx", len(out))
	}
	return out
}

// TestDecideFeedsLaterSteps pins that decide.ask's outputs work where an
// author needs them: a step's if, a branch case, and its about input taking
// another step's text, with and without an item.
func TestDecideFeedsLaterSteps(t *testing.T) {
	docs := map[string]string{
		"after merge": `name: Docs if needed
triggers: [{repository: {repositories: [github:o/r], events: [{event: pull.closed}]}}]
steps:
  - id: check
    uses: decide.ask
    with: {question: "Does this change need a documentation update?", context: [item, item.diff], threshold: 0.8}
  - id: write
    if: {field: steps.check.yes, is: true}
    uses: agent.run
    with: {tools: edit, context: [item, item.diff], prompt: "Update the docs. Why: {{ steps.check.reason }}", output: {title: string}}
`,
		"choice without an item": `name: Sort
triggers: [{id: weekly, event: schedule.due, with: {cron: 0 8 * * 1, timezone: UTC}}]
steps:
  - id: list
    uses: forge.list_items
    with: {repository: github:o/r}
  - id: kind
    uses: decide.ask
    with: {question: "What do these issues mostly need?", kind: choice, choices: [Nothing, Triage], about: "{{ steps.list.items }}"}
  - id: route
    branch:
      cases:
        - name: triage
          if: {field: steps.kind.choice, is: Triage}
          steps:
            - {uses: agent.run, with: {workspace: none, prompt: "Summarize {{ steps.list.items }}"}}
`,
	}
	for name, doc := range docs {
		t.Run(name, func(t *testing.T) {
			d, err := workflow.DecodeYAML([]byte(doc))
			if err != nil {
				t.Fatal(err)
			}
			if ps := workflow.Validate(d, MustCatalog()); len(ps) > 0 {
				t.Errorf("problems: %v", ps)
			}
		})
	}
}
