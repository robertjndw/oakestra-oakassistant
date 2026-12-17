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

func TestTemplatesCoverEveryFeature(t *testing.T) {
	want := []string{"alert-to-issue", "enrichment", "fix-issue", "issue-assistant", "question-to-chat", "review", "scheduled-report", "triage", "weekly-docs"}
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

// variants are the templates as the fixed features' modes ran them: the
// template with the switch that gives it its rights set.
var variants = map[string]struct {
	template string
	settings map[string]any
}{
	"review":                {"review", nil},
	"review-apply":          {"review", map[string]any{"request_changes": true}},
	"triage":                {"triage", nil},
	"triage-apply":          {"triage", map[string]any{"apply_changes": true}},
	"enrichment":            {"enrichment", nil},
	"enrichment-apply":      {"enrichment", map[string]any{"apply_changes": true}},
	"fix-issue":             {"fix-issue", nil},
	"fix-issue-apply":       {"fix-issue", map[string]any{"after_plan": workflow.AfterPlanAsk}},
	"fix-issue-no-approval": {"fix-issue", map[string]any{"after_plan": workflow.AfterPlanBuild}},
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
// not those the settings switched off, nor main steps after an end that
// always ends the run.
func walkLive(d *workflow.Definition, fn func(s *workflow.Step, path string)) {
	var visit func(list []workflow.Step, base string)
	visit = func(list []workflow.Step, base string) {
		for i := range list {
			s := &list[i]
			if s.SwitchedOff() {
				continue
			}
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

// TestSuggestAndApplyDiffer pins what a mode used to switch: with the
// switch on, each template runs the writing steps it does not run with the
// switch off.
func TestSuggestAndApplyDiffer(t *testing.T) {
	uses := func(name string) map[string]bool {
		out := map[string]bool{}
		walkLive(variant(t, name), func(s *workflow.Step, _ string) { out[s.Uses] = true })
		return out
	}
	for _, c := range []struct {
		suggest, apply string
		only           []string
	}{
		{"triage", "triage-apply", []string{"forge.add_labels", "forge.assign", "forge.set_issue_type"}},
		{"enrichment", "enrichment-apply", []string{"forge.add_labels"}},
		{"fix-issue", "fix-issue-apply", []string{"fix.implement", "forge.open_pull", "fix.feedback", "fix.push_and_reply", "fix.hand_over"}},
		{"fix-issue", "fix-issue-no-approval", []string{"fix.implement", "forge.open_pull", "fix.feedback", "fix.push_and_reply", "fix.hand_over"}},
	} {
		s, a := uses(c.suggest), uses(c.apply)
		for _, u := range c.only {
			if s[u] || !a[u] {
				t.Errorf("%s should use %s only in %s", c.suggest, u, c.apply)
			}
		}
	}
	d := variant(t, "review")
	if d.Steps[1].With["request_changes"] != false || d.Steps[0].With["request_changes"] != false {
		t.Error("suggest mode reviews must not request changes")
	}
	if d = variant(t, "review-apply"); d.Steps[1].With["request_changes"] != true {
		t.Error("apply mode reviews may request changes")
	}
}

// TestFixIssueTemplates pins the parts of fix issue that are easy to get
// wrong: early only on the fix commands, never on an approval, and the
// steps after the pull request opened never ending the run on a failure.
func TestFixIssueTemplates(t *testing.T) {
	for _, id := range []string{"fix-issue", "fix-issue-apply", "fix-issue-no-approval"} {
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
			case "opened", "push", "hand_over", "revise", "approved", "merged", "closed":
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
		if id != "fix-issue-apply" {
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
