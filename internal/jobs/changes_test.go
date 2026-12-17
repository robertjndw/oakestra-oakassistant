package jobs

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// editHarness runs editing jobs: every job asks for prep's tool set under
// the id of a feature with a runner kit (buildSpec needs one). keep makes
// the owner a ChangeKeeper, which reads the change set after the job.
func editHarness(t *testing.T, prep Prepared, keep bool) *harness {
	t.Helper()
	return newHarness(t, nil, withOwner(func(o *testOwner) { o.prep, o.keep = &prep, keep }))
}

// enqueuePhase queues an issue job of the edit owner in phase, as asked
// by author.
func (h *harness) enqueuePhase(n int, phase, author string) Job {
	h.t.Helper()
	j, created, err := h.queue(testJob{Repo: h.repo, Feature: featurekit.IssueTriageID, Subject: forge.IssueSubject(n),
		Key: "k-" + phase, Phase: phase, Author: author, Manual: true})
	if err != nil || !created {
		h.t.Fatalf("enqueue: created=%v err=%v", created, err)
	}
	return j
}

func (h *harness) storedChanges(id string) *jobapi.ChangeSet {
	h.t.Helper()
	cs, err := jobChanges(h.t.Context(), h.db, id)
	if err != nil {
		h.t.Fatal(err)
	}
	return cs
}

// secretContent marks file content that must never reach the log.
const secretContent = "package main // content-marker-7f3a"

func changeSet(files ...jobapi.FileChange) jobapi.ChangeSet {
	return jobapi.ChangeSet{BaseSHA: "abc123", Files: files}
}

func TestChangesRoute(t *testing.T) {
	h := editHarness(t, Prepared{ToolSet: jobapi.ToolSetEdit}, true)
	j, session := h.launch(h.enqueuePhase(7, featurekit.PhaseImplement, "carol").ID)
	path := jobapi.PathPrefix + j.ID + jobapi.RouteChanges
	c := h.client(j.ID, session)

	first := changeSet(jobapi.FileChange{Path: "main.go", Mode: jobapi.ModeFile, Content: []byte(secretContent)})
	if err := c.PostChanges(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	second := changeSet(
		jobapi.FileChange{Path: "cmd/run.sh", Mode: jobapi.ModeExecutable, Content: []byte("#!/bin/sh\n")},
		jobapi.FileChange{Path: "old.go", Deleted: true})
	if err := c.PostChanges(t.Context(), second); err != nil {
		t.Fatal(err)
	}
	if got := h.storedChanges(j.ID); got == nil || len(got.Files) != 2 || got.Files[0].Path != "cmd/run.sh" || !got.Files[1].Deleted {
		t.Fatalf("stored = %+v, want the second upload alone", got)
	}

	big := `{"base_sha":"abc","files":[{"path":"a","mode":"100644","content":"` +
		strings.Repeat("A", jobapi.MaxChangesBytes) + `"}]}`
	tests := []struct {
		name  string
		token string
		body  string
		want  int
	}{
		{"no token", "", `{"base_sha":"abc","files":[]}`, http.StatusUnauthorized},
		{"wrong token", "oasjob_wrong", `{"base_sha":"abc","files":[]}`, http.StatusUnauthorized},
		{"not JSON", session, `{"base_sha":`, http.StatusBadRequest},
		{"too large", session, big, http.StatusRequestEntityTooLarge},
		{"no base", session, `{"files":[]}`, http.StatusUnprocessableEntity},
		{"path into .git", session, `{"base_sha":"abc","files":[{"path":".git/config","mode":"100644"}]}`, http.StatusUnprocessableEntity},
		{"path escapes", session, `{"base_sha":"abc","files":[{"path":"../x","mode":"100644"}]}`, http.StatusUnprocessableEntity},
		{"path twice", session, `{"base_sha":"abc","files":[{"path":"a","mode":"100644"},{"path":"a","deleted":true}]}`, http.StatusUnprocessableEntity},
		{"unknown mode", session, `{"base_sha":"abc","files":[{"path":"a","mode":"120000"}]}`, http.StatusUnprocessableEntity},
		{"deleted with content", session, `{"base_sha":"abc","files":[{"path":"a","deleted":true,"content":"eA=="}]}`, http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if status, resp := h.call(http.MethodPost, path, tt.token, tt.body); status != tt.want {
				t.Fatalf("status = %d, want %d: %s", status, tt.want, resp)
			}
		})
	}
	if got := h.storedChanges(j.ID); got == nil || len(got.Files) != 2 {
		t.Fatalf("a refused upload changed the stored one: %+v", got)
	}

	// Only while running: a job the tick has not moved to running yet
	// (or one moved on) takes no upload, whatever the token says.
	if _, err := h.db.ExecContext(t.Context(), `UPDATE jobs SET state = 'launching' WHERE id = ?`, j.ID); err != nil {
		t.Fatal(err)
	}
	if status, _ := h.call(http.MethodPost, path, session, `{"base_sha":"abc","files":[]}`); status != http.StatusConflict {
		t.Errorf("upload while launching: %d, want 409", status)
	}
	if _, err := h.db.ExecContext(t.Context(), `UPDATE jobs SET state = 'running' WHERE id = ?`, j.ID); err != nil {
		t.Fatal(err)
	}

	report := completed(`{}`)
	report.Transcript.ChangedFiles = 2
	if err := c.PostResult(t.Context(), report); err != nil {
		t.Fatal(err)
	}
	if status, _ := h.call(http.MethodPost, path, session, `{"base_sha":"abc","files":[]}`); status != http.StatusUnauthorized {
		t.Errorf("upload after the result: %d, want 401", status)
	}
	h.tick()
	done := h.wantState(j.ID, StateDone)

	// The owner keeps changes, so it reads the upload after the end.
	got, err := h.m.Changes(t.Context(), j.ID)
	if err != nil || got == nil || got.BaseSHA != "abc123" || len(got.Files) != 2 ||
		string(got.Files[0].Content) != "#!/bin/sh\n" || got.Files[0].Mode != jobapi.ModeExecutable {
		t.Errorf("changes after the end = %+v, %v", got, err)
	}
	var tr jobapi.Transcript
	if err := json.Unmarshal(done.Transcript, &tr); err != nil || tr.ChangedFiles != 2 {
		t.Errorf("runner report = %+v, %v", tr, err)
	}
	if done.Phase != featurekit.PhaseImplement {
		t.Errorf("phase on the row = %q", done.Phase)
	}
	if err := h.m.ReleaseChanges(t.Context(), j.ID); err != nil {
		t.Fatal(err)
	}
	if got := h.storedChanges(j.ID); got != nil {
		t.Errorf("changes outlived the release: %+v", got)
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(secretContent))
	if logs := h.logText(); strings.Contains(logs, "content-marker-7f3a") || strings.Contains(logs, encoded) {
		t.Error("file content reached the log")
	}
}

func TestChangesWithoutUploadAreNil(t *testing.T) {
	h := editHarness(t, Prepared{ToolSet: jobapi.ToolSetEdit}, true)
	j, session := h.launch(h.enqueuePhase(3, featurekit.PhasePlan, "").ID)
	if err := h.client(j.ID, session).PostResult(t.Context(), completed(`{}`)); err != nil {
		t.Fatal(err)
	}
	h.tick()
	h.wantState(j.ID, StateDone)
	if cs, err := h.m.Changes(t.Context(), j.ID); err != nil || cs != nil {
		t.Errorf("changes = %+v, %v from a job that uploaded none", cs, err)
	}
}

// TestChangesBelongToOneAttempt covers both ends of a change set's life:
// a new attempt starts without the last one's files, and a job that ends
// takes them with it.
func TestChangesBelongToOneAttempt(t *testing.T) {
	upload := func(h *harness, j Job, session string) {
		h.t.Helper()
		cs := changeSet(jobapi.FileChange{Path: "a.go", Mode: jobapi.ModeFile, Content: []byte("x")})
		if err := h.client(j.ID, session).PostChanges(h.t.Context(), cs); err != nil {
			h.t.Fatal(err)
		}
		if h.storedChanges(j.ID) == nil {
			h.t.Fatal("upload not stored")
		}
	}

	t.Run("automatic retry", func(t *testing.T) {
		h := editHarness(t, Prepared{ToolSet: jobapi.ToolSetEdit}, false)
		j, session := h.launch(h.enqueuePhase(1, featurekit.PhaseImplement, "").ID)
		upload(h, j, session)
		if err := h.oakF.ExitInstance(j.ServiceID, 2); err != nil {
			t.Fatal(err)
		}
		h.tick()
		h.wantState(j.ID, StateQueued)
		h.clock.Advance(time.Hour)
		h.tick() // claim: the next attempt launches
		if got := h.wantState(j.ID, StateLaunching); got.Attempt != 2 {
			t.Fatalf("attempt = %d", got.Attempt)
		}
		if h.storedChanges(j.ID) != nil {
			t.Error("the new attempt still has the last attempt's changes")
		}
	})

	t.Run("manual retry", func(t *testing.T) {
		h := editHarness(t, Prepared{ToolSet: jobapi.ToolSetEdit}, false)
		j, session := h.launch(h.enqueuePhase(1, featurekit.PhaseImplement, "").ID)
		upload(h, j, session)
		// Planted as if the delete at the end had been lost, so the launch
		// is what must remove it.
		if _, err := h.m.Cancel(t.Context(), j.ID, "stop"); err != nil {
			t.Fatal(err)
		}
		if _, err := h.db.ExecContext(t.Context(), `INSERT INTO job_changes (job_id, base_sha, files, bytes, created_at)
			VALUES (?, 'abc', '[]', 2, 0)`, j.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := h.m.Retry(t.Context(), j.ID); err != nil {
			t.Fatal(err)
		}
		h.tick()
		h.wantState(j.ID, StateLaunching)
		if h.storedChanges(j.ID) != nil {
			t.Error("the manual retry launched with old changes")
		}
	})

	ends := []struct {
		name string
		end  func(h *harness, j Job)
	}{
		{"cancel", func(h *harness, j Job) {
			if _, err := h.m.Cancel(h.t.Context(), j.ID, "stop"); err != nil {
				h.t.Fatal(err)
			}
		}},
		{"timeout", func(h *harness, j Job) {
			h.clock.Advance(3 * time.Hour)
			h.tick()
		}},
		{"start token reused", func(h *harness, j Job) {
			h.m.startTokenReused(h.t.Context(), j)
		}},
	}
	for _, tt := range ends {
		t.Run(tt.name, func(t *testing.T) {
			h := editHarness(t, Prepared{ToolSet: jobapi.ToolSetEdit}, false)
			j, session := h.launch(h.enqueuePhase(1, featurekit.PhaseImplement, "").ID)
			upload(h, j, session)
			tt.end(h, j)
			if got := h.job(j.ID); !got.State.Terminal() {
				t.Fatalf("state = %s", got.State)
			}
			if h.storedChanges(j.ID) != nil {
				t.Error("changes outlived the job")
			}
		})
	}
}

// TestPhaseRoundTrip follows Trigger.Phase and Trigger.Author from the
// queue through the row, the limits and the spec.
func TestPhaseRoundTrip(t *testing.T) {
	h := editHarness(t, Prepared{ToolSet: jobapi.ToolSetEdit, MaxChangedFiles: 7}, false)
	q := h.enqueuePhase(4, featurekit.PhaseFeedback, "carol")
	if q.Phase != featurekit.PhaseFeedback || q.Author != "carol" {
		t.Fatalf("queued phase %q author %q", q.Phase, q.Author)
	}
	j, tok := h.start(q.ID)
	spec, err := h.client(j.ID, tok).Spec(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if spec.Phase != featurekit.PhaseFeedback || spec.ToolSet != jobapi.ToolSetEdit || spec.Limits.MaxChangedFiles != 7 {
		t.Errorf("spec phase %q tools %q limits %+v", spec.Phase, spec.ToolSet, spec.Limits)
	}
	want, _ := featurekit.StepsFor(featurekit.IssueTriageID, featurekit.PhaseFeedback)
	if j.Limits.MaxSteps != want {
		t.Errorf("steps = %d, want %d", j.Limits.MaxSteps, want)
	}
	listed, err := h.m.List(t.Context(), Filter{RepositoryID: h.repo.ID})
	if err != nil || len(listed) != 1 || listed[0].Phase != featurekit.PhaseFeedback {
		t.Errorf("list = %+v, %v", listed, err)
	}
}

func TestJobLimitsPhase(t *testing.T) {
	for _, phase := range []string{"", featurekit.PhasePlan, featurekit.PhaseImplement, featurekit.PhaseFeedback} {
		want, ok := featurekit.StepsFor(featurekit.FixIssueID, phase)
		if !ok {
			want = fallbackMaxSteps
		}
		if got := jobLimits(featurekit.FixIssueID, phase, limitSettings{}, 0, false).MaxSteps; got != want {
			t.Errorf("phase %q: steps %d, want %d", phase, got, want)
		}
		// job_max_steps is per feature and wins over every phase default.
		s := limitSettings{maxSteps: map[string]int{featurekit.FixIssueID: 9}}
		if got := jobLimits(featurekit.FixIssueID, phase, s, 0, false).MaxSteps; got != 9 {
			t.Errorf("phase %q with the setting: steps %d, want 9", phase, got)
		}
	}
}

func TestGrantToolSet(t *testing.T) {
	// An issue's job checks out the default branch head, a pull request's
	// its head, which is the repository's own unless it comes from a fork.
	issue, pull, fork := CheckoutDefaultHead, CheckoutOwnHead, CheckoutForkHead
	tests := []struct {
		name      string
		asked     string
		reproduce bool
		ref       CheckoutRef
		want      string
	}{
		{"nothing asked", "", true, issue, jobapi.ToolSetReadOnly},
		{"read only", jobapi.ToolSetReadOnly, true, issue, jobapi.ToolSetReadOnly},
		{"unknown name", "root_shell", true, issue, jobapi.ToolSetReadOnly},
		{"run on an issue", jobapi.ToolSetRun, true, issue, jobapi.ToolSetRun},
		{"run without reproduction", jobapi.ToolSetRun, false, issue, jobapi.ToolSetReadOnly},
		{"run on a pull request", jobapi.ToolSetRun, true, pull, jobapi.ToolSetReadOnly},
		{"edit on an issue", jobapi.ToolSetEdit, false, issue, jobapi.ToolSetEdit},
		{"edit on a fork", jobapi.ToolSetEdit, true, fork, jobapi.ToolSetEdit},
		{"edit and run on an issue", jobapi.ToolSetEditRun, true, issue, jobapi.ToolSetEditRun},
		{"edit and run on an own pull request", jobapi.ToolSetEditRun, true, pull, jobapi.ToolSetEditRun},
		{"edit and run on a fork", jobapi.ToolSetEditRun, true, fork, jobapi.ToolSetEdit},
		{"edit and run without reproduction", jobapi.ToolSetEditRun, false, issue, jobapi.ToolSetEdit},
		{"edit and run on an unknown subject", jobapi.ToolSetEditRun, true, CheckoutUnknown, jobapi.ToolSetEdit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := grantToolSet(tt.asked, tt.reproduce, tt.ref); got != tt.want {
				t.Errorf("grantToolSet = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestEditRunSpec checks that edit_run carries reproduction and the run
// limits exactly like read_only_run, and that edit alone carries neither.
func TestEditRunSpec(t *testing.T) {
	tests := []struct {
		name      string
		asked     string
		fork      bool
		wantTools string
	}{
		{"edit and run", jobapi.ToolSetEditRun, false, jobapi.ToolSetEditRun},
		{"edit and run on a fork", jobapi.ToolSetEditRun, true, jobapi.ToolSetEdit},
		{"edit", jobapi.ToolSetEdit, false, jobapi.ToolSetEdit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := editHarness(t, Prepared{ToolSet: tt.asked,
				Subject: jobapi.Subject{Kind: jobapi.SubjectPull, Fork: tt.fork}}, false)
			setSetting(t, h.db, store.SettingJobTimeout, "40m")
			on, setup, test := true, "make deps", "make test"
			if _, err := h.repos.UpdateRepository(t.Context(), h.repo.ID, forge.RepositoryPatch{Reproduce: &on,
				SetupCommand: &setup, TestCommand: &test}); err != nil {
				t.Fatal(err)
			}
			j, tok := h.start(h.enqueuePhase(2, featurekit.PhaseFeedback, "").ID)
			spec, err := h.client(j.ID, tok).Spec(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if spec.ToolSet != tt.wantTools {
				t.Fatalf("tool set = %q, want %q", spec.ToolSet, tt.wantTools)
			}
			if tt.wantTools != jobapi.ToolSetEditRun {
				if spec.Reproduction != nil || spec.Limits.RunBudgetSeconds != 0 || spec.Limits.RunMemoryMB != 0 {
					t.Errorf("edit spec carries reproduction: %+v %+v", spec.Reproduction, spec.Limits)
				}
				return
			}
			if spec.Reproduction == nil || spec.Reproduction.SetupCommand != setup || spec.Reproduction.TestCommand != test ||
				spec.Limits.RunBudgetSeconds != 1200 || spec.Limits.RunTimeoutSeconds != 600 ||
				spec.Limits.RunMemoryMB != runMemoryMB(store.DefaultJobMemoryMB) {
				t.Errorf("reproduction %+v limits %+v", spec.Reproduction, spec.Limits)
			}
		})
	}
}

func TestBareSpec(t *testing.T) {
	h := editHarness(t, Prepared{ToolSet: jobapi.ToolSetEdit, Workspace: jobapi.WorkspaceNone}, false)
	j, tok := h.start(h.enqueuePhase(3, featurekit.PhaseImplement, "").ID)
	spec, err := h.client(j.ID, tok).Spec(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if spec.Workspace != jobapi.WorkspaceNone || spec.Repo.CloneToken != "" || spec.Repo.CloneURL != "" ||
		spec.ToolSet != jobapi.ToolSetReadOnly || spec.Limits.MaxChangedFiles != 0 || spec.Reproduction != nil {
		t.Fatalf("spec = %+v", spec)
	}
	got, err := h.m.Get(t.Context(), j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CheckoutRepositoryID != "" {
		t.Errorf("checkout repository = %q", got.CheckoutRepositoryID)
	}
}

// TestBareSpecOldRunner fails a job without a workspace whose runner does
// not say it can run one: an older image would clone and offer tools.
func TestBareSpecOldRunner(t *testing.T) {
	h := editHarness(t, Prepared{Workspace: jobapi.WorkspaceNone}, false)
	j, tok := h.start(h.enqueuePhase(4, featurekit.PhaseImplement, "").ID)
	req, err := http.NewRequest(http.MethodGet, h.pub.URL+jobapi.PathPrefix+j.ID+jobapi.RouteSpec, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatal("an old runner got the spec")
	}
	got, err := h.m.Get(t.Context(), j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateFailed || !strings.Contains(got.Error, "runner image is older") {
		t.Fatalf("job = %s %q", got.State, got.Error)
	}
}

// TestCustomPromptOldRunner fails a job whose step's prompt was changed when
// its runner does not say it can build the prompt from it: an older image
// would refuse the inputs or run the built-in task instead. The sentence
// names that reason, not the workspace.
func TestCustomPromptOldRunner(t *testing.T) {
	h := editHarness(t, Prepared{Needs: []string{jobapi.CapabilityCustomPrompt}}, false)
	j, tok := h.start(h.enqueuePhase(5, featurekit.PhaseImplement, "").ID)
	req, err := http.NewRequest(http.MethodGet, h.pub.URL+jobapi.PathPrefix+j.ID+jobapi.RouteSpec, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set(jobapi.HeaderCapabilities, jobapi.CapabilityWorkspaceNone)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatal("an old runner got the spec")
	}
	got, err := h.m.Get(t.Context(), j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateFailed || !strings.Contains(got.Error, "runner image is older") ||
		!strings.Contains(got.Error, "a step whose prompt was changed") {
		t.Fatalf("job = %s %q", got.State, got.Error)
	}

	h = editHarness(t, Prepared{Needs: []string{jobapi.CapabilityCustomPrompt}}, false)
	j, tok = h.start(h.enqueuePhase(6, featurekit.PhaseImplement, "").ID)
	if _, err := h.client(j.ID, tok).Spec(t.Context()); err != nil {
		t.Fatalf("a current runner was refused: %v", err)
	}
}
