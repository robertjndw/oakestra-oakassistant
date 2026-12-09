package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTest(t *testing.T) *DB {
	t.Helper()
	db, err := Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestOpenCreatesSchema(t *testing.T) {
	db := openTest(t)
	for _, table := range []string{"connections", "repositories", "repo_features", "llm_endpoints", "jobs", "settings"} {
		var name string
		err := db.QueryRowContext(t.Context(),
			`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name)
		if err != nil {
			t.Errorf("table %s: %v", table, err)
		}
	}
}

func TestOpenPragmas(t *testing.T) {
	db := openTest(t)
	tests := []struct {
		pragma string
		want   string
	}{
		{"journal_mode", "wal"},
		{"foreign_keys", "1"},
		{"synchronous", "1"},
	}
	for _, tt := range tests {
		var got string
		if err := db.QueryRowContext(t.Context(), `PRAGMA `+tt.pragma).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != tt.want {
			t.Errorf("%s = %q, want %q", tt.pragma, got, tt.want)
		}
	}
}

func TestOpenIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	for i := range 2 {
		db, err := Open(t.Context(), dir)
		if err != nil {
			t.Fatalf("Open #%d: %v", i, err)
		}
		_ = db.Close()
	}
}

func TestOpenRejectsEmptyDir(t *testing.T) {
	if _, err := Open(t.Context(), ""); err == nil {
		t.Fatal("empty data dir accepted")
	}
}

// seedRepo inserts a connection and a repository and returns the
// repository id.
func seedRepo(t *testing.T, db *DB) string {
	t.Helper()
	ctx := t.Context()
	conn, repo := NewID(PrefixConnection), NewID(PrefixRepository)
	if _, err := db.ExecContext(ctx,
		`INSERT INTO connections (id, name, kind, base_url, created_at, updated_at)
		 VALUES (?, 'gh', 'github', 'https://api.github.com', 0, 0)`, conn); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO repositories (id, connection_id, owner, name, created_at, updated_at)
		 VALUES (?, ?, 'oakestra', 'oakestra', 0, 0)`, repo, conn); err != nil {
		t.Fatal(err)
	}
	return repo
}

func insertJob(t *testing.T, db *DB, repo, dedupe string) error {
	t.Helper()
	_, err := db.ExecContext(t.Context(),
		`INSERT INTO jobs (id, repository_id, feature, dedupe_key, state, state_since, created_at, updated_at)
		 VALUES (?, ?, 'pr_review', ?, 'queued', 0, 0, 0)`, NewID(PrefixJob), repo, dedupe)
	return err
}

func TestSchemaDefaults(t *testing.T) {
	db := openTest(t)
	ctx := t.Context()
	repo := seedRepo(t, db)

	var enabled, reproduce int
	var pollState, placement string
	var interval sql.NullInt64
	if err := db.QueryRowContext(ctx,
		`SELECT enabled, reproduce, poll_state, placement_cluster, poll_interval_ms FROM repositories WHERE id = ?`, repo).
		Scan(&enabled, &reproduce, &pollState, &placement, &interval); err != nil {
		t.Fatal(err)
	}
	if enabled != 1 || reproduce != 0 || pollState != "{}" || placement != "" || interval.Valid {
		t.Errorf("repository defaults: enabled=%d reproduce=%d poll_state=%q placement=%q interval=%v",
			enabled, reproduce, pollState, placement, interval)
	}

	if _, err := db.ExecContext(ctx,
		`INSERT INTO repo_features (repository_id, feature, updated_at) VALUES (?, 'issue_triage', 0)`, repo); err != nil {
		t.Fatal(err)
	}
	var mode, options string
	if err := db.QueryRowContext(ctx,
		`SELECT mode, options FROM repo_features WHERE repository_id = ?`, repo).Scan(&mode, &options); err != nil {
		t.Fatal(err)
	}
	if mode != "suggest" || options != "{}" {
		t.Errorf("feature defaults: mode=%q options=%q", mode, options)
	}

	if err := insertJob(t, db, repo, "k1"); err != nil {
		t.Fatal(err)
	}
	var result sql.NullString
	var event, serviceID string
	if err := db.QueryRowContext(ctx, `SELECT result, event, service_id FROM jobs`).Scan(&result, &event, &serviceID); err != nil {
		t.Fatal(err)
	}
	if result.Valid || event != "{}" || serviceID != "" {
		t.Errorf("job defaults: result=%v event=%q service_id=%q", result, event, serviceID)
	}
}

func TestSchemaConstraints(t *testing.T) {
	db := openTest(t)
	ctx := t.Context()
	repo := seedRepo(t, db)

	tests := []struct {
		name string
		run  func() error
	}{
		{"duplicate dedupe key", func() error {
			if err := insertJob(t, db, repo, "gh/o/r/pr_review/7/abc"); err != nil {
				return err
			}
			return insertJob(t, db, repo, "gh/o/r/pr_review/7/abc")
		}},
		{"job for unknown repository", func() error { return insertJob(t, db, "r_missing", "k2") }},
		{"duplicate repository", func() error {
			_, err := db.ExecContext(ctx,
				`INSERT INTO repositories (id, connection_id, owner, name, created_at, updated_at)
				 SELECT ?, connection_id, owner, name, 0, 0 FROM repositories WHERE id = ?`, NewID(PrefixRepository), repo)
			return err
		}},
		{"two default endpoints", func() error {
			for _, name := range []string{"a", "b"} {
				if _, err := db.ExecContext(ctx,
					`INSERT INTO llm_endpoints (id, name, base_url, default_model, is_default, created_at, updated_at)
					 VALUES (?, ?, 'http://x/v1', 'm', 1, 0, 0)`, NewID(PrefixLLMEndpoint), name); err != nil {
					return err
				}
			}
			return nil
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.run(); err == nil {
				t.Fatal("constraint not enforced")
			}
		})
	}
}

func TestDeletingRepositoryCascades(t *testing.T) {
	db := openTest(t)
	ctx := t.Context()
	repo := seedRepo(t, db)
	if err := insertJob(t, db, repo, "k"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO repo_features (repository_id, feature, updated_at) VALUES (?, 'pr_review', 0)`, repo); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM repositories WHERE id = ?`, repo); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"jobs", "repo_features"} {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s rows after repository delete = %d, %v", table, n, err)
		}
	}
}

func TestTxRollsBackOnError(t *testing.T) {
	db := openTest(t)
	ctx := t.Context()
	boom := errors.New("boom")
	err := db.Tx(ctx, func(tx *sql.Tx) error {
		if err := PutSetting(ctx, tx, "k", 1); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Tx err = %v, want boom", err)
	}
	var v int
	ok, err := GetSetting(ctx, db, "k", &v)
	if err != nil || ok {
		t.Fatalf("setting survived rollback: ok=%v err=%v", ok, err)
	}
}

func TestTxRollsBackOnPanic(t *testing.T) {
	db := openTest(t)
	ctx := t.Context()
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("panic was swallowed")
			}
		}()
		_ = db.Tx(ctx, func(tx *sql.Tx) error {
			_ = PutSetting(ctx, tx, "k", 1)
			panic("boom")
		})
	}()
	var v int
	if ok, _ := GetSetting(ctx, db, "k", &v); ok {
		t.Fatal("setting survived a panicking transaction")
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	db := openTest(t)
	ctx := t.Context()

	if err := PutSetting(ctx, db, SettingRunnerImage, "img:1"); err != nil {
		t.Fatal(err)
	}
	if err := PutSetting(ctx, db, SettingRunnerImage, "img:2"); err != nil {
		t.Fatal(err)
	}
	got, ok, err := GetSettingAs[string](ctx, db, SettingRunnerImage)
	if err != nil || !ok || got != "img:2" {
		t.Fatalf("GetSettingAs = %q, %v, %v", got, ok, err)
	}
	var raw string
	if err := db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, SettingRunnerImage).Scan(&raw); err != nil || raw != `"img:2"` {
		t.Fatalf("stored value %q, %v", raw, err)
	}

	if err := DeleteSetting(ctx, db, SettingRunnerImage); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := GetSettingAs[string](ctx, db, SettingRunnerImage); ok || err != nil || got != "" {
		t.Fatalf("after delete: %q ok=%v err=%v", got, ok, err)
	}
	if got, ok, err := GetSettingAs[int](ctx, db, SettingMaxConcurrentJobs); ok || err != nil || got != 0 {
		t.Fatalf("unset key: %d ok=%v err=%v", got, ok, err)
	}
}

func TestSettingDecodeError(t *testing.T) {
	db := openTest(t)
	ctx := t.Context()
	if err := PutSetting(ctx, db, SettingMaxConcurrentJobs, "many"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := GetSettingAs[int](ctx, db, SettingMaxConcurrentJobs); err == nil {
		t.Fatal("string decoded into int")
	}
}

func TestConcurrentWriters(t *testing.T) {
	db := openTest(t)
	ctx := t.Context()
	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for range n {
		wg.Go(func() {
			errs <- db.Tx(ctx, func(tx *sql.Tx) error {
				var cur int
				if _, err := GetSetting(ctx, tx, "counter", &cur); err != nil {
					return err
				}
				return PutSetting(ctx, tx, "counter", cur+1)
			})
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("writer: %v", err)
		}
	}
	got, _, err := GetSettingAs[int](ctx, db, "counter")
	if err != nil {
		t.Fatal(err)
	}
	if got != n {
		t.Fatalf("counter = %d, want %d (lost update: transactions are not serialised)", got, n)
	}
}

func TestNewID(t *testing.T) {
	id := NewID(PrefixJob)
	if !strings.HasPrefix(id, "j_") || len(id) != 2+26 {
		t.Fatalf("id %q", id)
	}
	for _, r := range id[2:] {
		if !strings.ContainsRune(idAlphabet, r) {
			t.Fatalf("id %q contains %q outside the alphabet", id, r)
		}
	}
	base := time.UnixMilli(1_700_000_000_000)
	prev := NewIDAt("r", base)
	for i := 1; i < 500; i++ {
		next := NewIDAt("r", base.Add(time.Duration(i)*time.Millisecond))
		if next <= prev {
			t.Fatalf("id at +%dms (%s) does not sort after %s", i, next, prev)
		}
		prev = next
	}
	seen := make(map[string]bool)
	for range 5000 {
		id := NewIDAt("", base)
		if seen[id] {
			t.Fatalf("duplicate id %s", id)
		}
		seen[id] = true
	}
}

func TestMillisRoundTrip(t *testing.T) {
	now := time.Now().Truncate(time.Millisecond).UTC()
	if got := FromMillis(Millis(now)); !got.Equal(now) {
		t.Errorf("round trip = %v, want %v", got, now)
	}
}

func TestIsUniqueViolation(t *testing.T) {
	db := openTest(t)
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `CREATE TABLE u (a TEXT NOT NULL UNIQUE, b INTEGER CHECK (b > 0))`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO u (a, b) VALUES ('x', 1)`); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		stmt string
		want bool
	}{
		{"duplicate", `INSERT INTO u (a, b) VALUES ('x', 2)`, true},
		{"not null", `INSERT INTO u (a, b) VALUES (NULL, 2)`, false},
		{"check", `INSERT INTO u (a, b) VALUES ('y', 0)`, false},
		{"syntax", `INSERT INTO`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := db.ExecContext(ctx, tc.stmt)
			if err == nil {
				t.Fatal("statement succeeded")
			}
			if got := IsUniqueViolation(fmt.Errorf("wrapped: %w", err)); got != tc.want {
				t.Fatalf("IsUniqueViolation(%v) = %v, want %v", err, got, tc.want)
			}
		})
	}
	if IsUniqueViolation(nil) {
		t.Fatal("nil is a violation")
	}
}
