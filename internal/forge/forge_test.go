package forge

import (
	"strings"
	"testing"
	"time"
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

func TestDiffLines(t *testing.T) {
	whole := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,3 +1,4 @@\n x\n-y\n+y2\n+++z\n w\n" +
		"diff --git a/gone.go b/gone.go\n--- a/gone.go\n+++ /dev/null\n@@ -1 +0,0 @@\n-old\n" +
		"diff --git a/n.go b/n.go\n+++ b/n.go\n@@ -0,0 +5 @@\n+new\n"
	out := map[string]map[int]bool{}
	DiffLines(whole, "", out)
	want := map[string][]int{"a.go": {1, 2, 3, 4}, "n.go": {5}}
	if len(out) != len(want) {
		t.Fatalf("files = %v", out)
	}
	for f, lines := range want {
		if len(out[f]) != len(lines) {
			t.Errorf("%s lines = %v, want %v", f, out[f], lines)
		}
		for _, l := range lines {
			if !out[f][l] {
				t.Errorf("%s:%d missing", f, l)
			}
		}
	}
}

func TestSplitReviewComments(t *testing.T) {
	lines := ChangedLines(Diff{Files: []FilePatch{{Path: "a.go", Patch: "@@ -1,1 +1,2 @@\n x\n+y"}}})
	inline, folded := SplitReviewComments([]ReviewComment{
		{Path: "./a.go", Line: 2, Body: " on line "},
		{Path: "a.go", Line: 9, Body: "off diff"},
		{Path: "b.go", Body: "file"},
		{Path: "a.go", Line: 1, Body: "  "},
	}, lines)
	if len(inline) != 1 || inline[0].Path != "a.go" || inline[0].Body != "on line" || len(folded) != 2 {
		t.Fatalf("inline %+v folded %+v", inline, folded)
	}
	body := ReviewBody("Summary", folded)
	if !strings.HasPrefix(body, "Summary\n\nOther notes:") || !strings.Contains(body, "`a.go:9`: off diff") || !strings.Contains(body, "`b.go`: file") {
		t.Fatalf("body = %q", body)
	}
	if ReviewBody("  only  ", nil) != "only" {
		t.Fatal("body without folded notes changed")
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
		body := ReviewBody("", []ReviewComment{{Path: tt.path, Line: tt.line, Body: "x"}})
		if got := strings.TrimPrefix(body, "Other notes:\n"); got != tt.want {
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
