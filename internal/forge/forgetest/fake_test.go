package forgetest

import (
	"errors"
	"slices"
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
