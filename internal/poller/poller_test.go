package poller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

var repoA = forge.Repo{Owner: "oak", Name: "app"}

type recSink struct {
	mu     sync.Mutex
	events []forge.Event
	fail   error
	// failIf, when set, decides per event.
	failIf func(forge.Event) error
	// before, when set, runs before an event is recorded, outside mu.
	before func(forge.Event)
}

func (s *recSink) Handle(_ context.Context, _ forge.Repository, ev forge.Event) error {
	s.mu.Lock()
	before := s.before
	s.mu.Unlock()
	if before != nil {
		before(ev)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return s.fail
	}
	if s.failIf != nil {
		if err := s.failIf(ev); err != nil {
			return err
		}
	}
	s.events = append(s.events, ev)
	return nil
}

// take returns and clears the received events.
func (s *recSink) take() []forge.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.events
	s.events = nil
	return out
}

func kinds(evs []forge.Event) []forge.EventKind {
	out := make([]forge.EventKind, 0, len(evs))
	for _, e := range evs {
		out = append(out, e.Kind)
	}
	return out
}

type env struct {
	db    *store.DB
	repos *forge.Store
	fake  *forgetest.Fake
	sink  *recSink
	p     *Poller
	repo  forge.Repository
	// factory is the one e.p polls through; it holds the connection's
	// last error.
	factory *forge.Factory
}

func setup(t *testing.T) *env {
	t.Helper()
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := store.NewSecretBox(bytes.Repeat([]byte{7}, store.SecretKeyLen))
	if err != nil {
		t.Fatal(err)
	}
	fs := forge.NewStore(db, box)
	fake := forgetest.New("oak-bot[bot]")
	fake.AddRepo(repoA)
	e := &env{db: db, repos: fs, fake: fake, sink: &recSink{}}
	e.repo = e.addRepo(t, "gh", repoA)
	e.p = e.newPoller()
	return e
}

func (e *env) addRepo(t *testing.T, conn string, r forge.Repo) forge.Repository {
	t.Helper()
	c, err := e.repos.CreateConnection(t.Context(), forge.ConnectionInput{Name: conn, Kind: forgetest.Kind,
		BaseURL: "https://forge.example/api", Secret: []byte("key")})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := e.repos.CreateRepository(t.Context(), forge.Repository{ConnectionID: c.ID, Repo: r, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

func (e *env) newPoller() *Poller {
	factory := forge.NewFactory(e.repos, nil, nil, forgetest.Driver(e.fake))
	e.factory = factory
	return New(Options{DB: e.db, Repos: e.repos, Forges: factory, Sink: e.sink, Now: e.fake.Now,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
}

func (e *env) poll(t *testing.T) []forge.Event {
	t.Helper()
	if err := e.p.PollRepository(t.Context(), e.repo.ID); err != nil {
		t.Fatalf("poll: %v", err)
	}
	return e.sink.take()
}

func TestFirstPollEmitsNothing(t *testing.T) {
	e := setup(t)
	e.fake.AddIssue(repoA, "alice", "old bug", "")
	pr := e.fake.AddPull(repoA, forge.PullRequest{Title: "old", Author: forge.User{Login: "bob"}})
	e.fake.AddComment(repoA, forge.PullSubject(pr.Number), "carol", "/oak review")

	if evs := e.poll(t); len(evs) != 0 {
		t.Fatalf("first poll emitted %v", kinds(evs))
	}
	e.fake.Advance(time.Minute)
	if evs := e.poll(t); len(evs) != 0 {
		t.Fatalf("second poll without changes emitted %v", kinds(evs))
	}
}

func TestEvents(t *testing.T) {
	e := setup(t)
	old := e.fake.AddPull(repoA, forge.PullRequest{Title: "before", Author: forge.User{Login: "bob"}, HeadSHA: "a1"})
	oldIssue := e.fake.AddIssue(repoA, "alice", "before", "")
	e.poll(t)

	tests := []struct {
		name   string
		change func()
		want   []forge.EventKind
		check  func(t *testing.T, evs []forge.Event)
	}{
		{"new issue", func() { e.fake.AddIssue(repoA, "alice", "crash", "it crashes") },
			[]forge.EventKind{forge.EventIssueOpened}, nil},
		{"new pull", func() { e.fake.AddPull(repoA, forge.PullRequest{Title: "fix", HeadSHA: "b1"}) },
			[]forge.EventKind{forge.EventPullOpened}, nil},
		{"push to a pull from before the baseline", func() { e.fake.PushPull(repoA, old.Number, "a2") },
			[]forge.EventKind{forge.EventPullHeadChanged}, func(t *testing.T, evs []forge.Event) {
				if evs[0].PreviousHeadSHA != "a1" || evs[0].Pull.HeadSHA != "a2" {
					t.Errorf("head change %q -> %q", evs[0].PreviousHeadSHA, evs[0].Pull.HeadSHA)
				}
			}},
		{"review requested from the bot", func() {
			e.fake.UpdatePull(repoA, old.Number, func(p *forge.PullRequest) { p.RequestedReviewers = []string{"Oak-Bot[bot]"} })
		}, []forge.EventKind{forge.EventPullReviewRequested}, nil},
		{"review requested from the handle", func() {
			e.fake.SetHandle("OakAssistant")
			p := e.fake.AddPull(repoA, forge.PullRequest{Title: "handle", HeadSHA: "d1"})
			e.poll(t)
			e.fake.UpdatePull(repoA, p.Number, func(p *forge.PullRequest) { p.RequestedReviewers = []string{"oakassistant"} })
		}, []forge.EventKind{forge.EventPullReviewRequested}, nil},
		{"review requested from someone else", func() {
			e.fake.UpdatePull(repoA, old.Number, func(p *forge.PullRequest) { p.RequestedReviewers = []string{"dave"} })
		}, []forge.EventKind{forge.EventPullUpdated}, nil},
		{"comment", func() { e.fake.AddComment(repoA, forge.IssueSubject(oldIssue.Number), "carol", "/oak triage") },
			[]forge.EventKind{forge.EventCommentCreated}, func(t *testing.T, evs []forge.Event) {
				if c := evs[0].Comment; c == nil || c.Body != "/oak triage" || evs[0].Subject != forge.IssueSubject(oldIssue.Number) {
					t.Errorf("comment event %+v", evs[0])
				}
			}},
		{"bot comment ignored", func() {
			if _, err := e.fake.UpsertComment(t.Context(), repoA, forge.IssueSubject(oldIssue.Number), "oakassistant:triage", "/oak triage"); err != nil {
				t.Fatal(err)
			}
		}, nil, nil},
		{"comment edit ignored", func() {
			c := e.fake.Comments(repoA, forge.IssueSubject(oldIssue.Number))[0]
			e.fake.EditComment(repoA, c.ID, "edited")
		}, nil, nil},
		{"close issue", func() {
			e.fake.UpdateIssue(repoA, oldIssue.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
		}, []forge.EventKind{forge.EventIssueClosed}, nil},
		{"reopen issue", func() {
			e.fake.UpdateIssue(repoA, oldIssue.Number, func(i *forge.Issue) { i.State = forge.StateOpen })
		}, []forge.EventKind{forge.EventIssueReopened}, nil},
		{"ready for review", func() {
			p := e.fake.AddPull(repoA, forge.PullRequest{Draft: true, HeadSHA: "c1"})
			e.poll(t)
			e.fake.UpdatePull(repoA, p.Number, func(p *forge.PullRequest) { p.Draft = false })
		}, []forge.EventKind{forge.EventPullReadyForReview}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.change()
			evs := e.poll(t)
			if !slices.Equal(kinds(evs), tt.want) {
				t.Fatalf("events %v, want %v", kinds(evs), tt.want)
			}
			if tt.check != nil {
				tt.check(t, evs)
			}
			if again := e.poll(t); len(again) != 0 {
				t.Fatalf("repeated poll emitted %v", kinds(again))
			}
		})
	}
}

func TestCursorAdvancesOnlyAfterSinkAccepts(t *testing.T) {
	e := setup(t)
	e.poll(t)
	e.fake.AddIssue(repoA, "alice", "one", "")
	e.fake.AddIssue(repoA, "alice", "two", "")

	e.sink.fail = errors.New("queue full")
	if err := e.p.PollRepository(t.Context(), e.repo.ID); err == nil {
		t.Fatal("poll succeeded although the sink failed")
	}
	r, err := e.repos.GetRepository(t.Context(), e.repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.LastError == "" || r.LastPolledAt.IsZero() {
		t.Fatalf("last_error %q, last_polled_at %v", r.LastError, r.LastPolledAt)
	}

	e.sink.fail = nil
	evs := e.poll(t)
	if len(evs) != 2 || evs[0].Issue.Title != "one" || evs[1].Issue.Title != "two" {
		t.Fatalf("after recovery got %v", kinds(evs))
	}
	if r, _ := e.repos.GetRepository(t.Context(), e.repo.ID); r.LastError != "" {
		t.Fatalf("last_error not cleared: %q", r.LastError)
	}
	if again := e.poll(t); len(again) != 0 {
		t.Fatalf("re-emitted %v", kinds(again))
	}
}

// A sink that fails halfway keeps what it accepted: only the rest comes
// again.
func TestPartialProgressIsKept(t *testing.T) {
	e := setup(t)
	e.poll(t)
	e.fake.AddIssue(repoA, "alice", "one", "")
	e.fake.AddIssue(repoA, "alice", "two", "")
	failing := &failAfter{n: 1, inner: e.sink}
	e.p.o.Sink = failing
	if err := e.p.PollRepository(t.Context(), e.repo.ID); err == nil {
		t.Fatal("want an error")
	}
	if evs := e.sink.take(); len(evs) != 1 || evs[0].Issue.Title != "one" {
		t.Fatalf("first attempt delivered %v", kinds(evs))
	}
	e.p.o.Sink = e.sink
	if evs := e.poll(t); len(evs) != 1 || evs[0].Issue.Title != "two" {
		t.Fatalf("second attempt delivered %v", kinds(evs))
	}
}

type failAfter struct {
	n     int
	inner Sink
}

func (f *failAfter) Handle(ctx context.Context, r forge.Repository, ev forge.Event) error {
	if f.n == 0 {
		return errors.New("full")
	}
	f.n--
	return f.inner.Handle(ctx, r, ev)
}

func TestRestartDoesNotReemit(t *testing.T) {
	e := setup(t)
	e.poll(t)
	pr := e.fake.AddPull(repoA, forge.PullRequest{HeadSHA: "x1"})
	e.fake.AddComment(repoA, forge.PullSubject(pr.Number), "carol", "hello")
	if evs := e.poll(t); len(evs) != 2 {
		t.Fatalf("events %v", kinds(evs))
	}
	e.p = e.newPoller()
	if evs := e.poll(t); len(evs) != 0 {
		t.Fatalf("restarted poller re-emitted %v", kinds(evs))
	}
	e.fake.PushPull(repoA, pr.Number, "x2")
	if evs := e.poll(t); !slices.Equal(kinds(evs), []forge.EventKind{forge.EventPullHeadChanged}) {
		t.Fatalf("after restart and push: %v", kinds(evs))
	}
}

func TestNotModifiedIsUsed(t *testing.T) {
	e := setup(t)
	e.poll(t)
	e.fake.AddIssue(repoA, "alice", "x", "")
	e.poll(t)
	e.poll(t) // cursor moved during the previous poll; this one stores the ETag for it
	e.poll(t)
	for _, m := range []string{"ListChangedIssues", "ListChangedPulls", "ListComments"} {
		if e.fake.NotModified(m) == 0 {
			t.Errorf("%s never answered not-modified", m)
		}
	}
}

func TestRateLimitBacksOffWithoutBlockingOthers(t *testing.T) {
	e := setup(t)
	other := forge.Repo{Owner: "oak", Name: "other"}
	e.fake.AddRepo(other)
	otherRepo := e.addRepo(t, "gh2", other)
	ctx := t.Context()
	if err := e.p.RunDue(ctx); err != nil { // baseline both
		t.Fatal(err)
	}
	e.fake.Advance(2 * time.Minute)
	e.fake.AddIssue(repoA, "alice", "a", "")
	e.fake.AddIssue(other, "alice", "b", "")

	retry := e.fake.Now().Add(10 * time.Minute)
	e.fake.FailNext("Self", &forge.RateLimitError{RetryAt: retry})
	if err := e.p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	evs := e.sink.take()
	if len(evs) != 1 || evs[0].Issue.Title != "b" {
		// RunDue polls in owner/name order: app first (rate limited), then other.
		t.Fatalf("events %v", kinds(evs))
	}
	_ = otherRepo

	e.fake.Advance(5 * time.Minute)
	if err := e.p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if evs := e.sink.take(); len(evs) != 0 {
		t.Fatalf("polled during the hold: %v", kinds(evs))
	}
	e.fake.Advance(6 * time.Minute)
	if err := e.p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if evs := e.sink.take(); len(evs) != 1 || evs[0].Issue.Title != "a" {
		t.Fatalf("after the hold: %v", kinds(evs))
	}
}

func TestErrorBacksOff(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	if err := e.p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	e.fake.Advance(2 * time.Minute)
	e.fake.FailNext("ListChangedIssues", errors.New("boom"))
	e.fake.FailNext("ListChangedIssues", errors.New("boom"))
	before := e.fake.Calls("ListChangedIssues")
	for range 3 {
		if err := e.p.RunDue(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.fake.Calls("ListChangedIssues") - before; got != 1 {
		t.Fatalf("polled %d times without waiting for the back-off", got)
	}
	e.fake.Advance(61 * time.Second)
	if err := e.p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.fake.Calls("ListChangedIssues") - before; got != 2 {
		t.Fatalf("calls after first back-off = %d", got)
	}
	// Second failure doubles the wait.
	e.fake.Advance(61 * time.Second)
	if err := e.p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.fake.Calls("ListChangedIssues") - before; got != 2 {
		t.Fatalf("back-off did not grow: %d calls", got)
	}
	e.fake.Advance(60 * time.Second)
	if err := e.p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.repos.GetRepository(ctx, e.repo.ID); r.LastError != "" {
		t.Fatalf("recovered poll kept last_error %q", r.LastError)
	}
}

func TestIntervalAndDisabled(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	if err := store.PutSetting(ctx, e.db, store.SettingDefaultPollInterval, "5m"); err != nil {
		t.Fatal(err)
	}
	if err := e.p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	calls := e.fake.Calls("Self")
	e.fake.Advance(4 * time.Minute)
	_ = e.p.RunDue(ctx)
	if e.fake.Calls("Self") != calls {
		t.Fatal("polled before the default interval passed")
	}
	e.fake.Advance(2 * time.Minute)
	_ = e.p.RunDue(ctx)
	if e.fake.Calls("Self") != calls+1 {
		t.Fatal("not polled after the default interval")
	}

	off := false
	if _, err := e.repos.UpdateRepository(ctx, e.repo.ID, forge.RepositoryPatch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	e.fake.Advance(time.Hour)
	_ = e.p.RunDue(ctx)
	if e.fake.Calls("Self") != calls+1 {
		t.Fatal("disabled repository was polled")
	}
}

func TestPullTruncationIsSurfaced(t *testing.T) {
	e := setup(t)
	e.poll(t)
	for range 3 {
		e.fake.AddPull(repoA, forge.PullRequest{})
	}
	e.fake.MaxItems = 2
	if err := e.p.PollRepository(t.Context(), e.repo.ID); !isWarning(err) {
		t.Fatalf("err = %v, want a truncation warning", err)
	}
	r, _ := e.repos.GetRepository(t.Context(), e.repo.ID)
	if r.LastError == "" {
		t.Fatal("truncation not recorded in last_error")
	}
}

// last_error and the connection's last error are shown to people, so a
// failed poll leaves a sentence, never the forge's or the transport's words.
func TestPollErrorsArePlain(t *testing.T) {
	const raw = "GET https://api.github.com/repos/oak/app/issues?access_token=ghs_SECRET: HTTP 500: boom"
	retry := time.Date(2030, 1, 2, 15, 4, 0, 0, time.UTC)
	tests := []struct {
		name       string
		err        error
		want       string
		connection string // substring of the connection's last error, "" for none
	}{
		{"credentials", fmt.Errorf("%s: %w", raw, forge.ErrUnauthorized), "rejected the account's credentials", "rejected the account's credentials"},
		{"suspended", fmt.Errorf("%s: %w", raw, forge.ErrSuspended), "suspended", "suspended"},
		{"not installed", fmt.Errorf("%s: %w", raw, forge.ErrNotInstalled), "not installed on the owner", ""},
		{"not found", fmt.Errorf("%s: %w", raw, forge.ErrNotFound), "not found or the account cannot access", ""},
		{"rate limited", &forge.RateLimitError{RetryAt: retry}, "until 2030-01-02 15:04 UTC", ""},
		{"unreachable", &url.Error{Op: "Get", URL: "https://api.github.com/x?access_token=ghs_SECRET", Err: errors.New("no such host")}, "could not be reached", ""},
		{"anything else", errors.New(raw), "unexpected reason", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := setup(t)
			e.fake.FailNext("Self", tt.err)
			if err := e.p.PollRepository(t.Context(), e.repo.ID); err == nil {
				t.Fatal("poll succeeded")
			}
			r, err := e.repos.GetRepository(t.Context(), e.repo.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(r.LastError, tt.want) {
				t.Fatalf("last_error = %q, want it to contain %q", r.LastError, tt.want)
			}
			conn := e.factory.LastError(e.repo.ConnectionID)
			if (tt.connection == "") != (conn == "") || !strings.Contains(conn, tt.connection) {
				t.Fatalf("connection last error = %q, want %q", conn, tt.connection)
			}
			for _, got := range []string{r.LastError, conn} {
				for _, leak := range []string{"ghs_SECRET", "https://", "HTTP 500", "boom", "forge:"} {
					if strings.Contains(got, leak) {
						t.Fatalf("%q leaks %q", got, leak)
					}
				}
			}

			// The next poll that works clears both.
			if err := e.p.PollRepository(t.Context(), e.repo.ID); err != nil {
				t.Fatal(err)
			}
			r, _ = e.repos.GetRepository(t.Context(), e.repo.ID)
			if r.LastError != "" || e.factory.LastError(e.repo.ConnectionID) != "" {
				t.Fatalf("not cleared: repository %q, connection %q", r.LastError, e.factory.LastError(e.repo.ConnectionID))
			}
		})
	}
}

// A rejected sink is the server's own failure, whatever words it used.
func TestSinkErrorIsPlain(t *testing.T) {
	e := setup(t)
	e.poll(t)
	e.fake.AddIssue(repoA, "alice", "one", "")
	e.sink.fail = errors.New("sqlite: database is locked (token ghs_SECRET)")
	if err := e.p.PollRepository(t.Context(), e.repo.ID); err == nil {
		t.Fatal("poll succeeded")
	}
	r, _ := e.repos.GetRepository(t.Context(), e.repo.ID)
	if r.LastError == "" || strings.Contains(r.LastError, "sqlite") || strings.Contains(r.LastError, "ghs_SECRET") {
		t.Fatalf("last_error = %q", r.LastError)
	}
	if conn := e.factory.LastError(e.repo.ConnectionID); conn != "" {
		t.Fatalf("a sink failure blamed the connection: %q", conn)
	}
}

// TestEditedOlderCommentIsStillNew: comments are listed by update time,
// so a new comment edited after a newer one comes second. It must still
// count as new.
func TestEditedOlderCommentIsStillNew(t *testing.T) {
	e := setup(t)
	e.poll(t)
	n := e.fake.AddIssue(repoA, "alice", "bug", "").Number
	e.poll(t)
	older := e.fake.AddComment(repoA, forge.IssueSubject(n), "bob", "/oak triage")
	newer := e.fake.AddComment(repoA, forge.IssueSubject(n), "carol", "me too")
	e.fake.EditComment(repoA, older.ID, "/oak triage please")
	var got []int64
	for _, ev := range e.poll(t) {
		if ev.Kind == forge.EventCommentCreated {
			got = append(got, ev.Comment.ID)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, []int64{older.ID, newer.ID}) {
		t.Fatalf("comment events for %v, want %v and %v", got, older.ID, newer.ID)
	}
	e.fake.EditComment(repoA, newer.ID, "me too, edited")
	for _, ev := range e.poll(t) {
		if ev.Kind == forge.EventCommentCreated {
			t.Errorf("an edit was reported as new: %d", ev.Comment.ID)
		}
	}
}

// TestFailingEventIsSkippedAfterRedeliveries: one event the sink keeps
// failing on must not stop the stream for good.
func TestFailingEventIsSkippedAfterRedeliveries(t *testing.T) {
	e := setup(t)
	e.poll(t)
	e.fake.AddIssue(repoA, "alice", "poison", "")
	e.fake.AddIssue(repoA, "alice", "fine", "")
	e.sink.failIf = func(ev forge.Event) error {
		if ev.Issue != nil && ev.Issue.Title == "poison" {
			return errors.New("cannot handle")
		}
		return nil
	}
	for i := range MaxRedeliveries - 1 {
		if err := e.p.PollRepository(t.Context(), e.repo.ID); err == nil {
			t.Fatalf("poll %d succeeded", i)
		}
		if evs := e.sink.take(); len(evs) != 0 {
			t.Fatalf("poll %d delivered %v past the failing event", i, kinds(evs))
		}
	}
	err := e.p.PollRepository(t.Context(), e.repo.ID)
	if !isWarning(err) {
		t.Fatalf("last attempt: %v, want a warning", err)
	}
	evs := e.sink.take()
	if len(evs) != 1 || evs[0].Issue.Title != "fine" {
		t.Fatalf("after skipping got %v", kinds(evs))
	}
	r, _ := e.repos.GetRepository(t.Context(), e.repo.ID)
	if !strings.Contains(r.LastError, "could not be handled after 5 attempts") {
		t.Errorf("last_error = %q", r.LastError)
	}
	if again := e.poll(t); len(again) != 0 {
		t.Errorf("re-emitted %v", kinds(again))
	}
}

func TestSkippedEventIsAWarning(t *testing.T) {
	e := setup(t)
	e.poll(t)
	e.fake.AddIssue(repoA, "mallory", "spam", "")
	e.sink.failIf = func(forge.Event) error { return &forge.SkippedEvent{Reason: "Too many automatic jobs."} }
	if err := e.p.PollRepository(t.Context(), e.repo.ID); !isWarning(err) {
		t.Fatalf("poll = %v, want a warning", err)
	}
	if r, _ := e.repos.GetRepository(t.Context(), e.repo.ID); r.LastError != "Too many automatic jobs." {
		t.Errorf("last_error = %q", r.LastError)
	}
	e.sink.failIf = nil
	if again := e.poll(t); len(again) != 0 {
		t.Errorf("a skipped event came again: %v", kinds(again))
	}
}

// TestPollsOfOneRepositoryAreSerialized: a manual poll (the setup
// checklist) while the loop polls must not deliver the same events again.
func TestPollsOfOneRepositoryAreSerialized(t *testing.T) {
	e := setup(t)
	e.poll(t)
	e.fake.AddIssue(repoA, "alice", "once", "")
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.sink.before = func(forge.Event) {
		once.Do(func() {
			close(started)
			<-release
		})
	}
	var wg sync.WaitGroup
	wg.Go(func() { _ = e.p.PollRepository(t.Context(), e.repo.ID) })
	<-started
	wg.Go(func() { _ = e.p.PollRepository(t.Context(), e.repo.ID) })
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if evs := e.sink.take(); len(evs) != 1 {
		t.Fatalf("delivered %v, want the issue once", kinds(evs))
	}
}

// The next good poll clears last_error but keeps the skips.
func TestCapSkipsOutliveThePoll(t *testing.T) {
	e := setup(t)
	e.poll(t)
	stored := func() (CapSkips, bool) {
		t.Helper()
		all, err := ListCapSkips(t.Context(), e.p.o.DB)
		if err != nil {
			t.Fatal(err)
		}
		c, ok := all[e.repo.ID]
		return c, ok
	}
	if c, ok := stored(); ok {
		t.Fatalf("skips before any = %+v", c)
	}
	for range 12 {
		e.fake.AddIssue(repoA, "mallory", "spam", "")
	}
	e.sink.failIf = func(ev forge.Event) error {
		return &forge.SkippedEvent{Reason: fmt.Sprintf("Too many runs, #%d was skipped.", ev.Subject.Number)}
	}
	if err := e.p.PollRepository(t.Context(), e.repo.ID); !isWarning(err) {
		t.Fatalf("poll = %v, want a warning", err)
	}
	r, _ := e.repos.GetRepository(t.Context(), e.repo.ID)
	first, ok := stored()
	if !ok || first.Count != 12 || first.At == 0 || first.Text != r.LastError ||
		!strings.Contains(first.Text, "12 triggers were skipped") || !strings.Contains(first.Text, "and 2 more") ||
		strings.Count(first.Text, "Too many runs") != 1 {
		t.Fatalf("skips = %+v, last_error %q", first, r.LastError)
	}
	e.sink.failIf = nil
	e.poll(t)
	if r, _ := e.repos.GetRepository(t.Context(), e.repo.ID); r.LastError != "" {
		t.Errorf("last_error after a good poll = %q", r.LastError)
	}
	if c, _ := stored(); c != first {
		t.Errorf("skips after a good poll = %+v, want %+v", c, first)
	}
}
