package engine

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// blockedRecheck is how long a run that waits for something without a
// time of its own (a job) sleeps before the tick reads it again anyway:
// JobEnded is only a hint, and a lost hint must not strand the run.
const blockedRecheck = time.Minute

// runBackoff is how long a run whose advance failed (storage trouble, a
// forge that cannot be reached for its Env) waits before the next try, so
// it does not take every tick from the others.
const runBackoff = 30 * time.Second

// stuckLimit is how long a run may be kept from advancing by trouble that
// will not pass by itself before its current step fails, which frees its
// flood-cap slot and lets an admin retry it once the trouble is fixed.
const stuckLimit = 24 * time.Hour

func (e *Engine) advanceLogged(ctx context.Context, id string) {
	err := e.advance(ctx, id)
	if ctx.Err() != nil {
		return
	}
	if err == nil {
		if _, err := e.o.DB.ExecContext(ctx, `UPDATE runs SET problem = '', problem_since = NULL WHERE id = ? AND problem != ''`, id); err != nil {
			e.log.Warn("engine: cannot clear a run's problem", "run", id, "err", err)
		}
		return
	}
	e.log.Warn("engine: cannot advance run; trying again later", "run", id, "err", err)
	if msg, ok := stuckReason(err); ok {
		if gaveUp, err := e.stuck(ctx, id, msg); err != nil {
			e.log.Warn("engine: cannot record a run's problem", "run", id, "err", err)
		} else if gaveUp {
			return
		}
	}
	e.at("db:backoff")
	if _, err := e.o.DB.ExecContext(ctx, `UPDATE runs SET next_at = ?, `+bumpRun+` WHERE id = ?`,
		store.Millis(e.now().Add(runBackoff)), store.Millis(e.now()), id); err != nil {
		e.log.Warn("engine: cannot record run backoff", "run", id, "err", err)
	}
}

// stuckReason is the sentence for trouble that keeps a run from advancing
// and will not pass by itself; transient trouble and storage errors have
// none and only delay the run.
func stuckReason(err error) (string, bool) {
	if s, ok := errors.AsType[*stuckError](err); ok {
		return s.msg, true
	}
	return forge.ConnectionProblem(err)
}

// stuck shows msg on the run, and once the run has been stuck longer than
// stuckLimit fails its current step with it. It reports whether it did.
func (e *Engine) stuck(ctx context.Context, id, msg string) (bool, error) {
	now := e.now()
	var since sql.NullInt64
	if err := e.o.DB.QueryRowContext(ctx, `UPDATE runs SET problem = ?, problem_since = COALESCE(problem_since, ?)
		WHERE id = ? RETURNING problem_since`, clipText(msg, 1000), store.Millis(now), id).Scan(&since); err != nil {
		return false, err
	}
	if !since.Valid || now.Sub(store.FromMillis(since.Int64)) < stuckLimit {
		return false, nil
	}
	st, err := e.loadState(ctx, id)
	if err != nil {
		return false, err
	}
	reason := strings.TrimSuffix(msg, ".") + ". The run could not go on for a day, so the step failed; retry it once that is fixed."
	if _, err := e.o.DB.ExecContext(ctx, `UPDATE runs SET problem = '', problem_since = NULL WHERE id = ?`, id); err != nil {
		return false, err
	}
	finally := !st.run.Live()
	for i := range st.list {
		row := &st.list[i]
		if row.State != StateRunning || row.Kind != kindUses || strings.HasPrefix(row.Path, "finally") != finally {
			continue
		}
		if s := stepAt(st.def, row.Path); s != nil {
			return true, e.failRow(ctx, st, s, row, reason, finally)
		}
	}
	if !st.run.Live() {
		return false, nil
	}
	return true, e.endRun(ctx, st, []string{StateRunning}, ending{state: StateFailed, outcome: StateFailed, reason: reason})
}

// advance takes a run as far as it can go now: each pass reads the run's
// rows, finds the next move and makes it, until the run must wait or ends.
func (e *Engine) advance(ctx context.Context, id string) error {
	for range maxMovesPerAdvance {
		st, err := e.loadState(ctx, id)
		if err != nil {
			return err
		}
		mv := e.next(st)
		switch {
		case mv.fn != nil:
			err := mv.fn(ctx)
			if errors.Is(err, errBlocked) {
				return e.park(ctx, st, time.Time{})
			}
			if errors.Is(err, errLost) {
				// A guard found the run changed under the move; read it again.
				continue
			}
			if err != nil {
				return err
			}
		case mv.block:
			return e.park(ctx, st, mv.until)
		default:
			return nil
		}
	}
	// More to do than one advance may take; the next tick goes on.
	e.Wake()
	return nil
}

// next is the run's next move.
func (e *Engine) next(st *state) move {
	w := newWalker(e, st)
	r := st.run
	switch {
	case r.Live():
		if r.CondState == "" {
			return move{fn: func(ctx context.Context) error { return e.decideCondition(ctx, st) }}
		}
		mv := w.list(st.def.Steps, "steps", "", nil)
		if mv.done {
			return *w.endMove(ending{state: StateDone, outcome: StateDone})
		}
		return mv
	case r.FinallyState == finallyPending:
		w.replay = true
		w.list(st.def.Steps, "steps", "", nil)
		w.replay, w.stopped, w.finally = false, false, true
		mv := w.list(st.def.Finally, "finally", "", nil)
		if mv.done {
			return move{fn: func(ctx context.Context) error { return e.finishFinally(ctx, st) }}
		}
		return mv
	}
	return move{}
}

// park records when the tick must look at the run again: until, or
// blockedRecheck from now when only a wake-up can move it.
func (e *Engine) park(ctx context.Context, st *state, until time.Time) error {
	if until.IsZero() {
		until = e.now().Add(blockedRecheck)
	}
	if !st.run.NextAt.IsZero() && store.Millis(st.run.NextAt) == store.Millis(until) {
		return nil
	}
	e.at("db:park")
	// Guarded by updated_at, which every other change of the run bumps: a
	// wake-up that came after this advance read the run must not be
	// parked away.
	_, err := e.o.DB.ExecContext(ctx, `UPDATE runs SET next_at = ? WHERE id = ? AND updated_at = ?`,
		store.Millis(until), st.run.ID, store.Millis(st.run.UpdatedAt))
	return err
}

// bumpRun sets runs.updated_at so that it always grows, even twice in one
// millisecond: park relies on every change being visible in it.
const bumpRun = `updated_at = MAX(updated_at + 1, ?)`

// touch makes a run due at once, after something outside the tick moved
// it (a job ended, an event was taken).
func (e *Engine) touch(ctx context.Context, runID string) {
	if _, err := e.o.DB.ExecContext(ctx, `UPDATE runs SET next_at = NULL, `+bumpRun+` WHERE id = ?`,
		store.Millis(e.now()), runID); err != nil {
		e.log.Warn("engine: cannot wake run", "run", runID, "err", err)
	}
	e.Wake()
}
