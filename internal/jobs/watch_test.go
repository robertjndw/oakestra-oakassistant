package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/prreview"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// watchFeature is a features.Watcher that returns what the test sets.
type watchFeature struct {
	features.Feature

	mu       sync.Mutex
	triggers []features.Trigger
	err      error
	calls    int
	mode     features.Mode
}

func (w *watchFeature) Watch(_ context.Context, _ forge.Forge, _ forge.Repository, mode features.Mode, _ json.RawMessage) ([]features.Trigger, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls++
	w.mode = mode
	return w.triggers, w.err
}

func (w *watchFeature) set(err error, ts ...features.Trigger) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.triggers, w.err = ts, err
}

func watchHarness(t *testing.T, mode features.Mode) (*harness, *watchFeature) {
	t.Helper()
	w := &watchFeature{Feature: features.Planned(features.FixIssueInfo)}
	reg := features.Builtin(prreview.New(), w)
	h := newHarness(t, nil, withOptions(func(o *Options) { o.Features = reg }))
	h.reg = reg
	if err := reg.SetModes(t.Context(), h.db, h.repo.ID, map[string]features.Mode{features.FixIssue: mode}); err != nil {
		t.Fatal(err)
	}
	return h, w
}

func TestSinkPolledEnqueuesWatcherTriggers(t *testing.T) {
	h, w := watchHarness(t, features.ModeApply)
	approve := features.Trigger{Subject: forge.IssueSubject(5), Key: "implement:1", Phase: features.PhaseImplement,
		Author: "carol", Manual: true, Title: "Crash"}
	w.set(nil, approve)
	if err := h.m.Sink().Polled(t.Context(), h.repo); err != nil {
		t.Fatal(err)
	}
	// The same trigger on the next poll is the same job.
	if err := h.m.Sink().Polled(t.Context(), h.repo); err != nil {
		t.Fatal(err)
	}
	got := h.jobsOf(features.FixIssue)
	if len(got) != 1 {
		t.Fatalf("jobs = %+v", got)
	}
	j := h.job(got[0].ID)
	if j.Phase != features.PhaseImplement || j.Author != "carol" || j.Automatic || string(j.Event) != `{}` || j.Mode != features.ModeApply {
		t.Errorf("job phase %q author %q automatic %v event %s mode %s", j.Phase, j.Author, j.Automatic, j.Event, j.Mode)
	}
	if w.mode != features.ModeApply {
		t.Errorf("Watch got mode %q", w.mode)
	}
}

func TestSinkPolledSkipsFeaturesThatAreOff(t *testing.T) {
	h, w := watchHarness(t, features.ModeOff)
	w.set(nil, features.Trigger{Subject: forge.IssueSubject(5), Key: "k", Manual: true})
	if err := h.m.Sink().Polled(t.Context(), h.repo); err != nil {
		t.Fatal(err)
	}
	if w.calls != 0 || h.jobCount() != 0 {
		t.Errorf("Watch called %d times, %d jobs", w.calls, h.jobCount())
	}
}

func TestSinkPolledFloodCapIsAWarning(t *testing.T) {
	h, w := watchHarness(t, features.ModeApply)
	setSetting(t, h.db, store.SettingMaxAutoJobsPerAuthorHour, 1)
	w.set(nil,
		features.Trigger{Subject: forge.IssueSubject(1), Key: "plan", Phase: features.PhasePlan, Author: "mallory"},
		features.Trigger{Subject: forge.IssueSubject(2), Key: "plan", Phase: features.PhasePlan, Author: "mallory"},
		features.Trigger{Subject: forge.IssueSubject(3), Key: "plan", Phase: features.PhasePlan, Author: "mallory", Manual: true})
	err := h.m.Sink().Polled(t.Context(), h.repo)
	skip, ok := errors.AsType[*forge.SkippedEvent](err)
	if !ok || !strings.Contains(skip.Reason, "mallory") {
		t.Fatalf("Polled = %v, want a flood cap warning naming the author", err)
	}
	jobs := h.jobsOf(features.FixIssue)
	if len(jobs) != 2 {
		t.Fatalf("jobs = %d, want the first automatic one and the manual one", len(jobs))
	}
	for _, j := range jobs {
		if j.Number == 1 && (!j.Automatic || j.Author != "mallory") {
			t.Errorf("automatic job %+v", j)
		}
	}
}

func TestSinkPolledErrors(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		wantErr bool
	}{
		{"transient is returned", fmt.Errorf("reactions: %w", forge.ErrUnavailable), true},
		{"rate limit is returned", &forge.RateLimitError{}, true},
		{"permanent is only logged", forge.ErrForbidden, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, w := watchHarness(t, features.ModeApply)
			w.set(tt.err)
			err := h.m.Sink().Polled(t.Context(), h.repo)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Polled = %v, want error %v", err, tt.wantErr)
			}
			if _, skip := errors.AsType[*forge.SkippedEvent](err); skip {
				t.Errorf("a forge error came back as a skip: %v", err)
			}
		})
	}
}
