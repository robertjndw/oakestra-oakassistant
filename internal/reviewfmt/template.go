package reviewfmt

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Review format templates. They are plain text with {{name}} placeholders,
// not Go templates: an admin writes them in the dashboard, and a template
// language with functions and conditionals would be a second programming
// surface on the server for what is only a layout. Every value is a block
// the server rendered and made safe before substitution, so a template
// decides where things go, never what model text may contain.

// DefaultCommentTemplate lays out one finding, inline or in the body.
const DefaultCommentTemplate = "**{{severity}}: {{title}}**\n\n{{body}}\n\n{{suggestion}}"

// DefaultSummaryTemplate lays out the review body.
const DefaultSummaryTemplate = "**OakAssistant review** of {{sha}} · {{stats}}\n\n{{summary}}\n\n{{verdict_note}}\n\n{{findings}}"

// Template size limits, in runes.
const (
	MaxCommentTemplate = 2000
	MaxSummaryTemplate = 4000
	MaxInstructions    = 4000
)

// CommentPlaceholders are the names a comment template may use.
var CommentPlaceholders = []string{"severity", "title", "body", "suggestion", "path", "lines"}

// SummaryPlaceholders are the names a summary template may use.
var SummaryPlaceholders = []string{"sha", "summary", "verdict_note", "stats", "findings"}

// markerOpener starts the bot's hidden markers. A template is trusted, but
// one carrying a marker could make a review pose as the review of another
// head, so it is refused outright.
const markerOpener = "<!-- oakassistant:"

// templatePart is literal text or, when name is set, a placeholder.
type templatePart struct {
	text string
	name string
}

// parseTemplate splits s into literal text and placeholders. It fails on a
// "{{" without a closing "}}" and on a name outside allowed.
func parseTemplate(s string, allowed []string) ([]templatePart, error) {
	var parts []templatePart
	var unknown []string
	for {
		i := strings.Index(s, "{{")
		if i < 0 {
			if s != "" {
				parts = append(parts, templatePart{text: s})
			}
			break
		}
		if i > 0 {
			parts = append(parts, templatePart{text: s[:i]})
		}
		j := strings.Index(s[i+2:], "}}")
		if j < 0 {
			return nil, fmt.Errorf("has a %q without a closing %q", "{{", "}}")
		}
		name := strings.TrimSpace(s[i+2 : i+2+j])
		if !slices.Contains(allowed, name) {
			if !slices.Contains(unknown, name) {
				unknown = append(unknown, name)
			}
		}
		parts = append(parts, templatePart{name: name})
		s = s[i+2+j+2:]
	}
	if len(unknown) > 0 {
		quoted := make([]string, len(unknown))
		for k, u := range unknown {
			quoted[k] = "{{" + u + "}}"
		}
		return nil, fmt.Errorf("uses the unknown placeholder(s) %s; allowed are %s",
			strings.Join(quoted, ", "), placeholderList(allowed))
	}
	return parts, nil
}

func placeholderList(names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = "{{" + n + "}}"
	}
	return strings.Join(out, ", ")
}

// ValidateTemplate checks a template option; field names it in the error.
func ValidateTemplate(field, s string, allowed []string, maxRunes int) error {
	if utf8.RuneCountInString(s) > maxRunes {
		return fmt.Errorf("%s may be at most %d characters", field, maxRunes)
	}
	if strings.Contains(s, markerOpener) {
		return fmt.Errorf("%s must not contain %q, which OakAssistant uses for its own markers", field, markerOpener)
	}
	parts, err := parseTemplate(s, allowed)
	if err == nil {
		err = checkBlockLines(parts)
	}
	if err != nil {
		return fmt.Errorf("%s %w", field, err)
	}
	return nil
}

// compiledTemplate is a parsed template that is known to be valid.
type compiledTemplate struct{ parts []templatePart }

// compileTemplate parses tmpl, falling back to def when tmpl is blank or
// invalid; the error, naming field, says why a non-blank one was not
// used. required is appended as its own paragraph when the template leaves
// it out, so no template can drop what the reviewer found.
func compileTemplate(field, tmpl, def string, allowed []string, maxRunes int, required string) (compiledTemplate, error) {
	var err error
	if strings.TrimSpace(tmpl) == "" {
		tmpl = def
	} else if err = ValidateTemplate(field, tmpl, allowed, maxRunes); err != nil {
		tmpl = def
	}
	parts, perr := parseTemplate(tmpl, allowed)
	if perr != nil {
		// def is a constant of this package and always parses.
		panic("reviewfmt: default template: " + perr.Error())
	}
	if !slices.ContainsFunc(parts, func(p templatePart) bool { return p.name == required }) {
		parts = append(parts, templatePart{text: "\n\n"}, templatePart{name: required})
	}
	return compiledTemplate{parts: parts}, err
}

// uses reports whether the template contains the placeholder name.
func (t compiledTemplate) uses(name string) bool {
	return slices.ContainsFunc(t.parts, func(p templatePart) bool { return p.name == name })
}

// blockPlaceholders hold verbatim code (a suggestion, or the body sections
// with their suggestions), which is only code while its fence opens at
// the start of a line that Markdown or HTML before it does not swallow.
// Such a placeholder must stand alone on its line, and render puts blank
// lines around it.
var blockPlaceholders = []string{"suggestion", "findings"}

// templateLines splits parts into template lines, keeping placeholders
// whole: a value never introduces a template line break.
func templateLines(parts []templatePart) [][]templatePart {
	lines := [][]templatePart{nil}
	for _, p := range parts {
		if p.name != "" {
			lines[len(lines)-1] = append(lines[len(lines)-1], p)
			continue
		}
		for k, seg := range strings.Split(p.text, "\n") {
			if k > 0 {
				lines = append(lines, nil)
			}
			if seg != "" {
				lines[len(lines)-1] = append(lines[len(lines)-1], templatePart{text: seg})
			}
		}
	}
	return lines
}

// blockLine returns the block placeholder a line holds, and whether the
// line is that placeholder alone (whitespace aside).
func blockLine(line []templatePart) (string, bool) {
	name, alone := "", true
	for _, p := range line {
		switch {
		case p.name != "" && slices.Contains(blockPlaceholders, p.name):
			if name != "" {
				alone = false
			}
			name = p.name
		case p.name != "" || strings.TrimSpace(p.text) != "":
			alone = false
		}
	}
	return name, alone
}

// checkBlockLines fails when a block placeholder shares its line.
func checkBlockLines(parts []templatePart) error {
	for _, l := range templateLines(parts) {
		if name, alone := blockLine(l); name != "" && !alone {
			return fmt.Errorf("must have {{%s}} on a line of its own", name)
		}
	}
	return nil
}

// render substitutes values in one pass, so a value that itself contains
// "{{...}}" (model text quoting a template) is never expanded again.
// Values are trimmed. A template line that holds only placeholders whose
// values are empty is dropped, runs of blank template lines collapse into
// one and blank lines at either end go; blank lines inside a value are
// kept, because a value may be code whose lines must stay as they are.
func (t compiledTemplate) render(values map[string]string) string {
	var out []string
	blank := false
	for _, l := range templateLines(t.parts) {
		block, _ := blockLine(l)
		var b strings.Builder
		hasValue, hasName, hasText := false, false, false
		for _, p := range l {
			if p.name == "" {
				if block == "" {
					b.WriteString(p.text)
				}
				hasText = hasText || strings.TrimSpace(p.text) != ""
				continue
			}
			hasName = true
			v := strings.TrimSpace(values[p.name])
			hasValue = hasValue || v != ""
			b.WriteString(v)
		}
		if hasName && !hasValue && !hasText {
			continue
		}
		s := strings.TrimRight(b.String(), " \t\r")
		if s == "" {
			if len(out) > 0 {
				blank = true
			}
			continue
		}
		if (blank || block != "") && len(out) > 0 {
			out = append(out, "")
		}
		blank = block != ""
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}
