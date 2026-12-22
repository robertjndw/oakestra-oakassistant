package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Validate hands back the input in both encodings, as written: the
// built-in templates (which carry settings references and, with no
// repository filled in, problems) must survive the round trip unchanged.
// sameJSON compares two encodings by value: the response writer escapes <, >
// and & (a list<string> output type) where the canonical encoding does not.
func sameJSON(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

func TestValidateReturnsBothEncodings(t *testing.T) {
	e := newFlowEnv(t)
	sawSettings := false
	for _, tp := range workflow.Templates() {
		t.Run(tp.ID, func(t *testing.T) {
			want, err := tp.Definition()
			if err != nil {
				t.Fatal(err)
			}
			canonical, err := want.Encode()
			if err != nil {
				t.Fatal(err)
			}
			for name, body := range map[string]map[string]any{
				"yaml":       {"yaml": string(tp.YAML)},
				"definition": {"definition": json.RawMessage(canonical)},
			} {
				code, raw := e.do(http.MethodPost, Prefix+"/workflows/validate", mustJSON(body), "")
				if code != http.StatusOK {
					t.Fatalf("%s: validate = %d %s", name, code, raw)
				}
				var vr validateJSON
				mustDecode(t, raw, &vr)
				if !sameJSON(vr.Definition, canonical) {
					t.Errorf("%s: definition\n got %s\nwant %s", name, vr.Definition, canonical)
				}
				back, err := workflow.DecodeYAML([]byte(vr.YAML))
				if err != nil {
					t.Fatalf("%s: the returned yaml does not decode: %v", name, err)
				}
				again, err := back.Encode()
				if err != nil || !bytes.Equal(again, canonical) {
					t.Errorf("%s: yaml decodes to\n%s\nwant %s (%v)", name, again, canonical, err)
				}
				if strings.Contains(string(canonical), "settings.") {
					sawSettings = true
					if !strings.Contains(vr.YAML, "settings.") || !bytes.Contains(vr.Definition, []byte("settings.")) {
						t.Errorf("%s: settings references are gone from the answer", name)
					}
				}
			}
		})
	}
	if !sawSettings {
		t.Error("no built-in template carries a settings reference, so the as-written check proved nothing")
	}

	// A definition that does not decode has neither.
	code, raw := e.do(http.MethodPost, Prefix+"/workflows/validate", mustJSON(map[string]any{"yaml": "name: [unclosed"}), "")
	var fields map[string]json.RawMessage
	mustDecode(t, raw, &fields)
	if code != http.StatusOK || fields["problems"] == nil {
		t.Fatalf("broken yaml = %d %s", code, raw)
	}
	for _, k := range []string{"definition", "yaml"} {
		if _, ok := fields[k]; ok {
			t.Errorf("a definition that did not decode came back with %q", k)
		}
	}
}
