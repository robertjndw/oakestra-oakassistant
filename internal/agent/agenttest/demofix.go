package agenttest

import (
	"path"
	"regexp"
	"strings"
)

// Fix issue phases as the prompts name them ("Phase: plan."). agenttest
// cannot import featurekit, so the words are repeated here.
var fixPhase = regexp.MustCompile(`(?m)^Phase: (plan|implement|feedback)\.$`)

// fixItem finds the ids of the feedback items in a feedback prompt, one
// heading each.
var fixItem = regexp.MustCompile(`(?m)^### ((?:inline|review|comment):\d+)$`)

// firstLine finds the first line of a read_file answer ("1\t<text>").
var firstLine = regexp.MustCompile(`(?m)^1\t(.*)$`)

// Texts Demo writes into files, so tests can find them in commits.
const (
	// DemoFixLine is the line the implement phase adds after the first
	// line of the area file.
	DemoFixLine = "// Fixed as planned by the fake model."
	// DemoFeedbackLine is the line the feedback phase adds there.
	DemoFeedbackLine = "// Adjusted after review by the fake model."
	// DemoAnswer is the reply to every feedback item but the first.
	DemoAnswer = "The fake model keeps this as planned."
)

// DemoFixTestFile is the file the implement phase writes next to area: a
// Go test for a Go file, a text file otherwise.
func DemoFixTestFile(area string) string {
	if strings.HasSuffix(area, ".go") {
		return path.Join(path.Dir(area), "fakefix_test.go")
	}
	return path.Join(path.Dir(area), "FAKEFIX.md")
}

// demoFix answers the three phases of fix_issue. Every phase reads the
// area file first; implement and feedback then edit it right below its
// first line, which needs nothing but that line to be unique.
func demoFix(req Request, calls int, o DemoOptions) Turn {
	phase := "plan"
	for _, m := range req.Decoded() {
		if g := fixPhase.FindStringSubmatch(m.Content); m.Role == "user" && g != nil {
			phase = g[1]
			break
		}
	}
	if calls == 0 {
		return ToolTurn("read_file", mustJSON(map[string]string{"path": o.AreaFile}))
	}
	first := ""
	for _, m := range req.Decoded() {
		if g := firstLine.FindStringSubmatch(m.Content); m.Role == "tool" && g != nil {
			first = g[1]
			break
		}
	}
	edit := func(line string) Turn {
		return ToolTurn("edit_file", mustJSON(map[string]string{"path": o.AreaFile, "old_text": first, "new_text": first + "\n\n" + line}))
	}
	diff := ToolTurn("git_diff", "{}")
	testFile := DemoFixTestFile(o.AreaFile)

	switch phase {
	case "implement":
		switch calls {
		case 1:
			return edit(DemoFixLine)
		case 2:
			content := "Checked by the fake model.\n"
			if pkg, ok := strings.CutPrefix(first, "package "); ok && strings.HasSuffix(testFile, ".go") {
				content = "package " + strings.TrimSpace(pkg) + "\n\nimport \"testing\"\n\nfunc TestFakeFix(t *testing.T) {}\n"
			}
			return ToolTurn("write_file", mustJSON(map[string]string{"path": testFile, "content": content}))
		case 3:
			return diff
		}
		return FinishTurn(mustJSON(map[string]any{"phase": "implement", "change": map[string]any{
			"title":   "fix: handle the reported case",
			"summary": "Scripted change by the fake model: the reported case is handled now; before, it was not.",
			"bullets": []string{"handle the reported case", "add a test"},
			"tests":   map[string]string{"status": "not_run", "note": "The fake model runs no commands."},
		}}))
	case "feedback":
		switch calls {
		case 1:
			return edit(DemoFeedbackLine)
		case 2:
			return diff
		}
		return FinishTurn(mustJSON(map[string]any{"phase": "feedback", "replies": demoReplies(req)}))
	}
	return FinishTurn(mustJSON(map[string]any{"phase": "plan", "plan": map[string]any{
		"summary": "Scripted plan by the fake model: handle the reported case.",
		"steps": []map[string]string{
			{"path": o.AreaFile, "change": "handle the reported case"},
			{"path": testFile, "change": "add a test for it"},
		},
	}}))
}

// demoReplies answers the feedback items of the prompt: the first inline
// comment (the first item when there is none) as fixed, every other one
// with a short answer.
func demoReplies(req Request) []map[string]string {
	var ids []string
	for _, m := range req.Decoded() {
		if m.Role != "user" {
			continue
		}
		for _, g := range fixItem.FindAllStringSubmatch(m.Content, -1) {
			ids = append(ids, g[1])
		}
	}
	fixed := ""
	for _, id := range ids {
		if strings.HasPrefix(id, "inline:") {
			fixed = id
			break
		}
	}
	if fixed == "" && len(ids) > 0 {
		fixed = ids[0]
	}
	out := []map[string]string{}
	for _, id := range ids {
		if id == fixed {
			out = append(out, map[string]string{"id": id, "action": "fixed"})
			continue
		}
		out = append(out, map[string]string{"id": id, "action": "answered", "reply": DemoAnswer})
	}
	return out
}
