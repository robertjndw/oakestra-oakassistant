package legacyimport

import (
	"fmt"
	"maps"
	"slices"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// There is one built-in template per feature, and every option of the
// feature is one of its settings: a builder takes the template, sets the
// settings to the options and leaves its steps and structure as they are.
// The switches that give a workflow its rights follow the mode alone, so a
// workflow never does more than the mode it replaces: suggest gets
// apply_changes and request_changes off and after_plan stop whatever the
// options say, off gets no workflow at all.

// templateOf names the template of a feature.
func templateOf(feature string) string {
	switch feature {
	case FeatureReview:
		return "review"
	case FeatureTriage:
		return "triage"
	case FeatureEnrich:
		return "enrichment"
	case FeatureFix:
		return "fix-issue"
	}
	return ""
}

func loadTemplate(feature string) (*workflow.Definition, error) {
	id := templateOf(feature)
	t, ok := workflow.LookupTemplate(id)
	if !ok {
		return nil, fmt.Errorf("legacyimport: no template %s", id)
	}
	return t.Definition()
}

// settings sets each value on d, failing on a setting the template lacks:
// an option that found no place would be dropped silently.
func settings(d *workflow.Definition, values map[string]any) (*workflow.Definition, error) {
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if err := d.SetSetting(name, values[name]); err != nil {
			return nil, fmt.Errorf("legacyimport: %w", err)
		}
	}
	return normalize(d)
}

// buildReview is pr_review in mode with its options.
func buildReview(mode string, o reviewOptions) (*workflow.Definition, error) {
	d, err := loadTemplate(FeatureReview)
	if err != nil {
		return nil, err
	}
	return settings(d, map[string]any{
		// Suggest mode never requested changes, whatever the option said.
		"request_changes":     mode == modeApply && o.RequestChanges,
		"auto_review":         o.AutoReview,
		"review_drafts":       o.ReviewDrafts,
		"instructions":        o.Instructions,
		"inline_min_severity": o.InlineMinSeverity,
		"max_inline_comments": o.MaxInlineComments,
		"comment_template":    o.CommentTemplate,
		"summary_template":    o.SummaryTemplate,
	})
}

// buildTriage is issue_triage in mode with its options; enrichment names
// the workflow that enriches the same repositories, "" where bug
// enrichment is off, which switches the start_workflow step off.
func buildTriage(mode string, o triageOptions, enrichment string) (*workflow.Definition, error) {
	d, err := loadTemplate(FeatureTriage)
	if err != nil {
		return nil, err
	}
	rules := map[string]any{}
	for k, v := range o.LabelInstructions {
		rules[k] = v
	}
	// In suggest mode the comment is all triage writes, so the template
	// posts it whatever the comment option says, as the feature did; the
	// setting still carries the option, so the workflow shows what was set.
	return settings(d, map[string]any{
		"apply_changes":       mode == modeApply,
		"label_allowlist":     o.LabelAllowlist,
		"label_denylist":      o.LabelDenylist,
		"max_labels":          o.MaxLabels,
		"assign":              o.Assign,
		"min_confidence":      o.MinConfidence,
		"issue_type":          o.IssueType,
		"depth":               o.Depth,
		"label_instructions":  rules,
		"needs_info_label":    o.NeedsInfoLabel,
		"comment":             o.Comment,
		"enrichment_workflow": enrichment,
	})
}

// buildEnrich is bug_enrichment in mode with its options. An empty bug
// label switches the issue event triggers off: only triage's follow-up
// and the command start it then, as the feature had it.
func buildEnrich(mode string, o enrichOptions) (*workflow.Definition, error) {
	d, err := loadTemplate(FeatureEnrich)
	if err != nil {
		return nil, err
	}
	return settings(d, map[string]any{
		"apply_changes":          mode == modeApply,
		"bug_label":              o.BugLabel,
		"reproduced_label":       o.ReproducedLabel,
		"cannot_reproduce_label": o.CannotReproduceLabel,
	})
}

// afterPlan is what follows a fix's plan in mode: in suggest mode a fix
// never writes code, so require_approval only decides between asking and
// building in apply mode.
func afterPlan(mode string, o fixOptions) string {
	switch {
	case mode != modeApply:
		return workflow.AfterPlanStop
	case o.RequireApproval:
		return workflow.AfterPlanAsk
	}
	return workflow.AfterPlanBuild
}

// buildFix is fix_issue in mode with its options. The approvers narrow
// whatever starts (/oak fix), approves, revises, gives feedback and stops,
// in every mode, as fix_issue's approvers did; the assignment trigger stays
// open, as it was: assigning the assistant was never limited to approvers.
func buildFix(mode string, o fixOptions) (*workflow.Definition, error) {
	d, err := loadTemplate(FeatureFix)
	if err != nil {
		return nil, err
	}
	return settings(d, map[string]any{
		"after_plan":          afterPlan(mode, o),
		"approvers":           o.Approvers,
		"plan_expiry_days":    o.PlanExpiryDays,
		"draft":               o.Draft,
		"request_review":      o.RequestReview,
		"pr_labels":           o.PRLabels,
		"branch_prefix":       o.BranchPrefix,
		"max_changed_files":   o.MaxChangedFiles,
		"max_feedback_rounds": o.MaxFeedbackRounds,
		"protected_paths":     o.ProtectedPaths,
		"instructions":        o.Instructions,
	})
}

func strs(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

// normalize round-trips d through its canonical JSON, so values set here
// take the types a decoded definition has.
func normalize(d *workflow.Definition) (*workflow.Definition, error) {
	raw, err := d.Encode()
	if err != nil {
		return nil, err
	}
	return workflow.DecodeJSON(raw)
}
