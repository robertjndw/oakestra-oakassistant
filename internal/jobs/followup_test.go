package jobs

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/prreview"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// stubFeature publishes nothing and asks for fixed follow-ups, so the
// follow-up mechanism is tested apart from any real feature.
type stubFeature struct {
	features.Feature
	followUps []features.FollowUp
}

func stub(id string, fus ...features.FollowUp) stubFeature {
	return stubFeature{Feature: features.Planned(features.Info{ID: id, Label: id, Modes: features.AllModes()}), followUps: fus}
}

func (s stubFeature) Publish(context.Context, forge.Forge, forge.Repository, features.Job, json.RawMessage, bool) (features.Preview, error) {
	return features.Preview{Kind: "comment", Body: "stub", FollowUps: s.followUps}, nil
}

func followUpHarness(t *testing.T, enrichMode features.Mode) *harness {
	t.Helper()
	reg := features.Builtin(prreview.New(),
		stub(features.IssueTriage,
			features.FollowUp{Feature: features.BugEnrichment, Key: features.KeyBugReport, Reason: "a bug"},
			features.FollowUp{Feature: features.IssueTriage, Key: "self", Reason: "never on itself"},
			features.FollowUp{Feature: "autofix", Key: "x", Reason: "unknown feature"}),
		stub(features.BugEnrichment, features.FollowUp{Feature: features.IssueTriage, Key: "back", Reason: "would loop"}))
	h := newHarness(t, nil, withOptions(func(o *Options) { o.Features = reg }))
	h.reg = reg
	if err := reg.SetModes(t.Context(), h.db, h.repo.ID, map[string]features.Mode{
		features.IssueTriage: features.ModeApply, features.BugEnrichment: enrichMode}); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *harness) enqueueIssue(feature string, n int, key string, dry bool) Job {
	h.t.Helper()
	j, created, err := h.m.Enqueue(h.t.Context(), Enqueue{Repo: h.repo, Kind: forgetest.Kind, Feature: feature,
		Trigger: features.Trigger{Subject: forge.IssueSubject(n), Key: key, Title: "Crash"}, Mode: features.ModeApply, DryRun: dry})
	if err != nil || !created {
		h.t.Fatalf("enqueue: created=%v err=%v", created, err)
	}
	return j
}

// finish runs a job to its end with result {} and returns it.
func (h *harness) finish(id string) Job {
	h.t.Helper()
	j, _ := h.start(id)
	if err := h.client(j.ID, h.session(j)).PostResult(h.t.Context(), completed(`{}`)); err != nil {
		h.t.Fatal(err)
	}
	h.tick() // to publishing
	h.tick() // publish
	return h.wantState(id, StateDone)
}

func (h *harness) jobsOf(feature string) []Job {
	h.t.Helper()
	all, err := h.m.List(h.t.Context(), Filter{RepositoryID: h.repo.ID})
	if err != nil {
		h.t.Fatal(err)
	}
	var out []Job
	for _, j := range all {
		if j.Feature == feature {
			out = append(out, j)
		}
	}
	return out
}

func TestFollowUpQueuedOnceAndNeverChains(t *testing.T) {
	h := followUpHarness(t, features.ModeSuggest)
	is := h.forge.AddIssue(repoA, "alice", "Crash", "it crashes")
	triage := h.finish(h.enqueueIssue(features.IssueTriage, is.Number, "issue_opened:1", false).ID)

	enrich := h.jobsOf(features.BugEnrichment)
	if len(enrich) != 1 {
		t.Fatalf("enrichment jobs = %d", len(enrich))
	}
	child := enrich[0]
	if child.ParentJobID != triage.ID || child.State != StateQueued || child.Number != is.Number ||
		!strings.HasSuffix(child.DedupeKey, "|"+features.KeyBugReport) || child.Mode != features.ModeSuggest ||
		child.SubjectTitle != "Crash" {
		t.Fatalf("follow-up job = %+v", child)
	}
	// Neither the self-reference nor the unknown feature was queued.
	if n := len(h.jobsOf(features.IssueTriage)); n != 1 {
		t.Fatalf("triage jobs = %d", n)
	}
	evs, _ := h.m.Events(t.Context(), triage.ID)
	if !strings.Contains(evs[len(evs)-2].Message+evs[len(evs)-1].Message, "Queued a bug_enrichment job") {
		t.Errorf("events = %+v", evs)
	}

	// bug_enrichment's own label trigger uses the same key: no second job.
	if _, created, err := h.m.Enqueue(t.Context(), Enqueue{Repo: h.repo, Kind: forgetest.Kind, Feature: features.BugEnrichment,
		Trigger: features.Trigger{Subject: forge.IssueSubject(is.Number), Key: features.KeyBugReport}, Mode: features.ModeSuggest}); err != nil || created {
		t.Fatalf("label trigger after the follow-up: created=%v err=%v", created, err)
	}

	// The follow-up's own follow-up (back to triage) is never queued.
	h.finish(child.ID)
	if n := len(h.jobsOf(features.IssueTriage)); n != 1 {
		t.Fatalf("a follow-up queued another follow-up: triage jobs = %d", n)
	}
	evs, _ = h.m.Events(t.Context(), child.ID)
	if !strings.Contains(evs[len(evs)-2].Message, "follow-up itself") {
		t.Errorf("events of the follow-up = %+v", evs)
	}

	// A second triage of the same issue (a new trigger) dedupes onto the
	// enrichment job that exists.
	h.finish(h.enqueueIssue(features.IssueTriage, is.Number, "comment_created:9", false).ID)
	if n := len(h.jobsOf(features.BugEnrichment)); n != 1 {
		t.Fatalf("enrichment jobs after a second triage = %d", n)
	}
}

func TestFollowUpSkippedWhenOffOrDryRun(t *testing.T) {
	t.Run("target off", func(t *testing.T) {
		h := followUpHarness(t, features.ModeOff)
		h.finish(h.enqueueIssue(features.IssueTriage, 1, "k", false).ID)
		if n := len(h.jobsOf(features.BugEnrichment)); n != 0 {
			t.Fatalf("enrichment jobs while enrichment is off = %d", n)
		}
	})
	t.Run("dry run", func(t *testing.T) {
		h := followUpHarness(t, features.ModeApply)
		j := h.finish(h.enqueueIssue(features.IssueTriage, 1, "k", true).ID)
		if n := len(h.jobsOf(features.BugEnrichment)); n != 0 {
			t.Fatalf("a dry run queued %d follow-ups", n)
		}
		var p features.Preview
		if err := json.Unmarshal(j.Preview, &p); err != nil || len(p.FollowUps) != 3 {
			t.Fatalf("the dry run's preview should still show the follow-ups: %s", j.Preview)
		}
	})
}

func TestManualRetryResetsAutomaticRetryBudget(t *testing.T) {
	h := newHarness(t, nil, withOptions(func(o *Options) { o.MaxAttempts = 2 }))
	j := h.enqueue(h.addPull(forge.PullRequest{}), false)
	transient := func() Job {
		t.Helper()
		j, tok := h.launch(j.ID)
		env := jobapi.ResultEnvelope{Status: jobapi.StatusIncomplete, ErrorKind: jobapi.ErrorTransient, Stop: "llm_error"}
		if err := h.client(j.ID, tok).PostResult(t.Context(), env); err != nil {
			t.Fatal(err)
		}
		h.tick()
		got := h.job(j.ID)
		h.clock.Advance(10 * time.Minute) // past any backoff
		return got
	}
	if got := transient(); got.State != StateQueued || got.Attempt != 1 {
		t.Fatalf("first transient failure: %s attempt %d", got.State, got.Attempt)
	}
	if got := transient(); got.State != StateFailed || got.Attempt != 2 {
		t.Fatalf("budget used up: %s attempt %d", got.State, got.Attempt)
	}
	r, err := h.m.Retry(t.Context(), j.ID)
	if err != nil || r.RetryBase != 2 {
		t.Fatalf("retry: base %d, %v", r.RetryBase, err)
	}
	// The manual retry gets the full automatic budget again.
	if got := transient(); got.State != StateQueued || got.Attempt != 3 {
		t.Fatalf("transient failure after the manual retry: %s attempt %d (error %q)", got.State, got.Attempt, got.Error)
	}
	if got := transient(); got.State != StateFailed || got.Attempt != 4 {
		t.Fatalf("budget after the manual retry: %s attempt %d", got.State, got.Attempt)
	}
	// A comment command requeues through Enqueue and resets it the same way.
	if _, created, err := h.m.Enqueue(t.Context(), Enqueue{Repo: h.repo, Kind: forgetest.Kind, Feature: features.PRReview,
		Trigger: features.Trigger{Subject: forge.PullSubject(j.Number), HeadSHA: j.HeadSHA, Key: j.HeadSHA, Manual: true},
		Mode:    features.ModeApply}); err != nil || !created {
		t.Fatalf("manual requeue: created=%v err=%v", created, err)
	}
	if got := transient(); got.State != StateQueued || got.RetryBase != 4 {
		t.Fatalf("after a command requeue: %s base %d", got.State, got.RetryBase)
	}
}

// cancellingStub cancels its own job while publishing, like an admin
// pressing cancel during a slow publish.
type cancellingStub struct {
	stubFeature
	cancel func(id string)
}

func (s cancellingStub) Publish(ctx context.Context, fg forge.Forge, r forge.Repository, j features.Job, raw json.RawMessage, dry bool) (features.Preview, error) {
	s.cancel(j.ID)
	return s.stubFeature.Publish(ctx, fg, r, j, raw, dry)
}

func TestCancelDuringPublishQueuesNoFollowUps(t *testing.T) {
	var h *harness
	reg := features.Builtin(prreview.New(),
		cancellingStub{stub(features.IssueTriage, features.FollowUp{Feature: features.BugEnrichment, Key: features.KeyBugReport, Reason: "a bug"}),
			func(id string) { _, _ = h.m.Cancel(h.t.Context(), id, "Cancelled by admin.") }},
		stub(features.BugEnrichment))
	h = newHarness(t, nil, withOptions(func(o *Options) { o.Features = reg }))
	if err := reg.SetModes(t.Context(), h.db, h.repo.ID, map[string]features.Mode{
		features.IssueTriage: features.ModeApply, features.BugEnrichment: features.ModeApply}); err != nil {
		t.Fatal(err)
	}
	j, _ := h.start(h.enqueueIssue(features.IssueTriage, 1, "k", false).ID)
	if err := h.client(j.ID, h.session(j)).PostResult(t.Context(), completed(`{}`)); err != nil {
		t.Fatal(err)
	}
	h.tick()
	h.tick()
	h.wantState(j.ID, StateCancelled)
	if got := h.jobsOf(features.BugEnrichment); len(got) != 0 {
		t.Errorf("follow-ups queued after the cancel: %d", len(got))
	}
}
