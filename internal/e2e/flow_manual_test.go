package e2e

import (
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// A manual run is someone asking: the conditions that keep automatic
// triggers off drafts and off issues without the bug label let it pass.
func TestWorkflowManualRunIsSomeoneAsking(t *testing.T) {
	template := func(id string) *workflow.Definition {
		return templateDef(t, id, "fake:"+repoA.FullName())
	}
	for _, tt := range []struct {
		name  string
		def   *workflow.Definition
		draft bool
	}{
		{"review of a draft", reviewFlowOf(t, "review", true, false), true},
		{"enrichment without the bug label", template("enrichment"), false},
		{"enrichment that applies", template("enrichment-verdict-label"), false},
		{"fix", template("plan-fix"), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFlow(t, func(string, string) []agenttest.Turn { return nil }, flowOpts{})
			w := f.save(tt.def)
			s := forge.IssueSubject(0)
			if tt.draft {
				s = forge.PullSubject(f.fake.AddPull(repoA, forge.PullRequest{Title: "WIP", Author: forge.User{Login: "erin"},
					HeadSHA: f.head, Draft: true}).Number)
			} else {
				s.Number = f.fake.AddIssue(repoA, "erin", "It crashes", "Always.").Number
			}
			r, err := f.eng.Start(t.Context(), engine.StartRequest{WorkflowID: w.ID, RepositoryID: f.repo.ID, Subject: s, By: "admin"})
			if err != nil {
				t.Fatal(err)
			}
			if err := f.eng.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			got, err := f.eng.GetRun(t.Context(), r.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.State != engine.StateRunning {
				t.Errorf("run is %s: %s", got.State, got.Reason)
			}
		})
	}
}
