package e2e

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// newFixFlow is the engine's whole system with the demo model editing
// main.go, the handle set, maintainer with write access and reader with
// read access, and commits made for real in the repository the runner
// clones, so a feedback job checks out the bot's branch.
func newFixFlow(t *testing.T, o flowOpts) *flow {
	t.Helper()
	f := newFlow(t, func(string, string) []agenttest.Turn { return nil }, o)
	f.llm.Respond = agenttest.Demo(agenttest.DemoOptions{AreaFile: "main.go"})
	f.fake.SetHandle(fixHandle)
	f.fake.SetPermission(repoA, "maintainer", forge.PermissionWrite)
	ctx := t.Context()
	f.fake.OnCommit = func(_ forge.Repo, c forgetest.FakeCommit) (string, error) {
		return commitInRepo(ctx, f.src, t.TempDir(), c)
	}
	return f
}

// fixFlowDef is a fix issue template for the flow's repository.
func fixFlowDef(t *testing.T, template string, edit ...func(*workflow.Definition)) *workflow.Definition {
	t.Helper()
	return templateDef(t, template, repoRef, edit...)
}

// planComment returns the bot's one comment under the fix marker on issue
// n and fails unless there is exactly one.
func (f *flow) planComment(n int) forge.Comment {
	f.t.Helper()
	var out []forge.Comment
	for _, c := range f.fake.Comments(repoA, forge.IssueSubject(n)) {
		if forge.HasMarker(c.Body, fixMarker) {
			out = append(out, c)
		}
	}
	if len(out) != 1 {
		f.t.Fatalf("issue #%d plan comments = %+v", n, out)
	}
	return out[0]
}

// noPlanComment fails when the bot has a plan comment on issue n.
func (f *flow) noPlanComment(n int) {
	f.t.Helper()
	for _, c := range f.fake.Comments(repoA, forge.IssueSubject(n)) {
		if forge.HasMarker(c.Body, fixMarker) {
			f.t.Fatalf("issue #%d has a plan comment:\n%s", n, c.Body)
		}
	}
}

// fixJobs returns the fix issue jobs by phase, in creation order.
func (f *flow) fixJobs() map[string][]jobs.Job {
	f.t.Helper()
	out := map[string][]jobs.Job{}
	list := f.jobs()
	slices.Reverse(list)
	for _, j := range list {
		if j.Feature == featurekit.FixIssueID {
			out[j.Phase] = append(out[j.Phase], j)
		}
	}
	return out
}

// doneJob fails unless j is done.
func (f *flow) doneJob(j jobs.Job) jobs.Job {
	f.t.Helper()
	got, err := f.m.Get(f.t.Context(), j.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	if got.State != jobs.StateDone {
		f.t.Fatalf("%s %s job: state %s, error %q", got.Feature, got.Phase, got.State, got.Error)
	}
	return got
}

// gitShow reads path at rev in the repository the runner clones.
func (f *flow) gitShow(rev, path string) string {
	f.t.Helper()
	out, err := runGit(f.t.Context(), f.src, "", nil, "show", rev+":"+path)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

// preview is a step row's preview.
func (f *flow) preview(s engine.RunStep) steps.Preview {
	f.t.Helper()
	var p steps.Preview
	if len(s.Preview) > 0 {
		if err := json.Unmarshal(s.Preview, &p); err != nil {
			f.t.Fatal(err)
		}
	}
	return p
}

// rows returns the rows of step id in run r, in the order they started.
func (f *flow) rows(r engine.Run, id string) []engine.RunStep {
	f.t.Helper()
	list, err := f.eng.RunSteps(f.t.Context(), r.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []engine.RunStep
	for _, s := range list {
		if s.StepID == id {
			out = append(out, s)
		}
	}
	return out
}

// assign hands issue n to the assistant's handle.
func (f *flow) assign(n int) {
	f.fake.UpdateIssue(repoA, n, func(i *forge.Issue) { i.Assignees = append(i.Assignees, fixHandle) })
}

// reacted reports whether comment id got reaction re.
func (f *flow) reacted(id int64, re forge.Reaction) bool {
	return slices.ContainsFunc(f.fake.Reactions(repoA), func(r forgetest.Reaction) bool {
		return r.Target.CommentID == id && r.Reaction == re
	})
}

// endsWith fails unless the plan comment of issue n ends with line.
func (f *flow) endsWith(n int, line string) {
	f.t.Helper()
	if body := f.planComment(n).Body; !strings.HasSuffix(body, "\n"+line+"\n") {
		f.t.Fatalf("plan comment does not end with %q:\n%s", line, body)
	}
}
