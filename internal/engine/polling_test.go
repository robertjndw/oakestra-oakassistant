package engine

import (
	"errors"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Feedback from people without write access is checked again on every poll,
// so it should cost one request per author, not one per comment.
func TestPermissionsAskedOncePerAuthorAndPoll(t *testing.T) {
	h := newHarness(t)
	repo := forge.Repository{Repo: repoA}
	perms := permissions{}
	before := h.forge.Calls("UserPermission")
	for _, login := range []string{"outsider", "Outsider", "outsider", "maint", "maint"} {
		ok, err := perms.fromOK(t.Context(), h.forge, repo, workflow.Match{}, self{login: "oak-bot[bot]"}, login)
		if err != nil || ok != (login == "maint") {
			t.Fatalf("%s: %v, %v", login, ok, err)
		}
	}
	if n := h.forge.Calls("UserPermission") - before; n != 2 {
		t.Errorf("%d permission requests, want 2", n)
	}
	// The cache must not bypass a matcher's from list.
	if ok, _ := perms.fromOK(t.Context(), h.forge, repo, workflow.Match{From: []string{"other"}}, self{}, "maint"); ok {
		t.Error("from was ignored for a known login")
	}
}

func TestListRunsLeavesBodiesOut(t *testing.T) {
	h := newHarness(t)
	h.save(template(t, "plan-fix"))
	is := h.issue("alice", "Crash", "It crashes.")
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak fix"))
	h.settle()
	rs, err := h.e.ListRuns(t.Context(), RunFilter{})
	if err != nil || len(rs) != 1 {
		t.Fatalf("%d runs, %v", len(rs), err)
	}
	full := h.run(rs[0].ID)
	if got, want := StartedByOf(rs[0]), StartedByOf(full); got != want || got.Kind != StartedByCommand {
		t.Errorf("started by %+v in the list, %+v in full", got, want)
	}
	item, _ := rs[0].Data["item"].(map[string]any)
	whole, _ := full.Data["item"].(map[string]any)
	if item["title"] != "Crash" || item["url"] != whole["url"] || item["body"] != nil {
		t.Errorf("item in the list = %v", item)
	}
}

func TestSkippedRunsArePruned(t *testing.T) {
	h := newHarness(t)
	h.save(template(t, "plan-fix"))
	is := h.issue("alice", "Crash", "It crashes.")
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak fix"))
	h.settle()
	id := h.only().ID
	skip := func(age time.Duration) {
		t.Helper()
		if _, err := h.db.ExecContext(t.Context(), `UPDATE runs SET state = 'skipped', ended_at = ? WHERE id = ?`,
			store.Millis(h.clock.Now().Add(-age)), id); err != nil {
			t.Fatal(err)
		}
	}
	skip(SkippedRetention - time.Hour)
	h.clock.Advance(pruneEvery)
	h.e.pruneSkipped(t.Context())
	h.run(id)
	skip(SkippedRetention + time.Hour)
	h.e.pruneSkipped(t.Context())
	h.run(id) // Not due again yet.
	h.clock.Advance(pruneEvery)
	h.e.pruneSkipped(t.Context())
	if _, err := h.e.GetRun(t.Context(), id); !errors.Is(err, ErrNotFound) {
		t.Errorf("an old skipped run is still there: %v", err)
	}
}
