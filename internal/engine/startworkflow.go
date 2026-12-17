package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// startWorkflowStep is the one step type the engine implements itself
// (steps.EngineImplemented): it starts runs, which only the engine may.
const startWorkflowStep = steps.StartWorkflow

// workflowStarted is the trigger a workflow needs to be started that way.
const workflowStarted = "workflow.started"

// startWorkflow starts the named workflow on the run's item. The target
// is looked up by name at run time; a missing, disabled or deaf target
// skips the step with a sentence instead of failing the run. The new run
// gets the target's own dedupe key (an event scope uses the parent run's
// id), so a repeat after a crash finds the run it started. It is a
// follow-up, never capped, and a run started this way cannot start
// another.
type startWorkflow struct {
	e  *Engine
	st *state
}

// Run implements steps.ActionStep.
func (s startWorkflow) Run(ctx context.Context, env steps.Env, _ *steps.Claim) (steps.Result, error) {
	e, st := s.e, s.st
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
		return steps.Result{}, steps.Skip("The workflow %q is disabled.", name)
	}
	var trig *workflow.Match
	in := &incoming{names: []string{workflowStarted}, repoID: st.run.RepositoryID, subject: st.run.Subject}
	for i := range t.run.Triggers {
		if ok, _ := matches(ctx, t.run.Triggers[i], in, nil, nil); ok {
			trig = &t.run.Triggers[i]
			break
		}
	}
	if trig == nil {
		return steps.Result{}, steps.Skip("The workflow %q has no %s trigger for this item.", name, workflowStarted)
	}
	var on int
	if err := e.o.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_repositories WHERE workflow_id = ? AND repository_id = ?`,
		t.ID, st.run.RepositoryID).Scan(&on); err != nil {
		return steps.Result{}, err
	}
	if on == 0 {
		return steps.Result{}, steps.Skip("The workflow %q does not run on this repository.", name)
	}
	if st.run.DryRun {
		return steps.Result{Preview: &steps.Preview{Kind: startWorkflowStep,
			Notes: []string{fmt.Sprintf("A real run would start the workflow %q on this item.", name)}}}, nil
	}
	item, _ := st.run.Data["item"].(map[string]any)
	scope := trig.OncePer
	if scope == "" {
		scope = t.run.OncePer
	}
	switch scope {
	case workflow.OncePerHead:
		head, _ := item["head_sha"].(string)
		scope = "head:" + head
	case workflow.OncePerEvent:
		scope = "event:" + workflowStarted + ":" + st.run.ID
	default:
		scope = "item"
	}
	repo := env.Repository
	nr := newRun{workflow: *t, repo: repo, subject: st.run.Subject, key: dedupeKey(t.ID, repo.ID, st.run.Subject, scope),
		item: item, event: normalizeMap(eventData(workflowStarted, "", item, nil, nil)), parent: st.run.ID,
		author: st.run.Author}
	note := ""
	err = e.tx(ctx, "start-workflow", func(tx *sql.Tx) error {
		var id, cur, parent string
		err := tx.QueryRowContext(ctx, `SELECT id, state, parent_run_id FROM runs WHERE dedupe_key = ?`, nr.key).Scan(&id, &cur, &parent)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		case parent == st.run.ID:
			// This step started it on an earlier try that did not get to
			// record its end.
			return nil
		default:
			// Whatever became of the run that holds this key, it was the
			// workflow's answer for this item: a follow-up never requeues a
			// failed or replaced one (a person retries or asks again).
			note = fmt.Sprintf("The workflow %q has a run for this item already.", name)
			return nil
		}
		live, err := liveRunsOf(ctx, tx, t.ID, repo.ID, st.run.Subject)
		if err != nil {
			return err
		}
		if len(live) > 0 {
			if t.run.IfRunning != workflow.IfRunningReplace {
				note = fmt.Sprintf("A run of the workflow %q on this item is in progress.", name)
				return nil
			}
			asked, err := livePeopleRunsOf(ctx, tx, t.ID, repo.ID, st.run.Subject)
			if err != nil {
				return err
			}
			if asked {
				note = fmt.Sprintf("A run of the workflow %q on this item was asked for by a person, so it was left alone.", name)
				return nil
			}
			if err := e.replaceTx(ctx, tx, live); err != nil {
				return err
			}
		}
		_, err = e.insertRunTx(ctx, tx, nr)
		return err
	})
	if err != nil {
		return steps.Result{}, err
	}
	if note != "" {
		return steps.Result{}, steps.Skip("%s", note)
	}
	e.Wake()
	return steps.Result{Note: fmt.Sprintf("Started the workflow %q.", name)}, nil
}
