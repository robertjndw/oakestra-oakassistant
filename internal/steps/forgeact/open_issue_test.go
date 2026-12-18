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
