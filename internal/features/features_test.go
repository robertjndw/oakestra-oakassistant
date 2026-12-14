package features

import (
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

func TestValidateMode(t *testing.T) {
	tests := []struct {
		id   string
		mode Mode
		ok   bool
	}{
		{PRReview, ModeApply, true},
		{IssueTriage, ModeOff, true},
		{BugEnrichment, ModeSuggest, true},
		{"nope", ModeOff, false},
		{PRReview, "auto", false},
	}
	reg := Builtin()
	for _, tt := range tests {
		if err := reg.ValidateMode(tt.id, tt.mode); (err == nil) != tt.ok {
			t.Errorf("ValidateMode(%q, %q) = %v", tt.id, tt.mode, err)
		}
	}
}

func TestModesDefaultAndStore(t *testing.T) {
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `INSERT INTO connections (id, name, kind, base_url, created_at, updated_at) VALUES ('c', 'c', 'github', 'x', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO repositories (id, connection_id, owner, name, created_at, updated_at) VALUES ('r', 'c', 'o', 'n', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	reg := Builtin()
	m, err := reg.Modes(ctx, db, "r")
	if err != nil || len(m) != 4 || m[PRReview] != DefaultMode || m[FixIssue] != DefaultMode {
		t.Fatalf("defaults %v, %v", m, err)
	}
	if err := reg.SetModes(ctx, db, "r", map[string]Mode{PRReview: ModeOff}); err != nil {
		t.Fatal(err)
	}
	if err := reg.SetModes(ctx, db, "r", map[string]Mode{"bogus": ModeOff}); err == nil {
		t.Fatal("unknown feature stored")
	}
	m, _ = reg.Modes(ctx, db, "r")
	if m[PRReview] != ModeOff || m[IssueTriage] != ModeSuggest {
		t.Fatalf("modes %v", m)
	}
}
