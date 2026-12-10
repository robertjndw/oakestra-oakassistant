package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// outcomeFeature is issue triage with a scripted outcome check.
type outcomeFeature struct {
	features.Feature

	mu    sync.Mutex
	calls []features.Job
	// errs are answered in turn, then nil.
	errs []error
}

func (o *outcomeFeature) CheckOutcome(_ context.Context, _ forge.Forge, _ forge.Repository, job features.Job, result json.RawMessage, preview features.Preview) (json.RawMessage, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.calls = append(o.calls, job)
	if len(o.errs) > 0 {
		err := o.errs[0]
		o.errs = o.errs[1:]
		return nil, err
	}
	return json.Marshal(map[string]any{"job": job.ID, "labels": preview.Labels, "result": result})
}

func (o *outcomeFeature) SummarizeOutcomes([]json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

func (o *outcomeFeature) called() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	var ids []string
	for _, j := range o.calls {
		ids = append(ids, j.ID)
	}
	return ids
}

func newOutcomeHarness(t *testing.T) (*harness, *outcomeFeature) {
	t.Helper()
	of := &outcomeFeature{Feature: features.Planned(features.IssueTriageInfo)}
	h := newHarness(t, nil, withOptions(func(o *Options) {
		o.Features = features.Builtin(of)
		o.OutcomeInterval = -1
	}))
	return h, of
}

// published inserts a done issue_triage job published (finished) at at.
func (h *harness) published(id string, at time.Time, mode string, dry bool) {
	h.t.Helper()
	now := store.Millis(h.clock.Now())
	_, err := h.db.ExecContext(h.t.Context(), `INSERT INTO jobs (id, repository_id, feature, dedupe_key, number, subject_kind,
			state, mode, dry_run, published_mode, result, preview, state_since, created_at, finished_at, updated_at)
		VALUES (?, ?, 'issue_triage', ?, 7, 'issue', 'done', 'apply', ?, ?, '{"type":"bug"}', '{"kind":"comment","body":"b","labels":["bug"],"posted":true}', ?, ?, ?, ?)`,
		id, h.repo.ID, "k-"+id, dry, mode, now, now, store.Millis(at), now)
	if err != nil {
		h.t.Fatal(err)
	}
}

type outcomeRow struct {
	check     sql.NullString
	checkedAt int64
	tries     int
	nextAt    int64
}

func (h *harness) outcomeRow(id string) outcomeRow {
	h.t.Helper()
	var r outcomeRow
	err := h.db.QueryRowContext(h.t.Context(), `SELECT outcome_check, outcome_checked_at, outcome_check_tries, outcome_check_next_at
		FROM jobs WHERE id = ?`, id).Scan(&r.check, &r.checkedAt, &r.tries, &r.nextAt)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func publishedMode(h *harness, id string) string {
	h.t.Helper()
	var m string
	if err := h.db.QueryRowContext(h.t.Context(), `SELECT published_mode FROM jobs WHERE id = ?`, id).Scan(&m); err != nil {
		h.t.Fatal(err)
	}
	return m
}

func (h *harness) checkOutcomes() {
	h.t.Helper()
	if err := h.m.CheckOutcomes(h.t.Context()); err != nil {
		h.t.Fatal(err)
	}
}

func TestOutcomeCheckedOnceAfterDelay(t *testing.T) {
	h, of := newOutcomeHarness(t)
	pubAt := h.clock.Now()
	h.published("j1", pubAt, "suggest", false)
	h.published("dry", pubAt, "", true)
	h.published("unposted", pubAt, "", false)

	h.clock.Advance(OutcomeDelay - time.Minute)
	h.checkOutcomes()
	if c := of.called(); len(c) != 0 {
		t.Fatalf("checked before the delay: %v", c)
	}
	h.clock.Advance(time.Minute)
	h.checkOutcomes()
	if c := of.called(); !slices.Equal(c, []string{"j1"}) {
		t.Fatalf("checked %v, want only the published job", c)
	}
	of.mu.Lock()
	j := of.calls[0]
	of.mu.Unlock()
	if j.Mode != features.ModeSuggest || !j.PublishedAt.Equal(pubAt) || j.Subject != forge.IssueSubject(7) {
		t.Errorf("feature job = %+v", j)
	}
	r := h.outcomeRow("j1")
	if !r.check.Valid || r.checkedAt != store.Millis(h.clock.Now()) {
		t.Fatalf("outcome row = %+v", r)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(r.check.String), &got); err != nil || got["job"] != "j1" {
		t.Errorf("stored outcome = %s", r.check.String)
	}
	h.clock.Advance(time.Hour)
	h.checkOutcomes()
	if n := len(of.called()); n != 1 {
		t.Errorf("checked %d times, want once", n)
	}
}

func TestOutcomeSkipsOldJobsAndBatches(t *testing.T) {
	h, of := newOutcomeHarness(t)
	start := h.clock.Now()
	h.published("old", start, "apply", false)
	h.clock.Advance(outcomeMaxAge - OutcomeDelay + time.Hour)
	for i := range outcomeBatch + 2 {
		h.published(fmt.Sprintf("n%d", i), h.clock.Now().Add(time.Duration(i)*time.Second), "apply", false)
	}
	h.clock.Advance(OutcomeDelay + time.Minute)
	h.checkOutcomes()
	if c := of.called(); !slices.Equal(c, []string{"n0", "n1", "n2"}) {
		t.Fatalf("first batch = %v", c)
	}
	h.checkOutcomes()
	if c := of.called(); len(c) != outcomeBatch+2 || slices.Contains(c, "old") {
		t.Fatalf("checked %v; the job past the maximum age must be skipped", c)
	}
}

func TestOutcomeGoneAndRetries(t *testing.T) {
	h, of := newOutcomeHarness(t)
	h.published("gone", h.clock.Now(), "apply", false)
	h.published("flaky", h.clock.Now().Add(time.Second), "apply", false)
	h.clock.Advance(OutcomeDelay + time.Second)

	boom := errors.New("connection reset")
	of.errs = []error{fmt.Errorf("issue: %w", forge.ErrNotFound)}
	for range outcomeMaxTries {
		of.errs = append(of.errs, boom)
	}
	h.checkOutcomes()
	if r := h.outcomeRow("gone"); r.check.String != `{"gone":true}` || r.checkedAt == 0 {
		t.Errorf("gone row = %+v", r)
	}
	r := h.outcomeRow("flaky")
	if r.check.Valid || r.tries != 1 || r.nextAt != store.Millis(h.clock.Now().Add(outcomeBackoff)) {
		t.Fatalf("after one failure = %+v", r)
	}
	h.checkOutcomes()
	if n := len(of.called()); n != 2 {
		t.Fatalf("retried before the backoff: %d calls", n)
	}

	w, err := h.m.Outcomes(t.Context(), h.repo.ID, features.IssueTriage, h.clock.Now().Add(-30*24*time.Hour))
	if err != nil || len(w.Outcomes) != 1 || w.Pending != 1 || w.Delay != OutcomeDelay {
		t.Fatalf("window = %+v, %v", w, err)
	}

	for i := 2; i <= outcomeMaxTries; i++ {
		h.clock.Advance(outcomeBackoff << (i - 2))
		h.checkOutcomes()
		if r := h.outcomeRow("flaky"); r.tries != i {
			t.Fatalf("try %d: row = %+v", i, r)
		}
	}
	h.clock.Advance(24 * time.Hour)
	h.checkOutcomes()
	if n := len(of.called()); n != 1+outcomeMaxTries {
		t.Errorf("calls = %d, want %d (no check after giving up)", n, 1+outcomeMaxTries)
	}
	if r := h.outcomeRow("flaky"); r.check.Valid || r.checkedAt != 0 {
		t.Errorf("a given up check stored %+v", r)
	}
	w, err = h.m.Outcomes(t.Context(), h.repo.ID, features.IssueTriage, h.clock.Now().Add(-30*24*time.Hour))
	if err != nil || w.Pending != 0 {
		t.Errorf("a given up job is pending: %+v, %v", w, err)
	}
}

func TestOutcomeRateLimitUsesNoTry(t *testing.T) {
	h, of := newOutcomeHarness(t)
	h.published("a", h.clock.Now(), "apply", false)
	h.published("b", h.clock.Now().Add(time.Second), "apply", false)
	h.clock.Advance(OutcomeDelay + time.Second)
	retry := h.clock.Now().Add(20 * time.Minute)
	of.errs = []error{&forge.RateLimitError{RetryAt: retry}}
	h.checkOutcomes()
	if c := of.called(); !slices.Equal(c, []string{"a"}) {
		t.Fatalf("calls = %v; the limited connection must not be asked again in the same run", c)
	}
	if r := h.outcomeRow("a"); r.tries != 0 || r.nextAt != store.Millis(retry) {
		t.Errorf("rate limited row = %+v", r)
	}
	h.clock.Advance(21 * time.Minute)
	h.checkOutcomes()
	if r := h.outcomeRow("a"); !r.check.Valid {
		t.Errorf("not checked after the limit: %+v", r)
	}
}

func TestOutcomesWindow(t *testing.T) {
	h, _ := newOutcomeHarness(t)
	start := h.clock.Now()
	h.published("first", start, "apply", false)
	h.published("second", start.Add(time.Hour), "apply", false)
	h.clock.Advance(OutcomeDelay + 2*time.Hour)
	h.checkOutcomes()
	h.published("young", h.clock.Now(), "apply", false)
	h.published("dry", h.clock.Now(), "", true)

	w, err := h.m.Outcomes(t.Context(), h.repo.ID, features.IssueTriage, start)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, raw := range w.Outcomes {
		var o struct{ Job string }
		_ = json.Unmarshal(raw, &o)
		ids = append(ids, o.Job)
	}
	if !slices.Equal(ids, []string{"first", "second"}) || w.Pending != 1 {
		t.Errorf("outcomes %v pending %d", ids, w.Pending)
	}
	w, err = h.m.Outcomes(t.Context(), h.repo.ID, features.IssueTriage, start.Add(time.Minute))
	if err != nil || len(w.Outcomes) != 1 {
		t.Errorf("window from after the first job: %+v, %v", w, err)
	}
}

func TestRunStartsOutcomeChecks(t *testing.T) {
	of := &outcomeFeature{Feature: features.Planned(features.IssueTriageInfo)}
	h := newHarness(t, nil, withOptions(func(o *Options) { o.Features = features.Builtin(of) }))
	h.published("j1", h.clock.Now(), "apply", false)
	h.clock.Advance(OutcomeDelay)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- h.m.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	// Wait for the stored row, not the call: cancelling between the two
	// would lose the write and fail the test for no fault of Run.
	for !h.outcomeRow("j1").check.Valid && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if r := h.outcomeRow("j1"); !r.check.Valid {
		t.Errorf("Run did not check the due outcome: %+v", r)
	}
}
