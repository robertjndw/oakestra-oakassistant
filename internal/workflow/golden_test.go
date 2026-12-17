package workflow

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// goldenSources are the built-in templates and the examples in testdata,
// each of which must validate and match its golden canonical JSON.
func goldenSources(t *testing.T) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for _, tpl := range Templates() {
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
	cat := Builtin()
	for name, src := range goldenSources(t) {
		t.Run(name, func(t *testing.T) {
			d, err := DecodeYAML(src)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if ps := Validate(d, cat); len(ps) > 0 {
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
			assertRoundTrip(t, d)
		})
	}
}

// assertRoundTrip checks that d survives JSON and YAML both ways without
// a change, as data and as canonical bytes.
func assertRoundTrip(t *testing.T, d *Definition) {
	t.Helper()
	j, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	fromJSON, err := DecodeJSON(j)
	if err != nil {
		t.Fatalf("decode canonical JSON: %v\n%s", err, j)
	}
	if !reflect.DeepEqual(d, fromJSON) {
		t.Errorf("JSON round trip changed the definition\n%s", j)
	}
	y, err := d.EncodeYAML()
	if err != nil {
		t.Fatal(err)
	}
	fromYAML, err := DecodeYAML(y)
	if err != nil {
		t.Fatalf("decode exported YAML: %v\n%s", err, y)
	}
	j2, err := fromYAML.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(j, j2) || !reflect.DeepEqual(d, fromYAML) {
		t.Errorf("YAML round trip changed the definition\nYAML:\n%s\nbefore: %s\nafter:  %s", y, j, j2)
	}
}

func TestTemplatesCoverEveryFeature(t *testing.T) {
	want := []string{"enrichment", "fix-issue", "review", "triage"}
	var got []string
	for _, tpl := range Templates() {
		got = append(got, tpl.ID)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("templates = %v, want %v", got, want)
	}
	if _, ok := LookupTemplate("triage"); !ok {
		t.Fatal("LookupTemplate(triage) found nothing")
	}
	if _, ok := LookupTemplate("nope"); ok {
		t.Fatal("LookupTemplate(nope) found something")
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
	"fix-issue-apply":       {"fix-issue", map[string]any{"after_plan": AfterPlanAsk}},
	"fix-issue-no-approval": {"fix-issue", map[string]any{"after_plan": AfterPlanBuild}},
}

// variant is the named variant as it runs: its template with the settings
// set, expanded.
func variant(t *testing.T, name string) *Definition {
	t.Helper()
	v, ok := variants[name]
	if !ok {
		t.Fatalf("no variant %s", name)
	}
	tpl, _ := LookupTemplate(v.template)
	d, err := tpl.Definition()
	if err != nil {
		t.Fatal(err)
	}
	for k, val := range v.settings {
		if err := d.SetSetting(k, val); err != nil {
			t.Fatal(err)
		}
	}
	x, err := Expand(d, Builtin())
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return x
}

// walkLive calls fn for every step of an expanded definition that can run:
// not those the settings switched off, nor main steps after an end that
// always ends the run.
func walkLive(d *Definition, fn func(s *Step, path string)) {
	var visit func(list []Step, base string)
	visit = func(list []Step, base string) {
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
		walkLive(variant(t, name), func(s *Step, _ string) { out[s.Uses] = true })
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
		walkLive(d, func(s *Step, p string) {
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
				if s.OnFailure != OnFailureContinue {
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
			got, err := Evaluate(d.If, data, nil)
			if err != nil || got != c.want {
				t.Errorf("%s: %s on an issue by_assistant=%v starts %v, want %v (%v)", id, c.event, c.byBot, got, c.want, err)
			}
		}
	}
}
