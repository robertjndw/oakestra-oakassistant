package workflow_test

import (
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// act is an action step with id at indent.
func act(indent, id string) string {
	return indent + "- id: " + id + "\n" + indent + "  uses: forge.add_labels\n" + indent + "  with: {labels: [x]}\n"
}

func waitStep(indent, id string) string {
	return indent + "- id: " + id + "\n" + indent + "  wait:\n" + indent + "    for:\n" + indent + "      c: [{command: go}]\n" + indent + "    timeout: 1d\n"
}

func branchOf(cases ...string) string {
	return "  - id: br\n    branch:\n      cases:\n" + strings.Join(cases, "")
}

func bcase(name, steps string) string {
	return "        - name: " + name + "\n          if: {field: item.title, is: x}\n          steps:\n" + steps
}

func parallelOf(lanes ...string) string {
	return "  - id: p\n    parallel:\n      lanes:\n" + strings.Join(lanes, "")
}

func lane(name, steps string) string {
	return "        - name: " + name + "\n          steps:\n" + steps
}

const in = "            "

func TestBranchAndParallelValidation(t *testing.T) {
	cat := blocks.MustCatalog()
	many := ""
	for i := range 11 {
		many += bcase("c"+string(rune('a'+i)), act(in, "s"+string(rune('a'+i))))
	}
	for _, tc := range []struct {
		name  string
		steps string
		want  string // a path the problems must name, "" for none
	}{
		{"branch ok", branchOf(bcase("one", act(in, "a")), bcase("two", act(in, "b"))), ""},
		{"empty arm", branchOf(bcase("one", in+"[]\n")), ""},
		{"else", branchOf(bcase("one", act(in, "a"))) + "      else:\n" + act("        ", "e"), ""},
		{"wait in arm", branchOf(bcase("one", waitStep(in, "w"))), ""},
		{"no cases", "  - id: br\n    branch:\n      cases: []\n", "steps[0].branch.cases"},
		{"too many cases", branchOf(many), "steps[0].branch.cases"},
		{"duplicate case", branchOf(bcase("one", act(in, "a")), bcase("one", act(in, "b"))), "steps[0].branch.cases[1].name"},
		{"reserved else", branchOf(bcase("else", act(in, "a"))), "steps[0].branch.cases[0].name"},
		{"bad name", branchOf(bcase("Bad Name", act(in, "a"))), "steps[0].branch.cases[0].name"},
		{"no if", "  - id: br\n    branch:\n      cases:\n        - name: one\n          steps: []\n", "steps[0].branch.cases[0].if"},
		{"sibling arm", branchOf(bcase("one", act(in, "a")),
			bcase("two", in+"- id: c\n"+in+"  uses: forge.add_labels\n"+in+"  with: {labels: \"{{ steps.a.added }}\"}\n")), "steps[0].branch.cases[1].steps[0]"},
		{"parallel ok", parallelOf(lane("a", act(in, "x")), lane("b", act(in, "y"))), ""},
		{"one lane", parallelOf(lane("a", act(in, "x"))), "steps[0].parallel.lanes"},
		{"duplicate lane", parallelOf(lane("a", act(in, "x")), lane("a", act(in, "y"))), "steps[0].parallel.lanes[1].name"},
		{"wait in lane", parallelOf(lane("a", waitStep(in, "w")), lane("b", act(in, "y"))), "steps[0].parallel.lanes[0].steps[0]"},
		{"nested parallel", parallelOf(lane("a", "            - id: q\n              parallel:\n                lanes:\n"+
			"                  - name: x\n                    steps:\n"+act("                      ", "x1")+
			"                  - name: y\n                    steps:\n"+act("                      ", "y1")),
			lane("b", act(in, "y"))), "steps[0].parallel.lanes[0].steps[0]"},
		{"lane reads lane", parallelOf(lane("a", act(in, "x")),
			lane("b", in+"- id: c\n"+in+"  uses: forge.add_labels\n"+in+"  with: {labels: \"{{ steps.x.added }}\"}\n")), "steps[0].parallel.lanes[1].steps[0]"},
		{"same marker in lanes", parallelOf(
			lane("a", in+"- id: c1\n"+in+"  uses: forge.comment\n"+in+"  with: {body: one, marker: same}\n"),
			lane("b", in+"- id: c2\n"+in+"  uses: forge.comment\n"+in+"  with: {body: two, marker: same}\n")), "steps[0].parallel.lanes[1].steps[0]"},
		{"after reads lanes", parallelOf(lane("a", act(in, "x")), lane("b", act(in, "y"))) +
			"  - id: c\n    uses: forge.add_labels\n    with: {labels: \"{{ steps.x.added }}\"}\n  - id: d\n    uses: forge.add_labels\n    with: {labels: \"{{ steps.y.added }}\"}\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := workflow.DecodeYAML([]byte(doc(onIssue, tc.steps)))
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			ps := workflow.Validate(d, cat)
			if tc.want == "" {
				if len(ps) > 0 {
					t.Fatalf("problems: %v", ps)
				}
				workflow.AssertRoundTrip(t, d)
				return
			}
			for _, p := range ps {
				if strings.HasPrefix(p.Path, tc.want) {
					return
				}
			}
			t.Errorf("no problem at %s: %v", tc.want, ps)
		})
	}
}

func TestBranchPathsAndArms(t *testing.T) {
	d, err := workflow.DecodeYAML([]byte(doc(onIssue, branchOf(bcase("one", act(in, "a")))+"      else:\n"+act("        ", "e")+
		parallelOf(lane("l1", act(in, "x")), lane("l2", act(in, "y"))))))
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	d.Walk(func(_ *workflow.Step, p string) workflow.Visit { paths = append(paths, p); return workflow.Continue })
	want := []string{"steps[0]", "steps[0].branch.cases[0].steps[0]", "steps[0].branch.else[0]",
		"steps[1]", "steps[1].parallel.lanes[0].steps[0]", "steps[1].parallel.lanes[1].steps[0]"}
	if strings.Join(paths, ",") != strings.Join(want, ",") {
		t.Errorf("paths %v, want %v", paths, want)
	}
	if s := d.StepAt("steps[0].branch.else[0]"); s == nil || s.ID != "e" {
		t.Errorf("StepAt else = %+v", s)
	}
}

// The editor sends drafts through YAML, and a case without a condition must
// survive that so Validate can ask for it.
func TestCaseWithoutConditionRoundTrip(t *testing.T) {
	d := mustDecode(t, "name: T\ntriggers: [{id: a, event: webhook.received}]\nsteps:\n  - {id: br, branch: {cases: [{name: one, steps: []}]}}\n")
	y, err := d.EncodeYAML()
	if err != nil {
		t.Fatal(err)
	}
	if back := mustDecode(t, string(y)); back.Steps[0].Branch.Cases[0].If != nil {
		t.Errorf("a condition appeared:\n%s", y)
	}
}
