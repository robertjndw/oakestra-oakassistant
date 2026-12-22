package e2e

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// typeOnlyTriage is a bug triage whose only possible change is the issue
// type: no labels, no candidates, nothing missing, no duplicates.
const typeOnlyTriage = `{"type":"bug","confidence":0.9,"labels":[],"duplicates":[],
	"suspected_area":[],"assignee_candidates":[],"missing_information":[],"summary":"A crash on start."}`

func refusedScript(result string) func(string, string) []agenttest.Turn {
	return func(string, string) []agenttest.Turn {
		return []agenttest.Turn{
			agenttest.ToolTurn("read_file", `{"path":"main.go"}`), agenttest.FinishTurn(result),
			agenttest.ToolTurn("grep", `{"pattern":"package"}`), agenttest.FinishTurn(enrichResult),
		}
	}
}

// crashAfterIssueType: the server dies after the type is set and before the
// comment, on a forge that takes the type. The retry sets nothing twice and
// the comment says the type was set.
func TestWorkflowCrashBetweenIssueTypeAndComment(t *testing.T) {
	var died atomic.Bool
	f := newFlow(t, issueScript(agenttest.FinishTurn(typeOnlyTriage)), flowOpts{wrap: func(id string, real steps.ActionStep) steps.ActionStep {
		if id == "forge.set_issue_type" {
			return crashAfter{ActionStep: real, crashed: &died}
		}
		return real
	}})
	f.save(issueFlow(t, "triage-with-writes"))
	compareSetup(f.fake)
	is := addIssue(f.fake, "erin", "Panic on start", "It panics.")
	f.poll()
	if !f.tickUntilCrash() {
		t.Fatal("the step never wrote")
	}
	if got := f.issue(is.Number); got.Type != "Bug" {
		t.Fatalf("type at the crash = %q", got.Type)
	}
	if n := len(f.fake.Comments(repoA, forge.IssueSubject(is.Number))); n != 0 {
		t.Fatalf("%d comments before the comment step", n)
	}
	f.settle()
	f.wantRun(f.only(), engine.StateDone)
	if got := f.issue(is.Number); got.Type != "Bug" {
		t.Errorf("type = %q", got.Type)
	}
	cs := f.fake.Comments(repoA, forge.IssueSubject(is.Number))
	if len(cs) != 1 || !strings.Contains(cs[0].Body, "issue type set to `Bug`") {
		t.Errorf("comments %+v", cs)
	}
	if len(f.jobs()) != 1 {
		t.Errorf("jobs = %d", len(f.jobs()))
	}
}

// A refusal that comes again on the retry (the crash came after the
// forge said no) still gives the comment without the type.
func TestWorkflowCrashAfterRefusedIssueType(t *testing.T) {
	var died atomic.Bool
	f := newFlow(t, issueScript(agenttest.FinishTurn(typeOnlyTriage)), flowOpts{wrap: func(id string, real steps.ActionStep) steps.ActionStep {
		if id == "forge.set_issue_type" {
			return refuseThenCrash{ActionStep: real, crashed: &died}
		}
		return real
	}})
	f.save(issueFlow(t, "triage-with-writes"))
	compareSetup(f.fake)
	f.fake.FailNext("SetIssueType", forge.ErrForbidden)
	f.fake.FailNext("SetIssueType", forge.ErrForbidden)
	is := addIssue(f.fake, "erin", "Panic on start", "It panics.")
	f.poll()
	if !f.tickUntilCrash() {
		t.Fatal("the step never ran")
	}
	f.settle()
	f.wantRun(f.only(), engine.StateDone)
	cs := f.fake.Comments(repoA, forge.IssueSubject(is.Number))
	if len(cs) != 1 || strings.Contains(cs[0].Body, "issue type set") || f.issue(is.Number).Type != "" {
		t.Errorf("comments %+v type %q", cs, f.issue(is.Number).Type)
	}
}

// refuseThenCrash dies after the step finished although its write was
// refused, which the claim must survive.
type refuseThenCrash struct {
	steps.ActionStep
	crashed *atomic.Bool
}

func (c refuseThenCrash) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	res, err := c.ActionStep.Run(ctx, env, claim)
	if err == nil && strings.Contains(res.Note, "did not accept") && c.crashed.CompareAndSwap(false, true) {
		panic(crashed{})
	}
	return res, err
}
