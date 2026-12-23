package decide

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

const bot = "oak-bot[bot]"

var repo = forge.Repo{Owner: "oak", Name: "app"}

// fakeDecider records the questions it gets and answers with answer or err.
type fakeDecider struct {
	got    []steps.Question
	answer steps.Answer
	err    error
}

func (d *fakeDecider) Decide(_ context.Context, q steps.Question) (steps.Answer, error) {
	d.got = append(d.got, q)
	return d.answer, d.err
}

type fixture struct {
	fg    *forgetest.Fake
	issue forge.Issue
	pull  forge.PullRequest
}

func setup(t *testing.T) *fixture {
	t.Helper()
	fg := forgetest.New(bot)
	fg.AddRepo(repo)
	is := fg.AddIssue(repo, "carol", "Crash on start", "It crashes.")
	pr := fg.AddPull(repo, forge.PullRequest{Title: "Add retries", Body: "Retries the call.", Author: forge.User{Login: "alice"},
		Labels: []string{"api"}, HeadSHA: "h", HeadRef: "feature", BaseRef: "main"})
	fg.SetDiff(repo, pr.Number, forge.Diff{Files: []forge.FilePatch{{Path: "api/retry.go", Status: "modified", Additions: 3, Patch: "+retry()"}}})
	fg.AddComment(repo, forge.PullSubject(pr.Number), "bob", "Please document it.")
	fg.AddComment(repo, forge.PullSubject(pr.Number), bot, "my own comment")
	return &fixture{fg: fg, issue: is, pull: pr}
}

// env resolves with as the engine does, so defaults are filled in.
func (f *fixture) env(t *testing.T, s forge.Subject, d steps.Decider, with map[string]any) steps.Env {
	t.Helper()
	in, err := workflow.ResolveInputs(Block().Type, with, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	e := steps.Env{Run: steps.Run{ID: "run1"}, Step: steps.Info{ID: "ask", Path: "steps[0]", Uses: Step, Attempt: 1}, Inputs: in,
		Data: map[string]any{}}
	if d != nil {
		e.Decider = d
	}
	if f != nil {
		r := forge.Repository{ID: "r1", ConnectionID: "c1", Repo: repo}
		e.Repository, e.Target, e.Forge, e.TargetForge = r, r, f.fg, f.fg
		e.Item = steps.Item{Subject: s}
	}
	return e
}

func failReason(t *testing.T, err error) string {
	t.Helper()
	fe, ok := errors.AsType[*steps.FailError](err)
	if !ok {
		t.Fatalf("err = %v, want a failure", err)
	}
	return fe.Reason
}

func TestYesNoOutputsAndThreshold(t *testing.T) {
	f := setup(t)
	d := &fakeDecider{answer: steps.Answer{Yes: true, Probability: 0.83, Reason: "It changes a public API.", Source: steps.SourceDecisionModel, Model: "sys1"}}
	env := f.env(t, forge.PullSubject(f.pull.Number), d, map[string]any{
		"question": "Does this need docs?", "threshold": 0.6, "context": []any{"item", "item.diff", "item.comments"}})
	res, err := New().Run(t.Context(), env, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.got) != 1 {
		t.Fatalf("asked %d times", len(d.got))
	}
	q := d.got[0]
	if q.Text != "Does this need docs?" || q.Kind != steps.QuestionYesNo || q.Threshold != 0.6 || q.RunID != "run1" || q.Choices != nil {
		t.Errorf("question = %+v", q)
	}
	for _, want := range []string{"pull request #", "title: Add retries", "author: alice", "labels: api", "Retries the call.",
		"modified api/retry.go (+3 -0)", "+retry()", "bob wrote:", "Please document it."} {
		if !strings.Contains(q.Subject, want) {
			t.Errorf("subject lacks %q:\n%s", want, q.Subject)
		}
	}
	if strings.Contains(q.Subject, "my own comment") {
		t.Errorf("subject holds the assistant's own comment:\n%s", q.Subject)
	}
	o := res.Outputs
	if o["yes"] != true || o["probability"] != 0.83 || o["reason"] != "It changes a public API." || o["model"] != "sys1" ||
		o["source"] != steps.SourceDecisionModel {
		t.Errorf("outputs = %v", o)
	}
	if _, ok := o["choice"]; ok {
		t.Errorf("a yes_no answer has a choice output: %v", o)
	}
	if !strings.Contains(res.Note, "decision model answered yes") || !strings.Contains(res.Note, "0.83") {
		t.Errorf("note = %q", res.Note)
	}
	if res.Preview != nil {
		t.Errorf("a step that writes nothing has a preview: %+v", res.Preview)
	}
}

func TestDefaultThreshold(t *testing.T) {
	f := setup(t)
	d := &fakeDecider{answer: steps.Answer{Source: steps.SourceLanguageModel, Model: "llm", Fallback: true}}
	res, err := New().Run(t.Context(), f.env(t, forge.IssueSubject(f.issue.Number), d, map[string]any{"question": "Is it a bug?", "context": []any{"item"}}), nil)
	if err != nil {
		t.Fatal(err)
	}
	if d.got[0].Threshold != DefaultThreshold {
		t.Errorf("threshold = %v", d.got[0].Threshold)
	}
	if res.Outputs["yes"] != false {
		t.Errorf("outputs = %v", res.Outputs)
	}
	// An empty reason is still an output, so a step that places it runs.
	if r, ok := res.Outputs["reason"]; !ok || r != "" {
		t.Errorf("reason = %v, %v; want an empty output", r, ok)
	}
	if !strings.Contains(res.Note, "language model answered no") || !strings.Contains(res.Note, "decision model did not answer") {
		t.Errorf("note = %q", res.Note)
	}
}

func TestChoiceUsesTheAuthorsSpelling(t *testing.T) {
	f := setup(t)
	d := &fakeDecider{answer: steps.Answer{Choice: "docs needed", Probability: 0.9, Source: steps.SourceDecisionModel, Model: "sys1"}}
	env := f.env(t, forge.PullSubject(f.pull.Number), d, map[string]any{
		"question": "What does it need?", "kind": "choice", "choices": []any{"Nothing", "Docs needed"}, "context": []any{"item"}})
	res, err := New().Run(t.Context(), env, nil)
	if err != nil {
		t.Fatal(err)
	}
	q := d.got[0]
	if q.Kind != steps.QuestionChoice || len(q.Choices) != 2 || q.Threshold != 0 {
		t.Errorf("question = %+v", q)
	}
	if res.Outputs["choice"] != "Docs needed" {
		t.Errorf("choice = %v", res.Outputs["choice"])
	}
	if _, ok := res.Outputs["yes"]; ok {
		t.Errorf("a choice answer has a yes output: %v", res.Outputs)
	}
	if !strings.Contains(res.Note, `chose "Docs needed"`) {
		t.Errorf("note = %q", res.Note)
	}
}

func TestChoiceOutsideTheListFails(t *testing.T) {
	f := setup(t)
	d := &fakeDecider{answer: steps.Answer{Choice: "Something else", Source: steps.SourceLanguageModel}}
	env := f.env(t, forge.PullSubject(f.pull.Number), d, map[string]any{
		"question": "What does it need?", "kind": "choice", "choices": []any{"Nothing", "Docs"}, "context": []any{"item"}})
	_, err := New().Run(t.Context(), env, nil)
	if r := failReason(t, err); !strings.Contains(r, "not one of the step's choices") {
		t.Errorf("reason = %q", r)
	}
}

func TestNoDeciderFails(t *testing.T) {
	f := setup(t)
	_, err := New().Run(t.Context(), f.env(t, forge.IssueSubject(f.issue.Number), nil, map[string]any{"question": "Q?", "about": "x"}), nil)
	if r := failReason(t, err); !strings.Contains(r, "No decision model and no language model is set up") {
		t.Errorf("reason = %q", r)
	}
}

func TestDeciderErrorIsNotShown(t *testing.T) {
	f := setup(t)
	d := &fakeDecider{err: errors.New("upstream said: key sk-secret is invalid")}
	_, err := New().Run(t.Context(), f.env(t, forge.IssueSubject(f.issue.Number), d, map[string]any{"question": "Q?", "about": "x"}), nil)
	r := failReason(t, err)
	if strings.Contains(r, "sk-secret") || !strings.Contains(r, "could not answer the step's question") {
		t.Errorf("reason = %q", r)
	}
	if !errors.Is(err, d.err) {
		t.Errorf("the error is not kept for the log: %v", err)
	}
}

func TestShutdownReturnsTheContextError(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(t.Context())
	d := &fakeDecider{err: errors.New("call aborted")}
	env := f.env(t, forge.IssueSubject(f.issue.Number), d, map[string]any{"question": "Q?", "about": "x"})
	cancel()
	_, err := New().Run(ctx, env, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if _, ok := errors.AsType[*steps.FailError](err); ok {
		t.Errorf("a shutdown failed the step: %v", err)
	}
}

func TestItemLess(t *testing.T) {
	t.Run("about", func(t *testing.T) {
		d := &fakeDecider{answer: steps.Answer{Yes: true, Source: steps.SourceLanguageModel}}
		env := (*fixture)(nil).env(t, forge.Subject{}, d, map[string]any{"question": "Q?", "about": "three stale issues", "context": []any{"item"}})
		env.Run.ItemLess = true
		env.Data["event"] = map[string]any{"name": "webhook.received", "data": map[string]any{"secret": "s"}}
		res, err := New().Run(t.Context(), env, nil)
		if err != nil {
			t.Fatal(err)
		}
		s := d.got[0].Subject
		if !strings.Contains(s, "about:\nthree stale issues") || strings.Contains(s, "webhook.received") {
			t.Errorf("subject = %q", s)
		}
		if !strings.Contains(res.Note, "context was not fetched") {
			t.Errorf("note = %q", res.Note)
		}
	})
	t.Run("event", func(t *testing.T) {
		d := &fakeDecider{answer: steps.Answer{Yes: true, Source: steps.SourceLanguageModel}}
		env := (*fixture)(nil).env(t, forge.Subject{}, d, map[string]any{"question": "Q?"})
		env.Run.ItemLess = true
		env.Data["event"] = map[string]any{"name": "webhook.received", "data": map[string]any{"level": "high"}}
		if _, err := New().Run(t.Context(), env, nil); err != nil {
			t.Fatal(err)
		}
		if s := d.got[0].Subject; !strings.HasPrefix(s, "event: {") || !strings.Contains(s, `"level":"high"`) {
			t.Errorf("subject = %q", s)
		}
	})
	t.Run("nothing", func(t *testing.T) {
		d := &fakeDecider{}
		env := (*fixture)(nil).env(t, forge.Subject{}, d, map[string]any{"question": "Q?"})
		env.Run.ItemLess = true
		_, err := New().Run(t.Context(), env, nil)
		if r := failReason(t, err); !strings.Contains(r, "nothing to look at") {
			t.Errorf("reason = %q", r)
		}
		if len(d.got) != 0 {
			t.Error("asked about nothing")
		}
	})
}

func TestAboutNotTextIsJSON(t *testing.T) {
	d := &fakeDecider{answer: steps.Answer{Source: steps.SourceLanguageModel}}
	env := (*fixture)(nil).env(t, forge.Subject{}, d, map[string]any{"question": "Q?"})
	env.Run.ItemLess = true
	env.Inputs["about"] = map[string]any{"n": float64(2)}
	if _, err := New().Run(t.Context(), env, nil); err != nil {
		t.Fatal(err)
	}
	if s := d.got[0].Subject; !strings.Contains(s, `about:`+"\n"+`{"n":2}`) {
		t.Errorf("subject = %q", s)
	}
}

func TestSubjectIsCapped(t *testing.T) {
	f := setup(t)
	f.fg.UpdateIssue(repo, f.issue.Number, func(is *forge.Issue) { is.Body = strings.Repeat("ä", 20<<10) })
	d := &fakeDecider{answer: steps.Answer{Source: steps.SourceLanguageModel}}
	env := f.env(t, forge.IssueSubject(f.issue.Number), d, map[string]any{"question": "Q?", "context": []any{"item"}})
	env.Inputs["about"] = strings.Repeat("é", MaxAbout)
	res, err := New().Run(t.Context(), env, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := d.got[0].Subject
	if len(s) > MaxSubject || !utf8.ValidString(s) {
		t.Errorf("subject of %d bytes, valid %v", len(s), utf8.ValidString(s))
	}
	// about keeps its room: the item gives way, never what the author
	// pointed the question at.
	if !strings.Contains(s, "about:\n") || !strings.HasSuffix(s, "(shortened)\n") {
		t.Errorf("about did not keep its place at the end of the subject")
	}
	if !strings.Contains(res.Note, "description was shortened") || !strings.Contains(res.Note, "first 16 KiB of about") {
		t.Errorf("note = %q", res.Note)
	}
	if len(res.Note) > 500 {
		t.Errorf("note of %d bytes", len(res.Note))
	}
}

func TestDiffOnAnIssue(t *testing.T) {
	f := setup(t)
	d := &fakeDecider{answer: steps.Answer{Source: steps.SourceLanguageModel}}
	env := f.env(t, forge.IssueSubject(f.issue.Number), d, map[string]any{"question": "Q?", "context": []any{"item.diff"}})
	if _, err := New().Run(t.Context(), env, nil); err != nil {
		t.Fatal(err)
	}
	if s := d.got[0].Subject; !strings.Contains(s, "has no diff") {
		t.Errorf("subject = %q", s)
	}
}

func TestForgeTroubleIsReturned(t *testing.T) {
	f := setup(t)
	f.fg.FailNext("GetIssue", errors.New("boom"))
	d := &fakeDecider{}
	_, err := New().Run(t.Context(), f.env(t, forge.IssueSubject(f.issue.Number), d, map[string]any{"question": "Q?", "context": []any{"item"}}), nil)
	if err == nil || len(d.got) != 0 {
		t.Fatalf("err = %v, asked %d", err, len(d.got))
	}
	if _, ok := errors.AsType[*steps.FailError](err); ok {
		t.Errorf("forge trouble failed the step for good: %v", err)
	}
}

func TestNothingToLookAtNamesTheEvent(t *testing.T) {
	ps := New().CheckInputs(map[string]any{"question": "Q?"})
	if len(ps) != 1 || !strings.Contains(ps[0].Message, "{{ event.body }}") {
		t.Errorf("problems %v", ps)
	}
	if in, _ := Block().Type.Input("about"); strings.Contains(in.Description, "left out") {
		t.Errorf("about promises a default the check refuses: %s", in.Description)
	}
}

func TestCheckInputs(t *testing.T) {
	cases := map[string]struct {
		with map[string]any
		want []string // inputs with a problem
	}{
		"yes_no with about":        {map[string]any{"question": "Q?", "about": "{{ steps.list.items }}"}, nil},
		"yes_no with context":      {map[string]any{"question": "Q?", "context": []any{"item"}, "threshold": 1}, nil},
		"choice":                   {map[string]any{"question": "Q?", "kind": "choice", "choices": []any{"a", "b"}, "about": "x"}, nil},
		"nothing to look at":       {map[string]any{"question": "Q?"}, []string{"about"}},
		"blank about":              {map[string]any{"question": "Q?", "about": "  ", "context": []any{}}, []string{"about"}},
		"choice without choices":   {map[string]any{"question": "Q?", "kind": "choice", "about": "x"}, []string{"choices"}},
		"choice with one":          {map[string]any{"question": "Q?", "kind": "choice", "choices": []any{"a"}, "about": "x"}, []string{"choices"}},
		"empty choice":             {map[string]any{"question": "Q?", "kind": "choice", "choices": []any{"a", " "}, "about": "x"}, []string{"choices"}},
		"duplicate choice":         {map[string]any{"question": "Q?", "kind": "choice", "choices": []any{"Bug", "bug "}, "about": "x"}, []string{"choices"}},
		"multi-line choice":        {map[string]any{"question": "Q?", "kind": "choice", "choices": []any{"a", "b\nc"}, "about": "x"}, []string{"choices"}},
		"threshold with choice":    {map[string]any{"question": "Q?", "kind": "choice", "choices": []any{"a", "b"}, "threshold": 0.5, "about": "x"}, []string{"threshold"}},
		"choices with yes_no":      {map[string]any{"question": "Q?", "choices": []any{"a", "b"}, "about": "x"}, []string{"choices"}},
		"threshold zero":           {map[string]any{"question": "Q?", "threshold": 0, "about": "x"}, []string{"threshold"}},
		"threshold above one":      {map[string]any{"question": "Q?", "threshold": 1.5, "about": "x"}, []string{"threshold"}},
		"several problems at once": {map[string]any{"question": "Q?", "kind": "choice", "threshold": 0.5}, []string{"choices", "threshold", "about"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			ps := New().CheckInputs(c.with)
			var got []string
			for _, p := range ps {
				got = append(got, p.Input)
				if p.Message == "" || !strings.HasSuffix(p.Message, ".") {
					t.Errorf("problem at %s is no sentence: %q", p.Input, p.Message)
				}
			}
			if strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Errorf("problems at %v, want %v (%+v)", got, c.want, ps)
			}
		})
	}
}

func TestBlockFitsTheCatalog(t *testing.T) {
	c, err := workflow.NewCatalog([]workflow.StepType{Block().Type})
	if err != nil {
		t.Fatal(err)
	}
	st, ok := c.Step(Step)
	if !ok || st.Kind != workflow.KindAction || st.Needs != "" || st.Writes || st.Changes {
		t.Errorf("step type = %+v", st)
	}
}
