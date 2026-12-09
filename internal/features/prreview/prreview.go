package prreview

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// Options are the feature options of a repository.
type Options struct {
	// ReviewDrafts reviews draft pull requests too.
	ReviewDrafts bool `json:"review_drafts"`
	// RequestChanges lets apply mode post REQUEST_CHANGES; nil means true.
	RequestChanges *bool `json:"request_changes"`
}

func parseOptions(raw json.RawMessage) Options {
	var o Options
	if len(raw) > 0 {
		// Unknown or malformed options fall back to the defaults: a typo in
		// the options must not stop reviews.
		_ = json.Unmarshal(raw, &o)
	}
	return o
}

func (o Options) requestChanges() bool { return o.RequestChanges == nil || *o.RequestChanges }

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
	info.DefaultOptions = json.RawMessage(`{"review_drafts":false,"request_changes":true}`)
	return info
}

// ValidateOptions implements features.Feature.
func (*Feature) ValidateOptions(raw json.RawMessage) error {
	var o Options
	return features.DecodeOptions(raw, &o)
}

// ResultSchema implements features.Feature.
func (*Feature) ResultSchema() json.RawMessage { return featurekit.PRReviewSchema() }

// Triggers implements features.Feature.
func (f *Feature) Triggers(ctx context.Context, fg forge.Forge, repo forge.Repository, ev forge.Event, _ features.Mode, options json.RawMessage) ([]features.Trigger, error) {
	opts := parseOptions(options)
	switch ev.Kind {
	case forge.EventPullOpened, forge.EventPullReopened, forge.EventPullHeadChanged,
		forge.EventPullReadyForReview, forge.EventPullReviewRequested:
		p := ev.Pull
		if p == nil || p.State != forge.StateOpen || p.HeadSHA == "" {
			return nil, nil
		}
		if p.Draft && !opts.ReviewDrafts {
			return nil, nil
		}
		self, err := fg.Self(ctx)
		if err != nil {
			return nil, err
		}
		if strings.EqualFold(self.Login, p.Author.Login) {
			return nil, nil
		}
		return []features.Trigger{trigger(*p, false)}, nil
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
	cmd, ok := forge.ParseCommand(c.Body, f.Trigger)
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
	in := featurekit.ReviewInputs{
		ChangedFiles:         make([]featurekit.ChangedFile, 0, len(diff.Files)),
		FilesTruncated:       diff.Truncated,
		RequestChangesPosted: verdictAllowed(job.Mode, parseOptions(job.Options), fg.Capabilities()),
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

// decodeResult is strict: the schema forbids extra fields, so one here
// means the result did not come through the validated path.
func decodeResult(raw json.RawMessage) (featurekit.ReviewResult, error) {
	var r featurekit.ReviewResult
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, fmt.Errorf("the review result cannot be read: %w", err)
	}
	if dec.More() {
		return r, fmt.Errorf("the review result has data after the JSON object")
	}
	return r, nil
}
