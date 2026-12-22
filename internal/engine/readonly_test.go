package engine

import (
	"errors"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// readOnly embeds forge.Forge, so a write added to the interface later is
// promoted from the real forge unless it is overridden. This lists the
// writes a dry run must refuse.
func TestReadOnlyRefusesWrites(t *testing.T) {
	ro := readOnly{} // a nil embedded forge panics if a call slips through
	ctx := t.Context()
	r := forge.Repo{Owner: "o", Name: "r"}
	calls := map[string]error{}
	_, calls["CreateIssue"] = ro.CreateIssue(ctx, r, forge.NewIssue{Title: "t", Marker: "oakassistant:x"})
	_, calls["OpenPull"] = ro.OpenPull(ctx, r, forge.NewPull{})
	_, calls["UpsertComment"] = ro.UpsertComment(ctx, r, forge.IssueSubject(1), "oakassistant:x", "b")
	calls["AddLabels"] = ro.AddLabels(ctx, r, forge.IssueSubject(1), []string{"a"})
	for name, err := range calls {
		if !errors.Is(err, forge.ErrForbidden) {
			t.Errorf("%s in a dry run = %v, want forge.ErrForbidden", name, err)
		}
	}
}
