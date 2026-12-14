package features

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

func TestSafeText(t *testing.T) {
	const zw = "@\u200b"
	tests := []struct{ in, want string }{
		{"ping @alice please", "ping " + zw + "alice please"},
		{"@org/team at the start", zw + "org/team at the start"},
		{"mail me at a@b.example", "mail me at a@b.example"},
		{"stray ` then @alice", "stray ` then " + zw + "alice"},
		{"``a`b`` then @alice", "``a`b`` then " + zw + "alice"},
		{"`one` @x `two`", "`one` " + zw + "x `two`"},
		// Code is defused too: each of these looks like code to a naive
		// scanner but renders as text on a forge.
		{"code `@decorator` too", "code `" + zw + "decorator` too"},
		{"```\n@inside\n```\n@outside", "```\n" + zw + "inside\n```\n" + zw + "outside"},
		{"```a`\n@octocat please look", "```a`\n" + zw + "octocat please look"},
		{"text\n    ```\n@octocat please look", "text\n    ```\n" + zw + "octocat please look"},
		{"\\`@octocat`", "\\`" + zw + "octocat`"},
		{"~~~\n```\n@octocat", "~~~\n```\n" + zw + "octocat"},
		{"&#64;octocat and &#x40;hubot and &commat;bob", "&#64;\u200boctocat and &#x40;\u200bhubot and &commat;\u200bbob"},
		{"&#064octocat", "&#064\u200boctocat"},
		{"already " + zw + "alice", "already " + zw + "alice"},
		{"hidden <!-- oakassistant:pr_review --> marker", "hidden <\u200b!-- oakassistant:pr_review --> marker"},
		{"(@bob)", "(" + zw + "bob)"},
	}
	for _, tt := range tests {
		if got := SafeText(tt.in); got != tt.want {
			t.Errorf("SafeText(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestCodeAndClip(t *testing.T) {
	if got := Code("a`b"); got != "``a`b``" {
		t.Errorf("Code = %q", got)
	}
	if got := Code("`x"); got != "`` `x ``" {
		t.Errorf("Code = %q", got)
	}
	if got, cut := Clip("héllo", 3); got != "hél" || !cut {
		t.Errorf("Clip = %q %v", got, cut)
	}
	if got := CodeBlock("a\n```\nb", "sh"); !strings.HasPrefix(got, "````sh\n") || !strings.HasSuffix(got, "\n````") {
		t.Errorf("CodeBlock = %q", got)
	}
}

func TestDecodeOptions(t *testing.T) {
	var o struct {
		N int `json:"n"`
	}
	tests := []struct {
		raw string
		ok  bool
	}{
		{`{}`, true},
		{`{"n":2}`, true},
		{`null`, false},
		{`[]`, false},
		{`{"m":1}`, false},
		{`{"n":"2"}`, false},
		{`{"n":1}{}`, false},
	}
	for _, tt := range tests {
		if err := DecodeOptions(json.RawMessage(tt.raw), &o); (err == nil) != tt.ok {
			t.Errorf("DecodeOptions(%s) = %v, want ok %v", tt.raw, err, tt.ok)
		}
	}
}

func TestCapCommentFollowsTheForgeLimit(t *testing.T) {
	long := strings.Repeat("x", MaxCommentRunes+10)
	tests := []struct {
		name string
		caps forge.Capabilities
		in   string
		keep int
		cut  bool
	}{
		{"default limit", forge.Capabilities{}, long, MaxCommentRunes, true},
		{"forge limit", forge.Capabilities{MaxCommentRunes: 100}, long, 100, true},
		{"short text", forge.Capabilities{MaxCommentRunes: 100}, "short", 5, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CapComment(tt.in, tt.caps)
			body, notice, found := strings.Cut(got, "\n\n[comment shortened")
			if found != tt.cut || len(body) != tt.keep || (found && !strings.HasSuffix(notice, "size limit]")) {
				t.Fatalf("CapComment = %d runes, cut %v", len(body), found)
			}
		})
	}
}
