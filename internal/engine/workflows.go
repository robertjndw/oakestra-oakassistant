package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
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
	// Repositories adds what the definition names but nobody added yet,
	// when its connection can see it; nil refuses such a definition as
	// before.
	Repositories RepositoryAdder
}

// RepositoryAdder adds a repository the way an admin adds one (the admin
// API's checks, the forge's table), for a save that names one its
// connection can see, and takes it back when that save fails after all.
type RepositoryAdder interface {
	AddRepository(ctx context.Context, connectionID string, repo forge.Repo) (forge.Repository, error)
	RemoveRepository(ctx context.Context, id string) error
}

// Saved is the result of a save: the workflow and warnings that do not
// stop the save (a workflow.start target that does not exist yet).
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
	if err := e.checkEnabledSave(ctx, req, chk); err != nil {
		return Saved{}, err
	}
	added, err := e.addRepositories(ctx, req.Repositories, &chk)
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
		e.removeRepositories(ctx, req.Repositories, added)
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

// checked is a definition that passed Save's checks: its canonical JSON
// and where it listens, as its settings have it.
type checked struct {
	raw    []byte
	listen []listenRow
	// add are the repositories it names that are not added yet; Save adds
	// them before it stores anything else.
	add []pendingRepository
	// run is the expanded definition, whose triggers workflow_triggers
	// follows.
	run *workflow.Definition
}

// listenRow is one row of workflow_repositories: a repository (its id, or
// the key of a pending one) and the repository triggers listening there.
type listenRow struct {
	repoID   string
	key      string
	triggers []int
	assigned bool
}

// pendingRepository is a repository a definition names that is not added
// yet but its connection can see. key is the reference in lower case.
type pendingRepository struct {
	key  string
	path string
	repo forge.Repository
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
		cps, err := e.checkCallTargets(ctx, x)
		if err != nil {
			return checked{}, err
		}
		ps = append(ps, traced(slices.Concat(ips, sps, cps), written)...)
	}
	if len(ps) > 0 {
		return checked{}, ps
	}
	repos, pending, ps, err := e.resolveRepositories(ctx, x, true)
	if err != nil {
		return checked{}, err
	}
	if len(ps) > 0 {
		return checked{}, traced(ps, written)
	}
	if ps, err = e.checkVisibility(ctx, x, repos); err != nil {
		return checked{}, err
	}
	if len(ps) == 0 {
		if ps, err = e.checkCallVisibility(ctx, x, repos); err != nil {
			return checked{}, err
		}
	}
	if len(ps) > 0 {
		return checked{}, traced(ps, written)
	}
	raw, err := d.Encode()
	if err != nil {
		return checked{}, err
	}
	var add []pendingRepository
	for _, p := range pending {
		add = append(add, p)
	}
	slices.SortFunc(add, func(a, b pendingRepository) int { return strings.Compare(a.key, b.key) })
	return checked{raw: raw, listen: listenRows(x, repos), add: add, run: x}, nil
}

// listenRows says, per listened repository, which repository triggers of
// d listen there and whether one of them listens to the assignment, so an
// event on a repository only reaches the triggers that name it.
func listenRows(d *workflow.Definition, repos map[string]forge.Repository) []listenRow {
	var out []listenRow
	at := map[string]int{}
	for i, t := range d.Triggers {
		if t.Repository == nil {
			continue
		}
		assigned := slices.ContainsFunc(t.Repository.Events, func(m workflow.Match) bool { return m.Event == assignedEvent })
		for _, ref := range t.Repository.Repositories {
			key := strings.ToLower(ref)
			r := repos[key]
			// Two references may name one repository in different case.
			id := key
			if r.ID != "" {
				id = "id:" + r.ID
			}
			j, seen := at[id]
			if !seen {
				j = len(out)
				at[id] = j
				out = append(out, listenRow{repoID: r.ID, key: key})
			}
			if !slices.Contains(out[j].triggers, i) {
				out[j].triggers = append(out[j].triggers, i)
			}
			out[j].assigned = out[j].assigned || assigned
		}
	}
	return out
}

// unchosen is the sentence on a repository trigger without repositories in
// an enabled workflow.
const unchosen = "Choose at least one repository, or save the workflow switched off."

// unchosenProblems are the repository triggers of x that name no
// repository.
func unchosenProblems(x *workflow.Definition) workflow.Problems {
	var ps workflow.Problems
	for i, t := range x.Triggers {
		if t.Repository != nil && len(t.Repository.Repositories) == 0 {
			ps = append(ps, workflow.Problem{Path: fmt.Sprintf("triggers[%d].repository.repositories", i), Message: unchosen})
		}
	}
	return ps
}

// checkEnabledSave refuses a save that leaves the workflow enabled with a
// repository trigger that names no repository: it would listen nowhere
// while looking switched on.
func (e *Engine) checkEnabledSave(ctx context.Context, req SaveRequest, chk checked) error {
	enabled := true
	switch {
	case req.Enabled != nil:
		enabled = *req.Enabled
	case req.ID != "":
		err := e.o.DB.QueryRowContext(ctx, `SELECT enabled FROM workflows WHERE id = ? AND deleted_at IS NULL`, req.ID).Scan(&enabled)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
	}
	if !enabled {
		return nil
	}
	if ps := unchosenProblems(chk.run); len(ps) > 0 {
		return ps
	}
	return nil
}

// addRepositories adds the repositories chk names that are not added yet,
// through add, and fills their ids into chk's rows. It adds nothing
// unless every one can be added: one refused takes back those added
// before. Without add such a definition is refused as one naming an
// unknown repository.
func (e *Engine) addRepositories(ctx context.Context, add RepositoryAdder, chk *checked) ([]string, error) {
	if len(chk.add) == 0 {
		return nil, nil
	}
	if add == nil {
		var ps workflow.Problems
		for _, p := range chk.add {
			ps = append(ps, workflow.Problem{Path: p.path, Message: fmt.Sprintf(
				"The repository %s has not been added to OakAssistant, and this save cannot add it. Save the workflow from its editor, which adds it, or correct the name.", p.repo.Repo.FullName())})
		}
		return nil, ps
	}
	ids := map[string]string{}
	var added []string
	for _, p := range chk.add {
		r, err := add.AddRepository(ctx, p.repo.ConnectionID, p.repo.Repo)
		if err != nil {
			e.removeRepositories(ctx, add, added)
			return nil, err
		}
		added = append(added, r.ID)
		ids[p.key] = r.ID
	}
	for i := range chk.listen {
		if chk.listen[i].repoID == "" {
			chk.listen[i].repoID = ids[chk.listen[i].key]
		}
	}
	return added, nil
}

// removeRepositories takes back the repositories a failed save added.
func (e *Engine) removeRepositories(ctx context.Context, add RepositoryAdder, ids []string) {
	ctx = context.WithoutCancel(ctx)
	for _, id := range ids {
		if err := add.RemoveRepository(ctx, id); err != nil {
			e.log.WarnContext(ctx, "engine: cannot take back a repository a failed save added", "repository", id, "err", err)
		}
	}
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
	for _, row := range chk.listen {
		trig, err := encodeJSON(row.triggers)
		if err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_repositories (workflow_id, repository_id, assigned, triggers)
			VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`, id, row.repoID, row.assigned, trig); err != nil {
			return "", err
		}
	}
	if enabled {
		// Judged again here: an enable that committed after Save's first
		// look must not leave a trigger without repositories switched on.
		if ps := unchosenProblems(chk.run); len(ps) > 0 {
			return "", ps
		}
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
			"The workflow %q already listens to %s on %s; only one workflow per repository may be switched on for it. Switch it off or remove the trigger here.",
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
	eachStep(d, func(s *workflow.Step, path string) {
		if s.Uses != "" && !steps.EngineImplemented(s.Uses) && !e.o.Steps.Has(s.Uses) {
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

// eachStep calls fn for every step of d, nested and finally included.
func eachStep(d *workflow.Definition, fn func(s *workflow.Step, path string)) {
	d.Walk(func(s *workflow.Step, path string) workflow.Visit {
		fn(s, path)
		return workflow.Continue
	})
}

// resolveRepositories maps every repository d names (what its repository
// triggers listen to, what its steps check out or write) to a stored
// repository. Keys are the references in lower case. With addable, a
// reference to a repository nobody added yet that its connection can see
// is no problem: it is in pending, keyed the same, and in the map as a
// repository without an id, so the visibility checks judge it like the
// others.
func (e *Engine) resolveRepositories(ctx context.Context, d *workflow.Definition, addable bool) (
	repos map[string]forge.Repository, pending map[string]pendingRepository, ps workflow.Problems, err error) {
	type ref struct{ text, path string }
	var refs []ref
	for i, t := range d.Triggers {
		if t.Repository == nil {
			continue
		}
		for j, r := range t.Repository.Repositories {
			refs = append(refs, ref{r, fmt.Sprintf("triggers[%d].repository.repositories[%d]", i, j)})
		}
	}
	eachStep(d, func(s *workflow.Step, path string) {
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
		return nil, nil, nil, err
	}
	all, err := e.o.Repos.ListRepositories(ctx, forge.RepositoryFilter{})
	if err != nil {
		return nil, nil, nil, err
	}
	out := map[string]forge.Repository{}
	pending = map[string]pendingRepository{}
	seen := map[string]*discovered{}
	for _, r := range refs {
		key := strings.ToLower(r.text)
		repo, problem := findRepository(conns, all, r.text)
		if problem == errNotAdded && addable {
			repo, problem = e.discoverable(ctx, conns, r.text, seen)
			if problem == "" {
				if _, dup := pending[key]; !dup {
					pending[key] = pendingRepository{key: key, path: r.path, repo: repo}
				}
			}
		} else if problem == errNotAdded {
			problem = notAdded(conns, r.text)
		}
		if problem != "" {
			ps = append(ps, workflow.Problem{Path: r.path, Message: problem})
			continue
		}
		out[key] = repo
	}
	return out, pending, ps, nil
}

// errNotAdded is findRepository's problem for a repository of an existing
// connection that nobody added; callers turn it into a sentence.
const errNotAdded = "not added"

// findRepository finds the repository a account:owner/name reference
// names; problem is a sentence when there is none, errNotAdded when the
// connection exists but the repository was not added.
func findRepository(conns []forge.Connection, all []forge.Repository, text string) (repo forge.Repository, problem string) {
	connName, owner, name, err := workflow.ParseRepository(text)
	if err != nil {
		return forge.Repository{}, err.Error()
	}
	conn := connectionNamed(conns, connName)
	if conn == nil {
		names := make([]string, 0, len(conns))
		for _, c := range conns {
			names = append(names, c.Name)
		}
		if len(names) == 0 {
			return forge.Repository{}, fmt.Sprintf("No account is named %q, and none is set up yet. Set one up under Integrations first.", connName)
		}
		return forge.Repository{}, fmt.Sprintf("No account is named %q. Write the name of one of the accounts under Integrations: %s.", connName, strings.Join(names, ", "))
	}
	for _, r := range all {
		if r.ConnectionID == conn.ID && strings.EqualFold(r.Repo.Owner, owner) && strings.EqualFold(r.Repo.Name, name) {
			return r, ""
		}
	}
	return forge.Repository{}, errNotAdded
}

func connectionNamed(conns []forge.Connection, name string) *forge.Connection {
	for i := range conns {
		if strings.EqualFold(conns[i].Name, name) {
			return &conns[i]
		}
	}
	return nil
}

// notAdded is the sentence for a repository nobody added, where adding it
// on the way is not offered.
func notAdded(conns []forge.Connection, text string) string {
	connName, owner, name, _ := workflow.ParseRepository(text)
	if c := connectionNamed(conns, connName); c != nil {
		connName = c.Name
	}
	return fmt.Sprintf("The repository %s/%s of the account %s has not been added to OakAssistant. Save the workflow from its editor, which adds it, or correct the name.", owner, name, connName)
}

// discovered is one connection's discovery, asked once per check.
type discovered struct {
	d   forge.Discovery
	err error
}

// discoverable finds a repository nobody added among what its connection
// can see, as the repository to add (the forge's spelling of its name);
// problem says why it cannot be added otherwise.
func (e *Engine) discoverable(ctx context.Context, conns []forge.Connection, text string, seen map[string]*discovered) (
	repo forge.Repository, problem string) {
	connName, owner, name, _ := workflow.ParseRepository(text)
	conn := connectionNamed(conns, connName)
	dd, ok := seen[conn.ID]
	if !ok {
		got, err := e.discover(ctx, conn.ID)
		dd = &discovered{d: got, err: err}
		seen[conn.ID] = dd
	}
	if dd.err != nil {
		e.log.WarnContext(ctx, "engine: cannot list what a connection can see", "connection", conn.Name, "err", dd.err)
		return forge.Repository{}, fmt.Sprintf("The account %s could not be asked whether it can see %s/%s just now. Try again in a minute.", conn.Name, owner, name)
	}
	for _, dr := range dd.d.Repositories {
		if strings.EqualFold(dr.Repo.Owner, owner) && strings.EqualFold(dr.Repo.Name, name) {
			return forge.Repository{ConnectionID: conn.ID, Repo: dr.Repo, Enabled: true}, ""
		}
	}
	if dd.d.Truncated {
		// The listing stops at its cap, so its silence proves nothing: ask
		// about this one repository, as the repository verify route does.
		// Its visibility stays unknown, which the visibility checks count
		// as private where read and public where written.
		return e.readable(ctx, conn, forge.Repo{Owner: owner, Name: name})
	}
	return forge.Repository{}, fmt.Sprintf("The account %s cannot see the repository %s/%s. Correct the name, or give the account access to it "+
		"where it is set up on the code host, then try again.", conn.Name, owner, name)
}

// readable accepts a repository beyond a truncated discovery when the
// connection is installed there and can read it.
func (e *Engine) readable(ctx context.Context, conn *forge.Connection, r forge.Repo) (repo forge.Repository, problem string) {
	unknown := fmt.Sprintf("The account %s could not be asked whether it can read %s just now. Try again in a minute.", conn.Name, r.FullName())
	fg, err := e.o.Forges.ForConnection(ctx, conn.ID)
	if err != nil {
		e.log.WarnContext(ctx, "engine: cannot reach a connection to check a repository", "connection", conn.Name, "err", err)
		return forge.Repository{}, unknown
	}
	cctx, cancel := e.callCtx(ctx)
	defer cancel()
	checks, err := fg.VerifyRepository(cctx, r)
	if err != nil {
		e.log.WarnContext(ctx, "engine: cannot check a repository", "connection", conn.Name, "repository", r.FullName(), "err", err)
		return forge.Repository{}, unknown
	}
	ok := map[string]bool{}
	for _, c := range checks {
		ok[c.ID] = c.OK
	}
	if ok[forge.CheckRepoInstalled] && ok[forge.CheckRepoReadable] {
		return forge.Repository{ConnectionID: conn.ID, Repo: r, Enabled: true}, ""
	}
	return forge.Repository{}, fmt.Sprintf("The account %s cannot read the repository %s. Correct the name, or give the account access to it "+
		"where it is set up on the code host, then try again.", conn.Name, r.FullName())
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
			if repos, _, _, err = e.resolveRepositories(ctx, st.def, false); err != nil {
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

// startTargetWarnings names workflow.start targets that do not exist, are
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
	cw, err := e.callWarnings(ctx, x)
	if err != nil {
		return nil, err
	}
	ciw, err := e.callIntegrationWarnings(ctx, x)
	if err != nil {
		return nil, err
	}
	out = append(out, slices.Concat(cw, ciw)...)
	eachStep(x, func(s *workflow.Step, path string) {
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
			out = append(out, fmt.Sprintf("%s: the workflow %q is switched off, so this step starts nothing while it is.", path, name))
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
// issue.assigned_to_assistant on one of its repositories, and when a
// repository trigger names no repository (workflow.Problems at its
// repositories).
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
		// w.run is the version this transaction found current, so the
		// check holds for what is enabled.
		if enabled && w.run != nil {
			if ps := unchosenProblems(w.run); len(ps) > 0 {
				return ps
			}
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

// DetachError says which workflow cannot be saved without a repository that
// is being deleted; Err is why (workflow.Problems, a *ConflictError, ...).
type DetachError struct {
	Workflow string
	Err      error
}

func (e *DetachError) Error() string { return fmt.Sprintf("workflow %q: %v", e.Workflow, e.Err) }

func (e *DetachError) Unwrap() error { return e.Err }

// DetachRepository takes ref, the repository repoID as workflows name it,
// out of every workflow's repository triggers and then deletes the
// repository through del, all in one transaction: either every workflow is
// saved without it and it is gone, or nothing changed. Each new version is
// checked outside the transaction like any save (the forge is asked only
// there) and stored on the version it was made from, so a save in between
// refuses the whole delete instead of being overwritten; a workflow that
// started listening there in the meantime refuses it too. A workflow left
// enabled with a repository trigger without repositories refuses it.
func (e *Engine) DetachRepository(ctx context.Context, repoID, ref, by string, del func(context.Context, *sql.Tx) error) error {
	ids, err := e.WorkflowIDsForRepository(ctx, repoID)
	if err != nil {
		return err
	}
	type save struct {
		name string
		req  SaveRequest
		chk  checked
	}
	var saves []save
	known := map[string]bool{}
	for _, id := range ids {
		wf, err := e.Workflow(ctx, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		known[wf.ID] = true
		// The engine may share the definition it returned, so the change
		// goes into a deep copy, made through the canonical encoding.
		raw, err := wf.Definition.Encode()
		if err != nil {
			return err
		}
		d, err := workflow.DecodeJSON(raw)
		if err != nil {
			return err
		}
		if !d.RemoveRepository(ref) {
			continue
		}
		chk, err := e.check(ctx, d)
		if err == nil && len(chk.add) > 0 {
			_, err = e.addRepositories(ctx, nil, &chk)
		}
		if err == nil && wf.Enabled {
			if ps := unchosenProblems(chk.run); len(ps) > 0 {
				err = ps
			}
		}
		if err != nil {
			if _, ok := errors.AsType[workflow.Problems](err); ok {
				return &DetachError{Workflow: wf.Name, Err: err}
			}
			return err
		}
		saves = append(saves, save{name: wf.Name, chk: chk,
			req: SaveRequest{ID: wf.ID, Definition: d, By: by, BaseVersion: wf.Version}})
	}
	err = e.tx(ctx, "detach-repository", func(tx *sql.Tx) error {
		for _, s := range saves {
			if _, err := e.saveTx(ctx, tx, s.req, s.chk); err != nil {
				return &DetachError{Workflow: s.name, Err: err}
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT w.id, w.name FROM workflow_repositories wr JOIN workflows w ON w.id = wr.workflow_id
			WHERE wr.repository_id = ? AND w.deleted_at IS NULL`, repoID)
		if err != nil {
			return err
		}
		var late string
		for rows.Next() {
			var id, name string
			if err := rows.Scan(&id, &name); err != nil {
				_ = rows.Close()
				return err
			}
			if !known[id] && late == "" {
				late = name
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		if late != "" {
			return &DetachError{Workflow: late, Err: &StateError{Msg: "It started listening to the repository in the meantime; try again."}}
		}
		return del(ctx, tx)
	})
	if err == nil && len(saves) > 0 {
		e.wakeTriggers()
	}
	return err
}
