package triage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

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
}

// DefaultOptions is Options with every key at its default.
const DefaultOptions = `{"label_allowlist":[],"label_denylist":[],"max_labels":3,"assign":true,"issue_type":true,"min_confidence":0.7,"depth":"fast"}`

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

// recentIssueHints is how many open issues Prepare shows as duplicate
// candidates; Publish accepts duplicates from the same window.
const recentIssueHints = 30

// Feature implements features.Feature for issue_triage.
type Feature struct {
	// Trigger starts comment commands; forge.DefaultTrigger when empty.
	Trigger string
	// Now is the clock of manual keys; time.Now when nil.
	Now func() time.Time
}

// New returns the feature.
func New() *Feature { return &Feature{} }

var _ features.Feature = (*Feature)(nil)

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
	return nil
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
		// job per reopen. A failed one is rerun with /oak triage.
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
func (f *Feature) thoroughCommand(ev forge.Event) bool {
	if ev.Kind != forge.EventCommentCreated || ev.Comment == nil {
		return false
	}
	cmd, ok := forge.ParseCommand(ev.Comment.Body, f.Trigger)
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
	self, err := fg.Self(ctx)
	if err != nil {
		return features.Prepared{}, err
	}
	opts := features.ParseOptions[Options](job.Options)
	threshold := opts.minConfidence()
	in := featurekit.TriageInputs{Labels: []featurekit.LabelInfo{}, Assignable: []string{}, Codeowners: codeowners,
		MaxLabels: opts.maxLabels(), Depth: opts.depth(), MinConfidence: &threshold}
	if f.thoroughCommand(job.Event) {
		in.Depth = featurekit.DepthThorough
	}
	eligible := opts.eligibleLabels(labels)
	for _, l := range labels {
		if _, ok := eligible[strings.ToLower(strings.TrimSpace(l.Name))]; ok {
			in.Labels = append(in.Labels, featurekit.LabelInfo{Name: l.Name, Description: l.Description})
		}
	}
	for _, u := range users {
		if !strings.EqualFold(u.Login, self.Login) {
			in.Assignable = append(in.Assignable, u.Login)
		}
	}
	for _, is := range recent {
		if is.Number != job.Subject.Number {
			in.RecentIssues = append(in.RecentIssues, featurekit.IssueRef{Number: is.Number, Title: is.Title})
		}
	}
	inputs, err := json.Marshal(in)
	if err != nil {
		return features.Prepared{}, err
	}
	return features.Prepared{Subject: ic.Subject(), Comments: ic.Comments, Refs: ic.Refs(), Inputs: inputs,
		ToolSet: jobapi.ToolSetReadOnly}, nil
}
