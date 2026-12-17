package triage

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/triageplan"
)

func triageResult(t *testing.T, labels []string, dups int, fast bool) map[string]any {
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
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// writes are the steps that took the triage's outputs: a comment unless
// noComment, and one step per thing set.
func writes(labels, assignees []string, issueType string, noComment bool, at time.Time) []steps.Write {
	var out []steps.Write
	add := func(uses string, p steps.Preview) {
		p.Posted = true
		out = append(out, steps.Write{StepID: uses, Uses: uses, Preview: &p, FinishedAt: at})
	}
	if !noComment {
		add("forge.comment", steps.Preview{Kind: "comment"})
	}
	if len(labels) > 0 {
		add("forge.add_labels", steps.Preview{Kind: "labels", Labels: labels})
	}
	if len(assignees) > 0 {
		add("forge.assign", steps.Preview{Kind: "assign", Assignees: assignees})
	}
	if issueType != "" {
		add("forge.set_issue_type", steps.Preview{Kind: "issue_type", IssueType: issueType})
	}
	return out
}

func TestCheckOutcome(t *testing.T) {
	type w struct {
		labels, assignees []string
		issueType         string
		noComment         bool
	}
	tests := []struct {
		name    string
		apply   bool
		options string
		labels  []string
		dups    int
		fast    bool
		w       w
		// before runs before the writes, as the bot (set labels) and
		// people; after runs after them.
		before, after func(f *forgetest.Fake, n int)
		want          triageplan.Outcome
	}{
		{
			name: "apply: kept, removed, missed, kept fields, closed as duplicate", apply: true,
			labels: []string{"bug", "area/jobs"}, dups: 2,
			w: w{labels: []string{"bug", "Area/Jobs"}, assignees: []string{"alice"}, issueType: "Bug"},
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
			want: triageplan.Outcome{Depth: "thorough", Mode: "apply",
				Labels:   []triageplan.LabelOutcome{{Name: "bug", State: triageplan.LabelKept}, {Name: "Area/Jobs", State: triageplan.LabelRemoved}},
				Missed:   []string{"docs"},
				Assignee: triageplan.FieldKept, IssueType: triageplan.FieldKept, Duplicates: 2, ClosedAsDuplicate: true},
		},
		{
			name: "suggest: adopted, ignored, already on, unknown label", apply: false,
			labels: []string{"BUG", "wontfix", "docs", "Area/Jobs", "nope"}, fast: true,
			before: func(f *forgetest.Fake, n int) {
				f.AddLabelAs(repoA, n, "alice", "Area/Jobs")
			},
			after: func(f *forgetest.Fake, n int) {
				f.AddLabelAs(repoA, n, "writer", "bug")
				f.AddLabelAs(repoA, n, "writer", "docs")
				f.RemoveLabelAs(repoA, n, "writer", "docs")
			},
			want: triageplan.Outcome{Depth: "fast", Mode: "suggest",
				Labels: []triageplan.LabelOutcome{{Name: "bug", State: triageplan.LabelAdopted}, {Name: "wontfix", State: triageplan.LabelIgnored},
					{Name: "docs", State: triageplan.LabelIgnored}},
				Missed: []string{}},
		},
		{
			name: "fields changed, bot and unknown actors do not count", apply: true,
			labels: []string{"bug"},
			w:      w{labels: []string{"bug"}, assignees: []string{"alice"}, issueType: "Bug"},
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
			want: triageplan.Outcome{Depth: "thorough", Mode: "apply", Labels: []triageplan.LabelOutcome{{Name: "bug", State: triageplan.LabelKept}},
				Missed: []string{}, Assignee: triageplan.FieldChanged, IssueType: triageplan.FieldChanged},
		},
		{
			// The marked comment is an earlier triage's: this run left
			// its comment out, so its thumbs are not this run's.
			name: "no comment: an earlier comment's reactions do not count", apply: true,
			labels: []string{"bug"},
			w:      w{labels: []string{"bug"}, noComment: true},
			before: func(f *forgetest.Fake, n int) {
				if err := f.AddLabels(t.Context(), repoA, forge.IssueSubject(n), []string{"bug"}); err != nil {
					t.Fatal(err)
				}
			},
			want: triageplan.Outcome{Depth: "thorough", Mode: "apply", Labels: []triageplan.LabelOutcome{{Name: "bug", State: triageplan.LabelKept}},
				Missed: []string{}},
		},
		{
			name: "a label triage may not choose is not missed", apply: false,
			options: `{"label_denylist":["wontfix"]}`,
			after: func(f *forgetest.Fake, n int) {
				f.AddLabelAs(repoA, n, "writer", "wontfix")
				f.AddLabelAs(repoA, n, "writer", "docs")
			},
			want: triageplan.Outcome{Depth: "thorough", Mode: "suggest", Labels: []triageplan.LabelOutcome{}, Missed: []string{"docs"}},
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
			c, err := f.UpsertComment(t.Context(), repoA, s, triageplan.Marker, "triage")
			if err != nil {
				t.Fatal(err)
			}
			f.SetCommentReactions(repoA, c.ID, forge.Reactions{Up: 2, Down: 1})
			// A person quoting the marker is not the triage comment.
			other := f.AddComment(repoA, s, "alice", forge.MarkerText(triageplan.Marker))
			f.SetCommentReactions(repoA, other.ID, forge.Reactions{Up: 9})
			published := f.Now()
			f.Advance(time.Minute)
			if tt.after != nil {
				tt.after(f, is.Number)
			}
			r := run{t: t, f: f, repo: repo, number: is.Number}
			done := steps.Done{Outputs: map[string]any{"result": triageResult(t, tt.labels, tt.dups, tt.fast)},
				FinishedAt: published.Add(-time.Second), Writes: writes(tt.w.labels, tt.w.assignees, tt.w.issueType, tt.w.noComment, published)}
			raw, err := New("").CheckOutcome(t.Context(), r.env(inputs(t, tt.options, tt.apply)), done)
			if err != nil {
				t.Fatal(err)
			}
			var got triageplan.Outcome
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if !tt.w.noComment {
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
	r := run{t: t, f: f, repo: repo, number: 42}
	done := steps.Done{Outputs: map[string]any{"result": triageResult(t, nil, 0, false)}}
	_, err := New("").CheckOutcome(t.Context(), r.env(inputs(t, ``, true)), done)
	if !errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("err = %v, want not found", err)
	}
	f.FailNext("IssueLabelEvents", forge.ErrForbidden)
	is := f.AddIssue(repoA, "alice", "Crash", "boom")
	r.number = is.Number
	if _, err := New("").CheckOutcome(t.Context(), r.env(inputs(t, ``, true)), done); !errors.Is(err, forge.ErrForbidden) {
		t.Fatalf("err = %v, want the forge's error", err)
	}
	// A pull request is gone as far as triage is concerned.
	env := r.env(inputs(t, ``, true))
	env.Item.Subject = forge.PullSubject(is.Number)
	if _, err := New("").CheckOutcome(t.Context(), env, done); !errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("a pull request: %v", err)
	}
}

// The summary is shared code; its own tests live with it in package
// triageplan. This one pins that the step type answers the same JSON.
func TestSummarizeOutcomes(t *testing.T) {
	apply := triageplan.Outcome{Depth: "fast", Mode: "apply",
		Labels: []triageplan.LabelOutcome{{Name: "bug", State: triageplan.LabelKept}}, Missed: []string{}, Assignee: triageplan.FieldKept}
	raw, _ := json.Marshal(apply)
	got, err := New("").SummarizeOutcomes([]json.RawMessage{raw, json.RawMessage(`{"gone":true}`), json.RawMessage(`not json`)})
	if err != nil {
		t.Fatal(err)
	}
	var s triageplan.Summary
	if err := json.Unmarshal(got, &s); err != nil || s.Jobs != 1 || s.Labels.Set != 1 || s.Labels.Kept != 1 || s.Assignee.Kept != 1 {
		t.Errorf("summary = %s (%v)", got, err)
	}
	none, err := New("").SummarizeOutcomes(nil)
	if err != nil || string(none) != "null" {
		t.Errorf("no outcomes: %s %v", none, err)
	}
}
