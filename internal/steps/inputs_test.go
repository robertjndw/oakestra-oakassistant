package steps

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestNumberInputs(t *testing.T) {
	tests := []struct {
		name  string
		v     any
		int   int
		ok    bool
		whole int
		float float64
	}{
		{"int", 3, 3, true, 3, 3},
		{"int64", int64(4), 4, true, 4, 4},
		{"whole float", 5.0, 5, true, 5, 5},
		{"fraction", 2.5, 2, true, -1, 2.5},
		{"json number", json.Number("6"), 6, true, 6, 6},
		{"text", "7", 0, false, -1, 0},
		{"missing", nil, 0, false, -1, 0},
	}
	for _, tt := range tests {
		n, ok := Int(tt.v)
		if n != tt.int || ok != tt.ok {
			t.Errorf("%s: Int = %d, %v", tt.name, n, ok)
		}
		in := map[string]any{"n": tt.v}
		def := -1
		if !tt.ok {
			if got := IntInput(in, "n", def); got != def {
				t.Errorf("%s: IntInput = %d, want the default", tt.name, got)
			}
		} else if got := IntInput(in, "n", def); got != tt.int {
			t.Errorf("%s: IntInput = %d", tt.name, got)
		}
		if got := WholeIntInput(in, "n", def); got != tt.whole {
			t.Errorf("%s: WholeIntInput = %d, want %d", tt.name, got, tt.whole)
		}
		if f, _ := Float(tt.v); f != tt.float {
			t.Errorf("%s: Float = %v", tt.name, f)
		}
	}
}

func TestScalarInputs(t *testing.T) {
	in := map[string]any{"s": "x", "b": false, "n": 1}
	if StringInput(in, "s") != "x" || StringInput(in, "n") != "" || StringInput(in, "none") != "" {
		t.Error("StringInput reads a non-string or a missing input as text")
	}
	if BoolInput(in, "b", true) || !BoolInput(in, "s", true) || !BoolInput(in, "none", true) {
		t.Error("BoolInput ignores the value or the default")
	}
}

func TestListInputs(t *testing.T) {
	raw := []any{" Bug ", "bug", "", "  ", 3, "docs"}
	typed := []string{" Bug ", "bug", "", "  ", "docs"}
	tests := []struct {
		name string
		got  func(any) []string
		want []string
	}{
		{"Strings", Strings, []string{" Bug ", "bug", "", "  ", "docs"}},
		{"NonBlankStrings", NonBlankStrings, []string{" Bug ", "bug", "docs"}},
		{"DistinctStrings", DistinctStrings, []string{"Bug", "docs"}},
	}
	for _, tt := range tests {
		for _, v := range []any{raw, typed} {
			if got := tt.got(v); !slices.Equal(got, tt.want) {
				t.Errorf("%s(%#v) = %q, want %q", tt.name, v, got, tt.want)
			}
		}
		if got := tt.got("bug"); got != nil {
			t.Errorf("%s of a non-list = %q, want nil", tt.name, got)
		}
	}
	// Strings copies a []string, so a caller may change what it got.
	got := Strings(typed)
	got[0] = "changed"
	if typed[0] != " Bug " {
		t.Error("Strings shares the input's backing array")
	}
	if l := AnyList(nil); l == nil || len(l) != 0 {
		t.Errorf("AnyList(nil) = %#v, want an empty list", l)
	}
	if l := AnyList([]string{"a"}); len(l) != 1 || l[0] != "a" {
		t.Errorf("AnyList = %#v", l)
	}
}
