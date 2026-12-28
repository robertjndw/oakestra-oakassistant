package engine

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers"
)

const delayFlow = `name: Cool down
triggers: [{id: alerts, event: webhook.received}]
steps:
  - {id: cool_down, delay: 2h}
  - {id: open, uses: forge.open_issue, if: {field: steps.cool_down.outcome, is: elapsed}, with: {repository: 'fake:oak/app', title: 'Still {{ event.body.msg }}'}}
`

const approvalFlow = `name: Approve
triggers: [{id: alerts, event: webhook.received}]
steps:
  - id: approve
    wait:
      message: 'Open an issue for {{ event.body.msg }}?'
      timeout: 2d
      for: {approved: [{event: dashboard.answered}], rejected: [{event: dashboard.answered}]}
  - {id: open, uses: forge.open_issue, if: {field: steps.approve.outcome, is: approved}, with: {repository: 'fake:oak/app', title: 'Approved by {{ steps.approve.event.by }}', body: '{{ steps.approve.event.note }}'}}
`

// startHook starts one run of an item-less workflow saved from src, as a
// webhook delivery does.
func (h *harness) startHook(src string) string {
	h.t.Helper()
	wf := h.saveItemLess(src)
	res, err := h.hookStart(wf, "delivery:1")
	if err != nil || res.Status != triggers.StatusStarted {
		h.t.Fatalf("start = %+v, %v", res, err)
	}
	return res.RunID
}

func (h *harness) answer(req AnswerRequest) (Run, error) {
	h.t.Helper()
	var run Run
	var aerr error
	h.do(func(e *Engine) error {
		run, aerr = e.Answer(h.t.Context(), req)
		return nil
	})
	return run, aerr
}

func TestDelayResumesAfterItsTimeAcrossARestart(t *testing.T) {
	h := newHarness(t)
	id := h.startHook(delayFlow)
	h.settle()
	run := h.wantRun(id, StateRunning, "")
	rows := h.stepRows(id, "cool_down")
	if len(rows) != 1 || rows[0].Kind != kindDelay || rows[0].State != StateWaiting || !rows[0].Deadline.Equal(h.clock.Now().Add(2*time.Hour)) {
		t.Fatalf("delay rows = %+v", rows)
	}
	// Parked until the deadline: no worker holds it, the tick skips it.
	if !run.NextAt.Equal(rows[0].Deadline) {
		t.Errorf("next_at = %v, want the delay's deadline %v", run.NextAt, rows[0].Deadline)
	}
	h.clock.Advance(time.Hour)
	h.settle()
	if h.callCount("forge.open_issue") != 0 {
		t.Fatal("the step after the delay ran before its time")
	}
	h.rebuild()
	h.clock.Advance(time.Hour)
	h.settle()
	h.wantRun(id, StateDone, StateDone)
	rows = h.stepRows(id, "cool_down")
	if rows[0].State != StateDone || rows[0].Outcome != "elapsed" {
		t.Fatalf("delay row = %+v", rows[0])
	}
	if h.callCount("forge.open_issue") != 1 {
		t.Fatalf("open_issue ran %d times", h.callCount("forge.open_issue"))
	}
}

func TestDelayKeepsTheRunRunningForTheCaps(t *testing.T) {
	h := newHarness(t)
	id := h.startHook(delayFlow)
	h.settle()
	// A run in a delay is running, not waiting: a delay first would
	// otherwise make every capped trigger free to pile up runs that all
	// wake at once.
	h.wantRun(id, StateRunning, "")
	var n int
	if err := h.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM runs WHERE state = 'running'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("running runs = %d, %v", n, err)
	}
}

func TestDelayIsCancelledAndRetriedFromTheStart(t *testing.T) {
	h := newHarness(t)
	id := h.startHook(delayFlow)
	h.settle()
	if _, err := h.e.Cancel(t.Context(), id, "admin"); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(3 * time.Hour)
	h.settle()
	run := h.wantRun(id, StateCancelled, StateCancelled)
	if run.EndStep != "cool_down" || h.callCount("forge.open_issue") != 0 {
		t.Fatalf("end step %q, open_issue calls %d", run.EndStep, h.callCount("forge.open_issue"))
	}
	if rows := h.stepRows(id, "cool_down"); rows[0].State != stepCancelled {
		t.Fatalf("delay row = %+v", rows[0])
	}
	if _, err := h.e.Retry(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	h.settle()
	rows := h.stepRows(id, "cool_down")
	if len(rows) != 1 || rows[0].State != StateWaiting || !rows[0].Deadline.Equal(h.clock.Now().Add(2*time.Hour)) {
		t.Fatalf("retried delay = %+v", rows)
	}
	h.clock.Advance(2 * time.Hour)
	h.settle()
	h.wantRun(id, StateDone, StateDone)
}

func TestDelayFinishLosesAgainstACancel(t *testing.T) {
	h := newHarness(t)
	id := h.startHook(delayFlow)
	h.settle()
	h.clock.Advance(2 * time.Hour)
	// The tick read the run before the cancel committed: its move must
	// change nothing.
	st, err := h.e.loadState(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.e.Cancel(t.Context(), id, "admin"); err != nil {
		t.Fatal(err)
	}
	row := st.rows[rowKey{"steps[0]", ""}]
	if err := h.e.finishDelay(t.Context(), st, row); !errors.Is(err, errLost) {
		t.Fatalf("finish after a cancel = %v, want errLost", err)
	}
	h.settle()
	h.wantRun(id, StateCancelled, StateCancelled)
}

func TestDelayInADryRunPassesWithANote(t *testing.T) {
	h := newHarness(t)
	wf := h.saveItemLess(delayFlow)
	res, err := h.e.TriggerHost().Start(t.Context(), triggers.Start{WorkflowID: wf.ID, TriggerKey: "alerts", Event: "webhook.received",
		Scope: "dry:1", Fields: map[string]any{"body": map[string]any{"msg": "disk full"}}, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.wantRun(res.RunID, StateDone, StateDone)
	rows := h.stepRows(res.RunID, "cool_down")
	if len(rows) != 1 || rows[0].State != StateDone || rows[0].Outcome != "elapsed" || !strings.Contains(rows[0].Note, "pause here for 2 hours") {
		t.Fatalf("dry-run delay = %+v", rows)
	}
	if h.callCount("forge.open_issue") != 1 {
		t.Fatal("the step after the delay did not preview")
	}
}

func TestAnswerEndsTheWaitOnce(t *testing.T) {
	h := newHarness(t)
	id := h.startHook(approvalFlow)
	h.settle()
	h.wantRun(id, StateWaiting, "")
	rows := h.stepRows(id, "approve")
	var in struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rows[0].Inputs, &in); err != nil || in.Message != "Open an issue for disk full?" {
		t.Fatalf("stored message = %s, %v", rows[0].Inputs, err)
	}
	run, err := h.answer(AnswerRequest{RunID: id, Step: "approve", Case: "approved", Note: "  looks real  ", By: "alice"})
	if err != nil || run.State != StateRunning {
		t.Fatalf("answer = %+v, %v", run, err)
	}
	// A second click, whichever case, finds the wait answered.
	if _, err := h.answer(AnswerRequest{RunID: id, Step: "approve", Case: "rejected", By: "bob"}); !isStateError(err) {
		t.Fatalf("second answer = %v, want a state error", err)
	}
	h.settle()
	h.wantRun(id, StateDone, StateDone)
	rows = h.stepRows(id, "approve")
	ev := rows[0].Event
	if _, has := ev["item"]; has || rows[0].Outcome != "approved" || ev["name"] != "dashboard.answered" || ev["by"] != "alice" || ev["note"] != "looks real" {
		t.Fatalf("wait row = %+v", rows[0])
	}
	var got map[string]any
	for _, env := range h.ran {
		if env.Step.ID == "open" {
			got = env.Inputs
		}
	}
	if got["title"] != "Approved by alice" || got["body"] != "looks real" {
		t.Fatalf("open_issue inputs = %v", got)
	}
	var n int
	if err := h.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM run_events WHERE run_id = ? AND use = 'wait'`, id).Scan(&n); err != nil || n != 1 {
		t.Fatalf("taken events = %d, %v", n, err)
	}
}

func TestAnswerSurvivesACrash(t *testing.T) {
	h := newHarness(t)
	id := h.startHook(approvalFlow)
	h.settle()
	crashed := false
	h.hook = func(p string) {
		if p == "db:consume-wait" && !crashed {
			crashed = true
			panic(crash{point: p})
		}
	}
	h.rebuild()
	if _, err := h.answer(AnswerRequest{RunID: id, Step: "approve", Case: "rejected", By: "alice"}); err != nil || !crashed {
		t.Fatalf("answer after a crash = %v (crashed %v)", err, crashed)
	}
	h.hook = nil
	h.rebuild()
	h.settle()
	h.wantRun(id, StateDone, StateDone)
	if h.callCount("forge.open_issue") != 0 {
		t.Fatal("a rejected approval opened the issue")
	}
}

func TestAnswerRefusedForWhatTheDashboardCannotAnswer(t *testing.T) {
	h := newHarness(t)
	id := h.startHook(approvalFlow)
	h.settle()
	for _, req := range []AnswerRequest{
		{RunID: id, Step: "approve", Case: "maybe"},
		{RunID: id, Step: "open", Case: "approved"},
		{RunID: id, Step: "nothing", Case: "approved"},
		{RunID: id, Step: "approve", Case: "approved", Note: strings.Repeat("x", MaxAnswerNote+1)},
	} {
		if _, err := h.e.Answer(t.Context(), req); !errors.As(err, new(*AnswerError)) {
			t.Errorf("%+v = %v, want an answer error", req, err)
		}
	}
	if _, err := h.e.Answer(t.Context(), AnswerRequest{RunID: "u_missing", Step: "approve", Case: "approved"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown run = %v", err)
	}
	h.wantRun(id, StateWaiting, "")
}

func TestAnswerLosesAgainstCancelAndTimeout(t *testing.T) {
	t.Run("cancel", func(t *testing.T) {
		h := newHarness(t)
		id := h.startHook(approvalFlow)
		h.settle()
		if _, err := h.e.Cancel(t.Context(), id, "admin"); err != nil {
			t.Fatal(err)
		}
		if _, err := h.answer(AnswerRequest{RunID: id, Step: "approve", Case: "approved"}); !isStateError(err) {
			t.Fatalf("answer after a cancel = %v", err)
		}
		h.wantRun(id, StateCancelled, StateCancelled)
	})
	t.Run("cancel after the read", func(t *testing.T) {
		h := newHarness(t)
		id := h.startHook(approvalFlow)
		h.settle()
		st, err := h.e.loadState(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.e.Cancel(t.Context(), id, "admin"); err != nil {
			t.Fatal(err)
		}
		row := st.rows[rowKey{"steps[0]", ""}]
		taken, err := h.e.consumeWaitBefore(t.Context(), st, row, "approved", map[string]any{}, "dashboard:"+row.ID, nil, true)
		if taken || !errors.Is(err, errLost) {
			t.Fatalf("stale answer = %v, %v", taken, err)
		}
		h.wantRun(id, StateCancelled, StateCancelled)
	})
	t.Run("timeout the tick has not written yet", func(t *testing.T) {
		h := newHarness(t)
		id := h.startHook(approvalFlow)
		h.settle()
		h.clock.Advance(48 * time.Hour)
		if _, err := h.answer(AnswerRequest{RunID: id, Step: "approve", Case: "approved"}); !isStateError(err) {
			t.Fatalf("answer after the deadline = %v", err)
		}
		h.settle()
		h.wantRun(id, StateCancelled, "timeout")
	})
}

func TestAnswerInARunWithAnItem(t *testing.T) {
	h := newHarness(t)
	h.save(yamlDef(t, `name: Gate
triggers: [{repository: {repositories: [], events: [{event: issue.opened}]}}]
steps:
  - id: go
    wait: {timeout: 1d, for: {yes: [{event: dashboard.answered}, {command: go}], no: [{event: dashboard.answered}]}}
  - {uses: forge.comment, if: {field: steps.go.outcome, is: yes}, with: {body: 'Go: {{ steps.go.event.note }}'}}
`))
	h.handle(issueEvent(forge.EventIssueOpened, h.issue("carol", "Crash", "It crashes.")))
	h.settle()
	run := h.only()
	if run.State != StateWaiting {
		t.Fatalf("run = %s", h.describe(run.ID))
	}
	if _, err := h.answer(AnswerRequest{RunID: run.ID, Step: "go", Case: "yes", Note: "ship", By: "admin"}); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.wantRun(run.ID, StateDone, StateDone)
	for _, p := range checkTree(h.reg.Catalog(), "go.event", h.stepRows(run.ID, "go")[0].Event, "event") {
		t.Error(p)
	}
	if h.callCount("forge.comment") != 1 {
		t.Fatalf("comment calls = %d", h.callCount("forge.comment"))
	}
}
