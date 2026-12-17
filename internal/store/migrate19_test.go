package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// The tables 00019 rebuilds and every table that references them.
var rebuilt = []string{"runs", "run_steps", "run_jobs", "run_events", "run_targets", "jobs", "job_events", "job_changes"}

// 00019 makes runs.repository_id and jobs.repository_id nullable by
// rebuilding both tables. Every row of every table that references them
// survives it unchanged, as do the constraints and indexes, and undoing it
// gives back the old schema, or refuses with a sentence while rows without
// a repository exist.
func TestRunsWithoutRepositoryMigration(t *testing.T) {
	ctx := t.Context()
	raw, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), FileName)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	p, err := newProvider(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 18); err != nil {
		t.Fatal(err)
	}
	mustExec(t, raw, `INSERT INTO connections (id, name, kind, base_url, private_key, created_at, updated_at)
		VALUES ('c1', 'gh', 'github', 'https://api.github.com', '', 1, 1)`)
	mustExec(t, raw, `INSERT INTO repositories (id, connection_id, owner, name, created_at, updated_at)
		VALUES ('r1', 'c1', 'o', 'a', 1, 1), ('r2', 'c1', 'o', 'b', 1, 1)`)
	mustExec(t, raw, `INSERT INTO workflows (id, name, enabled, version, created_at, updated_at) VALUES ('w1', 'one', 1, 1, 1, 1)`)
	mustExec(t, raw, `INSERT INTO workflow_versions (workflow_id, version, definition, created_at) VALUES ('w1', 1, '{}', 1)`)
	mustExec(t, raw, `INSERT INTO runs (id, workflow_id, version, repository_id, item_kind, item_number, dedupe_key, state,
		finally_state, cond_state, decisions, data, automatic, author, dry_run, parent_run_id, outcome, reason, end_step,
		end_event, end_row, note, next_at, watched_at, problem, problem_since, created_at, updated_at, ended_at, imported)
		VALUES ('u1', 'w1', 1, 'r1', 'issue', 7, 'k1', 'waiting', '', 'yes', '{"q":{"yes":true}}', '{"item":{"number":7}}', 1,
		        'alice', 0, '', '', '', '', '{}', '', 'a note', 123, 5, '', NULL, 10, 11, NULL, 0),
		       ('u2', 'w1', 1, 'r2', 'pull', 8, 'k2', 'failed', 'done', 'yes', '{}', '{}', 0, '', 1, 'u1', 'failed', 'why',
		        'fix', '{"name":"x"}', 's1', '', NULL, 0, 'stuck', 99, 12, 13, 14, 1)`)
	mustExec(t, raw, `INSERT INTO run_steps (id, run_id, path, iteration, step_id, kind, uses, state, outcome, outputs, event,
		preview, inputs, claim, watch, error, note, attempt, tries, next_at, job_key, job_schema, job_id, deadline,
		outcome_due_at, outcome_check, outcome_tries, started_at, finished_at, updated_at)
		VALUES ('s1', 'u1', 'steps[0]', '', 'plan', 'uses', 'agent', 'done', 'ok', '{"a":1}', '{}', '{"kind":"agent"}',
		        '{"prompt":"x"}', '{"c":1}', '{"pull":3}', '', 'n', 2, 1, NULL, 'engine|s1|2', '{}', 'j1', NULL, 500, '', 0, 1, 2, 3),
		       ('s2', 'u2', 'steps[1]', '0.1', '', 'wait', '', 'waiting', '', '{}', '{"e":true}', NULL, '{}', '', '{}',
		        'e', '', 1, 0, 77, '', '', '', 88, NULL, '{"gone":true}', 3, 4, NULL, 5)`)
	mustExec(t, raw, `INSERT INTO run_jobs (job_key, run_id, row_id, job_id, changes, retired, cancelled, created_at)
		VALUES ('engine|s1|1', 'u1', 's1', 'j1', 'held', 1, 0, 1), ('engine|s1|2', 'u1', 's1', '', 'release', 0, 1, 2)`)
	mustExec(t, raw, `INSERT INTO run_events (run_id, trigger_id, use, event, used_at, created_at)
		VALUES ('u1', 'r1/1', 'start', '{}', NULL, 1), ('u1', 'r1/2', 'early', '{"command":"approve"}', 9, 2)`)
	mustExec(t, raw, `INSERT INTO run_targets (run_id, repository_id, item_kind, item_number) VALUES ('u1', 'r2', 'pull', 3)`)
	mustExec(t, raw, `INSERT INTO jobs (id, repository_id, feature, dedupe_key, number, state, state_since, created_at,
		updated_at, result, preview, transcript, deployed_at, next_attempt_at, outcome_check, mode, owner, phase, limits,
		checkout_repository_id, author, automatic, llm_prompt_tokens)
		VALUES ('j1', 'r1', 'agent', 'engine|s1|1', 7, 'done', 1, 2, 3, '{"x":1}', '{"posted":true}', '{"steps":2}', 4, NULL,
		        NULL, 'workflow', 'engine', 'implement', '{"max_steps":80}', 'r2', 'bob', 1, 1234),
		       ('j2', 'r2', 'pr_review', 'old', 8, 'failed', 1, 2, 3, NULL, NULL, NULL, NULL, 99, '{"a":true}', 'apply',
		        'features', '', '', '', '', 0, 0)`)
	mustExec(t, raw, `INSERT INTO job_events (job_id, seq, at, message) VALUES ('j1', 1, 5, 'one'), ('j1', 2, 6, 'two'), ('j2', 1, 7, 'x')`)
	mustExec(t, raw, `INSERT INTO job_changes (job_id, base_sha, files, bytes, created_at) VALUES ('j1', 'abc', '[{"path":"a"}]', 15, 8)`)

	before := snapshot(ctx, t, raw)
	schemaBefore := schemaOf(ctx, t, raw)

	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if after := snapshot(ctx, t, raw); !reflect.DeepEqual(after, before) {
		t.Fatalf("rows changed by the migration:\nbefore %v\nafter  %v", before, after)
	}
	assertNoForeignKeyProblems(ctx, t, raw)
	schemaAfter := schemaOf(ctx, t, raw)
	for _, tbl := range rebuilt {
		b, a := schemaBefore[tbl], schemaAfter[tbl]
		if tbl == "runs" || tbl == "jobs" {
			// Only repository_id's NOT NULL goes, and the runs table gains the
			// index of the per-workflow cap.
			b.columns = strings.Replace(b.columns, "repository_id TEXT notnull=1", "repository_id TEXT notnull=0", 1)
			a.indexes = strings.Replace(a.indexes, "runs_workflow_caps(workflow_id,automatic,state) where repository_id is null;", "", 1)
		}
		if !reflect.DeepEqual(a, b) {
			t.Errorf("schema of %s changed:\nbefore %+v\nafter  %+v", tbl, b, a)
		}
	}
	if !schemaAfter["workflow_triggers"].exists {
		t.Fatal("workflow_triggers was not created")
	}

	// Deleting a repository still cascades to its runs and jobs and on to
	// their children.
	mustExec(t, raw, `INSERT INTO repositories (id, connection_id, owner, name, created_at, updated_at) VALUES ('r3', 'c1', 'o', 'c', 1, 1)`)
	mustExec(t, raw, `INSERT INTO runs (id, workflow_id, version, repository_id, item_kind, item_number, dedupe_key, state, created_at, updated_at)
		VALUES ('u3', 'w1', 1, 'r3', 'issue', 1, 'k3', 'done', 1, 1)`)
	mustExec(t, raw, `INSERT INTO run_steps (id, run_id, path, kind, state, started_at, updated_at) VALUES ('s3', 'u3', 'steps[0]', 'uses', 'done', 1, 1)`)
	mustExec(t, raw, `DELETE FROM repositories WHERE id = 'r3'`)
	if n := count(ctx, t, raw, `SELECT COUNT(*) FROM run_steps WHERE id = 's3'`); n != 0 {
		t.Fatalf("a step of a deleted repository's run survived (%d)", n)
	}

	// Rows without a repository fit now, and keep Down from running.
	mustExec(t, raw, `INSERT INTO runs (id, workflow_id, version, repository_id, item_kind, item_number, dedupe_key, state, created_at, updated_at)
		VALUES ('u4', 'w1', 1, NULL, '', 0, 'k4', 'running', 1, 1)`)
	mustExec(t, raw, `INSERT INTO jobs (id, repository_id, feature, dedupe_key, state, state_since, created_at, updated_at)
		VALUES ('j4', NULL, 'agent', 'k4', 'queued', 1, 1, 1)`)
	_, err = p.DownTo(ctx, 18)
	if err == nil || !strings.Contains(err.Error(), "runs or jobs without a repository exist, so delete them before undoing migration 00019") {
		t.Fatalf("down with repository-less rows = %v, want the refusal", err)
	}
	if after := count(ctx, t, raw, `SELECT COUNT(*) FROM runs WHERE id = 'u4'`); after != 1 {
		t.Fatal("the refused down lost a run")
	}
	mustExec(t, raw, `DELETE FROM runs WHERE id = 'u4'`)
	mustExec(t, raw, `DELETE FROM jobs WHERE id = 'j4'`)

	if _, err := p.DownTo(ctx, 18); err != nil {
		t.Fatal(err)
	}
	if after := snapshot(ctx, t, raw); !reflect.DeepEqual(after, before) {
		t.Fatalf("rows changed by down:\nbefore %v\nafter  %v", before, after)
	}
	assertNoForeignKeyProblems(ctx, t, raw)
	if got := schemaOf(ctx, t, raw); !reflect.DeepEqual(pick(got, rebuilt), pick(schemaBefore, rebuilt)) {
		t.Fatalf("down did not restore the schema:\nbefore %+v\nafter  %+v", pick(schemaBefore, rebuilt), pick(got, rebuilt))
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if after := snapshot(ctx, t, raw); !reflect.DeepEqual(after, before) {
		t.Fatal("rows changed by the second up")
	}
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatalf("%v\n%s", err, q)
	}
}

func count(ctx context.Context, t *testing.T, db *sql.DB, q string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx, q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// snapshot renders every row of the rebuilt tables with each value's
// storage class, keyed by table, in primary key order.
func snapshot(ctx context.Context, t *testing.T, db *sql.DB) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, tbl := range rebuilt {
		cols := columnNames(ctx, t, db, tbl)
		exprs := make([]string, len(cols))
		for i, c := range cols {
			exprs[i] = fmt.Sprintf("'%s=' || typeof(%q) || ':' || quote(%q)", c, c, c)
		}
		rows, err := db.QueryContext(ctx, `SELECT `+strings.Join(exprs, " || ' ' || ")+` FROM `+tbl+` ORDER BY `+strings.Join(cols, ", "))
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out[tbl] = append(out[tbl], s)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
	}
	return out
}

// columnNames lists a table's columns sorted by name, so the comparison
// does not depend on their order.
func columnNames(ctx context.Context, t *testing.T, db *sql.DB, tbl string) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info(?) ORDER BY name`, tbl)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

type tableSchema struct {
	exists  bool
	columns string // name, type, notnull, default, pk, in table order
	indexes string // name(columns) where ..., unique and partial ones included
	fks     string
}

var spaces = regexp.MustCompile(`\s+`)

func schemaOf(ctx context.Context, t *testing.T, db *sql.DB) map[string]tableSchema {
	t.Helper()
	out := map[string]tableSchema{}
	for _, tbl := range append(append([]string{}, rebuilt...), "workflow_triggers") {
		var s tableSchema
		s.exists = count(ctx, t, db, fmt.Sprintf(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = '%s'`, tbl)) == 1
		s.columns = joinRows(ctx, t, db, `SELECT name || ' ' || type || ' notnull=' || "notnull" || ' default=' || COALESCE(dflt_value, 'none') ||
			' pk=' || pk FROM pragma_table_info(?) ORDER BY cid`, tbl)
		s.indexes = joinRows(ctx, t, db, `SELECT il.name || '(' || (SELECT group_concat(name, ',') FROM (SELECT name FROM pragma_index_info(il.name) ORDER BY seqno)) || ')'
			|| ' unique=' || il."unique" || ' origin=' || il.origin || ' partial=' || il.partial
			|| COALESCE(' ' || lower(substr(m.sql, instr(upper(m.sql), ' WHERE '))), '')
			FROM pragma_index_list(?) il LEFT JOIN sqlite_master m ON m.name = il.name ORDER BY il.name`, tbl)
		s.indexes = spaces.ReplaceAllString(s.indexes, " ")
		s.indexes = strings.ReplaceAll(s.indexes, " unique=0 origin=c partial=1 where ", " where ")
		s.indexes = strings.ReplaceAll(s.indexes, ") unique=0 origin=c partial=0", ")")
		s.fks = joinRows(ctx, t, db, `SELECT "from" || '->' || "table" || '.' || COALESCE("to", '') || ' ' || on_delete || ' ' || on_update
			FROM pragma_foreign_key_list(?) ORDER BY "from"`, tbl)
		out[tbl] = s
	}
	return out
}

func joinRows(ctx context.Context, t *testing.T, db *sql.DB, q string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		t.Fatalf("%v\n%s", err, q)
	}
	defer func() { _ = rows.Close() }()
	var parts []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ";") + ";"
}

func pick(m map[string]tableSchema, keys []string) map[string]tableSchema {
	out := map[string]tableSchema{}
	for _, k := range keys {
		out[k] = m[k]
	}
	return out
}

func assertNoForeignKeyProblems(ctx context.Context, t *testing.T, db *sql.DB) {
	t.Helper()
	if n := count(ctx, t, db, `SELECT COUNT(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Fatalf("PRAGMA foreign_key_check reports %d problems", n)
	}
	var fk int
	if err := db.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign keys are %d (%v), want on", fk, err)
	}
}
