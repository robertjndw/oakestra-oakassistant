package triageplan

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/issuekit"
)

// Marker is the hidden key of the triage comment on an issue.
const Marker = "oakassistant:" + featurekit.IssueTriageID

// Written is what a triage wrote, as the outcome check compares it with the
// issue now.
type Written struct {
	// Labels are the labels it set (the needs_info_label included).
	Labels []string
	// Assignees holds the assignee it set, if any.
	Assignees []string
	// IssueType is the issue type it set, "" for none.
	IssueType string
	// NoComment is true when the comment was left out on purpose, so the
	// reactions of an earlier triage's comment must not count.
	NoComment bool
}

// Check is the rest an outcome check needs besides the result and what was
// written.
type Check struct {
	// Mode is stored in Outcome.Mode: the mode an issue_triage job was published
	// in, "apply" or "suggest" for a workflow.
	Mode string
	// PublishedAt is when the last write finished; only label changes by
	// people after it count as someone acting on the triage.
	PublishedAt time.Time
	// Options are the label lists in force now, which decide the labels a
	// person could have been "missing" from the triage.
	Options Options
}

// What became of a label triage named (LabelOutcome.State).
const (
	// LabelKept: triage set it, it is still on.
	LabelKept = "kept"
	// LabelRemoved: triage set it, it is off now.
	LabelRemoved = "removed"
	// LabelAdopted: triage only suggested it, a person added it after the
	// triage and it is still on.
	LabelAdopted = "adopted"
	// LabelIgnored: triage only suggested it and it is not on (never
	// added, or added and removed again).
	LabelIgnored = "ignored"
)

// What became of the assignee or issue type triage set.
const (
	FieldKept    = "kept"
	FieldChanged = "changed"
)

// MaxPerLabel caps Summary.PerLabel.
const MaxPerLabel = 20

// Outcome is what became of one published triage, as stored on the job.
type Outcome struct {
	// Depth is featurekit.DepthFast when the decision model made the
	// whole result, DepthThorough otherwise.
	Depth string `json:"depth"`
	// Mode is the mode the result was published in.
	Mode string `json:"mode"`
	// Gone marks an issue that could not be read any more; the jobs
	// package stores it on its own and everything else is zero.
	Gone   bool           `json:"gone"`
	Labels []LabelOutcome `json:"labels"`
	// Missed are labels a person added after the triage that it did not
	// name and that are still on.
	Missed []string `json:"missed"`
	// Assignee and IssueType are FieldKept, FieldChanged, or "" when
	// triage set none.
	Assignee          string          `json:"assignee"`
	IssueType         string          `json:"issue_type"`
	Duplicates        int             `json:"duplicates"`
	ClosedAsDuplicate bool            `json:"closed_as_duplicate"`
	Reactions         forge.Reactions `json:"reactions"`
}

// LabelOutcome is one label triage named.
type LabelOutcome struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// OutcomeOf compares what triage published with the issue now. Only label
// changes by people (not the bot, not an unknown actor) after the publish
// count as someone acting on the triage.
func OutcomeOf(res featurekit.TriageResult, w Written, is forge.Issue, events []forge.LabelEvent,
	repoLabels []forge.Label, comments []forge.Comment, self string, c Check) Outcome {
	o := Outcome{Depth: featurekit.DepthThorough, Mode: c.Mode, Labels: []LabelOutcome{}, Missed: []string{},
		Duplicates: len(res.Duplicates)}
	if res.Decisions != nil && res.Decisions.Depth == featurekit.DepthFast {
		o.Depth = featurekit.DepthFast
	}

	addedByPerson := map[string]bool{}
	for _, e := range events {
		if e.Added && e.Actor != "" && !strings.EqualFold(e.Actor, self) && e.At.After(c.PublishedAt) {
			addedByPerson[strings.ToLower(strings.TrimSpace(e.Label))] = true
		}
	}

	// The comment named the result's labels the repository has (the
	// publisher dropped the others) and whatever it set, which includes
	// the needs_info_label.
	known := issuekit.LabelSet(repoLabels)
	var named []string
	for _, l := range res.Labels {
		if c := known[strings.ToLower(strings.TrimSpace(l))]; c != "" && !issuekit.HasLabel(named, c) {
			named = append(named, c)
		}
	}
	for _, l := range w.Labels {
		if !issuekit.HasLabel(named, l) {
			named = append(named, l)
		}
	}
	for _, l := range named {
		on := issuekit.HasLabel(is.Labels, l)
		state := ""
		switch {
		case issuekit.HasLabel(w.Labels, l) && on:
			state = LabelKept
		case issuekit.HasLabel(w.Labels, l):
			state = LabelRemoved
		case on && addedByPerson[strings.ToLower(strings.TrimSpace(l))]:
			state = LabelAdopted
		case on:
			// On the issue before triage named it: says nothing about
			// whether the suggestion was taken.
			continue
		default:
			state = LabelIgnored
		}
		o.Labels = append(o.Labels, LabelOutcome{Name: l, State: state})
	}
	// Only labels triage could have chosen count as missed: workflow labels
	// outside the allow or deny list say nothing about its accuracy.
	eligible := c.Options.Eligible(repoLabels)
	for _, l := range is.Labels {
		k := strings.ToLower(strings.TrimSpace(l))
		if _, ok := eligible[k]; ok && addedByPerson[k] && !issuekit.HasLabel(named, l) && !issuekit.HasLabel(o.Missed, l) {
			o.Missed = append(o.Missed, l)
		}
	}

	if len(w.Assignees) > 0 {
		o.Assignee = FieldChanged
		if slices.ContainsFunc(is.Assignees, func(a string) bool { return strings.EqualFold(a, w.Assignees[0]) }) {
			o.Assignee = FieldKept
		}
	}
	if w.IssueType != "" {
		o.IssueType = FieldChanged
		if strings.EqualFold(strings.TrimSpace(is.Type), strings.TrimSpace(w.IssueType)) {
			o.IssueType = FieldKept
		}
	}
	o.ClosedAsDuplicate = is.State != forge.StateOpen && is.StateReason == forge.StateReasonDuplicate
	// A job that left out its comment must not take the reactions of an
	// earlier triage's comment, which still carries the marker.
	for _, cm := range comments {
		if !w.NoComment && strings.EqualFold(cm.Author.Login, self) && forge.HasMarker(cm.Body, Marker) {
			o.Reactions = cm.Reactions
			break
		}
	}
	return o
}

// LabelCounts counts label outcomes. Set is Kept plus Removed, Suggested
// is Adopted plus Ignored.
type LabelCounts struct {
	Set       int `json:"set"`
	Kept      int `json:"kept"`
	Removed   int `json:"removed"`
	Suggested int `json:"suggested"`
	Adopted   int `json:"adopted"`
	Ignored   int `json:"ignored"`
	Missed    int `json:"missed"`
}

func (c *LabelCounts) add(state string) {
	switch state {
	case LabelKept:
		c.Set++
		c.Kept++
	case LabelRemoved:
		c.Set++
		c.Removed++
	case LabelAdopted:
		c.Suggested++
		c.Adopted++
	case LabelIgnored:
		c.Suggested++
		c.Ignored++
	}
}

// worse is how much people disagreed with triage on a label.
func (c LabelCounts) worse() int { return c.Removed + c.Missed + c.Ignored }

// LabelSummary is the counts of one label.
type LabelSummary struct {
	Name string `json:"name"`
	LabelCounts
}

// FieldCounts counts a field triage set (assignee, issue type).
type FieldCounts struct {
	Set     int `json:"set"`
	Kept    int `json:"kept"`
	Changed int `json:"changed"`
}

func (c *FieldCounts) add(state string) {
	switch state {
	case FieldKept:
		c.Set++
		c.Kept++
	case FieldChanged:
		c.Set++
		c.Changed++
	}
}

// DuplicateCounts counts the duplicates part.
type DuplicateCounts struct {
	JobsWithDuplicates int `json:"jobs_with_duplicates"`
	ClosedAsDuplicate  int `json:"closed_as_duplicate"`
}

// DepthSummary is the label counts of the triages of one depth.
type DepthSummary struct {
	Jobs   int         `json:"jobs"`
	Labels LabelCounts `json:"labels"`
}

// Summary is what SummarizeOutcomes answers.
type Summary struct {
	// Jobs counts the outcomes summarized; gone issues are left out.
	Jobs   int         `json:"jobs"`
	Labels LabelCounts `json:"labels"`
	// PerLabel is worst first (removed plus missed plus ignored), then by
	// name, at most MaxPerLabel.
	PerLabel   []LabelSummary  `json:"per_label"`
	Assignee   FieldCounts     `json:"assignee"`
	IssueType  FieldCounts     `json:"issue_type"`
	Duplicates DuplicateCounts `json:"duplicates"`
	Reactions  forge.Reactions `json:"reactions"`
	ByDepth    struct {
		Fast     DepthSummary `json:"fast"`
		Thorough DepthSummary `json:"thorough"`
	} `json:"by_depth"`
}

// SummarizeOutcomes aggregates stored outcomes as JSON. It answers JSON
// null when no outcome counts (none, or only gone issues). An outcome that
// does not decode is skipped.
func SummarizeOutcomes(outcomes []json.RawMessage) (json.RawMessage, error) {
	s, ok := Summarize(outcomes)
	if !ok {
		return json.RawMessage("null"), nil
	}
	return json.Marshal(s)
}

// Summarize folds stored outcomes into one summary; false when none counts.
func Summarize(outcomes []json.RawMessage) (Summary, bool) {
	s := Summary{PerLabel: []LabelSummary{}}
	per := map[string]*LabelSummary{}
	label := func(name string) *LabelSummary {
		k := strings.ToLower(strings.TrimSpace(name))
		if per[k] == nil {
			per[k] = &LabelSummary{Name: name}
		}
		return per[k]
	}
	for _, raw := range outcomes {
		var o Outcome
		if json.Unmarshal(raw, &o) != nil || o.Gone {
			continue
		}
		s.Jobs++
		depth := &s.ByDepth.Thorough
		if o.Depth == featurekit.DepthFast {
			depth = &s.ByDepth.Fast
		}
		depth.Jobs++
		for _, l := range o.Labels {
			s.Labels.add(l.State)
			depth.Labels.add(l.State)
			label(l.Name).add(l.State)
		}
		for _, name := range o.Missed {
			s.Labels.Missed++
			depth.Labels.Missed++
			label(name).Missed++
		}
		s.Assignee.add(o.Assignee)
		s.IssueType.add(o.IssueType)
		if o.Duplicates > 0 {
			s.Duplicates.JobsWithDuplicates++
		}
		if o.ClosedAsDuplicate {
			s.Duplicates.ClosedAsDuplicate++
		}
		s.Reactions.Up += o.Reactions.Up
		s.Reactions.Down += o.Reactions.Down
	}
	if s.Jobs == 0 {
		return s, false
	}
	for _, l := range per {
		s.PerLabel = append(s.PerLabel, *l)
	}
	slices.SortFunc(s.PerLabel, func(a, b LabelSummary) int {
		if c := cmp.Compare(b.worse(), a.worse()); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	if len(s.PerLabel) > MaxPerLabel {
		s.PerLabel = s.PerLabel[:MaxPerLabel]
	}
	return s, true
}
