package e2e

import (
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// withApprovers narrows every command, thumbs-up and feedback matcher of a
// fix template to logins, which is how fix_issue's approvers option reads
// as a workflow. The assignment trigger names nobody, so it stays open.
func withApprovers(logins ...string) func(*workflow.Definition) {
	narrow := func(ms []workflow.Match) {
		for i := range ms {
			if ms[i].Command != "" || ms[i].Event == "comment.thumbs_up" || ms[i].Event == "pull.feedback" {
				ms[i].From = logins
			}
		}
	}
	cases := func(cs workflow.Cases) {
		for _, ms := range cs {
			narrow(ms)
		}
	}
	var walk func([]workflow.Step)
	walk = func(list []workflow.Step) {
		for i := range list {
			if w := list[i].Wait; w != nil {
				cases(w.For)
			}
			if r := list[i].Repeat; r != nil {
				cases(r.CancelOn)
				walk(r.Steps)
			}
		}
	}
	return func(d *workflow.Definition) {
		for _, t := range d.Triggers {
			if t.Repository != nil {
				narrow(t.Repository.Events)
			}
		}
		cases(d.CancelOn)
		walk(d.Steps)
	}
}

// Who starts a fix: people with write access by command or by naming the
// handle, never readers, the assistant itself or another command, never on a
// closed issue, and with approvers set only the listed people who also have
// write access, whatever the letter case of the list.
func TestFlowFixWhoStarts(t *testing.T) {
	for _, tt := range []struct {
		name, author, body string
		approvers          []string
		closed             bool
		want               int
	}{
		{"writer", "maintainer", "/oak fix", nil, false, 1},
		{"handle mention", "maintainer", "@" + fixHandle + " fix", nil, false, 1},
		{"reader", "reader", "/oak fix", nil, false, 0},
		{"bot", "oak-bot[bot]", "/oak fix", nil, false, 0},
		{"another command", "maintainer", "/oak triage", nil, false, 0},
		{"closed issue", "maintainer", "/oak fix", nil, true, 0},
		{"on the approvers list", "maintainer", "/oak fix", []string{"Maintainer"}, false, 1},
		{"writer not on the list", "writer", "/oak fix", []string{"maintainer"}, false, 0},
		{"listed without write access", "reader", "/oak fix", []string{"reader"}, false, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixFlow(t, flowOpts{})
			d := fixFlowDef(t, "fix-issue-apply")
			if tt.approvers != nil {
				withApprovers(tt.approvers...)(d)
			}
			f.save(d)
			is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
			if tt.closed {
				f.fake.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
			}
			s := forge.IssueSubject(is.Number)
			c := f.fake.AddComment(repoA, s, tt.author, tt.body)
			if got := f.started(forge.Event{Kind: forge.EventCommentCreated, Subject: s, Comment: &c}); got != tt.want {
				t.Fatalf("started %d runs, want %d", got, tt.want)
			}
			if tt.want == 1 && f.only().Automatic {
				t.Error("a command's run is automatic")
			}
		})
	}
}

// Assigning the assistant starts one automatic run on an open issue, none
// on a closed one, and none while a run of the issue is live.
func TestFlowFixAssignment(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	f.save(fixFlowDef(t, "fix-issue-apply"))
	assigned := func(n int) forge.Event {
		is := f.fake.UpdateIssue(repoA, n, func(i *forge.Issue) { i.Assignees = []string{fixHandle} })
		return forge.Event{Kind: forge.EventIssueAssigned, Subject: forge.IssueSubject(n), Issue: &is}
	}
	closed := f.fake.AddIssue(repoA, "erin", "Closed", "")
	f.fake.UpdateIssue(repoA, closed.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
	if got := f.started(assigned(closed.Number)); got != 0 {
		t.Fatalf("assigning a closed issue started %d runs", got)
	}
	is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
	if got := f.started(assigned(is.Number)); got != 1 {
		t.Fatalf("the assignment started %d runs", got)
	}
	if r := f.only(); !r.Automatic {
		t.Error("an assignment's run is not automatic")
	}
	ev := assigned(is.Number)
	ev.At = ev.At.Add(1)
	if got := f.started(ev); got != 0 {
		t.Errorf("an assignment while a run is live started %d runs", got)
	}
}

// Who approves a posted plan with a thumbs-up: a person with write access
// (narrowed by approvers), whose thumbs-up counts even after a reader's, and
// nothing but a thumbs-up.
func TestFlowFixWhoApproves(t *testing.T) {
	for _, tt := range []struct {
		name      string
		approvers []string
		react     map[string]forge.Reaction
		order     []string
		want      bool
	}{
		{"approver", nil, map[string]forge.Reaction{"maintainer": forge.ReactionThumbsUp}, []string{"maintainer"}, true},
		{"reader", nil, map[string]forge.Reaction{"reader": forge.ReactionThumbsUp}, []string{"reader"}, false},
		{"stranger", nil, map[string]forge.Reaction{"nobody": forge.ReactionThumbsUp}, []string{"nobody"}, false},
		{"another reaction", nil, map[string]forge.Reaction{"maintainer": forge.ReactionRocket}, []string{"maintainer"}, false},
		{"writer not on the list", []string{"maintainer"}, map[string]forge.Reaction{"writer": forge.ReactionThumbsUp}, []string{"writer"}, false},
		{"reader first, approver second", nil,
			map[string]forge.Reaction{"reader": forge.ReactionThumbsUp, "writer": forge.ReactionThumbsUp}, []string{"reader", "writer"}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixFlow(t, flowOpts{})
			d := fixFlowDef(t, "fix-issue-apply")
			if tt.approvers != nil {
				withApprovers(tt.approvers...)(d)
			}
			f.save(d)
			is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
			f.assign(is.Number)
			f.poll()
			f.settle()
			plan := f.planComment(is.Number)
			for _, who := range tt.order {
				f.fake.React(repoA, plan.ID, who, tt.react[who])
			}
			f.poll()
			f.settle()
			if got := len(f.fixJobs()[featurekit.PhaseImplement]) == 1; got != tt.want {
				t.Errorf("approved %v, want %v", got, tt.want)
			}
		})
	}
}

// With nothing to wait for, a poll reads nothing beyond its own listing for
// the fix workflow, and the suggest template never looks at reactions or
// writes more than its plan comment.
func TestFlowFixWatchIsQuiet(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	f.save(fixFlowDef(t, "fix-issue"))
	f.fake.AddIssue(repoA, "erin", "Nothing to do", "")
	f.poll()
	f.settle()
	for _, m := range []string{"ListCommentReactions", "ListPullFeedback"} {
		if n := f.fake.Calls(m); n != 0 {
			t.Errorf("%s was called %d times with nothing to watch", m, n)
		}
	}
	is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
	f.assign(is.Number)
	f.poll()
	f.settle()
	f.fake.React(repoA, f.planComment(is.Number).ID, "maintainer", forge.ReactionThumbsUp)
	f.poll()
	f.settle()
	if n := f.fake.Calls("ListCommentReactions"); n != 0 {
		t.Errorf("suggest mode read reactions %d times", n)
	}
	if f.fake.Calls("CommitFiles")+f.fake.Calls("OpenPull")+f.fake.Calls("AddLabels")+f.fake.Calls("SetAssignees") != 0 ||
		len(f.fake.Comments(repoA, forge.IssueSubject(is.Number))) != 1 {
		t.Error("suggest mode wrote more than the plan comment")
	}
}
