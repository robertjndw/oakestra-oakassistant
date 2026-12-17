package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Decider answers the questions of a workflow's if (ask). Package decider
// implements it against the decision model and the language model; the
// engine only needs the answer and stores it before acting on it. An error
// means no model answered: the run fails visibly and can be retried.
type Decider interface {
	Decide(ctx context.Context, q Question) (Answer, error)
}

// Question is one ask of a workflow's if, with the item it is about.
type Question struct {
	Text      string
	Threshold float64
	// Subject is the item as untrusted text (title, body, author, labels,
	// changed paths), capped at maxSubjectBytes; the decider fences it.
	Subject string
	RunID   string
}

// Answer is a model's answer: Yes when the probability of yes reaches the
// threshold. A language model gives no probability, only yes (1) or no (0)
// and its reason.
type Answer struct {
	Yes         bool
	Probability float64
	Reason      string
	// Source is SourceDecisionModel or SourceLanguageModel, Model the
	// model's name. Fallback is true when the decision model was asked
	// first and did not answer.
	Source   string
	Model    string
	Fallback bool
}

// Sources of an Answer.
const (
	SourceDecisionModel = "decision_model"
	SourceLanguageModel = "language_model"
)

const maxSubjectBytes = 32 << 10

// errAskStored makes Evaluate stop after one new answer: the answer is
// stored first and the condition evaluated again from storage, so a crash
// never acts on an answer that was not kept.
var errAskStored = errors.New("engine: answer stored")

// decideCondition settles the workflow's if once per run: field checks
// from the data, each question from its stored answer or, when there is
// none yet, from the decider (stored before anything acts on it). A "no"
// stores the run as skipped with the question, the probability and the
// reason; an error fails the run visibly, so it can be retried.
func (e *Engine) decideCondition(ctx context.Context, st *state) error {
	if reason, err := e.runVisibility(ctx, st); err != nil {
		return err
	} else if reason != "" {
		return e.endRun(ctx, st, []string{StateRunning}, ending{state: StateFailed, outcome: StateFailed, reason: reason})
	}
	if st.def.If == nil {
		return e.setCond(ctx, st)
	}
	data := map[string]any{"item": st.run.Data["item"], "event": st.run.Data["event"]}
	var subject *string
	var asked *struct {
		q string
		a Answer
	}
	var missed string
	ok, err := workflow.Evaluate(st.def.If, data, func(q string, threshold float64) (bool, error) {
		if d, ok := st.run.Decisions[q]; ok {
			missed = q
			return d.Yes, nil
		}
		if e.o.Decider == nil {
			return false, errNoDecider
		}
		if subject == nil {
			text, err := e.decisionSubject(ctx, st)
			if err != nil {
				return false, &retryLater{err}
			}
			subject = &text
		}
		e.at("decide")
		cctx, cancel := e.callCtx(ctx)
		defer cancel()
		a, err := e.o.Decider.Decide(cctx, Question{Text: q, Threshold: threshold, Subject: *subject, RunID: st.run.ID})
		if err != nil && ctx.Err() != nil {
			// A shutdown says nothing about the model: ask again after the
			// restart. A call past its deadline fails the run like any other
			// error, or a model that hangs would keep it running for good.
			return false, &retryLater{err}
		}
		if err != nil {
			return false, err
		}
		asked = &struct {
			q string
			a Answer
		}{q, a}
		return false, errAskStored
	})
	if rl, ok := errors.AsType[*retryLater](err); ok {
		return rl.err
	}
	switch {
	case errors.Is(err, errAskStored):
		return e.storeAnswer(ctx, st, asked.q, asked.a)
	case errors.Is(err, errNoDecider):
		return e.endRun(ctx, st, []string{StateRunning}, ending{state: StateFailed, outcome: StateFailed,
			reason: "The workflow asks the decision model a question, but no decision model is set up."})
	case err != nil:
		e.log.Warn("engine: decision failed", "run", st.run.ID, "err", err)
		return e.endRun(ctx, st, []string{StateRunning}, ending{state: StateFailed, outcome: StateFailed,
			reason: "The decision model and the language model could not answer the workflow's question; retry the run once one of them is reachable."})
	case !ok:
		reason := "The workflow's condition did not hold."
		if missed != "" {
			// The answer may have caused it either way: under not, a yes does.
			d := st.run.Decisions[missed]
			answer := "no"
			if d.Yes {
				answer = "yes"
			}
			reason = skipReason(d, answer, missed)
		}
		return e.endRun(ctx, st, []string{StateRunning}, ending{state: StateSkipped, outcome: StateSkipped, reason: reason})
	}
	return e.setCond(ctx, st)
}

var errNoDecider = errors.New("engine: no decider")

func (e *Engine) storeAnswer(ctx context.Context, st *state, q string, a Answer) error {
	ds := maps.Clone(st.run.Decisions)
	if ds == nil {
		ds = map[string]Decision{}
	}
	ds[q] = Decision{Yes: a.Yes, Probability: a.Probability, Reason: clipText(a.Reason, 1000), Source: a.Source,
		Model: clipText(a.Model, 200), Fallback: a.Fallback}
	return e.tx(ctx, "store-answer", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE runs SET decisions = ?, `+bumpRun+` WHERE id = ? AND state = 'running' AND cond_state = ''`,
			mustJSON(ds), store.Millis(e.now()), st.run.ID)
		return err
	})
}

func (e *Engine) setCond(ctx context.Context, st *state) error {
	return e.tx(ctx, "cond-yes", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE runs SET cond_state = 'yes', `+bumpRun+` WHERE id = ? AND state = 'running' AND cond_state = ''`,
			store.Millis(e.now()), st.run.ID)
		return err
	})
}

// skipReason is the sentence of a run its condition skipped, naming the
// model that answered: a probability only comes from the decision model.
func skipReason(d Decision, answer, question string) string {
	var reason string
	if d.Source == SourceLanguageModel {
		reason = fmt.Sprintf("The workflow's condition did not hold; the language model answered %s to %q.", answer, question)
		if d.Fallback {
			reason += " The decision model did not answer, so the language model decided."
		}
	} else {
		reason = fmt.Sprintf("The workflow's condition did not hold; the decision model answered %s to %q (probability of yes %.2f).",
			answer, question, d.Probability)
	}
	if d.Reason != "" {
		reason += " " + clipText(d.Reason, 500)
	}
	return reason
}

// maxChangedPaths caps the changed paths a decision is shown.
const maxChangedPaths = 300

// decisionSubject is the run's item as a decision reads it. For a pull
// request the changed paths are read from the forge, since the stored item
// does not carry them; trouble reading them is retried, not decided
// without them.
func (e *Engine) decisionSubject(ctx context.Context, st *state) (string, error) {
	if st.run.ItemLess {
		// No item: the event is what the question is about, a webhook's
		// body included. The decider fences it like an item; it is capped
		// here like one.
		ev, _ := st.run.Data["event"].(map[string]any)
		return clipText("event: "+mustJSON(ev), maxSubjectBytes), nil
	}
	item, _ := st.run.Data["item"].(map[string]any)
	if !st.run.Subject.Pull {
		return subjectText(item), nil
	}
	repo, err := e.o.Repos.GetRepository(ctx, st.run.RepositoryID)
	if err != nil {
		return "", err
	}
	fg, err := e.o.Forges.ForConnection(ctx, repo.ConnectionID)
	if err != nil {
		return "", err
	}
	cctx, cancel := e.callCtx(ctx)
	defer cancel()
	d, err := fg.GetPullDiff(cctx, repo.Repo, st.run.Subject.Number)
	if err != nil {
		return "", err
	}
	paths := make([]any, 0, min(len(d.Files), maxChangedPaths))
	for i, f := range d.Files {
		if i == maxChangedPaths {
			break
		}
		paths = append(paths, f.Path)
	}
	withPaths := maps.Clone(item)
	if withPaths == nil {
		withPaths = map[string]any{}
	}
	withPaths["changed_paths"] = paths
	return subjectText(withPaths), nil
}

// subjectText is the item as plain text for a decision, capped.
func subjectText(v any) string {
	m, _ := v.(map[string]any)
	var b strings.Builder
	line := func(k string) {
		if s, ok := m[k].(string); ok && s != "" {
			fmt.Fprintf(&b, "%s: %s\n", k, s)
		}
	}
	line("title")
	line("author")
	if ls, ok := m["labels"].([]any); ok && len(ls) > 0 {
		parts := make([]string, 0, len(ls))
		for _, l := range ls {
			if s, ok := l.(string); ok {
				parts = append(parts, s)
			}
		}
		fmt.Fprintf(&b, "labels: %s\n", strings.Join(parts, ", "))
	}
	if ps, ok := m["changed_paths"].([]any); ok && len(ps) > 0 {
		b.WriteString("changed paths:\n")
		for _, p := range ps {
			if s, ok := p.(string); ok {
				b.WriteString("  " + s + "\n")
			}
		}
	}
	if s, ok := m["body"].(string); ok && s != "" {
		b.WriteString("\n" + s)
	}
	return clipText(b.String(), maxSubjectBytes)
}

// retryLater carries an error the run backs off on instead of failing.
type retryLater struct{ err error }

func (r *retryLater) Error() string { return r.err.Error() }
func (r *retryLater) Unwrap() error { return r.err }
