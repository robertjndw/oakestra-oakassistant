package forgetest

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

func TestFakeSearchIssues(t *testing.T) {
	f := New("oak[bot]")
	r := forge.Repo{Owner: "acme", Name: "widgets"}
	one := f.AddIssue(r, "dave", "Crash on start", "segfault").Number
	two := f.AddIssue(r, "dave", "saving fails", "a PANIC and a crash").Number
	f.UpdateIssue(r, two, func(is *forge.Issue) { is.State = forge.StateClosed })
	f.AddPull(r, forge.PullRequest{Title: "fix the crash"})
	f.AddIssue(r, "erin", "unrelated", "")
	three := f.AddIssue(r, "erin", "another crash", "").Number

	tests := []struct {
		name  string
		words []string
		limit int
		want  []int
	}{
		{"ranked then newest", []string{"crash", "panic"}, 10, []int{two, three, one}},
		{"limit", []string{"crash"}, 1, []int{three}},
		{"repeated words count once", []string{"crash", "CRASH"}, 10, []int{three, two, one}},
		{"no words", []string{" "}, 10, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := f.SearchIssues(t.Context(), r, tt.words, tt.limit)
			if err != nil {
				t.Fatal(err)
			}
			var nums []int
			for _, is := range got {
				nums = append(nums, is.Number)
			}
			if !slices.Equal(nums, tt.want) {
				t.Errorf("SearchIssues(%q) = %v, want %v", tt.words, nums, tt.want)
			}
		})
	}
	boom := errors.New("boom")
	f.FailNext("SearchIssues", boom)
	if _, err := f.SearchIssues(t.Context(), r, []string{"crash"}, 5); !errors.Is(err, boom) {
		t.Errorf("injected failure = %v", err)
	}
}

func TestFakeLabelEvents(t *testing.T) {
	f := New("oak[bot]")
	r := forge.Repo{Owner: "acme", Name: "widgets"}
	n := f.AddIssue(r, "dave", "it breaks", "").Number
	pr := f.AddPull(r, forge.PullRequest{Title: "a pull"}).Number
	ctx := t.Context()

	f.AddLabelAs(r, n, "erin", "bug")
	f.AddLabelAs(r, n, "erin", "bug")
	if err := f.AddLabels(ctx, r, forge.IssueSubject(n), []string{"needs-info", "bug"}); err != nil {
		t.Fatal(err)
	}
	if err := f.RemoveLabel(ctx, r, forge.IssueSubject(n), "bug"); err != nil {
		t.Fatal(err)
	}
	if err := f.RemoveLabel(ctx, r, forge.IssueSubject(n), "bug"); err != nil {
		t.Fatal(err)
	}
	if err := f.AddLabels(ctx, r, forge.PullSubject(pr), []string{"docs"}); err != nil {
		t.Fatal(err)
	}
	f.RemoveLabelAs(r, n, "erin", "needs-info")
	f.UpdateIssue(r, n, func(is *forge.Issue) { is.Title = "it breaks badly" })

	evs, err := f.ListLabelEvents(ctx, r, 0)
	if err != nil {
		t.Fatal(err)
	}
	type ev struct {
		label, actor string
		added        bool
	}
	var got []ev
	for i, x := range evs {
		if x.Issue != n || x.Title != "it breaks badly" || (i > 0 && x.At.After(evs[i-1].At)) {
			t.Errorf("event %d = %+v", i, x)
		}
		got = append(got, ev{x.Label, x.Actor, x.Added})
	}
	want := []ev{{"needs-info", "erin", false}, {"bug", "oak[bot]", false}, {"needs-info", "oak[bot]", true}, {"bug", "erin", true}}
	if !slices.Equal(got, want) {
		t.Fatalf("ListLabelEvents = %+v, want %+v", got, want)
	}
	if two, err := f.ListLabelEvents(ctx, r, 2); err != nil || len(two) != 2 || two[1].Label != "bug" {
		t.Fatalf("limit 2 = %+v, %v", two, err)
	}
}

func TestIssueLabelEventsAndOutcomeFields(t *testing.T) {
	f := New("oak[bot]")
	r := forge.Repo{Owner: "acme", Name: "widgets"}
	f.AddRepo(r)
	ctx := t.Context()
	n := f.AddIssue(r, "dave", "it breaks", "").Number
	other := f.AddIssue(r, "dave", "other", "").Number
	pr := f.AddPull(r, forge.PullRequest{Title: "p"}).Number
	f.AddLabelAs(r, n, "erin", "bug")
	f.AddLabelAs(r, other, "erin", "docs")
	f.RemoveLabelAs(r, n, "erin", "bug")

	evs, err := f.IssueLabelEvents(ctx, r, n)
	if err != nil || len(evs) != 2 || !evs[0].Added || evs[1].Added || evs[0].Title != "it breaks" || evs[1].At.Before(evs[0].At) {
		t.Fatalf("IssueLabelEvents = %+v, %v", evs, err)
	}
	for _, num := range []int{pr, 999} {
		if _, err := f.IssueLabelEvents(ctx, r, num); !errors.Is(err, forge.ErrNotFound) {
			t.Errorf("#%d: err = %v", num, err)
		}
	}
	f.FailNext("IssueLabelEvents", forge.ErrUnauthorized)
	if _, err := f.IssueLabelEvents(ctx, r, n); err == nil {
		t.Error("FailNext did not fail the call")
	}

	f.UpdateIssue(r, n, func(is *forge.Issue) { is.State, is.StateReason = forge.StateClosed, forge.StateReasonDuplicate })
	is, err := f.GetIssue(ctx, r, n)
	if err != nil || is.StateReason != forge.StateReasonDuplicate {
		t.Fatalf("GetIssue = %+v, %v", is, err)
	}
	c := f.AddComment(r, forge.IssueSubject(n), "oak[bot]", "hi")
	f.SetCommentReactions(r, c.ID, forge.Reactions{Up: 2, Down: 1})
	cs, err := f.ListSubjectComments(ctx, r, forge.IssueSubject(n))
	if err != nil || len(cs) != 1 || cs[0].Reactions != (forge.Reactions{Up: 2, Down: 1}) {
		t.Fatalf("comments = %+v, %v", cs, err)
	}
}

func TestFakeCreateIssueRefusals(t *testing.T) {
	f := New("oak[bot]")
	r := forge.Repo{Owner: "acme", Name: "widgets"}
	n := forge.NewIssue{Title: "t", Marker: "oakassistant:x"}
	f.DisableIssues(r, true)
	if _, err := f.CreateIssue(t.Context(), r, n); !errors.Is(err, forge.ErrForbidden) {
		t.Errorf("issues disabled: %v, want forge.ErrForbidden", err)
	}
	f.DisableIssues(r, false)
	f.FailNext("CreateIssue", &forge.RateLimitError{})
	if _, err := f.CreateIssue(t.Context(), r, n); err == nil {
		t.Error("an injected failure did not reach CreateIssue")
	}
	if _, err := f.CreateIssue(t.Context(), r, n); err != nil {
		t.Errorf("after the failure: %v", err)
	}
}

func TestSplitReviewComments(t *testing.T) {
	lines := forge.ChangedLines(forge.Diff{Files: []forge.FilePatch{{Path: "a.go", Patch: "@@ -1,1 +1,2 @@\n x\n+y\n@@ -8,1 +9,2 @@\n p\n+q"}}})
	tests := []struct {
		name   string
		in     forge.ReviewComment
		inline bool
		start  int
	}{
		{"on line", forge.ReviewComment{Path: "./a.go", Line: 2, Body: " on line "}, true, 0},
		{"off diff", forge.ReviewComment{Path: "a.go", Line: 8, Body: "off diff"}, false, 0},
		{"whole file", forge.ReviewComment{Path: "b.go", Body: "file"}, false, 0},
		{"range in hunk", forge.ReviewComment{Path: "a.go", StartLine: 1, Line: 2, Body: "r"}, true, 1},
		{"range across hunks", forge.ReviewComment{Path: "a.go", StartLine: 2, Line: 9, Body: "r"}, false, 2},
		{"range start off diff", forge.ReviewComment{Path: "a.go", StartLine: 5, Line: 9, Body: "r"}, false, 5},
		{"start not before line", forge.ReviewComment{Path: "a.go", StartLine: 2, Line: 2, Body: "r"}, true, 0},
		{"start after line", forge.ReviewComment{Path: "a.go", StartLine: 7, Line: 2, Body: "r"}, true, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inline, folded := splitReviewComments([]forge.ReviewComment{tt.in}, lines)
			got := folded
			if tt.inline {
				got = inline
			}
			if len(got) != 1 || len(inline)+len(folded) != 1 {
				t.Fatalf("inline %+v folded %+v", inline, folded)
			}
			if c := got[0]; c.StartLine != tt.start || c.Path != forge.CleanPath(tt.in.Path) || c.Body != strings.TrimSpace(tt.in.Body) {
				t.Errorf("comment = %+v", c)
			}
		})
	}
	if inline, folded := splitReviewComments([]forge.ReviewComment{{Path: "a.go", Line: 1, Body: "  "}}, lines); len(inline)+len(folded) != 0 {
		t.Error("empty comment kept")
	}
}
