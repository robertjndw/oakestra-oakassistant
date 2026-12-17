package reviewfmt

import (
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
)

func TestCodeFenceOutlastsBackticks(t *testing.T) {
	if got := codeFence("a ```` b"); got != "`````" {
		t.Errorf("fence = %q", got)
	}
	if got := codeFence("plain"); got != "```" {
		t.Errorf("fence = %q", got)
	}
}

func TestStats(t *testing.T) {
	got := stats([]featurekit.ReviewFinding{{Severity: "nit"}, {Severity: "critical"}, {Severity: "nit"}, {Severity: "odd"}})
	if got != "Findings: 1 critical, 2 nit, 1 other" {
		t.Errorf("stats = %q", got)
	}
	if got := stats(nil); got != "No findings." {
		t.Errorf("stats = %q", got)
	}
}

func TestTemplateValidation(t *testing.T) {
	tests := []struct {
		name, tmpl string
		summary    bool
		want       string // "" means valid
	}{
		{"empty", "", false, ""},
		{"default comment", DefaultCommentTemplate, false, ""},
		{"default summary", DefaultSummaryTemplate, true, ""},
		{"spaces in braces", "{{ title }}", false, ""},
		{"unknown named", "{{title}} {{author}} {{who}} {{author}}", false, "{{author}}, {{who}};"},
		{"summary name in a comment", "{{findings}}", false, "{{findings}}"},
		{"unclosed", "{{title}} {{body", false, "without a closing"},
		{"marker", "x <!-- oakassistant:pr_review:abc -->", true, "must not contain"},
		{"too long", strings.Repeat("é", MaxCommentTemplate+1), false, "at most 2000 characters"},
		{"lone closing braces are text", "a }} b {{title}}", false, ""},
		{"suggestion after text", "Fix: {{suggestion}}", false, "must have {{suggestion}} on a line of its own"},
		{"findings in a quote", "> {{findings}}", true, "must have {{findings}} on a line of its own"},
		{"suggestion indented alone", "{{title}}\n  {{ suggestion }}  ", false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			field, allowed, limit := "comment_template", CommentPlaceholders, MaxCommentTemplate
			if tt.summary {
				field, allowed, limit = "summary_template", SummaryPlaceholders, MaxSummaryTemplate
			}
			err := ValidateTemplate(field, tt.tmpl, allowed, limit)
			if (err == nil) != (tt.want == "") {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
			if err != nil && (!strings.Contains(err.Error(), tt.want) || !strings.HasPrefix(err.Error(), field)) {
				t.Errorf("error = %q, want it to name %s and contain %q", err, field, tt.want)
			}
		})
	}
}

func TestTemplateRender(t *testing.T) {
	tests := []struct {
		name, tmpl, required string
		values               map[string]string
		want                 string
	}{
		{"one pass", "{{title}}|{{body}}", "body", map[string]string{"title": "{{body}}", "body": "b"}, "{{body}}|b"},
		{"empty placeholder lines collapse", "A\n\n{{verdict_note}}\n\n\n{{summary}}\n\n{{findings}}\n", "findings",
			map[string]string{"summary": "S"}, "A\n\nS"},
		{"blank lines inside a value stay", "{{summary}}\n\n{{findings}}", "findings",
			map[string]string{"summary": "S", "findings": "```\na\n\n\n\nb\n```"}, "S\n\n```\na\n\n\n\nb\n```"},
		{"missing required is appended", "Head {{sha}}", "findings",
			map[string]string{"sha": "abc", "findings": "F"}, "Head abc\n\nF"},
		{"blocks get blank lines around them", "<details>\n  {{suggestion}}\n</details>", "suggestion",
			map[string]string{"suggestion": "```suggestion\n@x\n```"}, "<details>\n\n```suggestion\n@x\n```\n\n</details>"},
		{"text next to an empty value stays", "Lines: {{lines}}\n{{title}}", "suggestion",
			map[string]string{"title": "T"}, "Lines:\nT"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			allowed := append(slices.Clone(CommentPlaceholders), SummaryPlaceholders...)
			ct, err := compileTemplate("x", tt.tmpl, tt.tmpl, allowed, 10000, tt.required)
			if err != nil {
				t.Fatal(err)
			}
			if got := ct.render(tt.values); got != tt.want {
				t.Errorf("render = %q, want %q", got, tt.want)
			}
		})
	}
}
