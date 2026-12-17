package jobs

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

func TestRetryReusesRowAndBumpsAttempt(t *testing.T) {
	h := newHarness(t, nil)
	pr := h.addPull(forge.PullRequest{})
	j := h.enqueue(pr, false)
	j, _ = h.launch(j.ID)
	if j.Attempt != 1 {
		t.Fatalf("attempt = %d", j.Attempt)
	}
	firstService := j.ServiceID
	if _, err := h.m.Retry(t.Context(), j.ID); !errors.Is(err, ErrState) {
		t.Errorf("retry of a running job: %v, want ErrState", err)
	}
	if _, err := h.m.Cancel(t.Context(), j.ID, "stop"); err != nil {
		t.Fatal(err)
	}
	h.tick() // deletes the service
	if h.serviceExists(firstService) {
		t.Error("service of the cancelled job still exists")
	}
	r, err := h.m.Retry(t.Context(), j.ID)
	if err != nil || r.ID != j.ID || r.State != StateQueued {
		t.Fatalf("retry: %+v %v", r.State, err)
	}
	j2, _ := h.launch(j.ID)
	if j2.Attempt != 2 || j2.ServiceName == j.ServiceName || j2.ServiceID == firstService {
		t.Errorf("second attempt: attempt=%d name=%s (first %s)", j2.Attempt, j2.ServiceName, j.ServiceName)
	}
	if _, err := h.m.Retry(t.Context(), "j_missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("retry of unknown job: %v", err)
	}
}

// TestHappyPathEndsAndCleansUp follows a job of an owner that does not
// publish from the queue to done: once its result is accepted the job is
// done and its service and token are gone.
func TestHappyPathEndsAndCleansUp(t *testing.T) {
	h := newHarness(t, nil)
	pr := h.addPull(forge.PullRequest{HeadSHA: "abc123"})
	j := h.enqueue(pr, false)

	h.tick()
	j = h.wantState(j.ID, StateLaunching)
	if j.Attempt != 1 || !strings.HasPrefix(j.ServiceName, ServicePrefix) || j.Model != "forced-model" || j.LLMEndpointID != "ep1" {
		t.Fatalf("claimed job: %+v", j)
	}
	h.tick()
	j = h.wantState(j.ID, StateRunning)
	tok := h.token(j)

	svc, ok := h.oakF.Service(j.ServiceID)
	if !ok {
		t.Fatal("no service")
	}
	if len(svc.SLA.Environment) != 3 {
		t.Errorf("service environment = %q, want only the three job variables", svc.SLA.Environment)
	}
	for _, kv := range svc.SLA.Environment {
		if strings.Contains(kv, secretKey) || strings.Contains(kv, "fake-read-token") {
			t.Errorf("secret in service environment: %q", kv)
		}
	}
	if j.TokenHash == "" || strings.Contains(j.TokenHash, tok) {
		t.Error("the token must be stored as a hash")
	}

	c := h.client(j.ID, tok)
	spec, err := c.Spec(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if spec.Model != "forced-model" || spec.Repo.HeadSHA != "abc123" || spec.Repo.CloneToken != "fake-read-token" ||
		spec.ToolSet != jobapi.ToolSetReadOnly || len(spec.ResultSchema) == 0 {
		t.Errorf("spec = %+v", spec)
	}
	if err := c.PostEvent(t.Context(), "cloned"); err != nil {
		t.Fatal(err)
	}
	if err := c.PostResult(t.Context(), completed(validResult)); err != nil {
		t.Fatal(err)
	}
	if j = h.job(j.ID); j.TokenHash != "" {
		t.Error("token hash kept after the result")
	}
	h.tick()
	j = h.wantState(j.ID, StateDone)
	if !j.ServiceDeleted || h.serviceExists(j.ServiceID) {
		t.Error("service not deleted after the result")
	}
	if string(j.Result) == "" || j.FinishedAt.IsZero() || len(j.Preview) != 0 {
		t.Errorf("done job: result %q finished %v preview %q", j.Result, j.FinishedAt, j.Preview)
	}
	if n := h.owner.notices(); len(n) != 1 || n[0] != (endNotice{j.ID, StateDone}) {
		t.Errorf("owner notices = %+v", n)
	}
	evs, _ := h.m.Events(t.Context(), j.ID)
	if len(evs) < 1 || evs[0].Message != "runner: cloned" {
		t.Errorf("events = %+v", evs)
	}
	if strings.Contains(h.logText(), tok) || strings.Contains(h.logText(), secretKey) {
		t.Error("a secret reached the log")
	}
}

func TestLaunchTimeoutRetriesThenFails(t *testing.T) {
	h := newHarness(t, nil, withStageDelay(time.Hour), withOptions(func(o *Options) { o.MaxAttempts = 2 }))
	j := h.enqueue(h.addPull(forge.PullRequest{}), false)
	var services []string
	for attempt := 1; attempt <= 2; attempt++ {
		h.tick() // claim
		h.tick() // create and deploy; the instance stays scheduled
		j = h.wantState(j.ID, StateLaunching)
		services = append(services, j.ServiceID)
		h.clock.Advance(11 * time.Minute)
		h.tick()
		h.clock.Advance(3 * time.Minute) // past the retry backoff
	}
	j = h.wantState(j.ID, StateFailed)
	if !strings.Contains(j.Error, "did not start the job container") {
		t.Errorf("error = %q", j.Error)
	}
	for _, id := range services {
		if h.serviceExists(id) {
			t.Errorf("service %s of a timed out attempt still exists", id)
		}
	}
}

func TestRunTimeoutFailsAndDeletesService(t *testing.T) {
	h := newHarness(t, nil)
	setSetting(t, h.db, store.SettingJobTimeout, "5m")
	j, tok := h.start(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	h.clock.Advance(6 * time.Minute)
	h.tick()
	j = h.wantState(j.ID, StateFailed)
	if !strings.Contains(j.Error, "job timeout") || h.serviceExists(j.ServiceID) {
		t.Errorf("error=%q service exists=%v", j.Error, h.serviceExists(j.ServiceID))
	}
	if _, err := h.client(j.ID, tok).Spec(t.Context()); err == nil {
		t.Error("the token still works after the timeout")
	}
}

func TestContainerExitWithoutResult(t *testing.T) {
	tests := []struct {
		name      string
		code      int
		attempts  int
		wantState State
	}{
		{"exit 0 without result retries", 0, 3, StateQueued},
		{"crash retries", 2, 3, StateQueued},
		{"last attempt fails", 2, 1, StateFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, nil, withOptions(func(o *Options) { o.MaxAttempts = tt.attempts }))
			j, _ := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
			if err := h.oakF.ExitInstance(j.ServiceID, tt.code); err != nil {
				t.Fatal(err)
			}
			h.tick()
			got := h.wantState(j.ID, tt.wantState)
			if !strings.Contains(got.Error, "without delivering a result") {
				t.Errorf("error = %q", got.Error)
			}
			if h.serviceExists(j.ServiceID) {
				t.Error("service of the ended attempt still exists")
			}
		})
	}
}

func TestCancelDeletesServiceAndKillsToken(t *testing.T) {
	h := newHarness(t, nil)
	j, tok := h.start(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	c, err := h.m.Cancel(t.Context(), j.ID, "Cancelled by admin.")
	if err != nil || c.State != StateCancelled || c.TokenHash != "" {
		t.Fatalf("cancel: %+v %v", c.State, err)
	}
	if _, err := h.client(j.ID, tok).Spec(t.Context()); err == nil {
		t.Error("token works after cancel")
	}
	h.tick()
	if h.serviceExists(j.ServiceID) || !h.job(j.ID).ServiceDeleted {
		t.Error("service not deleted after cancel")
	}
	if _, err := h.m.Cancel(t.Context(), j.ID, "again"); !errors.Is(err, ErrState) {
		t.Errorf("second cancel: %v", err)
	}
}

func TestServiceDeletedOnEveryTerminalPath(t *testing.T) {
	tests := []struct {
		name  string
		end   func(h *harness, j Job, tok string)
		state State
	}{
		{"done", func(h *harness, j Job, tok string) {
			_ = h.client(j.ID, tok).PostResult(h.t.Context(), completed(validResult))
			h.tick()
		}, StateDone},
		{"incomplete result", func(h *harness, j Job, tok string) {
			_ = h.client(j.ID, tok).PostResult(h.t.Context(), jobapi.ResultEnvelope{Status: jobapi.StatusIncomplete, ErrorKind: jobapi.ErrorAuth, Stop: "llm_error"})
		}, StateFailed},
		{"invalid result", func(h *harness, j Job, tok string) {
			_ = h.client(j.ID, tok).PostResult(h.t.Context(), completed(`{"verdict":"approve"}`))
		}, StateFailed},
		{"cancel", func(h *harness, j Job, _ string) { _, _ = h.m.Cancel(h.t.Context(), j.ID, "x") }, StateCancelled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, nil)
			j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
			tt.end(h, j, tok)
			h.tick()
			h.tick()
			got := h.wantState(j.ID, tt.state)
			if !got.ServiceDeleted || h.serviceExists(j.ServiceID) {
				t.Errorf("service not deleted (flag %v)", got.ServiceDeleted)
			}
			if got.TokenHash != "" {
				t.Error("token hash kept on a terminal job")
			}
			if got.Error != "" && (strings.Contains(got.Error, secretKey) || strings.Contains(got.Error, tok)) {
				t.Error("a secret in the stored error")
			}
		})
	}
}

func TestAdoptsServiceAfterCrashBeforeRecordingID(t *testing.T) {
	h := newHarness(t, nil)
	j := h.enqueue(h.addPull(forge.PullRequest{}), false)
	h.tick()
	j = h.wantState(j.ID, StateLaunching)

	// Simulate a server that created the service and crashed before it
	// wrote the id: create it by hand under the job's deterministic name.
	appID, err := h.m.appID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ms, err := oakestra.BuildJobService(oakestra.JobSpec{Name: j.ServiceName, Namespace: oakestra.ApplicationNamespace,
		Image: "runner:test", MemoryMB: 512})
	if err != nil {
		t.Fatal(err)
	}
	sid, err := h.oak.CreateService(t.Context(), appID, ms)
	if err != nil {
		t.Fatal(err)
	}
	h.tick()
	j = h.job(j.ID)
	if j.ServiceID != sid {
		t.Fatalf("service id = %q, want adopted %q", j.ServiceID, sid)
	}
	if n := len(h.oakF.Services()); n != 1 {
		t.Errorf("%d services, want the adopted one only", n)
	}
	if j.State != StateRunning {
		t.Errorf("state = %s", j.State)
	}
}

func TestOrphanScan(t *testing.T) {
	h := newHarness(t, nil)
	j, _ := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	appID, err := h.m.appID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	create := func(name string) string {
		ms, err := oakestra.BuildJobService(oakestra.JobSpec{Name: name, Namespace: oakestra.ApplicationNamespace, Image: "x", MemoryMB: 64})
		if err != nil {
			t.Fatal(err)
		}
		id, err := h.oak.CreateService(t.Context(), appID, ms)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	orphan := create(ServiceName("j_gone", 1))
	foreign := create("other")
	if err := h.m.ScanOrphans(t.Context()); err != nil {
		t.Fatal(err)
	}
	if h.serviceExists(orphan) {
		t.Error("orphaned job service survived")
	}
	if !h.serviceExists(foreign) || !h.serviceExists(j.ServiceID) {
		t.Error("the scan deleted a service it does not own or one a live job owns")
	}
}

func TestConcurrencyCaps(t *testing.T) {
	h := newHarness(t, nil, withStageDelay(time.Hour))
	setSetting(t, h.db, store.SettingMaxConcurrentJobs, 4)
	setSetting(t, h.db, store.SettingMaxConcurrentJobsPerRepo, 2)
	other := forge.Repo{Owner: "oak", Name: "two"}
	h.forge.AddRepo(other)
	repo2, err := h.repos.CreateRepository(t.Context(), forge.Repository{ConnectionID: h.repo.ConnectionID, Repo: other, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for range 3 {
		ids = append(ids, h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	}
	for i := range 3 {
		p := h.forge.AddPull(other, forge.PullRequest{HeadSHA: "x" + string(rune('a'+i))})
		j, _, err := h.queue(h.pullJob(repo2, p))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, j.ID)
	}
	h.tick()
	h.tick()
	count := func() (total int, per map[string]int) {
		per = map[string]int{}
		for _, id := range ids {
			j := h.job(id)
			if j.State == StateLaunching || j.State == StateRunning {
				total++
				per[j.RepositoryID]++
			}
		}
		return total, per
	}
	// Three queued jobs per repository: the per-repository cap of 2
	// binds for both, the global cap of 4 with them.
	check := func(when string) {
		t.Helper()
		total, per := count()
		if total != 4 || per[h.repo.ID] != 2 || per[repo2.ID] != 2 {
			t.Errorf("%s: active = %d %v, want 4 with 2 per repository", when, total, per)
		}
	}
	check("start")
	for _, id := range ids {
		if j := h.job(id); j.State == StateLaunching {
			if _, err := h.m.Cancel(t.Context(), id, "make room"); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	h.tick()
	h.tick()
	check("after one ended")

	// Lowering the global cap stops new claims until enough jobs ended.
	setSetting(t, h.db, store.SettingMaxConcurrentJobs, 2)
	for _, id := range ids {
		if j := h.job(id); j.State == StateLaunching {
			if _, err := h.m.Cancel(t.Context(), id, "make room"); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	h.tick()
	h.tick()
	if total, _ := count(); total != 3 {
		t.Errorf("after lowering the global cap: active = %d, want the 3 already running", total)
	}
}

func TestLaunchFailsWithoutLLMEndpointOrPublicURL(t *testing.T) {
	t.Run("no endpoint", func(t *testing.T) {
		h := newHarness(t, nil)
		h.llm.err = llm.ErrNoEndpoint
		j := h.enqueue(h.addPull(forge.PullRequest{}), false)
		h.tick()
		if j = h.wantState(j.ID, StateFailed); !strings.Contains(j.Error, "No LLM endpoint") {
			t.Errorf("error = %q", j.Error)
		}
	})
	t.Run("no public url", func(t *testing.T) {
		h := newHarness(t, nil, withOptions(func(o *Options) { o.PublicURL = "" }))
		j := h.enqueue(h.addPull(forge.PullRequest{}), false)
		h.tick()
		if j = h.wantState(j.ID, StateFailed); !strings.Contains(j.Error, "OAS_PUBLIC_URL") {
			t.Errorf("error = %q", j.Error)
		}
		if len(h.oakF.Services()) != 0 {
			t.Error("a service was created")
		}
	})
}

func TestIncompleteResultRetryPolicy(t *testing.T) {
	tests := []struct {
		kind  string
		state State
	}{
		{jobapi.ErrorTransient, StateQueued},
		{jobapi.ErrorWorkspace, StateQueued},
		{jobapi.ErrorAuth, StateFailed},
		{jobapi.ErrorQuota, StateFailed},
		{jobapi.ErrorSteps, StateFailed},
		{jobapi.ErrorBudget, StateFailed},
		{jobapi.ErrorRequest, StateFailed},
		{jobapi.ErrorInvalidResult, StateFailed},
		{jobapi.ErrorAgent, StateFailed},
	}
	for _, tt := range tests {
		t.Run(tt.kind, func(t *testing.T) {
			h := newHarness(t, nil)
			j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
			env := jobapi.ResultEnvelope{Status: jobapi.StatusIncomplete, ErrorKind: tt.kind, Stop: "llm_error", Detail: "x"}
			if err := h.client(j.ID, tok).PostResult(t.Context(), env); err != nil {
				t.Fatal(err)
			}
			h.tick()
			h.wantState(j.ID, tt.state)
		})
	}
}

// TestStaleTimeoutKeepsDeliveredResult replays a tick that read the job
// just before the runner delivered its result and then saw the timeout.
func TestStaleTimeoutKeepsDeliveredResult(t *testing.T) {
	for _, attempts := range []int{3, 1} { // retry to queued, and fail for good
		h := newHarness(t, nil, withOptions(func(o *Options) { o.MaxAttempts = attempts }))
		setSetting(t, h.db, store.SettingJobTimeout, "5m")
		j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
		stale := h.job(j.ID)
		if err := h.client(j.ID, tok).PostResult(t.Context(), completed(validResult)); err != nil {
			t.Fatal(err)
		}
		h.clock.Advance(6 * time.Minute)
		h.m.stepRunning(t.Context(), stale, h.m.runtime(t.Context()))
		got := h.wantState(j.ID, StateRunning)
		if got.Outcome != jobapi.StatusCompleted || len(got.Result) == 0 {
			t.Fatalf("attempts %d: the delivered result was wiped: outcome %q", attempts, got.Outcome)
		}
		h.tick()
		h.wantState(j.ID, StateDone)
	}
}

func TestManualRetryResetsAutomaticRetryBudget(t *testing.T) {
	h := newHarness(t, nil, withOptions(func(o *Options) { o.MaxAttempts = 2 }))
	j := h.enqueue(h.addPull(forge.PullRequest{}), false)
	transient := func() Job {
		t.Helper()
		j, tok := h.launch(j.ID)
		env := jobapi.ResultEnvelope{Status: jobapi.StatusIncomplete, ErrorKind: jobapi.ErrorTransient, Stop: "llm_error"}
		if err := h.client(j.ID, tok).PostResult(t.Context(), env); err != nil {
			t.Fatal(err)
		}
		h.tick()
		got := h.job(j.ID)
		h.clock.Advance(10 * time.Minute) // past any backoff
		return got
	}
	if got := transient(); got.State != StateQueued || got.Attempt != 1 {
		t.Fatalf("first transient failure: %s attempt %d", got.State, got.Attempt)
	}
	if got := transient(); got.State != StateFailed || got.Attempt != 2 {
		t.Fatalf("budget used up: %s attempt %d", got.State, got.Attempt)
	}
	r, err := h.m.Retry(t.Context(), j.ID)
	if err != nil || r.RetryBase != 2 {
		t.Fatalf("retry: base %d, %v", r.RetryBase, err)
	}
	// The manual retry gets the full automatic budget again.
	if got := transient(); got.State != StateQueued || got.Attempt != 3 {
		t.Fatalf("transient failure after the manual retry: %s attempt %d (error %q)", got.State, got.Attempt, got.Error)
	}
	if got := transient(); got.State != StateFailed || got.Attempt != 4 {
		t.Fatalf("budget after the manual retry: %s attempt %d", got.State, got.Attempt)
	}
	// A comment command requeues through Enqueue and resets it the same way.
	again := testJob{Repo: h.repo, Feature: j.Feature, Subject: forge.PullSubject(j.Number), HeadSHA: j.HeadSHA, Key: j.HeadSHA, Manual: true}
	if _, created, err := h.queue(again); err != nil || !created {
		t.Fatalf("manual requeue: created=%v err=%v", created, err)
	}
	if got := transient(); got.State != StateQueued || got.RetryBase != 4 {
		t.Fatalf("after a command requeue: %s base %d", got.State, got.RetryBase)
	}
}
