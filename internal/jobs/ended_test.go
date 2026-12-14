package jobs

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/prreview"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

type endCall struct {
	job    features.Job
	reason string
}

// endStub is a feature that records JobEnded calls; Prepare and Publish
// answer what the test sets.
type endStub struct {
	features.Feature
	mu         sync.Mutex
	calls      []endCall
	prepareErr error
	publishErr error
}

func (s *endStub) Prepare(context.Context, forge.Forge, forge.Repository, features.Job) (features.Prepared, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return features.Prepared{Subject: jobapi.Subject{Kind: jobapi.SubjectIssue, Number: 1}}, s.prepareErr
}

func (s *endStub) Publish(context.Context, forge.Forge, forge.Repository, features.Job, json.RawMessage, bool) (features.Preview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return features.Preview{Kind: "comment", Body: "stub", Posted: true}, s.publishErr
}

func (s *endStub) JobEnded(_ context.Context, _ forge.Forge, _ forge.Repository, job features.Job, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, endCall{job: job, reason: reason})
	return nil
}

func (s *endStub) set(prepare, publish error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prepareErr, s.publishErr = prepare, publish
}

// ended waits for the hooks that are under way and returns every call so
// far.
func (h *harness) ended(s *endStub) []endCall {
	h.m.bg.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]endCall(nil), s.calls...)
}

func endHarness(t *testing.T, opts ...harnessOpt) (*harness, *endStub) {
	t.Helper()
	s := &endStub{Feature: features.Planned(features.Info{ID: features.IssueTriage, Label: "x", Modes: features.AllModes()})}
	reg := features.Builtin(prreview.New(), s)
	h := newHarness(t, nil, append(opts, withOptions(func(o *Options) { o.Features = reg }))...)
	h.reg = reg
	if err := reg.SetModes(t.Context(), h.db, h.repo.ID, map[string]features.Mode{features.IssueTriage: features.ModeApply}); err != nil {
		t.Fatal(err)
	}
	h.forge.AddIssue(repoA, "alice", "Crash", "it crashes")
	return h, s
}

func (h *harness) enqueueEnding(dry bool) Job {
	h.t.Helper()
	j, created, err := h.m.Enqueue(h.t.Context(), Enqueue{Repo: h.repo, Kind: forgetest.Kind, Feature: features.IssueTriage,
		Trigger: features.Trigger{Subject: forge.IssueSubject(1), Key: "k", Title: "Crash", Phase: "implement"},
		Mode:    features.ModeApply, DryRun: dry})
	if err != nil || !created {
		h.t.Fatalf("enqueue: created=%v err=%v", created, err)
	}
	return j
}

func TestJobEndedOnEveryTerminalPath(t *testing.T) {
	tests := []struct {
		name   string
		opts   []harnessOpt
		end    func(h *harness, s *endStub, j Job)
		state  State
		reason string
	}{
		{"failure after the last attempt", []harnessOpt{withOptions(func(o *Options) { o.MaxAttempts = 1 })},
			func(h *harness, _ *endStub, j Job) {
				j, _ = h.start(j.ID)
				if err := h.oakF.ExitInstance(j.ServiceID, 2); err != nil {
					h.t.Fatal(err)
				}
				h.tick()
			}, StateFailed, "without delivering a result"},
		{"run timeout", nil, func(h *harness, _ *endStub, j Job) {
			setSetting(h.t, h.db, store.SettingJobTimeout, "5m")
			h.start(j.ID)
			h.clock.Advance(6 * time.Minute)
			h.tick()
		}, StateFailed, "job timeout"},
		{"launch timeout", []harnessOpt{withStageDelay(time.Hour), withOptions(func(o *Options) { o.MaxAttempts = 1 })},
			func(h *harness, _ *endStub, j Job) {
				h.tick()
				h.tick()
				h.clock.Advance(11 * time.Minute)
				h.tick()
			}, StateFailed, "did not start the job container"},
		{"incomplete result", nil, func(h *harness, _ *endStub, j Job) {
			j, _ = h.start(j.ID)
			_ = h.client(j.ID, h.session(j)).PostResult(h.t.Context(), jobapi.ResultEnvelope{Status: jobapi.StatusIncomplete,
				ErrorKind: jobapi.ErrorSteps, Stop: "max_steps"})
			h.tick()
		}, StateFailed, "steps"},
		{"admin cancel", nil, func(h *harness, _ *endStub, j Job) {
			if _, err := h.m.Cancel(h.t.Context(), j.ID, "Cancelled by an admin."); err != nil {
				h.t.Fatal(err)
			}
			// A second cancel moves nothing, so it tells nobody.
			_, _ = h.m.Cancel(h.t.Context(), j.ID, "again")
		}, StateCancelled, "Cancelled by an admin."},
		{"skip from prepare", nil, func(h *harness, s *endStub, j Job) {
			s.set(features.Skip("The issue was closed."), nil)
			j, tok := h.start(j.ID)
			if _, err := h.client(j.ID, tok).Spec(h.t.Context()); err == nil {
				h.t.Fatal("spec of a skipped job")
			}
		}, StateCancelled, "The issue was closed."},
		{"skip from publish", nil, func(h *harness, s *endStub, j Job) {
			s.set(nil, features.Skip("The run was stopped."))
			j, _ = h.start(j.ID)
			_ = h.client(j.ID, h.session(j)).PostResult(h.t.Context(), completed(`{}`))
			h.tick()
			h.tick()
		}, StateCancelled, "The run was stopped."},
		{"publish refused", nil, func(h *harness, s *endStub, j Job) {
			s.set(nil, features.Permanent(forge.ErrInvalid))
			j, _ = h.start(j.ID)
			_ = h.client(j.ID, h.session(j)).PostResult(h.t.Context(), completed(`{}`))
			h.tick()
			h.tick()
		}, StateFailed, "refused the result"},
		{"start token reused", nil, func(h *harness, _ *endStub, j Job) {
			j, tok := h.start(j.ID)
			if _, err := h.client(j.ID, tok).Spec(h.t.Context()); err != nil {
				h.t.Fatal(err)
			}
			_, _ = h.client(j.ID, tok).Spec(h.t.Context())
		}, StateFailed, "start token"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, s := endHarness(t, tt.opts...)
			j := h.enqueueEnding(false)
			tt.end(h, s, j)
			h.tick()
			got := h.wantState(j.ID, tt.state)
			calls := h.ended(s)
			if len(calls) != 1 {
				t.Fatalf("JobEnded calls = %d, want 1", len(calls))
			}
			c := calls[0]
			if c.job.ID != j.ID || c.job.Phase != "implement" || c.job.Subject != forge.IssueSubject(1) ||
				c.job.Mode != features.ModeApply || c.job.DryRun || c.reason != got.Error ||
				!strings.Contains(strings.ToLower(c.reason), strings.ToLower(tt.reason)) {
				t.Errorf("call = %+v, reason %q", c.job, c.reason)
			}
		})
	}
}

func TestJobEndedNotCalled(t *testing.T) {
	t.Run("retry", func(t *testing.T) {
		h, s := endHarness(t, withOptions(func(o *Options) { o.MaxAttempts = 3 }))
		j, _ := h.start(h.enqueueEnding(false).ID)
		if err := h.oakF.ExitInstance(j.ServiceID, 2); err != nil {
			t.Fatal(err)
		}
		h.tick()
		h.wantState(j.ID, StateQueued)
		if n := len(h.ended(s)); n != 0 {
			t.Errorf("JobEnded calls on a retry = %d", n)
		}
	})
	t.Run("published", func(t *testing.T) {
		h, s := endHarness(t)
		j, _ := h.start(h.enqueueEnding(false).ID)
		_ = h.client(j.ID, h.session(j)).PostResult(t.Context(), completed(`{}`))
		h.tick()
		h.tick()
		h.wantState(j.ID, StateDone)
		if n := len(h.ended(s)); n != 0 {
			t.Errorf("JobEnded calls after a publish = %d", n)
		}
	})
	t.Run("dry run", func(t *testing.T) {
		h, s := endHarness(t)
		j := h.enqueueEnding(true)
		if _, err := h.m.Cancel(t.Context(), j.ID, "x"); err != nil {
			t.Fatal(err)
		}
		if n := len(h.ended(s)); n != 0 {
			t.Errorf("JobEnded calls for a dry run = %d", n)
		}
	})
	t.Run("feature off", func(t *testing.T) {
		h, s := endHarness(t)
		j := h.enqueueEnding(false)
		if err := h.reg.SetModes(t.Context(), h.db, h.repo.ID, map[string]features.Mode{features.IssueTriage: features.ModeOff}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.m.Cancel(t.Context(), j.ID, "x"); err != nil {
			t.Fatal(err)
		}
		if n := len(h.ended(s)); n != 0 {
			t.Errorf("JobEnded calls while the feature is off = %d", n)
		}
	})
	t.Run("another job is live", func(t *testing.T) {
		h, s := endHarness(t)
		j := h.enqueueEnding(false)
		if _, _, err := h.m.Enqueue(t.Context(), Enqueue{Repo: h.repo, Kind: forgetest.Kind, Feature: features.IssueTriage,
			Trigger: features.Trigger{Subject: forge.IssueSubject(1), Key: "other"}, Mode: features.ModeApply}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.m.Cancel(t.Context(), j.ID, "x"); err != nil {
			t.Fatal(err)
		}
		if n := len(h.ended(s)); n != 0 {
			t.Errorf("JobEnded calls while another job is live = %d", n)
		}
	})
}
