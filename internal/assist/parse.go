package assist

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Caps on what the model's answer may show an admin.
const (
	maxMessage    = 600
	maxQField     = 300
	maxOption     = 80
	maxOptions    = 6
	maxRawAnswers = 20
	// maxEcho caps the model's own answer when it is sent back for a
	// repair, so a runaway answer cannot fill the context.
	maxEcho = 64 << 10
	// maxStarts bounds how many opening braces the parser tries.
	maxStarts = 64
)

// parsed is the model's answer as far as it could be read. def holds a
// definition given as a JSON object, defText one given as text (YAML or
// JSON), neither when it was null or left out.
type parsed struct {
	message   string
	def       json.RawMessage
	defText   string
	questions []Question
}

func (p parsed) hasDefinition() bool { return p.def != nil || p.defText != "" }

// errNotJSON is an answer without the JSON object asked for.
var errNotJSON = errors.New("the answer holds no JSON object with message, definition or questions")

// parseReply reads the model's answer defensively: local models wrap the
// object in a code fence, prose or their thinking, so the first object
// that decodes and has one of the expected keys wins.
func parseReply(content string) (parsed, error) {
	obj, ok := findObject(content)
	if !ok {
		return parsed{}, errNotJSON
	}
	var p parsed
	if raw, ok := obj["message"]; ok {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			p.message = s
		}
	}
	if raw, ok := obj["definition"]; ok {
		raw = bytes.TrimSpace(raw)
		switch {
		case len(raw) == 0 || string(raw) == "null":
		case raw[0] == '{':
			p.def = raw
		case raw[0] == '"':
			var s string
			if err := json.Unmarshal(raw, &s); err != nil {
				return parsed{}, errNotJSON
			}
			p.defText = strings.TrimSpace(s)
		default:
			// Neither object nor text: let the decoder say what is wrong.
			p.def = raw
		}
	}
	if raw, ok := obj["questions"]; ok {
		p.questions = parseQuestions(raw)
	}
	return p, nil
}

func findObject(content string) (map[string]json.RawMessage, bool) {
	for i, starts := 0, 0; i < len(content) && starts < maxStarts; i++ {
		if content[i] != '{' {
			continue
		}
		starts++
		var obj map[string]json.RawMessage
		dec := json.NewDecoder(strings.NewReader(content[i:]))
		if dec.Decode(&obj) != nil {
			continue
		}
		_, m := obj["message"]
		_, d := obj["definition"]
		_, q := obj["questions"]
		if m || d || q {
			return obj, true
		}
	}
	return nil, false
}

// parseQuestions takes what it can: objects with text fields, or bare
// strings as question texts. Anything else is dropped.
func parseQuestions(raw json.RawMessage) []Question {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	var out []Question
	for _, it := range items {
		if len(out) >= maxRawAnswers {
			break
		}
		var s string
		if json.Unmarshal(it, &s) == nil {
			if q, ok := cleanQuestion(Question{Question: s}); ok {
				out = append(out, q)
			}
			continue
		}
		var m map[string]any
		if json.Unmarshal(it, &m) != nil {
			continue
		}
		text := func(k string) string { s, _ := m[k].(string); return s }
		q := Question{Topic: text("topic"), Question: text("question"), Assumption: text("assumption"), Path: text("path")}
		if opts, ok := m["options"].([]any); ok {
			for _, o := range opts {
				if s, ok := o.(string); ok {
					q.Options = append(q.Options, s)
				}
			}
		}
		if q, ok := cleanQuestion(q); ok {
			out = append(out, q)
		}
	}
	return out
}

// stepPathRe is the shape of a trigger's or a step's path; nothing else is
// passed on as a question's path.
var stepPathRe = regexp.MustCompile(`^(triggers\[\d{1,3}\]|(steps|finally)\[\d{1,3}\]((\.repeat\.steps|\.branch\.cases\[\d{1,3}\]\.steps|\.branch\.else|\.parallel\.lanes\[\d{1,3}\]\.steps)\[\d{1,3}\])*)$`)

// cleanQuestion clips a question's texts to plain text of their caps and
// drops one without a question.
func cleanQuestion(q Question) (Question, bool) {
	q.Question = sanitize(q.Question, maxQField)
	if q.Question == "" {
		return Question{}, false
	}
	q.Topic = sanitize(q.Topic, maxQField)
	q.Assumption = sanitize(q.Assumption, maxQField)
	if !stepPathRe.MatchString(q.Path) {
		q.Path = ""
	}
	var opts []string
	for _, o := range q.Options {
		if len(opts) >= maxOptions {
			break
		}
		if o = sanitize(o, maxOption); o != "" {
			opts = append(opts, o)
		}
	}
	q.Options = opts
	return q, true
}

// sanitize makes model text plain: valid UTF-8, no control characters but
// newlines (tabs become spaces), trimmed, at most n bytes.
func sanitize(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return ' '
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == '\u2028' || r == '\u2029':
			return -1
		}
		return r
	}, s)
	return clip(strings.TrimSpace(s), n)
}

// clip cuts s to at most n bytes on a rune boundary, marking the cut.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := max(0, n-3)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

// decode turns the answer's definition into a Definition; a definition
// given as text may be YAML or JSON, in a code fence or not.
func (p parsed) decode() (*workflow.Definition, error) {
	if p.def != nil {
		return workflow.DecodeJSON(p.def)
	}
	s := p.defText
	if rest, ok := strings.CutPrefix(s, "```"); ok {
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "```"))
	}
	if strings.HasPrefix(s, "{") {
		return workflow.DecodeJSON([]byte(s))
	}
	return workflow.DecodeYAML([]byte(s))
}

// formatCorrection is the repair message for an answer that is not the
// JSON object asked for.
const formatCorrection = `Your answer was not the one JSON object asked for. Answer again with only that object, ` +
	`{"message": ..., "definition": ..., "questions": [...]}, with no prose and no code fence around it.`

// Caps on the problems a correction lists.
const (
	maxCorrections      = 15
	maxCorrectionLength = 300
)

// correction is the repair message for a definition that did not decode or
// validate: its problems, capped, and what to do about them.
func correction(err error) string {
	ps, ok := errors.AsType[workflow.Problems](err)
	if !ok {
		ps = workflow.Problems{{Message: "The definition could not be read."}}
	}
	var b strings.Builder
	b.WriteString("The workflow you wrote has these problems:\n")
	for i, p := range ps {
		if i == maxCorrections {
			fmt.Fprintf(&b, "(and %d more)\n", len(ps)-i)
			break
		}
		b.WriteString("- ")
		if p.Path != "" {
			b.WriteString(p.Path + ": ")
		}
		b.WriteString(clip(p.Message, maxCorrectionLength) + "\n")
	}
	b.WriteString("\nFix every problem and keep everything else as it was. Answer again with the whole JSON object " +
		"(message, the complete definition, questions). Never make up a repository, account or integration that is " +
		"not in the list of names: use a listed one, or leave a repository trigger's repositories empty, and ask.")
	return b.String()
}
