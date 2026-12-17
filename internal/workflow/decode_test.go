package workflow

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

const minimalYAML = `
name: Minimal
triggers: [{repository: {repositories: [github:o/r], events: [{event: issue.opened}]}}]
steps:
  - uses: forge.comment
    with: {body: hello}
`

func TestDecodeFillsDefaults(t *testing.T) {
	d, err := DecodeYAML([]byte(minimalYAML))
	if err != nil {
		t.Fatal(err)
	}
	if d.OncePer != OncePerItem || d.IfRunning != IfRunningSkip {
		t.Errorf("defaults not filled: once_per %q, if_running %q", d.OncePer, d.IfRunning)
	}
	j, _ := d.Encode()
	want := `{"name":"Minimal","triggers":[{"repository":{"repositories":["github:o/r"],"events":[{"event":"issue.opened"}]}}],"once_per":"item","if_running":"skip","steps":[{"uses":"forge.comment","with":{"body":"hello"}}]}`
	if string(j) != want {
		t.Errorf("canonical JSON\n got %s\nwant %s", j, want)
	}
}

func TestDecodeCanonicalForms(t *testing.T) {
	for _, c := range []struct{ name, a, b string }{
		{"durations", `{"timeout":"48h"}`, `{"timeout":"2d"}`},
		{"whole floats", `{"n": 3.0}`, `{"n": 3}`},
		{"trigger once_per equal to the workflow's", `{"tonce":"item"}`, `{}`},
		{"explicit fail", `{"onf":"fail"}`, `{}`},
		{"default threshold", `{"thr":0.7}`, `{}`},
		{"empty with", `{"with":{}}`, `{"nowith":true}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			ja, jb := encodeVariant(t, c.a), encodeVariant(t, c.b)
			if ja != jb {
				t.Errorf("not canonical:\n%s\n%s", ja, jb)
			}
		})
	}
}

// encodeVariant builds a small definition whose parts come from a JSON
// object of knobs, decodes it and returns its canonical JSON.
func encodeVariant(t *testing.T, knobs string) string {
	t.Helper()
	tr, err := treeFromJSON([]byte(knobs))
	if err != nil {
		t.Fatal(err)
	}
	k, _ := tr.(map[string]any)
	trigger := map[string]any{"event": "issue.opened"}
	if v, ok := k["tonce"]; ok {
		trigger["once_per"] = v
	}
	step := map[string]any{"uses": "forge.comment", "with": map[string]any{"body": "x"}}
	if v, ok := k["onf"]; ok {
		step["on_failure"] = v
	}
	if v, ok := k["with"]; ok {
		step["with"] = v
	}
	if _, ok := k["nowith"]; ok {
		delete(step, "with")
	}
	if v, ok := k["n"]; ok {
		step["with"] = map[string]any{"max_changed_files": v}
	}
	wait := map[string]any{"id": "w", "wait": map[string]any{"for": map[string]any{"a": []any{map[string]any{"command": "go"}}}, "timeout": "1d"}}
	if v, ok := k["timeout"]; ok {
		wait["wait"] = map[string]any{"for": map[string]any{"a": []any{map[string]any{"command": "go"}}}, "timeout": v}
	}
	cond := map[string]any{"ask": "Is it?"}
	if v, ok := k["thr"]; ok {
		cond["threshold"] = v
	}
	def := map[string]any{"name": "n", "triggers": []any{map[string]any{"repository": map[string]any{"repositories": []any{}, "events": []any{trigger}}}}, "if": cond, "steps": []any{step, wait}}
	d, err := decodeTree(def)
	if err != nil {
		t.Fatal(err)
	}
	j, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return string(j)
}

func TestDecodeHostile(t *testing.T) {
	deep := strings.Repeat("[", 40) + strings.Repeat("]", 40)
	deepYAML := "name: " + strings.Repeat("[", 40) + strings.Repeat("]", 40)
	huge := `{"name":"` + strings.Repeat("a", MaxDocumentBytes) + `"}`
	bomb := `
a: &a ["x","x","x","x","x","x","x","x","x"]
b: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a]
c: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b]
name: [*c,*c,*c,*c,*c,*c,*c,*c,*c]
`
	for _, c := range []struct {
		name   string
		json   bool
		doc    string
		reason string
	}{
		{"json duplicate key", true, `{"name":"a","name":"b"}`, "appears twice"},
		{"json nested duplicate", true, `{"steps":[{"id":"a","id":"b"}]}`, "appears twice"},
		{"json too deep", true, deep, "deeper than"},
		{"json too large", true, huge, "larger than"},
		{"json trailing data", true, `{} {}`, "more after"},
		{"json not an object", true, `[]`, "mapping of keys"},
		{"json truncated", true, `{"name":`, "ends in the middle"},
		{"json invalid utf8", true, "{\"name\":\"\xff\"}", "UTF-8"},
		{"json huge number", true, `{"name":1e999}`, "number"},
		{"json big whole number", true, `{"name":9007199254740993}`, "2^53"},
		{"json unknown key", true, `{"name":"a","naem":"b"}`, `"naem" is not a key`},
		{"json wrong case key", true, `{"Name":"a"}`, `"Name" is not a key`},
		{"yaml alias bomb", false, bomb, "aliases"},
		{"yaml alias", false, "a: &x 1\nname: *x\n", "aliases"},
		{"yaml merge key", false, "base: &b {x: 1}\nname:\n  <<: {y: 1}\n", "Merge keys"},
		{"yaml duplicate key", false, "name: a\nname: b\n", "appears twice"},
		{"yaml custom tag", false, "name: !secret a\n", "tag"},
		{"yaml binary tag", false, "name: !!binary aGk=\n", "tag"},
		{"yaml two documents", false, "name: a\n---\nname: b\n", "more than one"},
		{"yaml empty", false, "", "empty"},
		{"yaml non-text key", false, "1: a\n", "Keys must be text"},
		{"yaml too deep", false, deepYAML, "deeper than"},
		{"yaml far too deep", false, "name: " + strings.Repeat("[", 100000), "not valid YAML"},
		{"too many values", true, "[" + strings.Repeat("1,", 30000) + "1]", "more than 20000 values"},
		{"yaml infinity", false, "name: .inf\n", "finite"},
		{"yaml invalid", false, "name: [a\n", "not valid YAML"},
		{"yaml unknown step key", false, "steps:\n  - usess: x\n", `"usess" is not a key`},
		{"yaml wrong shape", false, "steps: {a: 1}\n", "steps must be a list"},
		{"yaml bad duration", false, "steps:\n  - id: w\n    wait: {timeout: 2w}\n", "not a duration"},
		{"yaml fractional max", false, "steps:\n  - id: r\n    repeat: {max: 1.5}\n", "whole number"},
		{"yaml list in is", false, "if: {field: item.title, is: [a]}\n", "Compare with text"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var err error
			if c.json {
				_, err = DecodeJSON([]byte(c.doc))
			} else {
				_, err = DecodeYAML([]byte(c.doc))
			}
			if err == nil {
				t.Fatal("decoded without an error")
			}
			if _, ok := errors.AsType[Problems](err); !ok {
				t.Errorf("error is %T, want Problems", err)
			}
			if !strings.Contains(err.Error(), c.reason) {
				t.Errorf("error %q does not mention %q", err, c.reason)
			}
		})
	}
}

func TestDecodeReportsEveryProblem(t *testing.T) {
	_, err := DecodeYAML([]byte(`
name: 3
bogus: 1
triggers: [{event: 1, extra: x}]
steps:
  - id: [x]
    with: 3
`))
	ps, ok := errors.AsType[Problems](err)
	if !ok {
		t.Fatalf("error %v is not Problems", err)
	}
	var paths []string
	for _, p := range ps {
		paths = append(paths, p.Path)
	}
	want := []string{"bogus", "name", "triggers[0].extra", "triggers[0].event", "steps[0].id", "steps[0].with"}
	if !reflect.DeepEqual(paths, want) {
		t.Errorf("paths = %v, want %v", paths, want)
	}
}

func TestParseDuration(t *testing.T) {
	for _, c := range []struct {
		in   string
		want time.Duration
		ok   bool
	}{
		{"30m", 30 * time.Minute, true}, {"12h", 12 * time.Hour, true}, {"14d", 14 * 24 * time.Hour, true},
		{"0d", 0, false}, {"-1d", 0, false}, {"+1d", 0, false}, {"1w", 0, false}, {"d", 0, false}, {"1.5h", 0, false}, {"", 0, false},
		{"99999999999d", 0, false},
	} {
		got, err := ParseDuration(c.in)
		if (err == nil) != c.ok || (c.ok && time.Duration(got) != c.want) {
			t.Errorf("ParseDuration(%q) = %v, %v", c.in, got, err)
		}
	}
	for in, want := range map[string]string{"90m": "90m", "120m": "2h", "48h": "2d", "25h": "25h"} {
		d, _ := ParseDuration(in)
		if d.String() != want {
			t.Errorf("%s renders as %s, want %s", in, d, want)
		}
	}
}

// TestYAMLExportQuotesTrickyText makes sure text that YAML would read as
// another type, or as structure, survives an export.
func TestYAMLExportQuotesTrickyText(t *testing.T) {
	tricky := []string{"true", "null", "1", "1.5", "0x10", "~", "- a", "a: b", "#c", "{{ item.title }}", "  lead", "trail  ",
		"multi\nline\n", "multi\nline no end", "  indented\nblock\n", "tab\there", "quote ' and \"", "", "yes", "on", "été"}
	for _, s := range tricky {
		d := &Definition{Name: "n", Triggers: []Trigger{{Repository: &RepositoryTrigger{Repositories: []string{},
			Events: []Match{{Event: "issue.opened"}}}}}, OncePer: OncePerItem,
			IfRunning: IfRunningSkip, Steps: []Step{{Uses: "forge.comment", With: map[string]any{"body": s}}}}
		assertRoundTrip(t, d)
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

// Stored versions are immutable and were written before repository triggers
// existed, so the older form (top-level repositories, item matchers directly
// in triggers) is still read and lifted into one repository trigger.
func TestDecodeLiftsOlderForm(t *testing.T) {
	const steps = "steps:\n  - {uses: forge.comment, with: {body: x}}\n"
	for _, c := range []struct {
		name, src string
		want      string // canonical JSON of the triggers
	}{
		{"repositories and item triggers", "name: T\nrepositories: [github:o/r, github:o/s]\ntriggers: [{event: issue.opened}, {command: go, on: issue}]\n" + steps,
			`[{"repository":{"repositories":["github:o/r","github:o/s"],"events":[{"event":"issue.opened"},{"command":"go","on":"issue"}]}}]`},
		{"item trigger ids are dropped", "name: T\nrepositories: [github:o/r]\ntriggers: [{id: a, event: issue.opened}]\n" + steps,
			`[{"repository":{"repositories":["github:o/r"],"events":[{"event":"issue.opened"}]}}]`},
		{"no repositories, only item-less triggers", "name: T\nrepositories: []\ntriggers: [{id: h, event: webhook.received}]\n" +
			"steps:\n  - {uses: agent, with: {workspace: none, prompt: x}}\n",
			`[{"id":"h","event":"webhook.received"}]`},
		{"item-less triggers keep their order after the lift", "name: T\nrepositories: [github:o/r]\n" +
			"triggers: [{id: h, event: webhook.received}, {event: issue.opened}, {event: schedule.due, with: {cron: '0 6 * * *'}}]\n" + steps,
			`[{"repository":{"repositories":["github:o/r"],"events":[{"event":"issue.opened"}]}},{"id":"h","event":"webhook.received"},{"event":"schedule.due","with":{"cron":"0 6 * * *"}}]`},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, err := DecodeYAML([]byte(c.src))
			if err != nil {
				t.Fatal(err)
			}
			tj, err := json.Marshal(d.Triggers)
			if err != nil {
				t.Fatal(err)
			}
			if string(tj) != c.want {
				t.Errorf("triggers\n got %s\nwant %s", tj, c.want)
			}
			if c.name == "item-less triggers keep their order after the lift" && (d.Triggers[0].Repository == nil || d.Triggers[1].ID != "h") {
				t.Errorf("repository trigger is not first: %+v", d.Triggers)
			}
			// Writing a lifted definition uses only the new form, and reading
			// that back gives the same definition.
			j, err := d.Encode()
			if err != nil {
				t.Fatal(err)
			}
			var top map[string]json.RawMessage
			if err := json.Unmarshal(j, &top); err != nil {
				t.Fatal(err)
			}
			if _, ok := top["repositories"]; ok {
				t.Errorf("encoded form still has top-level repositories: %s", j)
			}
			back, err := DecodeJSON(j)
			if err != nil {
				t.Fatalf("decode of the encoded form: %v", err)
			}
			j2, _ := back.Encode()
			if !bytes.Equal(j, j2) {
				t.Errorf("not stable:\n%s\n%s", j, j2)
			}
		})
	}
}

func TestDecodeRefusesTopLevelRepositoriesWithRepositoryTrigger(t *testing.T) {
	_, err := DecodeYAML([]byte("name: T\nrepositories: [github:o/r]\ntriggers: [{repository: {repositories: [github:o/r], events: [{event: issue.opened}]}}]\n" +
		"steps:\n  - {uses: forge.comment, with: {body: x}}\n"))
	ps, ok := errors.AsType[Problems](err)
	if !ok {
		t.Fatalf("error %v is not Problems", err)
	}
	found := false
	for _, p := range ps {
		found = found || p.Path == "repositories"
	}
	if !found {
		t.Errorf("no problem at repositories: %v", ps)
	}
}
