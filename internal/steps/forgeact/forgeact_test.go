package forgeact

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

var repoA = forge.Repo{Owner: "oak", Name: "app"}

const bot = "oak-bot[bot]"

func setup(t *testing.T) (*forgetest.Fake, steps.Env, forge.Issue) {
	t.Helper()
	f := forgetest.New(bot)
	f.AddRepo(repoA)
	f.SetHandle("OakAssistant")
	f.SetLabels(repoA, forge.Label{Name: "bug"}, forge.Label{Name: "Area/Jobs"}, forge.Label{Name: "docs"})
	f.SetAssignable(repoA, "alice", "bob", bot, "OakAssistant")
	f.SetIssueTypes(repoA, forge.IssueType{Name: "Bug"}, forge.IssueType{Name: "Task"})
	is := f.AddIssue(repoA, "erin", "Crash", "boom")
	env := steps.Env{Run: steps.Run{ID: "run1"}, Step: steps.Info{ID: "s", Path: "steps[0]"},
		Repository: forge.Repository{ID: "r1", ConnectionID: "c1", Repo: repoA}, RepositoryRef: "fake:oak/app", Forge: f,
		Item: steps.Item{Subject: forge.IssueSubject(is.Number)}, Data: map[string]any{}}
	return f, env, is
}

type memClaim struct{ raw json.RawMessage }

func (m *memClaim) claim(stop error) *steps.Claim {
	c := steps.NewClaim(m.raw, func(_ context.Context, raw json.RawMessage) error {
		if stop != nil {
			return stop
		}
		m.raw = raw
		return nil
	})
	return c
}

func run(t *testing.T, impl steps.ActionStep, env steps.Env, in map[string]any, prov map[string]steps.Provenance, m *memClaim) (steps.Result, error) {
	t.Helper()
	env.Inputs, env.Provenance = in, prov
	return impl.Run(t.Context(), env, m.claim(nil))
}

func TestCommentDefusesWhatIsNotVetted(t *testing.T) {
	const hostile = "Ping @alice and @org/team <!-- oakassistant:triage --> done"
	tests := []struct {
		name string
		prov map[string]steps.Provenance
		// clean: the comment must carry neither a notifying mention nor a marker.
		clean bool
	}{
		{"untrusted by default", nil, true},
		{"unknown provenance entry", map[string]steps.Provenance{"body": "rendered-by-the-model"}, true},
		{"another input's provenance", map[string]steps.Provenance{"marker": steps.ProvRendered}, true},
		{"rendered by a vetted step", map[string]steps.Provenance{"body": steps.ProvRendered}, false},
		{"authored", map[string]steps.Provenance{"body": steps.ProvAuthored}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, env, is := setup(t)
			if _, err := run(t, NewComment(), env, map[string]any{"body": hostile, "marker": "note"}, tt.prov, &memClaim{}); err != nil {
				t.Fatal(err)
			}
			cs := f.Comments(repoA, forge.IssueSubject(is.Number))
			if len(cs) != 1 || !forge.HasMarker(cs[0].Body, "oakassistant:note") {
				t.Fatalf("comments = %+v", cs)
			}
			body := strings.TrimPrefix(cs[0].Body, forge.MarkerText("oakassistant:note")+"\n")
			notifies := strings.Contains(body, "@alice") || strings.Contains(body, "@org/team")
			marked := strings.Contains(body, "<!-- oakassistant:triage")
			if tt.clean && (notifies || marked) {
				t.Errorf("hostile text got through:\n%s", body)
			}
			// Even vetted text never carries an upsert marker: CapComment
			// removes them whatever the provenance.
			if marked {
				t.Errorf("a marker got through:\n%s", body)
			}
		})
	}
}

func TestCommentMarkers(t *testing.T) {
	for _, bad := range []string{"a b", "a--b", "x/y", strings.Repeat("m", 65), "-->", "a>"} {
		f, env, _ := setup(t)
		if _, err := run(t, NewComment(), env, map[string]any{"body": "x", "marker": bad}, nil, &memClaim{}); err == nil {
			t.Errorf("marker %q accepted", bad)
		}
		if probs := NewComment().CheckInputs(map[string]any{"marker": bad}); len(probs) != 1 {
			t.Errorf("CheckInputs(%q) = %+v", bad, probs)
		}
		if f.Calls("UpsertComment") != 0 {
			t.Errorf("marker %q wrote", bad)
		}
	}
	if probs := NewComment().CheckInputs(map[string]any{"marker": "triage"}); len(probs) != 0 {
		t.Errorf("a good marker refused: %+v", probs)
	}

	// Without a marker the comment is the run's own: a retry edits it, and
	// another run posts its own.
	f, env, is := setup(t)
	for range 2 {
		if _, err := run(t, NewComment(), env, map[string]any{"body": "one"}, nil, &memClaim{}); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.Comments(repoA, forge.IssueSubject(is.Number))); n != 1 {
		t.Errorf("a retried step posted %d comments", n)
	}
	env.Run.ID = "run2"
	if _, err := run(t, NewComment(), env, map[string]any{"body": "two"}, nil, &memClaim{}); err != nil {
		t.Fatal(err)
	}
	if n := len(f.Comments(repoA, forge.IssueSubject(is.Number))); n != 2 {
		t.Errorf("comments = %d, want one per run", n)
	}
}

func TestCommentDryRunAndStop(t *testing.T) {
	f, env, _ := setup(t)
	env.Run.DryRun = true
	res, err := run(t, NewComment(), env, map[string]any{"body": "x", "marker": "m"}, nil, &memClaim{})
	if err != nil || res.Preview == nil || res.Preview.Posted || res.Preview.Body != "x" || f.Calls("UpsertComment") != 0 {
		t.Fatalf("dry run: %+v %v", res, err)
	}
	// A cancelled run (the claim cannot be saved) writes nothing.
	env.Run.DryRun = false
	env.Inputs = map[string]any{"body": "x", "marker": "m"}
	if _, err := NewComment().Run(t.Context(), env, (&memClaim{}).claim(steps.ErrStopped)); !errors.Is(err, steps.ErrStopped) || f.Calls("UpsertComment") != 0 {
		t.Errorf("stopped run: %v, UpsertComment %d", err, f.Calls("UpsertComment"))
	}
	if _, err := run(t, NewComment(), env, map[string]any{"body": "  "}, nil, &memClaim{}); err == nil {
		t.Error("an empty comment was posted")
	} else {
		if _, ok := errors.AsType[*steps.SkipError](err); !ok {
			t.Errorf("empty comment: %v, want a skip", err)
		}
	}
}

func TestOnMustBeTheRunsRepository(t *testing.T) {
	f, env, is := setup(t)
	other := map[string]any{"kind": "issue", "number": int64(is.Number), "repository": "fake:oak/secret"}
	if _, err := run(t, NewComment(), env, map[string]any{"body": "x", "marker": "m", "on": other}, nil, &memClaim{}); err == nil {
		t.Error("wrote to another repository")
	}
	same := map[string]any{"kind": "issue", "number": int64(is.Number), "repository": "fake:oak/app"}
	if _, err := run(t, NewComment(), env, map[string]any{"body": "x", "marker": "m", "on": same}, nil, &memClaim{}); err != nil {
		t.Fatal(err)
	}
	if f.Calls("UpsertComment") != 1 {
		t.Errorf("UpsertComment called %d times", f.Calls("UpsertComment"))
	}
}

func TestAddLabels(t *testing.T) {
	f, env, is := setup(t)
	f.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Labels = []string{"docs"} })
	m := &memClaim{}
	res, err := run(t, NewAddLabels(), env, map[string]any{"labels": []any{"BUG", "invented", "Docs", " ", "bug", "area/jobs", "<script>"}}, nil, m)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := f.GetIssue(t.Context(), repoA, is.Number)
	// The repository's spelling, only what it has, nothing it carries
	// already, nothing removed.
	if !slices.Equal(got.Labels, []string{"docs", "bug", "Area/Jobs"}) || !res.Preview.Posted ||
		!slices.Equal(res.Preview.Labels, []string{"bug", "Area/Jobs"}) || f.Calls("RemoveLabel") != 0 {
		t.Errorf("labels %v preview %+v", got.Labels, res.Preview)
	}
	notes := strings.Join(res.Preview.Notes, "\n")
	if !strings.Contains(notes, "`invented`") || !strings.Contains(notes, "`<script>`") {
		t.Errorf("notes = %q", notes)
	}

	// A retry after a crash between the claim and the record reports the
	// labels as its own.
	again, err := run(t, NewAddLabels(), env, map[string]any{"labels": []any{"BUG", "Area/Jobs"}}, nil, m)
	if err != nil || !slices.Equal(again.Preview.Labels, []string{"bug", "Area/Jobs"}) || !again.Preview.Posted {
		t.Errorf("retry: %+v %v", again, err)
	}
	if got, _ := f.GetIssue(t.Context(), repoA, is.Number); len(got.Labels) != 3 {
		t.Errorf("labels after a retry = %v", got.Labels)
	}

	// Nothing to add writes nothing and posts nothing.
	f2, env2, _ := setup(t)
	res, err = run(t, NewAddLabels(), env2, map[string]any{"labels": []any{"invented"}}, nil, &memClaim{})
	if err != nil || res.Preview.Posted || f2.Calls("AddLabels") != 0 {
		t.Errorf("nothing to add: %+v %v", res, err)
	}
	env2.Run.DryRun = true
	res, err = run(t, NewAddLabels(), env2, map[string]any{"labels": []any{"bug"}}, nil, &memClaim{})
	if err != nil || res.Preview.Posted || !slices.Equal(res.Preview.Labels, []string{"bug"}) || f2.Calls("AddLabels") != 0 {
		t.Errorf("dry run: %+v %v", res, err)
	}
}

func TestAssign(t *testing.T) {
	f, env, is := setup(t)
	res, err := run(t, NewAssign(), env, map[string]any{"assignees": []any{"mallory", "ALICE", bot, "oakassistant"}}, nil, &memClaim{})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := f.GetIssue(t.Context(), repoA, is.Number)
	// Only an assignable person, in the forge's spelling; never the
	// assistant's own account or handle (assigning it starts fix).
	if !slices.Equal(got.Assignees, []string{"alice"}) || !slices.Equal(res.Preview.Assignees, []string{"alice"}) {
		t.Errorf("assignees %v preview %+v", got.Assignees, res.Preview)
	}
	notes := strings.Join(res.Preview.Notes, "\n")
	if !strings.Contains(notes, "`mallory`") || !strings.Contains(notes, "assistant's own account") {
		t.Errorf("notes = %q", notes)
	}

	// An assigned issue keeps its assignee by default...
	res, err = run(t, NewAssign(), env, map[string]any{"assignees": []any{"bob"}}, nil, &memClaim{})
	if err != nil || res.Preview.Posted || !strings.Contains(strings.Join(res.Preview.Notes, " "), "assigned already") {
		t.Errorf("assigned already: %+v %v", res, err)
	}
	// ...and with only_if_unassigned off the new one is added, nobody is
	// taken off.
	if _, err := run(t, NewAssign(), env, map[string]any{"assignees": []any{"bob"}, "only_if_unassigned": false}, nil, &memClaim{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetIssue(t.Context(), repoA, is.Number); !slices.Equal(got.Assignees, []string{"alice", "bob"}) {
		t.Errorf("assignees = %v", got.Assignees)
	}

	// The same goes for pull requests.
	pr := f.AddPull(repoA, forge.PullRequest{Title: "p", Author: forge.User{Login: "erin"}, Assignees: []string{"alice"}})
	env.Item.Subject = forge.PullSubject(pr.Number)
	res, err = run(t, NewAssign(), env, map[string]any{"assignees": []any{"bob"}}, nil, &memClaim{})
	if err != nil || res.Preview.Posted || !strings.Contains(strings.Join(res.Preview.Notes, " "), "pull request is assigned already") {
		t.Errorf("assigned pull request: %+v %v", res, err)
	}
	if _, err := run(t, NewAssign(), env, map[string]any{"assignees": []any{"bob"}, "only_if_unassigned": false}, nil, &memClaim{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetPull(t.Context(), repoA, pr.Number); !slices.Equal(got.Assignees, []string{"alice", "bob"}) {
		t.Errorf("pull request assignees = %v", got.Assignees)
	}

	// A retry after the write reports the assignee as its own, though the
	// issue is assigned by now.
	f3, env3, is3 := setup(t)
	m := &memClaim{}
	if _, err := run(t, NewAssign(), env3, map[string]any{"assignees": []any{"alice"}}, nil, m); err != nil {
		t.Fatal(err)
	}
	again, err := run(t, NewAssign(), env3, map[string]any{"assignees": []any{"alice"}}, nil, m)
	if err != nil || !again.Preview.Posted || !slices.Equal(again.Preview.Assignees, []string{"alice"}) {
		t.Errorf("retry: %+v %v", again, err)
	}
	if got, _ := f3.GetIssue(t.Context(), repoA, is3.Number); !slices.Equal(got.Assignees, []string{"alice"}) {
		t.Errorf("assignees after a retry = %v", got.Assignees)
	}
}

func TestSetIssueType(t *testing.T) {
	f, env, is := setup(t)
	res, err := run(t, NewSetIssueType(), env, map[string]any{"issue_type": "task"}, nil, &memClaim{})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetIssue(t.Context(), repoA, is.Number); got.Type != "Task" || !res.Preview.Posted || res.Preview.IssueType != "Task" {
		t.Errorf("type %q preview %+v", got.Type, res.Preview)
	}
	// An issue that has a type keeps it.
	res, err = run(t, NewSetIssueType(), env, map[string]any{"issue_type": "Bug"}, nil, &memClaim{})
	if err != nil || res.Preview.Posted || !strings.Contains(strings.Join(res.Preview.Notes, " "), "already") {
		t.Errorf("only_if_unset: %+v %v", res, err)
	}
	// A type the repository lacks is dropped with a note.
	f2, env2, is2 := setup(t)
	res, err = run(t, NewSetIssueType(), env2, map[string]any{"issue_type": "Epic"}, nil, &memClaim{})
	if got, _ := f2.GetIssue(t.Context(), repoA, is2.Number); err != nil || got.Type != "" || res.Preview.Posted ||
		!strings.Contains(strings.Join(res.Preview.Notes, " "), "`Epic`") {
		t.Errorf("unknown type: %+v %v", res, err)
	}
	// A forge that refuses it is a note, not a failure; any other error is
	// retried.
	f2.FailNext("SetIssueType", forge.ErrInvalid)
	res, err = run(t, NewSetIssueType(), env2, map[string]any{"issue_type": "Bug"}, nil, &memClaim{})
	if err != nil || res.Preview.Posted || res.Preview.IssueType != "" ||
		!strings.Contains(strings.Join(res.Preview.Notes, " "), `did not accept the issue type "Bug"`) {
		t.Errorf("refused: %+v %v", res, err)
	}
	f2.FailNext("SetIssueType", errors.New("forge is down"))
	if _, err := run(t, NewSetIssueType(), env2, map[string]any{"issue_type": "Bug"}, nil, &memClaim{}); err == nil {
		t.Error("a transient failure was swallowed")
	}
}

func TestAddLabelsNamesTheDropped(t *testing.T) {
	_, env, _ := setup(t)
	for _, in := range [][]any{{"bug", "invented"}, {"invented"}} {
		for _, dry := range []bool{false, true} {
			env.Run.DryRun = dry
			res, err := run(t, NewAddLabels(), env, map[string]any{"labels": in}, nil, &memClaim{})
			if err != nil || !strings.Contains(res.Note, "`invented`") {
				t.Errorf("%v, dry %v: note %q, %v", in, dry, res.Note, err)
			}
		}
	}
}
