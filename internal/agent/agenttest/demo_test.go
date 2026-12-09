package agenttest

import (
	"encoding/json"
	"testing"
)

func TestFirstAddedLine(t *testing.T) {
	diff := "diff --git a/calc.go b/calc.go\n--- a/calc.go\n+++ b/calc.go\n@@ -3,4 +3,7 @@ package calc\n" +
		" // Add\n-func Add() {}\n func Sub() {}\n+\n+func Mul() {}\n" +
		"diff --git a/new.go b/new.go\n--- /dev/null\n+++ b/new.go\n@@ -0,0 +1 @@\n+package calc\n"
	path, line, changed := firstAddedLine(diff)
	if path != "calc.go" || line != 5 {
		t.Errorf("first added line = %s:%d, want calc.go:5", path, line)
	}
	if !changed["calc.go"] || !changed["new.go"] || changed["README.md"] {
		t.Errorf("changed = %v", changed)
	}
	if p, l, _ := firstAddedLine("no differences"); p != "" || l != 0 {
		t.Errorf("no diff gave %s:%d", p, l)
	}
}

func TestDemoAnswers(t *testing.T) {
	d := Demo(DemoOptions{Assignee: "bob"})
	req := func(raw string) Request {
		t.Helper()
		var r Request
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	finish := `{"function":{"name":"finish","parameters":{"required":["type","assignee_candidates"]}}}`
	for _, c := range []struct {
		name, raw, tool string
	}{
		{"plain chat", `{"messages":[{"role":"user","content":"Reply with ok"}]}`, ""},
		{"tool check", `{"tools":[{"function":{"name":"ping"}}]}`, "ping"},
		{"triage start", `{"tools":[{"function":{"name":"read_file"}},` + finish + `]}`, "read_file"},
		{"triage end", `{"messages":[{"role":"tool","content":"1 package calc"}],"tools":[` + finish + `]}`, "finish"},
	} {
		turn := d(req(c.raw), 0)
		got := ""
		if len(turn.ToolCalls) > 0 {
			got = turn.ToolCalls[0].Name
		}
		if got != c.tool {
			t.Errorf("%s: called %q, want %q (%+v)", c.name, got, c.tool, turn)
		}
	}
}
