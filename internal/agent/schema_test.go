package agent

import (
	"strings"
	"testing"
)

const reviewSchema = `{
  "type": "object",
  "required": ["verdict", "summary"],
  "additionalProperties": false,
  "properties": {
    "verdict": {"type": "string", "enum": ["comment", "request_changes"]},
    "summary": {"type": "string", "minLength": 1, "maxLength": 20},
    "score": {"type": "integer", "minimum": 0, "maximum": 10},
    "ratio": {"type": "number"},
    "ok": {"type": "boolean"},
    "tag": {"type": "string", "pattern": "^[a-z]+$"},
    "files": {"type": "array", "maxItems": 2, "minItems": 0, "items": {
      "type": "object", "required": ["path"], "properties": {"path": {"type": "string"}, "line": {"type": "integer"}}}}
  }
}`

func TestSchemaValidate(t *testing.T) {
	s, err := CompileSchema([]byte(reviewSchema))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, doc string
		problems  []string // substrings; empty means valid
	}{
		{"minimal", `{"verdict":"comment","summary":"ok"}`, nil},
		{"full", `{"verdict":"request_changes","summary":"x","score":10,"ratio":1.5,"ok":true,"tag":"abc","files":[{"path":"a","line":3}]}`, nil},
		{"integer written 3.0", `{"verdict":"comment","summary":"x","score":3.0}`, nil},
		{"integer as number", `{"verdict":"comment","summary":"x","ratio":2}`, nil},
		{"not json", `{"verdict":`, []string{"not valid JSON"}},
		{"trailing data", `{"verdict":"comment","summary":"x"} {}`, []string{"trailing"}},
		{"wrong root type", `[]`, []string{"$: expected object, got array"}},
		{"missing required", `{"verdict":"comment"}`, []string{`missing required property "summary"`}},
		{"enum", `{"verdict":"approve","summary":"x"}`, []string{"$.verdict: must be one of", `"comment"`}},
		{"string type", `{"verdict":"comment","summary":5}`, []string{"$.summary: expected string, got integer"}},
		{"maxLength counts characters", `{"verdict":"comment","summary":"` + strings.Repeat("ä", 21) + `"}`, []string{"at most 20 characters"}},
		{"maxLength ok for 20 multibyte", `{"verdict":"comment","summary":"` + strings.Repeat("ä", 20) + `"}`, nil},
		{"minLength", `{"verdict":"comment","summary":""}`, []string{"at least 1"}},
		{"integer given float", `{"verdict":"comment","summary":"x","score":2.5}`, []string{"expected integer, got number"}},
		{"integer given string", `{"verdict":"comment","summary":"x","score":"2"}`, []string{"expected integer, got string"}},
		{"minimum", `{"verdict":"comment","summary":"x","score":-1}`, []string{"at least 0"}},
		{"maximum", `{"verdict":"comment","summary":"x","score":11}`, []string{"at most 10"}},
		{"boolean", `{"verdict":"comment","summary":"x","ok":"yes"}`, []string{"expected boolean"}},
		{"pattern", `{"verdict":"comment","summary":"x","tag":"ABC"}`, []string{"does not match pattern"}},
		{"maxItems", `{"verdict":"comment","summary":"x","files":[{"path":"a"},{"path":"b"},{"path":"c"}]}`, []string{"at most 2 items"}},
		{"item path in message", `{"verdict":"comment","summary":"x","files":[{"path":"a"},{"line":1}]}`, []string{`$.files[1]: missing required property "path"`}},
		{"nested type", `{"verdict":"comment","summary":"x","files":[{"path":1}]}`, []string{"$.files[0].path: expected string"}},
		{"additional property", `{"verdict":"comment","summary":"x","extra":1}`, []string{`unexpected property "extra"`}},
		{"null is not a string", `{"verdict":"comment","summary":null}`, []string{"expected string, got null"}},
		{"all problems reported at once", `{"verdict":"x","score":99}`, []string{"must be one of", "missing required property", "at most 10"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := s.Validate([]byte(tc.doc))
			if len(tc.problems) == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("document accepted")
			}
			for _, p := range tc.problems {
				if !strings.Contains(err.Error(), p) {
					t.Errorf("error %q lacks %q", err, p)
				}
			}
		})
	}
}

func TestSchemaCompileRejects(t *testing.T) {
	tests := []struct{ name, schema string }{
		{"not json", `{`},
		{"not object", `[]`},
		{"unsupported oneOf", `{"oneOf":[{"type":"string"}]}`},
		{"unsupported $ref", `{"$ref":"#/x"}`},
		{"unknown type", `{"type":"text"}`},
		{"bad required", `{"required":"a"}`},
		{"bad pattern", `{"pattern":"("}`},
		{"negative length", `{"maxLength":-1}`},
		{"empty enum", `{"enum":[]}`},
		{"nested unsupported", `{"properties":{"a":{"anyOf":[]}}}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := CompileSchema([]byte(tc.schema)); err == nil {
				t.Fatal("schema accepted")
			}
		})
	}
}

func TestSchemaTypeUnionAndAnnotations(t *testing.T) {
	s, err := CompileSchema([]byte(`{"type":["string","null"],"description":"d","title":"t","default":null,"format":"date"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range []string{`"a"`, `null`} {
		if err := s.Validate([]byte(doc)); err != nil {
			t.Errorf("%s: %v", doc, err)
		}
	}
	if err := s.Validate([]byte(`1`)); err == nil {
		t.Error("1 accepted")
	}
}
