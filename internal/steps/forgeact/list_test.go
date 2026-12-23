package forgeact

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// listSetup is a repository with three open issues, one closed issue and
// three open pull requests, and a clock 30 days after the oldest update.
func listSetup(t *testing.T) (*forgetest.Fake, steps.Env) {
	t.Helper()
	f := forgetest.New(bot)
	f.AddRepo(repoA)
	old := f.AddIssue(repoA, "erin", "Old crash @alice", "<!-- Describe the bug\nbelow --> It crashed ping @bob <!-- open")
	f.UpdateIssue(repoA, old.Number, func(is *forge.Issue) { is.Labels = []string{"Bug", "area/jobs"} })
	f.Advance(20 * 24 * time.Hour)
	mid := f.AddIssue(repoA, "frank", "Docs typo", "")
	f.UpdateIssue(repoA, mid.Number, func(is *forge.Issue) { is.Labels = []string{"docs"}; is.Assignees = []string{"alice"} })
	f.AddIssue(repoA, "gina", "New idea", "")
	closed := f.AddIssue(repoA, "hal", "Closed one", "")
	f.UpdateIssue(repoA, closed.Number, func(is *forge.Issue) { is.State = forge.StateClosed })
	f.AddPull(repoA, forge.PullRequest{Title: "Draft work", Author: forge.User{Login: "ivy"}, Draft: true})
	f.AddPull(repoA, forge.PullRequest{Title: "Ready work", Author: forge.User{Login: "jon"}})
	f.Advance(10 * 24 * time.Hour)
	f.AddPull(repoA, forge.PullRequest{Title: "Fresh work", Author: forge.User{Login: "kim"}})
	now := f.Now()
	env := steps.Env{Run: steps.Run{ID: "run1", ItemLess: true}, Step: steps.Info{ID: "list", Path: "steps[0]"},
		Target: forge.Repository{ID: "r1", ConnectionID: "c1", Repo: repoA}, TargetForge: f, RepositoryRef: "fake:oak/app",
		Now: func() time.Time { return now }}
	return f, env
}

func TestListItems(t *testing.T) {
	tests := []struct {
		name  string
		in    map[string]any
		want  []string // titles in order
		count int64
		cut   bool
	}{
		{"open issues newest first", map[string]any{}, []string{"New idea", "Docs typo", "Old crash"}, 3, false},
		{"labels need all, without case", map[string]any{"labels": []any{"bug", "AREA/JOBS"}}, []string{"Old crash"}, 1, false},
		{"labels miss one", map[string]any{"labels": []any{"bug", "docs"}}, nil, 0, false},
		{"without labels", map[string]any{"without_labels": []any{"docs", "bug"}}, []string{"New idea"}, 1, false},
		{"unassigned", map[string]any{"unassigned": true}, []string{"New idea", "Old crash"}, 2, false},
		{"idle days", map[string]any{"idle_days": int64(25)}, []string{"Old crash"}, 1, false},
		{"limit cuts", map[string]any{"limit": int64(2)}, []string{"New idea", "Docs typo"}, 2, true},
		{"least recently updated", map[string]any{"order": OrderLeastFresh}, []string{"Old crash", "Docs typo", "New idea"}, 3, false},
		{"pulls", map[string]any{"kind": ListPulls}, []string{"Fresh work", "Ready work", "Draft work"}, 3, false},
		{"stale pulls without drafts", map[string]any{"kind": ListPulls, "idle_days": int64(7), "skip_drafts": true}, []string{"Ready work"}, 1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, env := listSetup(t)
			res, err := run(t, NewListItems(), env, tt.in, nil, &memClaim{})
			if err != nil {
				t.Fatal(err)
			}
			text, _ := res.Outputs["items"].(string)
			if res.Outputs["count"] != tt.count || res.Outputs["truncated"] != tt.cut {
				t.Errorf("count %v, truncated %v; want %d, %v", res.Outputs["count"], res.Outputs["truncated"], tt.count, tt.cut)
			}
			lines := strings.Split(text, "\n")
			if text == "" {
				lines = nil
			}
			if len(lines) != len(tt.want) {
				t.Fatalf("lines %q, want titles %v", lines, tt.want)
			}
			for i, w := range tt.want {
				if !strings.Contains(lines[i], w) {
					t.Errorf("line %d = %q, want %q", i, lines[i], w)
				}
			}
			if strings.Contains(text, "Closed one") {
				t.Error("a closed issue is listed")
			}
		})
	}
}

func TestListItemsDefusesPublicText(t *testing.T) {
	_, env := listSetup(t)
	res, err := run(t, NewListItems(), env, map[string]any{"excerpts": true, "labels": []any{"bug"}}, nil, &memClaim{})
	if err != nil {
		t.Fatal(err)
	}
	text, _ := res.Outputs["items"].(string)
	if strings.Contains(text, "@alice") || strings.Contains(text, "@bob") || strings.Contains(text, "<!--") || strings.Contains(text, "Describe the bug") {
		t.Errorf("not defused: %q", text)
	}
	for _, want := range []string{"#1 ", "by `erin`", "labels: `Bug`, `area/jobs`", "unassigned", "opened 20", "updated 20", "https://forge.test/", "\n  It crashed"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q lacks %q", text, want)
		}
	}
}

func TestListItemsCapsTheText(t *testing.T) {
	f := forgetest.New(bot)
	f.AddRepo(repoA)
	for range MaxListLimit {
		f.AddIssue(repoA, "erin", strings.Repeat("long title ", 40), strings.Repeat("body ", 200))
	}
	env := steps.Env{Target: forge.Repository{ID: "r1", Repo: repoA}, TargetForge: f, RepositoryRef: "fake:oak/app"}
	res, err := run(t, NewListItems(), env, map[string]any{"limit": int64(MaxListLimit), "excerpts": true}, nil, &memClaim{})
	if err != nil {
		t.Fatal(err)
	}
	text, _ := res.Outputs["items"].(string)
	n, _ := res.Outputs["count"].(int64)
	if len(text) > MaxListText || res.Outputs["truncated"] != true || n == 0 || n >= MaxListLimit {
		t.Errorf("%d bytes, count %d, truncated %v", len(text), n, res.Outputs["truncated"])
	}
	if got := strings.Count(text, "\n- #") + 1; int64(got) != n {
		t.Errorf("%d items in the text, count %d", got, n)
	}
}

func TestListItemsForgeListingCut(t *testing.T) {
	f, env := listSetup(t)
	f.MaxItems = 1
	res, err := run(t, NewListItems(), env, map[string]any{}, nil, &memClaim{})
	if err != nil || res.Outputs["count"] != int64(1) || res.Outputs["truncated"] != true {
		t.Fatalf("%v, %v", err, res.Outputs)
	}
}

func TestListItemsFailures(t *testing.T) {
	f, env := listSetup(t)
	f.FailNext("ListOpenIssues", forge.ErrForbidden)
	_, err := run(t, NewListItems(), env, map[string]any{}, nil, &memClaim{})
	var fe *steps.FailError
	if !errors.As(err, &fe) || !strings.Contains(fe.Reason, "fake:oak/app") {
		t.Errorf("forbidden: %v", err)
	}
	transient := errors.New("connection reset")
	f.FailNext("ListOpenPulls", transient)
	if _, err := run(t, NewListItems(), env, map[string]any{"kind": ListPulls}, nil, &memClaim{}); !errors.Is(err, transient) || errors.As(err, &fe) {
		t.Errorf("transient: %v", err)
	}
	env.Target, env.TargetForge = forge.Repository{}, nil
	if _, err := run(t, NewListItems(), env, map[string]any{}, nil, &memClaim{}); !errors.As(err, &fe) {
		t.Errorf("no repository: %v", err)
	}
}

func TestListItemsWritesNothing(t *testing.T) {
	f, env := listSetup(t)
	env.Run.DryRun = true
	if _, err := run(t, NewListItems(), env, map[string]any{}, nil, &memClaim{}); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"UpsertComment", "AddLabels", "SetAssignees", "CreateIssue"} {
		if f.Calls(m) != 0 {
			t.Errorf("%s called", m)
		}
	}
}

func TestListItemsCheckInputs(t *testing.T) {
	tests := []struct {
		with map[string]any
		want string
	}{
		{map[string]any{}, ""},
		{map[string]any{"unassigned": true}, ""},
		{map[string]any{"kind": "pulls", "skip_drafts": true}, ""},
		{map[string]any{"kind": "pulls", "unassigned": true}, ""},
		{map[string]any{"state": "closed", "since_days": 7}, ""},
		{map[string]any{"kind": "pulls", "state": "merged", "since_days": 7}, ""},
		{map[string]any{"state": "merged", "since_days": 7}, "state"},
		{map[string]any{"state": "closed"}, "since_days"},
		{map[string]any{"since_days": 7}, "since_days"},
		{map[string]any{"skip_drafts": true}, "skip_drafts"},
	}
	for _, tt := range tests {
		ps := NewListItems().CheckInputs(tt.with)
		switch {
		case tt.want == "" && len(ps) > 0:
			t.Errorf("%v: %v", tt.with, ps)
		case tt.want != "" && (len(ps) != 1 || ps[0].Input != tt.want):
			t.Errorf("%v: %v, want a problem at %s", tt.with, ps, tt.want)
		}
	}
}

func TestListItemsLeavesOutAnEmptyExcerpt(t *testing.T) {
	f := forgetest.New(bot)
	f.AddRepo(repoA)
	f.AddIssue(repoA, "erin", "Only a marker", "<!-- oakassistant:created/u_1/abc -->")
	env := steps.Env{Target: forge.Repository{ID: "r1", Repo: repoA}, TargetForge: f, RepositoryRef: "fake:oak/app"}
	res, err := run(t, NewListItems(), env, map[string]any{"excerpts": true}, nil, &memClaim{})
	if text, _ := res.Outputs["items"].(string); err != nil || strings.Contains(text, "\n") || strings.Contains(text, "created/") {
		t.Errorf("%v, %q", err, text)
	}
}

func TestListItemsUnassignedPulls(t *testing.T) {
	f, env := listSetup(t)
	f.AddPull(repoA, forge.PullRequest{Title: "Taken work", Author: forge.User{Login: "kim"}, Assignees: []string{"alice"}})
	res, err := run(t, NewListItems(), env, map[string]any{"kind": ListPulls, "unassigned": true}, nil, &memClaim{})
	if text, _ := res.Outputs["items"].(string); err != nil || strings.Contains(text, "Taken work") || res.Outputs["count"] != int64(3) {
		t.Errorf("%v, %q", err, text)
	}
	res, err = run(t, NewListItems(), env, map[string]any{"kind": ListPulls, "limit": int64(1)}, nil, &memClaim{})
	if text, _ := res.Outputs["items"].(string); err != nil || !strings.Contains(text, "assigned: `alice`") {
		t.Errorf("%v, %q", err, text)
	}
}

// An old merge with a recent comment must stay out.
func TestListItemsClosed(t *testing.T) {
	f := forgetest.New(bot)
	f.AddRepo(repoA)
	pull := func(title string, merged bool) int {
		p := f.AddPull(repoA, forge.PullRequest{Title: title, Author: forge.User{Login: "erin"}})
		f.UpdatePull(repoA, p.Number, func(p *forge.PullRequest) { p.State, p.Merged = forge.StateClosed, merged })
		return p.Number
	}
	old := pull("Old merge", true)
	f.Advance(30 * 24 * time.Hour)
	f.UpdatePull(repoA, old, func(p *forge.PullRequest) { p.Body = "commented on" })
	pull("New merge", true)
	pull("Declined", false)
	f.AddPull(repoA, forge.PullRequest{Title: "Still open", Author: forge.User{Login: "erin"}})
	is := f.AddIssue(repoA, "erin", "Done issue", "")
	f.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
	f.AddIssue(repoA, "erin", "Open issue", "")
	now := f.Now()
	env := steps.Env{Target: forge.Repository{ID: "r1", Repo: repoA}, TargetForge: f, RepositoryRef: "fake:oak/app", Now: func() time.Time { return now }}
	for _, tc := range []struct {
		in   map[string]any
		want []string
		word string
	}{
		{map[string]any{"kind": ListPulls, "state": StateMerged, "since_days": int64(7)}, []string{"New merge"}, "merged 20"},
		{map[string]any{"kind": ListPulls, "state": StateClosed, "since_days": int64(7)}, []string{"Declined", "New merge"}, "closed 20"},
		{map[string]any{"kind": ListPulls, "state": StateMerged, "since_days": int64(60)}, []string{"New merge", "Old merge"}, "merged 20"},
		{map[string]any{"state": StateClosed, "since_days": int64(7)}, []string{"Done issue"}, "closed 20"},
	} {
		res, err := run(t, NewListItems(), env, tc.in, nil, &memClaim{})
		if err != nil {
			t.Fatal(err)
		}
		text, _ := res.Outputs["items"].(string)
		lines := strings.Split(text, "\n")
		if len(lines) != len(tc.want) || !strings.Contains(text, tc.word) || res.Outputs["truncated"] != false {
			t.Errorf("%v: %q", tc.in, text)
			continue
		}
		for i, w := range tc.want {
			if !strings.Contains(lines[i], w) {
				t.Errorf("%v: line %d = %q, want %q", tc.in, i, lines[i], w)
			}
		}
	}
	f.MaxItems = 1
	res, err := run(t, NewListItems(), env, map[string]any{"kind": ListPulls, "state": StateClosed, "since_days": int64(60)}, nil, &memClaim{})
	if err != nil || res.Outputs["truncated"] != true {
		t.Errorf("a cut listing: %v, %v", res.Outputs, err)
	}
}
