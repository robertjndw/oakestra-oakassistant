package engine

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers/schedule"
)

const hookFlow = `name: Alerts
triggers: [{id: alerts, event: webhook.received}]
steps:
  - {id: sum, uses: agent.run, with: {workspace: none, prompt: 'Summarize {{ event.body }}', output: {answer: string}}}
`

const scheduleFlow = `name: Nightly
triggers: [{id: nightly, event: schedule.due, with: {cron: '0 6 * * *', timezone: UTC}}]
steps:
  - {id: sum, uses: agent.run, with: {workspace: none, prompt: 'Report for {{ event.scheduled_at }}', output: {answer: string}}}
`

func (h *harness) saveItemLess(src string) Workflow {
	h.t.Helper()
	var s Saved
	h.do(func(e *Engine) error {
		var err error
		s, err = e.Save(h.t.Context(), SaveRequest{Definition: yamlDef(h.t, src), By: "admin"})
		return err
	})
	return s.Workflow
}

func (h *harness) hookStart(wf Workflow, scope string) (triggers.Started, error) {
	return h.e.TriggerHost().Start(h.t.Context(), triggers.Start{WorkflowID: wf.ID, TriggerKey: "alerts",
		Event: "webhook.received", Scope: scope, Fields: map[string]any{"body": map[string]any{"msg": "disk full"}}, Automatic: true})
}

func TestItemLessRunGoesToTheEnd(t *testing.T) {
	h := newHarness(t)
	wf := h.saveItemLess(hookFlow)
	res, err := h.hookStart(wf, "delivery:1")
	if err != nil || res.Status != triggers.StatusStarted {
		t.Fatalf("start = %+v, %v", res, err)
	}
	// The runner's GET spec is where the job is prepared; the harness
	// skips it, so the step's Env is checked by preparing it here.
	h.do(func(e *Engine) error { return e.Tick(t.Context()) })
	var jobID string
	if err := h.db.QueryRowContext(t.Context(), `SELECT id FROM jobs WHERE owner = 'engine'`).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	j, err := h.m.Get(t.Context(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (owner{h.e}).Prepare(t.Context(), j); err != nil {
		t.Fatal(err)
	}
	h.settle()
	run := h.wantRun(res.RunID, StateDone, StateDone)
	if !run.ItemLess || run.RepositoryID != "" || run.Subject.Number != 0 {
		t.Errorf("run = %+v", run)
	}
	if body, _ := run.Data["event"].(map[string]any)["body"].(map[string]any); body["msg"] != "disk full" {
		t.Errorf("event = %v", run.Data["event"])
	}
	if len(h.prepared) != 1 || !h.prepared[0].Run.ItemLess || h.prepared[0].Repository.ID != "" || h.prepared[0].Forge != nil {
		t.Fatalf("prepared = %+v", h.prepared)
	}
	var repo sql.NullString
	if err := h.db.QueryRowContext(t.Context(), `SELECT repository_id FROM jobs WHERE owner = 'engine'`).Scan(&repo); err != nil {
		t.Fatal(err)
	}
	if repo.Valid {
		t.Errorf("job repository_id = %q, want NULL", repo.String)
	}
	// A repeated delivery finds its run; another one starts its own, since
	// if_running defaults to allow without an item.
	again, err := h.hookStart(wf, "delivery:1")
	if err != nil || again.Status != triggers.StatusExists || again.RunID != res.RunID {
		t.Fatalf("repeat = %+v, %v", again, err)
	}
	other, err := h.hookStart(wf, "delivery:2")
	if err != nil || other.Status != triggers.StatusStarted {
		t.Fatalf("second delivery = %+v, %v", other, err)
	}
	// The run lists like any other, filtered by workflow.
	list, err := h.e.ListRuns(t.Context(), RunFilter{WorkflowID: wf.ID})
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %d runs, %v", len(list), err)
	}
	// Retry works on an item-less run too.
	if _, err := h.e.Cancel(t.Context(), other.RunID, "admin"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if _, err := h.e.Retry(t.Context(), other.RunID); err != nil {
		t.Fatalf("retry: %v", err)
	}
	h.settle()
	h.wantRun(other.RunID, StateDone, StateDone)
}

func TestItemLessRefusals(t *testing.T) {
	h := newHarness(t)
	wf := h.saveItemLess(hookFlow)
	_, err := h.e.Start(t.Context(), StartRequest{WorkflowID: wf.ID, RepositoryID: h.repo.ID, Subject: forge.IssueSubject(h.issue("a", "x", "y").Number)})
	if se, ok := errors.AsType[*StateError](err); !ok || !strings.Contains(se.Msg, "have no issue or pull request") {
		t.Errorf("start on an item = %v", err)
	}
	_, err = h.e.Backfill(t.Context(), BackfillRequest{WorkflowID: wf.ID, RepositoryID: h.repo.ID, Numbers: []int{1}})
	if se, ok := errors.AsType[*StateError](err); !ok || !strings.Contains(se.Msg, "nothing open to start it on") {
		t.Errorf("backfill = %v", err)
	}
	// A trigger key the workflow does not have, or a disabled workflow,
	// reads as nothing there.
	if _, err := h.e.TriggerHost().Start(t.Context(), triggers.Start{WorkflowID: wf.ID, TriggerKey: "nope", Event: "webhook.received", Scope: "x"}); !errors.Is(err, triggers.ErrNotFound) {
		t.Errorf("unknown trigger = %v", err)
	}
	if err := h.e.SetEnabled(t.Context(), wf.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.hookStart(wf, "x"); !errors.Is(err, triggers.ErrNotFound) {
		t.Errorf("disabled = %v", err)
	}
	// An admin's dry run still works, with a sample body.
	run, err := h.e.StartItemLess(t.Context(), ManualTriggerStart{WorkflowID: wf.ID, Body: map[string]any{"msg": "sample"}, DryRun: true, By: "admin"})
	if err != nil || !run.DryRun || !run.ItemLess {
		t.Fatalf("dry run = %+v, %v", run, err)
	}
}

func TestItemLessFlood(t *testing.T) {
	h := newHarness(t)
	if err := store.PutSetting(t.Context(), h.db, store.SettingMaxAutoRunsPerWorkflow, 1); err != nil {
		t.Fatal(err)
	}
	wf := h.saveItemLess(hookFlow)
	if res, err := h.hookStart(wf, "d1"); err != nil || res.Status != triggers.StatusStarted {
		t.Fatalf("first = %+v, %v", res, err)
	}
	_, err := h.hookStart(wf, "d2")
	if ce, ok := errors.AsType[*triggers.CappedError](err); !ok || !strings.Contains(ce.Reason, "max_auto_runs_per_workflow") {
		t.Fatalf("second = %v", err)
	}
	infos, err := h.e.TriggerInfos(t.Context(), wf.ID)
	if err != nil || len(infos) != 1 || !strings.Contains(infos[0].LastError, "max_auto_runs_per_workflow") {
		t.Fatalf("infos = %+v, %v", infos, err)
	}
	// A manual run is never capped.
	if _, err := h.e.StartItemLess(t.Context(), ManualTriggerStart{WorkflowID: wf.ID, Body: map[string]any{}, By: "admin"}); err != nil {
		t.Fatalf("manual = %v", err)
	}
}

func TestItemLessIfRunningSkip(t *testing.T) {
	h := newHarness(t)
	wf := h.saveItemLess(strings.Replace(hookFlow, "name: Alerts\n", "name: Alerts\nif_running: skip\n", 1))
	if res, err := h.hookStart(wf, "d1"); err != nil || res.Status != triggers.StatusStarted {
		t.Fatalf("first = %+v, %v", res, err)
	}
	if res, err := h.hookStart(wf, "d2"); err != nil || res.Status != triggers.StatusSkipped {
		t.Fatalf("second = %+v, %v", res, err)
	}
}

func TestTriggerSecret(t *testing.T) {
	h := newHarness(t)
	wf := h.saveItemLess(hookFlow)
	infos, err := h.e.TriggerInfos(t.Context(), wf.ID)
	if err != nil || len(infos) != 1 {
		t.Fatalf("infos = %+v, %v", infos, err)
	}
	info := infos[0]
	if info.Key != "alerts" || info.HasSecret || !info.NeedsSecret || info.MinSecret != 24 || !strings.HasPrefix(info.Path, "/hooks/wh_") {
		t.Fatalf("info = %+v", info)
	}
	id := strings.TrimPrefix(info.Path, "/hooks/")
	// Without a secret the address accepts nothing.
	if _, err := h.e.TriggerHost().Hook(t.Context(), id); !errors.Is(err, triggers.ErrNotFound) {
		t.Fatalf("hook without secret = %v", err)
	}
	if err := h.e.SetTriggerSecret(t.Context(), wf.ID, "alerts", "short"); err == nil {
		t.Fatal("a short secret was taken")
	}
	secret := strings.Repeat("s3cret-", 4)
	if err := h.e.SetTriggerSecret(t.Context(), wf.ID, "alerts", secret); err != nil {
		t.Fatal(err)
	}
	var sealed string
	if err := h.db.QueryRowContext(t.Context(), `SELECT secret FROM workflow_triggers WHERE id = ?`, id).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, "s3cret") {
		t.Fatal("the secret is stored in the clear")
	}
	hk, err := h.e.TriggerHost().Hook(t.Context(), id)
	if err != nil || string(hk.Secret) != secret || hk.WorkflowID != wf.ID || hk.TriggerKey != "alerts" {
		t.Fatalf("hook = %+v, %v", hk, err)
	}
	// An edit that keeps the trigger keeps its address and secret.
	h.do(func(e *Engine) error {
		_, err := e.Save(t.Context(), SaveRequest{ID: wf.ID, Definition: yamlDef(t, strings.Replace(hookFlow, "Summarize", "Sum up", 1))})
		return err
	})
	if hk2, err := h.e.TriggerHost().Hook(t.Context(), id); err != nil || string(hk2.Secret) != secret {
		t.Fatalf("hook after edit = %+v, %v", hk2, err)
	}
	// Disabled or deleted, the address is gone.
	if err := h.e.SetEnabled(t.Context(), wf.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.e.TriggerHost().Hook(t.Context(), id); !errors.Is(err, triggers.ErrNotFound) {
		t.Fatalf("hook of a disabled workflow = %v", err)
	}
	if err := h.e.Delete(t.Context(), wf.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := h.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM workflow_triggers`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d trigger rows after delete, %v", n, err)
	}
}

// crashAt makes the harness's engine stop at point the first time it gets
// there.
func (h *harness) crashAt(point string) {
	fired := false
	h.hook = func(p string) {
		if p == point && !fired {
			fired = true
			panic(crash{p})
		}
	}
	h.rebuild()
}

func TestWebhookStartSurvivesCrashes(t *testing.T) {
	for _, point := range []string{"db:trigger-start", "trigger-start:insert"} {
		t.Run(point, func(t *testing.T) {
			h := newHarness(t)
			wf := h.saveItemLess(hookFlow)
			h.crashAt(point)
			// The sender retries the delivery after a failed call.
			for range 3 {
				crashed := func() (crashed bool) {
					defer func() {
						if r := recover(); r != nil {
							crashed = true
						}
					}()
					if _, err := h.hookStart(wf, "delivery:7"); err != nil {
						t.Fatal(err)
					}
					return false
				}()
				if crashed {
					h.rebuild()
				}
			}
			var n int
			if err := h.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM runs`).Scan(&n); err != nil || n != 1 {
				t.Fatalf("%d runs, %v", n, err)
			}
		})
	}
}

func (h *harness) dueAt(wf Workflow) time.Time {
	h.t.Helper()
	var due sql.NullInt64
	if err := h.db.QueryRowContext(h.t.Context(), `SELECT next_due_at FROM workflow_triggers WHERE workflow_id = ?`, wf.ID).Scan(&due); err != nil {
		h.t.Fatal(err)
	}
	return store.OptTime(due)
}

func (h *harness) scheduler() *schedule.Runner {
	r := schedule.NewRunner(h.e.TriggerHost(), nil)
	r.Now = h.clock.Now
	return r
}

func TestScheduleFiresOncePerDueTime(t *testing.T) {
	h := newHarness(t)
	wf := h.saveItemLess(scheduleFlow)
	// The clock is at 2026-03-01 12:00 UTC.
	if got, want := h.dueAt(wf), time.Date(2026, 3, 2, 6, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("due = %v, want %v", got, want)
	}
	if err := h.scheduler().Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := len(h.runs()); n != 0 {
		t.Fatalf("%d runs before the due time", n)
	}
	// Three days of downtime: one run for every time it missed.
	h.clock.Advance(72 * time.Hour)
	if err := h.scheduler().Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := h.scheduler().Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	run := h.only()
	ev, _ := run.Data["event"].(map[string]any)
	if at := ev["scheduled_at"]; at != "2026-03-02T06:00:00Z" {
		t.Errorf("scheduled_at = %v", at)
	}
	if got, want := h.dueAt(wf), time.Date(2026, 3, 5, 6, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("due after the run = %v, want %v", got, want)
	}
	// A second start for a due time already taken stores nothing.
	res, err := h.e.TriggerHost().Start(t.Context(), triggers.Start{WorkflowID: wf.ID, TriggerKey: "nightly", Event: schedule.Event,
		Scope: "due:x", Automatic: true, Advance: &triggers.Advance{From: time.Date(2026, 3, 2, 6, 0, 0, 0, time.UTC), To: time.Now()}})
	if err != nil || res.Status != triggers.StatusGone {
		t.Fatalf("second start of a taken due time = %+v, %v", res, err)
	}
	h.settle()
	h.wantRun(run.ID, StateDone, StateDone)

	// Disabled, it never fires; enabled again, it starts from now, not
	// from the times it was off.
	if err := h.e.SetEnabled(t.Context(), wf.ID, false); err != nil {
		t.Fatal(err)
	}
	if due := h.dueAt(wf); !due.IsZero() {
		t.Errorf("due while disabled = %v", due)
	}
	h.clock.Advance(48 * time.Hour)
	if err := h.scheduler().Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := h.e.SetEnabled(t.Context(), wf.ID, true); err != nil {
		t.Fatal(err)
	}
	if got, want := h.dueAt(wf), time.Date(2026, 3, 7, 6, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("due after enabling = %v, want %v", got, want)
	}
	if err := h.scheduler().Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := len(h.runs()); n != 1 {
		t.Errorf("%d runs after enabling, want 1", n)
	}
	// A save that changes the schedule computes its due time again.
	h.do(func(e *Engine) error {
		_, err := e.Save(t.Context(), SaveRequest{ID: wf.ID, Definition: yamlDef(t, strings.Replace(scheduleFlow, "0 6 * * *", "30 20 * * *", 1))})
		return err
	})
	if got, want := h.dueAt(wf), time.Date(2026, 3, 6, 20, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("due after the edit = %v, want %v", got, want)
	}
}

func TestScheduleSurvivesCrashes(t *testing.T) {
	for _, point := range []string{"db:trigger-start", "trigger-start:insert"} {
		t.Run(point, func(t *testing.T) {
			h := newHarness(t)
			wf := h.saveItemLess(scheduleFlow)
			h.clock.Advance(24 * time.Hour)
			h.crashAt(point)
			for range 3 {
				func() {
					defer func() {
						if r := recover(); r != nil {
							h.rebuild()
						}
					}()
					if err := h.scheduler().Tick(t.Context()); err != nil {
						t.Fatal(err)
					}
				}()
			}
			if n := len(h.runs()); n != 1 {
				t.Fatalf("%d runs, want 1", n)
			}
			if got, want := h.dueAt(wf), time.Date(2026, 3, 3, 6, 0, 0, 0, time.UTC); !got.Equal(want) {
				t.Errorf("due = %v, want %v", got, want)
			}
		})
	}
}

func TestManualForm(t *testing.T) {
	h := newHarness(t)
	wf := h.saveItemLess(`name: Ask
triggers: [{event: manual.started, with: {fields: {topic: {type: text, required: true}, n: {type: integer, default: 3, max: 9}}}}]
steps:
  - {uses: agent.run, with: {workspace: none, prompt: 'Write {{ event.inputs.n }} lines on {{ event.inputs.topic }}'}}
`)
	_, err := h.e.StartItemLess(t.Context(), ManualTriggerStart{WorkflowID: wf.ID, Inputs: map[string]any{"n": 12}, By: "admin"})
	fp, ok := errors.AsType[FieldProblems](err)
	if !ok || len(fp) != 2 {
		t.Fatalf("problems = %v", err)
	}
	run, err := h.e.StartItemLess(t.Context(), ManualTriggerStart{WorkflowID: wf.ID, Inputs: map[string]any{"topic": "tests"}, By: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := run.Data["event"].(map[string]any)
	in, _ := ev["inputs"].(map[string]any)
	if in["topic"] != "tests" || in["n"] != int64(3) || ev["by"] != "admin" || run.Automatic {
		t.Errorf("event = %v, automatic %v", ev, run.Automatic)
	}
	h.settle()
	h.wantRun(run.ID, StateDone, StateDone)
}

// A workflow switched off or deleted between the read and the insert gets
// no run: deleting cancels the live runs, and one stored afterwards would
// outlive it.
func TestItemLessStartRacesAChange(t *testing.T) {
	for name, change := range map[string]func(e *Engine, id string) error{
		"deleted":  func(e *Engine, id string) error { return e.Delete(t.Context(), id, "admin") },
		"disabled": func(e *Engine, id string) error { return e.SetEnabled(t.Context(), id, false) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			wf := h.saveItemLess(hookFlow)
			h.e.hook = func(point string) {
				if point == "db:trigger-start" {
					h.e.hook = nil
					if err := change(h.e, wf.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := h.hookStart(wf, "delivery:1"); !errors.Is(err, triggers.ErrNotFound) {
				t.Errorf("start = %v, want ErrNotFound", err)
			}
			var n int
			if err := h.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM runs`).Scan(&n); err != nil || n != 0 {
				t.Errorf("%d runs, %v", n, err)
			}
		})
	}
}
