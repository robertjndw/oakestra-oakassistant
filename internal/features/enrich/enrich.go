package enrich

import (
	"bytes"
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
	DefaultBugLabel             = "bug"
	DefaultReproducedLabel      = "reproduced"
	DefaultCannotReproduceLabel = "cannot-reproduce"
)

// Options are the feature options of a repository. Pointers tell an
// absent key (default) from an explicit "" (off).
type Options struct {
	// BugLabel starts an enrichment when an issue has it on
	// issue_opened, issue_reopened or issue_updated; "" turns that
	// trigger off.
	BugLabel *string `json:"bug_label,omitempty"`
	// ReproducedLabel and CannotReproduceLabel are set in apply mode after
	// a reproduction attempt, if the repository has them; "" turns either
	// off.
	ReproducedLabel      *string `json:"reproduced_label,omitempty"`
	CannotReproduceLabel *string `json:"cannot_reproduce_label,omitempty"`
}

// DefaultOptions is Options with every key at its default.
const DefaultOptions = `{"bug_label":"bug","reproduced_label":"reproduced","cannot_reproduce_label":"cannot-reproduce"}`

func parseOptions(raw json.RawMessage) Options {
	var o Options
	if len(raw) > 0 {
		// Validated when written; an older shape falls back to defaults.
		_ = json.Unmarshal(raw, &o)
	}
	return o
}

func orDefault(p *string, def string) string {
	if p == nil {
		return def
	}
	return strings.TrimSpace(*p)
}

func (o Options) bugLabel() string { return orDefault(o.BugLabel, DefaultBugLabel) }

func (o Options) reproducedLabel() string {
	return orDefault(o.ReproducedLabel, DefaultReproducedLabel)
}

func (o Options) cannotReproduceLabel() string {
	return orDefault(o.CannotReproduceLabel, DefaultCannotReproduceLabel)
}

// CommandName is the comment command that asks for enrichment.
const CommandName = "enrich"

// Marker is the hidden key of the enrichment comment on an issue.
const Marker = "oakassistant:" + featurekit.BugEnrichmentID

// Feature implements features.Feature for bug_enrichment.
type Feature struct {
	// Trigger starts comment commands; forge.DefaultTrigger when empty.
	Trigger string
	// Now is the clock of manual keys; time.Now when nil.
	Now func() time.Time
}

// New returns the feature.
func New() *Feature { return &Feature{} }

var _ features.Feature = (*Feature)(nil)

// Info implements features.Feature.
func (*Feature) Info() features.Info {
	info := features.BugEnrichmentInfo
	info.DefaultOptions = json.RawMessage(DefaultOptions)
	return info
}

// ResultSchema implements features.Feature.
func (*Feature) ResultSchema() json.RawMessage { return featurekit.BugEnrichmentSchema() }

// ValidateOptions implements features.Feature.
func (*Feature) ValidateOptions(raw json.RawMessage) error {
	var o Options
	if err := features.DecodeOptions(raw, &o); err != nil {
		return err
	}
	for field, v := range map[string]*string{"bug_label": o.BugLabel, "reproduced_label": o.ReproducedLabel,
		"cannot_reproduce_label": o.CannotReproduceLabel} {
		if v == nil || *v == "" {
			continue
		}
		if strings.TrimSpace(*v) == "" || len(*v) > featurekit.MaxLabelLen ||
			strings.ContainsFunc(*v, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return fmt.Errorf("%s must be a label name of 1 to %d characters without control characters, or \"\" to turn it off",
				field, featurekit.MaxLabelLen)
		}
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
func (f *Feature) Triggers(ctx context.Context, fg forge.Forge, repo forge.Repository, ev forge.Event, _ features.Mode, options json.RawMessage) ([]features.Trigger, error) {
	switch ev.Kind {
	case forge.EventIssueOpened, forge.EventIssueReopened, forge.EventIssueUpdated:
		label := parseOptions(options).bugLabel()
		if label == "" || ev.Issue == nil || !features.HasLabel(ev.Issue.Labels, label) {
			return nil, nil
		}
		ok, err := features.IssueEligible(ctx, fg, ev)
		if err != nil || !ok {
			return nil, err
		}
		// One automatic enrichment per issue: every later update of a bug
		// (comments bump it too, the bot's own included) dedupes onto the
		// same key, and so does triage's follow-up.
		return []features.Trigger{features.IssueTrigger(*ev.Issue, features.KeyBugReport, false)}, nil
	case forge.EventCommentCreated:
		is, ok, err := features.IssueCommand(ctx, fg, repo.Repo, ev, f.Trigger, CommandName)
		if err != nil || !ok {
			return nil, err
		}
		return []features.Trigger{features.IssueTrigger(is, ev.TriggerID(), true)}, nil
	default:
		return nil, nil
	}
}

// ManualTrigger implements features.Feature.
func (f *Feature) ManualTrigger(ctx context.Context, fg forge.Forge, repo forge.Repository, number int) (features.Trigger, error) {
	is, err := fg.GetIssue(ctx, repo.Repo, number)
	if err != nil {
		return features.Trigger{}, err
	}
	return features.IssueTrigger(is, features.ManualKey(f.now()), true), nil
}

// Prepare implements features.Feature. Reproduction is asked for only
// when the repository enabled it; the checkout is the default branch head,
// so nothing from a fork is ever run, and the runner falls back to a
// static analysis when its privilege separation is not active.
func (*Feature) Prepare(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job) (features.Prepared, error) {
	if job.Subject.Pull {
		return features.Prepared{}, features.Permanent(errors.New("bug enrichment runs on issues only"))
	}
	ic, err := features.ReadIssue(ctx, fg, repo.Repo, job.Subject.Number, job.DryRun)
	if err != nil {
		return features.Prepared{}, err
	}
	inputs, err := json.Marshal(featurekit.EnrichInputs{ReproductionRequested: repo.Reproduce})
	if err != nil {
		return features.Prepared{}, err
	}
	toolSet := jobapi.ToolSetReadOnly
	if repo.Reproduce {
		toolSet = jobapi.ToolSetRun
	}
	return features.Prepared{Subject: ic.Subject(), Comments: ic.Comments, Refs: ic.Refs(), Inputs: inputs,
		ToolSet: toolSet}, nil
}

func decodeResult(raw json.RawMessage) (featurekit.EnrichResult, error) {
	var r featurekit.EnrichResult
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, fmt.Errorf("the enrichment result cannot be read: %w", err)
	}
	if dec.More() {
		return r, fmt.Errorf("the enrichment result has data after the JSON object")
	}
	return r, nil
}
