package triageplan

import (
	"slices"
	"strconv"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

func TestSearchWords(t *testing.T) {
	tests := []struct {
		title string
		want  []string
	}{
		{"Scheduler doesn't place jobs when node restarts", []string{"scheduler", "place", "jobs", "node", "restarts"}},
		{"Bug: error in the UI", nil},
		{"Crash, crash, CRASH in oak-cli v2", []string{"crash", "oak", "cli"}},
		{"one two three four five six seven eight nine", []string{"one", "two", "three", "four", "five", "six"}},
		{"Überlauf im Planer", []string{"überlauf", "planer"}},
		{"", nil},
	}
	for _, tt := range tests {
		if got := searchWords(tt.title); !slices.Equal(got, tt.want) {
			t.Errorf("searchWords(%q) = %q, want %q", tt.title, got, tt.want)
		}
	}
}

func TestDuplicateHints(t *testing.T) {
	is := func(n int, state forge.State) forge.Issue {
		return forge.Issue{Number: n, Title: "t" + strconv.Itoa(n), State: state}
	}
	matches := []forge.Issue{is(7, forge.StateClosed), is(5, forge.StateOpen), is(9, forge.StateOpen)}
	recent := []forge.Issue{is(9, forge.StateOpen), is(8, forge.StateOpen), is(5, forge.StateOpen), is(3, forge.StateOpen)}
	got := duplicateHints(9, matches, recent)
	want := []featurekit.IssueRef{{Number: 7, Title: "t7", Closed: true}, {Number: 5, Title: "t5"}, {Number: 8, Title: "t8"}, {Number: 3, Title: "t3"}}
	if !slices.Equal(got, want) {
		t.Errorf("hints = %+v, want %+v", got, want)
	}
	if got := duplicateHints(1, nil, nil); len(got) != 0 {
		t.Errorf("no issues gave %+v", got)
	}
}

func TestLabelHistory(t *testing.T) {
	type ev struct {
		issue  int
		label  string
		added  bool
		person bool
	}
	eligible := map[string]forge.Label{"bug": {Name: "bug"}, "area/jobs": {Name: "Area/Jobs"}, "docs": {Name: "docs"}}
	type example struct {
		n      int
		labels []string
	}
	type correction struct {
		n     int
		label string
	}
	tests := []struct {
		name        string
		events      []ev // oldest first
		examples    []example
		corrections []correction
	}{
		{"person adds", []ev{{1, "bug", true, true}}, []example{{1, []string{"bug"}}}, nil},
		{"bot adds", []ev{{1, "bug", true, false}}, nil, nil},
		{"bot adds, person removes", []ev{{1, "bug", true, false}, {1, "bug", false, true}}, nil, []correction{{1, "bug"}}},
		{"bot adds, person removes, person puts it back", []ev{{1, "bug", true, false}, {1, "bug", false, true}, {1, "bug", true, true}},
			[]example{{1, []string{"bug"}}}, nil},
		{"bot adds, person removes, bot adds again", []ev{{1, "bug", true, false}, {1, "bug", false, true}, {1, "bug", true, false}}, nil, nil},
		{"person adds then removes", []ev{{1, "docs", true, true}, {1, "docs", false, true}}, nil, nil},
		{"person removes a label the bot set before the window", []ev{{1, "docs", false, true}}, nil, nil},
		{"the subject is left out", []ev{{42, "bug", true, true}, {42, "docs", true, false}, {42, "docs", false, true}}, nil, nil},
		{"ineligible labels are left out", []ev{{1, "wontfix", true, true}, {2, "wontfix", true, false}, {2, "wontfix", false, true}}, nil, nil},
		{"the repository's spelling", []ev{{1, "AREA/JOBS", true, true}, {2, "Bug", true, false}, {2, "bug", false, true}},
			[]example{{1, []string{"Area/Jobs"}}}, []correction{{2, "bug"}}},
		{"grouped per issue, newest first", []ev{{1, "bug", true, true}, {2, "docs", true, true}, {1, "Area/Jobs", true, true},
			{3, "bug", true, false}, {4, "docs", true, false}, {3, "bug", false, true}, {4, "docs", false, true}},
			[]example{{1, []string{"Area/Jobs", "bug"}}, {2, []string{"docs"}}}, []correction{{4, "docs"}, {3, "bug"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var events []forge.LabelEvent
			for _, e := range slices.Backward(tt.events) {
				actor := bot
				if e.person {
					actor = "maintainer"
				}
				events = append(events, forge.LabelEvent{Issue: e.issue, Title: "issue " + strconv.Itoa(e.issue), Label: e.label, Added: e.added, Actor: actor})
			}
			ex, co := labelHistory(events, 42, bot, eligible)
			var gotEx []example
			for _, e := range ex {
				if e.Title != "issue "+strconv.Itoa(e.Number) {
					t.Errorf("example title %q", e.Title)
				}
				gotEx = append(gotEx, example{e.Number, e.Labels})
			}
			var gotCo []correction
			for _, c := range co {
				gotCo = append(gotCo, correction{c.Number, c.Label})
			}
			if !slices.EqualFunc(gotEx, tt.examples, func(a, b example) bool { return a.n == b.n && slices.Equal(a.labels, b.labels) }) {
				t.Errorf("examples = %+v, want %+v", gotEx, tt.examples)
			}
			if !slices.Equal(gotCo, tt.corrections) {
				t.Errorf("corrections = %+v, want %+v", gotCo, tt.corrections)
			}
		})
	}
}

func TestLabelHistoryCaps(t *testing.T) {
	var events []forge.LabelEvent
	// A deleted account's add is no bot add, so a person removing it is no
	// correction.
	ghost := []forge.LabelEvent{{Issue: 7, Label: "bug", Added: false, Actor: "maintainer"}, {Issue: 7, Label: "bug", Added: true}}
	if ex, co := labelHistory(ghost, 0, bot, map[string]forge.Label{"bug": {Name: "bug"}}); len(ex) != 0 || len(co) != 0 {
		t.Errorf("deleted actor: examples %v, corrections %v", ex, co)
	}

	for n := 1; n <= 30; n++ {
		events = append(events, forge.LabelEvent{Issue: n, Label: "bug", Added: true, Actor: "maintainer"},
			forge.LabelEvent{Issue: 100 + n, Label: "bug", Added: true, Actor: bot},
			forge.LabelEvent{Issue: 100 + n, Label: "bug", Added: false, Actor: "maintainer"})
	}
	slices.Reverse(events)
	ex, co := labelHistory(events, 0, bot, map[string]forge.Label{"bug": {Name: "bug"}})
	if len(ex) != featurekit.MaxTriageExamples || len(co) != featurekit.MaxTriageCorrections {
		t.Fatalf("examples %d, corrections %d", len(ex), len(co))
	}
	if ex[0].Number != 30 || co[0].Number != 130 {
		t.Errorf("newest example #%d, newest correction #%d", ex[0].Number, co[0].Number)
	}
}

const bot = "oak-bot[bot]"
