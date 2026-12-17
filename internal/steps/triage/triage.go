package triage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/issuekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/triageplan"
)

// StepType is the id of the step type in the catalog.
const StepType = "triage"

// Triage is the agent step type triage: the model works out the issue's
// type, labels, duplicates and assignee candidates in a job, and Finalize
// checks all of it against the forge as it is now (labels the repository
// has and the lists allow, assignable users, real duplicates, the
// confidence) and renders the comment. What is written is up to the steps
// that take its outputs (forge.comment, forge.add_labels, forge.assign,
// forge.set_issue_type).
type Triage struct {
	// Trigger starts comment commands, for the footer of a fast triage.
	Trigger string
}

// New returns the triage step type.
func New(trigger string) *Triage {
	if trigger == "" {
		trigger = forge.DefaultTrigger
	}
	return &Triage{Trigger: trigger}
}

var (
	_ steps.AgentStep      = (*Triage)(nil)
	_ steps.OutcomeChecker = (*Triage)(nil)
	_ steps.StartChecker   = (*Triage)(nil)
	_ steps.Wording        = (*Triage)(nil)
)

// StepsWording implements steps.Wording.
func (*Triage) StepsWording() (what, setting string) { return "triage", "issue triage" }

// ResultSchema implements steps.AgentStep.
func (*Triage) ResultSchema(steps.Env) (json.RawMessage, error) {
	return featurekit.IssueTriageSchema(), nil
}

// options reads the step's inputs as triageplan.Options.
func options(in map[string]any) triageplan.Options {
	var o triageplan.Options
	o.LabelAllowlist = stringList(in["label_allowlist"])
	o.LabelDenylist = stringList(in["label_denylist"])
	if n, ok := intOf(in["max_labels"]); ok {
		o.MaxLabels = &n
	}
	if b, ok := in["assign"].(bool); ok {
		o.Assign = &b
	}
	if f, ok := floatOf(in["min_confidence"]); ok {
		o.MinConfidence = &f
	}
	if b, ok := in["issue_type"].(bool); ok {
		o.IssueType = &b
	}
	o.Depth, _ = in["depth"].(string)
	if m, ok := in["label_instructions"].(map[string]any); ok {
		o.LabelInstructions = map[string]string{}
		for k, v := range m {
			if s, ok := v.(string); ok {
				o.LabelInstructions[k] = s
			}
		}
	}
	o.NeedsInfoLabel, _ = in["needs_info_label"].(string)
	o.Comment, _ = in["comment"].(string)
	return o
}

func applying(in map[string]any) bool {
	b, _ := in["apply"].(bool)
	return b
}

// thorough reports whether the run was started by "/oak triage thorough".
// The command is part of the run's event, so the request survives until
// Prepare with nothing stored for it; each command is its own run, so a
// plain and a thorough command never collapse into one.
func thorough(env steps.Env) bool {
	ev, _ := env.Data["event"].(map[string]any)
	cmd, _ := ev["command"].(map[string]any)
	if name, _ := cmd["name"].(string); name != "triage" {
		return false
	}
	args, _ := cmd["args"].(string)
	word, _, _ := strings.Cut(strings.TrimSpace(args), " ")
	return strings.EqualFold(strings.TrimRight(word, ".,:;!?"), triageplan.ArgThorough)
}

// Prepare implements steps.AgentStep.
func (*Triage) Prepare(ctx context.Context, env steps.Env) (jobs.Prepared, error) {
	if env.Item.Subject.Pull {
		return jobs.Prepared{}, steps.Skip("Issue triage runs on issues only.")
	}
	ic, err := issuekit.ReadIssue(ctx, env.Forge, env.Repository.Repo, env.Item.Subject.Number, env.Run.DryRun)
	if errors.Is(err, issuekit.ErrClosed) {
		return jobs.Prepared{}, steps.Skip("%s", issuekit.ClosedSentence)
	}
	if err != nil {
		return jobs.Prepared{}, err
	}
	in, err := triageplan.Inputs(ctx, env.Forge, env.Repository.Repo, env.Item.Subject.Number, ic.Issue.Title,
		options(env.Inputs), thorough(env))
	if err != nil {
		return jobs.Prepared{}, err
	}
	if in.Prompt, err = featurekit.CustomTask(env.Inputs["prompt"], featurekit.TriagePrompt); err != nil {
		return jobs.Prepared{}, steps.Fail("The step's prompt could not be read.", err)
	}
	inputs, err := json.Marshal(in)
	if err != nil {
		return jobs.Prepared{}, err
	}
	mode := "suggest"
	if applying(env.Inputs) {
		mode = "apply"
	}
	return jobs.Prepared{Mode: mode, Subject: ic.Subject(), Comments: ic.Comments, Refs: ic.Refs(), Inputs: inputs,
		ToolSet: jobapi.ToolSetReadOnly, Checkout: jobs.CheckoutDefaultHead, Needs: featurekit.TaskNeeds(in.Prompt)}, nil
}

// Finalize implements steps.AgentStep. The outputs are what the model's
// result comes to once the forge has been asked again; whatever was dropped
// is named in the step's preview.
func (t *Triage) Finalize(ctx context.Context, env steps.Env, res steps.AgentResult) (steps.Result, error) {
	r, err := issuekit.DecodeResult[featurekit.TriageResult](res.Result, "the triage result")
	if err != nil {
		return steps.Result{}, steps.Fail("The model's triage could not be read.", err)
	}
	if env.Item.Subject.Pull {
		return steps.Result{}, steps.Fail("Issue triage runs on issues only.", nil)
	}
	apply := applying(env.Inputs)
	p, err := triageplan.Build(ctx, env.Forge, env.Repository.Repo, env.Item.Subject.Number, options(env.Inputs), apply, r)
	if err != nil {
		return steps.Result{}, err
	}
	p.Trigger = t.Trigger
	caps := env.Forge.Capabilities()
	body := safetext.CapComment(triageplan.Render(p), caps)
	skip := p.SkipComment()
	// The variant for a forge that refuses the issue type. The type is set
	// before the comment (as the issue_triage feature did), so the comment never
	// says "issue type set" for a type that was refused; the template picks the
	// variant by the refused output of forge.set_issue_type.
	rp := p.WithoutIssueType()
	refusedBody := safetext.CapComment(triageplan.Render(rp), caps)
	refusedSkip := rp.SkipComment()
	notes := p.Notes
	if skip != "" {
		notes = append(slices.Clone(notes), skip)
	}
	labels := p.SetLabels
	if labels == nil {
		labels = []string{}
	}
	out := map[string]any{
		"result":               r,
		"type":                 r.Type,
		"confidence":           r.Confidence,
		"labels":               labels,
		"comment":              body,
		"post_comment":         skip == "",
		"comment_refused":      refusedBody,
		"post_comment_refused": refusedSkip == "",
	}
	pv := steps.Preview{Kind: "comment", Body: body, Notes: notes, Labels: p.SetLabels, IssueType: p.IssueType, NoComment: skip != ""}
	if p.Assign != "" {
		out["assignee"] = p.Assign
		pv.Assignees = []string{p.Assign}
	}
	if p.IssueType != "" {
		out["issue_type"] = p.IssueType
	}
	return steps.Result{Outputs: out, Preview: &pv, Note: triageNote(p)}, nil
}

func triageNote(p triageplan.Plan) string {
	if len(p.Notes) == 0 {
		return ""
	}
	return fmt.Sprintf("Triage checked the model's answer against the repository; %d note(s) are in the preview.", len(p.Notes))
}

// CheckStart implements steps.StartChecker. An issue that carries the
// assistant's triage comment (marker oakassistant:issue_triage, whatever
// workflow or feature wrote it) is not triaged again by a trigger: not when
// it is reopened, and not when the poller sees it as opened again after a
// restart. The check comes before the run exists, so it costs no model
// call; a command asks for a new triage.
func (*Triage) CheckStart(ctx context.Context, c steps.StartCheck) (string, error) {
	if c.Subject.Pull {
		return "", nil
	}
	done, err := issuekit.HasBotComment(ctx, c.Forge, c.Repository.Repo, c.Subject, triageplan.Marker)
	if err != nil || !done {
		return "", err
	}
	return "The issue has a triage comment already.", nil
}

// decodeResult reads a triage result from a step output.
func decodeResult(raw any) (featurekit.TriageResult, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return featurekit.TriageResult{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var r featurekit.TriageResult
	if err := dec.Decode(&r); err != nil {
		return r, fmt.Errorf("the triage result cannot be read: %w", err)
	}
	return r, nil
}

func stringList(v any) []string {
	var out []string
	switch t := v.(type) {
	case []any:
		for _, e := range t {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
	case []string:
		out = slices.Clone(t)
	}
	return out
}

func intOf(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	}
	return 0, false
}

func floatOf(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

// Block is the catalog entry and implementation of the step type triage. trigger is the comment trigger the footer of a fast triage names ("/oak"); empty takes the default.
func Block(trigger string) steps.Block {
	return steps.Block{Impl: New(trigger), Type: workflow.StepType{ID: StepType, Kind: workflow.KindAgent,
		Title: "Triage issue", Category: workflow.CategoryIssues, Icon: "tags", Needs: workflow.NeedsItem, Kit: "issue_triage", Reads: true,
		Description: "Works out an issue's type, labels from the repository's own, likely duplicates and an assignee, and renders the triage comment.",
		Inputs: []workflow.Input{
			steps.PromptInput(featurekit.TriagePrompt),
			{Name: "label_allowlist", Type: "list<string>", Literal: true, Default: []any{}, MaxItems: workflow.MaxListedLabels, MaxLength: workflow.MaxLabelLength, Format: workflow.FormatLabel,
				Description: "Only these labels may be chosen; empty for every label. Not together with label_denylist."},
			{Name: "label_denylist", Type: "list<string>", Literal: true, Default: []any{}, MaxItems: workflow.MaxListedLabels, MaxLength: workflow.MaxLabelLength, Format: workflow.FormatLabel,
				Description: "Labels that are never chosen."},
			{Name: "max_labels", Type: workflow.TypeInteger, Default: int64(3), Min: workflow.Bound(0), Max: workflow.Bound(10), Description: "The most labels per issue."},
			{Name: "assign", Type: workflow.TypeBoolean, Default: true,
				Description: "Offers the top candidate as the assignee output when the issue has none."},
			{Name: "min_confidence", Type: workflow.TypeNumber, Default: 0.7, Min: workflow.Bound(0), Max: workflow.Bound(1),
				Description: "The confidence the triage needs before labels and the assignee become outputs."},
			{Name: "issue_type", Type: workflow.TypeBoolean, Default: true,
				Description: "Offers the forge's issue type that fits the triage type as the issue_type output."},
			{Name: "depth", Type: workflow.TypeString, Literal: true, Default: "fast", Enum: []string{"fast", "thorough"},
				Description: "fast lets the decision model triage alone when there is one and the prompt is the built-in one; thorough always reads the code."},
			{Name: "label_instructions", Type: "map<string>", Literal: true, Verbatim: true, Default: map[string]any{}, MaxItems: workflow.MaxListedLabels, MaxLength: 500, Format: workflow.FormatInstruction,
				Description: "The admins' rule for when a label applies, by label name."},
			{Name: "needs_info_label", Type: workflow.TypeString, Literal: true, Default: "", MaxLength: workflow.MaxLabelLength, Format: workflow.FormatLabel,
				Description: "A label for bugs whose report lacks information; empty for none."},
			{Name: "comment", Type: workflow.TypeString, Default: "always", Enum: []string{"always", "when_needed", "never"},
				Description: "When the post_comment output is true."},
			{Name: "apply", Type: workflow.TypeBoolean, Default: false,
				Description: "Word the comment as if the labels, assignee and type are set; turn it on when the workflow sets them."},
		},
		Outputs: []workflow.Output{
			{Name: "result", Type: "triage", Description: "The vetted triage."},
			{Name: "type", Type: workflow.TypeString, Enum: []string{"bug", "feature", "question", "docs", "chore", "other"}, Description: "The issue's type."},
			{Name: "confidence", Type: workflow.TypeNumber, Description: "How sure the triage is, 0 to 1."},
			{Name: "labels", Type: "list<string>", Description: "Labels to set: repository labels only, at most max_labels, given the confidence. Empty unless apply is on."},
			{Name: "assignee", Type: workflow.TypeLogin, Description: "An assignable user, missing when none fits, assign is off, the issue has an assignee or apply is off."},
			{Name: "issue_type", Type: workflow.TypeString, Description: "The forge's issue type, missing when none fits, the issue has one, issue_type is off or apply is off."},
			{Name: "comment", Type: workflow.TypeString, Rendered: true, Description: "The rendered triage comment."},
			{Name: "post_comment", Type: workflow.TypeBoolean, Description: "Whether the comment option asks for the comment."},
			{Name: "comment_refused", Type: workflow.TypeString, Rendered: true, Description: "The comment for the case that the forge refuses the issue_type: it does not say the type was set."},
			{Name: "post_comment_refused", Type: workflow.TypeBoolean, Description: "post_comment for that case: a triage whose only change was the refused type has nothing else to show, so when_needed still posts the comment."},
		}}}
}
