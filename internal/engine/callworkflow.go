package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// callWorkflowStep is the other step type the engine implements itself:
// it starts a workflow without an item through its form.
const callWorkflowStep = steps.CallWorkflow

// callWorkflow starts the named workflow through its form trigger with the
// values of the step's inputs, as an admin's form would, and does not wait
// for the run. The start goes through the trigger start transaction
// (startFromTrigger) under a scope made of the calling run, the step's
// path and its iteration, so a repeat after a crash, a replay and a
// person's retry of the calling run all find the run this step started
// instead of starting a second one (the same holds for workflow.start,
// whose key is the target's own for the item). A run another workflow
// started cannot start one itself, which rules out chains and cycles.
//
// The started run is automatic when the calling run is: a start that comes
// from public input or the clock stays under max_auto_runs_per_workflow of
// the target, so a flood of webhook calls cannot grow uncapped through a
// shared sub-workflow, while a run a person started (a command, an admin's
// run) calls uncapped as that person could have. Its event has no by:
// nobody vouched for the values, which the started run reads as untrusted
// text like any templated value.
type callWorkflow struct {
	e  *Engine
	st *state
	s  *workflow.Step
}

// Run implements steps.ActionStep.
func (c callWorkflow) Run(ctx context.Context, env steps.Env, _ *steps.Claim) (steps.Result, error) {
	e, st := c.e, c.st
	name, _ := env.Inputs["workflow"].(string)
	if st.run.ParentRunID != "" {
		return steps.Result{}, steps.Skip("A run another workflow started cannot start one itself.")
	}
	t, err := e.workflowByName(ctx, name)
	if err != nil {
		return steps.Result{}, err
	}
	if t == nil {
		return steps.Result{}, steps.Skip("No workflow is named %q.", name)
	}
	if !t.Enabled {
		return steps.Result{}, steps.Skip("The workflow %q is switched off.", name)
	}
	trig, key, ok := workflow.FormTrigger(t.run)
	if !ok || !workflow.IsItemLess(t.run, e.catalog) {
		return steps.Result{}, steps.Fail(fmt.Sprintf("The workflow %q has no form (a manual.started trigger) any more, so this step cannot start it. "+
			"Give it a form again, or change this step.", name), nil)
	}
	impl, ok := e.o.Triggers.Lookup(trig.Event)
	if !ok {
		return steps.Result{}, steps.Fail(fmt.Sprintf("The trigger %s is not available on this server.", trig.Event), nil)
	}
	formFields, fps := workflow.FormFields(trig)
	if len(fps) > 0 {
		return steps.Result{}, steps.Fail(fmt.Sprintf("The form of the workflow %q is not valid; save that workflow again.", name), nil)
	}
	values, err := c.values(env.Data, formFields)
	if err != nil {
		return steps.Result{}, err
	}
	// The trigger's own check, the one an admin's form goes through, so the
	// values meet exactly the rules a person's would.
	fields, ps := impl.Manual(triggers.ManualStart{With: trig.With, Inputs: values, Now: e.now()})
	if len(ps) > 0 {
		return steps.Result{}, steps.Fail(fmt.Sprintf("The values do not fit the form of the workflow %q (it may have changed since this workflow was saved): %s",
			name, ps[0].Message), nil)
	}
	if why, err := e.callVisibility(ctx, st, t); err != nil || why != "" {
		if err != nil {
			return steps.Result{}, err
		}
		return steps.Result{}, steps.Fail(why, nil)
	}
	if st.run.DryRun {
		return steps.Result{Preview: &steps.Preview{Kind: callWorkflowStep,
			Notes: []string{fmt.Sprintf("A real run would start the workflow %q with these values.", name)}},
			Note: fmt.Sprintf("Dry run: the workflow %q was not started.", name)}, nil
	}
	res, err := e.startFromTrigger(ctx, triggers.Start{WorkflowID: t.ID, TriggerKey: key, Event: trig.Event,
		Scope: callScope(st.run.ID, env.Step.Path, env.Step.IterationPath), Fields: fields, Automatic: st.run.Automatic}, st.run.ID)
	var capped *triggers.CappedError
	switch {
	case errors.Is(err, triggers.ErrNotFound):
		return steps.Result{}, steps.Skip("The workflow %q is switched off or was deleted.", name)
	case errors.As(err, &capped):
		// Running runs end, so the cap frees itself; the step waits for that
		// a few times before it fails with the cap's sentence.
		return steps.Result{}, steps.Retry(capped.Reason, nil)
	case err != nil:
		return steps.Result{}, err
	}
	switch res.Status {
	case triggers.StatusStarted, triggers.StatusExists:
		started := res.Status == triggers.StatusStarted
		note := fmt.Sprintf("Started the workflow %q.", name)
		if !started {
			note = fmt.Sprintf("The workflow %q was started by this step before.", name)
		}
		return steps.Result{Outputs: map[string]any{"run_id": res.RunID, "started": started}, Note: note}, nil
	}
	reason := res.Reason
	if reason == "" {
		reason = "It did not start."
	}
	return steps.Result{}, steps.Skip("The workflow %q was not started: %s", name, reason)
}

// values resolves the step's inputs one field at a time, so a value whose
// source is missing (its step was skipped) leaves only that field out: an
// optional field then takes its default, and a missing required one skips
// the step, as a missing required input does. A number or boolean for a
// text field becomes its text, as it would for a text input.
func (c callWorkflow) values(data map[string]any, fields []workflow.Field) (map[string]any, error) {
	in, _ := c.s.With["inputs"].(map[string]any)
	out := map[string]any{}
	for _, k := range slices.Sorted(maps.Keys(in)) {
		v, err := workflow.Render(in[k], data)
		if workflow.IsMissing(err) {
			i := slices.IndexFunc(fields, func(f workflow.Field) bool { return f.Name == k })
			if i >= 0 && fields[i].Required && fields[i].Default == nil {
				return nil, steps.Skip("The value for the field %s is missing: %s", k, err.Error())
			}
			continue
		}
		if err != nil {
			return nil, steps.Fail(fmt.Sprintf("The value for the field %s cannot be filled in: %s", k, err.Error()), nil)
		}
		if i := slices.IndexFunc(fields, func(f workflow.Field) bool { return f.Name == k }); i >= 0 {
			v = asFieldText(fields[i], v)
		}
		out[k] = v
	}
	return out, nil
}

func asFieldText(f workflow.Field, v any) any {
	if f.Type != workflow.SettingText && f.Type != workflow.SettingLongText && f.Type != workflow.SettingChoice {
		return v
	}
	switch x := v.(type) {
	case bool:
		return strconv.FormatBool(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case int:
		return strconv.Itoa(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return v
}

// callScope is the dedupe scope of a call: the calling run, the step's
// place and its iteration, hashed so a deep path is never cut short into
// another step's scope. The attempt is left out on purpose: a person's
// retry of the calling run finds the run this step started.
func callScope(runID, path, iteration string) string {
	sum := sha256.Sum256([]byte(runID + "|" + path + "|" + iteration))
	return "call:" + hex.EncodeToString(sum[:20])
}

// callTargets is what a definition's calls reach: per workflow.call step,
// its target's current version, nil when it does not exist.
func (e *Engine) callTargets(ctx context.Context, x *workflow.Definition) ([]workflow.Call, []*Workflow, error) {
	calls := workflow.Calls(x, e.catalog)
	targets := make([]*Workflow, len(calls))
	for i, c := range calls {
		t, err := e.workflowByName(ctx, c.Workflow)
		if err != nil {
			return nil, nil, err
		}
		if t != nil && t.run != nil {
			targets[i] = t
		}
	}
	return calls, targets, nil
}

// checkCallTargets refuses a workflow.call step whose target does not exist
// or has no form, and values that do not fit the form (workflow.CheckCall).
// Unlike workflow.start, a missing target is a problem, not a warning: a
// call hands over values, which can only be judged against a form that
// exists. A target that changes later fails the step with a sentence.
func (e *Engine) checkCallTargets(ctx context.Context, x *workflow.Definition) (workflow.Problems, error) {
	calls, targets, err := e.callTargets(ctx, x)
	if err != nil {
		return nil, err
	}
	var ps workflow.Problems
	for i, c := range calls {
		t := targets[i]
		at := c.Path + ".with.workflow"
		if c.Workflow == "" {
			continue // Validate asks for the name
		}
		if t == nil {
			ps = append(ps, workflow.Problem{Path: at, Message: fmt.Sprintf(
				"No workflow is named %q. Save the workflow to call first, or name one that exists.", c.Workflow)})
			continue
		}
		trig, _, ok := workflow.FormTrigger(t.run)
		if !ok || !workflow.IsItemLess(t.run, e.catalog) {
			ps = append(ps, workflow.Problem{Path: at, Message: fmt.Sprintf(
				"The workflow %q has no form (a manual.started trigger), so workflow.call cannot start it. Give it a form, "+
					"or use workflow.start to start a workflow on this run's issue or pull request.", c.Workflow)})
			continue
		}
		fields, fps := workflow.FormFields(trig)
		if len(fps) > 0 {
			ps = append(ps, workflow.Problem{Path: at, Message: fmt.Sprintf("The form of the workflow %q is not valid; save that workflow again.", c.Workflow)})
			continue
		}
		ps = append(ps, workflow.CheckCall(c, fields)...)
	}
	return ps, nil
}

// callWarnings names call targets that are switched off and targets that
// start workflows themselves, whose start steps are skipped in a run a call
// started.
func (e *Engine) callWarnings(ctx context.Context, x *workflow.Definition) ([]string, error) {
	calls, targets, err := e.callTargets(ctx, x)
	if err != nil {
		return nil, err
	}
	var out []string
	for i, c := range calls {
		t := targets[i]
		if t == nil {
			continue
		}
		if !t.Enabled {
			out = append(out, fmt.Sprintf("%s: the workflow %q is switched off, so this step starts nothing while it is.", c.Path, c.Workflow))
		}
		starts := false
		eachStep(t.run, func(s *workflow.Step, _ string) {
			starts = starts || steps.EngineImplemented(s.Uses)
		})
		if starts {
			out = append(out, fmt.Sprintf("%s: the workflow %q starts other workflows itself; in runs this step starts those steps are skipped, "+
				"since a run another workflow started cannot start one.", c.Path, c.Workflow))
		}
	}
	return out, nil
}

// WorkflowRef names a workflow for people.
type WorkflowRef struct {
	ID   string
	Name string
}

// WorkflowUsers lists the workflows whose current version (expanded, deleted
// workflows left out) starts or calls the workflow id by its name; those
// steps are skipped once it is renamed or deleted.
func (e *Engine) WorkflowUsers(ctx context.Context, id string) ([]WorkflowRef, error) {
	w, err := e.Workflow(ctx, id)
	if err != nil {
		return nil, err
	}
	return e.usersOf(ctx, id, w.Name, startWorkflowStep, callWorkflowStep)
}

// usersOf lists the workflows other than id with a step of one of the types
// uses that names name, without regard to case.
func (e *Engine) usersOf(ctx context.Context, id, name string, uses ...string) ([]WorkflowRef, error) {
	ws, err := e.Workflows(ctx)
	if err != nil {
		return nil, err
	}
	out := []WorkflowRef{}
	for _, w := range ws {
		if w.ID == id || w.run == nil {
			continue
		}
		found := false
		eachStep(w.run, func(s *workflow.Step, _ string) {
			target, _ := s.With["workflow"].(string)
			found = found || slices.Contains(uses, s.Uses) && strings.EqualFold(target, name)
		})
		if found {
			out = append(out, WorkflowRef{ID: w.ID, Name: w.Name})
		}
	}
	return out, nil
}

// userWarnings names the workflows a save broke by renaming the workflow they
// start or removing the form they call it through. They are not rewritten:
// the name can come from one of their settings.
func (e *Engine) userWarnings(ctx context.Context, before, after Workflow) ([]string, error) {
	var out []string
	if !strings.EqualFold(before.Name, after.Name) {
		users, err := e.usersOf(ctx, after.ID, before.Name, startWorkflowStep, callWorkflowStep)
		if err != nil {
			return nil, err
		}
		if len(users) > 0 {
			out = append(out, fmt.Sprintf("name: other workflows still start this one by its old name %q: %s. Those steps are skipped until you change the name there.",
				before.Name, refNames(users)))
		}
	}
	if e.hasForm(before) && !e.hasForm(after) {
		users, err := e.usersOf(ctx, after.ID, before.Name, callWorkflowStep)
		if err != nil {
			return nil, err
		}
		if len(users) > 0 {
			out = append(out, fmt.Sprintf("triggers: this workflow no longer has a form (a manual.started trigger), but other workflows call it through one: %s. Add the form again or remove those steps.",
				refNames(users)))
		}
	}
	return out, nil
}

func (e *Engine) hasForm(w Workflow) bool {
	if w.run == nil {
		return false
	}
	_, _, ok := workflow.FormTrigger(w.run)
	return ok && workflow.IsItemLess(w.run, e.catalog)
}

func refNames(refs []WorkflowRef) string {
	names := make([]string, len(refs))
	for i, r := range refs {
		names[i] = strconv.Quote(r.Name)
	}
	return strings.Join(names, ", ")
}

// callLeak is one way a call can carry private content out: the caller
// reads read and the target writes write.
type callLeak struct {
	path, workflow        string
	read, write           string
	readKnown, writeKnown bool
}

func (l callLeak) sentence(run string) string {
	src, what := "private", "public"
	if !l.readKnown {
		src = "of unknown visibility, which counts as private"
	}
	if !l.writeKnown {
		what = "of unknown visibility, which counts as public"
	}
	on := "A run"
	if run != "" {
		on = "A run on " + run
	}
	return fmt.Sprintf("%s reads %s, which is %s, and hands values to the workflow %q, which writes to %s, which is %s. "+
		"Set allow_private_to_public if content may flow there.", on, l.read, src, l.workflow, l.write, what)
}

// callLeaks judges flow f of the calling workflow against what each call's
// target writes: the values a call hands over may carry whatever the run
// read. The target's own check covers only what it reads itself, so this
// is the caller's to judge, with the caller's allow_private_to_public.
// Unknown visibility counts as private where read and public where written.
func callLeaks(vis *visibilityCache, f workflow.Flow, calls []workflow.Call, targets []*Workflow, writes func(*Workflow) []string) []callLeak {
	var out []callLeak
	for i, c := range calls {
		t := targets[i]
		if t == nil {
			continue
		}
		for _, r := range f.Reads {
			rp, rk := vis.private(r)
			if rk && !rp {
				continue
			}
			for _, w := range writes(t) {
				if strings.EqualFold(r, w) {
					continue
				}
				wp, wk := vis.private(w)
				if wk && wp {
					continue
				}
				out = append(out, callLeak{path: c.Path, workflow: c.Workflow, read: r, write: w, readKnown: rk, writeKnown: wk})
			}
		}
	}
	return out
}

// targetWrites lists what a call target's runs write (it has no item, so one
// flow).
func (e *Engine) targetWrites(t *Workflow) []string {
	var out []string
	for _, f := range workflow.Repositories(t.run, e.catalog) {
		out = append(out, f.Writes...)
	}
	return out
}

// callRepos maps the repositories the targets name, beside repos (the
// caller's), for the visibility checks; one that does not resolve stays out
// and counts as of unknown visibility.
func (e *Engine) callRepos(ctx context.Context, repos map[string]forge.Repository, targets []*Workflow) (map[string]forge.Repository, error) {
	out := maps.Clone(repos)
	if out == nil {
		out = map[string]forge.Repository{}
	}
	for _, t := range targets {
		if t == nil {
			continue
		}
		tr, _, _, err := e.resolveRepositories(ctx, t.run, false)
		if err != nil {
			return nil, err
		}
		for k, r := range tr {
			if _, ok := out[k]; !ok {
				out[k] = r
			}
		}
	}
	return out, nil
}

// checkCallVisibility is Save's visibility check of the calls of x: a run
// that reads a private repository must not hand values to a workflow that
// writes to a public one, unless x allows that.
func (e *Engine) checkCallVisibility(ctx context.Context, x *workflow.Definition, repos map[string]forge.Repository) (workflow.Problems, error) {
	if x.AllowPrivateToPublic {
		return nil, nil
	}
	calls, targets, err := e.callTargets(ctx, x)
	if err != nil || len(calls) == 0 {
		return nil, err
	}
	all, err := e.callRepos(ctx, repos, targets)
	if err != nil {
		return nil, err
	}
	vis := e.visibility(ctx, all)
	var ps workflow.Problems
	said := map[string]bool{}
	for _, f := range workflow.Repositories(x, e.catalog) {
		for _, l := range callLeaks(vis, f, calls, targets, e.targetWrites) {
			key := strings.ToLower(l.path + "|" + l.read + "|" + l.write)
			if said[key] {
				continue
			}
			said[key] = true
			ps = append(ps, workflow.Problem{Path: l.path + ".with.workflow", Message: l.sentence(f.Run)})
		}
	}
	if vis.err != nil {
		e.log.WarnContext(ctx, "engine: cannot discover repositories to check visibility", "err", vis.err)
	}
	return ps, nil
}

// callIntegrationWarnings warns, as integrationWarnings does for the
// workflow's own steps, when a run reads a private repository (or one of
// unknown visibility) and hands values to a workflow that sends to a
// service.
func (e *Engine) callIntegrationWarnings(ctx context.Context, x *workflow.Definition) ([]string, error) {
	if x.AllowPrivateToPublic {
		return nil, nil
	}
	calls, targets, err := e.callTargets(ctx, x)
	if err != nil || len(calls) == 0 {
		return nil, err
	}
	repos, _, _, err := e.resolveRepositories(ctx, x, true)
	if err != nil {
		return nil, err
	}
	vis := e.visibility(ctx, repos)
	var out []string
	said := map[string]bool{}
	for i, c := range calls {
		t := targets[i]
		if t == nil {
			continue
		}
		var names []string
		for _, u := range e.integrationUses(t.run) {
			if !slices.Contains(names, u.name) {
				names = append(names, u.name)
			}
		}
		if len(names) == 0 {
			continue
		}
		for _, f := range workflow.Repositories(x, e.catalog) {
			for _, r := range f.Reads {
				priv, known := vis.private(r)
				if known && !priv {
					continue
				}
				key := strings.ToLower(c.Path + "|" + r)
				if said[key] {
					continue
				}
				said[key] = true
				what := "private"
				if !known {
					what = "of unknown visibility"
				}
				out = append(out, fmt.Sprintf("%s: a run reads %s, which is %s, and hands values to the workflow %q, which sends to the service %s; "+
					"what it read can reach that service. Set allow_private_to_public if that is meant.", c.Path, r, what, c.Workflow, strings.Join(names, ", ")))
			}
		}
	}
	return out, nil
}

// callVisibility checks again, when the step runs, what Save checked about
// the call, with today's visibility and the target's current version: the
// sentence the step fails with, "" when it may go on. A forge that did not
// answer is an error, so the step tries again rather than fail with a wrong
// reason. A dry run hands nothing over and is not checked.
func (e *Engine) callVisibility(ctx context.Context, st *state, t *Workflow) (string, error) {
	if st.def.AllowPrivateToPublic || st.run.DryRun {
		return "", nil
	}
	writes := e.targetWrites(t)
	if len(writes) == 0 {
		return "", nil
	}
	repos, _, _, err := e.resolveRepositories(ctx, st.def, false)
	if err != nil {
		return "", err
	}
	var flow *workflow.Flow
	for _, f := range workflow.Repositories(st.def, e.catalog) {
		if r, ok := repos[strings.ToLower(f.Run)]; (ok && r.ID == st.run.RepositoryID) || (st.run.ItemLess && f.Run == "") {
			flow = &f
			break
		}
	}
	if flow == nil || len(flow.Reads) == 0 {
		return "", nil
	}
	all, err := e.callRepos(ctx, repos, []*Workflow{t})
	if err != nil {
		return "", err
	}
	vis := e.visibility(ctx, all)
	call := []workflow.Call{{Workflow: t.Name}}
	leaks := callLeaks(vis, *flow, call, []*Workflow{t}, func(*Workflow) []string { return writes })
	if len(leaks) == 0 {
		return "", nil
	}
	if vis.err != nil {
		return "", vis.err
	}
	return "The workflow was not started, since it would let private content out. " + leaks[0].sentence(flow.Run), nil
}
