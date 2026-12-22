package workflow_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// goldenSources are the built-in templates and the examples in testdata,
// each of which must validate and match its golden canonical JSON.
func goldenSources(t *testing.T) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for _, tpl := range workflow.Templates() {
		out["template-"+tpl.ID] = tpl.YAML
	}
	files, err := filepath.Glob("testdata/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out[strings.TrimSuffix(filepath.Base(f), ".yaml")] = b
	}
	return out
}

func TestGolden(t *testing.T) {
	cat := blocks.MustCatalog()
	for name, src := range goldenSources(t) {
		t.Run(name, func(t *testing.T) {
			d, err := workflow.DecodeYAML(src)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if ps := workflow.Validate(d, cat); len(ps) > 0 {
				t.Fatalf("validate: %v", ps)
			}
			got, err := d.Encode()
			if err != nil {
				t.Fatal(err)
			}
			// The golden file is indented so its diffs can be reviewed;
			// compacting it gives the canonical bytes back.
			golden := filepath.Join("testdata", name+".json")
			if *update {
				var b bytes.Buffer
				if err := json.Indent(&b, got, "", "  "); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(golden, append(b.Bytes(), '\n'), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			raw, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("%v (run go test -run Golden -update)", err)
			}
			var want bytes.Buffer
			if err := json.Compact(&want, raw); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want.Bytes()) {
				t.Errorf("canonical JSON differs from %s (run go test -run Golden -update and review the diff)\ngot:  %s", golden, got)
			}
			workflow.AssertRoundTrip(t, d)
		})
	}
}

func TestBuiltInTemplates(t *testing.T) {
	want := []string{"alert-to-issue", "alert-to-issue-approved", "docs-after-merge", "enrichment", "fix-now", "fix-with-approval", "issue-assistant", "issue-digest", "needs-info-reminder", "note-to-issue", "plan-fix", "pull-labeler", "pull-summary", "question-to-chat", "review", "scheduled-check", "scheduled-report", "stale-pulls", "task-to-pull", "triage", "webhook-to-chat", "weekly-docs"}
	var got []string
	for _, tpl := range workflow.Templates() {
		got = append(got, tpl.ID)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("templates = %v, want %v", got, want)
	}
	if _, ok := workflow.LookupTemplate("triage"); !ok {
		t.Fatal("LookupTemplate(triage) found nothing")
	}
	if _, ok := workflow.LookupTemplate("nope"); ok {
		t.Fatal("LookupTemplate(nope) found something")
	}
}

func TestEveryTemplateHasACategory(t *testing.T) {
	cats := workflow.TemplateCategories()
	for _, tpl := range workflow.Templates() {
		if !slices.Contains(cats, tpl.Category) {
			t.Errorf("template %s has category %q, want one of %v", tpl.ID, tpl.Category, cats)
		}
	}
}

// variants are templates with settings set: the request_changes of the
// review.
var variants = map[string]struct {
	template string
	settings map[string]any
}{
	"review":                 {"review", nil},
	"review-request-changes": {"review", map[string]any{"request_changes": true}},
	"triage":                 {"triage", nil},
	"enrichment":             {"enrichment", nil},
	"plan-fix":               {"plan-fix", nil},
	"fix-with-approval":      {"fix-with-approval", nil},
	"fix-now":                {"fix-now", nil},
}

// variant is the named variant as it runs: its template with the settings
// set, expanded.
func variant(t *testing.T, name string) *workflow.Definition {
	t.Helper()
	v, ok := variants[name]
	if !ok {
		t.Fatalf("no variant %s", name)
	}
	tpl, _ := workflow.LookupTemplate(v.template)
	d, err := tpl.Definition()
	if err != nil {
		t.Fatal(err)
	}
	for k, val := range v.settings {
		if err := d.SetSetting(k, val); err != nil {
			t.Fatal(err)
		}
	}
	x, err := workflow.Expand(d, blocks.MustCatalog())
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return x
}

// walkLive calls fn for every step of an expanded definition that can run:
// not main steps after an end that always ends the run.
func walkLive(d *workflow.Definition, fn func(s *workflow.Step, path string)) {
	var visit func(list []workflow.Step, base string)
	visit = func(list []workflow.Step, base string) {
		for i := range list {
			s := &list[i]
			p := fmt.Sprintf("%s[%d]", base, i)
			fn(s, p)
			if s.Repeat != nil {
				visit(s.Repeat.Steps, p+".repeat.steps")
			}
			if s.End != nil && s.If == nil {
				return
			}
		}
	}
	visit(d.Steps, "steps")
	visit(d.Finally, "finally")
}

// TestFixTemplatesHoldWhatTheyRun pins that each fix template holds only
// what can run in it: the plan alone never builds, both building templates
// build, and only the one with approval waits for an approval.
func TestFixTemplatesHoldWhatTheyRun(t *testing.T) {
	building := []string{"fix.implement", "forge.open_pull", "fix.answer_feedback", "fix.push_and_reply", "fix.hand_over"}
	for _, c := range []struct {
		id       string
		builds   bool
		approval bool
		next     string
	}{{"plan-fix", false, false, ""}, {"fix-with-approval", true, true, "ask_approval"}, {"fix-now", true, false, "build"}} {
		uses, approval := map[string]bool{}, false
		var next any
		d := variant(t, c.id)
		d.Walk(func(s *workflow.Step, _ string) workflow.Visit {
			uses[s.Uses] = true
			if s.Uses == "fix.post_plan" {
				next = s.With["next"]
			}
			if s.Wait != nil && s.Wait.For["approved"] != nil {
				approval = true
			}
			return workflow.Continue
		})
		for _, u := range building {
			if uses[u] != c.builds {
				t.Errorf("%s: uses %s = %v, want %v", c.id, u, uses[u], c.builds)
			}
		}
		if approval != c.approval {
			t.Errorf("%s: waits for an approval = %v, want %v", c.id, approval, c.approval)
		}
		if (next == nil && c.next != "") || (next != nil && next != c.next) {
			t.Errorf("%s: the plan comment's next is %v, want %q", c.id, next, c.next)
		}
	}
}

// TestReviewRequestChanges pins the one setting of the review template.
func TestReviewRequestChanges(t *testing.T) {
	d := variant(t, "review")
	if d.Steps[1].With["request_changes"] != false || d.Steps[0].With["request_changes"] != false {
		t.Error("suggest mode reviews must not request changes")
	}
	if d = variant(t, "review-request-changes"); d.Steps[1].With["request_changes"] != true {
		t.Error("apply mode reviews may request changes")
	}
}

// withExample is a template with the example its YAML comment shows put in
// place, the way an author would add it in the designer: the indented lines
// of the comment ("#   - id: ...") go in after the line that starts with
// after, indented by indent. The examples are what the templates offer
// instead of switches, so they must stay valid.
func withExample(t *testing.T, id, after, indent string) *workflow.Definition {
	t.Helper()
	tpl, ok := workflow.LookupTemplate(id)
	if !ok {
		t.Fatalf("no template %s", id)
	}
	var example, out []string
	for line := range strings.Lines(string(tpl.YAML)) {
		if rest, ok := strings.CutPrefix(line, "#   "); ok {
			example = append(example, indent+rest)
		}
	}
	if len(example) == 0 {
		t.Fatalf("template %s has no example in its comment", id)
	}
	placed := false
	for line := range strings.Lines(string(tpl.YAML)) {
		out = append(out, line)
		if !placed && strings.HasPrefix(line, after) {
			out = append(out, example...)
			placed = true
		}
	}
	if !placed {
		t.Fatalf("template %s has no line %q", id, after)
	}
	d, err := workflow.DecodeYAML([]byte(strings.Join(out, "")))
	if err != nil {
		t.Fatalf("%s with its example: %v", id, err)
	}
	if ps := workflow.Validate(d, blocks.MustCatalog()); len(ps) > 0 {
		t.Fatalf("%s with its example: %v", id, ps)
	}
	return d
}

// TestTemplatesOnlyComment: as shipped, the triage and enrichment templates
// write nothing but their comment, and the examples in their YAML comments
// add the writing steps. The
// review template's example adds the automatic events.
func TestTemplatesOnlyComment(t *testing.T) {
	writing := []string{"forge.add_labels", "forge.assign", "forge.set_issue_type"}
	for _, c := range []struct {
		id, after, indent string
		adds              []string
	}{
		{"triage", "    uses: triage.run", "  ", []string{"forge.set_issue_type", "forge.add_labels", "forge.assign"}},
		{"enrichment", "      marker: enrich", "  ", []string{"forge.add_labels"}},
	} {
		d := variant(t, c.id)
		if len(d.Settings) > 0 {
			t.Errorf("%s has settings: %v", c.id, d.Settings)
		}
		walkLive(d, func(s *workflow.Step, p string) {
			if slices.Contains(writing, s.Uses) {
				t.Errorf("%s %s uses %s as shipped", c.id, p, s.Uses)
			}
		})
		ex := withExample(t, c.id, c.after, c.indent)
		var got []string
		for _, s := range ex.Steps {
			if slices.Contains(writing, s.Uses) {
				got = append(got, s.Uses)
			}
		}
		if !slices.Equal(got, c.adds) {
			t.Errorf("%s with its example writes with %v, want %v", c.id, got, c.adds)
		}
	}
	// The triage's writing steps come before its comment, which reads what
	// they did from the issue.
	ex := withExample(t, "triage", "    uses: triage.run", "  ")
	if ids := []string{ex.Steps[0].ID, ex.Steps[len(ex.Steps)-2].ID}; ids[0] != "triage" || ids[1] != "comment" {
		t.Errorf("triage with its example: steps %v", ids)
	}

	rv := withExample(t, "review", "      - event: pull.review_requested", "      ")
	var events []string
	for _, m := range rv.Triggers[0].Repository.Events {
		events = append(events, m.Event)
	}
	if want := []string{"pull.review_requested", "pull.opened", "pull.reopened", "pull.ready_for_review", "pull.head_changed", ""}; !slices.Equal(events, want) {
		t.Errorf("review with its example listens to %v, want %v", events, want)
	}
}

// TestReviewDraftCondition: the review template reviews a draft only when
// somebody asked, which matters once the automatic events are added.
func TestReviewDraftCondition(t *testing.T) {
	d := variant(t, "review")
	for _, c := range []struct {
		event string
		draft bool
		want  bool
	}{
		{"pull.opened", true, false}, {"pull.opened", false, true}, {"pull.head_changed", true, false},
		{"pull.review_requested", true, true}, {"comment.created", true, true}, {"manual", true, true},
	} {
		data := map[string]any{"event": map[string]any{"name": c.event},
			"item": map[string]any{"state": "open", "by_assistant": false, "draft": c.draft}}
		got, err := workflow.Evaluate(d.If, data, nil)
		if err != nil || got != c.want {
			t.Errorf("%s on a pull request draft=%v starts %v, want %v (%v)", c.event, c.draft, got, c.want, err)
		}
	}
}

// TestFixIssueTemplates pins the parts of fix issue that are easy to get
// wrong: early only on the fix commands, never on an approval, and the
// steps after the pull request opened never ending the run on a failure.
func TestFixIssueTemplates(t *testing.T) {
	for _, id := range []string{"plan-fix", "fix-with-approval", "fix-now"} {
		d := variant(t, id)
		early := 0
		walkLive(d, func(s *workflow.Step, p string) {
			if s.Wait != nil {
				for name, ms := range s.Wait.For {
					for _, m := range ms {
						if m.Early && m.Command != "fix" {
							t.Errorf("%s %s.%s: early on %q", id, p, name, m.Command)
						}
						if m.Early {
							early++
						}
						if !m.Early && m.Command == "fix" {
							t.Errorf("%s %s.%s: the fix command must be early", id, p, name)
						}
					}
				}
			}
			switch s.ID {
			case "opened", "push", "hand_over", "revise", "approved", "ended":
				if s.OnFailure != workflow.OnFailureContinue {
					t.Errorf("%s: step %s must continue on failure", id, s.ID)
				}
			case "plan", "post", "code", "pr":
				if s.OnFailure != "" {
					t.Errorf("%s: step %s must fail the run", id, s.ID)
				}
			}
		})
		want := 2
		if id != "fix-with-approval" {
			want = 1
		}
		if early != want {
			t.Errorf("%s: %d early matchers, want %d", id, early, want)
		}
		// An assignment on an issue the assistant opened starts nothing;
		// the command still does.
		for _, c := range []struct {
			event string
			byBot bool
			want  bool
		}{{"issue.assigned_to_assistant", true, false}, {"comment.created", true, true}, {"issue.assigned_to_assistant", false, true}} {
			data := map[string]any{"event": map[string]any{"name": c.event},
				"item": map[string]any{"state": "open", "by_assistant": c.byBot}}
			got, err := workflow.Evaluate(d.If, data, nil)
			if err != nil || got != c.want {
				t.Errorf("%s: %s on an issue by_assistant=%v starts %v, want %v (%v)", id, c.event, c.byBot, got, c.want, err)
			}
		}
	}
}

func TestIssueAssistantSkipsItsOwnIssues(t *testing.T) {
	tpl, _ := workflow.LookupTemplate("issue-assistant")
	d, err := tpl.Definition()
	if err != nil {
		t.Fatal(err)
	}
	for _, byBot := range []bool{true, false} {
		data := map[string]any{"event": map[string]any{"name": "issue.opened"},
			"item": map[string]any{"state": "open", "by_assistant": byBot}}
		got, err := workflow.Evaluate(d.If, data, nil)
		if err != nil || got == byBot {
			t.Errorf("by_assistant=%v starts %v (%v)", byBot, got, err)
		}
	}
}
