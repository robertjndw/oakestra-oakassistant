package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// MaxAnswerNote bounds the note an admin gives with a dashboard answer, in
// characters.
const MaxAnswerNote = 1000

// AnswerRequest is an admin's answer to a dashboard case of a run's open
// wait: the wait's step id, the case's name, an optional note and who
// answered (event.by).
type AnswerRequest struct {
	RunID string
	Step  string
	Case  string
	Note  string
	By    string
}

// AnswerError says an answer names no case of the run's workflow that the
// dashboard can answer; Msg is a sentence for people. It is the request
// that is wrong, not the run's state, so asking again changes nothing.
type AnswerError struct{ Msg string }

func (e *AnswerError) Error() string { return e.Msg }

// Answer ends the run's open wait at req.Step with req.Case, one of its
// cases on workflow.EventDashboardAnswered, as if that event had arrived:
// the case's name becomes steps.<id>.outcome and the event (by, note)
// steps.<id>.event. It is taken in one guarded transaction only while that
// wait waits and before its deadline, under a trigger id of the wait's row,
// so a cancel or a timeout beats a late answer and two answers give one
// outcome. A wait that no longer waits is a *StateError.
func (e *Engine) Answer(ctx context.Context, req AnswerRequest) (Run, error) {
	st, err := e.loadState(ctx, req.RunID)
	if err != nil {
		return Run{}, err
	}
	s := st.def.StepByID(req.Step)
	if s == nil || s.Wait == nil {
		return Run{}, &AnswerError{Msg: fmt.Sprintf("The run's workflow has no wait %s.", clipText(req.Step, 64))}
	}
	cases := s.Wait.DashboardCases()
	switch {
	case len(cases) == 0:
		return Run{}, &AnswerError{Msg: fmt.Sprintf("The wait %s takes no answer from the dashboard.", s.ID)}
	case !slices.Contains(cases, req.Case):
		return Run{}, &AnswerError{Msg: fmt.Sprintf("%q is not a case of the wait %s that the dashboard answers; it takes %s.",
			clipText(req.Case, 64), s.ID, strings.Join(cases, ", "))}
	}
	if utf8.RuneCountInString(req.Note) > MaxAnswerNote {
		return Run{}, &AnswerError{Msg: fmt.Sprintf("The note may be at most %d characters.", MaxAnswerNote)}
	}
	if !st.run.Live() {
		return Run{}, &StateError{Msg: fmt.Sprintf("The run has ended already (%s).", st.run.State)}
	}
	var row *stepRow
	for i := range st.list {
		r := &st.list[i]
		if r.Kind == kindWait && r.StepID == s.ID && r.State == StateWaiting {
			row = r
		}
	}
	if st.run.State != StateWaiting || row == nil {
		return Run{}, &StateError{Msg: fmt.Sprintf("The run does not wait at %s now.", s.ID)}
	}
	if !e.now().Before(row.Deadline) {
		return Run{}, &StateError{Msg: fmt.Sprintf("The wait %s has timed out.", s.ID)}
	}
	rec := watchedRecord(st, workflow.EventDashboardAnswered, "")
	if st.run.ItemLess {
		// A run without an item has none to name; an empty one would read
		// as an item with every field missing.
		delete(rec, "item")
	}
	if by := strings.TrimSpace(req.By); by != "" {
		rec["by"] = clipText(by, 100)
	}
	if note := strings.TrimSpace(req.Note); note != "" {
		rec["note"] = note
	}
	taken, err := e.consumeWaitBefore(ctx, st, row, req.Case, rec, "dashboard:"+row.ID, nil, true)
	if errors.Is(err, errLost) || err == nil && !taken {
		return Run{}, &StateError{Msg: fmt.Sprintf("The run no longer waits at %s: it was answered, timed out or cancelled meanwhile.", s.ID)}
	}
	if err != nil {
		return Run{}, err
	}
	return getRun(ctx, e.o.DB, req.RunID)
}
