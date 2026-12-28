package api

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Kinds of waitingJSON.
const (
	waitingDashboard = "dashboard"
	waitingEvent     = "event"
	waitingDelay     = "delay"
)

// waitingJSON is the open wait or delay of a live run in a list. The run's
// state does not tell: a run in a delay is running.
type waitingJSON struct {
	Kind     string `json:"kind"`
	Deadline *int64 `json:"deadline,omitempty"`
}

// addRowFacts sets Waiting and NothingDone. The list is polled every few
// seconds, so this reads few columns and only the rows it needs.
func (a *API) addRowFacts(ctx context.Context, names *runNames, runs []engine.Run, out []runJSON) error {
	if a.opts.DB == nil {
		return nil
	}
	at := map[string]int{}
	var live, done []any
	for i, r := range runs {
		at[r.ID] = i
		switch r.State {
		case engine.StateRunning, engine.StateWaiting:
			live = append(live, r.ID)
		case engine.StateDone:
			// A dry run that stops at a wait has no row for it, and pending
			// finally steps may still do something.
			if !r.DryRun && r.Reason == "" && r.FinallyState != "pending" {
				done = append(done, r.ID)
			}
		}
	}
	if len(live) > 0 {
		rows, err := a.opts.DB.QueryContext(ctx, `SELECT run_id, path, kind, deadline FROM run_steps
			WHERE state = 'waiting' AND run_id IN (`+placeholders(len(live))+`)`, live...)
		if err != nil {
			return fmt.Errorf("open waits of runs: %w", err)
		}
		defer func() { _ = rows.Close() }()
		type open struct {
			run, path, kind string
			deadline        *int64
		}
		var found []open
		for rows.Next() {
			var o open
			if err := rows.Scan(&o.run, &o.path, &o.kind, &o.deadline); err != nil {
				return err
			}
			found = append(found, o)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, o := range found {
			i := at[o.run]
			w := &waitingJSON{Kind: waitingEvent, Deadline: o.deadline}
			if o.kind == "delay" {
				w.Kind = waitingDelay
			} else if st := names.def(ctx, runs[i].WorkflowID, runs[i].Version).StepAt(o.path); st != nil && st.Wait != nil &&
				len(st.Wait.DashboardCases()) > 0 {
				w.Kind = waitingDashboard
			}
			out[i].Waiting = w
		}
	}
	if len(done) > 0 {
		rows, err := a.opts.DB.QueryContext(ctx, `SELECT run_id FROM run_steps WHERE run_id IN (`+
			placeholders(len(done))+`) GROUP BY run_id HAVING SUM(state != 'skipped') = 0`, done...)
		if err != nil {
			return fmt.Errorf("runs with only skipped steps: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out[at[id]].NothingDone = true
		}
		return rows.Err()
	}
	return nil
}

// addFormValues sets StartedWith, which tells the runs of one form apart.
// The caller only asks for it for admins, as in GET /runs/{id}.
func (a *API) addFormValues(ctx context.Context, names *runNames, runs []engine.Run, out []runJSON) error {
	if a.opts.DB == nil {
		return nil
	}
	at := map[string]int{}
	var ids []any
	for i, r := range runs {
		if r.ItemLess && out[i].TriggerEvent == workflow.EventManualStarted {
			at[r.ID] = i
			ids = append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := a.opts.DB.QueryContext(ctx, `SELECT id, COALESCE(json_extract(data, '$.event.inputs'), '{}') FROM runs WHERE id IN (`+
		placeholders(len(ids))+`)`, ids...)
	if err != nil {
		return fmt.Errorf("form values of runs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return err
		}
		var in map[string]any
		// A float64 would print large numbers as 1.234567e+06.
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.UseNumber()
		if dec.Decode(&in) == nil {
			r := runs[at[id]]
			out[at[id]].StartedWith = formSummary(names.def(ctx, r.WorkflowID, r.Version), in)
		}
	}
	return rows.Err()
}

const (
	maxSummaryFields = 3
	maxSummaryValue  = 60
)

// formSummary is "Version: 1.2, Channel: beta": the required fields first,
// then by name.
func formSummary(def *workflow.Definition, in map[string]any) string {
	fields := map[string]any{}
	if def != nil {
		for _, t := range def.Triggers {
			if t.Event == workflow.EventManualStarted {
				if f, ok := t.With["fields"].(map[string]any); ok {
					maps.Copy(fields, f)
				}
			}
		}
	}
	required := func(name string) bool {
		f, _ := fields[name].(map[string]any)
		b, _ := f["required"].(bool)
		return b
	}
	keys := slices.SortedFunc(maps.Keys(in), func(x, y string) int {
		if rx, ry := required(x), required(y); rx != ry {
			if rx {
				return -1
			}
			return 1
		}
		return strings.Compare(x, y)
	})
	var parts []string
	for _, k := range keys {
		v := in[k]
		if v == nil || v == "" || len(parts) == maxSummaryFields {
			continue
		}
		label := k
		if f, ok := fields[k].(map[string]any); ok {
			if l, _ := f["label"].(string); l != "" {
				label = l
			}
		}
		text := strings.Join(strings.Fields(fmt.Sprint(v)), " ")
		if c := clipRunes(text, maxSummaryValue); c != text {
			text = c + "..."
		}
		parts = append(parts, label+": "+text)
	}
	return strings.Join(parts, ", ")
}

// maxRunEvent caps the event of a run's detail, which a live run's page
// reads every few seconds; a webhook's body alone may be 256 KiB.
const (
	maxRunEvent     = 64 << 10
	maxRunEventText = 2000
)

// runEventJSON is the event a run was started by, as its steps read it
// under event (a form's inputs, a webhook's body, a comment). No header or
// credential is ever stored in it.
type runEventJSON struct {
	Name string         `json:"name"`
	Data map[string]any `json:"data"`
	// Truncated is set when long texts were cut or all of Data left out.
	Truncated bool `json:"truncated"`
}

func runEvent(r engine.Run) *runEventJSON {
	ev, _ := r.Data["event"].(map[string]any)
	if len(ev) == 0 {
		return nil
	}
	out := &runEventJSON{Name: strOf(ev, "name"), Data: maps.Clone(ev)}
	delete(out.Data, "name")
	size := func() int {
		raw, err := json.Marshal(out.Data)
		if err != nil {
			return maxRunEvent + 1
		}
		return len(raw)
	}
	if size() <= maxRunEvent {
		return out
	}
	out.Truncated = true
	for k, v := range out.Data {
		out.Data[k] = clipTexts(v)
	}
	if size() > maxRunEvent {
		out.Data = map[string]any{}
	}
	return out
}

func clipTexts(v any) any {
	switch t := v.(type) {
	case string:
		return clipRunes(t, maxRunEventText)
	case []any:
		c := make([]any, len(t))
		for i, x := range t {
			c[i] = clipTexts(x)
		}
		return c
	case map[string]any:
		c := make(map[string]any, len(t))
		for k, x := range t {
			c[k] = clipTexts(x)
		}
		return c
	}
	return v
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func placeholders(n int) string { return "?" + strings.Repeat(", ?", n-1) }
