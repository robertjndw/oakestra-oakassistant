package engine

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// OutcomeImported is the outcome of a run that only records that the fixed
// features handled an item before workflows replaced them.
const OutcomeImported = "imported"

// ImportPlan is what the one-off import of the fixed features writes in
// one transaction: workflows, and runs on them that carry over what the
// features were doing.
type ImportPlan struct {
	Workflows []ImportWorkflow
	Runs      []ImportRun
}

// ImportWorkflow is one workflow to create, checked like any Save.
type ImportWorkflow struct {
	Definition *workflow.Definition
	By         string
}

// ImportRun is one run to write as it stands, rows included. Steps name
// their place by step id and iteration; the engine finds the path in the
// pinned definition. A waiting run needs a row for every step before its
// open wait, since the walker starts any step it finds no row for.
type ImportRun struct {
	// Workflow indexes ImportPlan.Workflows.
	Workflow     int
	RepositoryID string
	Subject      forge.Subject
	// Scope is the last part of the dedupe key: item, head:<sha> or
	// event:<trigger id>, as triggers make it.
	Scope string
	// State is waiting, done, failed or cancelled. A cancelled run with
	// FinallyPending runs the workflow's finally steps, with Outcome,
	// Reason and EndStep as run.outcome, run.reason and run.step.
	State          string
	Outcome        string
	Reason         string
	EndStep        string
	FinallyPending bool
	Item           map[string]any
	Event          map[string]any
	Author         string
	Steps          []ImportStep
	// Events are trigger ids the run took (use start, wait or seen), so a
	// redelivered event is recognised.
	Events []ImportEvent
	// Targets are pull requests the run's steps opened.
	Targets   []ImportTarget
	CreatedAt time.Time
	EndedAt   time.Time
}

// ImportStep is one run_steps row.
type ImportStep struct {
	StepID    string
	Iteration string
	State     string
	Outcome   string
	Outputs   map[string]any
	Event     map[string]any
	// Claim is the action's claim document, nil for none.
	Claim             any
	Watch             *steps.Watch
	WatchRepositoryID string
	Deadline          time.Time
	Error             string
	Note              string
}

// ImportEvent is one run_events row.
type ImportEvent struct {
	TriggerID string
	Use       string
}

// ImportTarget is one run_targets row.
type ImportTarget struct {
	RepositoryID string
	Subject      forge.Subject
}

// ImportResult says what ImportTx wrote: the workflows by plan index, and
// how many runs it inserted (a run whose dedupe key exists is left out).
type ImportResult struct {
	Workflows []Workflow
	Runs      int
}

// ImportTx writes plan inside tx, the caller's transaction, so the import
// commits as a whole or not at all. Every workflow passes Save's checks;
// a problem fails the whole import, so callers check definitions with
// Validate first and leave out what does not pass.
func (e *Engine) ImportTx(ctx context.Context, tx *sql.Tx, plan ImportPlan) (ImportResult, error) {
	var res ImportResult
	defs := make([]*workflow.Definition, 0, len(plan.Workflows))
	for i, w := range plan.Workflows {
		chk, err := e.check(ctx, w.Definition)
		if err == nil {
			// The features' repositories are all added; nothing is added here.
			_, err = e.addRepositories(ctx, nil, &chk)
		}
		if err != nil {
			return ImportResult{}, fmt.Errorf("engine: import workflow %d (%s): %w", i, w.Definition.Name, err)
		}
		id, err := e.saveTx(ctx, tx, SaveRequest{Definition: w.Definition, By: w.By}, chk)
		if err != nil {
			return ImportResult{}, fmt.Errorf("engine: import workflow %s: %w", w.Definition.Name, err)
		}
		run, err := workflow.Expand(w.Definition, e.catalog)
		if err != nil {
			return ImportResult{}, fmt.Errorf("engine: import workflow %s: %w", w.Definition.Name, err)
		}
		res.Workflows = append(res.Workflows, Workflow{ID: id, Name: w.Definition.Name, Enabled: true, Version: 1,
			Definition: w.Definition, run: run})
		defs = append(defs, run)
	}
	for i, r := range plan.Runs {
		if r.Workflow < 0 || r.Workflow >= len(res.Workflows) {
			return ImportResult{}, fmt.Errorf("engine: import run %d names workflow %d of %d", i, r.Workflow, len(res.Workflows))
		}
		ok, err := e.importRunTx(ctx, tx, res.Workflows[r.Workflow].ID, defs[r.Workflow], r)
		if err != nil {
			return ImportResult{}, err
		}
		if ok {
			res.Runs++
		}
	}
	return res, nil
}

func (e *Engine) importRunTx(ctx context.Context, tx *sql.Tx, workflowID string, def *workflow.Definition, r ImportRun) (bool, error) {
	places := map[string]struct {
		path string
		step *workflow.Step
	}{}
	def.Walk(func(s *workflow.Step, p string) workflow.Visit {
		if s.ID != "" {
			places[s.ID] = struct {
				path string
				step *workflow.Step
			}{p, s}
		}
		return workflow.Continue
	})
	now := e.now()
	created := r.CreatedAt
	if created.IsZero() {
		created = now
	}
	var ended, finished any
	if r.State != StateWaiting && r.State != StateRunning {
		at := r.EndedAt
		if at.IsZero() {
			at = now
		}
		ended = store.Millis(at)
	}
	finallyState := ""
	if r.FinallyPending {
		finallyState = finallyPending
	}
	data, err := encodeJSON(map[string]any{"item": r.Item, "event": r.Event})
	if err != nil {
		return false, err
	}
	id := store.NewIDAt(store.PrefixRun, now)
	res, err := tx.ExecContext(ctx, `INSERT INTO runs (id, workflow_id, version, repository_id, item_kind, item_number, dedupe_key,
		state, finally_state, cond_state, data, automatic, author, outcome, reason, end_step, imported, created_at, updated_at, ended_at)
		VALUES (?, ?, 1, ?, ?, ?, ?, ?, ?, 'yes', ?, 0, ?, ?, ?, ?, 1, ?, ?, ?)
		ON CONFLICT (dedupe_key) DO NOTHING`,
		id, workflowID, r.RepositoryID, kindOf(r.Subject), r.Subject.Number, dedupeKey(workflowID, r.RepositoryID, r.Subject, r.Scope),
		r.State, finallyState, data, clipText(r.Author, 100), r.Outcome, clipText(r.Reason, 1000), r.EndStep,
		store.Millis(created), store.Millis(now), ended)
	if err != nil {
		return false, fmt.Errorf("engine: import run: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	// Rows are started one millisecond apart in plan order: the walker and
	// the run page read them in the order they started.
	for i, s := range r.Steps {
		pl, ok := places[s.StepID]
		if !ok {
			return false, fmt.Errorf("engine: import run: the workflow has no step %q", s.StepID)
		}
		at := created.Add(time.Duration(i) * time.Millisecond)
		finished = nil
		if terminal(s.State) {
			finished = store.Millis(at)
		}
		outputs := s.Outputs
		if outputs == nil {
			outputs = map[string]any{}
		}
		event := s.Event
		if event == nil {
			event = map[string]any{}
		}
		claim := ""
		if s.Claim != nil {
			if claim, err = encodeJSON(s.Claim); err != nil {
				return false, err
			}
		}
		watch := "{}"
		if s.Watch != nil {
			if watch, err = encodeJSON(watchRec{Watch: *s.Watch, RepositoryID: s.WatchRepositoryID}); err != nil {
				return false, err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO run_steps (id, run_id, path, iteration, step_id, kind, uses, state, outcome,
			outputs, event, claim, watch, error, note, deadline, started_at, finished_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			store.NewIDAt(store.PrefixRunStep, at), id, pl.path, s.Iteration, s.StepID, rowKind(pl.step), pl.step.Uses, s.State,
			s.Outcome, mustJSON(outputs), mustJSON(event), claim, watch, s.Error, clipText(s.Note, maxStepNote),
			optMillis(s.Deadline), store.Millis(at), finished, store.Millis(now)); err != nil {
			return false, fmt.Errorf("engine: import step %s: %w", s.StepID, err)
		}
	}
	for _, ev := range r.Events {
		if _, err := tx.ExecContext(ctx, `INSERT INTO run_events (run_id, trigger_id, use, created_at) VALUES (?, ?, ?, ?)
			ON CONFLICT DO NOTHING`, id, ev.TriggerID, ev.Use, store.Millis(now)); err != nil {
			return false, err
		}
	}
	for _, t := range r.Targets {
		if _, err := tx.ExecContext(ctx, `INSERT INTO run_targets (run_id, repository_id, item_kind, item_number) VALUES (?, ?, ?, ?)
			ON CONFLICT DO NOTHING`, id, t.RepositoryID, kindOf(t.Subject), t.Subject.Number); err != nil {
			return false, err
		}
	}
	return true, nil
}
