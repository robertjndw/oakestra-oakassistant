package legacyimport

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/enrichplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/fixplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/reviewfmt"
	"github.com/robertjndw/oakestra-oakassistant/internal/triageplan"
)

// Feature ids as repo_features and jobs stored them.
const (
	FeatureReview  = featurekit.PRReviewID
	FeatureTriage  = "issue_triage"
	FeatureEnrich  = "bug_enrichment"
	FeatureFix     = featurekit.FixIssueID
	modeOff        = "off"
	modeSuggest    = "suggest"
	modeApply      = "apply"
	defaultMode    = modeSuggest
	maxRepoPerFlow = 100
)

// Features lists the fixed features in the order the import handles them:
// enrichment before triage, whose start_workflow names the enrichment
// workflow of the same repository.
var Features = []string{FeatureReview, FeatureEnrich, FeatureTriage, FeatureFix}

// The options below are what the features read at run time: a stored
// value the feature ignored (out of range, wrong type, unknown key) is
// ignored here too, so a workflow does exactly what the feature did, and
// the import names every such value as a problem instead of dropping it
// silently.

// reviewOptions are pr_review's effective options.
type reviewOptions struct {
	AutoReview        bool
	ReviewDrafts      bool
	RequestChanges    bool
	InlineMinSeverity string
	MaxInlineComments int
	Instructions      string
	CommentTemplate   string
	SummaryTemplate   string
}

type storedReview struct {
	AutoReview        bool   `json:"auto_review"`
	ReviewDrafts      bool   `json:"review_drafts"`
	RequestChanges    *bool  `json:"request_changes"`
	InlineMinSeverity string `json:"inline_min_severity"`
	MaxInlineComments *int   `json:"max_inline_comments"`
	Instructions      string `json:"instructions"`
	CommentTemplate   string `json:"comment_template"`
	SummaryTemplate   string `json:"summary_template"`
}

func parseReview(raw json.RawMessage) (o reviewOptions, problems []string) {
	var s storedReview
	probs := lenient(raw, &s)
	l := reviewfmt.Layout{InlineMinSeverity: s.InlineMinSeverity, MaxInlineComments: s.MaxInlineComments}
	o = reviewOptions{AutoReview: s.AutoReview, ReviewDrafts: s.ReviewDrafts,
		RequestChanges: s.RequestChanges == nil || *s.RequestChanges, InlineMinSeverity: reviewfmt.DefaultInlineMinSeverity,
		MaxInlineComments: l.MaxInline(), Instructions: clip(strings.TrimSpace(s.Instructions), reviewfmt.MaxInstructions),
		CommentTemplate: s.CommentTemplate, SummaryTemplate: s.SummaryTemplate}
	if reviewfmt.ValidSeverity(s.InlineMinSeverity) {
		o.InlineMinSeverity = s.InlineMinSeverity
	} else if s.InlineMinSeverity != "" {
		probs = append(probs, fmt.Sprintf("inline_min_severity %q is not a severity, so the default minor is used", s.InlineMinSeverity))
	}
	if s.MaxInlineComments != nil && *s.MaxInlineComments != o.MaxInlineComments {
		probs = append(probs, fmt.Sprintf("max_inline_comments %d is out of range, so %d is used", *s.MaxInlineComments, o.MaxInlineComments))
	}
	if utf8.RuneCountInString(strings.TrimSpace(s.Instructions)) > reviewfmt.MaxInstructions {
		probs = append(probs, fmt.Sprintf("instructions are longer than %d characters and were cut there", reviewfmt.MaxInstructions))
	}
	if err := reviewfmt.ValidateTemplate("comment_template", s.CommentTemplate, reviewfmt.CommentPlaceholders, reviewfmt.MaxCommentTemplate); err != nil {
		probs = append(probs, err.Error()+"; the built-in layout is used")
		o.CommentTemplate = ""
	}
	if err := reviewfmt.ValidateTemplate("summary_template", s.SummaryTemplate, reviewfmt.SummaryPlaceholders, reviewfmt.MaxSummaryTemplate); err != nil {
		probs = append(probs, err.Error()+"; the built-in layout is used")
		o.SummaryTemplate = ""
	}
	return o, probs
}

// triageOptions are issue_triage's effective options.
type triageOptions struct {
	LabelAllowlist    []string
	LabelDenylist     []string
	MaxLabels         int
	Assign            bool
	MinConfidence     float64
	IssueType         bool
	Depth             string
	LabelInstructions map[string]string
	NeedsInfoLabel    string
	Comment           string
}

func parseTriage(raw json.RawMessage) (o triageOptions, problems []string) {
	var s triageplan.Options
	probs := lenient(raw, &s)
	o = triageOptions{LabelAllowlist: labelList(s.LabelAllowlist, "label_allowlist", &probs),
		LabelDenylist: labelList(s.LabelDenylist, "label_denylist", &probs), MaxLabels: s.MaxCount(), Assign: s.AssignOn(),
		MinConfidence: s.Threshold(), IssueType: s.TypeOn(), Depth: s.DepthMode(), LabelInstructions: map[string]string{},
		NeedsInfoLabel: strings.TrimSpace(s.NeedsInfoLabel), Comment: s.CommentMode()}
	if s.MaxLabels != nil && *s.MaxLabels != o.MaxLabels {
		probs = append(probs, fmt.Sprintf("max_labels %d is out of range, so %d is used", *s.MaxLabels, o.MaxLabels))
	}
	if s.MinConfidence != nil && *s.MinConfidence != o.MinConfidence {
		probs = append(probs, fmt.Sprintf("min_confidence %g is out of range, so %g is used", *s.MinConfidence, o.MinConfidence))
	}
	if s.Depth != "" && s.Depth != o.Depth {
		probs = append(probs, fmt.Sprintf("depth %q is unknown, so %q is used", s.Depth, o.Depth))
	}
	if s.Comment != "" && s.Comment != o.Comment {
		probs = append(probs, fmt.Sprintf("comment %q is unknown, so %q is used", s.Comment, o.Comment))
	}
	if len(o.LabelAllowlist) > 0 && len(o.LabelDenylist) > 0 {
		probs = append(probs, "label_allowlist and label_denylist are both set; both are kept, as the feature used them")
	}
	// The feature matched rules by lower-cased, trimmed name, so that is
	// what the step gets; empty rules never applied.
	maps.Copy(o.LabelInstructions, s.Rules())
	for name, text := range s.LabelInstructions {
		if strings.TrimSpace(name) == "" || strings.TrimSpace(text) == "" {
			probs = append(probs, fmt.Sprintf("label_instructions: the empty rule for %q never applied and is left out", name))
		}
	}
	if o.NeedsInfoLabel != "" && !validLabel(o.NeedsInfoLabel) {
		probs = append(probs, fmt.Sprintf("needs_info_label %q is not a label name", o.NeedsInfoLabel))
	}
	return o, probs
}

// enrichOptions are bug_enrichment's effective options.
type enrichOptions struct {
	BugLabel             string
	ReproducedLabel      string
	CannotReproduceLabel string
}

func parseEnrich(raw json.RawMessage) (o enrichOptions, problems []string) {
	var s enrichplan.Options
	probs := lenient(raw, &s)
	o = enrichOptions{BugLabel: s.BugLabelName(), ReproducedLabel: s.ReproducedLabelName(),
		CannotReproduceLabel: s.CannotReproduceLabelName()}
	for field, v := range map[string]string{"bug_label": o.BugLabel, "reproduced_label": o.ReproducedLabel,
		"cannot_reproduce_label": o.CannotReproduceLabel} {
		if v != "" && !validLabel(v) {
			probs = append(probs, fmt.Sprintf("%s %q is not a label name", field, v))
		}
	}
	sort.Strings(probs)
	return o, probs
}

// fixOptions are fix_issue's effective options.
type fixOptions struct {
	RequireApproval   bool
	Approvers         []string
	Draft             bool
	RequestReview     bool
	PRLabels          []string
	BranchPrefix      string
	MaxChangedFiles   int
	MaxFeedbackRounds int
	ProtectedPaths    []string
	PlanExpiryDays    int
	Instructions      string
}

type storedFix struct {
	RequireApproval   *bool    `json:"require_approval,omitempty"`
	Approvers         []string `json:"approvers,omitempty"`
	Draft             *bool    `json:"draft,omitempty"`
	RequestReview     *bool    `json:"request_review,omitempty"`
	PRLabels          []string `json:"pr_labels,omitempty"`
	BranchPrefix      *string  `json:"branch_prefix,omitempty"`
	MaxChangedFiles   *int     `json:"max_changed_files,omitempty"`
	MaxFeedbackRounds *int     `json:"max_feedback_rounds,omitempty"`
	ProtectedPaths    []string `json:"protected_paths,omitempty"`
	PlanExpiryDays    *int     `json:"plan_expiry_days,omitempty"`
	Instructions      string   `json:"instructions,omitempty"`
}

// Bounds of fix_issue's options, as the feature enforced them.
const (
	defaultFeedbackRounds = 5
	maxFeedbackRounds     = 20
	defaultPlanExpiryDays = 14
	maxPlanExpiryDays     = 90
	maxFixInstructions    = 4000
	maxBranchPrefixLen    = 50
)

// loginRe is the feature's check of an approver; a login it refused was
// never stored, one stored by an older version simply never matched.
var loginRe = regexp.MustCompile(`^@?[A-Za-z0-9][A-Za-z0-9_.\[\]-]*$`)

func parseFix(raw json.RawMessage) (o fixOptions, problems []string) {
	var s storedFix
	probs := lenient(raw, &s)
	o = fixOptions{RequireApproval: boolOr(s.RequireApproval, true), Draft: boolOr(s.Draft, true),
		RequestReview: boolOr(s.RequestReview, true), PRLabels: labelList(s.PRLabels, "pr_labels", &probs),
		BranchPrefix:      fixplan.DefaultBranchPrefix,
		MaxChangedFiles:   intIn(s.MaxChangedFiles, fixplan.DefaultMaxChangedFiles, 1, fixplan.MaxChangedFilesLimit, "max_changed_files", &probs),
		MaxFeedbackRounds: intIn(s.MaxFeedbackRounds, defaultFeedbackRounds, 0, maxFeedbackRounds, "max_feedback_rounds", &probs),
		PlanExpiryDays:    intIn(s.PlanExpiryDays, defaultPlanExpiryDays, 1, maxPlanExpiryDays, "plan_expiry_days", &probs),
		ProtectedPaths:    []string{fixplan.DefaultProtectedPath},
		Instructions:      clip(strings.TrimSpace(s.Instructions), maxFixInstructions)}
	if s.BranchPrefix != nil {
		p := *s.BranchPrefix
		if utf8.RuneCountInString(p) <= maxBranchPrefixLen && forge.ValidBranchName(p+"issue-1") == nil {
			o.BranchPrefix = p
		} else {
			probs = append(probs, fmt.Sprintf("branch_prefix %q does not make a valid branch name, so %q is used", p, fixplan.DefaultBranchPrefix))
		}
	}
	if s.ProtectedPaths != nil {
		o.ProtectedPaths = slices.Clone(s.ProtectedPaths)
	}
	// Approvers are compared with logins without their "@", as the
	// feature did; one that can never be a login is named.
	for _, a := range s.Approvers {
		if !loginRe.MatchString(a) || len(a) > featurekit.MaxLoginLen {
			probs = append(probs, fmt.Sprintf("approvers: %q is not a login and never matched anyone; it is left out", a))
			continue
		}
		o.Approvers = append(o.Approvers, strings.TrimPrefix(a, "@"))
	}
	if utf8.RuneCountInString(strings.TrimSpace(s.Instructions)) > maxFixInstructions {
		probs = append(probs, fmt.Sprintf("instructions are longer than %d characters and were cut there", maxFixInstructions))
	}
	return o, probs
}

// lenient decodes raw as the features did (json.Unmarshal into the
// options, errors ignored) and returns what the strict check would have
// refused: unknown keys, wrong types, a document that is not an object.
func lenient(raw json.RawMessage, v any) []string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	_ = json.Unmarshal(raw, v)
	var probs []string
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return []string{"the stored options are not a JSON object, so the defaults are used"}
	}
	known := jsonFields(reflect.TypeOf(v).Elem())
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !known[k] {
			probs = append(probs, fmt.Sprintf("the option %q is unknown and was ignored", k))
		}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(reflect.New(reflect.TypeOf(v).Elem()).Interface()); err != nil {
		if te, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
			probs = append(probs, fmt.Sprintf("the option %q has the wrong type and was ignored", te.Field))
		}
	}
	return probs
}

func jsonFields(t reflect.Type) map[string]bool {
	out := map[string]bool{}
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name != "" && name != "-" {
			out[name] = true
		}
	}
	return out
}

func boolOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

func intIn(p *int, def, lo, hi int, field string, probs *[]string) int {
	if p == nil {
		return def
	}
	if *p < lo || *p > hi {
		*probs = append(*probs, fmt.Sprintf("%s %d is out of range (%d to %d), so %d is used", field, *p, lo, hi, def))
		return def
	}
	return *p
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func validLabel(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > featurekit.MaxLabelLen {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// labelList keeps the names a label can have; the features compared the
// others with the repository's labels, where they never matched.
func labelList(in []string, field string, probs *[]string) []string {
	out := []string{}
	for _, l := range in {
		if !validLabel(l) {
			*probs = append(*probs, fmt.Sprintf("%s: %q is not a label name and never matched a label; it is left out", field, l))
			continue
		}
		out = append(out, l)
	}
	return out
}
