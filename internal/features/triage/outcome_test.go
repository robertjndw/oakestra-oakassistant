package triage

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
)

func triageResult(t *testing.T, labels []string, dups int, fast bool) json.RawMessage {
	t.Helper()
	r := featurekit.TriageResult{Type: featurekit.TypeBug, Confidence: 0.9, Summary: "s", Labels: labels,
		Duplicates: []featurekit.TriageDuplicate{}, SuspectedArea: []string{}, AssigneeCandidates: []featurekit.AssigneeCandidate{},
		MissingInformation: []string{}}
	for i := range dups {
		r.Duplicates = append(r.Duplicates, featurekit.TriageDuplicate{Number: 100 + i, Reason: "same"})
	}
	if fast {
		r.Decisions = &featurekit.Decisions{Model: "judge", Depth: featurekit.DepthFast}
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestCheckOutcome(t *testing.T) {
	tests := []struct {
		name    string
		mode    features.Mode
		options string
		labels  []string
		dups    int
		fast    bool
		preview features.Preview
		// before runs before the publish, as the bot (set labels) and
		// people; after runs after it.
		before, after func(f *forgetest.Fake, n int)
		want          Outcome
	}{
		{
			name: "apply: kept, removed, missed, kept fields, closed as duplicate", mode: features.ModeApply,
			labels: []string{"bug", "area/jobs"}, dups: 2,
			preview: features.Preview{Labels: []string{"bug", "Area/Jobs"}, Assignees: []string{"alice"}, IssueType: "Bug"},
			before: func(f *forgetest.Fake, n int) {
				if err := f.AddLabels(t.Context(), repoA, forge.IssueSubject(n), []string{"bug", "Area/Jobs"}); err != nil {
					t.Fatal(err)
				}
				f.UpdateIssue(repoA, n, func(i *forge.Issue) { i.Assignees, i.Type = []string{"alice"}, "Bug" })
			},
			after: func(f *forgetest.Fake, n int) {
				f.RemoveLabelAs(repoA, n, "writer", "Area/Jobs")
				f.AddLabelAs(repoA, n, "writer", "docs")
				f.UpdateIssue(repoA, n, func(i *forge.Issue) {
					i.State, i.StateReason = forge.StateClosed, forge.StateReasonDuplicate
				})
			},
			want: Outcome{Depth: "thorough", Mode: "apply",
				Labels:   []LabelOutcome{{"bug", LabelKept}, {"Area/Jobs", LabelRemoved}},
				Missed:   []string{"docs"},
				Assignee: FieldKept, IssueType: FieldKept, Duplicates: 2, ClosedAsDuplicate: true},
		},
		{
			name: "suggest: adopted, ignored, already on, unknown label", mode: features.ModeSuggest,
			labels: []string{"BUG", "wontfix", "docs", "Area/Jobs", "nope"}, fast: true,
			before: func(f *forgetest.Fake, n int) {
				f.AddLabelAs(repoA, n, "alice", "Area/Jobs")
			},
			after: func(f *forgetest.Fake, n int) {
				f.AddLabelAs(repoA, n, "writer", "bug")
				f.AddLabelAs(repoA, n, "writer", "docs")
				f.RemoveLabelAs(repoA, n, "writer", "docs")
			},
			want: Outcome{Depth: "fast", Mode: "suggest",
				Labels: []LabelOutcome{{"bug", LabelAdopted}, {"wontfix", LabelIgnored}, {"docs", LabelIgnored}},
				Missed: []string{}},
		},
		{
			name: "fields changed, bot and unknown actors do not count", mode: features.ModeApply,
			labels:  []string{"bug"},
			preview: features.Preview{Labels: []string{"bug"}, Assignees: []string{"alice"}, IssueType: "Bug"},
			before: func(f *forgetest.Fake, n int) {
				if err := f.AddLabels(t.Context(), repoA, forge.IssueSubject(n), []string{"bug"}); err != nil {
					t.Fatal(err)
				}
			},
			after: func(f *forgetest.Fake, n int) {
				f.AddLabelAs(repoA, n, bot, "docs")
				f.AddLabelAs(repoA, n, "", "wontfix")
				f.UpdateIssue(repoA, n, func(i *forge.Issue) {
					i.Assignees, i.Type = []string{"bob"}, "Task"
					i.State, i.StateReason = forge.StateClosed, forge.StateReasonCompleted
				})
			},
			want: Outcome{Depth: "thorough", Mode: "apply", Labels: []LabelOutcome{{"bug", LabelKept}}, Missed: []string{},
				Assignee: FieldChanged, IssueType: FieldChanged},
		},
		{
			// The marked comment is an earlier triage's: this job left
			// its comment out, so its thumbs are not this job's.
			name: "no comment: an earlier comment's reactions do not count", mode: features.ModeApply,
			labels:  []string{"bug"},
			preview: features.Preview{Labels: []string{"bug"}, NoComment: true},
			before: func(f *forgetest.Fake, n int) {
				if err := f.AddLabels(t.Context(), repoA, forge.IssueSubject(n), []string{"bug"}); err != nil {
					t.Fatal(err)
				}
			},
			want: Outcome{Depth: "thorough", Mode: "apply", Labels: []LabelOutcome{{"bug", LabelKept}}, Missed: []string{}},
		},
		{
			name: "a label triage may not choose is not missed", mode: features.ModeSuggest,
			options: `{"label_denylist":["wontfix"]}`,
			after: func(f *forgetest.Fake, n int) {
				f.AddLabelAs(repoA, n, "writer", "wontfix")
				f.AddLabelAs(repoA, n, "writer", "docs")
			},
			want: Outcome{Depth: "thorough", Mode: "suggest", Labels: []LabelOutcome{}, Missed: []string{"docs"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
			is := f.AddIssue(repoA, "alice", "Crash", "boom")
			s := forge.IssueSubject(is.Number)
			if tt.before != nil {
				tt.before(f, is.Number)
			}
			c, err := f.UpsertComment(t.Context(), repoA, s, Marker, "triage")
			if err != nil {
				t.Fatal(err)
			}
			f.SetCommentReactions(repoA, c.ID, forge.Reactions{Up: 2, Down: 1})
			// A person quoting the marker is not the triage comment.
			other := f.AddComment(repoA, s, "alice", forge.MarkerText(Marker))
			f.SetCommentReactions(repoA, other.ID, forge.Reactions{Up: 9})
			published := f.Now()
			f.Advance(time.Minute)
			if tt.after != nil {
				tt.after(f, is.Number)
			}
			job := features.Job{ID: "j1", Feature: features.IssueTriage, Mode: tt.mode, Options: json.RawMessage(tt.options),
				Subject: s, PublishedAt: published}
			raw, err := New().CheckOutcome(t.Context(), f, repo, job, triageResult(t, tt.labels, tt.dups, tt.fast), tt.preview)
			if err != nil {
				t.Fatal(err)
			}
			var got Outcome
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if !tt.preview.NoComment {
				tt.want.Reactions = forge.Reactions{Up: 2, Down: 1}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("outcome =\n%+v\nwant\n%+v", got, tt.want)
			}
		})
	}
}

func TestCheckOutcomeGone(t *testing.T) {
	f, repo := setup(t)
	job := features.Job{ID: "j1", Feature: features.IssueTriage, Mode: features.ModeApply, Subject: forge.IssueSubject(42)}
	_, err := New().CheckOutcome(t.Context(), f, repo, job, triageResult(t, nil, 0, false), features.Preview{})
	if !errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("err = %v, want not found", err)
	}
	f.FailNext("IssueLabelEvents", forge.ErrForbidden)
	is := f.AddIssue(repoA, "alice", "Crash", "boom")
	job.Subject = forge.IssueSubject(is.Number)
	if _, err := New().CheckOutcome(t.Context(), f, repo, job, triageResult(t, nil, 0, false), features.Preview{}); !errors.Is(err, forge.ErrForbidden) {
		t.Fatalf("err = %v, want the forge's error", err)
	}
}

func TestSummarizeOutcomes(t *testing.T) {
	enc := func(o Outcome) json.RawMessage {
		raw, err := json.Marshal(o)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	apply := Outcome{Depth: "fast", Mode: "apply",
		Labels:   []LabelOutcome{{"bug", LabelKept}, {"area/ui", LabelRemoved}},
		Missed:   []string{"area/jobs"},
		Assignee: FieldKept, IssueType: FieldChanged, Duplicates: 1, ClosedAsDuplicate: true,
		Reactions: forge.Reactions{Up: 1}}
	suggest := Outcome{Depth: "thorough", Mode: "suggest",
		Labels:   []LabelOutcome{{"Bug", LabelAdopted}, {"docs", LabelIgnored}, {"area/ui", LabelIgnored}},
		Missed:   []string{},
		Assignee: FieldChanged, Reactions: forge.Reactions{Down: 1}}

	tests := []struct {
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
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := New().SummarizeOutcomes(tt.outcomes)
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

func TestSummarizeOutcomesCapsPerLabel(t *testing.T) {
	var o Outcome
	for i := range 30 {
		o.Labels = append(o.Labels, LabelOutcome{Name: string(rune('a' + i)), State: LabelKept})
	}
	o.Labels = append(o.Labels, LabelOutcome{Name: "zz", State: LabelRemoved})
	raw, _ := json.Marshal(o)
	s, ok := summarize([]json.RawMessage{raw})
	if !ok || len(s.PerLabel) != maxPerLabel || s.PerLabel[0].Name != "zz" || s.PerLabel[1].Name != "a" {
		t.Fatalf("per_label = %+v", s.PerLabel)
	}
}
