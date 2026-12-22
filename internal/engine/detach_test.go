package engine

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

func onRepos(name string, refs ...string) *workflow.Definition {
	d := mustYAML(`
name: ` + name + `
triggers:
  - repository:
      repositories: []
      events:
        - command: look
          on: issue
steps:
  - id: look
    uses: agent.run
    with:
      prompt: Look.
`)
	d.SetRepositories(refs...)
	return d
}

func (h *harness) deleteRepo(id string) func(context.Context, *sql.Tx) error {
	return func(ctx context.Context, tx *sql.Tx) error { return h.repos.DeleteRepositoryTx(ctx, tx, id) }
}

// A repository delete that one workflow refuses changes no workflow and
// keeps the repository; once nothing refuses, every workflow loses it and
// it is gone, together.
func TestDetachRepositoryIsAllOrNothing(t *testing.T) {
	h := newHarness(t)
	docs := h.addDocs()
	a := h.saveAs(onRepos("A both", repoRefA, repoRefDocs))
	b := h.saveAs(onRepos("B only", repoRefA))

	err := h.e.DetachRepository(t.Context(), h.repo.ID, repoRefA, "admin", h.deleteRepo(h.repo.ID))
	de, ok := errors.AsType[*DetachError](err)
	if !ok || de.Workflow != "B only" || !hasProblem(err, "Choose at least one repository") {
		t.Fatalf("detach: %v, want B only's problem", err)
	}
	for _, w := range []Workflow{a, b} {
		got, err := h.e.Workflow(t.Context(), w.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Version != 1 {
			t.Errorf("%s is at version %d after the refused delete, want 1", w.Name, got.Version)
		}
		ids, _ := h.e.RepositoryIDs(t.Context(), w.ID)
		if !slices.Contains(ids, h.repo.ID) {
			t.Errorf("%s stopped listening to oak/app: %v", w.Name, ids)
		}
	}
	if _, err := h.repos.GetRepository(t.Context(), h.repo.ID); err != nil {
		t.Fatalf("the refused delete removed the repository: %v", err)
	}

	if err := h.e.SetEnabled(t.Context(), b.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := h.e.DetachRepository(t.Context(), h.repo.ID, repoRefA, "admin", h.deleteRepo(h.repo.ID)); err != nil {
		t.Fatalf("detach: %v", err)
	}
	if _, err := h.repos.GetRepository(t.Context(), h.repo.ID); !errors.Is(err, forge.ErrRepositoryNotFound) {
		t.Errorf("repository after the delete: %v", err)
	}
	gotA, _ := h.e.Workflow(t.Context(), a.ID)
	if gotA.Version != 2 || !slices.Equal(gotA.Definition.ListenedRepositories(), []string{repoRefDocs}) {
		t.Errorf("A: version %d, repositories %v", gotA.Version, gotA.Definition.ListenedRepositories())
	}
	if ids, _ := h.e.RepositoryIDs(t.Context(), a.ID); !slices.Equal(ids, []string{docs.ID}) {
		t.Errorf("A listens to %v, want [%s]", ids, docs.ID)
	}
	gotB, _ := h.e.Workflow(t.Context(), b.ID)
	if gotB.Version != 2 || len(gotB.Definition.ListenedRepositories()) != 0 {
		t.Errorf("B: version %d, repositories %v", gotB.Version, gotB.Definition.ListenedRepositories())
	}
}

// A failed delete inside the transaction rolls back the workflows saved
// before it.
func TestDetachRepositoryRollsBackWithTheDelete(t *testing.T) {
	h := newHarness(t)
	h.addDocs()
	a := h.saveAs(onRepos("A both", repoRefA, repoRefDocs))
	boom := errors.New("boom")
	err := h.e.DetachRepository(t.Context(), h.repo.ID, repoRefA, "admin", func(context.Context, *sql.Tx) error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("detach: %v", err)
	}
	if got, _ := h.e.Workflow(t.Context(), a.ID); got.Version != 1 {
		t.Errorf("A is at version %d, want 1", got.Version)
	}
}

// Taking back a repository a failed save added never removes one a
// workflow listens to by then: the delete itself decides.
func TestRemoveAddedRepositoryOnlyWhenUnused(t *testing.T) {
	h := newHarness(t)
	h.forge.AddRepo(repoDocs)
	add := &recordingAdder{h: h}
	b, err := h.e.Save(t.Context(), SaveRequest{Definition: onRepos("B", repoRefDocs), Repositories: add})
	if err != nil {
		t.Fatal(err)
	}
	id := h.storedRepos()["oak/docs"]
	// What a concurrent failed save that added oak/docs would do now.
	h.e.removeRepositories(t.Context(), add, []string{id})
	if _, err := h.repos.GetRepository(t.Context(), id); err != nil {
		t.Fatalf("the rollback removed a repository B listens to: %v", err)
	}
	if ids, _ := h.e.RepositoryIDs(t.Context(), b.Workflow.ID); !slices.Equal(ids, []string{id}) {
		t.Errorf("B listens to %v, want [%s]", ids, id)
	}
	if err := h.e.SetEnabled(t.Context(), b.Workflow.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := h.e.Delete(t.Context(), b.Workflow.ID, "admin"); err != nil {
		t.Fatal(err)
	}
}

// A save that found the workflow switched off but commits after an enable
// is judged again inside its transaction.
func TestSaveJudgesEnabledInsideItsTransaction(t *testing.T) {
	h := newHarness(t)
	off := false
	s, err := h.e.Save(t.Context(), SaveRequest{Definition: onRepos("W", repoRefA), Enabled: &off})
	if err != nil {
		t.Fatal(err)
	}
	// The save's first look: switched off, so no repository is needed.
	chk, err := h.e.check(t.Context(), onRepos("W"))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.e.SetEnabled(t.Context(), s.Workflow.ID, true); err != nil {
		t.Fatal(err)
	}
	err = h.e.tx(t.Context(), "save", func(tx *sql.Tx) error {
		_, err := h.e.saveTx(t.Context(), tx, SaveRequest{ID: s.Workflow.ID, Definition: onRepos("W")}, chk)
		return err
	})
	if !hasProblem(err, "Choose at least one repository") {
		t.Fatalf("save after the enable: %v", err)
	}
	if got, _ := h.e.Workflow(t.Context(), s.Workflow.ID); got.Version != 1 || !got.Enabled {
		t.Errorf("version %d, enabled %v; want version 1 enabled", got.Version, got.Enabled)
	}
}

// Past a truncated discovery a repository is asked about directly, and
// added only when the account can read it.
func TestSaveAsksBeyondATruncatedDiscovery(t *testing.T) {
	h := newHarness(t)
	h.forge.AddRepo(forge.Repo{Owner: "oak", Name: "aaa"})
	h.forge.AddRepo(repoDocs)
	h.forge.MaxDiscovered = 1
	add := &recordingAdder{h: h}
	if _, err := h.e.Save(t.Context(), SaveRequest{Definition: onRepos("Docs", repoRefDocs), Repositories: add}); err != nil {
		t.Fatalf("save: %v", err)
	}
	if !slices.Equal(add.added, []forge.Repo{repoDocs}) {
		t.Errorf("added %v, want [oak/docs]", add.added)
	}
	_, err := h.e.Save(t.Context(), SaveRequest{Definition: onRepos("Nope", "fake:oak/nope"), Repositories: add})
	if !hasProblem(err, "cannot read the repository oak/nope") {
		t.Errorf("save of an unreadable repository: %v", err)
	}
	if len(add.added) != 1 {
		t.Errorf("added %v", add.added)
	}
}
