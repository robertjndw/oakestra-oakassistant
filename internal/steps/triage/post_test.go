package triage

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/triageplan"
)

// postEnv is triage.post's env on issue n with the draft of a confident
// triage of result(0.9).
func postEnv(t *testing.T, r run) steps.Env {
	t.Helper()
	env := r.env(inputs(t, `{}`))
	res, err := New("").Finalize(t.Context(), env, steps.AgentResult{Result: json.RawMessage(result(0.9))})
	if err != nil {
		t.Fatal(err)
	}
	env.Step = steps.Info{ID: "comment", Path: "steps[1]", Uses: PostStep}
	env.Inputs = map[string]any{"draft": stored(t, res.Outputs["draft"]), "when": WhenAlways}
	return env
}

// TestPostClaimsBeforeWriting: the claim is saved before the comment is
// written, a stopped run writes nothing, and a step tried again after a
// crash edits the same comment instead of posting a second one.
func TestPostClaimsBeforeWriting(t *testing.T) {
	f, repo, is := publishSetup(t)
	r := run{t: t, f: f, repo: repo, number: is.Number}
	env := postEnv(t, r)

	stopped := steps.NewClaim(nil, func(context.Context, json.RawMessage) error { return steps.ErrStopped })
	if _, err := NewPost().Run(t.Context(), env, stopped); !errors.Is(err, steps.ErrStopped) {
		t.Fatalf("a stopped run: %v", err)
	}
	if n := f.Calls("UpsertComment"); n != 0 {
		t.Fatalf("a stopped run wrote %d times", n)
	}

	var saved json.RawMessage
	claim := steps.NewClaim(nil, func(_ context.Context, raw json.RawMessage) error {
		if n := f.Calls("UpsertComment"); n != 0 {
			t.Errorf("the claim was saved after %d writes", n)
		}
		saved = raw
		return nil
	})
	res, err := NewPost().Run(t.Context(), env, claim)
	if err != nil || !res.Preview.Posted || !strings.Contains(string(saved), triageplan.Marker) {
		t.Fatalf("first try: %+v %v (claim %s)", res, err, saved)
	}
	// Tried again after a crash past the write: the claim is there.
	again := steps.NewClaim(saved, func(context.Context, json.RawMessage) error {
		t.Error("a step that claimed already saved again")
		return nil
	})
	res, err = NewPost().Run(t.Context(), env, again)
	if err != nil || !res.Preview.Posted || res.Outputs["url"] == "" {
		t.Fatalf("second try: %+v %v", res, err)
	}
	if cs := f.Comments(repoA, forge.IssueSubject(is.Number)); len(cs) != 1 || !forge.HasMarker(cs[0].Body, triageplan.Marker) {
		t.Errorf("comments = %+v", cs)
	}
}

// TestPostRefuses covers what triage.post skips, fails or leaves to the
// engine: a pull request, a deleted issue, a draft of the wrong shape and
// forge trouble.
func TestPostRefuses(t *testing.T) {
	f, repo, is := publishSetup(t)
	r := run{t: t, f: f, repo: repo, number: is.Number}
	env := postEnv(t, r)
	isSkip := func(err error, want string) bool {
		var s *steps.SkipError
		return errors.As(err, &s) && strings.Contains(s.Reason, want)
	}
	isFail := func(err error) bool {
		var fe *steps.FailError
		return errors.As(err, &fe)
	}

	pull := env
	pull.Item.Subject = forge.PullSubject(is.Number)
	if _, err := NewPost().Run(t.Context(), pull, noClaim()); !isSkip(err, "pull request") {
		t.Errorf("a pull request: %v", err)
	}
	gone := env
	gone.Item.Subject = forge.IssueSubject(999)
	if _, err := NewPost().Run(t.Context(), gone, noClaim()); !isSkip(err, "could not be found") {
		t.Errorf("a deleted issue: %v", err)
	}
	for name, draft := range map[string]any{
		"missing":       nil,
		"text":          "**OakAssistant triage**",
		"unknown field": map[string]any{"type": "bug", "body": "<!-- oakassistant:fix_issue -->"},
		"too many":      map[string]any{"labels": make([]any, 21)},
		"too long":      map[string]any{"assignee": strings.Repeat("a", 101)},
	} {
		bad := env
		bad.Inputs = map[string]any{"draft": draft}
		if _, err := NewPost().Run(t.Context(), bad, noClaim()); !isFail(err) {
			t.Errorf("draft %s: %v, want a failure", name, err)
		}
	}
	// Forge trouble goes to the engine as it is, which retries what is
	// transient and fails the rest with a sentence.
	f.FailNext("GetIssue", forge.ErrUnavailable)
	if _, err := NewPost().Run(t.Context(), env, noClaim()); !errors.Is(err, forge.ErrUnavailable) || isSkip(err, "") || isFail(err) {
		t.Errorf("reading the issue failed: %v", err)
	}
	f.FailNext("UpsertComment", forge.ErrForbidden)
	if _, err := NewPost().Run(t.Context(), env, noClaim()); !errors.Is(err, forge.ErrForbidden) {
		t.Errorf("writing the comment failed: %v", err)
	}
	if n := len(f.Comments(repoA, forge.IssueSubject(is.Number))); n != 0 {
		t.Errorf("comments = %d", n)
	}
}

// TestPostWhenNeededSkipsWithASentence: a comment that says nothing the
// issue does not show is left out with a sentence on the step, also in a dry
// run, and nothing is written.
func TestPostWhenNeededSkipsWithASentence(t *testing.T) {
	f, repo, is := publishSetup(t)
	f.SetLabels(repoA, forge.Label{Name: "bug"})
	r := run{t: t, f: f, repo: repo, number: is.Number}
	env := r.env(inputs(t, `{}`))
	raw := `{"type":"bug","confidence":0.9,"summary":"s","labels":["bug"],"duplicates":[],"suspected_area":[],` +
		`"assignee_candidates":[],"missing_information":[]}`
	res, err := New("").Finalize(t.Context(), env, steps.AgentResult{Result: json.RawMessage(raw)})
	if err != nil {
		t.Fatal(err)
	}
	f.AddLabelAs(repoA, is.Number, "writer", "bug")
	for _, dry := range []bool{false, true} {
		e := env
		e.Run.DryRun = dry
		e.Inputs = map[string]any{"draft": stored(t, res.Outputs["draft"]), "when": WhenNeeded}
		_, err := NewPost().Run(t.Context(), e, noClaim())
		var s *steps.SkipError
		if !errors.As(err, &s) || !strings.Contains(s.Reason, "posted only when needed") {
			t.Errorf("dry %v: %v", dry, err)
		}
	}
	if n := f.Calls("UpsertComment"); n != 0 {
		t.Errorf("UpsertComment called %d times", n)
	}
}
