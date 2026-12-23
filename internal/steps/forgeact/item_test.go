package forgeact

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

func TestGetItemReadsWhatIsThereNow(t *testing.T) {
	f, env, is := setup(t)
	pr := f.AddPull(repoA, forge.PullRequest{Title: "p", Author: forge.User{Login: "OakAssistant"}})
	// The run's stale copy, which must not be returned.
	env.Item.Data = map[string]any{"state": "open", "labels": []any{}}
	f.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.State, i.Labels = forge.StateClosed, []string{"bug"} })
	f.UpdatePull(repoA, pr.Number, func(p *forge.PullRequest) {
		p.State, p.Merged, p.Assignees = forge.StateClosed, true, []string{"alice"}
	})
	types := map[string][]string{}
	for _, o := range workflow.ObjectTypes() {
		for _, fd := range o.Fields {
			types[o.Name] = append(types[o.Name], fd.Name)
		}
	}
	for _, dry := range []bool{false, true} {
		env.Run.DryRun = dry
		m := &memClaim{}
		res, err := run(t, GetItem{}, env, map[string]any{}, nil, m)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := res.Outputs["item"].(map[string]any)
		if got["state"] != "closed" || !slices.Equal(steps.Strings(got["labels"]), []string{"bug"}) || got["repository"] != "fake:oak/app" || len(m.raw) != 0 {
			t.Errorf("issue %v, claim %s", got, m.raw)
		}
		wantFields(t, got, types[workflow.OnIssue])
		res, err = run(t, GetItem{}, env, map[string]any{"on": map[string]any{"kind": "pull", "number": int64(pr.Number), "repository": "fake:oak/app"}}, nil, m)
		if err != nil {
			t.Fatal(err)
		}
		got, _ = res.Outputs["item"].(map[string]any)
		if got["merged"] != true || got["by_assistant"] != true || !slices.Equal(steps.Strings(got["assignees"]), []string{"alice"}) {
			t.Errorf("pull request %v", got)
		}
		wantFields(t, got, types[workflow.OnPull])
	}
	_, err := run(t, GetItem{}, env, map[string]any{"on": map[string]any{"kind": "issue", "number": int64(999)}}, nil, &memClaim{})
	if _, ok := errors.AsType[*steps.SkipError](err); !ok {
		t.Errorf("a deleted item: %v", err)
	}
}

// wantFields fails when got and the catalog's type have different fields.
func wantFields(t *testing.T, got map[string]any, want []string) {
	t.Helper()
	if have := slices.Sorted(maps.Keys(got)); !slices.Equal(have, slices.Sorted(slices.Values(want))) {
		t.Errorf("fields %v, the catalog has %v", have, want)
	}
}
