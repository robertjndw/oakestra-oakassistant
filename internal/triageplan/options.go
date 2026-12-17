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
)

// Options are the triage step's inputs. Pointers tell an absent input
// (default) from an explicit zero.
type Options struct {
	// LabelAllowlist limits the labels triage may choose to these names;
	// empty means every label of the repository. Exclusive with
	// LabelDenylist.
	LabelAllowlist []string `json:"label_allowlist,omitempty"`
	// LabelDenylist names labels triage must never choose.
	LabelDenylist []string `json:"label_denylist,omitempty"`
	// MaxLabels caps the labels per issue (default 3, 0 to 10).
	MaxLabels *int `json:"max_labels,omitempty"`
	// MinConfidence is the confidence (0 to 1) the result needs before
	// labels, an assignee and an issue type are offered (default 0.7). A
	// decision model keeps labels, duplicates and missing items at this
	// probability too, and a label it decided on that probability alone is
	// offered.
	MinConfidence *float64 `json:"min_confidence,omitempty"`
	// Depth is fast (default) or thorough. Fast lets the decision model
	// make the whole triage when one is available; thorough always runs
	// the language model over the code.
	Depth string `json:"depth,omitempty"`
	// LabelInstructions maps a label name (any case) to the admins' rule
	// for when it applies, handed to both models next to the description.
	LabelInstructions map[string]string `json:"label_instructions,omitempty"`
	// NeedsInfoLabel is a repository label offered for a bug whose report
	// lacks information; empty (the default) offers none.
	NeedsInfoLabel string `json:"needs_info_label,omitempty"`
}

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
