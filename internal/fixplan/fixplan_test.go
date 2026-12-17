package fixplan

import (
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

func TestFinalAndDone(t *testing.T) {
	for _, tt := range []struct {
		line        string
		final, done bool
	}{
		{StatusApproved("maint"), false, false},
		{StatusOpened(2), false, false},
		{StatusHandedOver(2, 5), false, false},
		{StatusStopped("", "maint", 0), true, false},
		{StatusStopped("", "maint", 2), true, false},
		{StatusFailed("", "It broke."), true, false},
		{StatusNoPlan("", "It broke.", false), true, false},
		{StatusNoPlan("", "It broke.", true), true, false},
		{StatusExpired("", 14), true, false},
		{StatusMerged(2), true, true},
		{StatusClosed("", 2), true, true},
		{"#2 is great", false, false},
	} {
		if Final(tt.line) != tt.final || Done(tt.line) != tt.done {
			t.Errorf("%q: final %v done %v", tt.line, Final(tt.line), Done(tt.line))
		}
	}
}

func TestWithStatus(t *testing.T) {
	p := featurekit.FixPlan{Summary: "Do it.", Steps: []featurekit.FixStep{{Path: "a.go", Change: "x"}}}
	body := forge.WithMarker(Marker, PlanComment(p, "footer"))
	got, ok := WithStatus(body, StatusOpened(2))
	if !ok || got != PlanComment(p, StatusOpened(2)) || LastLine(got) != "Opened #2." {
		t.Errorf("WithStatus = %q, %v", got, ok)
	}
	if _, ok := WithStatus(forge.WithMarker(Marker, NoPlanComment("", "No idea.")), "x"); ok {
		t.Error("a comment without a plan took a status")
	}
}

func TestCheckChanges(t *testing.T) {
	cs := func(paths ...string) *jobapi.ChangeSet {
		c := &jobapi.ChangeSet{BaseSHA: "b"}
		for _, p := range paths {
			c.Files = append(c.Files, jobapi.FileChange{Path: p, Mode: jobapi.ModeFile, Content: []byte("x")})
		}
		return c
	}
	del := cs("gone.go")
	del.Files[0] = jobapi.FileChange{Path: "gone.go", Deleted: true}
	for _, tt := range []struct {
		name string
		cs   *jobapi.ChangeSet
		base string
		want string
	}{
		{"ok", cs("a.go"), "b", ""},
		{"any base", cs("a.go"), "", ""},
		{"deleted file", del, "b", ""},
		{"nil", nil, "", ReasonNoChange},
		{"wrong base", cs("a.go"), "c", ReasonWrongBase},
		{"protected", cs(".github/x"), "", "The change touches `.github/x`, which is protected in this repository."},
		{"too many", cs("a", "b", "c"), "", "The change touches 3 files, more than the 2 allowed here."},
		{"twice", cs("a", "a"), "", "The change names a path that cannot be committed (`a`)."},
	} {
		files, shown, reason := CheckChanges(tt.cs, tt.base, 2, []string{".github/"})
		if reason != tt.want {
			t.Errorf("%s: reason %q", tt.name, reason)
		}
		if reason == "" && (len(files) != len(tt.cs.Files) || len(shown) != len(files)) {
			t.Errorf("%s: files %+v", tt.name, files)
		}
	}
}

func TestBranchNames(t *testing.T) {
	got := BranchNames(Branch("oakassistant/", 7))
	if len(got) != MaxBranchTries || got[0] != "oakassistant/issue-7" || got[1] != "oakassistant/issue-7-2" || got[8] != "oakassistant/issue-7-9" {
		t.Errorf("names = %v", got)
	}
	if !slices.IsSorted(got[1:]) {
		t.Errorf("names out of order: %v", got)
	}
	if !strings.Contains(ReasonAllBranchesTaken(got), "`oakassistant/issue-7` to `oakassistant/issue-7-9`") {
		t.Error(ReasonAllBranchesTaken(got))
	}
}
