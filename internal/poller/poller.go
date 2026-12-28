package poller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Sink receives the events the poller finds; the job manager's Sink
// implements it. It must dedupe by (repository, event.TriggerID()) because an event can
// be delivered again after a crash or a failed Handle. A nil error means
// the event is accepted and the poller moves its cursor past it; so does a
// *forge.SkippedEvent, whose reason becomes a warning on the repository.
// Any other error stops the stream there and the event is delivered again
// by a later poll, at most MaxRedeliveries times before it is skipped.
type Sink interface {
	Handle(ctx context.Context, repo forge.Repository, ev forge.Event) error
}

// PollObserver is an optional interface of a Sink that wants to hear
// about every poll, for what the forge reports through no event (who
// reacted to a comment). Polled is called once after each successful poll
// of repo, also when nothing changed, but not after the baseline poll,
// and while the repository's poll lock is held, so it never overlaps a
// poll of the same repository. Its error never touches the cursors and
// never backs the repository off: a *forge.SkippedEvent in it (found with
// errors.As, also inside a join) becomes part of the poll's warning, and
// anything else is only logged, since the next poll calls it again.
type PollObserver interface {
	Polled(ctx context.Context, repo forge.Repository) error
}

// Forges hands out the Forge of a connection; *forge.Factory implements it.
type Forges interface {
	ForConnection(ctx context.Context, id string) (forge.Forge, error)
	// Observe records how a use of the connection went, so connection
	// level failures show on the connections page without a manual check.
	Observe(id string, err error)
}

// Defaults.
const (
	DefaultInterval = 60 * time.Second
	DefaultTick     = 2 * time.Second
	DefaultTimeout  = 2 * time.Minute
	DefaultMaxBack  = 30 * time.Minute
	// skew moves the first cursor back so an item the forge stamped a
	// little before our clock is still listed; it is recorded silently.
	skew = 2 * time.Minute
	// MaxRedeliveries bounds how often one event that the Sink keeps
	// failing on is delivered again; then it is skipped with a warning, so
	// one bad item never stops its stream for good. Rate limits do not
	// count: they end by themselves.
	MaxRedeliveries = 5
)

// Options configures a Poller.
type Options struct {
	DB     *store.DB
	Repos  *forge.Store
	Forges Forges
	Sink   Sink
	Logger *slog.Logger
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Tick is how often Run looks for due repositories.
	Tick time.Duration
	// Timeout bounds one repository's poll.
	Timeout time.Duration
	// MaxBackoff caps the wait after repeated failures.
	MaxBackoff time.Duration
}

// Poller is the reconciliation loop over enabled repositories.
type Poller struct {
	o   Options
	log *slog.Logger

	mu sync.Mutex
	// backoff holds per repository when the next attempt may run after a
	// failure, and how many failures in a row led there. It is in memory:
	// a restart retries at once, which is what an operator restarting to
	// fix something expects.
	backoff map[string]backoffState
	// holds pauses a whole connection after a rate limit: the budget is
	// shared by its repositories.
	holds map[string]time.Time
	// again marks repositories whose listing was truncated, so they are
	// polled at the next tick instead of after a full interval.
	again map[string]bool
	// failed counts the failed deliveries of an event, by repository id
	// and event key; in memory like backoff.
	failed map[string]map[string]int
	// running serializes polls of one repository: two polls would
	// otherwise read the same cursors and deliver the same events twice.
	running map[string]*sync.Mutex
}

type backoffState struct {
	failures int
	until    time.Time
}

// New returns a Poller.
func New(o Options) *Poller {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Tick <= 0 {
		o.Tick = DefaultTick
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = DefaultMaxBack
	}
	return &Poller{o: o, log: o.Logger, backoff: map[string]backoffState{}, holds: map[string]time.Time{}, again: map[string]bool{},
		failed: map[string]map[string]int{}, running: map[string]*sync.Mutex{}}
}

// Run polls due repositories every Tick until ctx ends.
func (p *Poller) Run(ctx context.Context) error {
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		if err := p.RunDue(ctx); err != nil && ctx.Err() == nil {
			p.log.Warn("poller: listing repositories failed", "err", err)
		}
		t.Reset(p.o.Tick)
	}
}

// RunDue polls every enabled repository that is due, one after the other.
// Requests stay sequential (forges ask for that), and a repository that
// is backing off is skipped rather than waited for.
func (p *Poller) RunDue(ctx context.Context) error {
	repos, err := p.o.Repos.ListRepositories(ctx, forge.RepositoryFilter{EnabledOnly: true})
	if err != nil {
		return err
	}
	def := p.defaultInterval(ctx)
	for _, r := range repos {
		if ctx.Err() != nil {
			return nil
		}
		if !p.due(r, def) {
			continue
		}
		_ = p.poll(ctx, r)
	}
	return nil
}

func (p *Poller) defaultInterval(ctx context.Context) time.Duration {
	s, ok, err := store.GetSettingAs[string](ctx, p.o.DB, store.SettingDefaultPollInterval)
	if err != nil || !ok {
		return DefaultInterval
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		p.log.Warn("poller: ignoring invalid default_poll_interval setting", "value", s)
		return DefaultInterval
	}
	return d
}

func (p *Poller) due(r forge.Repository, def time.Duration) bool {
	now := p.o.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if now.Before(p.holds[r.ConnectionID]) {
		return false
	}
	if b, ok := p.backoff[r.ID]; ok && b.failures > 0 {
		return !now.Before(b.until)
	}
	if p.again[r.ID] || r.LastPolledAt.IsZero() {
		return true
	}
	interval := r.PollInterval
	if interval <= 0 {
		interval = def
	}
	return !now.Before(r.LastPolledAt.Add(interval))
}

// PollRepository polls one repository now, whatever its schedule, and
// returns the poll's error (also recorded in last_error). The end-to-end
// tests drive polls with it; it waits for a running scheduled poll.
func (p *Poller) PollRepository(ctx context.Context, id string) error {
	r, err := p.o.Repos.GetRepository(ctx, id)
	if err != nil {
		return err
	}
	return p.poll(ctx, r)
}

// lock returns the repository's poll lock, held.
func (p *Poller) lock(id string) *sync.Mutex {
	p.mu.Lock()
	l, ok := p.running[id]
	if !ok {
		l = &sync.Mutex{}
		p.running[id] = l
	}
	p.mu.Unlock()
	l.Lock()
	return l
}

func (p *Poller) poll(ctx context.Context, r forge.Repository) error {
	ctx, cancel := context.WithTimeout(ctx, p.o.Timeout)
	defer cancel()
	defer p.lock(r.ID).Unlock()
	log := p.log.With("repository", r.Repo.FullName(), "repository_id", r.ID)

	st, err := p.loadState(ctx, r.ID)
	if err != nil {
		return p.finish(ctx, r, nil, err, log)
	}
	f, err := p.o.Forges.ForConnection(ctx, r.ConnectionID)
	if err != nil {
		return p.finish(ctx, r, nil, fmt.Errorf("connection: %w", err), log)
	}
	run := &run{p: p, r: r, f: f, st: st, log: log}
	baselining := st.Version != stateVersion
	err = run.do(ctx)
	run.settleSkips(ctx)
	if po, ok := p.o.Sink.(PollObserver); ok && err == nil && !baselining {
		run.observe(ctx, po)
	}
	// A warning is not an error: the forge answered.
	p.o.Forges.Observe(r.ConnectionID, err)
	p.mu.Lock()
	if run.truncated {
		p.again[r.ID] = true
	} else {
		delete(p.again, r.ID)
	}
	p.mu.Unlock()
	if err == nil && run.warning != "" {
		return p.finish(ctx, r, st, warning(run.warning), log)
	}
	return p.finish(ctx, r, st, err, log)
}

// finish stores the state (when there is one) together with the outcome,
// and schedules the next attempt. A warning (err set but the state fully
// advanced) is stored like an error but does not back off.
func (p *Poller) finish(ctx context.Context, r forge.Repository, st *pollState, err error, log *slog.Logger) error {
	now := p.o.Now()
	// The state must be saved even when ctx ended, or accepted events
	// would be delivered again after the restart.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	// last_error is shown to people, so it is a sentence; the raw error
	// stays in the log.
	msg := ""
	if err != nil {
		if isWarning(err) {
			msg = err.Error()
		} else {
			msg = forge.PlainError(err)
			if !errors.Is(err, context.Canceled) {
				log.Warn("poller: poll failed", "err", err)
			}
		}
	}
	if serr := p.saveState(saveCtx, r.ID, st, now, msg); serr != nil {
		log.Error("poller: saving poll state failed", "err", serr)
		if err == nil {
			err = serr
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil || (st != nil && st.Version == stateVersion && isWarning(err)) {
		delete(p.backoff, r.ID)
		return err
	}
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return err
	}
	b := p.backoff[r.ID]
	b.failures++
	if rl, ok := forge.AsRateLimit(err); ok {
		b.until = rl.RetryAt
		p.holds[r.ConnectionID] = rl.RetryAt
		log.Warn("poller: rate limited, holding the connection", "until", rl.RetryAt, "secondary", rl.Secondary)
	} else {
		base := r.PollInterval
		if base <= 0 {
			base = DefaultInterval
		}
		wait := base << min(b.failures-1, 10)
		b.until = now.Add(min(wait, p.o.MaxBackoff))
		log.Warn("poller: backing off", "failures", b.failures, "next", b.until)
	}
	p.backoff[r.ID] = b
	return err
}

type warning string

func (w warning) Error() string { return string(w) }

func isWarning(err error) bool {
	var w warning
	return errors.As(err, &w)
}

func (p *Poller) loadState(ctx context.Context, id string) (*pollState, error) {
	var raw string
	if err := p.o.DB.QueryRowContext(ctx, `SELECT poll_state FROM repositories WHERE id = ?`, id).Scan(&raw); err != nil {
		return nil, fmt.Errorf("load poll state: %w", err)
	}
	st := &pollState{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), st); err != nil {
			// A state that does not decode cannot be trusted; starting over
			// emits nothing for history, which is the safe direction.
			p.log.Warn("poller: discarding unreadable poll state", "repository_id", id, "err", err)
			st = &pollState{}
		}
	}
	if st.Version != stateVersion {
		st = &pollState{}
	}
	st.raw = raw
	return st, nil
}

// saveState writes the poller's columns. poll_state is kept when st is nil
// or marshals to what was loaded.
func (p *Poller) saveState(ctx context.Context, id string, st *pollState, now time.Time, lastError string) error {
	var raw []byte
	if st != nil {
		var err error
		if raw, err = json.Marshal(st); err != nil {
			return err
		}
	}
	if st == nil || string(raw) == st.raw {
		_, err := p.o.DB.ExecContext(ctx, `UPDATE repositories SET last_polled_at = ?, last_error = ? WHERE id = ?`,
			store.Millis(now), lastError, id)
		return err
	}
	_, err := p.o.DB.ExecContext(ctx, `UPDATE repositories SET poll_state = ?, last_polled_at = ?, last_error = ? WHERE id = ?`,
		string(raw), store.Millis(now), lastError, id)
	if err == nil {
		st.raw = string(raw)
	}
	return err
}

// run is one poll of one repository.
type run struct {
	p    *Poller
	r    forge.Repository
	f    forge.Forge
	st   *pollState
	log  *slog.Logger
	self string
	// asked are the logins a review request reaches the bot through: its
	// own and the connection's handle.
	asked     []string
	truncated bool
	warning   string
	// skips are the events a cap on automatic runs dropped in this poll.
	skips []skip
}

// warn adds a sentence to the poll's warning.
func (x *run) warn(msg string) {
	x.log.Warn("poller: " + msg)
	if x.warning != "" {
		x.warning += " "
	}
	x.warning += msg
}

// settleSkips adds the poll's skips to the warning and stores them, also for
// a poll that failed later: the skipped events do not come again.
func (x *run) settleSkips(ctx context.Context) {
	if len(x.skips) == 0 {
		return
	}
	x.warn(skipText(x.skips))
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := x.p.saveCapSkips(ctx, x.r.ID, x.skips, x.p.o.Now()); err != nil {
		x.log.Error("poller: saving the skipped triggers failed", "err", err)
	}
}

func (x *run) do(ctx context.Context) error {
	if x.st.Version != stateVersion {
		return x.baseline(ctx)
	}
	self, err := x.f.Self(ctx)
	if err != nil {
		return fmt.Errorf("bot identity: %w", err)
	}
	x.self = self.Login
	x.asked = []string{self.Login, x.f.Handle()}
	defer x.st.prune(x.p.o.Now())
	if err := x.issues(ctx); err != nil {
		return fmt.Errorf("issues: %w", err)
	}
	if err := x.pulls(ctx); err != nil {
		return fmt.Errorf("pull requests: %w", err)
	}
	if err := x.comments(ctx); err != nil {
		return fmt.Errorf("comments: %w", err)
	}
	return nil
}

// baseline is the first poll: it sets every cursor to now and remembers
// the heads of the open pull requests, so a later push to one of them is
// recognised. It emits nothing; the backlog is not the bot's business.
func (x *run) baseline(ctx context.Context) error {
	self, err := x.f.Self(ctx)
	if err != nil {
		return fmt.Errorf("bot identity: %w", err)
	}
	now := x.p.o.Now()
	pulls, truncated, err := x.f.ListOpenPulls(ctx, x.r.Repo)
	if err != nil {
		return fmt.Errorf("open pull requests: %w", err)
	}
	// Anything stamped at or before now is history, hence the +1.
	st := pollState{Version: stateVersion, Baseline: store.Millis(now) + 1}
	cursor := store.Millis(now.Add(-skew))
	st.Issues = issueStream{Cursor: cursor, Seen: map[int]issueSeen{}}
	st.Pulls = pullStream{Cursor: cursor, Seen: map[int]pullSeen{}}
	st.Comments = commentStream{Cursor: cursor}
	for _, pr := range pulls {
		st.Pulls.Seen[pr.Number] = pullSeen{Updated: store.Millis(pr.UpdatedAt), Open: true, Head: pr.HeadSHA,
			Draft: pr.Draft, Requested: requests(pr, []string{self.Login, x.f.Handle()})}
	}
	*x.st = st
	if truncated {
		x.log.Warn("poller: more open pull requests than the listing cap; pushes to the others are reported as updates the first time")
	}
	x.log.Info("poller: repository baselined", "open_pulls", len(pulls))
	return nil
}

// deliver hands events to the sink in order and stops at the first error.
// An event the sink skipped is kept for settleSkips; one that keeps
// failing is skipped after MaxRedeliveries attempts.
func (x *run) deliver(ctx context.Context, evs []forge.Event) error {
	for _, ev := range evs {
		err := x.p.o.Sink.Handle(ctx, x.r, ev)
		key := string(ev.Kind) + "|" + strconv.Itoa(ev.Subject.Number) + "|" + ev.TriggerID()
		if se, ok := errors.AsType[*forge.SkippedEvent](err); ok {
			x.p.delivered(x.r.ID, key)
			x.skips = append(x.skips, skip{ev.Subject.Number, se.Reason})
			continue
		}
		if err == nil {
			x.p.delivered(x.r.ID, key)
			continue
		}
		if _, limited := forge.AsRateLimit(err); limited || ctx.Err() != nil || x.p.failedDelivery(x.r.ID, key) < MaxRedeliveries {
			return fmt.Errorf("sink rejected %s #%d: %w", ev.Kind, ev.Subject.Number, err)
		}
		x.p.delivered(x.r.ID, key)
		x.log.Warn("poller: giving up on an event", "kind", ev.Kind, "number", ev.Subject.Number, "err", err)
		x.warn(fmt.Sprintf("An event on #%d (%s) could not be handled after %d attempts and was skipped; the server log has the details.",
			ev.Subject.Number, strings.ReplaceAll(string(ev.Kind), "_", " "), MaxRedeliveries))
	}
	return nil
}

// failedDelivery counts one more failed delivery of key and returns the
// count.
func (p *Poller) failedDelivery(repoID, key string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	m := p.failed[repoID]
	if m == nil {
		m = map[string]int{}
		p.failed[repoID] = m
	}
	m[key]++
	return m[key]
}

func (p *Poller) delivered(repoID, key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if m := p.failed[repoID]; m != nil {
		delete(m, key)
		if len(m) == 0 {
			delete(p.failed, repoID)
		}
	}
}

// observe calls the Sink's poll hook. Its outcome only ever adds to the
// warning: the events of this poll are accepted already, and the state
// that records them is saved whatever the hook says.
func (x *run) observe(ctx context.Context, po PollObserver) {
	err := po.Polled(ctx, x.r)
	if err == nil {
		return
	}
	if skip, ok := errors.AsType[*forge.SkippedEvent](err); ok {
		x.warn(skip.Reason)
	}
	if ctx.Err() == nil {
		x.log.Warn("poller: after-poll hook reported a problem; it runs again after the next poll", "err", err)
	}
}

// skippedItems warns about items the forge left out of a listing because
// a single one was too large to read.
func (x *run) skippedItems(n int, what string) {
	if n > 0 {
		x.warn(fmt.Sprintf("%d %s too large to read were skipped.", n, what))
	}
}

func (x *run) issues(ctx context.Context) error {
	s := &x.st.Issues
	page, err := x.f.ListChangedIssues(ctx, x.r.Repo, forge.PollQuery{Since: time.UnixMilli(s.Cursor), ETag: s.ETag})
	if err != nil || page.NotModified {
		return err
	}
	if s.Seen == nil {
		s.Seen = map[int]issueSeen{}
	}
	for _, is := range page.Items {
		evs, seen, dup := issueEvents(x.st, x.r.Repo, is, x.asked)
		if !dup {
			if err := x.deliver(ctx, evs); err != nil {
				// The next poll must list again from here, not get a 304.
				s.ETag = ""
				return err
			}
			s.Seen[is.Number] = seen
		}
		s.Cursor = max(s.Cursor, store.Millis(is.UpdatedAt))
	}
	s.ETag = page.ETag
	x.truncated = x.truncated || page.Truncated
	x.skippedItems(page.Skipped, "issues")
	return nil
}

func (x *run) pulls(ctx context.Context) error {
	s := &x.st.Pulls
	page, err := x.f.ListChangedPulls(ctx, x.r.Repo, forge.PollQuery{Since: time.UnixMilli(s.Cursor), ETag: s.ETag})
	if err != nil || page.NotModified {
		return err
	}
	if s.Seen == nil {
		s.Seen = map[int]pullSeen{}
	}
	for _, pr := range page.Items {
		evs, seen, dup := pullEvents(x.st, x.r.Repo, pr, x.asked)
		if !dup {
			if err := x.deliver(ctx, evs); err != nil {
				s.ETag = ""
				return err
			}
			s.Seen[pr.Number] = seen
		}
		s.Cursor = max(s.Cursor, store.Millis(pr.UpdatedAt))
	}
	s.ETag = page.ETag
	if page.Truncated {
		// Pull requests are listed newest first, so the cap cut off the
		// oldest changes and the next poll cannot reach them.
		x.warn("The pull request listing hit the page cap; some older changes may have been missed.")
	}
	x.skippedItems(page.Skipped, "pull requests")
	return nil
}

func (x *run) comments(ctx context.Context) error {
	s := &x.st.Comments
	page, err := x.f.ListComments(ctx, x.r.Repo, forge.PollQuery{Since: time.UnixMilli(s.Cursor), ETag: s.ETag})
	if err != nil || page.NotModified {
		return err
	}
	// commentEvent compares against LastID as it was when the poll began:
	// the listing is ordered by update time, so an older new comment that
	// was edited comes after a newer one, and raising LastID inside the
	// loop would take it for an edit and lose it. A failed delivery keeps
	// the old LastID, so the comments after the cursor are judged the same
	// way when they are listed again.
	maxID := s.LastID
	for _, c := range page.Items {
		if ev, ok := commentEvent(x.st, x.r.Repo, c, x.self); ok {
			if err := x.deliver(ctx, []forge.Event{ev}); err != nil {
				s.ETag = ""
				return err
			}
		}
		maxID = max(maxID, c.ID)
		s.Cursor = max(s.Cursor, store.Millis(c.UpdatedAt))
	}
	s.LastID = maxID
	s.ETag = page.ETag
	x.truncated = x.truncated || page.Truncated
	x.skippedItems(page.Skipped, "comments")
	return nil
}
