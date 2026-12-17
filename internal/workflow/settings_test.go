package workflow_test

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// expandYAML decodes src and expands it, failing the test on any problem.
func expandYAML(t *testing.T, src string) *workflow.Definition {
	t.Helper()
	d, err := workflow.DecodeYAML([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if ps := workflow.Validate(d, blocks.MustCatalog()); len(ps) > 0 {
		t.Fatalf("validate: %v", ps)
	}
	x, err := workflow.Expand(d, blocks.MustCatalog())
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// problemsOf decodes src and returns what Validate reports.
func settingProblems(t *testing.T, src string) workflow.Problems {
	t.Helper()
	d, err := workflow.DecodeYAML([]byte(src))
	if err != nil {
		ps, ok := errors.AsType[workflow.Problems](err)
		if !ok {
			t.Fatal(err)
		}
		return ps
	}
	return workflow.Validate(d, blocks.MustCatalog())
}

// wantProblem fails unless ps has a problem at path whose message holds text.
func wantProblem(t *testing.T, ps workflow.Problems, path, text string) {
	t.Helper()
	for _, p := range ps {
		if p.Path == path && strings.Contains(p.Message, text) {
			return
		}
	}
	t.Errorf("no problem at %s with %q in %v", path, text, ps)
}

const settingsFlow = `
name: S
settings:
  flag: true
  count: 3
  word: hello
  words: [a, b]
  long:
    value: "two\nlines"
    type: longtext
  pick:
    value: minor
    type: choice
    options: [{value: minor, label: Minor}, {value: major, label: Major}]
  label:
    value: bug
    type: label
  labels:
    value: [x, y]
    type: labels
  people:
    value: [alice]
    type: logins
  rules:
    value: {bug: broken}
    type: map
  days:
    value: 3
    type: integer
    min: 1
    max: 9
triggers:
  - repository:
      repositories: [fake:o/r]
      events:
        - {command: go, on: issue, from: ["{{ settings.people }}", bob]}
        - {event: issue.opened, if: {field: settings.flag, is: false}}
steps:
  - id: wait
    wait:
      for:
        ok: [{command: ok}]
      timeout: "{{ settings.days }}d"
      on_timeout: continue
  - uses: forge.add_labels
    with:
      labels: [first, "{{ settings.labels }}", "{{ settings.label }}"]
  - uses: forge.comment
    if: {field: item.title, is: "{{ settings.word }}"}
    with:
      body: "Say {{ settings.word }} {{ settings.count }} times, {{ settings.flag }}."
  - uses: forge.comment
    if: {field: settings.pick, is: major}
    with:
      body: "{{ settings.long }}"
  - uses: triage
    with:
      max_labels: "{{ settings.count }}"
      label_instructions: "{{ settings.rules }}"
      label_allowlist: "{{ settings.words }}"
`

// Every type of setting reaches the expanded definition as its value: an
// exact reference as the typed value, one inside text as text, a list
// spliced into a list, in from, in a timeout and in a condition's value.
func TestExpandEveryType(t *testing.T) {
	x := expandYAML(t, settingsFlow)
	if evs := x.Triggers[0].Repository.Events; len(evs) != 1 {
		t.Errorf("the switched-off event is still there: %+v", evs)
	} else if !reflect.DeepEqual(evs[0].From, []string{"alice", "bob"}) {
		t.Errorf("from = %v", evs[0].From)
	}
	if x.Steps[0].Wait.Timeout.String() != "3d" {
		t.Errorf("timeout = %q", x.Steps[0].Wait.Timeout)
	}
	if got := x.Steps[1].With["labels"]; !reflect.DeepEqual(got, []any{"first", "x", "y", "bug"}) {
		t.Errorf("labels = %#v", got)
	}
	if got := x.Steps[2].With["body"]; got != "Say hello 3 times, true." {
		t.Errorf("body = %#v", got)
	}
	if c := x.Steps[2].If; c.Is == nil || c.Is.V != "hello" {
		t.Errorf("condition = %+v", c)
	}
	if !x.Steps[3].SwitchedOff() {
		t.Error("a step whose settings condition is false must be switched off")
	}
	if got := x.Steps[3].With["body"]; got != "two\nlines" {
		t.Errorf("longtext = %#v", got)
	}
	tr := x.Steps[4].With
	if tr["max_labels"] != int64(3) || !reflect.DeepEqual(tr["label_instructions"], map[string]any{"bug": "broken"}) ||
		!reflect.DeepEqual(tr["label_allowlist"], []any{"a", "b"}) {
		t.Errorf("triage inputs = %#v", tr)
	}
	// The expanded definition is one a run can use as it is: nothing in it
	// still names a setting.
	b, err := x.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "settings.") {
		t.Errorf("expanded definition still names settings: %s", b)
	}
}

// The authored definition keeps its settings and references through JSON
// and YAML, byte for byte, with the settings in their written order and
// each in the short form when it can be.
func TestSettingsRoundTrip(t *testing.T) {
	d, err := workflow.DecodeYAML([]byte(settingsFlow))
	if err != nil {
		t.Fatal(err)
	}
	workflow.AssertRoundTrip(t, d)
	var names []string
	for _, s := range d.Settings {
		names = append(names, s.Name)
	}
	want := []string{"flag", "count", "word", "words", "long", "pick", "label", "labels", "people", "rules", "days"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("order = %v", names)
	}
	b, _ := d.Encode()
	for _, short := range []string{`"flag":true`, `"count":3`, `"word":"hello"`, `"words":["a","b"]`, `"long":"two\nlines"`} {
		if !strings.Contains(string(b), short) {
			t.Errorf("%s is not in short form: %s", short, b)
		}
	}
	if !strings.Contains(string(b), `"timeout":"{{ settings.days }}d"`) {
		t.Errorf("the timeout's reference is lost: %s", b)
	}
}

// Expanding never reads a setting's value as a template, and a value with
// {{ is refused wherever it would become one; an input that takes its text
// as written gets it unchanged.
func TestNoDoubleExpansion(t *testing.T) {
	ps := settingProblems(t, `
name: S
settings:
  a: "{{ settings.b }}"
  b: x
triggers: [{repository: {repositories: [fake:o/r], events: [{command: go, on: issue}]}}]
steps:
  - uses: forge.comment
    with: {body: "{{ settings.a }}"}
  - uses: forge.comment
    with: {body: "{{ settings.b }}"}
`)
	wantProblem(t, ps, "settings.a.value", "would read as a template")

	x := expandYAML(t, `
name: S
settings:
  layout:
    value: "{{severity}}: {{title}}\n\n{{body}}\n\n{{suggestion}}"
    type: longtext
triggers: [{repository: {repositories: [fake:o/r], events: [{command: review, on: pull}]}}]
steps:
  - id: review
    uses: review
  - uses: review.post
    with:
      review: "{{ steps.review.result }}"
      comment_template: "{{ settings.layout }}"
`)
	if got := x.Steps[1].With["comment_template"]; got != "{{severity}}: {{title}}\n\n{{body}}\n\n{{suggestion}}" {
		t.Errorf("comment_template = %#v", got)
	}
	again, err := workflow.Expand(x, blocks.MustCatalog())
	if err != nil || !reflect.DeepEqual(again.Steps, x.Steps) {
		t.Errorf("expanding twice changed the definition: %v", err)
	}
}

// A hostile value in any text setting of the built-in templates is refused
// where it would become a template, never run: only review's two layout
// settings take {{ and pass it on unchanged.
func TestHostileTextSettings(t *testing.T) {
	const hostile = "{{ steps.review.result }} {{ item.body }}"
	for _, tp := range workflow.Templates() {
		d, err := tp.Definition()
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range d.Settings {
			var v any
			switch s.Type {
			case workflow.SettingText, workflow.SettingLongText:
				v = hostile
			case workflow.SettingLabel:
				v = "{{ item.body }}"
			case workflow.SettingList, workflow.SettingLabels:
				v = []string{"{{ item.body }}"}
			case workflow.SettingMap:
				v = map[string]any{"bug": hostile}
			default:
				continue
			}
			t.Run(tp.ID+"/"+s.Name, func(t *testing.T) {
				d, _ := tp.Definition()
				if err := d.SetSetting(s.Name, v); err != nil {
					t.Fatal(err)
				}
				ps := workflow.Validate(d, blocks.MustCatalog())
				if s.Name == "comment_template" || s.Name == "summary_template" {
					x, err := workflow.Expand(d, blocks.MustCatalog())
					if err != nil {
						t.Fatal(err)
					}
					if got := x.StepByID("post").With[s.Name]; got != hostile {
						t.Errorf("%s = %#v, want it as written", s.Name, got)
					}
					return
				}
				if s.Name == "instructions" || s.Name == "label_instructions" {
					// Guidance is plain text: it is taken as written, and
					// nothing of the run fills it.
					if len(ps) > 0 {
						t.Fatalf("refused: %v", ps)
					}
					x, err := workflow.Expand(d, blocks.MustCatalog())
					if err != nil {
						t.Fatal(err)
					}
					found := false
					var look func([]workflow.Step)
					look = func(list []workflow.Step) {
						for _, st := range list {
							if got, ok := st.With[s.Name]; ok {
								found = true
								typ, _ := blocks.MustCatalog().Step(st.Uses)
								out, _ := workflow.ResolveInputs(typ, map[string]any{s.Name: got}, map[string]any{"item": map[string]any{"body": "untrusted"}})
								if !reflect.DeepEqual(got, v) || (out != nil && !reflect.DeepEqual(out[s.Name], v)) {
									t.Errorf("%s of %s = %#v, resolved %#v, want it as written", s.Name, st.ID, got, out)
								}
							}
							if st.Repeat != nil {
								look(st.Repeat.Steps)
							}
						}
					}
					look(x.Steps)
					if !found {
						t.Error("no step takes the guidance")
					}
					return
				}
				for _, p := range ps {
					if strings.HasPrefix(p.Path, "settings."+s.Name+".value") {
						return
					}
				}
				t.Errorf("a value with {{ was not refused at the setting: %v", ps)
			})
		}
	}
}

// Literal rules hold whatever a setting puts there, and their problems
// point at the setting's value and say where it is used.
func TestLiteralRulesThroughSettings(t *testing.T) {
	for _, c := range []struct {
		name, settings, step, path, text string
	}{
		{"marker", "m: " + strings.Repeat("m", 65), `{uses: forge.comment, with: {body: x, marker: "{{ settings.m }}"}}`,
			"settings.m.value", "(The setting is used at steps[0].with.marker.)"},
		{"repository", "r: not-a-repo", `{uses: agent, with: {repository: "{{ settings.r }}", prompt: x, output: {s: string}}}`,
			"settings.r.value", "steps[0].with.repository"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ps := settingProblems(t, "name: S\nsettings:\n  "+c.settings+"\ntriggers: [{repository: {repositories: [fake:o/r], events: [{command: go, on: issue}]}}]\nsteps:\n  - "+c.step+"\n")
			wantProblem(t, ps, c.path, c.text)
		})
	}
	ps := settingProblems(t, `
name: S
settings:
  people:
    value: ["not a login"]
    type: list
triggers: [{repository: {repositories: [fake:o/r], events: [{command: go, on: issue, from: ["{{ settings.people }}"]}]}}]
steps:
  - {uses: forge.comment, with: {body: x}}
`)
	if len(ps) == 0 || !strings.HasPrefix(ps[0].Path, "settings.people.value") {
		t.Errorf("from through a setting: %v", ps)
	}
	// A setting that names a repository counts as that repository for the
	// flows the privacy check judges.
	d, err := workflow.DecodeYAML([]byte(`
name: S
settings:
  docs: fake:o/docs
triggers: [{repository: {repositories: [fake:o/app], events: [{command: go, on: issue}]}}]
steps:
  - {id: a, uses: agent, with: {repository: "{{ settings.docs }}", prompt: x, output: {s: string}}}
  - {uses: forge.comment, with: {body: "{{ steps.a.output.s }}"}}
`))
	if err != nil {
		t.Fatal(err)
	}
	x, err := workflow.Expand(d, blocks.MustCatalog())
	if err != nil {
		t.Fatal(err)
	}
	fs := workflow.Repositories(x, blocks.MustCatalog())
	if len(fs) != 1 || !slices.Contains(fs[0].Reads, "fake:o/docs") {
		t.Errorf("flows = %+v", fs)
	}
}

// What a setting may not be, and where each problem points.
func TestSettingsProblems(t *testing.T) {
	for _, c := range []struct {
		name, settings, use, path, text string
	}{
		{"unknown setting", "a: x", `"{{ settings.b }}"`, "steps[0].with.body", "No setting is named b."},
		{"bare settings", "a: x", `"{{ settings }}"`, "steps[0].with.body", "Name the setting"},
		{"looked into", "a: x", `"{{ settings.a.b }}"`, "steps[0].with.body", "cannot be looked into"},
		{"bad name", "Bad: x", `x`, "settings.Bad", "is not a setting name"},
		{"unknown key", "a: {value: x, colour: red}", `"{{ settings.a }}"`, "settings.a.colour", ""},
		{"no value", "a: {type: text}", `"{{ settings.a }}"`, "settings.a", "Give a its value"},
		{"bad type", "a: {value: x, type: colour}", `"{{ settings.a }}"`, "settings.a.type", ""},
		{"wrong value type", "a: {value: x, type: number}", `"{{ settings.a }}"`, "settings.a.value", "must be"},
		{"out of range", "a: {value: 20, type: integer, min: 1, max: 9}", `"{{ settings.a }}"`, "settings.a.value", "between 1 and 9"},
		{"not an option", "a: {value: c, type: choice, options: [{value: a, label: A}]}", `"{{ settings.a }}"`, "settings.a.value", "must be one of a"},
		{"too long", "a: {value: abcdef, type: text, max_length: 3}", `"{{ settings.a }}"`, "settings.a.value", "at most 3 characters"},
		{"multiline text", `a: {value: "x\ny", type: text}`, `"{{ settings.a }}"`, "settings.a.value", "one line"},
		{"map in text", "a: {value: {k: v}, type: map}", `"say {{ settings.a }}"`, "steps[0].with.body", "cannot be placed inside text"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ps := settingProblems(t, "name: S\nsettings:\n  "+c.settings+"\ntriggers: [{repository: {repositories: [fake:o/r], events: [{command: go, on: issue}]}}]\nsteps:\n  - {uses: forge.comment, with: {body: "+c.use+"}}\n")
			wantProblem(t, ps, c.path, c.text)
		})
	}
	// The unknown setting's problem names the ones there are.
	ps := settingProblems(t, "name: S\nsettings:\n  alpha: x\ntriggers: [{repository: {repositories: [fake:o/r], events: [{command: go, on: issue}]}}]\nsteps:\n  - {uses: forge.comment, with: {body: \"{{ settings.alpah }}\"}}\n")
	wantProblem(t, ps, "steps[0].with.body", "alpha")
	// A matcher's if may only look at settings.
	ps = settingProblems(t, "name: S\ntriggers: [{repository: {repositories: [fake:o/r], events: [{event: issue.opened, if: {field: item.title, is: x}}]}}]\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n")
	wantProblem(t, ps, "triggers[0].repository.events[0].if.field", "may only look at settings")
	// Switching off every trigger leaves a workflow nothing starts, which
	// Validate refuses as it refuses one written without triggers.
	ps = settingProblems(t, "name: S\nsettings:\n  on: false\ntriggers: [{repository: {repositories: [fake:o/r], events: [{event: issue.opened, if: {field: settings.on, is: true}}]}}]\nsteps:\n  - {uses: forge.comment, with: {body: x}}\n")
	if len(ps) == 0 {
		t.Error("a workflow whose every trigger is switched off was accepted")
	}
	if got := workflow.UnusedSettings(mustDecode(t, "name: S\nsettings:\n  a: x\n  b: y\ntriggers: [{repository: {repositories: [fake:o/r], events: [{command: go, on: issue}]}}]\nsteps:\n  - {uses: forge.comment, with: {body: \"{{ settings.a }}\"}}\n"), blocks.MustCatalog()); !reflect.DeepEqual(got, []string{"b"}) {
		t.Errorf("unused = %v", got)
	}
}

func mustDecode(t *testing.T, src string) *workflow.Definition {
	t.Helper()
	d, err := workflow.DecodeYAML([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// templatePlaceholders are the text settings of templates that must name
// something before the workflow is saved (a repository, an integration):
// empty, they are refused with a sentence that names the setting.
var templatePlaceholders = map[string][]string{
	"alert-to-issue":   {"repository", "chat"},
	"weekly-docs":      {"repository"},
	"question-to-chat": {"chat"},
	"scheduled-report": {"repository", "chat"},
}

func TestTemplatePlaceholdersAreRefusedEmpty(t *testing.T) {
	for id, names := range templatePlaceholders {
		for _, name := range names {
			tp, ok := workflow.LookupTemplate(id)
			if !ok {
				t.Fatalf("no template %s", id)
			}
			d, _ := tp.Definition()
			if err := d.SetSetting(name, ""); err != nil {
				t.Fatal(err)
			}
			ps := workflow.Validate(d, blocks.MustCatalog())
			if !slices.ContainsFunc(ps, func(p workflow.Problem) bool { return p.Path == "settings."+name+".value" }) {
				t.Errorf("%s with %s empty: %v", id, name, ps)
			}
		}
	}
}

// Every built-in template validates with every value of each of its
// switches (booleans both ways, each option of a choice), alone and
// together with every other switch at its non-default value.
func TestTemplatesEverySwitch(t *testing.T) {
	for _, tp := range workflow.Templates() {
		d, err := tp.Definition()
		if err != nil {
			t.Fatal(err)
		}
		var cases []map[string]any
		flipped := map[string]any{}
		for _, s := range d.Settings {
			switch s.Type {
			case workflow.SettingBoolean:
				cases = append(cases, map[string]any{s.Name: true}, map[string]any{s.Name: false})
				flipped[s.Name] = s.Value != true
			case workflow.SettingChoice:
				for _, o := range s.Options {
					cases = append(cases, map[string]any{s.Name: o.Value})
					if o.Value != s.Value {
						flipped[s.Name] = o.Value
					}
				}
			case workflow.SettingText, workflow.SettingLabel:
				if !slices.Contains(templatePlaceholders[tp.ID], s.Name) {
					cases = append(cases, map[string]any{s.Name: ""})
				}
			}
		}
		cases = append(cases, flipped)
		for _, vals := range cases {
			d, _ := tp.Definition()
			for k, v := range vals {
				if err := d.SetSetting(k, v); err != nil {
					t.Fatal(err)
				}
			}
			if ps := workflow.Validate(d, blocks.MustCatalog()); len(ps) > 0 {
				t.Errorf("%s %v: %v", tp.ID, vals, ps)
			}
			workflow.AssertRoundTrip(t, d)
		}
	}
}

// The enrichment workflow a triage starts is a setting; empty switches the
// step off, so nothing starts and nothing fails.
func TestTriageEnrichmentSetting(t *testing.T) {
	d := variant(t, "triage")
	if s := d.StepByID("enrich"); s.SwitchedOff() || s.With["workflow"] != "Bug enrichment" {
		t.Errorf("enrich = %+v", s)
	}
	tp, _ := workflow.LookupTemplate("triage")
	off, _ := tp.Definition()
	if err := off.SetSetting("enrichment_workflow", ""); err != nil {
		t.Fatal(err)
	}
	x, err := workflow.Expand(off, blocks.MustCatalog())
	if err != nil {
		t.Fatal(err)
	}
	if !x.StepByID("enrich").SwitchedOff() {
		t.Error("an empty enrichment_workflow must switch the step off")
	}
}
