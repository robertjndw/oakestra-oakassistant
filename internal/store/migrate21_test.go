package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// 00021 adds workflow_repositories.triggers. A row written before it was
// for a definition whose one repository trigger is the lift of the older
// form, at index 0, so it reads '[0]' and keeps its assigned flag; down
// takes the column away again.
func TestTriggerRepositoriesMigration(t *testing.T) {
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
	if _, err := p.UpTo(ctx, 20); err != nil {
		t.Fatal(err)
	}
	mustExec(t, raw, `INSERT INTO connections (id, name, kind, base_url, private_key, created_at, updated_at)
		VALUES ('c1', 'gh', 'github', 'https://api.github.com', '', 1, 1)`)
	mustExec(t, raw, `INSERT INTO repositories (id, connection_id, owner, name, created_at, updated_at)
		VALUES ('r1', 'c1', 'o', 'a', 1, 1), ('r2', 'c1', 'o', 'b', 1, 1)`)
	mustExec(t, raw, `INSERT INTO workflows (id, name, enabled, version, created_at, updated_at) VALUES ('w1', 'one', 1, 1, 1, 1)`)
	mustExec(t, raw, `INSERT INTO workflow_repositories (workflow_id, repository_id, assigned) VALUES ('w1', 'r1', 1)`)

	if _, err := p.UpTo(ctx, 21); err != nil {
		t.Fatal(err)
	}
	var trig string
	var assigned int
	if err := raw.QueryRowContext(ctx, `SELECT triggers, assigned FROM workflow_repositories WHERE workflow_id = 'w1' AND repository_id = 'r1'`).
		Scan(&trig, &assigned); err != nil {
		t.Fatal(err)
	}
	if trig != "[0]" || assigned != 1 {
		t.Errorf("old row has triggers %q, assigned %d; want [0], 1", trig, assigned)
	}
	mustExec(t, raw, `INSERT INTO workflow_repositories (workflow_id, repository_id) VALUES ('w1', 'r2')`)
	if err := raw.QueryRowContext(ctx, `SELECT triggers FROM workflow_repositories WHERE repository_id = 'r2'`).Scan(&trig); err != nil {
		t.Fatal(err)
	}
	if trig != "[0]" {
		t.Errorf("new row without triggers has %q, want [0]", trig)
	}

	if _, err := p.DownTo(ctx, 20); err != nil {
		t.Fatal(err)
	}
	if n := count(ctx, t, raw, `SELECT COUNT(*) FROM pragma_table_info('workflow_repositories') WHERE name = 'triggers'`); n != 0 {
		t.Error("down kept the triggers column")
	}
	if n := count(ctx, t, raw, `SELECT COUNT(*) FROM workflow_repositories`); n != 2 {
		t.Errorf("down left %d rows, want 2", n)
	}
	assertNoForeignKeyProblems(ctx, t, raw)
}
