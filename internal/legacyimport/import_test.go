package legacyimport

import (
	"bytes"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	agentstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/agent"
	enrichstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/enrich"
	fixstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/fix"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps/forgeact"
	reviewstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/review"
	triagestep "github.com/robertjndw/oakestra-oakassistant/internal/steps/triage"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// lastReleasedMigration is the schema of the release before workflows:
// what an installation that updates has.
const lastReleasedMigration = 14

// oldDatabase creates dir/oas.db with the migrations of the last release
// only and runs fill on it, so the test starts from a database exactly as
// that release left it.
func oldDatabase(t *testing.T, dir string, fill func(db *sql.DB)) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, store.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	p, err := goose.NewProvider(goose.DialectSQLite3, db, os.DirFS("../store/migrations"), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(t.Context(), lastReleasedMigration); err != nil {
		t.Fatal(err)
	}
	fill(db)
}

type env struct {
	db    *store.DB
	repos *forge.Store
	eng   *engine.Engine
	logs  *bytes.Buffer
}

// open opens dir with today's migrations and builds the engine with every
// step type, as the server does.
func open(t *testing.T, dir string) *env {
	t.Helper()
	db, err := store.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := store.NewSecretBox(bytes.Repeat([]byte{5}, store.SecretKeyLen))
	if err != nil {
		t.Fatal(err)
	}
	e := &env{db: db, repos: forge.NewStore(db, box), logs: &bytes.Buffer{}}
	logger := slog.New(slog.NewTextHandler(e.logs, nil))
	factory := forge.NewFactory(e.repos, nil, logger)
	m := jobs.New(jobs.Options{DB: db, Repos: e.repos, Forges: factory, Logger: logger})
	reg := steps.NewRegistry(workflow.Builtin())
	for _, register := range []func(*steps.Registry) error{
		reviewstep.Register,
		func(r *steps.Registry) error { return triagestep.Register(r, "") },
		enrichstep.Register,
		agentstep.Register,
		func(r *steps.Registry) error { return fixstep.Register(r, "") },
		forgeact.Register,
	} {
		if err := register(reg); err != nil {
			t.Fatal(err)
		}
	}
	e.eng = engine.New(engine.Options{DB: db, Jobs: m, Repos: e.repos, Forges: factory, Steps: reg, Logger: logger})
	return e
}

func (e *env) run(t *testing.T) Report {
	t.Helper()
	rep, err := Run(t.Context(), Options{DB: e.db, Repos: e.repos, Engine: e.eng, Logger: slog.New(slog.NewTextHandler(e.logs, nil)),
		Now: func() time.Time { return time.UnixMilli(1_800_000_000_000) }})
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func exec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// dump is a table's rows as text, to see that the import left it alone.
func dump(t *testing.T, db *store.DB, table string) string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT * FROM `+table+` ORDER BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	cols, _ := rows.Columns()
	var b strings.Builder
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(&b, vals...)
	}
	return b.String()
}

func TestImportOnAnEmptyDatabase(t *testing.T) {
	e := open(t, t.TempDir())
	rep := e.run(t)
	if len(rep.Workflows) != 0 || len(rep.Problems) != 0 || rep.CancelledJobs != 0 {
		t.Fatalf("report = %+v", rep)
	}
	if _, done, err := Load(t.Context(), e.db); err != nil || !done {
		t.Fatalf("not marked done: %v", err)
	}
	list, err := e.eng.Workflows(t.Context())
	if err != nil || len(list) != 0 {
		t.Fatalf("workflows = %+v, %v", list, err)
	}
}

// fillRelease is what an installation of the last release holds: three
// repositories with different settings, jobs in every state, and fix runs
// in every state.
func fillRelease(t *testing.T, db *sql.DB) {
	exec(t, db, `INSERT INTO connections (id, name, kind, base_url, private_key, created_at, updated_at, handle)
		VALUES ('c_1', 'github', 'github', 'https://api.github.com', '', 1, 1, 'oak-helper')`)
	for i, name := range []string{"app", "web", "lib"} {
		exec(t, db, `INSERT INTO repositories (id, connection_id, owner, name, created_at, updated_at) VALUES (?, 'c_1', 'oak', ?, ?, ?)`,
			"r_"+name, name, i+1, i+1)
	}
	feature := func(repo, feature, mode, options string) {
		exec(t, db, `INSERT INTO repo_features (repository_id, feature, mode, options, updated_at) VALUES (?, ?, ?, ?, 1)`,
			repo, feature, mode, options)
	}
	// app: everything applies. web: no rows, so the defaults (suggest).
	// lib: review off, broken triage option, enrichment off, unknown fix
	// mode.
	feature("r_app", "pr_review", "apply", `{"auto_review":true,"max_inline_comments":5}`)
	feature("r_app", "issue_triage", "apply", `{"max_labels":2}`)
	feature("r_app", "bug_enrichment", "apply", `{}`)
	feature("r_app", "fix_issue", "apply", `{"approvers":["maintainer"]}`)
	feature("r_lib", "pr_review", "off", `{}`)
	feature("r_lib", "issue_triage", "apply", `{"max_labels":99}`)
	feature("r_lib", "bug_enrichment", "off", `{}`)
	feature("r_lib", "fix_issue", "sometimes", `{}`)

	job := func(id, repo, feature, kind string, number int, key, state, phase string, dry int, service string) {
		exec(t, db, `INSERT INTO jobs (id, repository_id, feature, dedupe_key, number, state, state_since, created_at, updated_at,
			finished_at, subject_kind, subject_title, subject_url, mode, dry_run, author, phase, service_name, published_mode,
			outcome_check)
			VALUES (?, ?, ?, ?, ?, ?, 10, 10, 10, CASE WHEN ? IN ('done', 'failed', 'cancelled') THEN 20 END, ?, 'A title',
			'https://github.com/x', 'apply', ?, 'erin', ?, ?, CASE WHEN ? = 'done' THEN 'apply' ELSE '' END,
			CASE WHEN ? = 'done' AND ? = 'issue_triage' THEN '{"labels_kept":1}' END)`,
			id, repo, feature, strings.Join([]string{kind, "c_1", "oak/x", feature, fmt.Sprint(number), key}, "|"), number, state,
			state, kind, dry, phase, service, state, state, feature)
	}
	job("j_1", "r_app", "pr_review", "pull", 4, "abc123", "done", "", 0, "")
	job("j_2", "r_app", "pr_review", "pull", 5, "def456", "running", "", 0, "oasjob-2")
	job("j_3", "r_app", "issue_triage", "issue", 6, "auto", "done", "", 0, "")
	job("j_4", "r_app", "bug_enrichment", "issue", 6, "bug", "failed", "", 0, "")
	job("j_5", "r_app", "issue_triage", "issue", 7, "auto", "done", "", 1, "")
	job("j_6", "r_app", "issue_triage", "issue", 8, "manual:5", "done", "", 0, "")
	job("j_7", "r_web", "pr_review", "pull", 2, "0a0a0a", "queued", "", 0, "")
	job("j_8", "r_app", "fix_issue", "issue", 10, "issue_assigned:9", "done", "plan", 0, "")
	job("j_9", "r_app", "fix_issue", "issue", 11, "comment_created:77", "running", "plan", 0, "oasjob-9")
	job("j_10", "r_app", "fix_issue", "issue", 12, "issue_assigned:12", "done", "plan", 0, "")
	job("j_11", "r_app", "fix_issue", "issue", 12, "implement:1", "done", "implement", 0, "")
	job("j_12", "r_web", "fix_issue", "issue", 3, "issue_assigned:3", "done", "plan", 0, "")

	plan := `{"summary":"Do it.","steps":[{"path":"main.go","change":"Change it."}]}`
	fix := func(repo string, issue int, state, plan string, comment int64, pr int, rounds int, answered string) {
		exec(t, db, `INSERT INTO fix_runs (repository_id, issue, state, plan, plan_comment_id, plan_posted_at, approved_by, branch,
			commit_sha, pr_number, feedback_rounds, answered, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 1799999000000, 'maintainer', ?, 'abc', ?, ?, ?, 1, 1)`,
			repo, issue, state, plan, comment, map[bool]string{true: fmt.Sprintf("oakassistant/issue-%d", issue)}[pr != 0], pr,
			rounds, answered)
	}
	fix("r_app", 10, "awaiting_approval", plan, 100, 0, 0, "[]")
	fix("r_app", 11, "planning", "", 0, 0, 0, "[]")
	fix("r_app", 12, "pr_open", plan, 120, 13, 1, `["inline:5","comment:6"]`)
	fix("r_app", 14, "done", plan, 140, 15, 0, "[]")
	fix("r_web", 3, "pr_open", plan, 30, 4, 0, "[]")
}

func TestImportFromTheLastRelease(t *testing.T) {
	dir := t.TempDir()
	oldDatabase(t, dir, func(db *sql.DB) { fillRelease(t, db) })
	e := open(t, dir)
	features, fixRuns := dump(t, e.db, "repo_features"), dump(t, e.db, "fix_runs")

	rep := e.run(t)

	names := map[string]ReportWorkflow{}
	for _, w := range rep.Workflows {
		names[w.Name] = w
	}
	want := map[string][]string{
		"Pull request review (apply, oak/app)":   {"r_app"},
		"Pull request review (suggest, oak/web)": {"r_web"},
		"Bug enrichment (apply, oak/app)":        {"r_app"},
		"Bug enrichment (suggest, oak/web)":      {"r_web"},
		"Issue triage (apply, oak/app)":          {"r_app"},
		"Issue triage (apply, oak/lib)":          {"r_lib"},
		"Issue triage (suggest, oak/web)":        {"r_web"},
		"Fix issue (apply, oak/app)":             {"r_app"},
		"Fix issue (suggest, oak/web)":           {"r_web"},
	}
	if len(names) != len(want) {
		t.Errorf("workflows = %+v", rep.Workflows)
	}
	for name, repos := range want {
		if w, ok := names[name]; !ok || !slices.Equal(w.Repositories, repos) {
			t.Errorf("workflow %q = %+v", name, w)
		}
	}
	// Triage starts the enrichment workflow of its own repositories, and
	// none where enrichment was off.
	for name, enrich := range map[string]string{
		"Issue triage (apply, oak/app)":   "Bug enrichment (apply, oak/app)",
		"Issue triage (suggest, oak/web)": "Bug enrichment (suggest, oak/web)",
		"Issue triage (apply, oak/lib)":   "",
	} {
		wf, err := e.eng.Workflow(t.Context(), names[name].ID)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if s, ok := wf.Definition.Settings.Lookup("enrichment_workflow"); ok {
			got, _ = s.Value.(string)
		}
		if got != enrich {
			t.Errorf("%s starts %q, want %q", name, got, enrich)
		}
	}

	if rep.WaitingRuns != 2 || rep.EndedRuns != 1 {
		t.Errorf("fix runs: waiting %d, ended %d", rep.WaitingRuns, rep.EndedRuns)
	}
	// Handled: j_1 and j_2 (heads; j_2 is cancelled now), j_3 and j_4
	// (items), j_7 (a head on web) and j_12 (the assignment that started
	// web's fix run, which is not carried over but must not start again).
	// j_8, j_9 and j_10 started the fix runs that were carried over and
	// share their keys; j_5 is a dry run, j_6 a manual run, j_11 an
	// implement phase.
	if rep.HandledItems != 6 {
		t.Errorf("handled items = %d", rep.HandledItems)
	}
	if rep.CancelledJobs != 3 {
		t.Errorf("cancelled jobs = %d", rep.CancelledJobs)
	}
	var problems []string
	for _, p := range rep.Problems {
		problems = append(problems, p.Repository+" "+p.Feature+" "+p.Message)
	}
	for _, sub := range []string{
		"oak/lib issue_triage In the issue triage options, max_labels 99 is out of range, so 10 is used.",
		`oak/lib fix_issue The mode "sometimes" is unknown`,
		"oak/web fix_issue Pull request #4 stays open, but fix_issue is not in apply mode here",
	} {
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.HasPrefix(p, sub) }) {
			t.Errorf("no problem %q in %q", sub, problems)
		}
	}
	if !strings.Contains(e.logs.String(), "level=WARN") {
		t.Error("problems were not logged")
	}

	for _, id := range []string{"j_2", "j_7", "j_9"} {
		var state, msg, token string
		if err := e.db.QueryRowContext(t.Context(), `SELECT state, error, token_hash FROM jobs WHERE id = ?`, id).Scan(&state, &msg, &token); err != nil {
			t.Fatal(err)
		}
		if state != "cancelled" || !strings.HasPrefix(msg, "OakAssistant was updated to run workflows") || token != "" {
			t.Errorf("job %s = %s %q", id, state, msg)
		}
	}
	var states string
	if err := e.db.QueryRowContext(t.Context(), `SELECT group_concat(id || ':' || state, ' ') FROM (SELECT id, state FROM jobs WHERE id IN ('j_1', 'j_4', 'j_5') ORDER BY id)`).Scan(&states); err != nil {
		t.Fatal(err)
	}
	if states != "j_1:done j_4:failed j_5:done" {
		t.Errorf("finished jobs changed: %s", states)
	}
	if got := dump(t, e.db, "repo_features"); got != features {
		t.Errorf("repo_features changed:\n%s\nwas\n%s", got, features)
	}
	if got := dump(t, e.db, "fix_runs"); got != fixRuns {
		t.Errorf("fix_runs changed:\n%s\nwas\n%s", got, fixRuns)
	}

	runs, err := e.eng.ListRuns(t.Context(), engine.RunFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	byState := map[string]int{}
	for _, r := range runs {
		if !r.Imported {
			t.Errorf("run %s not marked imported", r.ID)
		}
		byState[r.State]++
	}
	if byState[engine.StateWaiting] != 2 || len(runs) != 9 {
		t.Errorf("runs by state = %v (%d)", byState, len(runs))
	}

	// A second start finds the import done and changes nothing.
	again := e.run(t)
	if again.At != rep.At || len(again.Workflows) != len(rep.Workflows) {
		t.Errorf("second run = %+v", again)
	}
	if list, _ := e.eng.Workflows(t.Context()); len(list) != len(want) {
		t.Errorf("workflows after a second start = %d", len(list))
	}
}

func TestImportSplitsLargeGroups(t *testing.T) {
	dir := t.TempDir()
	oldDatabase(t, dir, func(db *sql.DB) {
		exec(t, db, `INSERT INTO connections (id, name, kind, base_url, created_at, updated_at) VALUES ('c_1', 'gh', 'github', 'https://api.github.com', 1, 1)`)
		for i := range 101 {
			exec(t, db, `INSERT INTO repositories (id, connection_id, owner, name, created_at, updated_at) VALUES (?, 'c_1', 'oak', ?, 1, 1)`,
				fmt.Sprintf("r_%03d", i), fmt.Sprintf("r%03d", i))
			for _, f := range []string{"issue_triage", "bug_enrichment", "fix_issue"} {
				exec(t, db, `INSERT INTO repo_features (repository_id, feature, mode, updated_at) VALUES (?, ?, 'off', 1)`, fmt.Sprintf("r_%03d", i), f)
			}
		}
	})
	e := open(t, dir)
	rep := e.run(t)
	var got []string
	for _, w := range rep.Workflows {
		got = append(got, fmt.Sprintf("%s:%d", w.Name, len(w.Repositories)))
	}
	if !slices.Equal(got, []string{"Pull request review (suggest, oak/r000 and 99 more):100", "Pull request review (suggest, oak/r100):1"}) {
		t.Errorf("workflows = %q", got)
	}
}

// TestImportNamesAvoidExistingWorkflows covers a database where someone
// saved a workflow under a template's name before the import ran.
func TestImportNamesAvoidExistingWorkflows(t *testing.T) {
	dir := t.TempDir()
	oldDatabase(t, dir, func(db *sql.DB) {
		exec(t, db, `INSERT INTO connections (id, name, kind, base_url, created_at, updated_at) VALUES ('c_1', 'gh', 'github', 'https://api.github.com', 1, 1)`)
		exec(t, db, `INSERT INTO repositories (id, connection_id, owner, name, created_at, updated_at) VALUES ('r_1', 'c_1', 'oak', 'app', 1, 1)`)
		for _, f := range []string{"issue_triage", "bug_enrichment", "fix_issue"} {
			exec(t, db, `INSERT INTO repo_features (repository_id, feature, mode, updated_at) VALUES ('r_1', ?, 'off', 1)`, f)
		}
	})
	e := open(t, dir)

	tp, _ := workflow.LookupTemplate("review")
	d, err := workflow.DecodeYAML(tp.YAML)
	if err != nil {
		t.Fatal(err)
	}
	d.Name = "pull request review"
	if _, err := e.eng.Save(t.Context(), engine.SaveRequest{Definition: d, By: "admin"}); err != nil {
		t.Fatal(err)
	}
	rep := e.run(t)
	if len(rep.Workflows) != 1 || rep.Workflows[0].Name != "Pull request review 2" {
		t.Errorf("workflows = %+v", rep.Workflows)
	}
}
