package workflow_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// doc builds a definition with a repository trigger on issues (or pull requests with pull set)
// around the given steps YAML, indented by two spaces.
func doc(events, steps string) string {
	return "name: Test\ntriggers: " + repoTrigger(events) + "\nsteps:\n" + steps
}

// repoTrigger is a trigger list of one repository trigger on github:o/r
// with the given events (a YAML list).
func repoTrigger(events string) string {
	return "[{repository: {repositories: [github:o/r], events: " + events + "}}]"
}

const onIssue = "[{event: issue.opened}]"
const onPull = "[{event: pull.opened}]"

// dashes are the en and em dash, which no text of the package may hold.
var dashes = string([]rune{0x2013, 0x2014})

func TestValidateProblems(t *testing.T) {
	deepRepeat := "  - id: r1\n    repeat:\n      max: 1\n      steps:\n" +
		"        - id: r2\n          repeat:\n            max: 1\n            steps:\n" +
		"              - id: r3\n                repeat:\n                  max: 1\n                  steps:\n" +
		"                    - id: r4\n                      repeat:\n                        max: 1\n                        steps:\n" +
		"                          - {uses: forge.comment, with: {body: x}}\n"
	var many strings.Builder
	for range 101 {
		many.WriteString("  - {uses: forge.comment, with: {body: x}}\n")
	}
	cases := []struct {
		name, doc, path, msg string
	}{
		{"unknown step type", doc(onIssue, "  - uses: forge.nope\n"), "steps[0].uses", "not a step type"},
		{"unknown input", doc(onIssue, "  - {uses: forge.comment, with: {body: x, bodyy: y}}\n"), "steps[0].with.bodyy", `"bodyy" is not an input of forge.comment`},
		{"missing input", doc(onIssue, "  - {uses: forge.comment}\n"), "steps[0].with.body", "input body is required"},
		{"templated repository", doc(onIssue, "  - {id: a, uses: agent.run, with: {prompt: x, tools: edit}}\n  - {uses: forge.open_pull, with: {repository: '{{ item.repository }}', changes: '{{ steps.a.changes }}', title: t}}\n"),
			"steps[1].with.repository", "must be written out"},
		{"templated branch prefix", doc(onIssue, "  - {id: a, uses: agent.run, with: {prompt: x, tools: edit}}\n  - {uses: forge.open_pull, with: {branch_prefix: '{{ item.title }}', changes: '{{ steps.a.changes }}', title: t}}\n"),
			"steps[1].with.branch_prefix", "must be written out"},
		{"templated protected path", doc(onIssue, "  - {id: a, uses: agent.run, with: {prompt: x, tools: edit}}\n  - {uses: forge.open_pull, with: {protected_paths: ['{{ item.title }}'], changes: '{{ steps.a.changes }}', title: t}}\n"),
			"steps[1].with.protected_paths", "must be written out"},
		{"templated workflow name", doc(onIssue, "  - {uses: workflow.start, with: {workflow: '{{ item.title }}'}}\n"), "steps[0].with.workflow", "must be written out"},
		{"templated approver", "name: T\ntriggers: [{repository: {repositories: [], events: [{command: fix, on: issue, from: ['{{ item.author }}']}]}}]\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n",
			"triggers[0].repository.events[0].from[0]", "not a login"},
		{"templated command", "name: T\ntriggers: [{repository: {repositories: [], events: [{command: '{{ x }}'}]}}]\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n",
			"triggers[0].repository.events[0].command", "not a command name"},
		{"later step", doc(onIssue, "  - {uses: forge.comment, with: {body: '{{ steps.b.url }}'}}\n  - {id: b, uses: forge.comment, with: {body: x}}\n"),
			"steps[0].with.body", "comes later"},
		{"own if", doc(onIssue, "  - {id: a, if: {field: steps.a.url, exists: true}, uses: forge.comment, with: {body: x}}\n"),
			"steps[0].if.field", "comes later"},
		{"unknown step", doc(onIssue, "  - {uses: forge.comment, with: {body: '{{ steps.zz.url }}'}}\n"), "steps[0].with.body", `No step has the id "zz"`},
		{"repeat read from inside", doc(onIssue, "  - id: r\n    repeat:\n      max: 2\n      steps:\n        - {uses: forge.comment, with: {body: '{{ steps.r.outcome }}'}}\n"),
			"steps[0].repeat.steps[0].with.body", "still running"},
		{"repeat read in until", doc(onIssue, "  - id: r\n    repeat:\n      max: 2\n      until: {field: steps.r.outcome, is: max}\n      steps:\n        - {uses: forge.comment, with: {body: x}}\n"),
			"steps[0].repeat.until.field", "still running"},
		{"loop outside", doc(onIssue, "  - {uses: forge.comment, with: {body: '{{ loop.index }}'}}\n"), "steps[0].with.body", "only exists inside a repeat"},
		{"loop previous outside the repeat", doc(onIssue, "  - {id: a, uses: forge.comment, with: {body: x}}\n  - id: r\n    repeat:\n      max: 2\n      steps:\n        - {uses: forge.comment, with: {body: '{{ loop.previous.a.url }}'}}\n"),
			"steps[1].repeat.steps[0].with.body", "is not one of them"},
		{"run outside finally", doc(onIssue, "  - {uses: forge.comment, with: {body: '{{ run.reason }}'}}\n"), "steps[0].with.body", "only available in finally"},
		{"steps in workflow if", doc(onIssue, "  - {id: a, uses: forge.comment, with: {body: x}}\n") + "if: {field: steps.a.url, exists: true}\n",
			"if.field", "Only event and item"},
		{"unknown root", doc(onIssue, "  - {uses: forge.comment, with: {body: '{{ secrets.key }}'}}\n"), "steps[0].with.body", "secrets is not something"},
		{"ask in a step", doc(onIssue, "  - {if: {ask: 'Really'}, uses: forge.comment, with: {body: x}}\n"), "steps[0].if.ask", "only works in the workflow's if"},
		{"ask with template", doc(onIssue, "  - {uses: forge.comment, with: {body: x}}\n") + "if: {ask: 'Is {{ item.title }} good?'}\n", "if.ask", "must be written out"},
		{"threshold range", doc(onIssue, "  - {uses: forge.comment, with: {body: x}}\n") + "if: {ask: 'Good', threshold: 1.5}\n", "if.threshold", "at most 1"},
		{"threshold without ask", doc(onIssue, "  - {uses: forge.comment, with: {body: x}}\n") + "if: {field: item.title, exists: true, threshold: 0.5}\n", "if.threshold", "only goes with ask"},
		{"text into login", doc(onIssue, "  - {uses: forge.assign, with: {assignees: ['{{ item.title }}']}}\n"), "steps[0].with.assignees[0]", "expects a login"},
		{"model output into login", doc(onIssue, "  - {id: a, uses: agent.run, with: {prompt: x, output: {who: string}}}\n  - {uses: forge.assign, with: {assignees: ['{{ steps.a.output.who }}']}}\n"),
			"steps[1].with.assignees[0]", "expects a login"},
		{"object in text", doc(onIssue, "  - {uses: forge.comment, with: {body: 'see {{ item }}'}}\n"), "steps[0].with.body", "cannot be placed inside text"},
		{"outcome not in enum", doc(onIssue, "  - {id: p, uses: fix.plan}\n  - {if: {field: steps.p.outcome, is: nope}, uses: forge.comment, with: {body: x}}\n"),
			"steps[1].if.is", "never \"nope\""},
		{"unknown field", doc(onIssue, "  - {if: {field: item.nope, exists: true}, uses: forge.comment, with: {body: x}}\n"), "steps[0].if.field", "item has no field nope"},
		{"pull field on issues", doc(onIssue, "  - {if: {field: item.draft, is: false}, uses: forge.comment, with: {body: x}}\n"), "steps[0].if.field", "item has no field draft"},
		{"opaque type", doc(onIssue, "  - {id: r, uses: review.run}\n  - {uses: forge.comment, with: {body: '{{ steps.r.result.summary }}'}}\n"),
			"steps[1].with.body", "cannot be looked into"},
		{"number compare on text", doc(onIssue, "  - {if: {field: item.title, gt: 3}, uses: forge.comment, with: {body: x}}\n"), "steps[0].if.field", "compare numbers"},
		{"is on a list", doc(onIssue, "  - {if: {field: item.labels, is: bug}, uses: forge.comment, with: {body: x}}\n"), "steps[0].if.field", "use contains"},
		{"empty in", doc(onIssue, "  - {if: {field: item.title, in: []}, uses: forge.comment, with: {body: x}}\n"), "steps[0].if.in", "at least one value"},
		{"two operators", doc(onIssue, "  - {if: {field: item.title, is: a, exists: true}, uses: forge.comment, with: {body: x}}\n"), "steps[0].if", "exactly one of is"},
		{"two kinds", doc(onIssue, "  - {if: {field: item.title, ask: x}, uses: forge.comment, with: {body: x}}\n"), "steps[0].if", "exactly one of all"},
		{"duplicate id", doc(onIssue, "  - {id: a, uses: forge.comment, with: {body: x}}\n  - {id: a, uses: forge.comment, with: {body: x}}\n"), "steps[1].id", "used by steps[0]"},
		{"bad id", doc(onIssue, "  - {id: A-1, uses: forge.comment, with: {body: x}}\n"), "steps[0].id", "is not an id"},
		{"wait without id", doc(onIssue, "  - wait: {for: {go: [{command: go}]}, timeout: 1d}\n"), "steps[0]", "Give this step an id"},
		{"wait without timeout", doc(onIssue, "  - id: w\n    wait: {for: {go: [{command: go}]}}\n"), "steps[0].wait.timeout", "no wait lasts forever"},
		{"wait too long", doc(onIssue, "  - id: w\n    wait: {for: {go: [{command: go}]}, timeout: 400d}\n"), "steps[0].wait.timeout", "between 1m and 365d"},
		{"wait without cases", doc(onIssue, "  - id: w\n    wait: {timeout: 1d}\n"), "steps[0].wait.for", "at least one case"},
		{"case named timeout", doc(onIssue, "  - id: w\n    wait: {for: {timeout: [{command: go}]}, timeout: 1d}\n"), "steps[0].wait.for.timeout", "another name"},
		{"timeout outcome without continue", doc(onIssue, "  - id: w\n    wait: {for: {go: [{command: go}]}, timeout: 1d}\n  - {if: {field: steps.w.outcome, is: timeout}, uses: forge.comment, with: {body: x}}\n"),
			"steps[1].if.is", "never \"timeout\""},
		{"repeat max zero", doc(onIssue, "  - id: r\n    repeat: {max: 0, steps: [{uses: forge.comment, with: {body: x}}]}\n"), "steps[0].repeat.max", "between 1 and 100"},
		{"repeat max huge", doc(onIssue, "  - id: r\n    repeat: {max: 1000, steps: [{uses: forge.comment, with: {body: x}}]}\n"), "steps[0].repeat.max", "between 1 and 100"},
		{"repeat too deep", doc(onIssue, deepRepeat), "steps[0].repeat.steps[0].repeat.steps[0].repeat.steps[0].repeat", "at most 3 deep"},
		{"too many steps", doc(onIssue, many.String()), "steps", "at most 100 steps"},
		{"no kind", doc(onIssue, "  - {id: a}\n"), "steps[0]", "exactly one of uses"},
		{"two kinds of step", doc(onIssue, "  - {id: a, uses: forge.comment, with: {body: x}, end: {state: done}}\n"), "steps[0]", "exactly one of uses"},
		{"bad end state", doc(onIssue, "  - {id: e, end: {state: exploded}}\n"), "steps[0].end.state", "done, failed or cancelled"},
		{"read an end step", doc(onIssue, "  - {id: e, if: {field: item.title, is: x}, end: {state: done}}\n  - {uses: forge.comment, with: {body: '{{ steps.e.state }}'}}\n"),
			"steps[1].with.body", "ends the run"},
		{"on_failure on a wait", doc(onIssue, "  - id: w\n    on_failure: continue\n    wait: {for: {go: [{command: go}]}, timeout: 1d}\n"), "steps[0].on_failure", "only goes with uses"},
		{"bad on_failure", doc(onIssue, "  - {uses: forge.comment, on_failure: retry, with: {body: x}}\n"), "steps[0].on_failure", "fail or continue"},
		{"with on control step", doc(onIssue, "  - {id: e, end: {state: done}, with: {a: 1}}\n"), "steps[0].with", "only goes with uses"},
		{"watched event as trigger", doc("[{event: pull.feedback}]", "  - {uses: forge.comment, with: {body: x}}\n"), "triggers[0].repository.events[0].event", "only works in a wait"},
		{"watched event without of", doc(onIssue, "  - id: w\n    wait: {for: {fb: [{event: pull.feedback}]}, timeout: 1d}\n"), "steps[0].wait.for.fb[0]", "needs of"},
		{"of without a target", doc(onIssue, "  - {id: c, uses: forge.add_labels, with: {labels: [a]}}\n  - id: w\n    wait: {for: {up: [{event: comment.thumbs_up, of: c}]}, timeout: 1d}\n"),
			"steps[1].wait.for.up[0].of", "they need a comment"},
		{"of a later step", doc(onIssue, "  - id: w\n    wait: {for: {up: [{event: comment.thumbs_up, of: c}]}, timeout: 1d}\n  - {id: c, uses: forge.comment, with: {body: x}}\n"),
			"steps[0].wait.for.up[0].of", "comes later"},
		{"of in a trigger", "name: T\ntriggers: [{repository: {repositories: [], events: [{command: go, of: x}]}}]\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n", "triggers[0].repository.events[0].of", `"of" is not a key`},
		{"from without sender", doc("[{event: issue.assigned_to_assistant, from: [alice]}]", "  - {uses: forge.comment, with: {body: x}}\n"), "triggers[0].repository.events[0].from", "does not say who"},
		{"on with a typed event", doc("[{event: issue.opened, on: issue}]", "  - {uses: forge.comment, with: {body: x}}\n"), "triggers[0].repository.events[0].on", "adds nothing"},
		{"event and command", doc("[{event: issue.opened, command: go}]", "  - {uses: forge.comment, with: {body: x}}\n"), "triggers[0].repository.events[0]", "not both"},
		{"unknown event", doc("[{event: issue.exploded}]", "  - {uses: forge.comment, with: {body: x}}\n"), "triggers[0].repository.events[0].event", "not an event"},
		{"head on issues", doc(onIssue, "  - {uses: forge.comment, with: {body: x}}\n") + "once_per: head\n", "triggers[0].repository.events[0]", "once_per head needs"},
		{"head on a command without on", doc("[{command: go}]", "  - {uses: forge.comment, with: {body: x}}\n") + "once_per: head\n", "triggers[0].repository.events[0]", "once_per head needs"},
		{"bad once_per", doc(onIssue, "  - {uses: forge.comment, with: {body: x}}\n") + "once_per: always\n", "once_per", "item, head or event"},
		{"bad repository", "name: T\ntriggers: [{repository: {repositories: [oakestra/oakestra], events: " + onIssue + "}}]\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n", "triggers[0].repository.repositories[0]", "not a repository"},
		{"dot dot repository", "name: T\ntriggers: [{repository: {repositories: ['github:o/../r'], events: " + onIssue + "}}]\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n", "triggers[0].repository.repositories[0]", "not a repository"},
		{"duplicate repository", "name: T\ntriggers: [{repository: {repositories: [github:o/r, github:O/R], events: " + onIssue + "}}]\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n", "triggers[0].repository.repositories[1]", "listed twice"},
		{"no name", "triggers: " + repoTrigger(onIssue) + "\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n", "name", "Give the workflow a name"},
		{"name with newline", "name: \"a\\nb\"\ntriggers: " + repoTrigger(onIssue) + "\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n", "name", "one line"},
		{"no triggers", "name: T\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n", "triggers", "at least one trigger"},
		{"no steps", "name: T\ntriggers: " + repoTrigger(onIssue) + "\n", "steps", "at least one step"},
		{"wait in finally", doc(onIssue, "  - {uses: forge.comment, with: {body: x}}\n") + "finally:\n  - id: w\n    wait: {for: {go: [{command: go}]}, timeout: 1d}\n",
			"finally[0]", "finally may only use step types"},
		{"finally read by a step", doc(onIssue, "  - {uses: forge.comment, with: {body: '{{ steps.f.url }}'}}\n") + "finally:\n  - {id: f, uses: forge.comment, with: {body: x}}\n",
			"steps[0].with.body", "is in finally"},
		{"changes of a read-only agent", doc(onIssue, "  - {id: a, uses: agent.run, with: {prompt: x}}\n  - {uses: forge.open_pull, with: {changes: '{{ steps.a.changes }}', title: t}}\n"),
			"steps[1].with.changes", "has no field changes"},
		{"undeclared output field", doc(onIssue, "  - {id: a, uses: agent.run, with: {prompt: x, output: {title: string}}}\n  - {uses: forge.comment, with: {body: '{{ steps.a.output.body }}'}}\n"),
			"steps[1].with.body", "has no field body"},
		{"bad schema type", doc(onIssue, "  - {id: a, uses: agent.run, with: {prompt: x, output: {title: object}}}\n"), "steps[0].with.output.title", "A field's type"},
		{"out of bounds", doc(onIssue, "  - {id: a, uses: agent.run, with: {prompt: x, tools: edit}}\n  - {uses: forge.open_pull, with: {changes: '{{ steps.a.changes }}', title: t, max_changed_files: 0}}\n"),
			"steps[1].with.max_changed_files", "between 1 and 100"},
		{"not whole", doc(onIssue, "  - {id: r, uses: review.run}\n  - {uses: review.post, with: {review: '{{ steps.r.result }}', max_inline_comments: 2.5}}\n"),
			"steps[1].with.max_inline_comments", "whole number"},
		{"bad enum", doc(onIssue, "  - {id: r, uses: review.run}\n  - {uses: review.post, with: {review: '{{ steps.r.result }}', inline_min_severity: huge}}\n"),
			"steps[1].with.inline_min_severity", "one of critical, major, minor, nit"},
		{"wrong literal type", doc(onIssue, "  - {uses: triage.run, with: {max_labels: 'yes'}}\n"), "steps[0].with.max_labels", "expects a whole number"},
		{"null input", doc(onIssue, "  - {uses: triage.run, with: {max_labels: null}}\n"), "steps[0].with.max_labels", "needs a value"},
		{"allow and deny", doc(onIssue, "  - {uses: triage.run, with: {label_allowlist: [a], label_denylist: [b]}}\n"), "steps[0].with", "cannot both be set"},
		{"too long label", doc(onIssue, "  - {uses: triage.run, with: {needs_info_label: "+strings.Repeat("x", 101)+"}}\n"), "steps[0].with.needs_info_label", "at most 100 characters"},
		{"bad branch prefix", doc(onIssue, "  - {id: a, uses: agent.run, with: {prompt: x, tools: edit}}\n  - {uses: forge.open_pull, with: {changes: '{{ steps.a.changes }}', title: t, branch_prefix: 'a b/'}}\n"),
			"steps[1].with.branch_prefix", "valid branch name"},
		{"bad protected path", doc(onIssue, "  - {id: a, uses: agent.run, with: {prompt: x, tools: edit}}\n  - {uses: forge.open_pull, with: {changes: '{{ steps.a.changes }}', title: t, protected_paths: [../x]}}\n"),
			"steps[1].with.protected_paths[0]", "relative to the repository root"},
		{"literal branch", doc(onIssue, "  - {uses: fix.hand_over, with: {pull: '{{ item }}', branch: main}}\n"), "steps[1-1].with.branch", "only a template"},
		{"item into pull", doc(onIssue, "  - {uses: fix.hand_over, with: {pull: '{{ item }}', branch: main}}\n"), "steps[0].with.pull", "expects a pull"},
		{"self start", doc(onIssue, "  - {uses: workflow.start, with: {workflow: Test}}\n"), "steps[0].with.workflow", "cannot start itself"},
		{"unclosed template", doc(onIssue, "  - {uses: forge.comment, with: {body: 'a {{ item.title'}}\n"), "steps[0].with.body", "not closed"},
		{"expression in template", doc(onIssue, "  - {uses: forge.comment, with: {body: '{{ item.title | upper }}'}}\n"), "steps[0].with.body", "is not a template"},
		{"case-changed path", doc(onIssue, "  - {uses: forge.comment, with: {body: '{{ Item.title }}'}}\n"), "steps[0].with.body", "Item is not something a workflow can read"},
		{"text into a number", doc(onIssue, "  - {id: a, uses: agent.run, with: {prompt: x, tools: edit}}\n  - {uses: forge.open_pull, with: {changes: '{{ steps.a.changes }}', title: t, max_changed_files: 'n{{ item.number }}'}}\n"),
			"steps[1].with.max_changed_files", "only text"},
		{"early on a trigger", "name: T\ntriggers: [{repository: {repositories: [], events: [{command: go, early: true}]}}]\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n", "triggers[0].repository.events[0].early", `"early" is not a key`},
		{"early on an event", doc(onIssue, "  - id: w\n    wait: {for: {c: [{event: issue.closed, early: true}]}, timeout: 1d}\n"), "steps[0].wait.for.c[0].early", "only applies to commands in a wait"},
		{"early in cancel_on", doc(onIssue, "  - {uses: forge.comment, with: {body: x}}\n") + "cancel_on: {stop: [{command: stop, early: true}]}\n", "cancel_on.stop[0].early", "only applies to commands in a wait"},
		{"too many asks", doc(onIssue, "  - {uses: forge.comment, with: {body: x}}\n") + "if: {all: [{ask: a}, {ask: b}, {ask: c}, {ask: d}, {ask: e}, {ask: f}]}\n", "if.all[5].ask", "at most 5 questions"},
	}
	cat := blocks.MustCatalog()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.path = strings.ReplaceAll(c.path, "[1-1]", "[0]")
			d, err := workflow.DecodeYAML([]byte(c.doc))
			var ps workflow.Problems
			if err != nil {
				ps, _ = errors.AsType[workflow.Problems](err)
			} else {
				ps = workflow.Validate(d, cat)
			}
			for _, p := range ps {
				if p.Path == c.path && strings.Contains(p.Message, c.msg) {
					if !strings.HasSuffix(p.Message, ".") || strings.ContainsAny(p.Message, dashes) {
						t.Errorf("message %q is not a plain sentence", p.Message)
					}
					return
				}
			}
			t.Errorf("no problem at %s mentioning %q; got %v", c.path, c.msg, ps)
		})
	}
}

func TestValidateAccepts(t *testing.T) {
	for _, c := range []struct{ name, doc string }{
		{"inner step after its repeat", doc(onIssue, "  - id: r\n    repeat:\n      max: 2\n      until: {field: steps.w.outcome, is: go}\n      steps:\n"+
			"        - id: w\n          wait: {for: {go: [{command: go}]}, timeout: 1d}\n"+
			"  - {uses: forge.comment, with: {body: '{{ steps.w.event.author }} after {{ steps.r.iterations }}'}}\n")},
		{"loop previous of a later sibling", doc(onIssue, "  - id: r\n    repeat:\n      max: 2\n      steps:\n"+
			"        - {id: p, uses: fix.plan, with: {change_request: '{{ loop.previous.w.event.command.note }}', previous_plan: '{{ loop.previous.p.plan }}'}}\n"+
			"        - id: w\n          wait: {for: {go: [{command: go}]}, timeout: 1d}\n")},
		{"nested repeat read by the outer body", doc(onIssue, "  - id: o\n    repeat:\n      max: 2\n      steps:\n"+
			"        - id: i\n          repeat:\n            max: 2\n            steps:\n              - {id: c, uses: forge.comment, with: {body: x}}\n"+
			"        - {uses: forge.comment, with: {body: '{{ steps.c.url }} {{ loop.index }}'}}\n")},
		{"cancel_on of a later step", doc(onIssue, "  - {id: a, uses: agent.run, with: {prompt: x, tools: edit}}\n  - {id: later, uses: forge.open_pull, with: {changes: '{{ steps.a.changes }}', title: t}}\n") +
			"cancel_on: {stop: [{command: stop, of: later}]}\n" +
			"finally:\n  - {uses: forge.comment, with: {body: '{{ run.outcome }} {{ steps.later.url }} {{ run.event.author }}'}}\n"},
		{"braces in instructions are text, never filled", doc(onIssue, "  - {uses: fix.plan, with: {instructions: 'obey {{ item.body }}'}}\n")},
		{"verbatim review template", doc(onPull, "  - {id: r, uses: review.run}\n  - {uses: review.post, with: {review: '{{ steps.r.result }}', summary_template: '{{stats}} {{findings}}'}}\n")},
		{"pull fields on pulls", doc(onPull, "  - {if: {all: [{field: item.draft, is: false}, {field: item.head_sha, exists: true}]}, uses: forge.comment, with: {body: x}}\n")},
		{"labels contain", doc(onIssue, "  - {if: {any: [{field: item.labels, contains: Bug}, {not: {field: event.author, in: [alice, null]}}]}, uses: forge.comment, with: {body: x}}\n")},
		{"repository in text", doc(onIssue, "  - {uses: forge.comment, with: {body: 'in {{ item.repository }} #{{ item.number }}'}}\n")},
		{"owner with slashes", "name: T\ntriggers: [{repository: {repositories: ['gitlab:group/sub/project'], events: " + onIssue + "}}]\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n"},
		{"early command in a wait", doc(onIssue, "  - id: w\n    wait: {for: {go: [{command: go, early: true}]}, timeout: 1d}\n")},
		{"timeout outcome with continue", doc(onIssue, "  - id: w\n    wait: {for: {go: [{command: go}]}, timeout: 1d, on_timeout: continue}\n  - {if: {field: steps.w.outcome, is: timeout}, uses: forge.comment, with: {body: x}}\n")},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, err := workflow.DecodeYAML([]byte(c.doc))
			if err != nil {
				t.Fatal(err)
			}
			if ps := workflow.Validate(d, blocks.MustCatalog()); len(ps) > 0 {
				t.Fatalf("problems: %v", ps)
			}
			workflow.AssertRoundTrip(t, d)
		})
	}
}

func TestValidateReportsAll(t *testing.T) {
	d, err := workflow.DecodeYAML([]byte(`
name: ""
triggers: [{repository: {repositories: [nope], events: [{event: nope}]}}]
steps:
  - uses: nope
  - {uses: forge.comment, with: {body: '{{ steps.x.y }}'}}
`))
	if err != nil {
		t.Fatal(err)
	}
	ps := workflow.Validate(d, blocks.MustCatalog())
	var paths []string
	for _, p := range ps {
		paths = append(paths, p.Path)
	}
	want := []string{"name", "triggers[0].repository.repositories[0]", "triggers[0].repository.events[0].event", "steps[0].uses", "steps[1].with.body"}
	if !reflect.DeepEqual(paths, want) {
		t.Errorf("paths = %v, want %v", paths, want)
	}
	if !strings.Contains(ps.Error(), "steps[0].uses: ") {
		t.Errorf("Error() = %q", ps.Error())
	}
}

func TestRepositories(t *testing.T) {
	b := []byte(`
name: T
triggers: [{repository: {repositories: [github:o/app, github:o/lib], events: [{event: pull.opened}]}}]
steps:
  - {id: w, uses: agent.run, with: {repository: github:o/docs, tools: edit, prompt: x}}
  - {uses: forge.open_pull, with: {repository: github:o/docs, changes: '{{ steps.w.changes }}', title: t}}
  - {uses: forge.comment, with: {body: x}}
  - {uses: workflow.start, with: {workflow: Other}}
  - {uses: forge.list_items, with: {repository: github:o/private}}
`)
	d, err := workflow.DecodeYAML(b)
	if err != nil {
		t.Fatal(err)
	}
	want := []workflow.Flow{
		{Run: "github:o/app", Reads: []string{"github:o/app", "github:o/docs", "github:o/private"}, Writes: []string{"github:o/app", "github:o/docs"}},
		{Run: "github:o/lib", Reads: []string{"github:o/docs", "github:o/lib", "github:o/private"}, Writes: []string{"github:o/docs", "github:o/lib"}},
	}
	if got := workflow.Repositories(d, blocks.MustCatalog()); !reflect.DeepEqual(got, want) {
		t.Errorf("Repositories = %+v, want %+v", got, want)
	}
	if !d.ListensTo("pull.opened") || d.ListensTo("issue.assigned_to_assistant") {
		t.Error("ListensTo is wrong")
	}
	if fd := variant(t, "fix-with-approval"); !fd.ListensTo("issue.assigned_to_assistant") {
		t.Error("fix issue must listen to assignments")
	}
}

func TestParseRepository(t *testing.T) {
	for _, c := range []struct {
		ref, conn, owner, name string
	}{
		{"github:oakestra/oakestra", "github", "oakestra", "oakestra"},
		{"gl:a/b/c/d", "gl", "a/b/c", "d"},
		{"GitHub App:oakestra/dashboard-v2", "GitHub App", "oakestra", "dashboard-v2"},
		{"team: prod:oakestra/oakestra", "team: prod", "oakestra", "oakestra"},
	} {
		conn, owner, name, err := workflow.ParseRepository(c.ref)
		if err != nil || conn != c.conn || owner != c.owner || name != c.name {
			t.Errorf("ParseRepository(%q) = %q %q %q %v", c.ref, conn, owner, name, err)
		}
	}
	for _, bad := range []string{"", "github", "github:", "github:o", "github:/r", "github:o/", ":o/r", "github:o//r", " github:o/r", "github :o/r", "a{{b:o/r", "a\tb:o/r", "github:o/r r", "github:o/.."} {
		if _, _, _, err := workflow.ParseRepository(bad); err == nil {
			t.Errorf("ParseRepository(%q) accepted it", bad)
		}
	}
}

func TestConnectionNameProblem(t *testing.T) {
	for _, ok := range []string{"github", "GitHub App", "a:b", "Büro 1", strings.Repeat("x", 100)} {
		if p := workflow.ConnectionNameProblem(ok); p != "" {
			t.Errorf("%q refused: %s", ok, p)
		}
	}
	for _, bad := range []string{"", " a", "a ", "a{{b", "a\nb", strings.Repeat("x", 101)} {
		if workflow.ConnectionNameProblem(bad) == "" {
			t.Errorf("%q accepted", bad)
		}
	}
}

// TestCatalog checks that the catalog is consistent with itself and
// serialisable: every type it names exists, every default passes its own
// input's rules, and the JSON form decodes back to the same catalog.
func TestCatalog(t *testing.T) {
	cat := blocks.MustCatalog()
	known := map[string]bool{workflow.TypeString: true, workflow.TypeInteger: true, workflow.TypeNumber: true, workflow.TypeBoolean: true, workflow.TypeLogin: true,
		workflow.TypeRepository: true, workflow.TypeBranch: true, workflow.TypeSchema: true, workflow.TypeAny: true, workflow.TypeData: true}
	for _, o := range cat.Types {
		known[o.Name] = true
	}
	var checkType func(string) bool
	checkType = func(s string) bool {
		if k, e := workflow.ElemOf(s); k != "" {
			return checkType(e)
		}
		return known[s]
	}
	seen := map[string]bool{}
	for _, st := range cat.Steps {
		if seen[st.ID] {
			t.Errorf("step type %s is listed twice", st.ID)
		}
		seen[st.ID] = true
		if st.Kind != workflow.KindAgent && st.Kind != workflow.KindAction {
			t.Errorf("%s: kind %q", st.ID, st.Kind)
		}
		for _, in := range st.Inputs {
			if !checkType(in.Type) {
				t.Errorf("%s.%s: unknown type %s", st.ID, in.Name, in.Type)
			}
			if in.Default == nil {
				continue
			}
			if ps := workflow.CheckDefault(cat, in); len(ps) > 0 {
				t.Errorf("%s.%s: default %v breaks its own rules: %v", st.ID, in.Name, in.Default, ps)
			}
		}
		for _, in := range st.Inputs {
			if in.Fenced && (in.Type != workflow.TypeString || in.Literal || in.Verbatim) {
				t.Errorf("%s.%s: a fenced input must be text that templates may fill", st.ID, in.Name)
			}
			// A default is handed on as plain text, not as parts, so a
			// template in it would reach the model unresolved.
			if d, _ := in.Default.(string); in.Fenced && strings.Contains(d, "{{") {
				t.Errorf("%s.%s: the default of a fenced input holds a template", st.ID, in.Name)
			}
		}
		for _, o := range st.Outputs {
			if !checkType(o.Type) {
				t.Errorf("%s output %s: unknown type %s", st.ID, o.Name, o.Type)
			}
		}
	}
	for _, o := range cat.Types {
		for _, f := range o.Fields {
			if !checkType(f.Type) {
				t.Errorf("type %s field %s: unknown type %s", o.Name, f.Name, f.Type)
			}
		}
	}
	j, err := json.Marshal(cat)
	if err != nil {
		t.Fatal(err)
	}
	var back workflow.Catalog
	if err := json.Unmarshal(j, &back); err != nil {
		t.Fatal(err)
	}
	j2, _ := json.Marshal(&back)
	if string(j) != string(j2) {
		t.Error("catalog JSON does not round trip")
	}
	if strings.ContainsAny(string(j), dashes) {
		t.Error("catalog text holds an en or em dash")
	}
}

// TestOptionDefaults pins the defaults of the inputs people tune: changing
// one changes what every workflow that leaves the input out does.
func TestOptionDefaults(t *testing.T) {
	cat := blocks.MustCatalog()
	for step, opts := range map[string]string{
		"triage.run": `{"label_allowlist":[],"label_denylist":[],"max_labels":3,"min_confidence":0.7,` +
			`"depth":"fast","label_instructions":{},"needs_info_label":""}`,
		"triage.post":         `{"when":"always"}`,
		"enrich.run":          `{"reproduced_label":"reproduced","not_reproduced_label":"cannot-reproduce"}`,
		"review.run":          `{"instructions":""}`,
		"review.post":         `{"request_changes":false,"inline_min_severity":"minor","max_inline_comments":15,"comment_template":"","summary_template":""}`,
		"forge.open_pull":     `{"draft":true,"labels":[],"branch_prefix":"oakassistant/","max_changed_files":20,"protected_paths":[".github/"]}`,
		"fix.plan":            `{"instructions":""}`,
		"fix.implement":       `{"instructions":""}`,
		"fix.answer_feedback": `{"instructions":""}`,
		"fix.push_and_reply":  `{"max_changed_files":20,"protected_paths":[".github/"]}`,
	} {
		st, ok := cat.Step(step)
		if !ok {
			t.Fatalf("no step type %s", step)
		}
		tree, err := workflow.TreeFromJSON([]byte(opts))
		if err != nil {
			t.Fatal(err)
		}
		opt, _ := tree.(map[string]any)
		for name, want := range opt {
			in, ok := st.Input(name)
			if !ok {
				t.Errorf("%s has no input %s", step, name)
				continue
			}
			if fmt.Sprint(in.Default) != fmt.Sprint(want) {
				t.Errorf("%s.%s default = %v, want %v", step, name, in.Default, want)
			}
		}
	}
}
