package fix

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/fixplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Step type ids of the catalog.
const (
	PlanStep       = "fix.plan"
	PostPlanStep   = "fix.post_plan"
	ImplementStep  = "fix.implement"
	FeedbackStep   = "fix.feedback"
	PushStep       = "fix.push_and_reply"
	HandOverStep   = "fix.hand_over"
	PostStatusStep = "fix.post_status"
)

// Register adds the seven fix step types to r. trigger starts comment
// commands in what they write (forge.DefaultTrigger when empty).
func Register(r *steps.Registry, trigger string) error {
	for id, impl := range map[string]any{
		PlanStep:       &Plan{},
		PostPlanStep:   &PostPlan{Trigger: trigger},
		ImplementStep:  &Implement{Trigger: trigger},
		FeedbackStep:   &Feedback{},
		PushStep:       &PushAndReply{},
		HandOverStep:   &HandOver{},
		PostStatusStep: &PostStatus{Trigger: trigger},
	} {
		if err := r.Register(id, impl); err != nil {
			return err
		}
	}
	return nil
}

// Sentences of steps that skip, as the run page shows them.
const (
	skipNotIssue  = "Fix issue works on issues, and this run is about a pull request."
	skipNoCommits = "This forge connection cannot push branches or open pull requests, so nothing is built."
	skipNoPlan    = "There is no approved plan for this issue any more."
	skipNoRun     = "This pull request is not one OakAssistant is working on any more."
	skipPullGone  = "The pull request was merged or closed before the job started."
	skipNoItems   = "There is no review feedback left to answer."
	skipOtherRepo = "The pull request is in another repository than the run's, and fix steps only act on the run's repository."
)

func strIn(in map[string]any, name string) string {
	s, _ := in[name].(string)
	return s
}

// intIn reads an integer input whatever number type the template data
// carries.
func intIn(in map[string]any, name string, def int) int {
	switch n := in[name].(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		if n == math.Trunc(n) {
			return int(n)
		}
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
	}
	return def
}

// textOf flattens a fenced input ([]workflow.Part) or a plain string into
// its text; the kit fences the result as untrusted data.
func textOf(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case []workflow.Part:
		var b strings.Builder
		for _, p := range t {
			if p.Kind == workflow.PartText {
				b.WriteString(p.Text)
				continue
			}
			switch v := p.Value.(type) {
			case nil:
			case string:
				b.WriteString(v)
			default:
				raw, _ := json.Marshal(v)
				b.Write(raw)
			}
		}
		return strings.TrimSpace(b.String())
	}
	return ""
}

func stringList(v any) []string {
	var out []string
	switch t := v.(type) {
	case []any:
		for _, e := range t {
			if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
	case []string:
		out = append(out, t...)
	}
	return out
}

// roundTrip turns a value into the plain JSON tree template data is made
// of.
func roundTrip[T any](v any) (T, bool) {
	var out T
	raw, err := json.Marshal(v)
	if err != nil || json.Unmarshal(raw, &out) != nil {
		return out, false
	}
	return out, true
}

func toMap(v any) map[string]any {
	m, _ := roundTrip[map[string]any](v)
	return m
}

// planOf reads a fix_plan value.
func planOf(v any) *featurekit.FixPlan {
	if v == nil {
		return nil
	}
	p, ok := roundTrip[featurekit.FixPlan](v)
	if !ok {
		return nil
	}
	return &p
}

// limits are the change limits every fix job hears about and every commit
// is held to.
func limits(env steps.Env) (maxFiles int, protected []string) {
	maxFiles = intIn(env.Inputs, "max_changed_files", fixplan.DefaultMaxChangedFiles)
	if maxFiles < 1 || maxFiles > fixplan.MaxChangedFilesLimit {
		maxFiles = fixplan.DefaultMaxChangedFiles
	}
	protected = []string{fixplan.DefaultProtectedPath}
	if v, ok := env.Inputs["protected_paths"]; ok && v != nil {
		protected = stringList(v)
	}
	return maxFiles, protected
}

func baseInputs(env steps.Env) featurekit.FixInputs {
	maxFiles, protected := limits(env)
	return featurekit.FixInputs{MaxChangedFiles: maxFiles, ProtectedPaths: protected, Instructions: strings.TrimSpace(strIn(env.Inputs, "instructions"))}
}

func prepared(in featurekit.FixInputs, subject jobapi.Subject, comments []jobapi.Comment, refs jobapi.Repo, toolSet string, checkout jobs.CheckoutRef) (jobs.Prepared, error) {
	raw, err := json.Marshal(in)
	if err != nil {
		return jobs.Prepared{}, err
	}
	return jobs.Prepared{Subject: subject, Comments: comments, Refs: refs, Inputs: raw, ToolSet: toolSet,
		MaxChangedFiles: in.MaxChangedFiles, Checkout: checkout}, nil
}

// pullOf reads a pull input: its number, the repository it names and the
// branch it came from.
func pullOf(env steps.Env) (number int, repo, headRef string, ok bool) {
	m, isMap := env.Inputs["pull"].(map[string]any)
	if !isMap {
		return 0, "", "", false
	}
	number = intIn(m, "number", 0)
	repo, _ = m["repository"].(string)
	headRef, _ = m["head_ref"].(string)
	return number, repo, headRef, number > 0
}

// ownPull reads the pull input and checks that it is in the run's
// repository: the run's forge credentials are minted for that one.
func ownPull(env steps.Env) (number int, headRef string, err error) {
	n, repo, head, ok := pullOf(env)
	if !ok {
		return 0, "", steps.Fail("The pull request to work on has no number.", nil)
	}
	if repo != "" && repo != env.RepositoryRef {
		return 0, "", steps.Skip(skipOtherRepo)
	}
	return n, head, nil
}

// planComment finds the assistant's plan comment on the issue.
func planComment(ctx context.Context, fg forge.Forge, repo forge.Repo, issue int) (forge.Comment, bool, error) {
	self, err := fg.Self(ctx)
	if err != nil {
		return forge.Comment{}, false, err
	}
	cs, err := fg.ListSubjectComments(ctx, repo, forge.IssueSubject(issue))
	if err != nil {
		return forge.Comment{}, false, err
	}
	for _, c := range cs {
		if strings.EqualFold(c.Author.Login, self.Login) && forge.HasMarker(c.Body, fixplan.Marker) {
			return c, true, nil
		}
	}
	return forge.Comment{}, false, nil
}

// parseItemID splits "inline:123" into its kind and the forge's id.
func parseItemID(id string) (kind string, n int64, ok bool) {
	k, num, found := strings.Cut(id, ":")
	if !found {
		return "", 0, false
	}
	v, err := strconv.ParseInt(num, 10, 64)
	if err != nil || v <= 0 {
		return "", 0, false
	}
	switch k {
	case string(forge.FeedbackInline), string(forge.FeedbackReview), fixplan.KindComment:
		return k, v, true
	}
	return "", 0, false
}

func addUnique(list []string, ids ...string) []string {
	for _, id := range ids {
		if !slices.Contains(list, id) {
			list = append(list, id)
		}
	}
	return list
}

// forgeErr turns a forge refusal of a write into the step's end: no
// write access fails with the sentence people can act on, anything else
// goes back to the engine (retried while transient).
func forgeErr(err error) error {
	if errors.Is(err, forge.ErrForbidden) {
		return steps.Fail(fixplan.ReasonForbidden, err)
	}
	return err
}
