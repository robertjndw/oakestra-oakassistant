package forgeact

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// MarkerPrefix starts the key of every comment this step type writes, so
// a marker an admin chose can never be one that belongs to something else
// the assistant keeps on the item.
const MarkerPrefix = "oakassistant:"

var markerInput = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// Comment is the action step type forge.comment.
type Comment struct{}

// NewComment returns the forge.comment step type.
func NewComment() *Comment { return &Comment{} }

var (
	_ steps.ActionStep   = (*Comment)(nil)
	_ steps.InputChecker = (*Comment)(nil)
)

// CheckInputs implements steps.InputChecker: a marker is a key the comment
// is found by, so it is held to what the forge accepts in its hidden line.
func (*Comment) CheckInputs(with map[string]any) []steps.InputProblem {
	m, ok := with["marker"].(string)
	if !ok || checkMarker(m) == nil {
		return nil
	}
	return []steps.InputProblem{{Input: "marker", Message: "A marker may have letters, digits and _ . - only, at most 64, and no two hyphens in a row."}}
}

func checkMarker(m string) error {
	if !markerInput.MatchString(m) || strings.Contains(m, "--") {
		return fmt.Errorf("the marker %q is not valid", m)
	}
	return nil
}

// commentClaim is what Run saves before it writes. An upsert is repeatable
// (the same marker finds the same comment), so the claim is mostly the
// write guard: ErrStopped from Save means the run was cancelled or
// replaced and nothing may be posted.
type commentClaim struct {
	Marker string `json:"marker"`
}

// Run implements steps.ActionStep. It keeps one comment per marker: the
// first run posts it, later runs edit it in place. Text is defused unless
// the engine says it is the definition author's own or the vetted output of
// a step type that rendered it (steps.Env.Provenance), so a model or an
// issue can never put a notifying mention or a marker into a comment by
// passing through this step.
func (*Comment) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	s, err := target(env)
	if err != nil {
		return steps.Result{}, err
	}
	body, _ := env.Inputs["body"].(string)
	if strings.TrimSpace(body) == "" {
		return steps.Result{}, steps.Skip("There is no text to post.")
	}
	marker, err := markerOf(env)
	if err != nil {
		return steps.Result{}, err
	}
	switch env.Provenance["body"] {
	case steps.ProvRendered, steps.ProvAuthored:
	default:
		body = safetext.SafeText(body)
	}
	body = safetext.CapComment(body, env.Forge.Capabilities())
	pv := steps.Preview{Kind: "comment", Body: body}
	if env.Run.DryRun {
		pv.Notes = []string{"Dry run: the comment is only shown, nothing was posted."}
		return steps.Result{Preview: &pv, Note: "Dry run: rendered the comment, nothing was posted."}, nil
	}
	var earlier commentClaim
	tried, err := claim.Load(&earlier)
	if err != nil {
		return steps.Result{}, err
	}
	if !tried || earlier.Marker != marker {
		if err := claim.Save(ctx, commentClaim{Marker: marker}); err != nil {
			return steps.Result{}, err
		}
	}
	c, err := env.Forge.UpsertComment(ctx, env.Repository.Repo, s, marker, body)
	if err != nil {
		return steps.Result{}, err
	}
	pv.Posted, pv.URL = true, c.URL
	return steps.Result{
		Outputs: map[string]any{
			"comment": map[string]any{"id": c.ID, "url": c.URL, "body": c.Body, "author": c.Author.Login},
			"url":     c.URL,
		},
		Preview: &pv,
		Note:    "Posted the comment.",
	}, nil
}

// markerOf is the full marker of the step's comment. Without a marker input
// the comment is the run's own for this step, so a retry edits it instead
// of posting twice.
func markerOf(env steps.Env) (string, error) {
	if m, _ := env.Inputs["marker"].(string); m != "" {
		if err := checkMarker(m); err != nil {
			return "", steps.Fail("The comment's marker is not valid.", err)
		}
		return MarkerPrefix + m, nil
	}
	m := fmt.Sprintf("%srun/%s/%s/%s", MarkerPrefix, env.Run.ID, sanitize(env.Step.Path), sanitize(iterationOf(env)))
	if err := forge.ValidMarker(m); err != nil {
		return "", steps.Fail("The comment's marker is not valid.", err)
	}
	return m, nil
}

func iterationOf(env steps.Env) string { return fmt.Sprint(env.Step.Iteration) }

// sanitize keeps what a marker may hold and turns the rest (the brackets
// of a step path) into underscores; two hyphens in a row never come out.
func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// CommentBlock is the catalog entry and implementation of the step type forge.comment.
func CommentBlock() steps.Block {
	return steps.Block{Impl: NewComment(), Type: workflow.StepType{ID: CommentStep, Kind: workflow.KindAction,
		Title: "Comment", Category: workflow.CategoryRepository, Icon: "message-square", Needs: workflow.NeedsItem, Writes: true,
		Description: "Posts a comment. Mentions in it never notify anyone.",
		Inputs: []workflow.Input{
			workflow.OnInput(),
			{Name: "body", Type: workflow.TypeString, Required: true, MaxLength: workflow.MaxCommentLength, Description: "The text."},
			{Name: "marker", Type: workflow.TypeString, Literal: true, MaxLength: 64, Exclusive: true,
				Description: "Keeps one comment per marker on the item and edits it in place on later runs."},
		},
		Outputs: []workflow.Output{
			{Name: "comment", Type: "comment", Description: "The comment."},
			{Name: "url", Type: workflow.TypeString, Description: "Link to it."},
		}}}
}
