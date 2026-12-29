package engine

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// triageProbe is the fake triage agent with the optional contracts the real
// step type has: a start check and an outcome check.
type triageProbe struct {
	fakeAgent
	refuse func(s forge.Subject) string
	check  func(env steps.Env, done steps.Done) (json.RawMessage, error)
	starts *int
	err    error
}

func (p triageProbe) CheckStart(_ context.Context, c steps.StartCheck) (string, error) {
	if p.starts != nil {
		*p.starts++
	}
	if p.err != nil {
		return "", p.err
	}
	if p.refuse == nil {
		return "", nil
	}
	return p.refuse(c.Subject), nil
}

func (p triageProbe) CheckOutcome(_ context.Context, env steps.Env, done steps.Done) (json.RawMessage, error) {
	return p.check(env, done)
}

func (triageProbe) SummarizeOutcomes(in []json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`{"n":` + string(rune('0'+len(in))) + `}`), nil
}

func (h *harness) registerProbe(p triageProbe) {
	h.t.Helper()
	p.fakeAgent = fakeAgent{h: h, uses: "triage.run"}
	if err := h.reg.Register("triage.run", p); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) jobCount() int {
	h.t.Helper()
	var n int
	if err := h.db.QueryRowContext(h.t.Context(), `SELECT COUNT(*) FROM jobs`).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

func (h *harness) runsOn(workflowName string, number int) []Run {
	h.t.Helper()
	var out []Run
	for _, r := range h.runs() {
		if r.Subject.Number != number {
			continue
		}
		w, err := h.e.Workflow(h.t.Context(), r.WorkflowID)
		if err != nil {
			h.t.Fatal(err)
		}
		if w.Name == workflowName {
			out = append(out, r)
		}
	}
	return out
}

// An automatic trigger that a step type refuses (a reopened issue the
// assistant triaged already) starts no run and no job, so no model is asked;
// a command is never refused that way.
func TestStartCheckRefusesBeforeARun(t *testing.T) {
	h := newHarness(t)
	var asked int
	h.registerProbe(triageProbe{refuse: func(forge.Subject) string { return "The issue has a triage comment already." }, starts: &asked})
	h.save(template(t, "triage"))
	is := h.issue("alice", "Crash", "It crashes.")
	h.handle(issueEvent(forge.EventIssueReopened, is))
	h.settle()
	if n := len(h.runs()); n != 0 || h.jobCount() != 0 || asked != 1 {
		t.Fatalf("%d runs, %d jobs, %d checks after a refused trigger", n, h.jobCount(), asked)
	}
	if !strings.Contains(h.logs.String(), "refused before a run") {
		t.Error("the refusal is not in the log")
	}
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak triage"))
	h.settle()
	if n := len(h.runs()); n != 1 {
		t.Fatalf("%d runs, want the command to run", n)
	}
	if asked != 1 {
		t.Errorf("a command asked the start check (%d)", asked)
	}
}

// A check that cannot be answered (the forge is down) starts nothing and
// answers the event with an error, so it is delivered again.
func TestStartCheckFailureRetries(t *testing.T) {
	h := newHarness(t)
	h.registerProbe(triageProbe{err: errors.New("forge is down")})
	h.save(template(t, "triage"))
	is := h.issue("alice", "Crash", "It crashes.")
	ev := issueEvent(forge.EventIssueOpened, is)
	ev.Repo, ev.At = repoA, h.clock.Now()
	if err := h.e.Sink().Handle(t.Context(), h.repo, ev); err == nil {
		t.Fatal("the failed check was swallowed")
	}
	if len(h.runs()) != 0 {
		t.Fatalf("%d runs", len(h.runs()))
	}
	h.registerProbe(triageProbe{})
	if err := h.e.Sink().Handle(t.Context(), h.repo, ev); err != nil || len(h.runs()) != 1 {
		t.Fatalf("redelivery: %v, %d runs", err, len(h.runs()))
	}
}

// A command takes the place of the automatic run of the same workflow on
// the item, and an automatic trigger never takes the place of a run a person
// asked for.
func TestCommandReplacesAutomaticRun(t *testing.T) {
	h := newHarness(t)
	h.save(template(t, "triage"))
	is := h.issue("alice", "Crash", "It crashes.")
	h.handle(issueEvent(forge.EventIssueOpened, is))
	auto := h.only()
	if !auto.Automatic || !auto.Live() {
		t.Fatalf("automatic run %+v", auto)
	}
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak triage"))
	rs := h.runsOn("Issue triage", is.Number)
	if len(rs) != 2 {
		t.Fatalf("%d runs, want the replaced one and the command's", len(rs))
	}
	var asked Run
	for _, r := range rs {
		if r.ID == auto.ID {
			h.wantRun(r.ID, StateCancelled, "")
		} else {
			asked = r
		}
	}
	if asked.Automatic || !asked.Live() {
		t.Fatalf("the command's run is %+v", asked)
	}
	// An automatic trigger while the person's run is live is refused.
	h.handle(issueEvent(forge.EventIssueReopened, is))
	if rs := h.runsOn("Issue triage", is.Number); len(rs) != 2 {
		t.Fatalf("%d runs after a reopen over a person's run", len(rs))
	}
	h.wantRun(asked.ID, StateRunning, "")
	// Once it is over, an automatic trigger starts again (under its key a
	// finished run stands, so a new key is needed: a command again).
	h.settle()
	h.wantRun(asked.ID, StateDone, "")
}

// A bug label and a triage that finds a bug start one enrichment, whichever
// comes first.
func TestEnrichmentStartsOnceInBothOrders(t *testing.T) {
	t.Run("label first", func(t *testing.T) {
		h := newHarness(t)
		h.save(template(t, "triage"))
		h.save(template(t, "enrichment"))
		is := h.issue("alice", "Crash", "It crashes.", "bug")
		h.handle(issueEvent(forge.EventIssueOpened, is))
		h.settle()
		if n := len(h.runsOn("Bug enrichment", is.Number)); n != 1 {
			t.Fatalf("%d enrichments, want one", n)
		}
		if n := len(h.runsOn("Issue triage", is.Number)); n != 1 {
			t.Fatalf("%d triages", n)
		}
		if c := h.callCount("enrich.run"); c != 1 {
			t.Errorf("enrich ran %d times", c)
		}
		h.wantStep(h.runsOn("Issue triage", is.Number)[0].ID, "enrich", StateSkipped, "")
	})
	t.Run("triage first", func(t *testing.T) {
		h := newHarness(t)
		h.save(template(t, "triage"))
		h.save(template(t, "enrichment"))
		is := h.issue("alice", "Crash", "It crashes.")
		h.handle(issueEvent(forge.EventIssueOpened, is))
		h.settle()
		if n := len(h.runsOn("Bug enrichment", is.Number)); n != 1 {
			t.Fatalf("%d enrichments after the triage, want one", n)
		}
		is = h.forge.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Labels = []string{"bug"} })
		h.handle(issueEvent(forge.EventIssueUpdated, is))
		h.settle()
		if n := len(h.runsOn("Bug enrichment", is.Number)); n != 1 {
			t.Fatalf("%d enrichments after the label, want one", n)
		}
		if c := h.callCount("enrich.run"); c != 1 {
			t.Errorf("enrich ran %d times", c)
		}
	})
}

// The follow-up follows a bug triage, never in a dry run, and not when the
// workflow is missing or off.
func TestTriageFollowUp(t *testing.T) {
	t.Run("nothing written", func(t *testing.T) {
		// As the feature: a bug triage that published follows, whether or
		// not it changed anything.
		h := newHarness(t)
		h.save(template(t, "triage-with-writes"))
		h.save(template(t, "enrichment"))
		h.results["triage.run"] = func(int) string {
			return `{"outputs":{"result":{},"type":"bug","confidence":0.9,"labels":[],"draft":{"type":"bug"}}}`
		}
		is := h.issue("alice", "Crash", "It crashes.")
		h.handle(issueEvent(forge.EventIssueOpened, is))
		h.settle()
		if n := len(h.runsOn("Bug enrichment", is.Number)); n != 1 {
			t.Fatalf("%d enrichments after a bug triage that wrote nothing, want one", n)
		}
	})
	t.Run("dry run", func(t *testing.T) {
		h := newHarness(t)
		w := h.save(template(t, "triage-with-writes"))
		h.save(template(t, "enrichment"))
		is := h.issue("alice", "Crash", "It crashes.")
		if _, err := h.e.Start(t.Context(), StartRequest{WorkflowID: w.ID, RepositoryID: h.repo.ID, Subject: forge.IssueSubject(is.Number), DryRun: true, By: "maint"}); err != nil {
			t.Fatal(err)
		}
		h.settle()
		if n := len(h.runsOn("Bug enrichment", is.Number)); n != 0 {
			t.Fatalf("%d enrichments after a dry run", n)
		}
	})
	t.Run("no enrichment workflow", func(t *testing.T) {
		h := newHarness(t)
		h.save(template(t, "triage-with-writes"))
		is := h.issue("alice", "Crash", "It crashes.")
		h.handle(issueEvent(forge.EventIssueOpened, is))
		h.settle()
		r := h.wantRun(h.only().ID, StateDone, StateDone)
		h.wantStep(r.ID, "enrich", StateSkipped, "")
	})
	t.Run("one level deep", func(t *testing.T) {
		h := newHarness(t)
		h.save(template(t, "triage-with-writes"))
		h.save(template(t, "enrichment"))
		is := h.issue("alice", "Crash", "It crashes.")
		h.handle(issueEvent(forge.EventIssueOpened, is))
		h.settle()
		for _, r := range h.runsOn("Bug enrichment", is.Number) {
			if r.ParentRunID == "" {
				t.Errorf("an enrichment without a parent: %+v", r)
			}
		}
		if n := len(h.runs()); n != 2 {
			t.Errorf("%d runs, want the triage and one enrichment", n)
		}
	})
}

func (h *harness) triageWithCheck(check func(env steps.Env, done steps.Done) (json.RawMessage, error)) Run {
	h.t.Helper()
	h.registerProbe(triageProbe{check: check})
	h.save(template(h.t, "triage-with-writes"))
	is := h.issue("alice", "Crash", "It crashes.")
	h.handle(issueEvent(forge.EventIssueOpened, is))
	h.settle()
	return h.runsOn("Issue triage", is.Number)[0]
}

func (h *harness) outcomeOf(runID, stepID string) (check string, due bool, tries int) {
	h.t.Helper()
	var d *int64
	if err := h.db.QueryRowContext(h.t.Context(), `SELECT outcome_check, outcome_due_at, outcome_tries FROM run_steps
		WHERE run_id = ? AND step_id = ?`, runID, stepID).Scan(&check, &d, &tries); err != nil {
		h.t.Fatal(err)
	}
	return check, d != nil, tries
}

// The producer (triage) is checked once, OutcomeDelay after the first write
// that used its outputs, and the check sees the writes.
func TestOutcomeCheckOfAProducer(t *testing.T) {
	h := newHarness(t)
	var calls int
	var seen []steps.Write
	r := h.triageWithCheck(func(_ steps.Env, done steps.Done) (json.RawMessage, error) {
		calls++
		seen = done.Writes
		return json.RawMessage(`{"ok":true}`), nil
	})
	if _, due, _ := h.outcomeOf(r.ID, "triage"); !due {
		t.Fatal("the triage was not armed by its writes")
	}
	for _, id := range []string{"comment", "enrich", "labels"} {
		if check, due, _ := h.outcomeOf(r.ID, id); check != "" || (id != "comment" && id != "labels" && due) {
			t.Errorf("step %s: check %q due %v", id, check, due)
		}
	}
	h.do(func(e *Engine) error { e.checkOutcomes(t.Context()); return nil })
	if calls != 0 {
		t.Fatal("checked before the delay")
	}
	h.clock.Advance(OutcomeDelay + time.Minute)
	h.do(func(e *Engine) error { e.checkOutcomes(t.Context()); return nil })
	h.do(func(e *Engine) error { e.checkOutcomes(t.Context()); return nil })
	if calls != 1 {
		t.Fatalf("checked %d times, want once", calls)
	}
	var uses []string
	for _, w := range seen {
		uses = append(uses, w.Uses)
	}
	for _, want := range []string{"triage.post", "forge.add_labels", "forge.assign", "forge.set_issue_type"} {
		if !slices.Contains(uses, want) {
			t.Errorf("writes %v lack %s", uses, want)
		}
	}
	if check, due, _ := h.outcomeOf(r.ID, "triage"); check != `{"ok":true}` || due {
		t.Errorf("outcome %q due %v", check, due)
	}
}

// A dry run, and a triage that wrote nothing, are never armed.
func TestOutcomeNotArmedWithoutAWrite(t *testing.T) {
	h := newHarness(t)
	h.registerProbe(triageProbe{check: func(steps.Env, steps.Done) (json.RawMessage, error) { return json.RawMessage(`{}`), nil }})
	w := h.save(template(t, "triage-with-writes"))
	is := h.issue("alice", "Crash", "It crashes.")
	run, err := h.e.Start(t.Context(), StartRequest{WorkflowID: w.ID, RepositoryID: h.repo.ID, Subject: forge.IssueSubject(is.Number), DryRun: true, By: "maint"})
	if err != nil {
		t.Fatal(err)
	}
	h.settle()
	if _, due, _ := h.outcomeOf(run.ID, "triage"); due {
		t.Error("a dry run was armed")
	}
}

func TestOutcomeCheckFailures(t *testing.T) {
	t.Run("gone", func(t *testing.T) {
		h := newHarness(t)
		r := h.triageWithCheck(func(steps.Env, steps.Done) (json.RawMessage, error) { return nil, forge.ErrNotFound })
		h.clock.Advance(OutcomeDelay + time.Minute)
		h.do(func(e *Engine) error { e.checkOutcomes(t.Context()); return nil })
		if check, due, _ := h.outcomeOf(r.ID, "triage"); check != `{"gone":true}` || due {
			t.Errorf("outcome %q due %v", check, due)
		}
	})
	t.Run("rate limit uses no try", func(t *testing.T) {
		h := newHarness(t)
		retry := h.clock.Now().Add(OutcomeDelay + 3*time.Hour)
		r := h.triageWithCheck(func(steps.Env, steps.Done) (json.RawMessage, error) {
			return nil, &forge.RateLimitError{RetryAt: retry}
		})
		h.clock.Advance(OutcomeDelay + time.Minute)
		h.do(func(e *Engine) error { e.checkOutcomes(t.Context()); return nil })
		if check, due, tries := h.outcomeOf(r.ID, "triage"); check != "" || !due || tries != 0 {
			t.Errorf("outcome %q due %v tries %d", check, due, tries)
		}
	})
	t.Run("tries with backoff, then given up", func(t *testing.T) {
		h := newHarness(t)
		var calls int
		r := h.triageWithCheck(func(steps.Env, steps.Done) (json.RawMessage, error) {
			calls++
			return nil, errors.New("forge is down")
		})
		h.clock.Advance(OutcomeDelay + time.Minute)
		for i := range maxOutcomeTries {
			h.do(func(e *Engine) error { e.checkOutcomes(t.Context()); return nil })
			if calls != i+1 {
				t.Fatalf("try %d: %d calls", i+1, calls)
			}
			// Within the backoff nothing is tried again.
			h.do(func(e *Engine) error { e.checkOutcomes(t.Context()); return nil })
			if calls != i+1 {
				t.Fatalf("try %d repeated within its backoff", i+1)
			}
			h.clock.Advance(outcomeBackoff << i)
		}
		h.do(func(e *Engine) error { e.checkOutcomes(t.Context()); return nil })
		if check, due, tries := h.outcomeOf(r.ID, "triage"); calls != maxOutcomeTries || check != "" || due || tries != maxOutcomeTries {
			t.Errorf("calls %d outcome %q due %v tries %d", calls, check, due, tries)
		}
	})
	t.Run("too old", func(t *testing.T) {
		h := newHarness(t)
		var calls int
		r := h.triageWithCheck(func(steps.Env, steps.Done) (json.RawMessage, error) { calls++; return json.RawMessage(`{}`), nil })
		h.clock.Advance(outcomeMaxAge + time.Hour)
		h.do(func(e *Engine) error { e.checkOutcomes(t.Context()); return nil })
		if check, _, _ := h.outcomeOf(r.ID, "triage"); calls != 0 || check != "" {
			t.Errorf("calls %d outcome %q", calls, check)
		}
	})
	t.Run("a few per tick", func(t *testing.T) {
		h := newHarness(t)
		var calls int
		h.registerProbe(triageProbe{check: func(steps.Env, steps.Done) (json.RawMessage, error) { calls++; return json.RawMessage(`{}`), nil }})
		h.save(template(t, "triage-with-writes"))
		for range 5 {
			is := h.issue("alice", "Crash", "It crashes.")
			h.handle(issueEvent(forge.EventIssueOpened, is))
			h.settle()
		}
		h.clock.Advance(OutcomeDelay + time.Minute)
		h.do(func(e *Engine) error { e.checkOutcomes(t.Context()); return nil })
		if calls != maxOutcomesPerTick {
			t.Errorf("%d checks in one tick, want %d", calls, maxOutcomesPerTick)
		}
	})
}

// The summary window reads only the database: what is checked, what waits.
func TestOutcomeWindows(t *testing.T) {
	h := newHarness(t)
	h.registerProbe(triageProbe{check: func(steps.Env, steps.Done) (json.RawMessage, error) { return json.RawMessage(`{"a":1}`), nil }})
	w := h.save(template(t, "triage-with-writes"))
	h.handle(issueEvent(forge.EventIssueOpened, h.issue("alice", "One", "")))
	h.settle()
	h.clock.Advance(OutcomeDelay + time.Minute)
	h.do(func(e *Engine) error { e.checkOutcomes(t.Context()); return nil })
	h.handle(issueEvent(forge.EventIssueOpened, h.issue("alice", "Two", "")))
	h.settle()
	h.forge.FailNext("GetIssue", errors.New("must not be called"))
	wins, err := h.e.OutcomeWindows(t.Context(), w.ID, h.repo.ID, h.clock.Now().Add(-10*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(wins) != 1 || wins[0].StepID != "triage" || len(wins[0].Outcomes) != 1 || wins[0].Pending != 1 || wins[0].Delay != OutcomeDelay {
		t.Fatalf("windows = %+v", wins)
	}
	if sum, ok, err := h.e.SummarizeOutcomes(wins[0].Uses, wins[0].Outcomes); err != nil || !ok || string(sum) != `{"n":1}` {
		t.Fatalf("summary = %s %v %v", sum, ok, err)
	}
	none, err := h.e.OutcomeWindows(t.Context(), w.ID, h.repo.ID, h.clock.Now().Add(time.Hour))
	if err != nil || len(none) != 0 {
		t.Errorf("windows after the end = %+v %v", none, err)
	}
}

// A person's live run stands in the way of an automatic trigger and of the
// triage's follow-up: neither replaces nor doubles it.
func TestPersonsRunIsNotReplacedByAutomaticStarts(t *testing.T) {
	t.Run("label trigger", func(t *testing.T) {
		h := newHarness(t)
		h.save(template(t, "enrichment"))
		is := h.issue("alice", "Crash", "It crashes.")
		h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak enrich"))
		asked := h.only()
		is = h.forge.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Labels = []string{"bug"} })
		h.handle(issueEvent(forge.EventIssueUpdated, is))
		if rs := h.runs(); len(rs) != 1 || rs[0].ID != asked.ID || !rs[0].Live() {
			t.Fatalf("runs %+v, want only the live one somebody asked for", rs)
		}
	})
	t.Run("follow-up", func(t *testing.T) {
		h := newHarness(t)
		h.save(template(t, "triage-with-writes"))
		h.save(template(t, "enrichment"))
		is := h.issue("alice", "Crash", "It crashes.")
		// While the triage runs, a person asks for an enrichment.
		asked := false
		h.behave["forge.assign"] = func(ctx context.Context, env steps.Env, _ *steps.Claim) (steps.Result, error) {
			if !asked {
				asked = true
				c := h.forge.AddComment(repoA, env.Item.Subject, "maint", "/oak enrich")
				ev := forge.Event{Kind: forge.EventCommentCreated, Repo: repoA, Subject: env.Item.Subject, Comment: &c, At: h.clock.Now()}
				if err := h.e.Sink().Handle(ctx, h.repo, ev); err != nil {
					return steps.Result{}, err
				}
			}
			return steps.Result{Outputs: map[string]any{}, Preview: &steps.Preview{Kind: "assign", Posted: true}}, nil
		}
		h.handle(issueEvent(forge.EventIssueOpened, is))
		h.settle()
		rs := h.runsOn("Bug enrichment", is.Number)
		if len(rs) != 1 || rs[0].Automatic || rs[0].ParentRunID != "" {
			t.Fatalf("enrichment runs %d, want only the one somebody asked for", len(rs))
		}
		h.wantStep(h.runsOn("Issue triage", is.Number)[0].ID, "enrich", StateSkipped, "")
	})
}

// Backfill covers open issues nobody handled, under the automatic trigger's
// key, with the legacy sentences for the rest.
func TestBackfill(t *testing.T) {
	h := newHarness(t)
	var triaged = map[int]bool{}
	h.registerProbe(triageProbe{refuse: func(s forge.Subject) string {
		if triaged[s.Number] {
			return "The issue has a triage comment already."
		}
		return ""
	}})
	w := h.save(template(t, "triage"))
	fresh := h.issue("alice", "Old crash", "")
	auto := h.issue("bob", "New crash", "")
	commented := h.issue("carol", "Commented", "")
	triaged[commented.Number] = true
	closed := h.issue("dave", "Closed", "")
	h.forge.UpdateIssue(repoA, closed.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
	own := h.forge.AddIssue(repoA, "oak-bot[bot]", "Own", "")

	res, err := h.e.Backfill(t.Context(), BackfillRequest{WorkflowID: w.ID, RepositoryID: h.repo.ID, Numbers: []int{fresh.Number}, By: "maint"})
	if err != nil || len(res.Started) != 1 || res.Started[0].Automatic {
		t.Fatalf("Backfill = %+v, %v", res, err)
	}
	// The poller then reports both as opened: the backfilled one gets no
	// second run, the other one its automatic run.
	for _, is := range []forge.Issue{fresh, auto} {
		h.handle(issueEvent(forge.EventIssueOpened, is))
	}
	h.settle()
	if n := len(h.runs()); n != 2 {
		t.Fatalf("%d runs, want one per issue", n)
	}
	res, err = h.e.Backfill(t.Context(), BackfillRequest{WorkflowID: w.ID, RepositoryID: h.repo.ID,
		Numbers: []int{auto.Number, fresh.Number, commented.Number, closed.Number, own.Number, 999, fresh.Number}})
	if err != nil || len(res.Started) != 0 {
		t.Fatalf("Backfill = %+v, %v", res, err)
	}
	want := map[int]string{
		auto.Number:      "It was handled already.",
		fresh.Number:     "It was handled already.",
		commented.Number: "It was handled already.",
		closed.Number:    "It is not open any more, or it is not something this workflow runs on.",
		own.Number:       "It is not open any more, or it is not something this workflow runs on.",
		999:              "It is not open any more, or it is not something this workflow runs on.",
	}
	if len(res.Skipped) != len(want) {
		t.Fatalf("skipped %+v", res.Skipped)
	}
	for _, s := range res.Skipped {
		if want[s.Number] != s.Reason {
			t.Errorf("#%d skipped with %q, want %q", s.Number, s.Reason, want[s.Number])
		}
	}
	if n := len(h.runs()); n != 2 {
		t.Errorf("%d runs after the skipped backfill", n)
	}
}

func TestBackfillLimitsAndRetries(t *testing.T) {
	h := newHarness(t)
	w := h.save(template(t, "triage"))
	var nums []int
	for range MaxBackfill + 1 {
		nums = append(nums, 1)
	}
	if _, err := h.e.Backfill(t.Context(), BackfillRequest{WorkflowID: w.ID, RepositoryID: h.repo.ID, Numbers: nums}); err == nil ||
		!strings.Contains(err.Error(), "at most 100") {
		t.Errorf("too many: %v", err)
	}
	// A failed run under the key makes room for the backfill.
	is := h.issue("alice", "Crash", "")
	h.results["triage.run"] = func(int) string { return failJob }
	h.handle(issueEvent(forge.EventIssueOpened, is))
	h.settle()
	h.wantRun(h.only().ID, StateFailed, StateFailed)
	delete(h.results, "triage.run")
	res, err := h.e.Backfill(t.Context(), BackfillRequest{WorkflowID: w.ID, RepositoryID: h.repo.ID, Numbers: []int{is.Number}})
	if err != nil || len(res.Started) != 1 {
		t.Fatalf("Backfill after a failed run = %+v, %v", res, err)
	}
	h.settle()
	h.wantRun(res.Started[0].ID, StateDone, StateDone)
	// A dry run backfill is not a real run: it neither stands in the way
	// nor is capped.
	other := h.issue("bob", "Other", "")
	dry, err := h.e.Backfill(t.Context(), BackfillRequest{WorkflowID: w.ID, RepositoryID: h.repo.ID, Numbers: []int{other.Number}, DryRun: true})
	if err != nil || len(dry.Started) != 1 || !dry.Started[0].DryRun {
		t.Fatalf("dry Backfill = %+v, %v", dry, err)
	}
	h.settle()
	again, err := h.e.Backfill(t.Context(), BackfillRequest{WorkflowID: w.ID, RepositoryID: h.repo.ID, Numbers: []int{other.Number}})
	if err != nil || len(again.Started) != 1 {
		t.Fatalf("Backfill after a dry run = %+v, %v", again, err)
	}
	if _, err := h.e.Backfill(t.Context(), BackfillRequest{WorkflowID: "wf_nope", RepositoryID: h.repo.ID}); err == nil {
		t.Error("an unknown workflow was accepted")
	}
}

// The provenance of an input: rendered only when the whole value is one
// reference to an output the catalog marks as rendered (the enrichment
// comment), never for another output of the same step or text around it.
func TestProvenance(t *testing.T) {
	h := newHarness(t)
	var got []steps.Env
	h.behave["forge.comment"] = func(_ context.Context, env steps.Env, _ *steps.Claim) (steps.Result, error) {
		got = append(got, env)
		return steps.Result{Outputs: map[string]any{}, Preview: &steps.Preview{Kind: "comment"}}, nil
	}
	d := template(t, "enrichment")
	d.Steps = append(d.Steps,
		workflow.Step{ID: "severity", Uses: "forge.comment", With: map[string]any{"body": "{{ steps.enrich.severity }}"}},
		workflow.Step{ID: "around", Uses: "forge.comment", With: map[string]any{"body": "Note: {{ steps.enrich.comment }}"}})
	h.save(d)
	is := h.issue("alice", "Crash", "It crashes.", "bug")
	h.handle(issueEvent(forge.EventIssueOpened, is))
	h.settle()
	if len(got) != 3 || got[0].Provenance["body"] != steps.ProvRendered {
		t.Fatalf("provenance of the comment body: %+v", got)
	}
	if got[0].Provenance["marker"] != steps.ProvAuthored {
		t.Errorf("provenance of the marker: %v", got[0].Provenance["marker"])
	}
	for _, e := range got[1:] {
		if p := e.Provenance["body"]; p == steps.ProvRendered || p == steps.ProvAuthored {
			t.Errorf("step %s: provenance %q", e.Step.ID, p)
		}
	}
}

// A step's note reaches the row: stored, bounded and shown.
func TestStepNoteIsStored(t *testing.T) {
	h := newHarness(t)
	h.behave["triage.post"] = func(_ context.Context, _ steps.Env, _ *steps.Claim) (steps.Result, error) {
		return steps.Result{Outputs: map[string]any{}, Note: strings.Repeat("n", 2000), Preview: &steps.Preview{Kind: "comment"}}, nil
	}
	h.save(template(t, "triage-with-writes"))
	h.save(template(t, "enrichment"))
	is := h.issue("alice", "Crash", "It crashes.")
	h.handle(issueEvent(forge.EventIssueOpened, is))
	h.settle()
	r := h.runsOn("Issue triage", is.Number)[0]
	c := h.wantStep(r.ID, "comment", StateDone, "")
	if len(c.Note) > 520 || len(c.Note) < 400 {
		t.Errorf("comment note has %d bytes, want it cut near 500", len(c.Note))
	}
	e := h.wantStep(r.ID, "enrich", StateDone, "")
	if e.Note != `Started the workflow "Bug enrichment".` {
		t.Errorf("workflow.start note %q", e.Note)
	}
	if n := h.wantStep(r.ID, "labels", StateDone, "").Note; n != "" {
		t.Errorf("a step without a note has %q", n)
	}
}

// A retried step starts without the sentence of its earlier try.
func TestRetryClearsTheNote(t *testing.T) {
	h := newHarness(t)
	h.save(template(t, "triage-with-writes"))
	h.behave["triage.post"] = failAction
	is := h.issue("alice", "Crash", "It crashes.")
	h.handle(issueEvent(forge.EventIssueOpened, is))
	h.settle()
	r := h.only()
	if _, err := h.db.ExecContext(t.Context(), `UPDATE run_steps SET note = 'old' WHERE run_id = ? AND step_id = 'comment'`, r.ID); err != nil {
		t.Fatal(err)
	}
	h.wantRun(r.ID, StateFailed, "")
	delete(h.behave, "triage.post")
	if _, err := h.e.Retry(t.Context(), r.ID); err != nil {
		t.Fatal(err)
	}
	if n := h.wantStep(r.ID, "comment", StateRunning, "").Note; n != "" {
		t.Errorf("note after the retry %q", n)
	}
}

// The review template runs once per head, so a push makes a handled pull request
// new again. Drafts can be picked; issue numbers and the assistant's own pull
// requests are skipped.
func TestBackfillPulls(t *testing.T) {
	h := newHarness(t)
	w := h.save(template(t, "review"))
	pull := func(author string, draft bool) forge.PullRequest {
		return h.forge.AddPull(repoA, forge.PullRequest{Title: "Change", Author: forge.User{Login: author}, HeadRef: "change", Draft: draft})
	}
	ready, draft, own := pull("alice", false), pull("bob", true), pull("oak-bot[bot]", false)
	is := h.issue("alice", "Crash", "")
	statuses := func() map[int]string {
		t.Helper()
		p, err := h.e.PlanBackfill(t.Context(), w.ID, h.repo.ID, true)
		if err != nil {
			t.Fatal(err)
		}
		out := map[int]string{}
		for _, c := range p.Candidates {
			if c.Draft != (c.Number == draft.Number) {
				t.Errorf("#%d draft = %v", c.Number, c.Draft)
			}
			out[c.Number] = c.Status
		}
		return out
	}
	start := func(nums ...int) BackfillResult {
		t.Helper()
		res, err := h.e.Backfill(t.Context(), BackfillRequest{WorkflowID: w.ID, RepositoryID: h.repo.ID, Pulls: true, Numbers: nums, By: "maint"})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if got, want := statuses(), map[int]string{ready.Number: BackfillNew, draft.Number: BackfillNew}; !maps.Equal(got, want) {
		t.Fatalf("plan = %v, want %v", got, want)
	}

	res := start(ready.Number, draft.Number, own.Number, is.Number)
	if len(res.Started) != 2 || len(res.Skipped) != 2 {
		t.Fatalf("Backfill = %+v", res)
	}
	for _, r := range res.Started {
		if !r.Subject.Pull || r.Automatic || StartedByOf(r).Kind != StartedByManual {
			t.Errorf("run = %+v", r)
		}
	}
	if got := statuses(); got[ready.Number] != BackfillActive {
		t.Errorf("while it runs = %v", got)
	}
	// A push does not free a pull request whose run is still going.
	h.forge.PushPull(repoA, draft.Number, "feedface")
	if got := statuses(); got[draft.Number] != BackfillActive {
		t.Errorf("pushed while it runs = %v", got)
	}
	h.settle()
	for _, r := range res.Started {
		h.wantRun(r.ID, StateDone, StateDone)
	}

	if got := statuses(); got[ready.Number] != BackfillDone || got[draft.Number] != BackfillNew {
		t.Errorf("after the runs = %v", got)
	}
	res = start(ready.Number, draft.Number)
	if len(res.Started) != 1 || res.Started[0].Subject.Number != draft.Number ||
		len(res.Skipped) != 1 || res.Skipped[0].Reason != "It was handled already." {
		t.Fatalf("second Backfill = %+v", res)
	}
}
