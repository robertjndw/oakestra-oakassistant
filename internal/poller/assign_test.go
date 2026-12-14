package poller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

func assign(logins ...string) func(*forge.Issue) {
	return func(i *forge.Issue) { i.Assignees = logins }
}

func TestIssueAssignedEvent(t *testing.T) {
	e := setup(t)
	e.fake.SetHandle("OakAssistant")
	old := e.fake.AddIssue(repoA, "alice", "from before the baseline", "")
	seen := e.fake.AddIssue(repoA, "alice", "seen since", "")
	e.poll(t)
	e.fake.UpdateIssue(repoA, seen.Number, func(i *forge.Issue) { i.Title = "seen since, edited" })
	e.poll(t)

	updated, assigned := forge.EventIssueUpdated, forge.EventIssueAssigned
	tests := []struct {
		name   string
		change func()
		want   []forge.EventKind
	}{
		// The usual way to hand an old issue over: it was not touched since
		// the baseline, so the bot can only just have been assigned (or
		// before the repository was watched).
		{"old issue assigned to the bot", func() { e.fake.UpdateIssue(repoA, old.Number, assign("oak-bot[bot]")) },
			[]forge.EventKind{updated, assigned}},
		{"new issue opened with the handle assigned", func() {
			is := e.fake.AddIssue(repoA, "carol", "new", "")
			e.fake.UpdateIssue(repoA, is.Number, assign("dave", "oakassistant"))
		}, []forge.EventKind{forge.EventIssueOpened, assigned}},
		{"seen issue assigned to the handle", func() { e.fake.UpdateIssue(repoA, seen.Number, assign("OAKASSISTANT")) },
			[]forge.EventKind{updated, assigned}},
		{"edit while assigned", func() {
			e.fake.UpdateIssue(repoA, seen.Number, func(i *forge.Issue) { i.Body = "more detail" })
		}, []forge.EventKind{updated}},
		{"someone else added", func() { e.fake.UpdateIssue(repoA, seen.Number, assign("OAKASSISTANT", "erin")) },
			[]forge.EventKind{updated}},
		{"unassigned", func() { e.fake.UpdateIssue(repoA, seen.Number, assign("erin")) },
			[]forge.EventKind{updated}},
		{"assigned again", func() { e.fake.UpdateIssue(repoA, seen.Number, assign("erin", "oak-bot[bot]")) },
			[]forge.EventKind{updated, assigned}},
		{"someone else only", func() {
			is := e.fake.AddIssue(repoA, "carol", "other", "")
			e.fake.UpdateIssue(repoA, is.Number, assign("dave"))
		}, []forge.EventKind{forge.EventIssueOpened}},
		{"closed issue", func() {
			e.fake.UpdateIssue(repoA, old.Number, func(i *forge.Issue) { i.State, i.Assignees = forge.StateClosed, nil })
			e.poll(t)
			e.fake.UpdateIssue(repoA, old.Number, assign("oak-bot[bot]"))
		}, []forge.EventKind{updated}},
		{"reopened while assigned", func() {
			e.fake.UpdateIssue(repoA, old.Number, func(i *forge.Issue) { i.State = forge.StateOpen })
		}, []forge.EventKind{forge.EventIssueReopened}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.change()
			evs := e.poll(t)
			if !slices.Equal(kinds(evs), tt.want) {
				t.Fatalf("events %v, want %v", kinds(evs), tt.want)
			}
			if len(evs) == 2 && (evs[1].Issue == nil || evs[1].Subject != evs[0].Subject) {
				t.Errorf("assigned event %+v", evs[1])
			}
			if again := e.poll(t); len(again) != 0 {
				t.Fatalf("repeated poll emitted %v", kinds(again))
			}
		})
	}
}

// TestIssueAssignedAfterUpgrade covers poll states saved before
// assignments were tracked: their entries lack the flag, which must not
// read as "not assigned".
func TestIssueAssignedAfterUpgrade(t *testing.T) {
	e := setup(t)
	e.poll(t)
	is := e.fake.AddIssue(repoA, "alice", "assigned long ago", "")
	e.fake.UpdateIssue(repoA, is.Number, assign("oak-bot[bot]"))
	other := e.fake.AddIssue(repoA, "alice", "not assigned", "")
	e.poll(t)
	downgrade(t, e)

	if evs := e.poll(t); len(evs) != 0 {
		t.Fatalf("the first poll after the upgrade emitted %v", kinds(evs))
	}
	st := e.state(t)
	if !st.Issues.Assignees || !st.Issues.Seen[is.Number].Legacy {
		t.Fatalf("state not upgraded in place: %+v", st.Issues)
	}
	if st.Baseline == 0 || st.Issues.Cursor == 0 {
		t.Fatal("the upgrade reset the state")
	}

	e.fake.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Title = "edited" })
	e.fake.UpdateIssue(repoA, other.Number, assign("oak-bot[bot]"))
	evs := e.poll(t)
	want := []forge.EventKind{forge.EventIssueUpdated, forge.EventIssueUpdated}
	if !slices.Equal(kinds(evs), want) {
		t.Fatalf("legacy entries fired: %v, want %v", kinds(evs), want)
	}
	if st := e.state(t); st.Issues.Seen[is.Number].Legacy || !st.Issues.Seen[is.Number].Assigned {
		t.Errorf("entry after its first sighting = %+v", st.Issues.Seen[is.Number])
	}

	// From here on the entry is tracked like any other.
	e.fake.UpdateIssue(repoA, other.Number, assign())
	e.poll(t)
	e.fake.UpdateIssue(repoA, other.Number, assign("oak-bot[bot]"))
	if evs := e.poll(t); !slices.Equal(kinds(evs), []forge.EventKind{forge.EventIssueUpdated, forge.EventIssueAssigned}) {
		t.Fatalf("events %v", kinds(evs))
	}
}

// downgrade rewrites the stored poll state as the previous version saved
// it: no assignee flags anywhere.
func downgrade(t *testing.T, e *env) {
	t.Helper()
	st := e.state(t)
	// The flags are omitempty, so clearing them leaves the document the
	// previous version wrote.
	st.Issues.Assignees = false
	for n, s := range st.Issues.Seen {
		st.Issues.Seen[n] = issueSeen{Updated: s.Updated, Open: s.Open}
	}
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"a":`) || strings.Contains(string(b), `"l":`) {
		t.Fatalf("downgraded state still has flags: %s", b)
	}
	if _, err := e.db.ExecContext(t.Context(), `UPDATE repositories SET poll_state = ? WHERE id = ?`, string(b), e.repo.ID); err != nil {
		t.Fatal(err)
	}
}

func (e *env) state(t *testing.T) *pollState {
	t.Helper()
	st, err := e.p.loadState(t.Context(), e.repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// obsSink is a recSink with the after-poll hook.
type obsSink struct {
	*recSink
	mu    sync.Mutex
	calls int
	err   error
}

func (s *obsSink) Polled(context.Context, forge.Repository) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return s.err
}

func (s *obsSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func observed(t *testing.T) (*env, *obsSink) {
	t.Helper()
	e := setup(t)
	s := &obsSink{recSink: e.sink}
	e.p.o.Sink = s
	return e, s
}

func TestPollObserver(t *testing.T) {
	e, s := observed(t)
	e.poll(t)
	if n := s.count(); n != 0 {
		t.Fatalf("hook called %d times on the baseline poll", n)
	}
	e.poll(t)
	if n := s.count(); n != 1 {
		t.Fatalf("hook called %d times after a poll without changes, want 1", n)
	}
	e.fake.AddIssue(repoA, "alice", "new", "")
	if evs := e.poll(t); len(evs) != 1 || s.count() != 2 {
		t.Fatalf("events %v, hook calls %d", kinds(evs), s.count())
	}

	e.fake.FailNext("ListChangedIssues", errors.New("boom"))
	if err := e.p.PollRepository(t.Context(), e.repo.ID); err == nil {
		t.Fatal("the failing poll succeeded")
	}
	if n := s.count(); n != 2 {
		t.Errorf("hook called after a failed poll (%d calls)", n)
	}
}

func TestPollObserverErrors(t *testing.T) {
	skip := &forge.SkippedEvent{Reason: "Too many automatic jobs."}
	tests := []struct {
		name        string
		err         error
		wantWarning string
	}{
		{"transient error is only logged", fmt.Errorf("fix_issue watch: %w", forge.ErrUnavailable), ""},
		{"skip is a warning", skip, skip.Reason},
		{"skip joined with an error is a warning", errors.Join(fmt.Errorf("x: %w", forge.ErrUnavailable), skip), skip.Reason},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, s := observed(t)
			e.poll(t)
			s.err = tt.err
			e.fake.AddIssue(repoA, "alice", "new", "")
			err := e.p.PollRepository(t.Context(), e.repo.ID)
			if tt.wantWarning == "" && err != nil || tt.wantWarning != "" && !isWarning(err) {
				t.Fatalf("poll = %v", err)
			}
			if r, _ := e.repos.GetRepository(t.Context(), e.repo.ID); r.LastError != tt.wantWarning {
				t.Errorf("last_error = %q, want %q", r.LastError, tt.wantWarning)
			}
			// The events were accepted whatever the hook said: they do not
			// come again, and the repository is not backing off.
			if evs := e.sink.take(); len(evs) != 1 {
				t.Fatalf("events %v", kinds(evs))
			}
			s.err = nil
			if evs := e.poll(t); len(evs) != 0 {
				t.Errorf("events came again: %v", kinds(evs))
			}
			e.p.mu.Lock()
			backoff := len(e.p.backoff)
			e.p.mu.Unlock()
			if backoff != 0 {
				t.Error("the hook's error backed the repository off")
			}
		})
	}
}
