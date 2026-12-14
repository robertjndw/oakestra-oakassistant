package jobs

import (
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/prreview"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/triage"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// TestBackfillSharesTheAutomaticKey: an issue the poller reports as
// opened after it was backfilled (a restart, a reopen) gets no second
// job, and a backfill of an issue triaged automatically queues nothing.
func TestBackfillSharesTheAutomaticKey(t *testing.T) {
	h := newHarness(t, nil, withOptions(func(o *Options) { o.Features = features.Builtin(prreview.New(), triage.New()) }))
	backfilled := h.forge.AddIssue(repoA, "alice", "Old crash", "")
	automatic := h.forge.AddIssue(repoA, "bob", "New crash", "")
	opened := func(is forge.Issue) forge.Event {
		return forge.Event{Kind: forge.EventIssueOpened, Repo: repoA, Subject: forge.IssueSubject(is.Number), Issue: &is, At: is.UpdatedAt}
	}

	res, err := h.m.Backfill(t.Context(), BackfillRequest{RepositoryID: h.repo.ID, Feature: features.IssueTriage, Numbers: []int{backfilled.Number}})
	if err != nil || len(res.Queued) != 1 || res.Queued[0].Automatic {
		t.Fatalf("Backfill = %+v, %v", res, err)
	}
	for _, is := range []forge.Issue{backfilled, automatic} {
		if err := h.m.Sink().Handle(t.Context(), h.repo, opened(is)); err != nil {
			t.Fatal(err)
		}
	}
	if n := h.jobCount(); n != 2 {
		t.Fatalf("jobs = %d, want one per issue", n)
	}
	res, err = h.m.Backfill(t.Context(), BackfillRequest{RepositoryID: h.repo.ID, Feature: features.IssueTriage, Numbers: []int{automatic.Number}})
	if err != nil || len(res.Queued) != 0 || len(res.Skipped) != 1 {
		t.Fatalf("Backfill of an automatic job = %+v, %v", res, err)
	}
	if n := h.jobCount(); n != 2 {
		t.Errorf("jobs = %d after the second backfill", n)
	}
}
