package prreview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// Options are the feature options of a repository.
type Options struct {
	// ReviewDrafts reviews draft pull requests too.
	// AutoReview reviews every pull request on its own: when it is opened,
	// reopened, marked ready or gets a new head commit. Off, a review only
	// starts when someone asks for one (a review request, a comment
	// command, the admin API).
	AutoReview bool `json:"auto_review"`
	// ReviewDrafts lets AutoReview take drafts too; a review someone asked
	// for runs on a draft either way.
	ReviewDrafts bool `json:"review_drafts"`
	// RequestChanges lets apply mode post REQUEST_CHANGES; nil means true.
	RequestChanges *bool `json:"request_changes"`
	// InlineMinSeverity is the least severe finding still placed on a
	// line; less severe ones go to a collapsed section of the body. Empty
	// means minor.
	InlineMinSeverity string `json:"inline_min_severity"`
	// MaxInlineComments caps the comments placed on lines, the most severe
	// kept; nil means DefaultMaxInlineComments and 0 puts every finding in
	// the body.
	MaxInlineComments *int `json:"max_inline_comments"`
	// Instructions is the admins' review guidance for the prompt.
	Instructions string `json:"instructions"`
	// CommentTemplate and SummaryTemplate lay out a finding and the review
	// body (template.go); empty means the built-in layout.
	CommentTemplate string `json:"comment_template"`
	SummaryTemplate string `json:"summary_template"`
}

// Option defaults.
const (
	DefaultInlineMinSeverity = featurekit.SeverityMinor
	DefaultMaxInlineComments = 15
)

func (o Options) requestChanges() bool { return o.RequestChanges == nil || *o.RequestChanges }

// inlineMinRank is the severity rank of inline_min_severity; an unknown
// stored value counts as the default.
func (o Options) inlineMinRank() int {
	if r, ok := severityRank[o.InlineMinSeverity]; ok {
		return r
	}
	return severityRank[DefaultInlineMinSeverity]
}

// maxInline is max_inline_comments, kept within the bounds validation
// enforces in case an older stored value is outside them.
func (o Options) maxInline() int {
	if o.MaxInlineComments == nil {
		return DefaultMaxInlineComments
	}
	return min(max(*o.MaxInlineComments, 0), featurekit.MaxFindings)
}

// CommandName is the comment command that asks for a review.
const CommandName = "review"

// Feature implements features.Feature for pr_review.
type Feature struct {
	// Trigger starts comment commands; forge.DefaultTrigger when empty.
	Trigger string
}

// New returns the feature.
func New() *Feature { return &Feature{} }

var _ features.Feature = (*Feature)(nil)

// Info implements features.Feature.
func (*Feature) Info() features.Info {
	info := features.PRReviewInfo
	info.DefaultOptions = json.RawMessage(`{"auto_review":false,"review_drafts":false,"request_changes":true,` +
		`"inline_min_severity":"minor","max_inline_comments":15,` +
		`"instructions":"","comment_template":"","summary_template":""}`)
	return info
}

// ValidateOptions implements features.Feature.
func (*Feature) ValidateOptions(raw json.RawMessage) error {
	var o Options
	if err := features.DecodeOptions(raw, &o); err != nil {
		return err
	}
	if _, ok := severityRank[o.InlineMinSeverity]; o.InlineMinSeverity != "" && !ok {
		return errors.New("inline_min_severity must be one of critical, major, minor or nit")
	}
	if o.MaxInlineComments != nil && (*o.MaxInlineComments < 0 || *o.MaxInlineComments > featurekit.MaxFindings) {
		return fmt.Errorf("max_inline_comments must be between 0 and %d", featurekit.MaxFindings)
	}
	if utf8.RuneCountInString(o.Instructions) > MaxInstructions {
		return fmt.Errorf("instructions may be at most %d characters", MaxInstructions)
	}
	if err := validateTemplate("comment_template", o.CommentTemplate, CommentPlaceholders, MaxCommentTemplate); err != nil {
		return err
	}
	return validateTemplate("summary_template", o.SummaryTemplate, SummaryPlaceholders, MaxSummaryTemplate)
}

// ResultSchema implements features.Feature.
func (*Feature) ResultSchema() json.RawMessage { return featurekit.PRReviewSchema() }

// Triggers implements features.Feature.
func (f *Feature) Triggers(ctx context.Context, fg forge.Forge, repo forge.Repository, ev forge.Event, _ features.Mode, options json.RawMessage) ([]features.Trigger, error) {
	opts := features.ParseOptions[Options](options)
	switch ev.Kind {
	case forge.EventPullOpened, forge.EventPullReopened, forge.EventPullHeadChanged,
		forge.EventPullReadyForReview, forge.EventPullReviewRequested:
		p := ev.Pull
		if p == nil || p.State != forge.StateOpen || p.HeadSHA == "" {
			return nil, nil
		}
		// A review request is someone asking, like the comment command:
		// it works without auto_review and on a draft. The event does not
		// say who asked, so unlike the command it stays under the flood
		// caps.
		asked := ev.Kind == forge.EventPullReviewRequested
		if !asked && (!opts.AutoReview || (p.Draft && !opts.ReviewDrafts)) {
			return nil, nil
		}
		self, err := fg.Self(ctx)
		if err != nil {
			return nil, err
		}
		if strings.EqualFold(self.Login, p.Author.Login) {
			return nil, nil
		}
		t := trigger(*p, false)
		t.Rerun = asked
		return []features.Trigger{t}, nil
	case forge.EventCommentCreated:
		return f.commandTrigger(ctx, fg, repo, ev)
	default:
		return nil, nil
	}
}

func (f *Feature) commandTrigger(ctx context.Context, fg forge.Forge, repo forge.Repository, ev forge.Event) ([]features.Trigger, error) {
	c := ev.Comment
	if c == nil || !ev.Subject.Pull {
		return nil, nil
	}
	cmd, ok := forge.ParseCommandFor(c.Body, f.Trigger, fg.Handle())
	if !ok || cmd.Name != CommandName {
		return nil, nil
	}
	allowed, err := forge.CanCommand(ctx, fg, repo.Repo, *c)
	if err != nil || !allowed {
		return nil, err
	}
	p, err := fg.GetPull(ctx, repo.Repo, ev.Subject.Number)
	if err != nil {
		return nil, err
	}
	if p.State != forge.StateOpen {
		return nil, nil
	}
	if fg.Capabilities().Reactions {
		// Only a courtesy; the job is queued whether or not the reaction
		// lands.
		_ = fg.AddReaction(ctx, repo.Repo, forge.ReactionTarget{Subject: ev.Subject, CommentID: c.ID}, forge.ReactionEyes)
	}
	return []features.Trigger{trigger(p, true)}, nil
}

func trigger(p forge.PullRequest, manual bool) features.Trigger {
	return features.Trigger{Subject: forge.PullSubject(p.Number), HeadSHA: p.HeadSHA, Key: p.HeadSHA,
		Title: p.Title, URL: p.URL, Manual: manual}
}

var _ features.QueuedObserver = (*Feature)(nil)

// TriggerQueued implements features.QueuedObserver. A review request has
// no comment to react to, so the thumbs-up goes on the pull request, and
// only once the job is queued: a request over a flood cap starts nothing.
func (*Feature) TriggerQueued(ctx context.Context, fg forge.Forge, repo forge.Repository, ev forge.Event, _ features.Trigger) {
	if ev.Kind != forge.EventPullReviewRequested || !fg.Capabilities().Reactions {
		return
	}
	_ = fg.AddReaction(ctx, repo.Repo, forge.ReactionTarget{Subject: ev.Subject}, forge.ReactionThumbsUp)
}

var _ features.ExistingJobObserver = (*Feature)(nil)

// TriggerExists implements features.ExistingJobObserver. A review request
// for a head whose review is over gets no second review (one per head
// commit), and Publish, which takes the handle's request off, will not run
// again; without this the forge would show the request as open for good.
// While the job is still on its way, Publish does it.
func (*Feature) TriggerExists(ctx context.Context, fg forge.Forge, repo forge.Repository, ev forge.Event, finished bool) {
	if ev.Kind != forge.EventPullReviewRequested || !finished {
		return
	}
	clearHandleRequest(ctx, fg, repo.Repo, ev.Subject.Number, ev.Pull)
}

// clearHandleRequest takes the handle's review request off pull request
// number when it is there, and reports whether that failed. p is the pull
// request when the caller has it, nil to read it. Looking first keeps the
// write, and its token, to the pull requests that need it.
func clearHandleRequest(ctx context.Context, fg forge.Forge, repo forge.Repo, number int, p *forge.PullRequest) (failed bool) {
	h := fg.Handle()
	if h == "" {
		return false
	}
	if p == nil {
		got, err := fg.GetPull(ctx, repo, number)
		if err != nil {
			return false
		}
		p = &got
	}
	if !slices.ContainsFunc(p.RequestedReviewers, func(l string) bool { return strings.EqualFold(l, h) }) {
		return false
	}
	return fg.RemoveReviewRequest(ctx, repo, number, h) != nil
}

// ManualTrigger implements features.Feature.
func (*Feature) ManualTrigger(ctx context.Context, fg forge.Forge, repo forge.Repository, number int) (features.Trigger, error) {
	p, err := fg.GetPull(ctx, repo.Repo, number)
	if err != nil {
		return features.Trigger{}, err
	}
	return trigger(p, true), nil
}

// Prepare implements features.Feature.
func (*Feature) Prepare(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job) (features.Prepared, error) {
	p, err := fg.GetPull(ctx, repo.Repo, job.Subject.Number)
	if err != nil {
		return features.Prepared{}, err
	}
	if !job.DryRun {
		if p.State != forge.StateOpen {
			return features.Prepared{}, features.Skip("The pull request was closed before the review started.")
		}
		if p.HeadSHA != job.HeadSHA {
			return features.Prepared{}, features.Skip("The pull request has a newer head commit; that commit is reviewed instead.")
		}
	}
	diff, err := fg.GetPullDiff(ctx, repo.Repo, p.Number)
	if err != nil {
		return features.Prepared{}, err
	}
	opts := features.ParseOptions[Options](job.Options)
	in := featurekit.ReviewInputs{
		ChangedFiles:         make([]featurekit.ChangedFile, 0, len(diff.Files)),
		FilesTruncated:       diff.Truncated,
		RequestChangesPosted: verdictAllowed(job.Mode, opts, fg.Capabilities()),
		Instructions:         features.ClipText(strings.TrimSpace(opts.Instructions), MaxInstructions),
	}
	for _, fp := range diff.Files {
		in.ChangedFiles = append(in.ChangedFiles, featurekit.ChangedFile{Path: fp.Path, Status: string(fp.Status),
			Additions: fp.Additions, Deletions: fp.Deletions})
	}
	if prev := job.Previous; prev != nil && prev.HeadSHA != job.HeadSHA {
		var r featurekit.ReviewResult
		if json.Unmarshal(prev.Result, &r) == nil {
			in.Previous = &featurekit.PreviousReview{HeadSHA: prev.HeadSHA, Result: r}
		}
	}
	inputs, err := json.Marshal(in)
	if err != nil {
		return features.Prepared{}, err
	}
	return features.Prepared{
		Subject: jobapi.Subject{Kind: jobapi.SubjectPull, Number: p.Number, Title: p.Title, Body: p.Body,
			Author: p.Author.Login, URL: p.URL, Draft: p.Draft, Fork: p.IsFork, Labels: p.Labels},
		Refs:   jobapi.Repo{HeadSHA: job.HeadSHA, HeadRef: p.HeadRef, BaseSHA: p.BaseSHA, BaseRef: p.BaseRef},
		Inputs: inputs,
		// Review never runs repository code, fork or not.
		ToolSet: jobapi.ToolSetReadOnly,
	}, nil
}

func verdictAllowed(mode features.Mode, o Options, caps forge.Capabilities) bool {
	return mode == features.ModeApply && o.requestChanges() && caps.RequestChanges
}
