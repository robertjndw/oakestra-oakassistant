package triageplan

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// The statistics page adds up every checked triage: labels set, kept or
// removed in apply mode, suggested and adopted or ignored in suggest mode,
// per label and per depth. Gone issues and unreadable outcomes count for
// nothing.
func TestSummarizeOutcomes(t *testing.T) {
	enc := func(o Outcome) json.RawMessage {
		raw, err := json.Marshal(o)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	apply := Outcome{Depth: "fast", Mode: "apply",
		Labels:   []LabelOutcome{{Name: "bug", State: LabelKept}, {Name: "area/ui", State: LabelRemoved}},
		Missed:   []string{"area/jobs"},
		Assignee: FieldKept, IssueType: FieldChanged, Duplicates: 1, ClosedAsDuplicate: true,
		Reactions: forge.Reactions{Up: 1}}
	suggest := Outcome{Depth: "thorough", Mode: "suggest",
		Labels:   []LabelOutcome{{Name: "Bug", State: LabelAdopted}, {Name: "docs", State: LabelIgnored}, {Name: "area/ui", State: LabelIgnored}},
		Missed:   []string{},
		Assignee: FieldChanged, Reactions: forge.Reactions{Down: 1}}
	for _, tt := range []struct {
		name     string
		outcomes []json.RawMessage
		want     string
	}{
		{"none", nil, `null`},
		{"only gone", []json.RawMessage{json.RawMessage(`{"gone":true}`)}, `null`},
		{"mixed", []json.RawMessage{enc(apply), json.RawMessage(`{"gone":true}`), json.RawMessage(`not json`), enc(suggest)}, `{
			"jobs": 2,
			"labels": {"set": 2, "kept": 1, "removed": 1, "suggested": 3, "adopted": 1, "ignored": 2, "missed": 1},
			"per_label": [
				{"name": "area/ui", "set": 1, "kept": 0, "removed": 1, "suggested": 1, "adopted": 0, "ignored": 1, "missed": 0},
				{"name": "area/jobs", "set": 0, "kept": 0, "removed": 0, "suggested": 0, "adopted": 0, "ignored": 0, "missed": 1},
				{"name": "docs", "set": 0, "kept": 0, "removed": 0, "suggested": 1, "adopted": 0, "ignored": 1, "missed": 0},
				{"name": "bug", "set": 1, "kept": 1, "removed": 0, "suggested": 1, "adopted": 1, "ignored": 0, "missed": 0}
			],
			"assignee": {"set": 2, "kept": 1, "changed": 1},
			"issue_type": {"set": 1, "kept": 0, "changed": 1},
			"duplicates": {"jobs_with_duplicates": 1, "closed_as_duplicate": 1},
			"reactions": {"up": 1, "down": 1},
			"by_depth": {
				"fast": {"jobs": 1, "labels": {"set": 2, "kept": 1, "removed": 1, "suggested": 0, "adopted": 0, "ignored": 0, "missed": 1}},
				"thorough": {"jobs": 1, "labels": {"set": 0, "kept": 0, "removed": 0, "suggested": 3, "adopted": 1, "ignored": 2, "missed": 0}}
			}
		}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := SummarizeOutcomes(tt.outcomes)
			if err != nil {
				t.Fatal(err)
			}
			var got, want any
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tt.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("summary = %s", raw)
			}
		})
	}
}

// The per label list keeps the labels people disagreed with most first and
// is cut at MaxPerLabel, so a repository with many labels stays readable.
func TestSummarizeOutcomesCapsPerLabel(t *testing.T) {
	var o Outcome
	for i := range 30 {
		o.Labels = append(o.Labels, LabelOutcome{Name: string(rune('a' + i)), State: LabelKept})
	}
	o.Labels = append(o.Labels, LabelOutcome{Name: "zz", State: LabelRemoved})
	raw, _ := json.Marshal(o)
	s, ok := Summarize([]json.RawMessage{raw})
	if !ok || len(s.PerLabel) != MaxPerLabel || s.PerLabel[0].Name != "zz" || s.PerLabel[1].Name != "a" {
		t.Fatalf("per_label = %+v", s.PerLabel)
	}
}

// Assignee candidates are ranked by CODEOWNERS of the suspected paths first,
// then by what the model said, in the forge's spelling of the login; anyone
// who cannot be assigned, the assistant included, is dropped.
func TestRank(t *testing.T) {
	const bot = "oak-bot[bot]"
	co := forge.ParseCodeowners("* @carol\n/api/ @dan @erin\n")
	users := []forge.User{{Login: "Alice"}, {Login: "carol"}, {Login: "dan"}, {Login: "erin"}, {Login: bot}}
	cands := []featurekit.AssigneeCandidate{
		{Login: "alice", Reason: featurekit.ReasonRecentAuthor},
		{Login: "erin", Reason: featurekit.ReasonAreaExpert},
		{Login: "ghost", Reason: featurekit.ReasonOther},
		{Login: bot, Reason: featurekit.ReasonOther},
	}
	ranked, dropped := Rank(cands, []string{"api/v1.go", "main.go"}, co, users, bot)
	var logins []string
	for _, c := range ranked {
		logins = append(logins, c.Login+":"+c.Reason)
	}
	want := []string{"erin:codeowner", "dan:codeowner", "carol:codeowner", "Alice:recent_author"}
	if !slices.Equal(logins, want) {
		t.Errorf("ranked = %v, want %v", logins, want)
	}
	if !slices.Equal(dropped, []string{"ghost", bot}) {
		t.Errorf("dropped = %v", dropped)
	}
	again, _ := Rank(cands, []string{"api/v1.go", "main.go"}, co, users, bot)
	if !slices.Equal(again, ranked) {
		t.Error("ranking is not deterministic")
	}
}
