package jobs

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Forges hands out the Forge of a connection; *forge.Factory implements it.
type Forges interface {
	ForConnection(ctx context.Context, id string) (forge.Forge, error)
	// Observe records how a use of the connection went, so connection
	// level failures show on the connections page.
	Observe(id string, err error)
}

// Repositories reads the repositories table; *forge.Store implements it.
type Repositories interface {
	GetRepository(ctx context.Context, id string) (forge.Repository, error)
}

// LLMResolver picks the endpoint and model of a job; *llm.EndpointStore
// implements it. It must return an error matching llm.ErrNoEndpoint when
// nothing is configured.
type LLMResolver interface {
	Resolve(ctx context.Context, endpointID, modelOverride, feature string) (llm.Resolved, error)
}

// DecisionResolver is the optional part of an LLMResolver that hands out
// the decision model; *llm.EndpointStore implements it. A resolver
// without it gives no job a decision model.
type DecisionResolver interface {
	// ResolveDecision returns the decision model to give a job at launch,
	// nil when none is available.
	ResolveDecision(ctx context.Context) (*llm.DecisionTarget, error)
	// DecisionTargetFor re-resolves a launched job's decision model; an
	// error matching llm.ErrNoDecisionModel means it is gone.
	DecisionTargetFor(ctx context.Context, endpointID, model string) (*llm.DecisionTarget, error)
}

// noLLM is the resolver for a server without LLM endpoint support: every
// job fails at launch with "no LLM endpoint configured".
type noLLM struct{}

// Resolve implements LLMResolver.
func (noLLM) Resolve(context.Context, string, string, string) (llm.Resolved, error) {
	return llm.Resolved{}, llm.ErrNoEndpoint
}

// Defaults.
const (
	DefaultTick            = 2 * time.Second
	DefaultMaxAttempts     = 3
	DefaultRetryBackoff    = 30 * time.Second
	DefaultOrphanScan      = 5 * time.Minute
	DefaultMaxPublishTries = 5
	// ServicePrefix starts every job service name, so the orphan scan never
	// touches other services of the application.
	ServicePrefix = "oasjob"
)

// Options are the dependencies of a Manager.
type Options struct {
	DB       *store.DB
	Repos    Repositories
	Forges   Forges
	Features *features.Registry
	Oakestra oakestra.Client
	LLM      LLMResolver
	// PublicURL is OAS_PUBLIC_URL; jobs fail at launch while it is empty.
	PublicURL string
	// AppName and AppNS name the Oakestra application of the job services.
	AppName, AppNS string
	// DefaultRunnerImage is used when the runner_image setting is empty.
	DefaultRunnerImage string
	// RunnerCommand is the job service's cmd; ["oas-runner"] when nil.
	RunnerCommand []string
	// LLMClient makes the proxy's upstream requests; a client with a 10
	// minute timeout when nil.
	LLMClient *http.Client
	Logger    *slog.Logger
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Tick is how often Run steps the jobs.
	Tick time.Duration
	// MaxAttempts bounds automatic retries of transient failures.
	MaxAttempts int
	// RetryBackoff is the first wait before a retry, doubled per attempt.
	RetryBackoff time.Duration
	// OrphanScan is how often services of the application that no job
	// owns are looked for (and at the first tick).
	OrphanScan time.Duration
	// OutcomeDelay is how long after publishing a job's outcome is
	// checked; OutcomeDelay when zero.
	OutcomeDelay time.Duration
	// OutcomeInterval is how often the outcome step runs beside the tick;
	// DefaultOutcomeInterval when zero, never when negative.
	OutcomeInterval time.Duration
}

// Manager is the job queue and state machine. It is safe for concurrent
// use; Tick itself must not run concurrently with another Tick (Run
// ensures that).
type Manager struct {
	o   Options
	log *slog.Logger

	wakeCh chan struct{}

	mu       sync.Mutex
	lastScan time.Time
	scanSoon bool
	// lastOutcome is when the outcome step was last started.
	lastOutcome time.Time

	// outcomeBusy is set while an outcome step runs; bg tracks it so Run
	// returns only after it ended.
	outcomeBusy atomic.Bool
	bg          sync.WaitGroup

	// schemas holds each feature's compiled result schema by feature id.
	schemas sync.Map

	// windows caches the context window of each LLM endpoint's model for
	// the proxy's output cap.
	windows windowCache
}

// New returns a Manager.
func New(o Options) *Manager {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Tick <= 0 {
		o.Tick = DefaultTick
	}
	if o.MaxAttempts <= 0 {
		o.MaxAttempts = DefaultMaxAttempts
	}
	if o.RetryBackoff <= 0 {
		o.RetryBackoff = DefaultRetryBackoff
	}
	if o.OrphanScan <= 0 {
		o.OrphanScan = DefaultOrphanScan
	}
	if o.OutcomeDelay <= 0 {
		o.OutcomeDelay = OutcomeDelay
	}
	if o.OutcomeInterval == 0 {
		o.OutcomeInterval = DefaultOutcomeInterval
	}
	if o.LLM == nil {
		o.LLM = noLLM{}
	}
	if o.Features == nil {
		o.Features = features.Builtin()
	}
	if len(o.RunnerCommand) == 0 {
		o.RunnerCommand = []string{"oas-runner"}
	}
	if o.AppName == "" {
		o.AppName = oakestra.ApplicationName
	}
	if o.AppNS == "" {
		o.AppNS = oakestra.ApplicationNamespace
	}
	if o.LLMClient == nil {
		o.LLMClient = &http.Client{Timeout: 10 * time.Minute}
	}
	return &Manager{o: o, log: o.Logger, wakeCh: make(chan struct{}, 1)}
}

func (m *Manager) now() time.Time { return m.o.Now() }

// wake makes Run tick soon instead of waiting for the timer, so a new job
// does not sit for a whole tick.
func (m *Manager) wake() {
	select {
	case m.wakeCh <- struct{}{}:
	default:
	}
}

// Run steps the jobs every Tick until ctx ends.
func (m *Manager) Run(ctx context.Context) error {
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			m.bg.Wait()
			return nil
		case <-t.C:
		case <-m.wakeCh:
		}
		if err := m.Tick(ctx); err != nil && ctx.Err() == nil {
			m.log.Warn("jobs: tick failed", "err", err)
		}
		t.Reset(m.o.Tick)
	}
}

// Tick takes one step for every job that needs one: claim queued jobs
// within the concurrency caps, launch, watch, publish, and delete the
// services of ended jobs. It also starts the outcome step (outcome.go)
// when that is due, which runs on its own. Each step is idempotent, so a crash anywhere is
// picked up by the next Tick (also after a restart).
func (m *Manager) Tick(ctx context.Context) error {
	m.maybeScanOrphans(ctx)
	m.maybeCheckOutcomes(ctx)
	jobs, err := workList(ctx, m.o.DB)
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		return nil
	}
	rt := m.runtime(ctx)
	active, perRepo := 0, map[string]int{}
	for _, j := range jobs {
		if j.State == StateLaunching || j.State == StateRunning {
			active++
			perRepo[j.RepositoryID]++
		}
	}
	for _, j := range jobs {
		if ctx.Err() != nil {
			return nil
		}
		switch j.State {
		case StateQueued:
			if active >= rt.maxJobs || perRepo[j.RepositoryID] >= rt.maxJobsPerRepo {
				continue
			}
			if m.stepQueued(ctx, j, rt) {
				active++
				perRepo[j.RepositoryID]++
			}
		case StateLaunching:
			m.stepLaunching(ctx, j, rt)
		case StateRunning:
			m.stepRunning(ctx, j, rt)
		case StatePublishing:
			m.stepPublishing(ctx, j)
		case StateDone, StateFailed, StateCancelled:
			m.cleanup(ctx, j)
		}
	}
	return nil
}

// Get returns one job.
func (m *Manager) Get(ctx context.Context, id string) (Job, error) { return getJob(ctx, m.o.DB, id) }

// List returns jobs, newest first, without their event, result, preview
// and transcript; Get has them.
func (m *Manager) List(ctx context.Context, f Filter) ([]Job, error) { return listJobs(ctx, m.o.DB, f) }

// Events returns a job's progress lines.
func (m *Manager) Events(ctx context.Context, id string) ([]Event, error) {
	return listEvents(ctx, m.o.DB, id)
}

// SuccessfulDryRun reports whether any dry run finished, for the setup
// checklist.
func (m *Manager) SuccessfulDryRun(ctx context.Context) (bool, error) {
	var n int
	err := m.o.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE dry_run = 1 AND state = 'done'`).Scan(&n)
	return n > 0, err
}

// note records a line on the job for the UI. Failing to record it is not
// worth failing a step for.
func (m *Manager) note(ctx context.Context, jobID, msg string) {
	if _, err := addEvent(ctx, m.o.DB, jobID, "server: "+truncate(msg, 1000), m.now(), 1000); err != nil {
		m.log.Warn("jobs: cannot record event", "job", jobID, "err", err)
	}
}

// setState moves a job from one state to another in a guarded update and
// reports whether it moved. Extra columns are set in the same statement.
func (m *Manager) setState(ctx context.Context, j Job, to State, set string, args ...any) bool {
	return m.setStateIf(ctx, j, to, "", nil, set, args...)
}

// setStateIf is setState with an extra guard (cond, a SQL condition with
// its own arguments) in the WHERE clause.
func (m *Manager) setStateIf(ctx context.Context, j Job, to State, cond string, condArgs []any, set string, args ...any) bool {
	var err error
	now := store.Millis(m.now())
	q := `UPDATE jobs SET state = ?, state_since = ?, updated_at = ?`
	all := []any{string(to), now, now}
	if to.Terminal() {
		q += `, finished_at = ?, token_hash = ''`
		all = append(all, now)
	}
	if set != "" {
		q += ", " + set
		all = append(all, args...)
	}
	q += ` WHERE id = ? AND state = ?`
	all = append(all, j.ID, string(j.State))
	if cond != "" {
		q += " AND " + cond
		all = append(all, condArgs...)
	}
	var n int64
	if to.Terminal() {
		n, err = m.execEnding(ctx, j.ID, to, q, all...)
	} else {
		var res sql.Result
		if res, err = m.o.DB.ExecContext(ctx, q, all...); err == nil {
			n, _ = res.RowsAffected()
		}
	}
	if err != nil {
		m.log.Warn("jobs: state update failed", "job", j.ID, "to", to, "err", err)
		return false
	}
	if n == 1 {
		m.log.Info("job state", "job", j.ID, "from", j.State, "to", to)
	}
	return n == 1
}

// failure ends an attempt. A retryable failure with attempts left goes
// back to queued with a backoff (the queued step deletes the old service
// before the next launch); everything else fails the job. reason is shown
// to people and must be plain language without secrets.
//
// The update is guarded by the outcome j was read with: a result the
// runner delivered after that read (the job API writes it at any time)
// must not be wiped by a timeout or an exit the tick decided on before.
func (m *Manager) failure(ctx context.Context, j Job, reason string, retryable bool) {
	used := j.Attempt - j.RetryBase
	guard, guardArgs := `outcome = ?`, []any{j.Outcome}
	if retryable && used < m.o.MaxAttempts {
		wait := m.o.RetryBackoff << max(0, used-1)
		next := m.now().Add(wait)
		if m.setStateIf(ctx, j, StateQueued, guard, guardArgs, `error = ?, next_attempt_at = ?, token_hash = '', bootstrap_hash = '', outcome = '',
			error_kind = '', result = NULL, transcript = NULL`, reason+" It will be retried.", store.Millis(next)) {
			m.note(ctx, j.ID, reason+" Retrying after "+wait.String()+".")
			m.deleteService(ctx, j)
		}
		return
	}
	if m.setStateIf(ctx, j, StateFailed, guard, guardArgs, `error = ?`, reason) {
		m.deleteService(ctx, j)
	}
}

// cleanup deletes the service of an ended job.
func (m *Manager) cleanup(ctx context.Context, j Job) {
	m.deleteService(ctx, j)
}

// deleteService deletes the job's current service (by id, or by name when
// the id was never recorded) and marks it deleted. Failures are logged and
// retried by the next tick: the row keeps service_deleted = 0.
func (m *Manager) deleteService(ctx context.Context, j Job) bool {
	if j.ServiceName == "" || j.ServiceDeleted {
		return true
	}
	id := j.ServiceID
	if id == "" {
		svc, found, err := m.findService(ctx, j.ServiceName)
		if err != nil {
			m.log.Warn("jobs: cannot look up job service for deletion", "job", j.ID, "err", err)
			return false
		}
		if found {
			id = svc.ID
		}
	}
	if id != "" {
		if err := m.o.Oakestra.DeleteService(ctx, id); err != nil {
			m.log.Warn("jobs: cannot delete job service; retrying next tick", "job", j.ID, "service", j.ServiceName, "err", err)
			return false
		}
	}
	_, err := m.o.DB.ExecContext(ctx, `UPDATE jobs SET service_deleted = 1, updated_at = ? WHERE id = ? AND service_name = ?`,
		store.Millis(m.now()), j.ID, j.ServiceName)
	if err != nil {
		m.log.Warn("jobs: cannot record service deletion", "job", j.ID, "err", err)
		return false
	}
	m.log.Info("job service deleted", "job", j.ID, "service", j.ServiceName)
	return true
}

// maybeScanOrphans deletes services of the application whose name starts
// with ServicePrefix and that no job owns. Services are listed before the
// owned names are read: a job records its service name before creating the
// service, so any service in the listing is either owned in the later read
// or truly orphaned.
func (m *Manager) maybeScanOrphans(ctx context.Context) {
	m.mu.Lock()
	due := m.scanSoon || m.lastScan.IsZero() || m.now().Sub(m.lastScan) >= m.o.OrphanScan
	m.mu.Unlock()
	if !due {
		return
	}
	if err := m.ScanOrphans(ctx); err != nil {
		m.log.Warn("jobs: orphan scan failed", "err", err)
		return
	}
	m.mu.Lock()
	m.lastScan, m.scanSoon = m.now(), false
	m.mu.Unlock()
}

// ScanOrphans runs the orphan scan now.
func (m *Manager) ScanOrphans(ctx context.Context) error {
	appID, err := m.appID(ctx)
	if err != nil {
		return err
	}
	svcs, err := m.o.Oakestra.ListServices(ctx, appID)
	if err != nil {
		return err
	}
	owned := map[string]bool{}
	rows, err := m.o.DB.QueryContext(ctx, `SELECT service_name FROM jobs WHERE service_name != '' AND service_deleted = 0`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return err
		}
		owned[name] = true
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var errs []error
	for _, s := range svcs {
		if !isJobService(s.MicroserviceName) || owned[s.MicroserviceName] {
			continue
		}
		if err := m.o.Oakestra.DeleteService(ctx, s.ID); err != nil {
			errs = append(errs, err)
			continue
		}
		m.log.Info("deleted orphaned job service", "service", s.MicroserviceName, "id", s.ID)
	}
	return errors.Join(errs...)
}

func isJobService(name string) bool {
	return len(name) > len(ServicePrefix) && name[:len(ServicePrefix)] == ServicePrefix
}
