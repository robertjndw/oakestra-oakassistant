package forge

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestParseRepo(t *testing.T) {
	tests := []struct {
		in      string
		want    Repo
		wantErr bool
	}{
		{"acme/widgets", Repo{"acme", "widgets"}, false},
		{" /acme/widgets.go/ ", Repo{"acme", "widgets.go"}, false},
		{"group/sub/project", Repo{"group/sub", "project"}, false},
		{"widgets", Repo{}, true},
		{"/widgets", Repo{}, true},
		{"acme/..", Repo{}, true},
		{"acme/wid gets", Repo{}, true},
		{"acme/w?x", Repo{}, true},
	}
	for _, tt := range tests {
		got, err := ParseRepo(tt.in)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("ParseRepo(%q) = %+v, %v; want %+v, err %v", tt.in, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestParseCommand(t *testing.T) {
	tests := []struct {
		name, body string
		want       Command
		ok         bool
	}{
		{"plain", "/oak review", Command{Name: "review"}, true},
		{"args and case", "/OAK Triage, please now", Command{Name: "triage", Args: "please now"}, true},
		{"later line", "Thanks!\n\n/oak enrich\nmore", Command{Name: "enrich"}, true},
		{"bare trigger", "/oak", Command{}, true},
		{"inside url", "see https://x.test/oak review", Command{}, false},
		{"mid sentence", "please /oak review", Command{}, false},
		{"quoted", "> /oak review", Command{}, false},
		{"fenced", "```\n/oak review\n```", Command{}, false},
		{"longer word", "/oakreview", Command{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseCommand(tt.body, "")
			if ok != tt.ok || got != tt.want {
				t.Fatalf("ParseCommand = %+v, %v; want %+v, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestParseCommandFor(t *testing.T) {
	tests := []struct {
		name, body, handle string
		want               Command
		ok                 bool
	}{
		{"trigger still works", "/oak review", "OakAssistant", Command{Name: "review"}, true},
		{"mention", "@OakAssistant review", "OakAssistant", Command{Name: "review"}, true},
		{"mention in any case, with a comma", "@oakassistant, triage thorough", "OakAssistant", Command{Name: "triage", Args: "thorough"}, true},
		{"mention with a colon", "@OakAssistant: enrich", "OakAssistant", Command{Name: "enrich"}, true},
		{"mention on a later line", "Looks odd.\n@OakAssistant review", "OakAssistant", Command{Name: "review"}, true},
		{"mention mid sentence", "thanks @OakAssistant review", "OakAssistant", Command{}, false},
		{"quoted mention", "> @OakAssistant review", "OakAssistant", Command{}, false},
		{"longer login", "@OakAssistantBot review", "OakAssistant", Command{}, false},
		{"no handle", "@OakAssistant review", "", Command{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseCommandFor(tt.body, "", tt.handle)
			if ok != tt.ok || got != tt.want {
				t.Fatalf("ParseCommandFor = %+v, %v; want %+v, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestDiffLines(t *testing.T) {
	whole := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,3 +1,4 @@\n x\n-y\n+y2\n+++z\n w\n@@ -10,2 +11,2 @@\n p\n-q\n+r\n" +
		"diff --git a/gone.go b/gone.go\n--- a/gone.go\n+++ /dev/null\n@@ -1 +0,0 @@\n-old\n" +
		"diff --git a/n.go b/n.go\n+++ b/n.go\n@@ -0,0 +5 @@\n+new\n"
	out := map[string]map[int]int{}
	DiffLines(whole, "", out)
	want := map[string]map[int]int{"a.go": {1: 1, 2: 1, 3: 1, 4: 1, 11: 2, 12: 2}, "n.go": {5: 1}}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("lines = %v, want %v", out, want)
	}
}

func TestRangeInHunk(t *testing.T) {
	lines := ChangedLines(Diff{Files: []FilePatch{{Path: "a.go", Patch: "@@ -1,2 +1,3 @@\n a\n+b\n c\n@@ -9,2 +10,3 @@\n x\n+y\n z"}}})
	tests := []struct {
		path       string
		start, end int
		want       bool
	}{
		{"a.go", 1, 3, true},
		{"a.go", 10, 12, true},
		{"a.go", 2, 11, false},
		{"a.go", 3, 3, false},
		{"a.go", 3, 1, false},
		{"a.go", 0, 2, false},
		{"a.go", 4, 10, false},
		{"b.go", 1, 3, false},
	}
	for _, tt := range tests {
		if got := RangeInHunk(lines, tt.path, tt.start, tt.end); got != tt.want {
			t.Errorf("RangeInHunk(%s, %d, %d) = %v, want %v", tt.path, tt.start, tt.end, got, tt.want)
		}
	}
}

func TestSplitReviewComments(t *testing.T) {
	lines := ChangedLines(Diff{Files: []FilePatch{{Path: "a.go", Patch: "@@ -1,1 +1,2 @@\n x\n+y\n@@ -8,1 +9,2 @@\n p\n+q"}}})
	tests := []struct {
		name   string
		in     ReviewComment
		inline bool
		start  int
	}{
		{"on line", ReviewComment{Path: "./a.go", Line: 2, Body: " on line "}, true, 0},
		{"off diff", ReviewComment{Path: "a.go", Line: 8, Body: "off diff"}, false, 0},
		{"whole file", ReviewComment{Path: "b.go", Body: "file"}, false, 0},
		{"range in hunk", ReviewComment{Path: "a.go", StartLine: 1, Line: 2, Body: "r"}, true, 1},
		{"range across hunks", ReviewComment{Path: "a.go", StartLine: 2, Line: 9, Body: "r"}, false, 2},
		{"range start off diff", ReviewComment{Path: "a.go", StartLine: 5, Line: 9, Body: "r"}, false, 5},
		{"start not before line", ReviewComment{Path: "a.go", StartLine: 2, Line: 2, Body: "r"}, true, 0},
		{"start after line", ReviewComment{Path: "a.go", StartLine: 7, Line: 2, Body: "r"}, true, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inline, folded := SplitReviewComments([]ReviewComment{tt.in}, lines)
			got := folded
			if tt.inline {
				got = inline
			}
			if len(got) != 1 || len(inline)+len(folded) != 1 {
				t.Fatalf("inline %+v folded %+v", inline, folded)
			}
			if c := got[0]; c.StartLine != tt.start || c.Path != CleanPath(tt.in.Path) || c.Body != strings.TrimSpace(tt.in.Body) {
				t.Errorf("comment = %+v", c)
			}
		})
	}
	if inline, folded := SplitReviewComments([]ReviewComment{{Path: "a.go", Line: 1, Body: "  "}}, lines); len(inline)+len(folded) != 0 {
		t.Error("empty comment kept")
	}
}

func TestReviewBody(t *testing.T) {
	folded := []ReviewComment{{Path: "a.go", Line: 9, Body: "off diff"}, {Path: "b.go", Body: "file"},
		{Path: "a.go", StartLine: 2, Line: 9, Body: "range"}, {Body: "general"}}
	body := ReviewBody("Summary", folded, " <!-- m --> ")
	want := "Summary\n\nCould not be placed on a line:\n- `a.go:9`: off diff\n- `b.go`: file\n- `a.go:2-9`: range\n- general\n\n<!-- m -->"
	if body != want {
		t.Fatalf("body = %q, want %q", body, want)
	}
	if ReviewBody("  only  ", nil, "") != "only" {
		t.Fatal("body without folded notes changed")
	}
	if got := ReviewBody("", nil, "<!-- m -->"); got != "<!-- m -->" {
		t.Fatalf("footer only = %q", got)
	}

	long := ReviewBody(strings.Repeat("é", MaxReviewBodyRunes), []ReviewComment{{Path: "a.go", Body: "x"}}, "<!-- m -->")
	head, ok := strings.CutSuffix(long, "\n\n<!-- m -->")
	if !ok || utf8.RuneCountInString(head) > MaxReviewBodyRunes || !strings.HasSuffix(head, "[review shortened to fit the forge's size limit]") {
		t.Fatalf("long body: %d runes, ends %q", utf8.RuneCountInString(head), long[len(long)-80:])
	}
	if exact := strings.Repeat("x", MaxReviewBodyRunes); ReviewBody(exact, nil, "") != exact {
		t.Fatal("body at the limit was shortened")
	}
}

func TestReviewBodyPathsStayCode(t *testing.T) {
	tests := []struct {
		path string
		line int
		want string
	}{
		{"a`b.go", 3, "- ``a`b.go:3``: x"},
		{"a.go` @octocat `", 0, "- `` a.go` @octocat ` ``: x"},
		{"a.go\n\n## Injected\n@octocat", 0, "- `a.go ## Injected @octocat`: x"},
		{"a\u2028b.go", 0, "- `a b.go`: x"},
		{"<!-- oakassistant:pr_review:abc -->", 0, "- `<\u200b!-- oakassistant:pr_review:abc -->`: x"},
	}
	for _, tt := range tests {
		body := ReviewBody("", []ReviewComment{{Path: tt.path, Line: tt.line, Body: "x"}}, "")
		if got := strings.TrimPrefix(body, "Could not be placed on a line:\n"); got != tt.want {
			t.Errorf("ReviewBody(path %q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

func TestMarker(t *testing.T) {
	for _, m := range []string{"oakassistant:pr_review", "a/b.c-d"} {
		if err := ValidMarker(m); err != nil {
			t.Errorf("ValidMarker(%q) = %v", m, err)
		}
	}
	for _, m := range []string{"", "a -->", "a--b", "a b", strings.Repeat("x", 101)} {
		if ValidMarker(m) == nil {
			t.Errorf("ValidMarker(%q) accepted", m)
		}
	}
	body := WithMarker("oakassistant:x", "hello")
	if !HasMarker(body, "oakassistant:x") || HasMarker(body, "oakassistant:y") || !strings.HasSuffix(body, "\nhello") {
		t.Fatalf("body = %q", body)
	}
}

func TestTriggerID(t *testing.T) {
	at := time.UnixMilli(1_700_000_000_000)
	pull := &PullRequest{HeadSHA: "abc"}
	tests := []struct {
		ev   Event
		want string
	}{
		{Event{Kind: EventPullHeadChanged, Pull: pull, At: at}, "pull_head_changed:abc"},
		{Event{Kind: EventCommentCreated, Comment: &Comment{ID: 7}, At: at}, "comment_created:7"},
		{Event{Kind: EventIssueOpened, Issue: &Issue{}, At: at}, "issue_opened:1700000000000"},
		{Event{Kind: EventPullUpdated, Pull: pull, At: at}, "pull_updated:1700000000000"},
	}
	for _, tt := range tests {
		if got := tt.ev.TriggerID(); got != tt.want {
			t.Errorf("TriggerID = %q, want %q", got, tt.want)
		}
	}
}

func TestValidFilePath(t *testing.T) {
	for _, p := range []string{"a.txt", "dir/sub/file.go", ".github/workflows/ci.yml", "a..b", ".gitignore", "x/.gitkeep"} {
		if err := ValidFilePath(p); err != nil {
			t.Errorf("ValidFilePath(%q) = %v, want nil", p, err)
		}
	}
	for _, p := range []string{"", "/etc/passwd", "../x", "a/../b", "a/./b", "a//b", "a/", ".git", "sub/.Git/config",
		`a\b`, "a\x00b", "a\nb"} {
		if err := ValidFilePath(p); !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidFilePath(%q) = %v, want ErrInvalid", p, err)
		}
	}
}

func TestValidBranchName(t *testing.T) {
	for _, b := range []string{"main", "oakassistant/issue-7", "feature_x.y"} {
		if err := ValidBranchName(b); err != nil {
			t.Errorf("ValidBranchName(%q) = %v, want nil", b, err)
		}
	}
	for _, b := range []string{"", "-x", "/x", "x/", "a..b", "a//b", "a@{1}", "@", "x.lock", "x.", "a b", "a~1", "a^", "a:b",
		"a?", "a*", "a[", `a\b`, "a/.hidden"} {
		if err := ValidBranchName(b); !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidBranchName(%q) = %v, want ErrInvalid", b, err)
		}
	}
}

func TestNewCommitValidate(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	ok := NewCommit{Branch: "fix", ParentSHA: sha, Message: "m", Files: []FileChange{{Path: "a", Mode: ModeFile}, {Path: "b", Deleted: true}}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("Validate = %v", err)
	}
	bad := map[string]func(c *NewCommit){
		"short parent": func(c *NewCommit) { c.ParentSHA = "abc" },
		"no message":   func(c *NewCommit) { c.Message = " " },
		"no files":     func(c *NewCommit) { c.Files = nil },
		"same path":    func(c *NewCommit) { c.Files = append(c.Files, FileChange{Path: "a", Mode: ModeFile}) },
		"symlink":      func(c *NewCommit) { c.Files[0].Mode = "120000" },
		"too many":     func(c *NewCommit) { c.Files = make([]FileChange, MaxCommitFiles+1) },
	}
	for name, change := range bad {
		c := ok
		c.Files = append([]FileChange{}, ok.Files...)
		change(&c)
		if err := c.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Validate = %v, want ErrInvalid", name, err)
		}
	}
}
