package triage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// Option defaults.
const (
	DefaultMaxLabels     = 3
	DefaultMinConfidence = 0.7
	maxListedLabels      = 100
)

// Options are the feature options of a repository. Pointers tell an
// absent key (default) from an explicit zero.
type Options struct {
	// LabelAllowlist limits the labels triage may choose to these names;
	// empty means every label of the repository. Exclusive with
	// LabelDenylist.
	LabelAllowlist []string `json:"label_allowlist,omitempty"`
	// LabelDenylist names labels triage must never choose.
	LabelDenylist []string `json:"label_denylist,omitempty"`
	// MaxLabels caps the labels per issue (default 3, 0 to 10).
	MaxLabels *int `json:"max_labels,omitempty"`
	// Assign lets apply mode assign the top candidate (default true).
	Assign *bool `json:"assign,omitempty"`
	// MinConfidence is the confidence (0 to 1) the result needs before
	// apply mode sets labels or an assignee (default 0.7). A decision model
	// keeps labels, duplicates and missing items at this probability too,
	// and apply mode sets a label it decided on that probability alone.
	MinConfidence *float64 `json:"min_confidence,omitempty"`
	// IssueType lets apply mode give the issue the forge's issue type that
	// matches the triage type (default true), when it has none yet.
	IssueType *bool `json:"issue_type,omitempty"`
	// Depth is fast (default) or thorough. Fast lets the decision model
	// make the whole triage when one is available; thorough always runs
	// the language model over the code.
	Depth string `json:"depth,omitempty"`
	// LabelInstructions maps a label name (any case) to the admins' rule
	// for when it applies, handed to both models next to the description.
	LabelInstructions map[string]string `json:"label_instructions,omitempty"`
	// NeedsInfoLabel is a repository label apply mode adds to a bug whose
	// report lacks information; empty (the default) adds none.
	NeedsInfoLabel string `json:"needs_info_label,omitempty"`
	// Comment is when apply mode posts the triage comment: always (the
	// default), when_needed or never. Suggest mode always posts it, since
	// the comment is all it writes.
	Comment string `json:"comment,omitempty"`
}

// Values of the comment option.
const (
	CommentAlways     = "always"
	CommentWhenNeeded = "when_needed"
	CommentNever      = "never"
)

func (o Options) comment() string {
	if o.Comment == CommentWhenNeeded || o.Comment == CommentNever {
		return o.Comment
	}
	return CommentAlways
}

// DefaultOptions is Options with every key at its default.
const DefaultOptions = `{"label_allowlist":[],"label_denylist":[],"max_labels":3,"assign":true,"issue_type":true,"min_confidence":0.7,"depth":"fast","label_instructions":{},"needs_info_label":"","comment":"always"}`

// maxInstructedLabels caps label_instructions, like the allow and deny
// lists.
const maxInstructedLabels = 100

// instructions is LabelInstructions keyed by lower-cased, trimmed name.
func (o Options) instructions() map[string]string {
	out := map[string]string{}
	for name, text := range o.LabelInstructions {
		if k, t := strings.ToLower(strings.TrimSpace(name)), strings.TrimSpace(text); k != "" && t != "" {
			out[k] = t
		}
	}
	return out
}

// DefaultDepth is the depth of a repository that sets none.
const DefaultDepth = featurekit.DepthFast

func (o Options) depth() string {
	if o.Depth == featurekit.DepthThorough {
		return featurekit.DepthThorough
	}
	return DefaultDepth
}

func (o Options) maxLabels() int {
	if o.MaxLabels == nil {
		return DefaultMaxLabels
	}
	return min(max(*o.MaxLabels, 0), featurekit.MaxTriageLabels)
}

func (o Options) assign() bool { return o.Assign == nil || *o.Assign }

func (o Options) issueType() bool { return o.IssueType == nil || *o.IssueType }

func (o Options) minConfidence() float64 {
	if o.MinConfidence == nil {
		return DefaultMinConfidence
	}
	return min(max(*o.MinConfidence, 0), 1)
}

// eligibleLabels is the repository's labels minus what the allow or deny
// list excludes, keyed by lower-cased name.
func (o Options) eligibleLabels(labels []forge.Label) map[string]forge.Label {
	allow, deny := lowerSet(o.LabelAllowlist), lowerSet(o.LabelDenylist)
	out := map[string]forge.Label{}
	for _, l := range labels {
		k := strings.ToLower(strings.TrimSpace(l.Name))
		if k == "" || deny[k] || (len(allow) > 0 && !allow[k]) {
			continue
		}
		out[k] = l
	}
	return out
}

func lowerSet(names []string) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		if n = strings.ToLower(strings.TrimSpace(n)); n != "" {
			out[n] = true
		}
	}
	return out
}

// CommandName is the comment command that asks for triage.
const CommandName = "triage"

// ArgThorough after the command ("/oak triage thorough") runs that one
// triage Thorough whatever the repository's depth.
const ArgThorough = "thorough"

// KeyAutomatic is the dedupe key's last part of an issue's automatic
// triage (opened or reopened).
const KeyAutomatic = "auto"

// recentIssueHints is how many of the newest open issues Prepare shows as
// duplicate candidates, after up to searchHints search matches.
const (
	recentIssueHints = 30
	searchHints      = 10
)

// labelEventWindow is how many of the newest label changes Prepare reads
// for examples and corrections: one request's worth.
const labelEventWindow = 100

// Feature implements features.Feature for issue_triage.
type Feature struct {
	// Trigger starts comment commands; forge.DefaultTrigger when empty.
	Trigger string
	// Now is the clock of manual keys; time.Now when nil.
	Now func() time.Time
}

// New returns the feature.
func New() *Feature { return &Feature{} }

var (
	_ features.Feature        = (*Feature)(nil)
	_ features.OutcomeChecker = (*Feature)(nil)
)

// Marker is the hidden key of the triage comment on an issue.
const Marker = "oakassistant:" + featurekit.IssueTriageID

// Info implements features.Feature.
func (*Feature) Info() features.Info {
	info := features.IssueTriageInfo
	info.DefaultOptions = json.RawMessage(DefaultOptions)
	return info
}

// ResultSchema implements features.Feature.
func (*Feature) ResultSchema() json.RawMessage { return featurekit.IssueTriageSchema() }

// ValidateOptions implements features.Feature.
func (*Feature) ValidateOptions(raw json.RawMessage) error {
	var o Options
	if err := features.DecodeOptions(raw, &o); err != nil {
		return err
	}
	if len(o.LabelAllowlist) > 0 && len(o.LabelDenylist) > 0 {
		return errors.New("label_allowlist and label_denylist cannot both be set; use one of them")
	}
	for field, list := range map[string][]string{"label_allowlist": o.LabelAllowlist, "label_denylist": o.LabelDenylist} {
		if len(list) > maxListedLabels {
			return fmt.Errorf("%s may list at most %d labels", field, maxListedLabels)
		}
		for _, l := range list {
			if !features.ValidLabelName(l) {
				return fmt.Errorf("%s: label %q must be 1 to %d characters without control characters", field, l, featurekit.MaxLabelLen)
			}
		}
	}
	if o.MaxLabels != nil && (*o.MaxLabels < 0 || *o.MaxLabels > featurekit.MaxTriageLabels) {
		return fmt.Errorf("max_labels must be between 0 and %d", featurekit.MaxTriageLabels)
	}
	if o.MinConfidence != nil && (*o.MinConfidence < 0 || *o.MinConfidence > 1) {
		return errors.New("min_confidence must be between 0 and 1")
	}
	if o.Depth != "" && o.Depth != featurekit.DepthFast && o.Depth != featurekit.DepthThorough {
		return fmt.Errorf("depth must be %q or %q", featurekit.DepthFast, featurekit.DepthThorough)
	}
	if len(o.LabelInstructions) > maxInstructedLabels {
		return fmt.Errorf("label_instructions may name at most %d labels", maxInstructedLabels)
	}
	for name, text := range o.LabelInstructions {
		if !features.ValidLabelName(name) {
			return fmt.Errorf("label_instructions: label %q must be 1 to %d characters without control characters", name, featurekit.MaxLabelLen)
		}
		if !validInstruction(text) {
			return fmt.Errorf("label_instructions: the rule for %q must be 1 to %d characters without control characters other than line breaks and tabs",
				name, featurekit.MaxLabelInstructions)
		}
	}
	if o.NeedsInfoLabel != "" && !features.ValidLabelName(o.NeedsInfoLabel) {
		return fmt.Errorf("needs_info_label must be 1 to %d characters without control characters", featurekit.MaxLabelLen)
	}
	switch o.Comment {
	case "", CommentAlways, CommentWhenNeeded, CommentNever:
	default:
		return fmt.Errorf("comment must be %q, %q or %q", CommentAlways, CommentWhenNeeded, CommentNever)
	}
	return nil
}

// validInstruction reports whether s can be a label rule. It is counted in
// characters, as the Settings page counts it; the runner clips the
// decision model's criterion to bytes on its own.
func validInstruction(s string) bool {
	return strings.TrimSpace(s) != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= featurekit.MaxLabelInstructions &&
		!strings.ContainsFunc(s, func(r rune) bool { return r != '\n' && r != '\t' && unicode.IsControl(r) })
}

func (f *Feature) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

// Triggers implements features.Feature.
func (f *Feature) Triggers(ctx context.Context, fg forge.Forge, repo forge.Repository, ev forge.Event, _ features.Mode, _ json.RawMessage) ([]features.Trigger, error) {
	switch ev.Kind {
	case forge.EventIssueOpened, forge.EventIssueReopened:
		ok, err := features.IssueEligible(ctx, fg, ev)
		if err != nil || !ok {
			return nil, err
		}
		// A reopened issue (or one the poller sees as opened again after a
		// restart) that was triaged before keeps its triage; "/oak triage"
		// asks for a new one.
		done, err := features.HasBotComment(ctx, fg, repo.Repo, ev.Subject, Marker)
		if err != nil || done {
			return nil, err
		}
		// One key for every automatic triage of an issue: reopening it
		// again and again before the first triage lands must not queue a
		// job per reopen. A failed one is rerun with /oak triage. The key
		// is also what keeps an issue whose automatic triage posted no
		// comment (the comment option) from being triaged again: the
		// check above finds nothing there.
		return []features.Trigger{features.IssueTrigger(*ev.Issue, KeyAutomatic, false)}, nil
	case forge.EventCommentCreated:
		is, ok, err := features.IssueCommand(ctx, fg, repo.Repo, ev, f.Trigger, CommandName)
		if err != nil || !ok {
			return nil, err
		}
		return []features.Trigger{features.IssueTrigger(is, ev.TriggerID(), true)}, nil
	default:
		// Edits do not retriage: the first triage stands until someone
		// asks again with /oak triage.
		return nil, nil
	}
}

// thoroughCommand reports whether ev is a "/oak triage thorough" comment.
// The job keeps its triggering event, so the request survives until
// Prepare without a column of its own; each comment is its own job (the
// dedupe key is the comment), so a plain and a thorough command never
// collapse into one.
func (f *Feature) thoroughCommand(ev forge.Event, handle string) bool {
	if ev.Kind != forge.EventCommentCreated || ev.Comment == nil {
		return false
	}
	cmd, ok := forge.ParseCommandFor(ev.Comment.Body, f.Trigger, handle)
	if !ok || cmd.Name != CommandName {
		return false
	}
	word, _, _ := strings.Cut(cmd.Args, " ")
	return strings.EqualFold(strings.TrimRight(word, ".,:;!?"), ArgThorough)
}

// ManualTrigger implements features.Feature.
func (f *Feature) ManualTrigger(ctx context.Context, fg forge.Forge, repo forge.Repository, number int) (features.Trigger, error) {
	is, err := fg.GetIssue(ctx, repo.Repo, number)
	if err != nil {
		return features.Trigger{}, err
	}
	return features.IssueTrigger(is, features.ManualKey(f.now()), true), nil
}

// BackfillCandidates implements features.Backfiller: every open issue
// the bot did not open itself, under the automatic trigger's key, so an
// issue is triaged automatically or by a backfill, never both.
func (f *Feature) BackfillCandidates(ctx context.Context, fg forge.Forge, repo forge.Repository) ([]features.BackfillCandidate, bool, error) {
	issues, truncated, err := fg.ListOpenIssues(ctx, repo.Repo)
	if err != nil {
		return nil, false, err
	}
	self, err := fg.Self(ctx)
	if err != nil {
		return nil, false, err
	}
	out := make([]features.BackfillCandidate, 0, len(issues))
	for _, is := range issues {
		if strings.EqualFold(is.Author.Login, self.Login) {
			continue
		}
		out = append(out, features.BackfillCandidate{Trigger: features.IssueTrigger(is, KeyAutomatic, true),
			Author: is.Author.Login, Labels: is.Labels, CreatedAt: is.CreatedAt})
	}
	return out, truncated, nil
}

// Prepare implements features.Feature.
func (f *Feature) Prepare(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job) (features.Prepared, error) {
	if job.Subject.Pull {
		return features.Prepared{}, features.Permanent(errors.New("issue triage runs on issues only"))
	}
	ic, err := features.ReadIssue(ctx, fg, repo.Repo, job.Subject.Number, job.DryRun)
	if err != nil {
		return features.Prepared{}, err
	}
	labels, err := fg.ListLabels(ctx, repo.Repo)
	if err != nil {
		return features.Prepared{}, err
	}
	users, err := fg.ListAssignableUsers(ctx, repo.Repo)
	if err != nil {
		return features.Prepared{}, err
	}
	codeowners, err := fg.Codeowners(ctx, repo.Repo)
	if err != nil {
		return features.Prepared{}, err
	}
	recent, err := fg.ListRecentIssues(ctx, repo.Repo, recentIssueHints)
	if err != nil {
		return features.Prepared{}, err
	}
	// The search and the label history only sharpen the hints; a forge
	// that cannot answer them (a search rate limit, a token without the
	// events permission) must not cost the issue its triage.
	matches, err := fg.SearchIssues(ctx, repo.Repo, searchWords(ic.Issue.Title), searchHints)
	if err := hardError(ctx, err); err != nil {
		return features.Prepared{}, err
	}
	events, err := fg.ListLabelEvents(ctx, repo.Repo, labelEventWindow)
	if err := hardError(ctx, err); err != nil {
		return features.Prepared{}, err
	}
	self, err := fg.Self(ctx)
	if err != nil {
		return features.Prepared{}, err
	}
	opts := features.ParseOptions[Options](job.Options)
	threshold := opts.minConfidence()
	in := featurekit.TriageInputs{Labels: []featurekit.LabelInfo{}, Assignable: []string{}, Codeowners: codeowners,
		MaxLabels: opts.maxLabels(), Depth: opts.depth(), MinConfidence: &threshold}
	if f.thoroughCommand(job.Event, fg.Handle()) {
		in.Depth = featurekit.DepthThorough
	}
	eligible := opts.eligibleLabels(labels)
	rules := opts.instructions()
	for _, l := range labels {
		k := strings.ToLower(strings.TrimSpace(l.Name))
		if _, ok := eligible[k]; ok {
			in.Labels = append(in.Labels, featurekit.LabelInfo{Name: l.Name, Description: l.Description, Instructions: rules[k]})
		}
	}
	for _, u := range users {
		if !strings.EqualFold(u.Login, self.Login) {
			in.Assignable = append(in.Assignable, u.Login)
		}
	}
	in.RecentIssues = duplicateHints(job.Subject.Number, matches, recent)
	in.Examples, in.Corrections = labelHistory(events, job.Subject.Number, self.Login, eligible)
	inputs, err := json.Marshal(in)
	if err != nil {
		return features.Prepared{}, err
	}
	return features.Prepared{Subject: ic.Subject(), Comments: ic.Comments, Refs: ic.Refs(), Inputs: inputs,
		ToolSet: jobapi.ToolSetReadOnly}, nil
}
