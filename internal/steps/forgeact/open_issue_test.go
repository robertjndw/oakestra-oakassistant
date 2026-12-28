package forgeact

import (
	"errors"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

func issueSetup(t *testing.T) (*forgetest.Fake, steps.Env) {
	t.Helper()
	f := forgetest.New(bot)
	f.AddRepo(repoA)
	f.SetLabels(repoA, forge.Label{Name: "bug"})
	target := forge.Repository{ID: "r1", ConnectionID: "c1", Repo: repoA}
	return f, steps.Env{Run: steps.Run{ID: "run_1"}, Step: steps.Info{ID: "s", Path: "steps[1]", Attempt: 1},
		Target: target, TargetForge: f, RepositoryRef: "fake:oak/app",
		Inputs: map[string]any{"title": "Disk full on @alice's node", "body": "Ping @alice <!-- oakassistant:x --> now",
			"labels": []any{"bug", "invented"}}}
}

func openedIssues(t *testing.T, f *forgetest.Fake) []forge.Issue {
	t.Helper()
	var out []forge.Issue
	for i := 1; i < 10; i++ {
		if is, err := f.GetIssue(t.Context(), repoA, i); err == nil {
			out = append(out, is)
		}
	}
	return out
}

func TestOpenIssue(t *testing.T) {
	f, env := issueSetup(t)
	m := &memClaim{}
	res, err := NewOpenIssue().Run(t.Context(), env, m.claim(nil))
	if err != nil {
		t.Fatal(err)
	}
	got := openedIssues(t, f)
	if len(got) != 1 {
		t.Fatalf("%d issues", len(got))
	}
	is := got[0]
	if strings.Contains(is.Body, "@alice") || strings.Contains(is.Title, "@alice") || strings.Contains(is.Body, "<!-- oakassistant:x") {
		t.Errorf("text not defused: %q / %q", is.Title, is.Body)
	}
	if steps.CreatedByRun(is.Body) != "run_1" {
		t.Errorf("no run marker in %q", is.Body)
	}
	if len(is.Labels) != 1 || is.Labels[0] != "bug" || !strings.Contains(res.Note, "invented") {
		t.Errorf("labels %v, note %q", is.Labels, res.Note)
	}
	if res.Outputs["number"] != int64(is.Number) || res.Outputs["url"] != is.URL {
		t.Errorf("outputs %v", res.Outputs)
	}
	if item, _ := res.Outputs["issue"].(map[string]any); item["by_assistant"] != true || item["repository"] != "fake:oak/app" {
		t.Errorf("issue output %v", item)
	}
	// A retry after a crash finds the issue by its marker.
	if _, err := NewOpenIssue().Run(t.Context(), env, m.claim(nil)); err != nil || len(openedIssues(t, f)) != 1 {
		t.Fatalf("retry: %v, %d issues", err, len(openedIssues(t, f)))
	}
}

func TestOpenIssueRenderedKeepsMentionsOut(t *testing.T) {
	f, env := issueSetup(t)
	env.Provenance = map[string]steps.Provenance{"body": steps.ProvRendered}
	if _, err := NewOpenIssue().Run(t.Context(), env, (&memClaim{}).claim(nil)); err != nil {
		t.Fatal(err)
	}
	// Rendered text is the server's own and keeps its words, but never a
	// hidden comment of its own.
	if is := openedIssues(t, f)[0]; strings.Contains(is.Body, "<!-- oakassistant:x") {
		t.Errorf("marker kept: %q", is.Body)
	}
}

func TestOpenIssueStoppedAndDry(t *testing.T) {
	f, env := issueSetup(t)
	stopped := errors.New("stopped")
	if _, err := NewOpenIssue().Run(t.Context(), env, (&memClaim{}).claim(stopped)); !errors.Is(err, stopped) || len(openedIssues(t, f)) != 0 {
		t.Fatalf("stopped: %v, %d issues", err, len(openedIssues(t, f)))
	}
	env.Run.DryRun = true
	res, err := NewOpenIssue().Run(t.Context(), env, (&memClaim{}).claim(nil))
	if err != nil || len(openedIssues(t, f)) != 0 || res.Preview == nil || res.Preview.Kind != "issue" {
		t.Fatalf("dry: %v, %+v", err, res.Preview)
	}
}

func TestOpenIssueWithoutRepository(t *testing.T) {
	_, env := issueSetup(t)
	env.Target, env.TargetForge = forge.Repository{}, nil
	if _, err := NewOpenIssue().Run(t.Context(), env, (&memClaim{}).claim(nil)); err == nil {
		t.Fatal("no error")
	}
}

// The key must not match another workflow's issue, a closed one, or a
// stranger's issue with the marker copied into it.
func TestOpenIssueKey(t *testing.T) {
	f, env := issueSetup(t)
	env.Run.WorkflowID = "wf_1"
	env.Inputs["key"] = "disk-full/node-1"
	first, m := env, &memClaim{}
	res, err := NewOpenIssue().Run(t.Context(), first, m.claim(nil))
	if err != nil || res.Outputs["existing"] != false {
		t.Fatalf("first: %v, %v", err, res.Outputs)
	}
	number := res.Outputs["number"]
	// A retry finds its own issue, which does not count as existing.
	res, err = NewOpenIssue().Run(t.Context(), first, m.claim(nil))
	if err != nil || res.Outputs["existing"] != false || res.Outputs["number"] != number {
		t.Fatalf("own retry: %v, %v", err, res.Outputs)
	}
	for _, dry := range []bool{true, false} {
		env.Run.ID, env.Run.DryRun = "run_2", dry
		res, err = NewOpenIssue().Run(t.Context(), env, (&memClaim{}).claim(nil))
		if err != nil || res.Outputs["existing"] != true || res.Outputs["number"] != number || res.Preview.Posted || len(openedIssues(t, f)) != 1 {
			t.Fatalf("again, dry %v: %v, %v, %d issues", dry, err, res.Outputs, len(openedIssues(t, f)))
		}
	}
	other := env
	other.Run.ID, other.Run.WorkflowID = "run_3", "wf_2"
	if res, err = NewOpenIssue().Run(t.Context(), other, (&memClaim{}).claim(nil)); err != nil || res.Outputs["existing"] != false {
		t.Fatalf("another workflow: %v, %v", err, res.Outputs)
	}
	n, _ := steps.Int(number)
	copied, _ := f.GetIssue(t.Context(), repoA, n)
	f.UpdateIssue(repoA, n, func(is *forge.Issue) { is.State = forge.StateClosed })
	f.AddIssue(repoA, "mallory", "Copy", copied.Body)
	env.Run.ID = "run_4"
	res, err = NewOpenIssue().Run(t.Context(), env, (&memClaim{}).claim(nil))
	if err != nil || res.Outputs["existing"] != false {
		t.Fatalf("after closing: %v, %v", err, res.Outputs)
	}
	n, _ = steps.Int(res.Outputs["number"])
	if is, _ := f.GetIssue(t.Context(), repoA, n); steps.CreatedByRun(is.Body) != "run_4" || strings.Contains(is.Body, "node-1") {
		t.Errorf("body %q", is.Body)
	}
}
