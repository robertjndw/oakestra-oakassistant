package triageplan

import (
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// Option defaults.
const (
	DefaultMaxLabels     = 3
	DefaultMinConfidence = 0.7
	MaxListedLabels      = 100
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

// CommentMode is when the comment is posted, always by default.
func (o Options) CommentMode() string {
	if o.Comment == CommentWhenNeeded || o.Comment == CommentNever {
		return o.Comment
	}
	return CommentAlways
}

// DefaultOptions is Options with every key at its default.
const DefaultOptions = `{"label_allowlist":[],"label_denylist":[],"max_labels":3,"assign":true,"issue_type":true,"min_confidence":0.7,"depth":"fast","label_instructions":{},"needs_info_label":"","comment":"always"}`

// MaxInstructedLabels caps label_instructions, like the allow and deny
// lists.
const MaxInstructedLabels = 100

// Rules is LabelInstructions keyed by lower-cased, trimmed name.
func (o Options) Rules() map[string]string {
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

// DepthMode is the repository's triage depth.
func (o Options) DepthMode() string {
	if o.Depth == featurekit.DepthThorough {
		return featurekit.DepthThorough
	}
	return DefaultDepth
}

// MaxCount is the most labels one triage may choose.
func (o Options) MaxCount() int {
	if o.MaxLabels == nil {
		return DefaultMaxLabels
	}
	return min(max(*o.MaxLabels, 0), featurekit.MaxTriageLabels)
}

// AssignOn reports whether an assignee is offered.
func (o Options) AssignOn() bool { return o.Assign == nil || *o.Assign }

// TypeOn reports whether an issue type is offered.
func (o Options) TypeOn() bool { return o.IssueType == nil || *o.IssueType }

// Threshold is the confidence labels and the assignee need.
func (o Options) Threshold() float64 {
	if o.MinConfidence == nil {
		return DefaultMinConfidence
	}
	return min(max(*o.MinConfidence, 0), 1)
}

// Eligible is the repository's labels minus what the allow or deny
// list excludes, keyed by lower-cased name.
func (o Options) Eligible(labels []forge.Label) map[string]forge.Label {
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
