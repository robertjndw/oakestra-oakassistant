package jobs

import (
	"errors"
	"fmt"
	"strings"
	"testing"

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
