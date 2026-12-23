package workflow

import (
	"encoding/json"
	"testing"
)

func TestOpenData(t *testing.T) {
	var body any
	if err := json.Unmarshal([]byte(`{"a":"text","commonLabels":{"alert-name":"Down"},"alerts":[{"state":"firing","n":5}],"none":null}`), &body); err != nil {
		t.Fatal(err)
	}
	data := map[string]any{"item": map[string]any{"title": "x"}, "event": map[string]any{"body": body},
		"steps": map[string]any{"api": map[string]any{"state": "done", "body": body}},
		"loop":  map[string]any{"previous": map[string]any{"api": map[string]any{"body": body}}}}
	for path, want := range map[string]any{
		"event.body.commonLabels.alert-name": "Down",
		"event.body.alerts.0.state":          "firing",
		"steps.api.body.alerts.0.n":          5.0,
	} {
		if got, err := Lookup(data, path); err != nil || got != want {
			t.Errorf("%s = %v, %v; want %v", path, got, err, want)
		}
	}
	for _, path := range []string{"event.body.a.b", "event.body.a.b.c", "event.body.none.b", "event.body.alerts.1.state", "event.body.alerts.state",
		"event.body.alerts.99999999999999999999", "steps.api.body.a.b", "loop.previous.api.body.a.b"} {
		if _, err := Lookup(data, path); !IsMissing(err) {
			t.Errorf("%s: %v, want a missing value", path, err)
		}
	}
	for _, path := range []string{"item.title.x", "event.body.a.b"} {
		if _, err := Lookup(data, path); err == nil {
			t.Errorf("%s has a value", path)
		}
	}
	for c, want := range map[string]bool{
		"{field: event.body.alerts.0.state, is: Firing}":          true,
		"{field: event.body.alerts.0.n, gt: 4}":                   true,
		"{field: event.body.alerts.0.n, is: '5'}":                 false,
		"{field: event.body.alerts, is: firing}":                  false,
		"{field: event.body.a.b, is: x}":                          false,
		"{field: event.body.a.b, exists: false}":                  true,
		"{field: event.body.commonLabels, contains: x}":           false,
		"{field: event.body.nope, in: [a, b]}":                    false,
		"{field: event.body.commonLabels.alert-name, in: [down]}": true,
	} {
		if got, err := Evaluate(cond(t, c), data, nil); err != nil || got != want {
			t.Errorf("%s = %v, %v; want %v", c, got, err, want)
		}
	}
}

func TestTextRoundTripsThroughYAML(t *testing.T) {
	alphabet := []string{"\t", "\n", " ", "a", "\r", "#", ":", "-"}
	var walk func(s string, n int)
	bad := 0
	walk = func(s string, n int) {
		d := &Definition{Name: "n", OncePer: OncePerItem, IfRunning: IfRunningSkip, Triggers: []Trigger{}, Steps: []Step{{Uses: "x", With: map[string]any{"body": s}}}}
		raw, err := d.EncodeYAML()
		if err != nil {
			t.Fatal(err)
		}
		back, err := DecodeYAML(raw)
		if err != nil || back.Steps[0].With["body"] != s {
			bad++
			if bad < 10 {
				t.Errorf("%q does not survive: %v\n%s", s, err, raw)
			}
		}
		if n == 0 {
			return
		}
		for _, c := range alphabet {
			walk(s+c, n-1)
		}
	}
	walk("", 4)
	walk("\tfoo\nbar", 2)
	walk("func f() {\n\treturn\n}", 1)
}
