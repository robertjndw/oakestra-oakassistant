package workflow_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// TestMistakeWording pins the sentences for the mistakes people make when
// they write a workflow by hand: each names the place and says what to do
// instead, so the admin can fix the file without reading the catalog.
func TestMistakeWording(t *testing.T) {
	writer := "  - id: write\n    uses: agent.run\n    with: {prompt: Fix the docs, tools: edit, output: {title: string, summary: string}}\n"
	cases := []struct {
		name, doc, path string
		// want are all parts the sentence must hold.
		want []string
	}{
		{"unknown step type", doc(onIssue, "  - {uses: forge.coment, with: {body: x}}\n"), "steps[0].uses",
			[]string{`"forge.coment" is not a step type.`, "Did you mean forge.comment?", "The step types are agent.run, decide.ask, http.request"}},
		{"unknown input", doc(onIssue, "  - {uses: forge.comment, with: {body: x, makrer: m}}\n"), "steps[0].with.makrer",
			[]string{`"makrer" is not an input of forge.comment.`, "Did you mean marker?", "It takes on, body, marker."}},
		{"wrong reference", doc(onIssue, writer+"  - {uses: forge.comment, with: {body: '{{ steps.wirte.output.title }}'}}\n"), "steps[1].with.body",
			[]string{`No step has the id "wirte".`, "Did you mean write?", "The steps this one can read are write."}},
		{"reference with no ids to read", doc(onIssue, "  - {uses: forge.comment, with: {body: '{{ steps.pr.url }}'}}\n"), "steps[0].with.body",
			[]string{`No step has the id "pr".`, "give the step you mean an id, such as id: write"}},
		{"missing output field", doc(onIssue, writer+"  - {uses: forge.comment, with: {body: '{{ steps.write.output.titel }}'}}\n"), "steps[1].with.body",
			[]string{"steps.write.output has no field titel.", "Did you mean title?", "Declare it under the step's output, which has summary, title."}},
		{"no output declared", doc(onIssue, "  - {id: write, uses: agent.run, with: {prompt: x}}\n  - {uses: forge.comment, with: {body: '{{ steps.write.output.summary }}'}}\n"), "steps[1].with.body",
			[]string{"steps.write.output has no field summary.", "add it to the step, such as output: {summary: string}"}},
		{"changes of a read-only agent", doc(onIssue, "  - {id: write, uses: agent.run, with: {prompt: x}}\n  - {uses: forge.open_pull, with: {changes: '{{ steps.write.changes }}', title: t}}\n"), "steps[1].with.changes",
			[]string{"steps.write has no field changes.", "set tools on the step write"}},
		{"missing input", doc(onIssue, "  - {uses: forge.comment}\n"), "steps[0].with",
			[]string{"forge.comment needs the input body: add it under with (The text)."}},
		{"templated repository", doc(onPull, "  - {id: write, uses: agent.run, with: {prompt: x, repository: '{{ item.repository }}'}}\n"), "steps[0].with.repository",
			[]string{"repository must be written out as account:owner/name, such as github:oakestra/docs, not filled from a template"}},
		{"repository that is no reference", doc(onPull, "  - {id: write, uses: agent.run, with: {prompt: x, repository: oakestra/docs}}\n"), "steps[0].with.repository",
			[]string{`"oakestra/docs" is not a repository; write account:owner/name, such as github:oakestra/oakestra.`}},
		{"wrong type", doc(onIssue, writer+"  - {uses: forge.assign, with: {assignees: ['{{ steps.write.output.title }}']}}\n"), "steps[1].with.assignees[0]",
			[]string{"This expects a login, but steps.write.output.title is text.", "write the value out, or take it from a field of that type such as item.author"}},
		{"object placed in text", doc(onIssue, "  - {uses: forge.comment, with: {body: '{{ event }}'}}\n"), "steps[0].with.body",
			[]string{"This expects text, but event is a event.", "Pick a field of it instead"}},
		{"ask with no question", doc(onIssue, "  - {uses: forge.comment, with: {body: x}}\n") + "if: {ask: ''}\n", "if.ask",
			[]string{"Write the question after ask, as a yes or no question about the item, such as ask: Does this pull request"}},
		{"ask with null", doc(onIssue, "  - {uses: forge.comment, with: {body: x}}\n") + "if: {all: [{ask: null}]}\n", "if.all[0].ask",
			[]string{"Write the question after ask"}},
		{"diff on issues", doc(onIssue, "  - {id: write, uses: agent.run, with: {prompt: x, context: [item, item.diff]}}\n"), "steps[0].with.context[1]",
			[]string{"item.diff only exists on pull requests", "Remove it, or trigger on pull requests."}},
		{"unknown context", doc(onPull, "  - {id: write, uses: agent.run, with: {prompt: x, context: [diff]}}\n"), "steps[0].with.context[0]",
			[]string{`This must be one of item, item.diff, item.comments, not "diff".`}},
		{"reserved output field", doc(onIssue, "  - {id: write, uses: agent.run, with: {prompt: x, output: {decisions: string}}}\n"), "steps[0].with.output.decisions",
			[]string{"decisions is reserved", "give the field another name"}},
		{"unknown tools", doc(onIssue, "  - {id: write, uses: agent.run, with: {prompt: x, tools: write}}\n"), "steps[0].with.tools",
			[]string{`This must be one of read, run, edit, edit_run, not "write".`}},
	}
	cat := blocks.MustCatalog()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, err := workflow.DecodeYAML([]byte(c.doc))
			var ps workflow.Problems
			if err != nil {
				ps, _ = errors.AsType[workflow.Problems](err)
			} else {
				ps = workflow.Validate(d, cat)
			}
			for _, p := range ps {
				if p.Path != c.path {
					continue
				}
				missing := ""
				for _, w := range c.want {
					if !strings.Contains(p.Message, w) {
						missing = w
					}
				}
				if missing != "" {
					t.Errorf("the problem at %s says %q, without %q", c.path, p.Message, missing)
				}
				if !strings.HasSuffix(p.Message, ".") && !strings.HasSuffix(p.Message, "?") || strings.ContainsAny(p.Message, dashes) {
					t.Errorf("message %q is not a plain sentence", p.Message)
				}
				return
			}
			t.Errorf("no problem at %s; got %v", c.path, ps)
		})
	}
}
