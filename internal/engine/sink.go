package engine

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Sink is the engine's poller.Sink (and poller.PollObserver).
type Sink struct{ e *Engine }

// Sink returns the poller.Sink that feeds forge events to the engine.
func (e *Engine) Sink() Sink { return Sink{e: e} }

// Handle implements poller.Sink. The event goes to the live runs of its
// item first (and of the pull requests their steps opened): a cancel_on
// case, the open wait's case, or a command a later wait takes early. A
// workflow one of whose runs took the event starts no new run from it.
// Then every enabled workflow of the repository whose trigger matches may
// start a run.
//
// It returns an error, so the poller delivers the event again, only for
// storage errors and transient forge trouble: run_events and the unique
// dedupe key make whatever succeeded the first time harmless to repeat. A
// trigger over a flood cap comes back as a *forge.SkippedEvent.
func (s Sink) Handle(ctx context.Context, repo forge.Repository, ev forge.Event) error {
	return s.e.handle(ctx, repo, ev)
}

// Polled implements poller.PollObserver: the watcher looks for the events
// no forge event reports (watch.go).
func (s Sink) Polled(ctx context.Context, repo forge.Repository) error {
	return s.e.polled(ctx, repo)
}

// settled is what one event came to, for the reactions afterwards.
type settled struct {
	taken    bool
	started  bool
	cancel   bool
	refused  bool
	exists   bool
	skipped  []string
	observed []observed
}

type observed struct {
	def     *workflow.Definition
	name    string
	verdict steps.Verdict
	state   string
}

func (e *Engine) handle(ctx context.Context, repo forge.Repository, ev forge.Event) error {
	names, sender, rerun := e.neutralNames(ev.Kind)
	if len(names) == 0 {
		return nil
	}
	fg, err := e.o.Forges.ForConnection(ctx, repo.ConnectionID)
	if err != nil {
		if _, broken := forge.ConnectionProblem(err); !broken {
			return fmt.Errorf("forge connection: %w", err)
		}
		e.log.WarnContext(ctx, "engine: no forge for event; dropped", "repository", repo.Repo.FullName(), "err", err)
		return nil
	}
	// Trigger ids name the repository: a run also takes events of pull
	// requests its steps opened elsewhere, where the forge's ids may repeat.
	in := &incoming{names: names, repoID: repo.ID, subject: ev.Subject, triggerID: repo.ID + "/" + ev.TriggerID(), ev: ev,
		rerun: rerun, sender: sender}
	if ev.Comment != nil {
		me, err := selfOf(ctx, fg)
		if err != nil {
			return err
		}
		// The assistant's own comments are no events: its plan comment must
		// not answer its own wait.
		if me.is(ev.Comment.Author.Login) {
			return nil
		}
		if cmd, ok := forge.ParseCommandFor(ev.Comment.Body, e.o.Trigger, fg.Handle()); ok {
			in.cmd = &cmd
		}
	}
	if sender {
		in.author = eventAuthor(ev)
	}
	if in.author != "" {
		in.writer = writerCheck(fg, repo.Repo, in.author)
		in.itemAuthor = e.openerOf(fg, repo, in)
	}
	var res settled
	if err := e.offerAll(ctx, fg, repo, in, &res); err != nil {
		return err
	}
	e.react(ctx, fg, repo, in, &res)
	e.observe(ctx, fg, repo, in, &res)
	if len(res.skipped) > 0 {
		return &forge.SkippedEvent{Reason: strings.Join(res.skipped, " ")}
	}
	return nil
}

func (e *Engine) offerAll(ctx context.Context, fg forge.Forge, repo forge.Repository, in *incoming, res *settled) error {
	consumed := map[string]bool{}
	ids, err := e.liveRunsAt(ctx, repo.ID, in.subject)
	if err != nil {
		return err
	}
	for _, id := range ids {
		wf, err := e.offer(ctx, fg, repo, id, in, res)
		if err != nil {
			return err
		}
		if wf != "" {
			consumed[wf] = true
		}
	}
	wfs, err := e.listeners(ctx, repo.ID)
	if err != nil {
		return err
	}
	for _, l := range wfs {
		wf := l.wf
		if consumed[wf.ID] {
			continue
		}
		if err := e.tryStart(ctx, fg, repo, l, in, res); err != nil {
			if store.IsUniqueViolation(err) {
				// Another delivery of the same event won the race; its run is
				// the one.
				continue
			}
			if forge.Transient(err) || !isForgeError(err) {
				return err
			}
			e.log.WarnContext(ctx, "engine: workflow could not evaluate event; dropped", "workflow", wf.Name,
				"repository", repo.Repo.FullName(), "number", in.subject.Number, "err", err)
		}
	}
	if in.cmd != nil && !res.taken && !res.started && !res.refused && !res.exists && len(res.skipped) == 0 {
		named, err := e.namesCommand(ctx, repo, wfs, in)
		if err != nil {
			return err
		}
		// A command a workflow here knows, from someone who may give it,
		// that nothing took (a stop after the run ended, an approve with
		// nothing waiting) is answered as refused rather than ignored.
		res.refused = named
	}
	return nil
}

// namesCommand reports whether one of wfs names in's command for its item:
// a trigger, a cancel_on case or a wait case with that command, whose from
// lets the author give it, for the kind of item the workflow runs on, or
// with of for a pull request a run of the workflow opened. Only people
// with write access count, so nobody else gets an answer either way.
func (e *Engine) namesCommand(ctx context.Context, repo forge.Repository, wfs []listening, in *incoming) (bool, error) {
	kind := kindOf(in.subject)
	for _, l := range wfs {
		wf, def := l.wf, l.wf.run
		here := listenersAt(def, l.on)
		kinds := map[string]bool{}
		for _, h := range here {
			t := h.Match
			k := t.On
			if t.Event != "" {
				if et, ok := e.catalog.Event(t.Event); ok {
					k = et.Item
				}
			}
			switch k {
			case workflow.OnIssue, workflow.OnPull:
				kinds[k] = true
			default:
				kinds[workflow.OnIssue], kinds[workflow.OnPull] = true, true
			}
		}
		var ms []workflow.Match
		for _, h := range here {
			if t := h.Match; t.Command != "" {
				t.Of = ""
				ms = append(ms, t)
			}
		}
		addCases := func(cs workflow.Cases) {
			for _, list := range cs {
				ms = append(ms, list...)
			}
		}
		addCases(def.CancelOn)
		eachStep(def, func(s *workflow.Step, _ string) {
			if s.Repeat != nil {
				addCases(s.Repeat.CancelOn)
			}
			if s.Wait != nil {
				addCases(s.Wait.For)
			}
		})
		for _, m := range ms {
			if m.Command != in.cmd.Name || (m.On != "" && m.On != kind) {
				continue
			}
			if len(m.From) > 0 && (in.author == "" || !containsFold(m.From, in.author)) {
				continue
			}
			if m.Of == "" {
				if !kinds[kind] {
					continue
				}
			} else {
				var n int
				if err := e.o.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM run_targets t JOIN runs r ON r.id = t.run_id
					WHERE r.workflow_id = ? AND t.repository_id = ? AND t.item_kind = ? AND t.item_number = ?`,
					wf.ID, repo.ID, kind, in.subject.Number).Scan(&n); err != nil {
					return false, err
				}
				if n == 0 {
					continue
				}
			}
			if in.writer == nil {
				return false, nil
			}
			return in.writer(ctx)
		}
	}
	return false, nil
}

// isForgeError reports whether err came from the forge rather than from
// storage: those that are not transient fail the same way again, so the
// event is dropped for that workflow instead of redelivered.
func isForgeError(err error) bool {
	for _, target := range []error{forge.ErrNotFound, forge.ErrUnauthorized, forge.ErrForbidden, forge.ErrNotInstalled,
		forge.ErrInvalid, forge.ErrConflict} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// liveRunsAt lists the live real runs on an item: its own, and those whose
// steps opened it, whatever repository the run is about.
func (e *Engine) liveRunsAt(ctx context.Context, repoID string, s forge.Subject) ([]string, error) {
	return queryIDs(ctx, e.o.DB, `SELECT id FROM runs WHERE state IN ('running', 'waiting') AND dry_run = 0
		AND ((repository_id = ? AND item_kind = ? AND item_number = ?) OR id IN (SELECT run_id FROM run_targets
			WHERE repository_id = ? AND item_kind = ? AND item_number = ?))
		ORDER BY created_at, id`, repoID, kindOf(s), s.Number, repoID, kindOf(s), s.Number)
}

// listening is an enabled workflow on a repository with the indexes of
// its repository triggers that listen there.
type listening struct {
	wf Workflow
	on []int
}

// listenersAt are the matchers of def's repository triggers among on: a
// trigger starts runs only on the repositories it names.
func listenersAt(def *workflow.Definition, on []int) []workflow.Listener {
	var out []workflow.Listener
	for _, l := range def.Listeners() {
		if slices.Contains(on, l.Trigger) {
			out = append(out, l)
		}
	}
	return out
}

// listeners are the enabled workflows on a repository.
func (e *Engine) listeners(ctx context.Context, repoID string) ([]listening, error) {
	rows, err := e.o.DB.QueryContext(ctx, `SELECT w.id, wr.triggers FROM workflows w JOIN workflow_repositories wr ON wr.workflow_id = w.id
		WHERE wr.repository_id = ? AND w.enabled = 1 AND w.deleted_at IS NULL ORDER BY w.created_at, w.id`, repoID)
	if err != nil {
		return nil, err
	}
	type row struct {
		id string
		on []int
	}
	var found []row
	for rows.Next() {
		var r row
		var raw string
		if err := rows.Scan(&r.id, &raw); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &r.on); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("engine: triggers of workflow %s on repository %s: %w", r.id, repoID, err)
		}
		found = append(found, r)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	out := make([]listening, 0, len(found))
	for _, r := range found {
		w, err := e.Workflow(ctx, r.id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, listening{wf: w, on: r.on})
	}
	return out, nil
}

// triggersOn are the indexes of the repository triggers of a workflow's
// current version that listen on a repository; ok is false when none do.
func triggersOn(ctx context.Context, q store.Querier, workflowID, repoID string) (on []int, ok bool, err error) {
	var raw string
	err = q.QueryRowContext(ctx, `SELECT triggers FROM workflow_repositories WHERE workflow_id = ? AND repository_id = ?`,
		workflowID, repoID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if err := json.Unmarshal([]byte(raw), &on); err != nil {
		return nil, false, fmt.Errorf("engine: triggers of workflow %s on repository %s: %w", workflowID, repoID, err)
	}
	return on, true, nil
}

// record is the event as templates read it, with its item, built once.
func (e *Engine) record(ctx context.Context, fg forge.Forge, repo forge.Repository, in *incoming) (map[string]any, error) {
	if in.record != nil {
		return in.record, nil
	}
	ref, err := e.repoRef(ctx, repo)
	if err != nil {
		return nil, err
	}
	me, err := selfOf(ctx, fg)
	if err != nil {
		return nil, err
	}
	var item map[string]any
	switch {
	case in.ev.Issue != nil:
		item = issueData(*in.ev.Issue, ref, me)
	case in.ev.Pull != nil:
		item = pullData(*in.ev.Pull, ref, me)
	default:
		if item, err = e.fetchItem(ctx, fg, repo, in.subject); err != nil {
			return nil, err
		}
	}
	name := in.names[0]
	var comment, command map[string]any
	if c := in.ev.Comment; c != nil {
		comment = commentData(*c)
		if in.cmd != nil {
			command = commandData(c.Body, *in.cmd)
		}
	}
	author := ""
	if in.sender {
		author = in.author
	}
	rec := eventData(name, author, item, comment, command)
	v, err := roundTrip(rec)
	if err != nil {
		return nil, err
	}
	in.record, _ = v.(map[string]any)
	return in.record, nil
}

// targetsOf resolves a matcher's of for a run: the pull request the step
// opened in its repository, or for a step that posted a comment on the
// run's item, that item. A comment posted elsewhere names no item the
// run knows.
func targetsOf(st *state) targetFunc {
	return func(of string) (place, bool) {
		last := latestDone(st, of)
		if last == nil {
			return place{}, false
		}
		repoID := cmp.Or(last.Watch.RepositoryID, st.run.RepositoryID)
		switch {
		case last.Watch.Pull > 0:
			return place{repoID, forge.PullSubject(last.Watch.Pull)}, true
		case last.Watch.CommentID > 0 && repoID == st.run.RepositoryID:
			return place{repoID, st.run.Subject}, true
		}
		return place{}, false
	}
}

// offer hands the event to one live run. It returns the run's workflow id
// when the run took the event. A guarded write that finds the run moved
// on meanwhile reads it again, a few times at most.
func (e *Engine) offer(ctx context.Context, fg forge.Forge, repo forge.Repository, runID string, in *incoming, res *settled) (string, error) {
	for range 3 {
		wf, err := e.offerOnce(ctx, fg, repo, runID, in, res)
		if errors.Is(err, errLost) {
			continue
		}
		return wf, err
	}
	return "", nil
}

func (e *Engine) offerOnce(ctx context.Context, fg forge.Forge, repo forge.Repository, runID string, in *incoming, res *settled) (string, error) {
	st, err := e.loadState(ctx, runID)
	if err != nil {
		return "", err
	}
	if !st.run.Live() {
		return "", nil
	}
	wf := st.run.WorkflowID
	var seen int
	if err := e.o.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM run_events WHERE run_id = ? AND trigger_id = ?`,
		runID, in.triggerID).Scan(&seen); err != nil {
		return "", err
	}
	if seen > 0 {
		return wf, nil
	}
	item := place{st.run.RepositoryID, st.run.Subject}
	targets := targetsOf(st)
	match := func(m workflow.Match) (bool, error) { return matches(ctx, m, in, &item, targets) }

	// cancel_on of the workflow, then of the repeats the run is inside.
	cancels := []workflow.Cases{st.def.CancelOn}
	for _, r := range st.list {
		if r.Kind == kindRepeat && r.State == StateRunning {
			if s := st.def.StepAt(r.Path); s != nil && s.Repeat != nil {
				cancels = append(cancels, s.Repeat.CancelOn)
			}
		}
	}
	for _, cs := range cancels {
		for _, name := range slices.Sorted(maps.Keys(cs)) {
			for _, m := range cs[name] {
				ok, err := match(m)
				if err != nil || !ok {
					if err != nil {
						return "", err
					}
					continue
				}
				rec, err := e.record(ctx, fg, repo, in)
				if err != nil {
					return "", err
				}
				reason := fmt.Sprintf("Cancelled by %s.", describeEvent(in))
				taken, err := e.cancelRun(ctx, runID, name, reason, rec, in.triggerID)
				if isStateError(err) {
					return "", errLost
				}
				if err != nil {
					return "", err
				}
				if taken {
					res.taken, res.cancel = true, true
				}
				return wf, nil
			}
		}
	}

	// The open wait.
	if st.run.State == StateWaiting {
		for _, r := range st.list {
			if r.Kind != kindWait || r.State != StateWaiting {
				continue
			}
			s := st.def.StepAt(r.Path)
			if s == nil || s.Wait == nil {
				continue
			}
			for _, name := range slices.Sorted(maps.Keys(s.Wait.For)) {
				for _, m := range s.Wait.For[name] {
					ok, err := match(m)
					if err != nil {
						return "", err
					}
					if !ok {
						continue
					}
					rec, err := e.record(ctx, fg, repo, in)
					if err != nil {
						return "", err
					}
					taken, err := e.consumeWait(ctx, st, &r, name, rec, in.triggerID, nil)
					if err != nil {
						return "", err
					}
					res.taken = res.taken || taken
					return wf, nil
				}
			}
		}
	}

	// A command a later wait takes early; one that matches only waits
	// without early is refused.
	if in.cmd == nil {
		return "", nil
	}
	refused := false
	var hit bool
	var err2 error
	eachStep(st.def, func(s *workflow.Step, path string) {
		if hit || err2 != nil || s.Wait == nil {
			return
		}
		for _, name := range slices.Sorted(maps.Keys(s.Wait.For)) {
			for _, m := range s.Wait.For[name] {
				if m.Command == "" {
					continue
				}
				ok, err := match(m)
				if err != nil {
					err2 = err
					return
				}
				if !ok {
					continue
				}
				if m.Early && ahead(st, path) {
					hit = true
					return
				}
				refused = true
			}
		}
	})
	if err2 != nil {
		return "", err2
	}
	if hit {
		rec, err := e.record(ctx, fg, repo, in)
		if err != nil {
			return "", err
		}
		if err := e.keepEarly(ctx, st, in, rec); err != nil {
			return "", err
		}
		res.taken = true
		return wf, nil
	}
	if refused {
		res.refused = true
	}
	return "", nil
}

// ahead reports whether the wait at path may still open in this run: it
// comes after where the run is, or it is inside a repeat the run is in,
// which may loop back to it.
func ahead(st *state, path string) bool {
	pos := ""
	for _, r := range st.list {
		if strings.HasPrefix(r.Path, "finally") || container(r.Kind) || untaken(st, r.Path, r.Iteration) {
			// A branch writes the rows of its untaken arms when it starts, so
			// they do not show how far the run is.
			continue
		}
		if pos == "" || pathLess(pos, r.Path) {
			pos = r.Path
		}
	}
	for _, r := range st.list {
		// A wait in an arm its branch did not take never opens in this
		// iteration.
		if r.Kind != kindBranch || !strings.HasPrefix(path, r.Path+".branch.") {
			continue
		}
		if s := st.def.StepAt(r.Path); s != nil {
			if l := armList(s, r.Path, r.Outcome); l == nil || !strings.HasPrefix(path, l.Path+"[") {
				return insideRunningRepeat(st, path)
			}
		}
	}
	if pos == "" || pathLess(pos, path) {
		return true
	}
	return insideRunningRepeat(st, path)
}

// untaken reports whether the step at path in iteration iter is in an arm
// its branch did not take there.
func untaken(st *state, path, iter string) bool {
	for _, r := range st.list {
		if r.Kind != kindBranch || !strings.HasPrefix(path, r.Path+".branch.") || !within(iter, r.Iteration) {
			continue
		}
		if s := st.def.StepAt(r.Path); s != nil {
			if l := armList(s, r.Path, r.Outcome); l == nil || !strings.HasPrefix(path, l.Path+"[") {
				return true
			}
		}
	}
	return false
}

// within reports whether iteration iter is outer or an iteration inside it.
func within(iter, outer string) bool {
	return outer == "" || iter == outer || strings.HasPrefix(iter, outer+".")
}

// insideRunningRepeat reports whether path is inside a repeat the run is
// in, which may loop back to it.
func insideRunningRepeat(st *state, path string) bool {
	for _, r := range st.list {
		if r.Kind == kindRepeat && r.State == StateRunning && strings.HasPrefix(path, r.Path+".") {
			return true
		}
	}
	return false
}

// pathLess orders step paths in document order.
func pathLess(a, b string) bool {
	ia, ib := pathIndexes(a), pathIndexes(b)
	for i := range min(len(ia), len(ib)) {
		if ia[i] != ib[i] {
			return ia[i] < ib[i]
		}
	}
	return len(ia) < len(ib)
}

func pathIndexes(p string) []int {
	var out []int
	for {
		i := strings.IndexByte(p, '[')
		if i < 0 {
			return out
		}
		j := strings.IndexByte(p[i:], ']')
		if j < 0 {
			return out
		}
		n, _ := strconv.Atoi(p[i+1 : i+j])
		out = append(out, n)
		p = p[i+j+1:]
	}
}

func describeEvent(in *incoming) string {
	if in.cmd != nil {
		if in.author != "" {
			return fmt.Sprintf("the command %s from %s", in.cmd.Name, in.author)
		}
		return "the command " + in.cmd.Name
	}
	return "the event " + in.names[0]
}

// consumeWait takes an event for the run's open wait: the event recorded
// under its trigger id, the wait done with the case's name, the run
// running again, all in one transaction. seen are feedback items the event
// counts, recorded with it so each counts once.
func (e *Engine) consumeWait(ctx context.Context, st *state, row *stepRow, outcome string, rec map[string]any, triggerID string, seen []string) (bool, error) {
	return e.consumeWaitBefore(ctx, st, row, outcome, rec, triggerID, seen, false)
}

// consumeWaitBefore is consumeWait; with beforeDeadline the wait must not
// have reached its deadline either, which a dashboard answer needs: a
// person answers what they see, and a timeout the tick has not written yet
// has still happened.
func (e *Engine) consumeWaitBefore(ctx context.Context, st *state, row *stepRow, outcome string, rec map[string]any, triggerID string, seen []string, beforeDeadline bool) (bool, error) {
	now := e.now()
	var taken bool
	err := e.tx(ctx, "consume-wait", func(tx *sql.Tx) error {
		ok, err := takeEvent(ctx, tx, st.run.ID, triggerID, "wait", now)
		if err != nil || !ok {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE run_steps SET state = 'done', outcome = ?, event = ?, finished_at = ?, updated_at = ?
			WHERE id = ? AND state = 'waiting' AND (? = 0 OR deadline > ?)`, outcome, mustJSON(rec), store.Millis(now), store.Millis(now),
			row.ID, beforeDeadline, store.Millis(now))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errLost
		}
		for _, k := range seen {
			if _, err := takeEvent(ctx, tx, st.run.ID, k, "seen", now); err != nil {
				return err
			}
		}
		res, err = tx.ExecContext(ctx, `UPDATE runs SET state = 'running', next_at = NULL, `+bumpRun+`
			WHERE id = ? AND state = 'waiting'`, store.Millis(now), st.run.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errLost
		}
		taken = true
		return nil
	})
	if err != nil {
		return false, err
	}
	if taken {
		e.Wake()
	}
	return taken, nil
}

// earlyRecord is a command kept for a wait still to come.
type earlyRecord struct {
	Event        map[string]any `json:"event"`
	RepositoryID string         `json:"repository_id"`
	Subject      forge.Subject  `json:"subject"`
	Command      string         `json:"command"`
	Args         string         `json:"args,omitempty"`
	Author       string         `json:"author"`
}

// keepEarly keeps a command for a later wait. The write is guarded by
// what the offer read, so a wait that opened meanwhile gets the command
// offered again instead of keeping it for a wait that already passed.
func (e *Engine) keepEarly(ctx context.Context, st *state, in *incoming, rec map[string]any) error {
	er := earlyRecord{Event: rec, RepositoryID: in.repoID, Subject: in.subject, Command: in.cmd.Name, Args: in.cmd.Args, Author: in.author}
	now := store.Millis(e.now())
	return e.tx(ctx, "keep-early", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO run_events (run_id, trigger_id, use, event, created_at)
			SELECT ?, ?, 'early', ?, ? WHERE EXISTS (SELECT 1 FROM runs WHERE id = ? AND state = ? AND updated_at = ?)
			ON CONFLICT DO NOTHING`, st.run.ID, in.triggerID, mustJSON(er), now, st.run.ID, st.run.State,
			store.Millis(st.run.UpdatedAt))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errLost
		}
		return nil
	})
}

// earlyPick is the kept command a wait takes when it opens.
type earlyPick struct {
	triggerID string
	outcome   string
	event     map[string]any
}

// earlyFor finds the oldest kept command one of the wait's early matchers
// takes. Each was checked for write access when it was kept.
func (e *Engine) earlyFor(ctx context.Context, q store.Querier, st *state, s *workflow.Step) (*earlyPick, error) {
	rows, err := q.QueryContext(ctx, `SELECT trigger_id, event FROM run_events WHERE run_id = ? AND use = 'early' AND used_at IS NULL
		ORDER BY created_at, rowid`, st.run.ID)
	if err != nil {
		return nil, err
	}
	type kept struct {
		id string
		er earlyRecord
	}
	var list []kept
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			_ = rows.Close()
			return nil, err
		}
		var er earlyRecord
		if err := json.Unmarshal([]byte(raw), &er); err != nil {
			continue
		}
		er.Event = decodeMap(mustJSON(er.Event))
		list = append(list, kept{id, er})
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	item := place{st.run.RepositoryID, st.run.Subject}
	targets := targetsOf(st)
	for _, k := range list {
		in := &incoming{names: []string{"comment.created"}, cmd: &forge.Command{Name: k.er.Command, Args: k.er.Args},
			repoID: k.er.RepositoryID, subject: k.er.Subject, author: k.er.Author, sender: true, triggerID: k.id,
			writer: func(context.Context) (bool, error) { return true, nil }}
		for _, name := range slices.Sorted(maps.Keys(s.Wait.For)) {
			for _, m := range s.Wait.For[name] {
				if !m.Early {
					continue
				}
				ok, err := matches(ctx, m, in, &item, targets)
				if err != nil {
					return nil, err
				}
				if ok {
					return &earlyPick{triggerID: k.id, outcome: name, event: k.er.Event}, nil
				}
			}
		}
	}
	return nil, nil
}

// tryStart starts a run of wf when one of its triggers matches: the
// workflow's free conditions decide first, then the dedupe key, then
// if_running and, for automatic runs, the flood caps, all in the
// transaction that inserts the run. Questions for a model are only asked
// once the run exists and passed the caps.
func (e *Engine) tryStart(ctx context.Context, fg forge.Forge, repo forge.Repository, l listening, in *incoming, res *settled) error {
	wf, def := l.wf, l.wf.run
	var trig *workflow.Match
	for _, h := range listenersAt(def, l.on) {
		ok, err := matches(ctx, h.Match, in, nil, nil)
		if err != nil {
			return err
		}
		if ok {
			trig = &h.Match
			break
		}
	}
	if trig == nil {
		return nil
	}
	rec, err := e.record(ctx, fg, repo, in)
	if err != nil {
		return err
	}
	item, _ := rec["item"].(map[string]any)
	if in.cmd == nil {
		if mine, err := e.createdByWorkflow(ctx, item, wf.ID); err != nil || mine {
			if mine {
				e.log.InfoContext(ctx, "engine: an issue a run of the workflow opened does not start it again", "workflow", wf.Name,
					"repository", repo.Repo.FullName(), "number", in.subject.Number)
			}
			return err
		}
	}
	if ok, decided := e.freeCheck(ctx, wf.Name, def.If, map[string]any{"item": item, "event": rec}); decided && !ok {
		if in.cmd != nil {
			res.refused = true
			res.observed = append(res.observed, observed{def: def, name: wf.Name, verdict: steps.VerdictRefused})
		}
		return nil
	}
	if in.cmd == nil {
		refused, err := e.startCheck(ctx, fg, repo, def, in)
		if err != nil || refused {
			return err
		}
	}
	scope := onceScope(trig, def, item, in.triggerID)
	manual := in.cmd != nil
	nr := newRun{workflow: wf, repo: repo, subject: in.subject, key: dedupeKey(wf.ID, repo.ID, in.subject, scope),
		item: item, event: rec, triggerID: in.triggerID, automatic: !manual, author: eventAuthor(in.ev)}
	caps := e.caps(ctx)
	var verdict steps.Verdict
	var state string
	err = e.tx(ctx, "start-run", func(tx *sql.Tx) error {
		verdict, state = "", ""
		if open, err := stillOpen(ctx, tx, wf.ID, false); err != nil || !open {
			return err
		}
		var id, cur, supersede string
		err := tx.QueryRowContext(ctx, `SELECT id, state FROM runs WHERE dedupe_key = ?`, nr.key).Scan(&id, &cur)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		default:
			var again int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM run_events WHERE run_id = ? AND trigger_id = ?`,
				id, in.triggerID).Scan(&again); err != nil {
				return err
			}
			rerunnable := cur == StateFailed || cur == StateCancelled || cur == StateSkipped
			if again > 0 || !rerunnable || (!manual && !in.rerun) {
				verdict, state = steps.VerdictExists, cur
				return nil
			}
			supersede = id
		}
		live, err := liveRunsOf(ctx, tx, wf.ID, repo.ID, in.subject)
		if err != nil {
			return err
		}
		if len(live) > 0 {
			if def.IfRunning != workflow.IfRunningReplace {
				verdict = steps.VerdictRefused
				return nil
			}
			if nr.automatic {
				asked, err := livePeopleRunsOf(ctx, tx, wf.ID, repo.ID, in.subject)
				if err != nil {
					return err
				}
				if asked {
					verdict = steps.VerdictRefused
					return nil
				}
			}
			if err := e.replaceTx(ctx, tx, live); err != nil {
				return err
			}
		}
		if nr.automatic {
			if err := capCheck(ctx, tx, caps, nr, e.now(), wf.Name); err != nil {
				return err
			}
		}
		if err := supersedeTx(ctx, tx, supersede); err != nil {
			return err
		}
		if _, err := e.insertRunTx(ctx, tx, nr); err != nil {
			return err
		}
		verdict, state = steps.VerdictQueued, StateRunning
		return nil
	})
	if skip, ok := errors.AsType[*forge.SkippedEvent](err); ok {
		e.log.WarnContext(ctx, "engine: automatic trigger skipped by a flood cap", "workflow", wf.Name,
			"repository", repo.Repo.FullName(), "number", in.subject.Number, "author", nr.author)
		res.skipped = append(res.skipped, skip.Reason)
		return nil
	}
	if err != nil {
		return err
	}
	if verdict == "" {
		return nil
	}
	switch verdict {
	case steps.VerdictQueued:
		res.started = true
		e.log.InfoContext(ctx, "run started", "workflow", wf.Name, "repository", repo.Repo.FullName(), "number", in.subject.Number,
			"trigger", in.names[0])
		e.Wake()
	case steps.VerdictRefused:
		if manual {
			res.refused = true
		}
	case steps.VerdictExists:
		res.exists = res.exists || manual
	}
	res.observed = append(res.observed, observed{def: def, name: wf.Name, verdict: verdict, state: state})
	return nil
}

// supersedeTx frees the dedupe key of the old run id (none for "") for
// the run about to be inserted in the same transaction. Only then: a
// trigger if_running or a cap turns away must still find the key taken.
func supersedeTx(ctx context.Context, tx *sql.Tx, id string) error {
	if id == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE runs SET dedupe_key = dedupe_key || '|superseded:' || id WHERE id = ?`, id)
	return err
}

// freeCheck decides c from field checks alone; decided is false when only
// a question to a model could. A condition that cannot be evaluated starts
// nothing, and says why in the log.
func (e *Engine) freeCheck(ctx context.Context, name string, c *workflow.Condition, data map[string]any) (ok, decided bool) {
	ok, err := workflow.Evaluate(c, data, func(string, float64) (bool, error) { return false, errUndecided })
	if errors.Is(err, errUndecided) {
		return false, false
	}
	if err != nil {
		e.log.WarnContext(ctx, "engine: the workflow's condition cannot be evaluated; no run started", "workflow", name, "err", err)
		return false, true
	}
	return ok, true
}

var errUndecided = errors.New("engine: needs a model")

// floodCaps are the settings max_auto_runs_per_repo and
// max_auto_runs_per_author_hour.
type floodCaps struct {
	perRepo       int
	perAuthorHour int
}

func (e *Engine) caps(ctx context.Context) floodCaps {
	c := floodCaps{perRepo: store.DefaultMaxAutoRunsPerRepo, perAuthorHour: store.DefaultMaxAutoRunsPerAuthorHour}
	if v, ok, err := store.GetSettingAs[int](ctx, e.o.DB, store.SettingMaxAutoRunsPerRepo); err == nil && ok && v > 0 {
		c.perRepo = v
	}
	if v, ok, err := store.GetSettingAs[int](ctx, e.o.DB, store.SettingMaxAutoRunsPerAuthorHour); err == nil && ok && v > 0 {
		c.perAuthorHour = v
	}
	return c
}

// capCheck refuses a new automatic run over the flood caps: too many
// automatic runs of the repository running (waiting ones do not count:
// they cost nothing), or too many from one author within the hour. It runs
// in the transaction that inserts the run, so two triggers cannot both take
// the last slot.
func capCheck(ctx context.Context, tx *sql.Tx, c floodCaps, nr newRun, now time.Time, name string) error {
	var live int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE repository_id = ? AND automatic = 1 AND state = 'running'`,
		nr.repo.ID).Scan(&live); err != nil {
		return err
	}
	if live >= c.perRepo {
		return &forge.SkippedEvent{Reason: fmt.Sprintf("This repository already has %d of at most %d automatic runs "+
			"(setting max_auto_runs_per_repo), so a trigger of %q on #%d was skipped. Run it by hand or with a comment command if it is needed.",
			live, c.perRepo, name, nr.subject.Number)}
	}
	if nr.author == "" {
		return nil
	}
	var recent int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE repository_id = ? AND automatic = 1 AND author = ?
		AND created_at >= ?`, nr.repo.ID, nr.author, store.Millis(now.Add(-time.Hour))).Scan(&recent); err != nil {
		return err
	}
	if recent >= c.perAuthorHour {
		return &forge.SkippedEvent{Reason: fmt.Sprintf("%s started %d automatic runs on this repository within the last hour "+
			"(setting max_auto_runs_per_author_hour), so a trigger of %q on #%d was skipped.", nr.author, recent, name, nr.subject.Number)}
	}
	return nil
}

// maxCreatedChain bounds how far createdByWorkflow follows issues back.
// A chain that long is workflows feeding each other, so it ends there.
const maxCreatedChain = 10

// createdByWorkflow reports whether item is an issue the assistant opened
// with forge.open_issue in a run that goes back to the workflow wfID: in
// a run of it, or in a run started by such an issue (or by workflow.start)
// in turn. Its automatic triggers must not start that workflow again, or an
// issue.opened trigger that opens an issue would loop, alone or through
// other workflows. Only the assistant's own issues count, since anyone can
// write the marker into an issue of theirs.
func (e *Engine) createdByWorkflow(ctx context.Context, item map[string]any, wfID string) (bool, error) {
	runID := createdBy(item)
	for range maxCreatedChain {
		if runID == "" {
			return false, nil
		}
		var owner, parent, data string
		err := e.o.DB.QueryRowContext(ctx, `SELECT workflow_id, parent_run_id, data FROM runs WHERE id = ?`, runID).Scan(&owner, &parent, &data)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil || owner == wfID {
			return err == nil, err
		}
		if runID = parent; runID == "" {
			from, _ := decodeMap(data)["item"].(map[string]any)
			runID = createdBy(from)
		}
	}
	return true, nil
}

// createdBy is the run whose step opened item, "" when none did.
func createdBy(item map[string]any) string {
	if mine, _ := item["by_assistant"].(bool); !mine {
		return ""
	}
	body, _ := item["body"].(string)
	return steps.CreatedByRun(body)
}

// startCheck asks the step types of def that can know it (steps.StartChecker)
// whether an automatic trigger has anything to do. It runs before the run
// exists, so a refusal queues no job and asks no model. Each step type is
// asked once, with the inputs as the definition wrote them.
func (e *Engine) startCheck(ctx context.Context, fg forge.Forge, repo forge.Repository, def *workflow.Definition, in *incoming) (bool, error) {
	var refusal string
	var failure error
	done := map[string]bool{}
	eachStep(def, func(s *workflow.Step, _ string) {
		if done[s.Uses] || refusal != "" || failure != nil {
			return
		}
		done[s.Uses] = true
		chk, ok := e.impl(s.Uses).(steps.StartChecker)
		if !ok {
			return
		}
		why, err := chk.CheckStart(ctx, steps.StartCheck{Repository: repo, Forge: fg, Event: in.ev, Subject: in.subject, Inputs: s.With})
		refusal, failure = why, err
	})
	if failure != nil {
		return false, failure
	}
	if refusal != "" {
		e.log.InfoContext(ctx, "engine: automatic trigger refused before a run", "repository", repo.Repo.FullName(),
			"number", in.subject.Number, "reason", refusal)
	}
	return refusal != "", nil
}
