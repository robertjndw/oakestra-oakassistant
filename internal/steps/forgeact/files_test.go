package forgeact

import (
	"errors"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

func TestChangedFiles(t *testing.T) {
	f, env, _ := setup(t)
	pr := f.AddPull(repoA, forge.PullRequest{Title: "p", Author: forge.User{Login: "erin"}})
	env.Item.Subject = forge.PullSubject(pr.Number)
	files := []forge.FilePatch{
		{Path: "docs/guide/start.md", Status: "modified", Additions: 2, Deletions: 1},
		{Path: "internal/été.go", Status: "added", Additions: 9},
		{Path: "attic/old.txt", PreviousPath: "web/old.txt", Status: "renamed"},
		{Path: "a`b<!-- x -->@alice.sh", Status: "added"},
	}
	for _, tc := range []struct {
		name  string
		paths []any
		cut   bool
		count int64
	}{
		{"directory", []any{"docs/**"}, false, 1},
		{"directory with a slash", []any{"docs/"}, false, 1},
		{"name anywhere", []any{"*.md"}, false, 1},
		{"name at the top only", []any{"/*.md"}, false, 0},
		{"not ASCII", []any{"internal/été.go"}, false, 1},
		{"any of several", []any{"docs/**", "*.go"}, false, 2},
		{"moved out of a directory", []any{"web/**"}, false, 1},
		{"none left out", nil, false, 4},
		{"no match", []any{"cmd/**"}, false, 0},
		{"no match in a cut listing", []any{"cmd/**"}, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.SetDiff(repoA, pr.Number, forge.Diff{Files: files, Truncated: tc.cut})
			for _, dry := range []bool{false, true} {
				env.Run.DryRun = dry
				m := &memClaim{}
				in := map[string]any{}
				if tc.paths != nil {
					in["paths"] = tc.paths
				}
				res, err := run(t, ChangedFiles{}, env, in, nil, m)
				if err != nil {
					t.Fatal(err)
				}
				if res.Outputs["count"] != tc.count || res.Outputs["matched"] != (tc.count > 0) || res.Outputs["truncated"] != tc.cut || len(m.raw) != 0 {
					t.Errorf("outputs %v", res.Outputs)
				}
				text, _ := res.Outputs["files"].(string)
				if strings.Contains(text, "<!--") || (tc.count > 0) != (text != "") {
					t.Errorf("files %q", text)
				}
				if tc.cut && !strings.Contains(res.Note, "may match") {
					t.Errorf("the note hides the cut: %q", res.Note)
				}
			}
		})
	}
	env.Item.Subject = forge.IssueSubject(1)
	_, err := run(t, ChangedFiles{}, env, map[string]any{}, nil, &memClaim{})
	if _, ok := errors.AsType[*steps.SkipError](err); !ok {
		t.Errorf("an issue: %v", err)
	}
}

func TestChangedFilesCheckInputs(t *testing.T) {
	for _, tc := range []struct {
		paths []any
		ok    bool
	}{{nil, true}, {[]any{"docs/**", "*.md"}, true}, {[]any{"!docs/**"}, false}, {[]any{" "}, false}} {
		if ps := (ChangedFiles{}).CheckInputs(map[string]any{"paths": tc.paths}); (len(ps) == 0) != tc.ok {
			t.Errorf("%v: %v", tc.paths, ps)
		}
	}
}
