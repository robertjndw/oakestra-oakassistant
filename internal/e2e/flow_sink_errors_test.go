package e2e

import (
	"errors"
	"fmt"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// The engine's sink asks the poller to deliver an event again only for
// transient forge trouble (a server error, a rate limit); a refusal that
// will not pass is dropped, so it cannot wedge the stream. The redelivery
// then starts the run once.
func TestWorkflowSinkRedeliversOnlyTransientErrors(t *testing.T) {
	for _, tt := range []struct {
		name     string
		err      error
		wantErr  bool
		wantRuns int
	}{
		{"server error", fmt.Errorf("github: GET /user: %w", forge.ErrUnavailable), true, 0},
		{"rate limit", &forge.RateLimitError{}, true, 0},
		{"permission refused", forge.ErrForbidden, false, 0},
		{"no error", nil, false, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFlow(t, reviewScript(quickReview), flowOpts{})
			f.save(reviewFlow(t, "review", false))
			pr := f.fake.AddPull(repoA, forge.PullRequest{Author: forge.User{Login: "alice"}})
			ev := forge.Event{Kind: forge.EventPullReviewRequested, Repo: repoA, Subject: forge.PullSubject(pr.Number), Pull: &pr, At: f.fake.Now()}
			if tt.err != nil {
				f.fake.FailNext("Self", tt.err)
			}
			err := f.eng.Sink().Handle(t.Context(), f.repo, ev)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Handle = %v, want error %v", err, tt.wantErr)
			}
			if n := len(f.runs()); n != tt.wantRuns {
				t.Fatalf("runs = %d, want %d", n, tt.wantRuns)
			}
			if tt.wantErr {
				if err := f.eng.Sink().Handle(t.Context(), f.repo, ev); err != nil || len(f.runs()) != 1 {
					t.Errorf("redelivery: %v, %d runs", err, len(f.runs()))
				}
			}
		})
	}
}

// The watcher after a poll returns transient trouble reading what a waiting
// run watches, so the next poll looks again, and only logs a refusal.
func TestWorkflowPolledErrors(t *testing.T) {
	for _, tt := range []struct {
		name    string
		err     error
		wantErr bool
	}{
		{"transient is returned", fmt.Errorf("reactions: %w", forge.ErrUnavailable), true},
		{"rate limit is returned", &forge.RateLimitError{}, true},
		{"permanent is only logged", forge.ErrForbidden, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixFlow(t, flowOpts{})
			f.save(fixFlowDef(t, "fix-with-approval"))
			is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
			f.assign(is.Number)
			f.poll()
			f.settle()
			f.fake.FailNext("ListCommentReactions", tt.err)
			err := f.eng.Sink().Polled(t.Context(), f.repo)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Polled = %v, want error %v", err, tt.wantErr)
			}
			if _, skip := errors.AsType[*forge.SkippedEvent](err); skip {
				t.Errorf("a forge error came back as a skip: %v", err)
			}
		})
	}
}
