package workflow_test

import (
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

const say = "uses: forge.comment, with: {body: x}}\n"

// An empty path means the document is valid.
func TestValidateUsability(t *testing.T) {
	hooked := func(steps string) string {
		return "name: T\ntriggers: [{id: a, event: webhook.received}]\nsteps:\n" + steps
	}
	chat := func(cond string) string {
		return hooked("  - {id: s, if: " + cond + ", uses: agent.run, with: {prompt: x, workspace: none}}\n")
	}
	ask := func(with, cond string) string {
		return doc(onIssue, "  - {id: q, uses: decide.ask, with: {question: Q, context: [item]"+with+"}}\n  - {if: "+cond+", "+say)
	}
	wait := func(m string) string {
		return doc(onIssue, "  - {id: w, wait: {for: {c: ["+m+"]}, timeout: 1d}}\n")
	}
	cases := []struct{ name, doc, path, msg string }{
		{"data is", chat("{field: event.body.status, is: firing}"), "", ""},
		{"data number", chat("{field: event.body.n, gte: 5}"), "", ""},
		{"data in", chat("{field: event.body.n, in: [1, a, true]}"), "", ""},
		{"data contains", chat("{field: event.body.tags, contains: 3}"), "", ""},
		{"data keys", chat("{field: event.body.commonLabels.alert-name.0, is: x}"), "", ""},
		{"key below a declared field", doc(onIssue, "  - {if: {field: item.Title, is: x}, "+say), "steps[0].if.field", "Did you mean title?"},
		{"index into a declared list", doc(onIssue, "  - {if: {field: item.labels.0, is: x}, "+say), "steps[0].if.field", "cannot be looked into"},

		{"changed files of an issue", doc(onIssue, "  - {id: f, uses: forge.changed_files, with: {paths: [docs/**]}}\n"), "steps[0].uses", "only about issues"},

		{"template compared", doc(onIssue, "  - {if: {field: item.author, is: '{{ item.author }}'}, "+say), "steps[0].if.is", "a value you write out or a setting"},
		{"template in a list", doc(onIssue, "  - {if: {field: item.author, in: [a, '{{ item.author }}']}, "+say), "steps[0].if.in[1]", "a value you write out"},
		{"template contained", doc(onIssue, "  - {if: {field: item.title, contains: '{{ item.author }}'}, "+say), "steps[0].if.contains", "a value you write out"},
		{"setting compared", "settings: {who: alice}\n" + doc(onIssue, "  - {if: {field: item.author, is: '{{ settings.who }}'}, "+say), "", ""},
		{"unknown setting", "settings: {who: alice}\n" + doc(onIssue, "  - {if: {field: item.title, contains: '{{ settings.whom }}'}, "+say), "steps[0].if.contains", "No setting is named"},

		{"no field", doc(onIssue, "  - {if: {field: '', is: ''}, "+say), "steps[0].if.field", "Choose the field"},
		{"no field inside not", doc(onIssue, "  - {if: {not: {is: ''}}, "+say), "steps[0].if.not.field", "Choose the field"},
		{"empty condition", doc(onIssue, "  - {if: {}, "+say), "steps[0].if", "Choose what this condition checks"},

		{"yes of yes_no", ask("", "{field: steps.q.yes, is: true}"), "", ""},
		{"choice of choice", ask(", kind: choice, choices: [a, b]", "{field: steps.q.choice, is: a}"), "", ""},
		{"yes of choice", ask(", kind: choice, choices: [a, b]", "{field: steps.q.yes, is: true}"), "steps[1].if.field", "only gives yes with kind: yes_no"},
		{"choice of yes_no", ask("", "{field: steps.q.choice, is: a}"), "steps[1].if.field", "only gives choice with kind: choice"},

		{"by the opener", wait("{event: comment.created, by: item_author}"), "", ""},
		{"by the opener as a trigger", doc("[{event: comment.created, by: item_author}]", "  - {"+say), "", ""},
		{"by something else", wait("{event: comment.created, by: alice}"), "steps[0].wait.for.c[0].by", "must be item_author"},
		{"by with a command", wait("{command: go, by: item_author}"), "steps[0].wait.for.c[0].by", "only goes with comment.created"},
		{"by with another event", wait("{event: issue.closed, by: item_author}"), "steps[0].wait.for.c[0].by", "only goes with comment.created"},
		{"by with of", doc(onIssue, "  - {id: p, uses: forge.open_issue, with: {title: t}}\n  - {id: w, wait: {for: {c: [{event: comment.created, by: item_author, of: p}]}, timeout: 1d}}\n"),
			"steps[1].wait.for.c[0].by", "cannot go with of"},

		{"run link in a step", doc(onIssue, "  - {uses: forge.comment, with: {body: '{{ run.id }} {{ run.url }}'}}\n"), "", ""},
		{"run link in finally", doc(onIssue, "  - {"+say) + "finally:\n  - {uses: forge.comment, with: {body: '{{ run.url }} {{ run.state }}'}}\n", "", ""},
		{"run typo in a step", doc(onIssue, "  - {uses: forge.comment, with: {body: '{{ run.uri }}'}}\n"), "steps[0].with.body", "Did you mean url?"},
		{"run in the workflow's if", doc(onIssue, "  - {"+say) + "if: {field: run.id, exists: true}\n", "if.field", "only available in steps"},
	}
	cat := blocks.MustCatalog()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, err := workflow.DecodeYAML([]byte(c.doc))
			if err != nil {
				t.Fatal(err)
			}
			ps := workflow.Validate(d, cat)
			if c.path == "" {
				if len(ps) > 0 {
					t.Fatalf("refused: %v", ps)
				}
				return
			}
			if len(ps) != 1 || ps[0].Path != c.path || !strings.Contains(ps[0].Message, c.msg) {
				t.Fatalf("problems %v, want one at %s with %q", ps, c.path, c.msg)
			}
		})
	}
}

func TestWarnings(t *testing.T) {
	const open = "{field: item.state, is: open}"
	pause := "  - {id: p, delay: 1h}\n"
	cases := []struct {
		name, doc string
		want      []string // the start of each warning
	}{
		{"command once per item", doc("[{command: lbl}, {event: issue.opened}]", "  - {"+say), []string{"triggers[0].repository.events[0]: the command lbl runs only once per issue"}},
		{"command per event", doc("[{command: lbl, once_per: event}]", "  - {"+say), nil},
		{"command of a workflow per event", "once_per: event\n" + doc("[{command: lbl}]", "  - {"+say), nil},
		{"command per head", doc("[{command: lbl, on: pull, once_per: head}]", "  - {"+say), nil},
		{"state after a delay", doc(onIssue, pause+"  - {if: {all: ["+open+", {field: item.title, exists: true}]}, "+say), []string{"steps[1].if.all[0].field: item.state is as it was"}},
		{"state before a delay", doc(onIssue, "  - {if: "+open+", "+say+pause), nil},
		{"state in finally", doc(onIssue, pause) + "finally:\n  - {if: " + open + ", " + say, []string{"finally[0].if.field"}},
		{"case after a wait", doc(onIssue, "  - {id: w, wait: {for: {c: [{event: issue.closed}]}, timeout: 1d}}\n  - {id: b, branch: {cases: [{name: a, if: {not: {field: item.labels, contains: x}}, steps: [{"+strings.TrimSpace(say)+"]}]}}\n"),
			[]string{"steps[1].branch.cases[0].if.not.field: item.labels"}},
		{"pause in the other arm", doc(onIssue, "  - {id: b, branch: {cases: [{name: a, if: {field: item.title, exists: true}, steps: [{id: p, delay: 1h}]}], else: [{if: "+open+", "+strings.TrimSpace(say)+"]}}\n"), nil},
		{"until with a pause inside", doc(onIssue, "  - {id: r, repeat: {max: 2, until: "+open+", steps: [{id: p, delay: 1h}]}}\n"), []string{"steps[0].repeat.until.field"}},
	}
	cat := blocks.MustCatalog()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, err := workflow.DecodeYAML([]byte(c.doc))
			if err != nil {
				t.Fatal(err)
			}
			if ps := workflow.Validate(d, cat); len(ps) > 0 {
				t.Fatal(ps)
			}
			got := workflow.Warnings(d, cat)
			if len(got) != len(c.want) {
				t.Fatalf("warnings %q, want %q", got, c.want)
			}
			for i, w := range c.want {
				if !strings.HasPrefix(got[i], w) {
					t.Errorf("warning %q, want %q", got[i], w)
				}
			}
		})
	}
	for _, tpl := range workflow.Templates() {
		d, err := tpl.Definition()
		if err != nil {
			t.Fatal(err)
		}
		x, err := workflow.Expand(d, cat)
		if err != nil {
			t.Fatal(err)
		}
		if ws := workflow.Warnings(x, cat); len(ws) > 0 {
			t.Errorf("template %s: %q", tpl.ID, ws)
		}
	}
}
