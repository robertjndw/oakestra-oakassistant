package e2e

import (
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// started hands ev to the engine and returns the runs it started. No job
// runs: the tick that launches them never comes, so only the trigger
// decision is tested.
func (f *flow) started(ev forge.Event) int {
	f.t.Helper()
	before := len(f.runs())
	ev.Repo, ev.At = repoA, f.fake.Now()
	if err := f.eng.Sink().Handle(f.t.Context(), f.repo, ev); err != nil {
		f.t.Fatal(err)
	}
	return len(f.runs()) - before
}

func issueEvent(kind forge.EventKind, is forge.Issue) forge.Event {
	return forge.Event{Kind: kind, Subject: forge.IssueSubject(is.Number), Issue: &is}
}

// The triage templates start once per issue when it is opened or reopened,
// never on the assistant's own issues, closed issues, pull requests or
// other issue changes; an opened and a reopened event share one key.
func TestWorkflowTriageTriggers(t *testing.T) {
	for _, tt := range []struct {
		name   string
		author string
		kind   forge.EventKind
		closed bool
		want   int
	}{
		{"opened", "alice", forge.EventIssueOpened, false, 1},
		{"reopened", "alice", forge.EventIssueReopened, false, 1},
		{"bot's own issue", "oak-bot[bot]", forge.EventIssueOpened, false, 0},
		{"bot's own issue, any case", "OAK-BOT[bot]", forge.EventIssueOpened, false, 0},
		{"closed", "alice", forge.EventIssueOpened, true, 0},
		{"updated is ignored", "alice", forge.EventIssueUpdated, false, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFlow(t, triageScript, flowOpts{})
			f.save(issueFlow(t, "triage", withoutFollowUp))
			is := f.fake.AddIssue(repoA, tt.author, "Crash", "boom")
			if tt.closed {
				is = f.fake.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
			}
			if got := f.started(issueEvent(tt.kind, is)); got != tt.want {
				t.Fatalf("started %d runs, want %d", got, tt.want)
			}
			if tt.want == 1 {
				r := f.only()
				if !r.Automatic || !strings.HasSuffix(r.DedupeKey, "|item") {
					t.Errorf("run = %+v", r)
				}
				if again := f.started(issueEvent(forge.EventIssueReopened, is)); again != 0 {
					t.Errorf("a reopen started %d more runs", again)
				}
			}
		})
	}
	t.Run("pull request", func(t *testing.T) {
		f := newFlow(t, triageScript, flowOpts{})
		f.save(issueFlow(t, "triage", withoutFollowUp))
		pr := f.fake.AddPull(repoA, forge.PullRequest{Author: forge.User{Login: "alice"}})
		if got := f.started(forge.Event{Kind: forge.EventPullOpened, Subject: forge.PullSubject(pr.Number), Pull: &pr}); got != 0 {
			t.Fatalf("started %d runs on a pull request", got)
		}
	})
}

// withBugLabel puts label in place of the bug label in the enrichment's
// condition, as an author edits it; "" deletes the three issue events
// instead, as the template's comment says, so only triage's follow-up and
// the command start it.
func withBugLabel(label string) func(*workflow.Definition) {
	return func(d *workflow.Definition) {
		if label == "" {
			rt := d.Triggers[0].Repository
			rt.Events = slices.DeleteFunc(rt.Events, func(m workflow.Match) bool { return strings.HasPrefix(m.Event, "issue.") })
			return
		}
		for i := range d.If.All {
			for j := range d.If.All[i].Any {
				if c := &d.If.All[i].Any[j]; c.Field == "item.labels" {
					c.Contains = &workflow.Value{V: label}
					return
				}
			}
		}
		panic("the enrichment template has no label condition")
	}
}

// The enrichment templates start on an issue that carries the bug label when
// it is opened, reopened or labelled later, once per issue whatever the
// event, and never on the assistant's own issues or pull requests.
func TestWorkflowEnrichmentTriggers(t *testing.T) {
	for _, tt := range []struct {
		name   string
		kind   forge.EventKind
		author string
		labels []string
		label  *string
		want   int
	}{
		{"opened with bug", forge.EventIssueOpened, "alice", []string{"bug"}, nil, 1},
		{"label added later", forge.EventIssueUpdated, "alice", []string{"bug"}, nil, 1},
		{"label in another case", forge.EventIssueOpened, "alice", []string{"Bug"}, nil, 1},
		{"reopened", forge.EventIssueReopened, "alice", []string{"bug"}, nil, 1},
		{"no bug label", forge.EventIssueOpened, "alice", []string{"docs"}, nil, 0},
		{"configured label", forge.EventIssueOpened, "alice", []string{"kind/defect"}, new("kind/defect"), 1},
		{"default label not configured", forge.EventIssueOpened, "alice", []string{"bug"}, new("kind/defect"), 0},
		{"label trigger off", forge.EventIssueOpened, "alice", []string{"bug"}, new(""), 0},
		{"bot's own issue", forge.EventIssueOpened, "oak-bot[bot]", []string{"bug"}, nil, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFlow(t, enrichScript, flowOpts{})
			var edits []func(*workflow.Definition)
			if tt.label != nil {
				edits = append(edits, withBugLabel(*tt.label))
			}
			f.save(issueFlow(t, "enrichment", edits...))
			is := addIssue(f.fake, tt.author, "Crash", "boom", tt.labels...)
			// addIssue returns the issue before its labels; the event carries
			// the issue as the forge reports it.
			is, _ = f.fake.GetIssue(t.Context(), repoA, is.Number)
			if got := f.started(issueEvent(tt.kind, is)); got != tt.want {
				t.Fatalf("started %d runs, want %d", got, tt.want)
			}
			if tt.want == 1 {
				for _, k := range []forge.EventKind{forge.EventIssueOpened, forge.EventIssueUpdated, forge.EventIssueReopened} {
					if again := f.started(issueEvent(k, is)); again != 0 {
						t.Errorf("%s started %d more runs", k, again)
					}
				}
			}
		})
	}
}

// A command starts the triage or enrichment workflow only for people with
// write access, only with its own name and only on an issue; each command
// is its own run.
func TestWorkflowIssueCommands(t *testing.T) {
	for _, wf := range []struct{ template, command, other string }{
		{"triage", "/oak triage", "/oak enrich"},
		{"enrichment", "/oak enrich", "/oak triage"},
	} {
		for _, tt := range []struct {
			name, author, body string
			onPull             bool
			want               int
		}{
			{"writer", "writer", wf.command, false, 1},
			{"reader", "reader", wf.command, false, 0},
			{"bot", "oak-bot[bot]", wf.command, false, 0},
			{"other command", "writer", wf.other, false, 0},
			{"pull request", "writer", wf.command, true, 0},
		} {
			t.Run(wf.template+"/"+tt.name, func(t *testing.T) {
				f := newFlow(t, triageScript, flowOpts{})
				f.save(issueFlow(t, wf.template, func(d *workflow.Definition) {
					d.Steps = slices.DeleteFunc(d.Steps, func(s workflow.Step) bool { return s.Uses == "start_workflow" })
				}))
				s := forge.IssueSubject(f.fake.AddIssue(repoA, "alice", "Crash", "").Number)
				if tt.onPull {
					s = forge.PullSubject(f.fake.AddPull(repoA, forge.PullRequest{Author: forge.User{Login: "alice"}}).Number)
				}
				c := f.fake.AddComment(repoA, s, tt.author, tt.body)
				if got := f.started(forge.Event{Kind: forge.EventCommentCreated, Subject: s, Comment: &c}); got != tt.want {
					t.Fatalf("started %d runs, want %d", got, tt.want)
				}
				if tt.want == 1 {
					r := f.only()
					if r.Automatic || !strings.Contains(r.DedupeKey, "|event:") {
						t.Errorf("run = %+v", r)
					}
				}
			})
		}
	}
}
