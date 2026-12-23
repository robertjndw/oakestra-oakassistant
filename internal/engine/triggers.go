package engine

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// TriggerHost is what the triggers without an item (webhook, schedule,
// manual) get from the engine: a way to start a run and to read what
// belongs to a trigger outside its definition. They never see the engine's
// tables.
func (e *Engine) TriggerHost() triggers.Host { return triggerHost{e} }

type triggerHost struct{ e *Engine }

func (h triggerHost) Start(ctx context.Context, s triggers.Start) (triggers.Started, error) {
	return h.e.startFromTrigger(ctx, s, "")
}

func (h triggerHost) Hook(ctx context.Context, id string) (triggers.Hook, error) {
	return h.e.webhookFor(ctx, id)
}

func (h triggerHost) Due(ctx context.Context, event string, now time.Time) ([]triggers.Due, error) {
	return h.e.due(ctx, event, now)
}

// SetTriggerWaker registers fn, called after a save, an enable or a
// delete moved a trigger's due time, so the schedule runner looks at once.
func (e *Engine) SetTriggerWaker(fn func()) { e.triggerWake = fn }

func (e *Engine) wakeTriggers() {
	if e.triggerWake != nil {
		e.triggerWake()
	}
}

// maxRunsPerTriggerScope bounds the dedupe scope a trigger hands in; the
// webhook hashes what callers send, so this only guards against bugs.
const maxTriggerScope = 200

// itemLessKey is the dedupe key of a run without an item: the workflow,
// the trigger and the trigger's scope (a delivery id's hash, a due time).
func itemLessKey(workflowID, triggerKey, scope string) string {
	return fmt.Sprintf("wf|%s|-|trigger:%s|%s", workflowID, triggerKey, scope)
}

// triggerOf finds the trigger with key in a workflow's expanded current
// version, when the workflow has no item.
func (e *Engine) triggerOf(w Workflow, key, event string) (workflow.Match, bool) {
	if !workflow.IsItemLess(w.run, e.catalog) {
		return workflow.Match{}, false
	}
	for i, t := range w.run.Triggers {
		if workflow.TriggerKey(t, i) == key && (event == "" || t.Event == event) {
			return t.Match, true
		}
	}
	return workflow.Match{}, false
}

// startFromTrigger stores a run of a workflow without an item. The run
// insert, the dedupe check, the cap and a schedule's due-time move are one
// transaction: a crash anywhere leaves either all of it or none, and a
// repeated start of the same scope finds the run it stored. parent is the
// run whose workflow.call step asks, "" for a trigger or an admin.
func (e *Engine) startFromTrigger(ctx context.Context, s triggers.Start, parent string) (triggers.Started, error) {
	w, err := e.Workflow(ctx, s.WorkflowID)
	if errors.Is(err, ErrNotFound) {
		return triggers.Started{}, triggers.ErrNotFound
	}
	if err != nil {
		return triggers.Started{}, err
	}
	if !w.Enabled && !s.DryRun {
		return triggers.Started{}, triggers.ErrNotFound
	}
	if _, ok := e.triggerOf(w, s.TriggerKey, s.Event); !ok {
		return triggers.Started{}, triggers.ErrNotFound
	}
	if len(s.Scope) > maxTriggerScope {
		s.Scope = s.Scope[:maxTriggerScope]
	}
	def := w.run
	event := map[string]any{}
	maps.Copy(event, s.Fields)
	event["name"] = s.Event
	if s.By != "" {
		event["by"] = s.By
	}
	ev, err := roundTrip(event)
	if err != nil {
		return triggers.Started{}, err
	}
	event, _ = ev.(map[string]any)
	key := itemLessKey(w.ID, s.TriggerKey, s.Scope)
	if s.DryRun {
		key += "|dry:" + store.NewID("")
	}
	nr := newRun{workflow: w, key: key, item: map[string]any{}, event: event, automatic: s.Automatic,
		author: s.By, dryRun: s.DryRun, parent: parent}
	ok, decided := e.freeCheck(ctx, w.Name, def.If, map[string]any{"event": event})
	skip := decided && !ok
	maxRuns := e.maxAutoRunsPerWorkflow(ctx)

	var out triggers.Started
	var capped string
	err = e.tx(ctx, "trigger-start", func(tx *sql.Tx) error {
		out, capped = triggers.Started{}, ""
		if open, err := stillOpen(ctx, tx, w.ID, s.DryRun); err != nil {
			return err
		} else if !open {
			return triggers.ErrNotFound
		}
		if s.Advance != nil {
			moved, err := e.advanceTx(ctx, tx, w.ID, s.TriggerKey, *s.Advance)
			if err != nil {
				return err
			}
			if !moved {
				out.Status = triggers.StatusGone
				return nil
			}
		}
		if skip {
			out.Status, out.Reason = triggers.StatusSkipped, "The workflow's condition did not hold."
			if s.Advance == nil {
				// For a webhook the condition is an ordinary filter; only a
				// schedule that did not run needs a note.
				return nil
			}
			return e.triggerNoteTx(ctx, tx, w.ID, s.TriggerKey, "Skipped: the workflow's condition did not hold when the schedule was due.", false)
		}
		var id string
		err := tx.QueryRowContext(ctx, `SELECT id FROM runs WHERE dedupe_key = ?`, key).Scan(&id)
		switch {
		case err == nil:
			out.Status, out.RunID = triggers.StatusExists, id
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if !s.DryRun && def.IfRunning != workflow.IfRunningAllow {
			live, err := liveItemLessRuns(ctx, tx, w.ID)
			if err != nil {
				return err
			}
			if len(live) > 0 && def.IfRunning == workflow.IfRunningSkip {
				out.Status, out.Reason = triggers.StatusSkipped, "A run of the workflow is in progress (if_running: skip)."
				if !s.Automatic {
					// A person gets the reason in the answer.
					return nil
				}
				return e.triggerNoteTx(ctx, tx, w.ID, s.TriggerKey,
					"Skipped: another run of the workflow was still in progress (if_running: skip).", false)
			}
			if err := e.replaceTx(ctx, tx, live); err != nil {
				return err
			}
		}
		if s.Automatic && !s.DryRun {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE workflow_id = ? AND repository_id IS NULL
				AND automatic = 1 AND state = 'running'`, w.ID).Scan(&n); err != nil {
				return err
			}
			if n >= maxRuns {
				capped = fmt.Sprintf("%d automatic runs of the workflow %q are running (setting max_auto_runs_per_workflow), so a %s trigger was skipped.",
					n, w.Name, s.Event)
				out.Status, out.Reason = triggers.StatusSkipped, capped
				return e.triggerNoteTx(ctx, tx, w.ID, s.TriggerKey, capped, false)
			}
		}
		e.at("trigger-start:insert")
		id, err = e.insertRunTx(ctx, tx, nr)
		if err != nil {
			return err
		}
		out.Status, out.RunID = triggers.StatusStarted, id
		if s.DryRun {
			return nil
		}
		return e.triggerNoteTx(ctx, tx, w.ID, s.TriggerKey, "", true)
	})
	if err != nil {
		return triggers.Started{}, err
	}
	if capped != "" {
		e.log.WarnContext(ctx, "engine: trigger skipped by the flood cap", "workflow", w.Name, "trigger", s.TriggerKey)
		return out, &triggers.CappedError{Reason: capped, RetryAfter: time.Minute}
	}
	if out.Status == triggers.StatusSkipped {
		e.log.InfoContext(ctx, "engine: trigger started no run", "workflow", w.Name, "trigger", s.TriggerKey, "event", s.Event, "reason", out.Reason)
	}
	if out.Status == triggers.StatusStarted {
		e.log.InfoContext(ctx, "run started", "workflow", w.Name, "trigger", s.TriggerKey, "event", s.Event)
		e.Wake()
	}
	return out, nil
}

// advanceTx moves a scheduled trigger's due time from a.From to a.To when
// it still is a.From; false means another start took it.
func (e *Engine) advanceTx(ctx context.Context, tx *sql.Tx, workflowID, key string, a triggers.Advance) (bool, error) {
	res, err := tx.ExecContext(ctx, `UPDATE workflow_triggers SET next_due_at = ?, updated_at = ?
		WHERE workflow_id = ? AND trigger_key = ? AND next_due_at = ?`,
		optMillis(a.To), store.Millis(e.now()), workflowID, key, store.Millis(a.From))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (e *Engine) triggerNoteTx(ctx context.Context, tx *sql.Tx, workflowID, key, msg string, fired bool) error {
	q := `UPDATE workflow_triggers SET last_error = ?, updated_at = ? WHERE workflow_id = ? AND trigger_key = ?`
	args := []any{clipText(msg, 500), store.Millis(e.now()), workflowID, key}
	if fired {
		q = `UPDATE workflow_triggers SET last_error = ?, last_fired_at = ?, updated_at = ? WHERE workflow_id = ? AND trigger_key = ?`
		args = []any{clipText(msg, 500), store.Millis(e.now()), store.Millis(e.now()), workflowID, key}
	}
	_, err := tx.ExecContext(ctx, q, args...)
	return err
}

// liveItemLessRuns lists the live runs of a workflow without an item.
func liveItemLessRuns(ctx context.Context, q store.Querier, workflowID string) ([]string, error) {
	return queryIDs(ctx, q, `SELECT id FROM runs WHERE workflow_id = ? AND repository_id IS NULL
		AND state IN ('running', 'waiting') AND dry_run = 0`, workflowID)
}

func (e *Engine) maxAutoRunsPerWorkflow(ctx context.Context) int {
	if v, ok, err := store.GetSettingAs[int](ctx, e.o.DB, store.SettingMaxAutoRunsPerWorkflow); err == nil && ok && v > 0 {
		return v
	}
	return store.DefaultMaxAutoRunsPerWorkflow
}

// secretAAD is the associated data of a trigger's sealed secret.
func secretAAD(id string) string { return "workflow_triggers.secret:" + id }

// webhookFor is the webhook with public id that accepts calls now.
func (e *Engine) webhookFor(ctx context.Context, id string) (triggers.Hook, error) {
	var h triggers.Hook
	var sealed string
	err := e.o.DB.QueryRowContext(ctx, `SELECT t.id, t.workflow_id, t.trigger_key, t.event, t.secret FROM workflow_triggers t
		JOIN workflows w ON w.id = t.workflow_id
		WHERE t.id = ? AND w.enabled = 1 AND w.deleted_at IS NULL AND t.secret != ''`, id).
		Scan(&h.ID, &h.WorkflowID, &h.TriggerKey, &h.Event, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return triggers.Hook{}, triggers.ErrNotFound
	}
	if err != nil {
		return triggers.Hook{}, err
	}
	if _, ok := e.addressed(h.Event); !ok || e.o.Box == nil {
		return triggers.Hook{}, triggers.ErrNotFound
	}
	secret, err := e.o.Box.Open(sealed, secretAAD(h.ID))
	if err != nil {
		e.log.WarnContext(ctx, "engine: a trigger's secret cannot be opened; set it again", "workflow", h.WorkflowID, "trigger", h.TriggerKey)
		return triggers.Hook{}, triggers.ErrNotFound
	}
	h.Secret = secret
	return h, nil
}

func (e *Engine) addressed(event string) (triggers.Addressed, bool) {
	t, ok := e.o.Triggers.Lookup(event)
	if !ok {
		return nil, false
	}
	a, ok := t.(triggers.Addressed)
	return a, ok
}

// due lists the scheduled triggers on event whose time came.
func (e *Engine) due(ctx context.Context, event string, now time.Time) ([]triggers.Due, error) {
	rows, err := e.o.DB.QueryContext(ctx, `SELECT t.workflow_id, t.trigger_key, t.event, t.next_due_at, t.spec FROM workflow_triggers t
		JOIN workflows w ON w.id = t.workflow_id
		WHERE t.event = ? AND t.next_due_at IS NOT NULL AND t.next_due_at <= ? AND w.enabled = 1 AND w.deleted_at IS NULL
		ORDER BY t.next_due_at LIMIT 100`, event, store.Millis(now))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []triggers.Due
	for rows.Next() {
		var d triggers.Due
		var at int64
		var spec string
		if err := rows.Scan(&d.WorkflowID, &d.TriggerKey, &d.Event, &at, &spec); err != nil {
			return nil, err
		}
		d.At, d.With = store.FromMillis(at), decodeMap(spec)
		out = append(out, d)
	}
	return out, rows.Err()
}

// syncTriggersTx keeps workflow_triggers in step with a workflow's current
// version, inside the transaction that saved, enabled or deleted it. A
// trigger keeps its row (public id, secret) while its key and event stay;
// a scheduled trigger's due time is computed again when its with changed
// or the workflow was off, and cleared while the workflow is off, so a
// disabled schedule never fires and enabling it never fires for the time
// it was off.
func (e *Engine) syncTriggersTx(ctx context.Context, tx *sql.Tx, workflowID string, def *workflow.Definition, enabled, wasEnabled bool) error {
	now := e.now()
	type row struct {
		id, event, spec string
		due             sql.NullInt64
	}
	have := map[string]row{}
	rows, err := tx.QueryContext(ctx, `SELECT id, trigger_key, event, spec, next_due_at FROM workflow_triggers WHERE workflow_id = ?`, workflowID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var r row
		var key string
		if err := rows.Scan(&r.id, &key, &r.event, &r.spec, &r.due); err != nil {
			_ = rows.Close()
			return err
		}
		have[key] = r
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	keep := map[string]bool{}
	if def != nil && workflow.IsItemLess(def, e.catalog) {
		for i, t := range def.Triggers {
			key := workflow.TriggerKey(t, i)
			impl, ok := e.o.Triggers.Lookup(t.Event)
			if !ok {
				continue
			}
			keep[key] = true
			spec := mustJSON(t.With)
			var due any
			if sch, ok := impl.(triggers.Scheduled); ok && enabled {
				cur, exists := have[key]
				if exists && cur.event == t.Event && cur.spec == spec && cur.due.Valid && wasEnabled {
					due = cur.due.Int64
				} else if next, err := sch.Next(t.With, now); err == nil {
					due = store.Millis(next)
				}
			}
			cur, exists := have[key]
			if exists && cur.event != t.Event {
				if _, err := tx.ExecContext(ctx, `DELETE FROM workflow_triggers WHERE id = ?`, cur.id); err != nil {
					return err
				}
				exists = false
			}
			if exists {
				if _, err := tx.ExecContext(ctx, `UPDATE workflow_triggers SET spec = ?, next_due_at = ?, updated_at = ? WHERE id = ?`,
					spec, due, store.Millis(now), cur.id); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_triggers (id, workflow_id, trigger_key, event, spec, next_due_at,
				created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				publicID(), workflowID, key, t.Event, spec, due, store.Millis(now), store.Millis(now)); err != nil {
				return err
			}
		}
	}
	for key, r := range have {
		if !keep[key] {
			if _, err := tx.ExecContext(ctx, `DELETE FROM workflow_triggers WHERE id = ?`, r.id); err != nil {
				return err
			}
		}
	}
	return nil
}

// publicID is a trigger's public id: 160 random bits, so a webhook's
// address cannot be guessed and says nothing about its workflow.
func publicID() string {
	b := make([]byte, 20)
	_, _ = rand.Read(b)
	return "wh_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

// TriggerInfo is what the admin API shows of a trigger without an item.
type TriggerInfo struct {
	// Key is workflow.TriggerKey: the trigger's id, or event#index.
	Key   string
	Event string
	// Path is the public listener's path of an addressed trigger (a
	// webhook), "" for others.
	Path      string
	HasSecret bool
	// NeedsSecret is set for a trigger that accepts nothing without one;
	// MinSecret is its shortest secret.
	NeedsSecret bool
	MinSecret   int
	NextDueAt   time.Time
	LastError   string
	LastFiredAt time.Time
}

// TriggerInfos lists the triggers without an item of a workflow's current
// version, in the definition's order.
func (e *Engine) TriggerInfos(ctx context.Context, workflowID string) ([]TriggerInfo, error) {
	w, err := e.Workflow(ctx, workflowID)
	if err != nil {
		return nil, err
	}
	out := []TriggerInfo{}
	if !workflow.IsItemLess(w.run, e.catalog) {
		return out, nil
	}
	for i, t := range w.run.Triggers {
		info := TriggerInfo{Key: workflow.TriggerKey(t, i), Event: t.Event}
		var id, secret string
		var due, fired sql.NullInt64
		err := e.o.DB.QueryRowContext(ctx, `SELECT id, secret, next_due_at, last_error, last_fired_at FROM workflow_triggers
			WHERE workflow_id = ? AND trigger_key = ?`, w.ID, info.Key).Scan(&id, &secret, &due, &info.LastError, &fired)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		info.HasSecret = secret != ""
		info.NextDueAt, info.LastFiredAt = store.OptTime(due), store.OptTime(fired)
		if impl, ok := e.o.Triggers.Lookup(t.Event); ok {
			if a, ok := impl.(triggers.Addressed); ok && id != "" {
				info.Path = a.Path(id)
			}
			if s, ok := impl.(triggers.Secretive); ok {
				info.NeedsSecret, info.MinSecret = true, s.MinSecret()
			}
		}
		out = append(out, info)
	}
	return out, nil
}

// SecretProblem refuses a secret; Msg is a sentence for people.
type SecretProblem struct{ Msg string }

func (e *SecretProblem) Error() string { return e.Msg }

// SetTriggerSecret seals and stores the secret of a workflow's trigger
// that takes one. It is never returned or logged; setting it again
// replaces it.
func (e *Engine) SetTriggerSecret(ctx context.Context, workflowID, key, secret string) error {
	w, err := e.Workflow(ctx, workflowID)
	if err != nil {
		return err
	}
	t, ok := e.triggerOf(w, key, "")
	if !ok {
		return ErrNotFound
	}
	impl, _ := e.o.Triggers.Lookup(t.Event)
	sec, ok := impl.(triggers.Secretive)
	if !ok {
		return &SecretProblem{Msg: fmt.Sprintf("The trigger %s takes no secret.", key)}
	}
	switch {
	case len(secret) < sec.MinSecret():
		return &SecretProblem{Msg: fmt.Sprintf("The secret must be at least %d characters long.", sec.MinSecret())}
	case len(secret) > sec.MaxSecret():
		return &SecretProblem{Msg: fmt.Sprintf("The secret may be at most %d characters long.", sec.MaxSecret())}
	case strings.TrimSpace(secret) != secret:
		return &SecretProblem{Msg: "The secret may not start or end with spaces."}
	}
	if e.o.Box == nil {
		return errors.New("engine: no secret box")
	}
	return e.tx(ctx, "trigger-secret", func(tx *sql.Tx) error {
		var id string
		err := tx.QueryRowContext(ctx, `SELECT id FROM workflow_triggers WHERE workflow_id = ? AND trigger_key = ?`, w.ID, key).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE workflow_triggers SET secret = ?, updated_at = ? WHERE id = ?`,
			e.o.Box.Seal([]byte(secret), secretAAD(id)), store.Millis(e.now()), id)
		return err
	})
}

// ManualTriggerStart is an admin's run of a workflow without an item.
type ManualTriggerStart struct {
	WorkflowID string
	// Trigger is the key of the trigger to start from; "" takes the
	// workflow's only trigger, or its manual.started one.
	Trigger string
	Inputs  map[string]any
	Body    any
	DryRun  bool
	By      string
}

// FieldProblems are a manual start's problems, each with the request field
// it is about.
type FieldProblems []triggers.Problem

func (p FieldProblems) Error() string {
	if len(p) == 0 {
		return "invalid request"
	}
	return p[0].Field + ": " + p[0].Message
}

// StartItemLess starts a run of a workflow without an item by hand, from
// one of its triggers. It is manual: never capped. A disabled workflow only
// takes a dry run.
func (e *Engine) StartItemLess(ctx context.Context, req ManualTriggerStart) (Run, error) {
	w, err := e.Workflow(ctx, req.WorkflowID)
	if err != nil {
		return Run{}, err
	}
	if !workflow.IsItemLess(w.run, e.catalog) {
		return Run{}, &StateError{Msg: "The workflow runs on issues and pull requests; name the repository and the number."}
	}
	if !w.Enabled && !req.DryRun {
		return Run{}, &StateError{Msg: "The workflow is switched off; only a dry run can run it."}
	}
	var t workflow.Match
	var key string
	for i, x := range w.run.Triggers {
		k := workflow.TriggerKey(x, i)
		switch {
		case req.Trigger != "" && k == req.Trigger,
			req.Trigger == "" && (len(w.run.Triggers) == 1 || x.Event == workflow.EventManualStarted):
			if key == "" {
				t, key = x.Match, k
			}
		}
	}
	if key == "" {
		if req.Trigger != "" {
			return Run{}, FieldProblems{{Field: "trigger", Message: fmt.Sprintf("The workflow has no trigger %q.", req.Trigger)}}
		}
		return Run{}, FieldProblems{{Field: "trigger", Message: "The workflow has several triggers; name the one to start from."}}
	}
	impl, ok := e.o.Triggers.Lookup(t.Event)
	if !ok {
		return Run{}, &StateError{Msg: fmt.Sprintf("The trigger %s is not available on this server.", t.Event)}
	}
	fields, ps := impl.Manual(triggers.ManualStart{With: t.With, Inputs: req.Inputs, Body: req.Body, By: req.By, Now: e.now()})
	if len(ps) > 0 {
		return Run{}, FieldProblems(ps)
	}
	res, err := e.startFromTrigger(ctx, triggers.Start{WorkflowID: w.ID, TriggerKey: key, Event: t.Event,
		Scope: "manual:" + store.NewID(""), Fields: fields, By: req.By, DryRun: req.DryRun}, "")
	if errors.Is(err, triggers.ErrNotFound) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, err
	}
	if res.RunID == "" {
		return Run{}, &StateError{Msg: res.Reason}
	}
	return getRun(ctx, e.o.DB, res.RunID)
}

// checkTriggerInputs asks each trigger without an item to judge its with
// (expanded), beyond what the catalog can say.
func (e *Engine) checkTriggerInputs(d *workflow.Definition) workflow.Problems {
	var ps workflow.Problems
	for i, t := range d.Triggers {
		impl, ok := e.o.Triggers.Lookup(t.Event)
		if !ok {
			if et, known := e.catalog.Event(t.Event); known && !et.HasItem() {
				ps = append(ps, workflow.Problem{Path: fmt.Sprintf("triggers[%d].event", i),
					Message: fmt.Sprintf("The trigger %s is not available on this server.", t.Event)})
			}
			continue
		}
		for _, p := range impl.CheckInputs(t.With) {
			ps = append(ps, workflow.Problem{Path: fmt.Sprintf("triggers[%d].with.%s", i, p.Field), Message: p.Message})
		}
	}
	return ps
}
