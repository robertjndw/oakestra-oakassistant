package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/reviewfmt"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// Step type ids of the catalog.
const (
	ReviewStep = "review"
	PostStep   = "review.post"
)

// Value is the vetted review the review step hands on (its result output):
// the model's review and the head commit it was written for. The model
// cannot set HeadSHA; Finalize does.
type Value struct {
	Verdict  string                     `json:"verdict"`
	Summary  string                     `json:"summary"`
	Findings []featurekit.ReviewFinding `json:"findings"`
	HeadSHA  string                     `json:"head_sha"`
}

// Review is the agent step type review.
type Review struct{}

// NewReview returns the review step type.
func NewReview() *Review { return &Review{} }

var (
	_ steps.AgentStep = (*Review)(nil)
	_ steps.Wording   = (*Review)(nil)
)

// StepsWording implements steps.Wording.
func (*Review) StepsWording() (what, setting string) { return "review", "pull request reviews" }

// ResultSchema implements steps.AgentStep.
func (*Review) ResultSchema(steps.Env) (json.RawMessage, error) {
	return featurekit.PRReviewSchema(), nil
}

// Prepare implements steps.AgentStep: it re-reads the pull request, and a
// closed one, or one whose head moved on (a newer run covers that head),
// skips the step. The runner gets the changed file list from the forge, the
// previous review round, and only the read-only tool set; fork pull
// requests are never given the run tool.
func (*Review) Prepare(ctx context.Context, env steps.Env) (jobs.Prepared, error) {
	if !env.Item.Subject.Pull {
		return jobs.Prepared{}, steps.Skip("The review needs a pull request, and this run is about an issue.")
	}
	head := headOf(env)
	if head == "" {
		return jobs.Prepared{}, steps.Skip("The pull request has no head commit to review.")
	}
	fg, repo := env.Forge, env.Repository
	p, err := fg.GetPull(ctx, repo.Repo, env.Item.Subject.Number)
	if err != nil {
		return jobs.Prepared{}, err
	}
	if !env.Run.DryRun {
		if p.State != forge.StateOpen {
			return jobs.Prepared{}, steps.Skip("The pull request was closed before the review started.")
		}
		if p.HeadSHA != head {
			return jobs.Prepared{}, steps.Skip("The pull request has a newer head commit; that commit is reviewed instead.")
		}
	}
	diff, err := fg.GetPullDiff(ctx, repo.Repo, p.Number)
	if err != nil {
		return jobs.Prepared{}, err
	}
	in := featurekit.ReviewInputs{
		ChangedFiles:         make([]featurekit.ChangedFile, 0, len(diff.Files)),
		FilesTruncated:       diff.Truncated,
		RequestChangesPosted: reviewfmt.AllowsRequestChanges(boolInput(env.Inputs, "request_changes", true), fg.Capabilities()),
		Instructions:         safetext.ClipText(strings.TrimSpace(stringInput(env.Inputs, "instructions")), reviewfmt.MaxInstructions),
	}
	if in.Prompt, err = featurekit.CustomTask(env.Inputs["prompt"], featurekit.ReviewPrompt); err != nil {
		return jobs.Prepared{}, steps.Fail("The step's prompt could not be read.", err)
	}
	for _, fp := range diff.Files {
		in.ChangedFiles = append(in.ChangedFiles, featurekit.ChangedFile{Path: fp.Path, Status: string(fp.Status),
			Additions: fp.Additions, Deletions: fp.Deletions})
	}
	if prev := previousReview(env.Previous); prev != nil && prev.HeadSHA != head {
		in.Previous = &featurekit.PreviousReview{HeadSHA: prev.HeadSHA, Result: featurekit.ReviewResult{
			Verdict: prev.Verdict, Summary: prev.Summary, Findings: prev.Findings}}
	}
	inputs, err := json.Marshal(in)
	if err != nil {
		return jobs.Prepared{}, err
	}
	// The checkout decides on the run tool, and review never runs
	// repository code, fork or not.
	checkout := jobs.CheckoutOwnHead
	if p.IsFork {
		checkout = jobs.CheckoutForkHead
	}
	return jobs.Prepared{
		Subject: jobapi.Subject{Kind: jobapi.SubjectPull, Number: p.Number, Title: p.Title, Body: p.Body,
			Author: p.Author.Login, URL: p.URL, Draft: p.Draft, Fork: p.IsFork, Labels: p.Labels},
		Refs:     jobapi.Repo{HeadSHA: head, HeadRef: p.HeadRef, BaseSHA: p.BaseSHA, BaseRef: p.BaseRef},
		Inputs:   inputs,
		ToolSet:  jobapi.ToolSetReadOnly,
		Checkout: checkout,
		Needs:    featurekit.TaskNeeds(in.Prompt),
	}, nil
}

// previousReview reads the review output of an earlier run; nil when there
// is none or it cannot be read, so a prompt just goes without it.
func previousReview(p *steps.Previous) *Value {
	if p == nil {
		return nil
	}
	v, err := decodeValue(p.Outputs["result"])
	if err != nil || v.HeadSHA == "" {
		return nil
	}
	return &v
}

// Finalize implements steps.AgentStep: the review is checked once more
// (the job API validated it against the schema) and handed on with the head
// commit it was written for.
func (*Review) Finalize(_ context.Context, env steps.Env, res steps.AgentResult) (steps.Result, error) {
	head := headOf(env)
	if head == "" {
		return steps.Result{}, steps.Fail("The pull request has no head commit to review.", nil)
	}
	var r featurekit.ReviewResult
	dec := json.NewDecoder(bytes.NewReader(res.Result))
	dec.DisallowUnknownFields()
	err := dec.Decode(&r)
	if err == nil && dec.More() {
		err = errors.New("the review result has data after the JSON object")
	}
	if err != nil {
		return steps.Result{}, steps.Fail("The model's review could not be read.", fmt.Errorf("the review result cannot be read: %w", err))
	}
	if err := checkVerdict(r.Verdict); err != nil {
		return steps.Result{}, steps.Fail("The model's review has a verdict that is neither comment nor request_changes.", err)
	}
	v := Value{Verdict: r.Verdict, Summary: r.Summary, Findings: r.Findings, HeadSHA: head}
	if v.Findings == nil {
		v.Findings = []featurekit.ReviewFinding{}
	}
	return steps.Result{Outputs: map[string]any{
		"result":   v,
		"verdict":  v.Verdict,
		"findings": int64(len(v.Findings)),
	}}, nil
}

func checkVerdict(v string) error {
	if v != featurekit.VerdictComment && v != featurekit.VerdictRequestChanges {
		return fmt.Errorf("the review verdict %q is not comment or request_changes", v)
	}
	return nil
}

// decodeValue reads a review value from a step output or input: JSON
// decoded into maps, or a Value itself.
func decodeValue(raw any) (Value, error) {
	var v Value
	if raw == nil {
		return v, errors.New("there is no review")
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return v, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return v, fmt.Errorf("the review cannot be read: %w", err)
	}
	return v, nil
}

// headOf is the head commit the run's pull request had when the run
// started, which every one of the run's reviews is about.
func headOf(env steps.Env) string {
	s, _ := env.Item.Data["head_sha"].(string)
	return s
}

func stringInput(in map[string]any, name string) string {
	s, _ := in[name].(string)
	return s
}

func boolInput(in map[string]any, name string, def bool) bool {
	if b, ok := in[name].(bool); ok {
		return b
	}
	return def
}

// intInput reads a whole number whichever numeric type the definition's
// decoding left it as.
func intInput(in map[string]any, name string, def int) int {
	switch n := in[name].(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
	}
	return def
}

func featurekitResult(v Value) featurekit.ReviewResult {
	return featurekit.ReviewResult{Verdict: v.Verdict, Summary: v.Summary, Findings: v.Findings}
}

// Block is the catalog entry and implementation of the step type review.
func Block() steps.Block {
	return steps.Block{Impl: NewReview(), Type: workflow.StepType{ID: ReviewStep, Kind: workflow.KindAgent,
		Title: "Review pull request", Category: workflow.CategoryReview, Icon: "scan-search", Needs: workflow.NeedsItem, Kit: "pr_review", Reads: true,
		Description: "Reviews the run's pull request at its head commit with read-only tools.",
		Inputs: []workflow.Input{steps.PromptInput(featurekit.ReviewPrompt), workflow.InstructionsInput("the review"),
			{Name: "request_changes", Type: workflow.TypeBoolean, Default: true,
				Description: "Tells the model that a request_changes verdict blocks the merge; off, it is told the verdict is posted as a comment. Set it as review.post's request_changes is."}},
		Outputs: []workflow.Output{
			{Name: "result", Type: "review", Description: "The vetted review: verdict, summary, findings and the head commit it is about."},
			{Name: "verdict", Type: workflow.TypeString, Enum: []string{"comment", "request_changes"}, Description: "What the model concluded."},
			{Name: "findings", Type: workflow.TypeInteger, Description: "How many findings it has."},
		}}}
}
