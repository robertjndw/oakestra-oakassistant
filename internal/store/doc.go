// Package store owns the SQLite database: opening it with the right
// pragmas, applying the embedded goose migrations, and a few generic helpers
// (transactions, settings, ids, time conversion, secret encryption).
//
// It deliberately has no per-table query code. The packages that own a
// table (named in the "Owner:" line of each table in
// migrations/00001_init.sql and of each column a later migration adds) write
// their own small repositories against the *DB handle from here. The schema
// and its conventions are documented in 00001_init.sql.
//
// The driver is modernc.org/sqlite, so binaries build with CGO_ENABLED=0.
// The database runs in WAL mode with a busy timeout, foreign keys on, and
// BEGIN IMMEDIATE for transactions: SQLite allows one writer at a time, and
// taking the write lock up front turns would-be deadlocks between two
// read-then-write transactions into a short wait instead of SQLITE_BUSY.
// Claiming a queued job (read the next row, mark it launching) relies on
// that.
//
// SecretBox seals the secret columns (connections.secret,
// llm_endpoints.api_key, integrations.secret, workflow_triggers.secret) with AES-256-GCM under
// OAS_SECRET_KEY. Pass the table, column and row id as associated data so
// a sealed value only opens where it was written. A lost or changed key makes existing secrets
// unreadable (ErrUnseal); they have to be entered again.
package store
