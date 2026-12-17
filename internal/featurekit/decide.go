package featurekit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// Depths of a triage. Fast lets the decision model make the whole result;
// Thorough runs the agent over the code, with the decision model's answers
// handed in as already decided.
const (
	DepthFast     = "fast"
	DepthThorough = "thorough"
)

// Decisions is the optional decisions block of a result. Only the runner
// writes it: it strips whatever the agent returns under the same key, so
// the block always says what the decision model really answered. No block
// means the language model decided everything.
type Decisions struct {
	Model string `json:"model"`
	// Depth is DepthFast when the decision model made the whole result.
	Depth          string  `json:"depth"`
	DurationMillis int64   `json:"duration_ms"`
	Threshold      float64 `json:"threshold"`
	// Type is the probability per issue type.
	Type map[string]float64 `json:"type,omitempty"`
	// Labels is P(yes) per eligible label asked.
	Labels map[string]float64 `json:"labels,omitempty"`
	// Duplicates is P(same problem) per issue number (as a string).
	Duplicates map[string]float64 `json:"duplicates,omitempty"`
	// Missing is P(missing) per checklist item.
	Missing map[string]float64 `json:"missing,omitempty"`
	// Severity is the probability per severity level.
	Severity map[string]float64 `json:"severity,omitempty"`
}

// DecisionsKey is the result property of the decisions block.
const DecisionsKey = "decisions"

const probabilityMap = `{"type": "object", "additionalProperties": {"type": "number", "minimum": 0, "maximum": 1}}`

// decisionsSchema is the schema of the decisions block. Both issue
// schemas carry it as an optional property, so the server's validation on
// post and before publishing covers it.
var decisionsSchema = `{"type": "object", "additionalProperties": false,
      "description": "Written by the runner, never by the model.",
      "required": ["model", "depth", "duration_ms", "threshold"],
      "properties": {
        "model": {"type": "string", "minLength": 1, "maxLength": 200},
        "depth": {"type": "string", "enum": ["fast", "thorough"]},
        "duration_ms": {"type": "integer", "minimum": 0},
        "threshold": {"type": "number", "minimum": 0, "maximum": 1},
        "type": ` + probabilityMap + `,
        "labels": ` + probabilityMap + `,
        "duplicates": ` + probabilityMap + `,
        "missing": ` + probabilityMap + `,
        "severity": ` + probabilityMap + `
      }}`

// AgentSchema is schema without the decisions property: the agent's finish
// tool must not offer the model a place to claim decisions it did not get.
func AgentSchema(schema json.RawMessage) json.RawMessage {
	var doc map[string]json.RawMessage
	if json.Unmarshal(schema, &doc) != nil {
		return schema
	}
	var props map[string]json.RawMessage
	if json.Unmarshal(doc["properties"], &props) != nil {
		return schema
	}
	if _, ok := props[DecisionsKey]; !ok {
		return schema
	}
	delete(props, DecisionsKey)
	doc["properties"], _ = json.Marshal(props) // raw messages always marshal
	out, err := json.Marshal(doc)
	if err != nil {
		return schema
	}
	return out
}

// Decider is implemented by kits whose results a decision model can decide
// in part or in whole. The runner asks Questions before the checkout, sends
// the request through the job's decision proxy and hands the answers to
// Apply.
type Decider interface {
	// Questions plans the decide request for spec. A plan without
	// questions means there is nothing to ask.
	Questions(spec jobapi.Spec) (DecisionPlan, error)
	// Apply turns the answers into decided result fields.
	Apply(spec jobapi.Spec, plan DecisionPlan, resp jobapi.DecideResponse) (Decided, error)
}

// DecisionPlan is what a Decider wants to ask.
type DecisionPlan struct {
	Request jobapi.DecideRequest
	// Fast is true when the answers may make the whole result, so the
	// runner can skip the checkout and the agent.
	Fast bool
	// Note, when set, is a job event explaining why a fast job runs the
	// agent after all, for example too many labels to ask about.
	Note string
	// Threshold is the probability an answer needs to be used.
	Threshold float64

	labels []string
	dups   []IssueRef
}

// Decided is what the answers settled.
type Decided struct {
	// Complete is true when Fields make the whole result (fast).
	Complete bool
	// Fields are result properties by name, written over the agent's.
	Fields map[string]any
	// Prompt tells the agent what is already decided; "" when nothing is.
	Prompt string
	// Decisions is the block for the result; the runner sets Model, Depth
	// and DurationMillis.
	Decisions Decisions
}

// customTaskNote is the job event of a kit whose task the workflow's author
// rewrote. The decision model only sees the issue and the built-in
// questions, so its answers would stand over the author's words: the
// language model decides everything, under the author's task, as it does
// in Thorough for whatever the decision model left open.
const customTaskNote = "The step's prompt was changed, so the language model decides everything under it and the " +
	"decision model is not asked."

// Overlay writes fields and the decisions block over result (an object;
// "" or null start from an empty one). A decisions key in result is
// replaced, so the agent can never supply its own.
func Overlay(result json.RawMessage, fields map[string]any, block Decisions) (json.RawMessage, error) {
	doc := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(result)) > 0 && string(bytes.TrimSpace(result)) != "null" {
		if err := json.Unmarshal(result, &doc); err != nil {
			return nil, fmt.Errorf("featurekit: the result is not an object: %w", err)
		}
	}
	for k, v := range fields {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		doc[k] = raw
	}
	raw, err := json.Marshal(block)
	if err != nil {
		return nil, err
	}
	doc[DecisionsKey] = raw
	return json.Marshal(doc)
}

// StripDecisions removes a decisions block from a result the agent made.
func StripDecisions(result json.RawMessage) json.RawMessage {
	var doc map[string]json.RawMessage
	if json.Unmarshal(result, &doc) != nil {
		return result
	}
	if _, ok := doc[DecisionsKey]; !ok {
		return result
	}
	delete(doc, DecisionsKey)
	out, err := json.Marshal(doc)
	if err != nil {
		return result
	}
	return out
}

// maxDecisionBody caps the issue text a decision model is shown; the
// title and the start of the description carry what it decides on.
const maxDecisionBody = 24 << 10

// decisionInput is the issue as the decision model sees it. Like every
// prompt it is untrusted text, but the decision model has no tools and
// can only pick among fixed answers, so it is not fenced.
func decisionInput(spec jobapi.Spec) string {
	s := spec.Subject
	var b strings.Builder
	fmt.Fprintf(&b, "Issue #%d in %s, reported by %s\nTitle: %s\n", s.Number, oneLine(spec.Repo.FullName), oneLine(s.Author), oneLine(s.Title))
	if len(s.Labels) > 0 {
		names := make([]string, len(s.Labels))
		for i, l := range s.Labels {
			names[i] = oneLine(l)
		}
		fmt.Fprintf(&b, "Current labels: %s\n", strings.Join(names, ", "))
	}
	b.WriteString("\n")
	if strings.TrimSpace(s.Body) == "" {
		b.WriteString("(The description is empty.)\n")
	} else {
		b.WriteString(clipBytes(strings.ToValidUTF8(s.Body, "�"), maxDecisionBody))
	}
	return clipBytes(b.String(), jobapi.MaxDecisionInput)
}

// clipBytes cuts s to at most n bytes at a rune boundary.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for s != "" && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// percent renders a probability as a whole percentage.
func percent(p float64) string { return fmt.Sprintf("%d%%", int(math.Round(p*100))) }

func clamp01(f float64) float64 { return min(1, max(0, f)) }

// probabilitiesOf keeps the probabilities of the asked names, clamped: the
// engine may add keys or round outside [0, 1], and either would fail the
// result schema and throw away a good decision.
func probabilitiesOf(in map[string]float64, names []string) map[string]float64 {
	out := make(map[string]float64, len(names))
	for _, n := range names {
		if p, ok := in[n]; ok {
			out[n] = clamp01(p)
		}
	}
	return out
}

func optionNames(opts []jobapi.DecisionOption) []string {
	out := make([]string, len(opts))
	for i, o := range opts {
		out[i] = o.Name
	}
	return out
}

// decidedPrompt renders the already decided answers for the agent. The
// values include names from the repository, so they are fenced.
func decidedPrompt(lines []string, rest string) string {
	if len(lines) == 0 {
		return ""
	}
	var u strings.Builder
	u.WriteString("\n## Already decided\n\nA decision model already answered part of this task. Its answers below are " +
		"final: the runner writes them over whatever you return for these fields, so do not spend effort on them and " +
		"keep your other statements consistent with them.\n\n")
	u.WriteString(agent.Fence("decided answers", strings.Join(lines, "\n"), 8<<10))
	u.WriteString("\n")
	if rest != "" {
		u.WriteString("\n" + rest + "\n")
	}
	return u.String()
}

var (
	_ Decider = issueTriageKit{}
	_ Decider = bugEnrichmentKit{}
)
