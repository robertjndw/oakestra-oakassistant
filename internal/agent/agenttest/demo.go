package agenttest

import (
	"bufio"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// DemoOptions are the repository facts Demo's answers rely on. Logins and
// labels must exist on the code host, or the posting steps drop them (which is
// what they should do with a real model's inventions too).
type DemoOptions struct {
	// Label is the label triage proposes, "bug" when empty.
	Label string
	// Assignee is the login triage ranks first.
	Assignee string
	// AreaFile is a file of the default branch that triage reads and
	// names as the suspected area, and the file fix issue plans for and
	// edits; "README.md" when empty.
	AreaFile string
	// OffDiffFiles are paths a pull request review may report on outside
	// the diff; the first one the diff does not touch is used.
	OffDiffFiles []string
}

// Demo returns a Respond func that makes every step type succeed without a
// model: the endpoint self-check gets its plain answer and its tool call,
// and an agent run makes one real tool call before it calls finish with a
// result that fits the step type it recognises from the finish tool's
// schema. A pull request review reads the diff and reports one finding on
// an added line and one outside the diff; triage reads a file and
// classifies the issue as a bug; bug enrichment greps the checkout. Fix
// issue reads AreaFile in every phase, plans a change to it and a new test
// next to it, implements that with edit_file and write_file and checks its
// diff, and on feedback edits the file once more and answers each item of
// the prompt (see demoFix).
// The generic agent step, whose result fields are the workflow author's
// own, finishes at once with a value per required field that fits the
// schema (see demoGeneric). Anything else it does not recognise gets a
// plain text answer, which the agent loop treats as a model that does not
// call tools.
func Demo(o DemoOptions) func(Request, int) Turn {
	if o.Label == "" {
		o.Label = "bug"
	}
	if o.AreaFile == "" {
		o.AreaFile = "README.md"
	}
	return func(req Request, _ int) Turn {
		names := req.ToolNames()
		switch {
		case isAssist(req):
			return TextTurn(DemoAssistAnswer)
		case len(names) == 0:
			return TextTurn("ok")
		case slices.Equal(names, []string{"ping"}):
			return ToolTurn("ping", "{}")
		}
		schema := finishSchema(req)
		calls := toolResults(req)
		switch {
		case schema["findings"]:
			return demoReview(req, calls, o)
		case schema["assignee_candidates"]:
			if calls == 0 {
				return ToolTurn("read_file", mustJSON(map[string]string{"path": o.AreaFile}))
			}
			return FinishTurn(mustJSON(demoTriage(o)))
		case schema["reproduction_recipe"]:
			if calls == 0 {
				return ToolTurn("grep", `{"pattern":"func "}`)
			}
			return FinishTurn(mustJSON(demoEnrichment(o, req.LastToolContent())))
		case schema["phase"]:
			return demoFix(req, calls, o)
		}
		if answer, ok := demoGeneric(req); ok {
			return FinishTurn(mustJSON(answer))
		}
		return TextTurn("I do not know this task.")
	}
}

// finishSchema returns the required properties of the finish tool.
func finishSchema(req Request) map[string]bool {
	out := map[string]bool{}
	for _, t := range req.Tools {
		if t.Function.Name != "finish" {
			continue
		}
		var s struct {
			Required []string `json:"required"`
		}
		_ = json.Unmarshal(t.Function.Parameters, &s)
		for _, r := range s.Required {
			out[r] = true
		}
	}
	return out
}

// demoGeneric answers a finish tool none of the step types' schemas matched:
// every required property gets a fixed value of its type (true, 1, a short
// text naming the field, an empty list, the first enum value), so a workflow
// that branches on the result takes the same arm on every run. The boolean
// is true on purpose: the arm that acts is the one a smoke run wants to see.
func demoGeneric(req Request) (map[string]any, bool) {
	for _, t := range req.Tools {
		if t.Function.Name != "finish" {
			continue
		}
		var s struct {
			Required   []string                   `json:"required"`
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if json.Unmarshal(t.Function.Parameters, &s) != nil || len(s.Properties) == 0 {
			return nil, false
		}
		out := map[string]any{}
		for name, raw := range s.Properties {
			if !slices.Contains(s.Required, name) {
				continue
			}
			out[name] = demoValue(name, raw)
		}
		return out, true
	}
	return nil, false
}

// demoValue is the fixed value for one property of a finish schema.
func demoValue(name string, raw json.RawMessage) any {
	var p struct {
		Type      json.RawMessage `json:"type"`
		Enum      []any           `json:"enum"`
		MinLength int             `json:"minLength"`
		MaxLength int             `json:"maxLength"`
		Minimum   *float64        `json:"minimum"`
		Maximum   *float64        `json:"maximum"`
	}
	_ = json.Unmarshal(raw, &p)
	if len(p.Enum) > 0 {
		return p.Enum[0]
	}
	kind := ""
	if json.Unmarshal(p.Type, &kind) != nil {
		var kinds []string
		_ = json.Unmarshal(p.Type, &kinds)
		for _, k := range kinds {
			if k != "null" {
				kind = k
				break
			}
		}
	}
	switch kind {
	case "boolean":
		return true
	case "integer", "number":
		v := 1.0
		if p.Minimum != nil && v < *p.Minimum {
			v = *p.Minimum
		}
		if p.Maximum != nil && v > *p.Maximum {
			v = *p.Maximum
		}
		return v
	case "array":
		return []any{}
	case "object":
		return map[string]any{}
	}
	text := "Scripted answer for " + name
	if p.MaxLength > 0 && len(text) > p.MaxLength {
		text = text[:p.MaxLength]
	}
	for len(text) < p.MinLength {
		text += "."
	}
	return text
}

// toolResults counts the tool answers so far, which is how far the
// scripted run got.
func toolResults(req Request) int {
	n := 0
	for _, m := range req.Decoded() {
		if m.Role == "tool" {
			n++
		}
	}
	return n
}

// reviewBase finds the base ref the review prompt tells the model to diff
// against.
var reviewBase = regexp.MustCompile(`git_diff base="([^"]+)"`)

func demoReview(req Request, calls int, o DemoOptions) Turn {
	if calls == 0 {
		base := "HEAD~1"
		for _, m := range req.Decoded() {
			if g := reviewBase.FindStringSubmatch(m.Content); m.Role == "user" && g != nil {
				base = g[1]
				break
			}
		}
		return ToolTurn("git_diff", mustJSON(map[string]string{"base": base, "head": "HEAD"}))
	}
	path, line, changed := firstAddedLine(req.LastToolContent())
	type finding struct {
		Path     string `json:"path"`
		Line     int    `json:"line"`
		Severity string `json:"severity"`
		Title    string `json:"title"`
		Body     string `json:"body"`
	}
	res := struct {
		Verdict  string    `json:"verdict"`
		Summary  string    `json:"summary"`
		Findings []finding `json:"findings"`
	}{Verdict: "comment", Summary: "Scripted review by the fake model.", Findings: []finding{}}
	if path != "" {
		res.Findings = append(res.Findings, finding{Path: path, Line: line, Severity: "minor",
			Title: "Added line", Body: "The fake model comments on the first line this change adds."})
	}
	for _, p := range o.OffDiffFiles {
		if !changed[p] {
			res.Findings = append(res.Findings, finding{Path: p, Line: 1, Severity: "nit",
				Title: "Outside the diff", Body: "The fake model also comments on a file this change does not touch."})
			break
		}
	}
	return FinishTurn(mustJSON(res))
}

var hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// firstAddedLine reads a unified diff and returns the first added line's
// path and new line number, plus every path the diff touches.
func firstAddedLine(diff string) (path string, line int, changed map[string]bool) {
	changed = map[string]bool{}
	var cur string
	n := 0
	sc := bufio.NewScanner(strings.NewReader(diff))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		l := sc.Text()
		switch {
		case strings.HasPrefix(l, "+++ "):
			cur = strings.TrimPrefix(strings.TrimPrefix(l, "+++ "), "b/")
			changed[cur] = true
			n = 0
		case strings.HasPrefix(l, "--- "):
			changed[strings.TrimPrefix(strings.TrimPrefix(l, "--- "), "a/")] = true
		case hunkHeader.MatchString(l):
			n, _ = strconv.Atoi(hunkHeader.FindStringSubmatch(l)[1])
		case n == 0 || cur == "" || cur == "/dev/null":
		case strings.HasPrefix(l, "+"):
			if path == "" {
				path, line = cur, n
			}
			n++
		case strings.HasPrefix(l, "-"):
		default:
			n++
		}
	}
	return path, line, changed
}

func demoTriage(o DemoOptions) any {
	type candidate struct {
		Login  string `json:"login"`
		Reason string `json:"reason"`
		Detail string `json:"detail"`
	}
	cands := []candidate{}
	if o.Assignee != "" {
		cands = append(cands, candidate{Login: o.Assignee, Reason: "codeowner", Detail: "owns the suspected area"})
	}
	return map[string]any{
		"type": "bug", "confidence": 0.9, "summary": "Scripted triage by the fake model: this reads like a bug report.",
		"labels": []string{o.Label}, "duplicates": []any{}, "suspected_area": []string{o.AreaFile},
		"assignee_candidates": cands, "missing_information": []string{"The version in use"},
	}
}

func demoEnrichment(o DemoOptions, grep string) any {
	file := o.AreaFile
	// grep answers "path:line:text"; the first hit makes the suspected
	// file something the checkout really has.
	if first, _, ok := strings.Cut(strings.TrimSpace(grep), ":"); ok && first != "" && !strings.ContainsAny(first, " \n") {
		file = strings.TrimPrefix(first, "./")
	}
	return map[string]any{
		"restatement":         "Scripted enrichment by the fake model: the reported behaviour is a bug.",
		"missing_information": []string{"The exact input that fails"},
		"suspected_files":     []map[string]string{{"path": file, "reason": "the first match of a search over the checkout"}},
		"suspected_commits":   []any{},
		"reproduction_recipe": "1. Check out the default branch.\n2. Run the tests.",
		"severity":            "medium",
		"confidence":          0.5,
	}
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// AssistMarker opens the workflow assistant's system prompt (assist.Marker;
// a test of package assist keeps the two equal), which is how Demo tells an
// assistant request from the others.
const AssistMarker = "You write workflow definitions for OakAssistant"

// DemoAssistAnswer is Demo's answer to the workflow assistant whatever was
// asked: a small workflow that is valid with any accounts, repositories and
// integrations (a form whose question a model answers without a
// repository), wrapped in prose and a code fence as local models answer,
// with one question.
const DemoAssistAnswer = "Here is a first draft.\n```json\n" + `{"message": "I drafted a workflow that answers a question from a form.", ` +
	`"definition": {"name": "Answer a question", "description": "Answers a question an admin types into a form.", ` +
	`"triggers": [{"id": "ask", "event": "manual.started", "with": {"fields": {"question": {"type": "longtext", "label": "Question", "required": true}}}}], ` +
	`"steps": [{"id": "answer", "uses": "agent.run", "with": {"workspace": "none", "prompt": "Answer this question in a few short paragraphs: {{ event.inputs.question }}", "output": {"answer": "string"}}}]}, ` +
	`"questions": [{"topic": "Delivery", "question": "Where should the answer go?", "assumption": "Nowhere yet: the answer stays on the run.", "options": ["A chat service", "A new issue"]}]}` +
	"\n```"

func isAssist(req Request) bool {
	msgs := req.Decoded()
	return len(msgs) > 0 && msgs[0].Role == "system" && strings.HasPrefix(msgs[0].Content, AssistMarker)
}
