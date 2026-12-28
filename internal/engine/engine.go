package engine

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// OwnerName is the name the engine's jobs carry (jobs.owner).
const OwnerName = "engine"

// Jobs is the part of *jobs.Manager the engine uses.
type Jobs interface {
	AddOwner(name string, o jobs.Owner)
	Enqueue(ctx context.Context, e jobs.Enqueue) (jobs.Job, bool, error)
	Get(ctx context.Context, id string) (jobs.Job, error)
	GetByKey(ctx context.Context, key string) (jobs.Job, error)
	Cancel(ctx context.Context, id, reason string) (jobs.Job, error)
	Changes(ctx context.Context, id string) (*jobapi.ChangeSet, error)
	ReleaseChanges(ctx context.Context, id string) error
	ValidateResult(schema, result json.RawMessage) error
}

// Repositories reads repositories and connections; *forge.Store implements
// it.
type Repositories interface {
	GetRepository(ctx context.Context, id string) (forge.Repository, error)
	ListRepositories(ctx context.Context, f forge.RepositoryFilter) ([]forge.Repository, error)
	ListConnections(ctx context.Context) ([]forge.Connection, error)
}

// Forges hands out the Forge of a connection; *forge.Factory implements it.
type Forges interface {
	ForConnection(ctx context.Context, id string) (forge.Forge, error)
	Observe(id string, err error)
}

// Defaults.
const (
	DefaultTick = 2 * time.Second
	// DefaultWorkers is how many runs a tick advances at once.
	DefaultWorkers = 4
	// DefaultCallTimeout bounds one call out of the server: a step's Run
	// or Finalize, a decision, an outcome check, a watched-event read.
	DefaultCallTimeout = 2 * time.Minute
	// maxRunsPerTick bounds the runs one tick advances; the rest come next
	// tick, oldest first, so one busy repository cannot starve the others.
	maxRunsPerTick = 100
	// maxMovesPerAdvance bounds the transitions of one run per advance, so
	// a long chain of quick steps does not hold the tick.
	maxMovesPerAdvance = 50
	// maxActionTries is how often a retryable action is tried before the
	// step fails.
	maxActionTries = 5
	// actionBackoff is the first wait after a retryable failure, doubled
	// per try.
	actionBackoff = 30 * time.Second
	// SkippedRetention is how long skipped runs are kept.
	SkippedRetention = 30 * 24 * time.Hour
	// OutcomeDelay is how long after a write its outcome is checked.
	OutcomeDelay = 7 * 24 * time.Hour
)

// Options are the dependencies of an Engine.
type Options struct {
	DB     *store.DB
	Jobs   Jobs
	Repos  Repositories
	Forges Forges
	// Steps holds the step implementations; its catalog is what
	// definitions are validated against.
	Steps *steps.Registry
	// Decider answers ask conditions and, through steps.Env.Decider, the
	// decide.ask step; nil fails runs that need an answer.
	Decider Decider
	// Trigger starts comment commands; forge.DefaultTrigger when empty.
	Trigger string
	Logger  *slog.Logger
	Now     func() time.Time
	Tick    time.Duration
	// CallTimeout bounds each call out of the server a step or condition
	// makes (DefaultCallTimeout when zero); passing it is a retry.
	CallTimeout time.Duration
	// Workers is how many runs are advanced at once (DefaultWorkers when
	// zero), so one slow call holds up only its own run.
	Workers int
	// Triggers are the triggers without an item (webhook, schedule,
	// manual) whose events the catalog lists; nil has none.
	Triggers *triggers.Registry
	// Box seals the secrets of triggers that take one.
	Box *store.SecretBox
	// Integrations reaches the outside services steps send to; nil has
	// none, so steps that name one fail with a sentence.
	Integrations steps.Integrations
	// RunURL is the dashboard's page of a run (run.url in templates), which
	// has no value when this is nil or returns "".
	RunURL func(runID string) string
}

// Engine stores workflows and runs them. It is safe for concurrent use;
// Tick must not run concurrently with itself (Run ensures that).
type Engine struct {
	o       Options
	log     *slog.Logger
	catalog *workflow.Catalog
	wakeCh  chan struct{}

	// busy holds the runs being advanced, so a run is never advanced twice
	// at once; an entry lives only while its advance does.
	mu   sync.Mutex
	busy map[string]bool

	// slots bounds the advances Run has going. full is set when due runs
	// had to be left for lack of one, so that the next free slot wakes Run.
	slots chan struct{}
	full  atomic.Bool

	// checking is set while outcome checks run beside the ticks.
	checking atomic.Bool

	// defs caches decoded definitions by workflow id and version, which
	// never change once written.
	defs sync.Map // defKey -> versionDefs

	// nextPrune is when skipped runs are pruned again, in unix milliseconds.
	nextPrune atomic.Int64

	// hook is called at every point a crash test may stop the engine: each
	// database write and each step call. Nil outside tests.
	hook func(point string)

	// triggerWake tells the schedule runner that a due time moved.
	triggerWake func()
}

type defKey struct {
	workflow string
	version  int
}

// New returns an Engine and registers it as the owner of its jobs.
func New(o Options) *Engine {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Tick <= 0 {
		o.Tick = DefaultTick
	}
	if o.Trigger == "" {
		o.Trigger = forge.DefaultTrigger
	}
	if o.Workers <= 0 {
		o.Workers = DefaultWorkers
	}
	if o.Integrations == nil {
		o.Integrations = steps.NoIntegrations
	}
	e := &Engine{o: o, log: o.Logger, catalog: o.Steps.Catalog(), wakeCh: make(chan struct{}, 1),
		busy: map[string]bool{}, slots: make(chan struct{}, o.Workers)}
	o.Jobs.AddOwner(OwnerName, owner{e})
	return e
}

func (e *Engine) now() time.Time { return e.o.Now() }

// at marks a point where a crash test may stop the engine.
func (e *Engine) at(point string) {
	if e.hook != nil {
		e.hook(point)
	}
}

// Wake makes Run tick soon.
func (e *Engine) Wake() {
	select {
	case e.wakeCh <- struct{}{}:
	default:
	}
}

// callCtx bounds one call out of the server.
func (e *Engine) callCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	d := e.o.CallTimeout
	if d <= 0 {
		d = DefaultCallTimeout
	}
	return context.WithTimeout(ctx, d)
}

// timedOut reports whether the call under cctx ran out of time while the
// server goes on (ctx is live): a retry, unlike a shutdown.
func timedOut(ctx, cctx context.Context) bool {
	return ctx.Err() == nil && errors.Is(cctx.Err(), context.DeadlineExceeded)
}

// Run advances runs every Tick, and when woken, until ctx ends. It does
// not wait for the advances it starts: a call that takes minutes would
// otherwise keep every other run from its next step. Outcome checks run
// beside them, one batch at a time. It returns once all of them stopped,
// so nothing uses the database after it.
func (e *Engine) Run(ctx context.Context) error {
	t := time.NewTimer(0)
	defer t.Stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		case <-e.wakeCh:
		}
		if err := e.dispatch(ctx, &wg); err != nil && ctx.Err() == nil {
			e.log.Warn("engine: tick failed", "err", err)
		}
		if e.checking.CompareAndSwap(false, true) {
			wg.Go(func() {
				defer e.checking.Store(false)
				e.checkOutcomes(ctx)
			})
		}
		t.Reset(e.o.Tick)
	}
}

// dispatch does the housekeeping and starts an advance in wg for every due
// run there is a free slot for.
func (e *Engine) dispatch(ctx context.Context, wg *sync.WaitGroup) error {
	e.sweep(ctx)
	ids, err := e.dueRuns(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !e.claim(id) {
			continue
		}
		select {
		case e.slots <- struct{}{}:
		default:
			e.unclaim(id)
			e.full.Store(true)
			return nil
		}
		wg.Go(func() {
			defer func() {
				e.unclaim(id)
				<-e.slots
				if e.full.Swap(false) {
					e.Wake()
				}
			}()
			e.advanceLogged(ctx, id)
		})
	}
	return nil
}

// Tick is one pass that waits for its advances, for callers that need to
// see what it came to (Run does not wait). It does the housekeeping (jobs of retired keys, change sets no step
// needs, old skipped runs) and advances every run that has something to
// do, oldest first, Workers at a time. A run another advance holds is
// left to it. Outcome checks are not part of it (Run does them beside).
func (e *Engine) Tick(ctx context.Context) error {
	e.sweep(ctx)
	ids, err := e.dueRuns(ctx)
	if err != nil {
		return err
	}
	sem := make(chan struct{}, e.o.Workers)
	var wg sync.WaitGroup
	var panicked atomic.Value
	for _, id := range ids {
		if ctx.Err() != nil || panicked.Load() != nil {
			break
		}
		if !e.claim(id) {
			continue
		}
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			defer e.unclaim(id)
			// A panic goes on in the caller's goroutine once the others
			// stopped, as it would without workers.
			defer func() {
				if v := recover(); v != nil {
					panicked.CompareAndSwap(nil, panicValue{v})
				}
			}()
			e.advanceLogged(ctx, id)
		})
	}
	wg.Wait()
	if p, ok := panicked.Load().(panicValue); ok {
		panic(p.v)
	}
	return nil
}

type panicValue struct{ v any }

// claim marks a run as being advanced; false when it is already.
func (e *Engine) claim(runID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.busy[runID] {
		return false
	}
	e.busy[runID] = true
	return true
}

func (e *Engine) unclaim(runID string) {
	e.mu.Lock()
	delete(e.busy, runID)
	e.mu.Unlock()
}

func (e *Engine) dueRuns(ctx context.Context) ([]string, error) {
	return queryIDs(ctx, e.o.DB, `SELECT id FROM runs
		WHERE (state IN ('running', 'waiting') OR finally_state = 'pending') AND (next_at IS NULL OR next_at <= ?)
		ORDER BY COALESCE(next_at, 0), updated_at, id LIMIT ?`, store.Millis(e.now()), maxRunsPerTick)
}

// lockCount is how many runs are marked as being advanced, for tests.
func (e *Engine) lockCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.busy)
}

// Catalog is what definitions are validated against: the events, object
// types and the step types this server implements.
func (e *Engine) Catalog() *workflow.Catalog { return e.catalog }
