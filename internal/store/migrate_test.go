package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
)

// A GitHub connection stored before connections became platform-neutral
// keeps its sealed key, App id, slug and installations across 00012, and
// comes back unchanged when the migration is undone.
func TestConnectionConfigMigration(t *testing.T) {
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
	if _, err := p.UpTo(ctx, 11); err != nil {
		t.Fatal(err)
	}

	box := testBox(t, 3)
	key := []byte("-----BEGIN RSA PRIVATE KEY-----\nMIIE\n-----END RSA PRIVATE KEY-----")
	const aad = "connections.private_key:c_old"
	if _, err := raw.ExecContext(ctx,
		`INSERT INTO connections (id, name, kind, base_url, app_id, app_slug, installation_ids, handle, private_key, created_at, updated_at)
		 VALUES ('c_old', 'gh', 'github', 'https://api.github.com', '4711', 'oak', '{"acme":12,"Other":34}', 'OakBot', ?, 1, 2),
		        ('c_bare', 'bare', 'github', 'https://api.github.com', '', '', '{}', '', '', 1, 2)`,
		box.Seal(key, aad)); err != nil {
		t.Fatal(err)
	}

	type row struct {
		config, state map[string]any
	}
	readNew := func(id string) row {
		t.Helper()
		var cfg, st string
		if err := raw.QueryRowContext(ctx, `SELECT config, driver_state FROM connections WHERE id = ?`, id).Scan(&cfg, &st); err != nil {
			t.Fatal(err)
		}
		var r row
		if err := json.Unmarshal([]byte(cfg), &r.config); err != nil {
			t.Fatalf("config %q: %v", cfg, err)
		}
		if err := json.Unmarshal([]byte(st), &r.state); err != nil {
			t.Fatalf("driver_state %q: %v", st, err)
		}
		return r
	}
	checkUp := func() {
		t.Helper()
		got := readNew("c_old")
		want := row{
			config: map[string]any{"app_id": "4711"},
			state:  map[string]any{"slug": "oak", "installations": map[string]any{"acme": 12.0, "Other": 34.0}},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("migrated = %+v, want %+v", got, want)
		}
		if bare := readNew("c_bare"); len(bare.config) != 0 || len(bare.state) != 0 {
			t.Fatalf("empty connection migrated to %+v", bare)
		}
		var sealed string
		if err := raw.QueryRowContext(ctx, `SELECT private_key FROM connections WHERE id = 'c_old'`).Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		opened, err := box.Open(sealed, aad)
		if err != nil || string(opened) != string(key) {
			t.Fatalf("Open after migration = %q, %v", opened, err)
		}
		for _, col := range []string{"app_id", "app_slug", "installation_ids"} {
			if hasColumn(ctx, t, raw, col) {
				t.Fatalf("column %s still exists", col)
			}
		}
	}

	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	checkUp()

	if _, err := p.DownTo(ctx, 11); err != nil {
		t.Fatal(err)
	}
	var appID, slug, inst string
	if err := raw.QueryRowContext(ctx, `SELECT app_id, app_slug, installation_ids FROM connections WHERE id = 'c_old'`).
		Scan(&appID, &slug, &inst); err != nil {
		t.Fatal(err)
	}
	var instMap map[string]int64
	if err := json.Unmarshal([]byte(inst), &instMap); err != nil {
		t.Fatalf("installation_ids %q: %v", inst, err)
	}
	if appID != "4711" || slug != "oak" || !reflect.DeepEqual(instMap, map[string]int64{"acme": 12, "Other": 34}) {
		t.Fatalf("after down: app_id %q slug %q installations %q", appID, slug, inst)
	}
	if hasColumn(ctx, t, raw, "config") || hasColumn(ctx, t, raw, "driver_state") {
		t.Fatal("down kept the new columns")
	}

	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	checkUp()
}

func hasColumn(ctx context.Context, t *testing.T, db *sql.DB, col string) bool {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('connections') WHERE name = ?`, col).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}
