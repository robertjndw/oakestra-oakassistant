package jobs

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// engineName is the second owner's name in these tests.
const engineName = "engine"

// engineSchema is the result schema of the engine's jobs, unlike any
// feature's.
const engineSchema = `{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"],"additionalProperties":false}`

type endNotice struct {
	id string
	to State
}

// engineOwner stands in for the workflow engine: it does not publish, it
// keeps change sets past the job's end, and it records what it was told.
type engineOwner struct {
	prep Prepared
	keep bool

	mu       sync.Mutex
	prepared []string
	ended    []endNotice
}

func (o *engineOwner) Prepare(_ context.Context, j Job) (Prepared, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.prepared = append(o.prepared, j.ID)
	p := o.prep
	if p.Subject.Kind == "" {
		p.Subject = jobapi.Subject{Kind: jobapi.SubjectIssue, Number: j.Number}
	}
	return p, nil
}

func (o *engineOwner) ResultSchema(Job) (json.RawMessage, error) {
	return json.RawMessage(engineSchema), nil
}

func (o *engineOwner) JobEnded(_ context.Context, id string, to State) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ended = append(o.ended, endNotice{id: id, to: to})
}

func (o *engineOwner) KeepsChanges() bool { return o.keep }

func (o *engineOwner) notices() []endNotice {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]endNotice(nil), o.ended...)
}

func (o *engineOwner) preparedIDs() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.prepared...)
}

// enqueueEngine queues a job of the engine under its own key, on an issue
// and with a kit the runner knows.
func (h *harness) enqueueEngine(key string) Job {
	h.t.Helper()
	j, created, err := h.m.Enqueue(h.t.Context(), Enqueue{Owner: engineName, Key: key, RepositoryID: h.repo.ID,
		Feature: featurekit.IssueTriageID, Subject: forge.IssueSubject(1), Title: "Step"})
	if err != nil || !created {
		h.t.Fatalf("enqueue: created=%v err=%v", created, err)
	}
	return j
}

func TestEnqueueKeyIsTheOwnersIdempotency(t *testing.T) {
	h := newHarness(t, nil)
	h.m.AddOwner(engineName, &engineOwner{})
	first := h.enqueueEngine("run1/step1")
	if first.Owner != engineName || first.DedupeKey != "run1/step1" || first.State != StateQueued {
		t.Fatalf("queued = %+v", first)
	}
	e := Enqueue{Owner: engineName, Key: "run1/step1", RepositoryID: h.repo.ID, Feature: featurekit.IssueTriageID,
		Subject: forge.IssueSubject(1)}
	again, created, err := h.m.Enqueue(t.Context(), e)
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("same key: created=%v id=%s err=%v, want %s", created, again.ID, err, first.ID)
	}
	if _, err := h.m.Cancel(t.Context(), first.ID, "stop"); err != nil {
		t.Fatal(err)
	}
	if j, created, _ := h.m.Enqueue(t.Context(), e); created || j.State != StateCancelled {
		t.Errorf("same key on a cancelled job without Requeue: created=%v state=%s", created, j.State)
	}
	e.Requeue = true
	if j, created, _ := h.m.Enqueue(t.Context(), e); !created || j.ID != first.ID || j.State != StateQueued {
		t.Errorf("Requeue of a cancelled job: created=%v id=%s state=%s", created, j.ID, j.State)
	}
	if _, _, err := h.m.Enqueue(t.Context(), Enqueue{Key: "k", RepositoryID: h.repo.ID}); err == nil {
		t.Error("a job without an owner was queued")
	}
}

// TestOwnersCoexist runs a job of each of two owners through the same
// ticks: each gets its own Prepare and schema, each result is checked
// against its own owner's schema, and each owner hears only of its own
// jobs.
func TestOwnersCoexist(t *testing.T) {
	h := newHarness(t, nil)
	eng := &engineOwner{}
	h.m.AddOwner(engineName, eng)
	pr := h.addPull(forge.PullRequest{HeadSHA: "abc123"})
	other := h.enqueue(pr, false)
	job := h.enqueueEngine("run1/step1")

	h.tick() // claim both
	h.tick() // create, deploy, RUNNING
	other, job = h.wantState(other.ID, StateRunning), h.wantState(job.ID, StateRunning)
	lc, ec := h.client(other.ID, h.token(other)), h.client(job.ID, h.token(job))
	lspec, err := lc.Spec(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	espec, err := ec.Spec(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if string(espec.ResultSchema) != engineSchema || string(lspec.ResultSchema) == engineSchema {
		t.Errorf("schemas: engine %s, other %s", espec.ResultSchema, lspec.ResultSchema)
	}
	if got := eng.preparedIDs(); len(got) != 1 || got[0] != job.ID {
		t.Errorf("the engine prepared %v, want only its own job", got)
	}
	// Each result is checked against its own owner's schema.
	if err := ec.PostResult(t.Context(), completed(validResult)); err == nil {
		t.Fatal("the engine's job took a result of the other owner's schema")
	}
	h.wantState(job.ID, StateFailed)
	if err := lc.PostResult(t.Context(), completed(validResult)); err != nil {
		t.Fatal(err)
	}
	h.tick()
	h.wantState(other.ID, StateDone)

	if got := eng.notices(); len(got) != 1 || got[0] != (endNotice{job.ID, StateFailed}) {
		t.Errorf("engine notices = %+v, want only its own job's end", got)
	}
	if got := h.owner.notices(); len(got) != 1 || got[0] != (endNotice{other.ID, StateDone}) {
		t.Errorf("other owner's notices = %+v, want only its own job's end", got)
	}

	// A second engine job goes straight to done as well.
	next := h.enqueueEngine("run1/step2")
	next, tok := h.launch(next.ID)
	if err := h.client(next.ID, tok).PostResult(t.Context(), completed(`{"answer":"yes"}`)); err != nil {
		t.Fatal(err)
	}
	h.tick()
	got := h.wantState(next.ID, StateDone)
	if !got.ServiceDeleted || h.serviceExists(got.ServiceID) || string(got.Result) != `{"answer":"yes"}` || len(got.Preview) != 0 {
		t.Errorf("engine job after its result: %+v", got)
	}
	if n := eng.notices(); len(n) != 2 || n[1] != (endNotice{next.ID, StateDone}) {
		t.Errorf("engine notices = %+v", n)
	}
}

// TestOwnerSurvivesRestart: the owner is on the row, so a new Manager
// hands each job back to the owner registered under that name, and rows
// from before owners existed carry the column's default owner.
func TestOwnerSurvivesRestart(t *testing.T) {
	h := newHarness(t, nil)
	h.m.AddOwner(engineName, &engineOwner{})
	job := h.enqueueEngine("run1/step1")
	now := store.Millis(h.clock.Now())
	if _, err := h.db.ExecContext(t.Context(), `INSERT INTO jobs (id, repository_id, feature, dedupe_key, number, subject_kind,
		state, mode, state_since, created_at, updated_at) VALUES ('j_old', ?, 'pr_review', 'old', 1, 'pull', 'done', 'apply', ?, ?, ?)`,
		h.repo.ID, now, now, now); err != nil {
		t.Fatal(err)
	}
	// 'features' is the column's default (migration 00015), fixed in the
	// schema whatever the code calls it.
	if old := h.job("j_old"); old.Owner != "features" {
		t.Errorf("a row from before owners belongs to %q", old.Owner)
	}

	after := &engineOwner{}
	h.restart(map[string]Owner{engineName: after})
	job, tok := h.launch(job.ID)
	if got := after.preparedIDs(); len(got) != 1 || got[0] != job.ID {
		t.Fatalf("after the restart the engine prepared %v", got)
	}
	if err := h.client(job.ID, tok).PostResult(t.Context(), completed(`{"answer":"yes"}`)); err != nil {
		t.Fatal(err)
	}
	h.tick()
	h.wantState(job.ID, StateDone)

	// A server without the owner fails its job with a plain sentence
	// instead of guessing what the result means.
	orphan := h.enqueueEngine("run1/step2")
	orphan, tok = h.launch(orphan.ID)
	h.restart(nil)
	if err := h.client(orphan.ID, tok).PostResult(t.Context(), completed(`{"answer":"yes"}`)); err == nil {
		t.Fatal("a job without an owner took a result")
	}
	if _, err := h.db.ExecContext(t.Context(), `UPDATE jobs SET outcome = 'completed', result = '{"answer":"yes"}' WHERE id = ?`,
		orphan.ID); err != nil {
		t.Fatal(err)
	}
	h.tick()
	if got := h.wantState(orphan.ID, StateFailed); got.Error != `The job's owner "engine" is not available on this server.` {
		t.Errorf("error = %q", got.Error)
	}
}

// TestChangesKeptUntilReleased: an owner that keeps change sets reads its
// job's files after the job is done, until it releases them; another
// attempt still starts without the last one's files.
func TestChangesKeptUntilReleased(t *testing.T) {
	h := newHarness(t, nil)
	eng := &engineOwner{keep: true, prep: Prepared{ToolSet: jobapi.ToolSetEdit}}
	h.m.AddOwner(engineName, eng)
	j, session := h.launch(h.enqueueEngine("run1/code").ID)
	c := h.client(j.ID, session)
	if err := c.PostChanges(t.Context(), changeSet(jobapi.FileChange{Path: "a.go", Mode: jobapi.ModeFile, Content: []byte("x")})); err != nil {
		t.Fatal(err)
	}
	if err := c.PostResult(t.Context(), completed(`{"answer":"done"}`)); err != nil {
		t.Fatal(err)
	}
	h.tick()
	h.wantState(j.ID, StateDone)
	cs, err := h.m.Changes(t.Context(), j.ID)
	if err != nil || cs == nil || len(cs.Files) != 1 || cs.Files[0].Path != "a.go" {
		t.Fatalf("changes after done = %+v, %v", cs, err)
	}
	// They survive a restart too: they are rows, not memory.
	h.restart(map[string]Owner{engineName: eng})
	if cs, err := h.m.Changes(t.Context(), j.ID); err != nil || cs == nil {
		t.Fatalf("changes after a restart = %+v, %v", cs, err)
	}
	if err := h.m.ReleaseChanges(t.Context(), j.ID); err != nil {
		t.Fatal(err)
	}
	if cs, err := h.m.Changes(t.Context(), j.ID); err != nil || cs != nil {
		t.Errorf("changes after the release = %+v, %v", cs, err)
	}
	if err := h.m.ReleaseChanges(t.Context(), j.ID); err != nil {
		t.Errorf("a second release: %v", err)
	}

	t.Run("cancelled job keeps them", func(t *testing.T) {
		j, session := h.launch(h.enqueueEngine("run2/code").ID)
		if err := h.client(j.ID, session).PostChanges(t.Context(), changeSet(jobapi.FileChange{Path: "b.go", Deleted: true})); err != nil {
			t.Fatal(err)
		}
		if _, err := h.m.Cancel(t.Context(), j.ID, "stop"); err != nil {
			t.Fatal(err)
		}
		if cs, _ := h.m.Changes(t.Context(), j.ID); cs == nil {
			t.Error("a keeper's cancelled job lost its changes")
		}
		// A requeue launches a new attempt, which never starts with them.
		if _, created, err := h.m.Enqueue(t.Context(), Enqueue{Owner: engineName, Key: "run2/code", RepositoryID: h.repo.ID,
			Feature: featurekit.IssueTriageID, Subject: forge.IssueSubject(1), Requeue: true}); err != nil || !created {
			t.Fatalf("requeue: created=%v err=%v", created, err)
		}
		h.tick()
		h.wantState(j.ID, StateLaunching)
		if cs, _ := h.m.Changes(t.Context(), j.ID); cs != nil {
			t.Error("the new attempt launched with the last one's changes")
		}
	})

	t.Run("automatic retry drops them", func(t *testing.T) {
		j, session := h.launch(h.enqueueEngine("run3/code").ID)
		if err := h.client(j.ID, session).PostChanges(t.Context(), changeSet(jobapi.FileChange{Path: "c.go", Deleted: true})); err != nil {
			t.Fatal(err)
		}
		if err := h.oakF.ExitInstance(j.ServiceID, 2); err != nil {
			t.Fatal(err)
		}
		h.tick()
		h.wantState(j.ID, StateQueued)
		h.clock.Advance(time.Hour)
		h.tick()
		h.wantState(j.ID, StateLaunching)
		if cs, _ := h.m.Changes(t.Context(), j.ID); cs != nil {
			t.Error("the retry launched with the last attempt's changes")
		}
	})
}

// TestResultAcceptedThenCrash: the server dies after it accepted a result
// and before the owner heard anything. The row has it all: the next
// Manager finishes the job and tells the owner registered then, and an
// owner that missed even that finds the job done, with its result and its
// changes, by reading it.
func TestResultAcceptedThenCrash(t *testing.T) {
	h := newHarness(t, nil)
	h.m.AddOwner(engineName, &engineOwner{keep: true, prep: Prepared{ToolSet: jobapi.ToolSetEdit}})
	j, session := h.launch(h.enqueueEngine("run1/code").ID)
	c := h.client(j.ID, session)
	if err := c.PostChanges(t.Context(), changeSet(jobapi.FileChange{Path: "a.go", Mode: jobapi.ModeFile, Content: []byte("x")})); err != nil {
		t.Fatal(err)
	}
	if err := c.PostResult(t.Context(), completed(`{"answer":"done"}`)); err != nil {
		t.Fatal(err)
	}

	// Crash: no tick saw the result.
	after := &engineOwner{keep: true}
	h.restart(map[string]Owner{engineName: after})
	h.tick()
	if n := after.notices(); len(n) != 1 || n[0] != (endNotice{j.ID, StateDone}) {
		t.Fatalf("notices after the restart = %+v", n)
	}

	// Crash again, this time right after the move to done: the owner that
	// comes up next was never told and reads the row instead.
	h.restart(map[string]Owner{engineName: &engineOwner{keep: true}})
	h.tick()
	got := h.job(j.ID)
	if got.State != StateDone || string(got.Result) != `{"answer":"done"}` || got.Owner != engineName {
		t.Fatalf("job read after the restart = %s %s %q", got.State, got.Result, got.Owner)
	}
	if cs, err := h.m.Changes(t.Context(), j.ID); err != nil || cs == nil || len(cs.Files) != 1 {
		t.Errorf("changes read after the restart = %+v, %v", cs, err)
	}
}

// TestRunToolJudgesTheCheckedOutRepository: the run tool follows the
// repository that is checked out and its head, not the repository the job
// belongs to.
func TestRunToolJudgesTheCheckedOutRepository(t *testing.T) {
	repoB := forge.Repo{Owner: "oak", Name: "docs"}
	tests := []struct {
		name       string
		reproduceA bool
		reproduceB bool
		checkout   string // "a" or "b"
		ref        CheckoutRef
		asked      string
		want       string
	}{
		{"other repository with reproduction", false, true, "b", CheckoutDefaultHead, jobapi.ToolSetRun, jobapi.ToolSetRun},
		{"other repository without reproduction", true, false, "b", CheckoutDefaultHead, jobapi.ToolSetRun, jobapi.ToolSetReadOnly},
		{"other repository, own branch, edit and run", false, true, "b", CheckoutOwnHead, jobapi.ToolSetEditRun, jobapi.ToolSetEditRun},
		{"other repository, fork head", false, true, "b", CheckoutForkHead, jobapi.ToolSetEditRun, jobapi.ToolSetEdit},
		{"own repository without reproduction", false, true, "a", CheckoutDefaultHead, jobapi.ToolSetRun, jobapi.ToolSetReadOnly},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.forge.AddRepo(repoB)
			b, err := h.repos.CreateRepository(t.Context(), forge.Repository{ConnectionID: h.repo.ConnectionID, Repo: repoB, Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			setup := "make deps"
			for id, on := range map[string]bool{h.repo.ID: tt.reproduceA, b.ID: tt.reproduceB} {
				notes := "notes for " + id
				if _, err := h.repos.UpdateRepository(t.Context(), id, forge.RepositoryPatch{Reproduce: &on, SetupCommand: &setup, AgentNotes: &notes}); err != nil {
					t.Fatal(err)
				}
			}
			prep := Prepared{ToolSet: tt.asked, Checkout: tt.ref}
			if tt.checkout == "b" {
				prep.Repository = b.ID
			}
			h.m.AddOwner(engineName, &engineOwner{prep: prep})
			j, tok := h.start(h.enqueueEngine("k").ID)
			spec, err := h.client(j.ID, tok).Spec(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			full, id := repoA.FullName(), h.repo.ID
			if tt.checkout == "b" {
				full, id = repoB.FullName(), b.ID
			}
			// The admins' notes are about the code the agent works on.
			if want := "notes for " + id; spec.AgentNotes != want {
				t.Errorf("agent notes = %q, want %q", spec.AgentNotes, want)
			}
			if spec.Repo.FullName != full || !strings.Contains(spec.Repo.CloneURL, full) {
				t.Errorf("checked out %s from %s, want %s", spec.Repo.FullName, spec.Repo.CloneURL, full)
			}
			if spec.ToolSet != tt.want {
				t.Errorf("tool set = %q, want %q", spec.ToolSet, tt.want)
			}
			if (spec.Reproduction != nil) != (tt.want == jobapi.ToolSetRun || tt.want == jobapi.ToolSetEditRun) {
				t.Errorf("reproduction = %+v", spec.Reproduction)
			}
			// The server records the repository the clone token was minted
			// for before the spec leaves it: a change set is committed there
			// or nowhere, whatever the runner claims.
			if got := h.job(j.ID).CheckoutRepositoryID; got != id {
				t.Errorf("recorded checkout repository %q, want %q", got, id)
			}
		})
	}
}
