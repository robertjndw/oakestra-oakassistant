package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Workflow is a stored workflow with its current version.
type Workflow struct {
	ID      string
	Name    string
	Enabled bool
	Version int
	// Definition is the current version as written, settings included.
	Definition *workflow.Definition
	CreatedAt  time.Time
	UpdatedAt  time.Time
	// run is Definition expanded (workflow.Expand): what the engine
	// matches events against and runs.
	run *workflow.Definition
}

// Version is one stored version of a workflow.
type Version struct {
	Version    int
	Definition *workflow.Definition
	CreatedBy  string
	CreatedAt  time.Time
}

// SaveRequest creates a workflow (ID empty) or saves a new version of one.
type SaveRequest struct {
	ID         string
	Definition *workflow.Definition
	// Enabled is the state after the save; nil keeps it (enabled for a new
	// workflow).
	Enabled *bool
	// By is the admin's login, stored with the version.
	By string
	// BaseVersion, when set, is the version the change was made on; a
	// save over a newer version is refused with a *ConflictError.
	BaseVersion int
}

// Saved is the result of a save: the workflow and warnings that do not
// stop the save (a start_workflow target that does not exist yet).
type Saved struct {
	Workflow Workflow
	Warnings []string
}

// assignedEvent is the trigger only one enabled workflow per repository may
// have: two would both act on one assignment.
const assignedEvent = "issue.assigned_to_assistant"

// Save validates d and stores it as a new version. Runs in progress keep
// the version they started with; new runs take this one. A definition
// with problems is refused with workflow.Problems, each with a path and a
// sentence: what Validate finds, step types this server does not have,
// repositories or connections that do not exist, a private repository
// feeding a public one without allow_private_to_public, and a second
// enabled workflow listening to issue.assigned_to_assistant on a
// repository.
func (e *Engine) Save(ctx context.Context, req SaveRequest) (Saved, error) {
	chk, err := e.check(ctx, req.Definition)
	if err != nil {
		return Saved{}, err
	}
	var id string
	err = e.tx(ctx, "save-workflow", func(tx *sql.Tx) error {
		var err error
		id, err = e.saveTx(ctx, tx, req, chk)
		return err
	})
	if err != nil {
		return Saved{}, err
	}
	e.wakeTriggers()
	w, err := e.Workflow(ctx, id)
	if err != nil {
		return Saved{}, err
	}
	warnings, err := e.startTargetWarnings(ctx, req.Definition)
	return Saved{Workflow: w, Warnings: warnings}, err
}

// Validate runs every check Save runs that does not depend on other
// workflows' state, and stores nothing: problems refuse a save, warnings
// do not. The assignment trigger's one-per-repository rule is checked
// only by the save itself, inside its transaction.
func (e *Engine) Validate(ctx context.Context, d *workflow.Definition) (workflow.Problems, []string, error) {
	if _, err := e.check(ctx, d); err != nil {
		if ps, ok := errors.AsType[workflow.Problems](err); ok {
			return ps, nil, nil
		}
		return nil, nil, err
	}
	warnings, err := e.startTargetWarnings(ctx, d)
	return nil, warnings, err
}

// checked is a definition that passed Save's checks: its canonical JSON,
// the ids of the repositories it listens to, and whether it listens to
// the assignment, as its settings have it.
type checked struct {
	raw      []byte
	listen   []string
	assigned bool
	// run is the expanded definition, whose triggers workflow_triggers
	// follows.
	run *workflow.Definition
}

// check runs Save's checks that read only definitions, repositories and
// the forge's visibility, outside any transaction. Everything past
// workflow.Validate looks at the expanded definition, the one that would
// run, and its problems point at the definition as written; what is
// stored is the definition as written.
func (e *Engine) check(ctx context.Context, d *workflow.Definition) (checked, error) {
	if d == nil {
		return checked{}, workflow.Problems{{Message: "The workflow has no definition."}}
	}
	ps := workflow.Validate(d, e.catalog)
	x, written, err := workflow.ExpandTraced(d, e.catalog)
	if err == nil {
		ps = append(ps, traced(e.checkStepTypes(x), written)...)
		ps = append(ps, traced(e.checkTriggerInputs(x), written)...)
		ips, err := e.checkIntegrations(ctx, x)
		if err != nil {
			return checked{}, err
		}
		sps, err := e.checkStartTargets(ctx, x)
		if err != nil {
			return checked{}, err
		}
		ps = append(ps, traced(append(ips, sps...), written)...)
	}
	if len(ps) > 0 {
		return checked{}, ps
	}
	repos, ps, err := e.resolveRepositories(ctx, x)
	if err != nil {
		return checked{}, err
	}
	if len(ps) > 0 {
		return checked{}, traced(ps, written)
	}
	if ps, err = e.checkVisibility(ctx, x, repos); err != nil {
		return checked{}, err
	}
	if len(ps) > 0 {
		return checked{}, traced(ps, written)
	}
	raw, err := d.Encode()
	if err != nil {
		return checked{}, err
	}
	listen := []string{}
	for _, ref := range x.Repositories {
		listen = append(listen, repos[strings.ToLower(ref)].ID)
	}
	return checked{raw: raw, listen: listen, assigned: x.ListensTo(assignedEvent), run: x}, nil
}

func traced(ps workflow.Problems, written func(workflow.Problem) workflow.Problem) workflow.Problems {
	out := make(workflow.Problems, 0, len(ps))
	for _, p := range ps {
		out = append(out, written(p))
	}
	return out
}

// ConflictError refuses a save whose BaseVersion is not the workflow's
// current version any more: somebody saved in between, and saving anyway
// would silently drop their change.
type ConflictError struct {
	Current int
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("The workflow was saved by somebody else in the meantime (now version %d). Load it again and repeat your change.", e.Current)
}

// saveTx stores a checked definition inside tx and returns the workflow's
// id.
func (e *Engine) saveTx(ctx context.Context, tx *sql.Tx, req SaveRequest, chk checked) (string, error) {
	d := req.Definition
	id := req.ID
	now := store.Millis(e.now())
	enabled := true
	wasEnabled := false
	version := 1
	if id == "" {
		id = store.NewIDAt(store.PrefixWorkflow, e.now())
		if req.Enabled != nil {
			enabled = *req.Enabled
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO workflows (id, name, enabled, version, created_at, updated_at)
			VALUES (?, ?, ?, 1, ?, ?)`, id, d.Name, enabled, now, now); err != nil {
			return "", nameTaken(err, d.Name)
		}
	} else {
		var cur int
		err := tx.QueryRowContext(ctx, `SELECT enabled, version FROM workflows WHERE id = ? AND deleted_at IS NULL`, id).Scan(&enabled, &cur)
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrNotFound
		}
		if err != nil {
			return "", err
		}
		if req.BaseVersion > 0 && req.BaseVersion != cur {
			return "", &ConflictError{Current: cur}
		}
		wasEnabled = enabled
		if req.Enabled != nil {
			enabled = *req.Enabled
		}
		version = cur + 1
		if _, err := tx.ExecContext(ctx, `UPDATE workflows SET name = ?, enabled = ?, version = ?, updated_at = ? WHERE id = ?`,
			d.Name, enabled, version, now, id); err != nil {
			return "", nameTaken(err, d.Name)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_versions (workflow_id, version, definition, created_by, created_at)
		VALUES (?, ?, ?, ?, ?)`, id, version, string(chk.raw), clipText(req.By, 100), now); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM workflow_repositories WHERE workflow_id = ?`, id); err != nil {
		return "", err
	}
	for _, rid := range chk.listen {
		if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_repositories (workflow_id, repository_id, assigned)
			VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, id, rid, chk.assigned); err != nil {
			return "", err
		}
	}
	if enabled {
		if err := assignedConflict(ctx, tx, id); err != nil {
			return "", err
		}
	}
	if err := e.syncTriggersTx(ctx, tx, id, chk.run, enabled, wasEnabled); err != nil {
		return "", err
	}
	return id, nil
}

func nameTaken(err error, name string) error {
	if store.IsUniqueViolation(err) {
		return workflow.Problems{{Path: "name", Message: fmt.Sprintf("Another workflow is named %q already.", name)}}
	}
	return err
}

// assignedConflict refuses, inside the save's transaction, a second
// enabled workflow with the assignment trigger on one repository.
func assignedConflict(ctx context.Context, tx *sql.Tx, id string) error {
	rows, err := tx.QueryContext(ctx, `SELECT w.name, r.owner || '/' || r.name FROM workflow_repositories mine
		JOIN workflow_repositories other ON other.repository_id = mine.repository_id AND other.workflow_id != mine.workflow_id
		JOIN workflows w ON w.id = other.workflow_id
		JOIN repositories r ON r.id = mine.repository_id
		WHERE mine.workflow_id = ? AND mine.assigned = 1 AND other.assigned = 1 AND w.enabled = 1 AND w.deleted_at IS NULL`, id)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var ps workflow.Problems
	for rows.Next() {
		var name, repo string
		if err := rows.Scan(&name, &repo); err != nil {
			return err
		}
		ps = append(ps, workflow.Problem{Path: "triggers", Message: fmt.Sprintf(
			"The workflow %q already listens to %s on %s; only one enabled workflow per repository may. Disable it or remove the trigger here.",
			name, assignedEvent, repo)})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(ps) > 0 {
		return ps
	}
	return nil
}

// checkStepTypes refuses step types this server has no implementation of,
// and inputs the step types themselves refuse (steps.InputChecker).
func (e *Engine) checkStepTypes(d *workflow.Definition) workflow.Problems {
	var ps workflow.Problems
	eachLiveStep(d, func(s *workflow.Step, path string) {
		if s.Uses != "" && s.Uses != startWorkflowStep && !e.o.Steps.Has(s.Uses) {
			if _, known := e.catalog.Step(s.Uses); known {
				ps = append(ps, workflow.Problem{Path: path + ".uses",
					Message: fmt.Sprintf("The step type %s is not available on this server yet.", s.Uses)})
			}
		}
		if c, ok := e.impl(s.Uses).(steps.InputChecker); ok {
			for _, p := range c.CheckInputs(s.With) {
				ps = append(ps, workflow.Problem{Path: path + ".with." + p.Input, Message: p.Message})
			}
		}
	})
	return ps
}

// eachLiveStep calls fn for every step of d, nested and finally included,
// without the steps the settings switched off and what they hold: such a
// step never runs, so it starts, keeps, refuses and checks nothing.
func eachLiveStep(d *workflow.Definition, fn func(s *workflow.Step, path string)) {
	d.Walk(func(s *workflow.Step, path string) workflow.Visit {
		if s.SwitchedOff() {
			return workflow.SkipChildren
		}
		fn(s, path)
		return workflow.Continue
	})
}

// resolveRepositories maps every repository d names (what it listens to,
// what its steps check out or write) to a stored repository. Keys are the
// references in lower case.
func (e *Engine) resolveRepositories(ctx context.Context, d *workflow.Definition) (map[string]forge.Repository, workflow.Problems, error) {
	type ref struct{ text, path string }
	var refs []ref
	for i, r := range d.Repositories {
		refs = append(refs, ref{r, fmt.Sprintf("repositories[%d]", i)})
	}
	eachLiveStep(d, func(s *workflow.Step, path string) {
		typ, ok := e.catalog.Step(s.Uses)
		if !ok {
			return
		}
		for _, in := range typ.Inputs {
			if in.Type != workflow.TypeRepository {
				continue
			}
			if v, ok := s.With[in.Name].(string); ok {
				refs = append(refs, ref{v, path + ".with." + in.Name})
			}
		}
	})
	conns, err := e.o.Repos.ListConnections(ctx)
	if err != nil {
		return nil, nil, err
	}
	all, err := e.o.Repos.ListRepositories(ctx, forge.RepositoryFilter{})
	if err != nil {
		return nil, nil, err
	}
	out := map[string]forge.Repository{}
	var ps workflow.Problems
	for _, r := range refs {
		repo, problem := findRepository(conns, all, r.text)
		if problem != "" {
			ps = append(ps, workflow.Problem{Path: r.path, Message: problem})
			continue
		}
		out[strings.ToLower(r.text)] = repo
	}
	return out, ps, nil
}

// findRepository finds the repository a connection:owner/name reference
// names; problem is a sentence when there is none.
func findRepository(conns []forge.Connection, all []forge.Repository, text string) (repo forge.Repository, problem string) {
	connName, owner, name, err := workflow.ParseRepository(text)
	if err != nil {
		return forge.Repository{}, err.Error()
	}
	var conn *forge.Connection
	for i := range conns {
		if strings.EqualFold(conns[i].Name, connName) {
			conn = &conns[i]
		}
	}
	if conn == nil {
		names := make([]string, 0, len(conns))
		for _, c := range conns {
			names = append(names, c.Name)
		}
		if len(names) == 0 {
			return forge.Repository{}, fmt.Sprintf("No connection is named %q, and none is set up yet. Connect the forge first.", connName)
		}
		return forge.Repository{}, fmt.Sprintf("No connection is named %q. Write the name of one of the connections: %s.", connName, strings.Join(names, ", "))
	}
	for _, r := range all {
		if r.ConnectionID == conn.ID && strings.EqualFold(r.Repo.Owner, owner) && strings.EqualFold(r.Repo.Name, name) {
			return r, ""
		}
	}
	return forge.Repository{}, fmt.Sprintf("The repository %s/%s of the connection %s has not been added to OakAssistant. Add it under Repositories, or correct the name.", owner, name, conn.Name)
}

// checkVisibility refuses a workflow that reads a private repository and
// writes to a public one, unless it allows that. Visibility comes from the
// connection's discovery; a repository it does not list, or a discovery
// that fails, counts as private where it is read and public where it is
// written, so not knowing never lets content out.
func (e *Engine) checkVisibility(ctx context.Context, d *workflow.Definition, repos map[string]forge.Repository) (workflow.Problems, error) {
	if d.AllowPrivateToPublic {
		return nil, nil
	}
	ps, err := e.flowProblems(ctx, workflow.Repositories(d, e.catalog), repos)
	if err != nil {
		e.log.WarnContext(ctx, "engine: cannot discover repositories to check visibility", "err", err)
	}
	return ps, nil
}

// crosses reports whether a flow may carry content from one repository to
// another: only then does visibility matter.
func crosses(f workflow.Flow) bool {
	for _, r := range f.Reads {
		for _, w := range f.Writes {
			if !strings.EqualFold(r, w) {
				return true
			}
		}
	}
	return false
}

// runVisibility checks again, as a run starts, what Save checked: a
// repository may have turned public, or its discovery changed, since the
// workflow was saved. It returns the sentence the run fails with, "" when
// the run may go on. Only a run whose steps name another repository than
// the one they read asks the forge; a dry run writes nothing and is not
// checked.
func (e *Engine) runVisibility(ctx context.Context, st *state) (string, error) {
	if st.def.AllowPrivateToPublic || st.run.DryRun {
		return "", nil
	}
	var flow *workflow.Flow
	var repos map[string]forge.Repository
	for _, f := range workflow.Repositories(st.def, e.catalog) {
		if !crosses(f) {
			continue
		}
		if repos == nil {
			var err error
			// A repository removed since the save is left out of the map
			// and counts as of unknown visibility.
			if repos, _, err = e.resolveRepositories(ctx, st.def); err != nil {
				return "", err
			}
		}
		if r, ok := repos[strings.ToLower(f.Run)]; (ok && r.ID == st.run.RepositoryID) || (st.run.ItemLess && f.Run == "") {
			flow = &f
			break
		}
	}
	if flow == nil {
		return "", nil
	}
	ps, err := e.flowProblems(ctx, []workflow.Flow{*flow}, repos)
	if len(ps) == 0 {
		return "", nil
	}
	if err != nil {
		// The forge did not answer, which says nothing about visibility: the
		// run waits and asks again rather than failing with a wrong reason.
		return "", err
	}
	return "The run did not start, since the workflow would let private content out. " + ps[0].Message, nil
}

// flowProblems is the visibility check of checkVisibility over flows. err
// is a discovery that failed, whose repositories the problems count as of
// unknown visibility.
func (e *Engine) flowProblems(ctx context.Context, flows []workflow.Flow, repos map[string]forge.Repository) (ps workflow.Problems, err error) {
	vis := e.visibility(ctx, repos)
	private := vis.private
	defer func() { err = vis.err }()
	said := map[string]bool{}
	for _, f := range flows {
		for _, r := range f.Reads {
			rp, rk := private(r)
			if rk && !rp {
				continue
			}
			for _, w := range f.Writes {
				if strings.EqualFold(r, w) {
					continue
				}
				wp, wk := private(w)
				if wk && wp {
					continue
				}
				key := strings.ToLower(f.Run + "|" + r + "|" + w)
				if said[key] {
					continue
				}
				said[key] = true
				what := "public"
				if !wk {
					what = "of unknown visibility, which counts as public"
				}
				src := "private"
				if !rk {
					src = "of unknown visibility, which counts as private"
				}
				ps = append(ps, workflow.Problem{Path: "allow_private_to_public", Message: fmt.Sprintf(
					"A run on %s reads %s, which is %s, and writes to %s, which is %s. Set allow_private_to_public if content may flow there.",
					f.Run, r, src, w, what)})
			}
		}
	}
	return ps, err
}

func (e *Engine) discover(ctx context.Context, connectionID string) (forge.Discovery, error) {
	fg, err := e.o.Forges.ForConnection(ctx, connectionID)
	if err != nil {
		return forge.Discovery{}, err
	}
	cctx, cancel := e.callCtx(ctx)
	defer cancel()
	return fg.Discover(cctx)
}

// startTargetWarnings names start_workflow targets that do not exist, are
// disabled or do not listen to workflow.started. They do not stop the
// save: the target may be saved later. At run time such a step is skipped
// with a sentence that says why.
func (e *Engine) startTargetWarnings(ctx context.Context, d *workflow.Definition) ([]string, error) {
	x, err := workflow.Expand(d, e.catalog)
	if err != nil {
		return nil, nil // Validate says what is wrong
	}
	var out []string
	for _, name := range workflow.UnusedSettings(d, e.catalog) {
		out = append(out, fmt.Sprintf("settings.%s: nothing in the workflow uses this setting.", name))
	}
	iw, err := e.integrationWarnings(ctx, x)
	if err != nil {
		return nil, err
	}
	out = append(out, iw...)
	eachLiveStep(x, func(s *workflow.Step, path string) {
		if s.Uses != startWorkflowStep || err != nil {
			return
		}
		name, _ := s.With["workflow"].(string)
		var t *Workflow
		if t, err = e.workflowByName(ctx, name); err != nil {
			return
		}
		switch {
		case t == nil:
			out = append(out, fmt.Sprintf("%s: no workflow is named %q, so this step starts nothing until one is.", path, name))
		case !t.Enabled:
			out = append(out, fmt.Sprintf("%s: the workflow %q is disabled, so this step starts nothing while it is.", path, name))
		case !t.run.ListensTo(workflowStarted):
			out = append(out, fmt.Sprintf("%s: the workflow %q has no workflow.started trigger, so this step cannot start it.", path, name))
		}
	})
	return out, err
}

// Workflow returns a workflow with its current definition.
func (e *Engine) Workflow(ctx context.Context, id string) (Workflow, error) {
	var w Workflow
	var created, updated int64
	err := e.o.DB.QueryRowContext(ctx, `SELECT id, name, enabled, version, created_at, updated_at FROM workflows
		WHERE id = ? AND deleted_at IS NULL`, id).Scan(&w.ID, &w.Name, &w.Enabled, &w.Version, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return Workflow{}, ErrNotFound
	}
	if err != nil {
		return Workflow{}, err
	}
	w.CreatedAt, w.UpdatedAt = store.FromMillis(created), store.FromMillis(updated)
	v, _, err := e.versionTx(ctx, e.o.DB, w.ID, w.Version)
	if err != nil {
		return Workflow{}, err
	}
	w.Definition, w.run = v.written, v.run
	return w, nil
}

func (e *Engine) workflowByName(ctx context.Context, name string) (*Workflow, error) {
	var id string
	err := e.o.DB.QueryRowContext(ctx, `SELECT id FROM workflows WHERE name = ? COLLATE NOCASE AND deleted_at IS NULL`, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	w, err := e.Workflow(ctx, id)
	if err != nil {
		return nil, err
	}
	return &w, nil
}

// Workflows lists the workflows that are not deleted, by name.
func (e *Engine) Workflows(ctx context.Context) ([]Workflow, error) {
	rows, err := e.o.DB.QueryContext(ctx, `SELECT id FROM workflows WHERE deleted_at IS NULL ORDER BY name COLLATE NOCASE, id`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	out := make([]Workflow, 0, len(ids))
	for _, id := range ids {
		w, err := e.Workflow(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, nil
}

// Versions lists a workflow's versions, newest first.
func (e *Engine) Versions(ctx context.Context, id string) ([]Version, error) {
	rows, err := e.o.DB.QueryContext(ctx, `SELECT version, created_by, created_at FROM workflow_versions
		WHERE workflow_id = ? ORDER BY version DESC`, id)
	if err != nil {
		return nil, err
	}
	var out []Version
	for rows.Next() {
		var v Version
		var at int64
		if err := rows.Scan(&v.Version, &v.CreatedBy, &at); err != nil {
			_ = rows.Close()
			return nil, err
		}
		v.CreatedAt = store.FromMillis(at)
		out = append(out, v)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for i := range out {
		v, _, err := e.versionTx(ctx, e.o.DB, id, out[i].Version)
		if err != nil {
			return nil, err
		}
		out[i].Definition = v.written
	}
	return out, nil
}

// Version returns one stored version of a workflow, deleted workflows
// included, so the runs of a deleted workflow can still show what they
// ran.
func (e *Engine) Version(ctx context.Context, id string, n int) (Version, error) {
	var v Version
	var at int64
	err := e.o.DB.QueryRowContext(ctx, `SELECT version, created_by, created_at FROM workflow_versions
		WHERE workflow_id = ? AND version = ?`, id, n).Scan(&v.Version, &v.CreatedBy, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return Version{}, ErrNotFound
	}
	if err != nil {
		return Version{}, err
	}
	v.CreatedAt = store.FromMillis(at)
	defs, _, err := e.versionTx(ctx, e.o.DB, id, n)
	if err != nil {
		return Version{}, err
	}
	v.Definition = defs.written
	return v, nil
}

// WorkflowIDsForRepository lists the workflows whose current version
// listens to repository repoID, by name.
func (e *Engine) WorkflowIDsForRepository(ctx context.Context, repoID string) ([]string, error) {
	rows, err := e.o.DB.QueryContext(ctx, `SELECT w.id FROM workflow_repositories wr JOIN workflows w ON w.id = wr.workflow_id
		WHERE wr.repository_id = ? AND w.deleted_at IS NULL ORDER BY w.name COLLATE NOCASE, w.id`, repoID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SetEnabled turns a workflow on or off. Off only stops new runs: runs in
// progress go on with their version (a fix waiting for review feedback
// keeps waiting). On is refused when another enabled workflow listens to
// issue.assigned_to_assistant on one of its repositories.
func (e *Engine) SetEnabled(ctx context.Context, id string, enabled bool) error {
	w, err := e.Workflow(ctx, id)
	if err != nil {
		return err
	}
	err = e.tx(ctx, "enable-workflow", func(tx *sql.Tx) error {
		var was bool
		var version int
		err := tx.QueryRowContext(ctx, `SELECT enabled, version FROM workflows WHERE id = ? AND deleted_at IS NULL`, id).Scan(&was, &version)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if version != w.Version {
			return &StateError{Msg: "The workflow was saved in the meantime; try again."}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workflows SET enabled = ?, updated_at = ? WHERE id = ?`,
			enabled, store.Millis(e.now()), id); err != nil {
			return err
		}
		if enabled {
			if err := assignedConflict(ctx, tx, id); err != nil {
				return err
			}
		}
		return e.syncTriggersTx(ctx, tx, id, w.run, enabled, was)
	})
	if err == nil {
		e.wakeTriggers()
	}
	return err
}

// Delete removes a workflow: it starts nothing any more and its live runs
// are cancelled like a person's cancel (finally runs). Its rows stay, so
// its runs remain readable, and its name is free again.
func (e *Engine) Delete(ctx context.Context, id, by string) error {
	err := e.tx(ctx, "delete-workflow", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE workflows SET deleted_at = ?, enabled = 0, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
			store.Millis(e.now()), store.Millis(e.now()), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM workflow_triggers WHERE workflow_id = ?`, id); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM workflow_repositories WHERE workflow_id = ?`, id)
		return err
	})
	if err != nil {
		return err
	}
	rows, err := e.o.DB.QueryContext(ctx, `SELECT id FROM runs WHERE workflow_id = ? AND state IN ('running', 'waiting')`, id)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var rid string
		if err := rows.Scan(&rid); err != nil {
			_ = rows.Close()
			return err
		}
		ids = append(ids, rid)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	reason := "The workflow was deleted."
	if by != "" {
		reason = fmt.Sprintf("%s deleted the workflow.", by)
	}
	var errs []error
	for _, rid := range ids {
		if _, err := e.cancelRun(ctx, rid, "deleted", reason, nil, ""); err != nil && !isStateError(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func isStateError(err error) bool {
	_, ok := errors.AsType[*StateError](err)
	return ok
}
