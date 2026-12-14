package agenttest

import (
	"encoding/json"
	"slices"
	"strings"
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

func TestDemoFixIssue(t *testing.T) {
	d := Demo(DemoOptions{AreaFile: "calc.go"})
	finish := map[string]any{"function": map[string]any{"name": "finish", "parameters": map[string]any{"required": []string{"phase"}}}}
	// conv builds a request with the user prompt and one tool answer per
	// call made so far; the first one is the area file as read_file shows it.
	conv := func(prompt string, calls int) Request {
		t.Helper()
		msgs := []map[string]string{{"role": "system", "content": "s"}, {"role": "user", "content": prompt}}
		for i := range calls {
			content := "ok"
			if i == 0 {
				content = "1\tpackage calc\n2\t\n3\tfunc Add() {}\n"
			}
			msgs = append(msgs, map[string]string{"role": "tool", "content": content})
		}
		raw, _ := json.Marshal(map[string]any{"messages": msgs, "tools": []any{finish}})
		var r Request
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	call := func(r Request) (string, map[string]any) {
		t.Helper()
		turn := d(r, 0)
		if len(turn.ToolCalls) != 1 {
			t.Fatalf("turn = %+v", turn)
		}
		var args map[string]any
		if err := json.Unmarshal([]byte(turn.ToolCalls[0].Args), &args); err != nil {
			t.Fatal(err)
		}
		return turn.ToolCalls[0].Name, args
	}

	plan := "# Plan a fix\n\nPhase: plan.\n"
	if name, args := call(conv(plan, 0)); name != "read_file" || args["path"] != "calc.go" {
		t.Errorf("plan start: %s %v", name, args)
	}
	if name, args := call(conv(plan, 1)); name != "finish" || args["phase"] != "plan" {
		t.Errorf("plan end: %s %v", name, args)
	}

	impl := "# Implement\n\nPhase: implement.\n"
	var names []string
	for i := range 5 {
		name, args := call(conv(impl, i))
		names = append(names, name)
		switch name {
		case "edit_file":
			if args["old_text"] != "package calc" || args["new_text"] != "package calc\n\n"+DemoFixLine {
				t.Errorf("edit_file %v", args)
			}
		case "write_file":
			content, _ := args["content"].(string)
			if args["path"] != "fakefix_test.go" || !strings.HasPrefix(content, "package calc\n") {
				t.Errorf("write_file %v", args)
			}
		case "git_diff":
			if len(args) != 0 {
				t.Errorf("git_diff with refs: %v", args)
			}
		case "finish":
			if c, ok := args["change"].(map[string]any); args["phase"] != "implement" || !ok || c["title"] == "" {
				t.Errorf("implement finish %v", args)
			}
		}
	}
	if want := []string{"read_file", "edit_file", "write_file", "git_diff", "finish"}; !slices.Equal(names, want) {
		t.Errorf("implement calls %v, want %v", names, want)
	}

	fb := "# Answer review feedback\n\nPhase: feedback.\n\n## Feedback to answer\n\n### review:7\n\ntext\n\n### inline:9\n\ntext\n"
	if name, args := call(conv(fb, 1)); name != "edit_file" || args["new_text"] != "package calc\n\n"+DemoFeedbackLine {
		t.Errorf("feedback edit: %s %v", name, args)
	}
	name, args := call(conv(fb, 3))
	got, _ := json.Marshal(args["replies"])
	want := `[{"action":"answered","id":"review:7","reply":"` + DemoAnswer + `"},{"action":"fixed","id":"inline:9"}]`
	if name != "finish" || args["phase"] != "feedback" || string(got) != want {
		t.Errorf("feedback finish: %s %s", name, got)
	}
}
