package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// The walker reads a run's rows against its pinned definition and finds
// the next thing to do. It holds no state of its own between advances:
// everything comes from the rows, which is what makes a restart resume
// exactly where the last advance left off. Walking from the first step
// every time also rebuilds the template data (steps.<id>, loop.*) the same
// way each time, so a step's inputs after a restart are the inputs it had
// before.

// move is what the walker found: the list is done, the run must wait (until
// a time, or until something wakes it), or a transition fn is due.
type move struct {
	done  bool
	block bool
	until time.Time
	fn    func(ctx context.Context) error
}

// errBlocked from a move's fn says nothing changed (a job still running),
// so the advance stops instead of walking again.
var errBlocked = errors.New("engine: blocked")

type loopCtx struct {
	index    int
	previous map[string]any
}

type walker struct {
	e   *Engine
	st  *state
	now time.Time
	// finally is set while walking the finally list.
	finally bool
	// replay only collects records and stops at the first step that is
	// not finished (descending into running repeats).
	replay  bool
	stopped bool
	steps   map[string]any
	// target, when set, stops the walk at that row and keeps what the step
	// saw there (found): the job API's Prepare needs a step's inputs as
	// they were when the step started.
	target *rowKey
	found  *found
}

type found struct {
	step *workflow.Step
	path string
	iter string
	loop *loopCtx
	data map[string]any
}

func newWalker(e *Engine, st *state) *walker {
	return &walker{e: e, st: st, now: e.now(), steps: map[string]any{}}
}

// data is the template data at the walker's position.
func (w *walker) data(loop *loopCtx) map[string]any {
	d := map[string]any{"item": w.st.run.Data["item"], "event": w.st.run.Data["event"], "steps": maps.Clone(w.steps)}
	if loop != nil {
		d["loop"] = map[string]any{"index": int64(loop.index), "previous": maps.Clone(loop.previous)}
	}
	if w.finally {
		d["run"] = runMap(w.st.run)
	}
	return d
}

func joinIter(iter string, i int) string {
	if iter == "" {
		return strconv.Itoa(i)
	}
	return iter + "." + strconv.Itoa(i)
}

func (w *walker) list(list []workflow.Step, base, iter string, loop *loopCtx) move {
	for i := range list {
		s := &list[i]
		p := fmt.Sprintf("%s[%d]", base, i)
		k := rowKey{p, iter}
		if w.target != nil && *w.target == k {
			w.found = &found{step: s, path: p, iter: iter, loop: loop, data: w.data(loop)}
			w.stopped = true
			return move{done: true}
		}
		row := w.st.rows[k]
		switch {
		case row != nil && terminal(row.State):
			if mv := w.finished(s, p, iter, row); mv != nil {
				return *mv
			}
			continue
		case row != nil && row.Kind == kindRepeat:
			return w.repeat(s, p, iter, row, loop)
		case w.replay:
			w.stopped = true
			return move{done: true}
		case row != nil:
			return w.live(s, p, iter, row, loop)
		}
		return w.start(s, p, iter, loop)
	}
	return move{done: true}
}

// finished records a finished row. In a live run's main list it also
// re-applies what the row means for the run (a failure, an end, a timeout
// that ends the run); the transitions that wrote those rows end the run in
// the same transaction, so this only matters for a row a retry left.
func (w *walker) finished(s *workflow.Step, p, iter string, row *stepRow) *move {
	if row.Kind == kindRepeat {
		w.replayRepeat(s, p, iter, row)
	}
	if s.ID != "" && row.State != stepCancelled {
		w.steps[s.ID] = record(row)
	}
	if w.finally || w.replay {
		return nil
	}
	label := stepLabel(s)
	switch {
	case row.State == stepCancelled:
		w.e.log.Warn("engine: a live run has a cancelled step; waiting for a retry", "run", w.st.run.ID, "step", label)
		return &move{block: true}
	case row.State == StateFailed && s.OnFailure != workflow.OnFailureContinue:
		reason := row.Error
		if reason == "" {
			reason = fmt.Sprintf("The step %s failed.", label)
		}
		return w.endMove(ending{state: StateFailed, outcome: StateFailed, reason: reason, step: s.ID, row: row.ID})
	case row.Kind == kindEnd && row.State == StateDone:
		return w.endMove(w.endOf(s, row))
	case row.Kind == kindWait && row.Outcome == workflow.OutcomeTimeout && s.Wait.OnTimeout != workflow.OnTimeoutContinue:
		return w.endMove(timeoutEnding(s, row))
	}
	return nil
}

func (w *walker) endMove(end ending) *move {
	st := w.st
	return &move{fn: func(ctx context.Context) error {
		return w.e.endRun(ctx, st, []string{StateRunning, StateWaiting}, end)
	}}
}

// replayRepeat collects the records of a finished (or cancelled) repeat's
// iterations, so steps after it read its steps as their last iteration.
func (w *walker) replayRepeat(s *workflow.Step, p, iter string, row *stepRow) {
	n := -1
	if row.State == StateDone {
		if v, ok := row.Outputs["iterations"].(int64); ok {
			n = int(v)
		}
	}
	saveReplay, saveStopped := w.replay, w.stopped
	var prev map[string]any
	for i := 0; n < 0 || i < n; i++ {
		ci := joinIter(iter, i)
		if n < 0 && !w.hasIteration(p, ci) {
			break
		}
		w.replay, w.stopped = true, false
		w.list(s.Repeat.Steps, p+".repeat.steps", ci, &loopCtx{index: i, previous: prev})
		prev = w.childRecords(s.Repeat.Steps)
	}
	w.replay, w.stopped = saveReplay, saveStopped
}

func (w *walker) hasIteration(p, iter string) bool {
	prefix := p + ".repeat.steps["
	for i := range w.st.list {
		r := &w.st.list[i]
		if strings.HasPrefix(r.Path, prefix) && (r.Iteration == iter || strings.HasPrefix(r.Iteration, iter+".")) {
			return true
		}
	}
	return false
}

// childRecords are the records of every step with an id inside list, at
// any depth: what loop.previous reads in the next iteration.
func (w *walker) childRecords(list []workflow.Step) map[string]any {
	out := map[string]any{}
	var visit func([]workflow.Step)
	visit = func(l []workflow.Step) {
		for i := range l {
			if id := l[i].ID; id != "" {
				if rec, ok := w.steps[id]; ok {
					out[id] = rec
				}
			}
			if l[i].Repeat != nil {
				visit(l[i].Repeat.Steps)
			}
		}
	}
	visit(list)
	return out
}

func (w *walker) live(s *workflow.Step, p, iter string, row *stepRow, loop *loopCtx) move {
	st := w.st
	finally := w.finally
	switch row.Kind {
	case kindWait:
		if w.now.Before(row.Deadline) {
			return move{block: true, until: row.Deadline}
		}
		return move{fn: func(ctx context.Context) error { return w.e.timeoutWait(ctx, st, s, row) }}
	case kindUses:
		data := w.data(loop)
		if w.e.catalogKind(s.Uses) == workflow.KindAgent {
			return move{fn: func(ctx context.Context) error {
				return w.e.checkAgent(ctx, st, s, row, data, loop, finally)
			}}
		}
		if row.NextAt.After(w.now) {
			return move{block: true, until: row.NextAt}
		}
		return move{fn: func(ctx context.Context) error {
			return w.e.runAction(ctx, st, s, row, data, loop, finally)
		}}
	}
	w.e.log.Warn("engine: a step row of an unknown kind is live", "run", st.run.ID, "path", p, "kind", row.Kind)
	return move{block: true}
}

func (w *walker) start(s *workflow.Step, p, iter string, loop *loopCtx) move {
	st, finally := w.st, w.finally
	data := w.data(loop)
	label := stepLabel(s)
	if s.If != nil {
		ok, err := workflow.Evaluate(s.If, data, nil)
		if err != nil {
			w.e.log.Warn("engine: a step's condition could not be checked", "run", st.run.ID, "step", label, "err", err)
			return w.failMove(s, p, iter, fmt.Sprintf("The condition of the step %s could not be checked.", label))
		}
		switch {
		case s.SwitchedOff():
			return w.skipMove(s, p, iter, SkipSwitchedOff)
		case !ok:
			return w.skipMove(s, p, iter, SkipCondition)
		}
	}
	switch {
	case s.Uses != "":
		typ, ok := w.e.catalog.Step(s.Uses)
		if !ok {
			return w.failMove(s, p, iter, fmt.Sprintf("The step type %s is not available on this server.", s.Uses))
		}
		inputs, err := workflow.ResolveInputs(typ, s.With, data)
		if miss, ok := errors.AsType[*workflow.MissingError](err); ok {
			return w.skipMove(s, p, iter, missingReason(miss))
		}
		if err != nil {
			w.e.log.Warn("engine: a step's inputs could not be resolved", "run", st.run.ID, "step", label, "err", err)
			return w.failMove(s, p, iter, fmt.Sprintf("The inputs of the step %s could not be resolved.", label))
		}
		return move{fn: func(ctx context.Context) error {
			return w.e.startUses(ctx, st, s, p, iter, typ, inputs, finally)
		}}
	case s.Wait != nil:
		if st.run.DryRun {
			return move{fn: func(ctx context.Context) error { return w.e.dryRunWait(ctx, st, s) }}
		}
		return move{fn: func(ctx context.Context) error { return w.e.openWait(ctx, st, s, p, iter) }}
	case s.Repeat != nil:
		return move{fn: func(ctx context.Context) error {
			_, err := w.e.insertRow(ctx, st, finally, newRow{step: s, path: p, iter: iter, kind: kindRepeat, state: StateRunning})
			return err
		}}
	case s.End != nil:
		end := w.endOf(s, nil)
		return move{fn: func(ctx context.Context) error { return w.e.endStep(ctx, st, s, p, iter, end) }}
	}
	return w.failMove(s, p, iter, fmt.Sprintf("The step %s has nothing to do.", label))
}

// Why a step whose if is false was skipped: the settings switched it off
// for every run, or the run's data did not meet its condition this time.
const (
	SkipSwitchedOff = "It is switched off in the workflow's settings."
	SkipCondition   = "Its condition did not hold."
)

func (w *walker) skipMove(s *workflow.Step, p, iter, reason string) move {
	st, finally := w.st, w.finally
	return move{fn: func(ctx context.Context) error {
		_, err := w.e.insertRow(ctx, st, finally, newRow{step: s, path: p, iter: iter, kind: rowKind(s), state: StateSkipped, err: reason})
		return err
	}}
}

// failMove fails the run over a step that cannot even start (in finally,
// the step is only recorded as failed).
func (w *walker) failMove(s *workflow.Step, p, iter, reason string) move {
	st, finally := w.st, w.finally
	return move{fn: func(ctx context.Context) error {
		return w.e.failUnstarted(ctx, st, s, p, iter, reason, finally)
	}}
}

// endOf is how an end step ends the run; row is its row once written.
func (w *walker) endOf(s *workflow.Step, row *stepRow) ending {
	reason := ""
	if s.End.Reason != "" {
		if v, err := workflow.Render(s.End.Reason, w.data(nil)); err == nil {
			reason, _ = v.(string)
		}
	}
	end := ending{state: s.End.State, outcome: s.End.Outcome, reason: reason, step: s.ID}
	if row != nil {
		end.row = row.ID
	}
	return end
}

func timeoutEnding(s *workflow.Step, row *stepRow) ending {
	return ending{state: StateCancelled, outcome: workflow.OutcomeTimeout, step: s.ID, row: row.ID,
		reason: fmt.Sprintf("Nothing it waited for happened within %s.", time.Duration(s.Wait.Timeout).String())}
}

// repeat walks a running repeat's iterations from the first: finished ones
// only add their records, the first unfinished one is where the run is.
// After a finished iteration until decides whether it was the last.
func (w *walker) repeat(s *workflow.Step, p, iter string, row *stepRow, loop *loopCtx) move {
	_ = loop
	st, finally := w.st, w.finally
	r := s.Repeat
	var prev map[string]any
	for i := 0; ; i++ {
		cur := &loopCtx{index: i, previous: prev}
		mv := w.list(r.Steps, p+".repeat.steps", joinIter(iter, i), cur)
		if !mv.done || w.stopped {
			return mv
		}
		outcome := ""
		if r.Until != nil {
			ok, err := workflow.Evaluate(r.Until, w.data(cur), nil)
			if err != nil {
				w.e.log.Warn("engine: a repeat's until could not be checked", "run", st.run.ID, "step", s.ID, "err", err)
				reason := fmt.Sprintf("The until condition of the repeat %s could not be checked.", s.ID)
				return move{fn: func(ctx context.Context) error { return w.e.failRow(ctx, st, s, row, reason, finally) }}
			}
			if ok {
				outcome = workflow.OutcomeUntil
			}
		}
		if outcome == "" && i+1 >= r.Max {
			outcome = workflow.OutcomeMax
		}
		if outcome != "" {
			if w.replay {
				w.stopped = true
				return move{done: true}
			}
			n := i + 1
			return move{fn: func(ctx context.Context) error { return w.e.finishRepeat(ctx, st, row, outcome, n, finally) }}
		}
		prev = w.childRecords(r.Steps)
	}
}

func missingReason(m *workflow.MissingError) string {
	if m.Skipped {
		return fmt.Sprintf("It needs %s, which is missing because the step %s was skipped.", m.Path, m.Step)
	}
	return fmt.Sprintf("It needs %s, which has no value.", m.Path)
}

func stepLabel(s *workflow.Step) string {
	switch {
	case s.ID != "":
		return s.ID
	case s.Uses != "":
		return s.Uses
	}
	return "without an id"
}

func rowKind(s *workflow.Step) string {
	switch {
	case s.Wait != nil:
		return kindWait
	case s.Repeat != nil:
		return kindRepeat
	case s.End != nil:
		return kindEnd
	}
	return kindUses
}

func (e *Engine) catalogKind(uses string) string {
	if t, ok := e.catalog.Step(uses); ok {
		return t.Kind
	}
	return ""
}
