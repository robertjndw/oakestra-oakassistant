package jobs

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

func pullOpened(pr forge.PullRequest) forge.Event {
	return forge.Event{Kind: forge.EventPullOpened, Repo: repoA, Subject: forge.PullSubject(pr.Number), Pull: &pr, At: pr.UpdatedAt}
}

func (h *harness) jobCount() int {
	h.t.Helper()
	all, err := h.m.List(h.t.Context(), Filter{})
	if err != nil {
		h.t.Fatal(err)
	}
	return len(all)
}

func TestSinkRedeliversOnlyTransientErrors(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantErr  bool
		wantJobs int
	}{
		{"server error", fmt.Errorf("github: GET /user: %w", forge.ErrUnavailable), true, 0},
		{"rate limit", &forge.RateLimitError{}, true, 0},
		{"permission refused", forge.ErrForbidden, false, 0},
		{"no error", nil, false, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, nil)
			ev := pullOpened(h.addPull(forge.PullRequest{}))
			if tt.err != nil {
				h.forge.FailNext("Self", tt.err)
			}
			err := h.m.Sink().Handle(t.Context(), h.repo, ev)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Handle = %v, want error %v", err, tt.wantErr)
			}
			if n := h.jobCount(); n != tt.wantJobs {
				t.Fatalf("jobs = %d, want %d", n, tt.wantJobs)
			}
			if tt.wantErr {
				// The poller delivers it again; now the forge answers.
				if err := h.m.Sink().Handle(t.Context(), h.repo, ev); err != nil || h.jobCount() != 1 {
					t.Errorf("redelivery: %v, %d jobs", err, h.jobCount())
				}
			}
		})
	}
}

func TestSinkFloodCaps(t *testing.T) {
	t.Run("per repository", func(t *testing.T) {
		h := newHarness(t, nil)
		setSetting(t, h.db, store.SettingMaxAutoJobsPerRepo, 2)
		var pulls []forge.PullRequest
		for i, author := range []string{"a", "b", "c"} {
			pulls = append(pulls, h.addPull(forge.PullRequest{Author: forge.User{Login: author}}))
			err := h.m.Sink().Handle(t.Context(), h.repo, pullOpened(pulls[i]))
			skip, skipped := errors.AsType[*forge.SkippedEvent](err)
			if wantSkip := i == 2; skipped != wantSkip || (err != nil && !skipped) {
				t.Fatalf("event %d: %v", i, err)
			}
			if skipped && !strings.Contains(skip.Reason, "max_auto_jobs_per_repo") {
				t.Errorf("reason = %q", skip.Reason)
			}
		}
		if n := h.jobCount(); n != 2 {
			t.Errorf("jobs = %d, want 2", n)
		}
		// Redelivering an event whose job exists is not a new job and
		// never counts as over the cap.
		if err := h.m.Sink().Handle(t.Context(), h.repo, pullOpened(pulls[0])); err != nil {
			t.Errorf("redelivery: %v", err)
		}
	})
	t.Run("per author, commands exempt", func(t *testing.T) {
		h := newHarness(t, nil)
		setSetting(t, h.db, store.SettingMaxAutoJobsPerAuthorHour, 1)
		h.forge.SetPermission(repoA, "maintainer", forge.PermissionWrite)
		if err := h.m.Sink().Handle(t.Context(), h.repo, pullOpened(h.addPull(forge.PullRequest{Author: forge.User{Login: "mallory"}}))); err != nil {
			t.Fatal(err)
		}
		second := h.addPull(forge.PullRequest{Author: forge.User{Login: "mallory"}})
		_, skipped := errors.AsType[*forge.SkippedEvent](h.m.Sink().Handle(t.Context(), h.repo, pullOpened(second)))
		if !skipped {
			t.Fatal("a second automatic job of the same author within the hour was queued")
		}
		if err := h.m.Sink().Handle(t.Context(), h.repo, pullOpened(h.addPull(forge.PullRequest{Author: forge.User{Login: "alice"}}))); err != nil {
			t.Errorf("another author: %v", err)
		}
		c := h.forge.AddComment(repoA, forge.PullSubject(second.Number), "maintainer", "/oak review")
		ev := forge.Event{Kind: forge.EventCommentCreated, Repo: repoA, Subject: c.Subject, Comment: &c, At: c.CreatedAt}
		if err := h.m.Sink().Handle(t.Context(), h.repo, ev); err != nil {
			t.Errorf("command: %v", err)
		}
		if n := h.jobCount(); n != 3 {
			t.Errorf("jobs = %d, want 3", n)
		}
	})
}

// With auto_review off, only someone asking starts a review. A request is
// capped like any automatic trigger, but unlike one it runs a failed
// review of the same head again, and on a head whose review is over it is
// taken off the pull request instead of staying open.
func TestSinkReviewOnRequest(t *testing.T) {
	h := newHarness(t, nil)
	if err := h.reg.SetOptions(t.Context(), h.db, h.repo.ID, features.PRReview, json.RawMessage(`{"auto_review":false}`)); err != nil {
		t.Fatal(err)
	}
	h.forge.SetHandle("OakAssistant")
	pr := h.addPull(forge.PullRequest{Author: forge.User{Login: "alice"}})
	if err := h.m.Sink().Handle(t.Context(), h.repo, pullOpened(pr)); err != nil || h.jobCount() != 0 {
		t.Fatalf("opened without auto_review: %v, %d jobs", err, h.jobCount())
	}

	pr = h.forge.UpdatePull(repoA, pr.Number, func(p *forge.PullRequest) { p.RequestedReviewers = []string{"oakassistant"} })
	requested := forge.Event{Kind: forge.EventPullReviewRequested, Repo: repoA, Subject: forge.PullSubject(pr.Number), Pull: &pr, At: pr.UpdatedAt}
	if err := h.m.Sink().Handle(t.Context(), h.repo, requested); err != nil {
		t.Fatal(err)
	}
	all, err := h.m.List(t.Context(), Filter{})
	if err != nil || len(all) != 1 || all[0].State != StateQueued {
		t.Fatalf("jobs after the request = %+v, %v", all, err)
	}
	id := all[0].ID
	setState := func(s State) {
		t.Helper()
		if _, err := h.db.ExecContext(t.Context(), `UPDATE jobs SET state = ? WHERE id = ?`, string(s), id); err != nil {
			t.Fatal(err)
		}
	}
	reviewers := func() []string {
		t.Helper()
		got, err := h.forge.GetPull(t.Context(), repoA, pr.Number)
		if err != nil {
			t.Fatal(err)
		}
		return got.RequestedReviewers
	}

	// Asked again while the review is on its way: nothing to do, and the
	// request stays for Publish to take off.
	if err := h.m.Sink().Handle(t.Context(), h.repo, requested); err != nil || h.jobCount() != 1 || len(reviewers()) != 1 {
		t.Fatalf("second request: %v, %d jobs, reviewers %v", err, h.jobCount(), reviewers())
	}

	setState(StateFailed)
	if err := h.m.Sink().Handle(t.Context(), h.repo, requested); err != nil {
		t.Fatal(err)
	}
	if j := h.job(id); j.State != StateQueued || h.jobCount() != 1 {
		t.Fatalf("a request after a failed review: state %s, %d jobs", j.State, h.jobCount())
	}
	if len(reviewers()) != 1 {
		t.Fatalf("the request was taken off before its review: %v", reviewers())
	}

	setState(StateDone)
	if err := h.m.Sink().Handle(t.Context(), h.repo, requested); err != nil {
		t.Fatal(err)
	}
	if j := h.job(id); j.State != StateDone || h.jobCount() != 1 {
		t.Fatalf("a request for a reviewed head: state %s, %d jobs", j.State, h.jobCount())
	}
	if got := reviewers(); len(got) != 0 {
		t.Fatalf("the request for a reviewed head stays open: %v", got)
	}
}
