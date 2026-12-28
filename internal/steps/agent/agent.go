package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/kit"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// StepType is the id of the step type in the catalog.
const StepType = "agent.run"

// Agent is the generic agent step type: a task the workflow's author wrote,
// run over a checkout of the default branch head of the step's target
// repository.
type Agent struct{}

// New returns the agent step type.
func New() *Agent { return &Agent{} }

var (
	_ steps.AgentStep = (*Agent)(nil)
	_ steps.Wording   = (*Agent)(nil)
)

// StepsWording implements steps.Wording.
func (*Agent) StepsWording() (what, setting string) { return "agent step", "agent step" }

// ReasonNoChanges is the step's note when an editing job changed nothing:
// the steps that need its changes then skip, which is the answer the model
// gave, not a failure.
const ReasonNoChanges = "The model changed no files, so there is nothing to commit."

// ResultSchema implements steps.AgentStep: the fields the step's output
// input declares. The engine stores it with the job, and the job API and
// the engine check every result against that stored copy.
func (*Agent) ResultSchema(env steps.Env) (json.RawMessage, error) {
	fields, err := outputFields(env)
	if err != nil {
		return nil, err
	}
	return kit.CustomSchema(fields)
}

// Prepare implements steps.AgentStep. The checkout is always the head of
// the target repository's default branch, pinned here, so a pull request's
// head (a fork's code included) is never checked out and the run tool is
// judged on code the maintainers merged. The item, its diff and its
// comments are read from the run's repository, where the item lives, and
// cut to the kit's caps here, so the prompt can say what it lacks.
func (*Agent) Prepare(ctx context.Context, env steps.Env) (jobs.Prepared, error) {
	fields, err := outputFields(env)
	if err != nil {
		return jobs.Prepared{}, err
	}
	parts, err := promptParts(env.Inputs["prompt"])
	if err != nil {
		return jobs.Prepared{}, steps.Fail("The step's prompt could not be read.", err)
	}
	ctxList := steps.Strings(env.Inputs["context"])
	if env.Run.ItemLess {
		// The default context is the run's item, which this run has not.
		ctxList = nil
	}
	in := kit.AgentInputs{Prompt: parts, Output: fields, Context: ctxList}
	needs, err := readLabels(ctx, env, &in)
	if err != nil {
		return jobs.Prepared{}, err
	}
	if workspace(env) == workflow.WorkspaceNone {
		raw, err := json.Marshal(in)
		if err != nil {
			return jobs.Prepared{}, err
		}
		return jobs.Prepared{Inputs: raw, ToolSet: jobapi.ToolSetReadOnly, Workspace: jobapi.WorkspaceNone, Needs: needs}, nil
	}
	if env.Target.ID == "" {
		return jobs.Prepared{}, steps.Fail("The step has no repository to check out; name one under repository or set workspace: none.", nil)
	}
	if env.Target.ID != env.Repository.ID && !env.Run.ItemLess {
		in.Source = env.Repository.Repo.FullName()
	}
	subject, comments, err := readItem(ctx, env, &in)
	if err != nil {
		return jobs.Prepared{}, err
	}
	branch, err := env.TargetForge.DefaultBranch(ctx, env.Target.Repo)
	if err != nil {
		return jobs.Prepared{}, err
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return jobs.Prepared{}, err
	}
	return jobs.Prepared{
		Subject: subject, Comments: comments, Inputs: raw,
		Refs:    jobapi.Repo{HeadSHA: branch.SHA, HeadRef: branch.Name, DefaultRef: branch.Name, DefaultSHA: branch.SHA},
		ToolSet: toolSet(env), Repository: env.Target.ID, Checkout: jobs.CheckoutDefaultHead, Needs: needs,
	}, nil
}

// Finalize implements steps.AgentStep. The result is checked against the
// declared fields once more, since a stored result outlives the code that
// accepted it. Its fields are model text: they are handed on as the output
// output, which the catalog does not mark rendered, so every step that
// posts them defuses them.
func (*Agent) Finalize(_ context.Context, env steps.Env, res steps.AgentResult) (steps.Result, error) {
	fields, err := outputFields(env)
	if err != nil {
		return steps.Result{}, err
	}
	out, err := kit.CheckCustomResult(fields, res.Result)
	if err != nil {
		return steps.Result{}, steps.Fail("The model's result does not match the step's output.", err)
	}
	outputs := map[string]any{"output": out}
	pv := steps.Preview{Kind: "agent"}
	note := ""
	if workflow.AgentEdits(toolsInput(env)) && workspace(env) != workflow.WorkspaceNone {
		if res.Changes == nil || len(res.Changes.Files) == 0 {
			note = ReasonNoChanges
			pv.Notes = append(pv.Notes, ReasonNoChanges)
		} else {
			outputs["changes"] = steps.ChangesRef(res.JobID, res.Changes)
			for _, f := range res.Changes.Files {
				pv.Files = append(pv.Files, steps.PreviewFile{Path: f.Path, Deleted: f.Deleted})
			}
		}
	}
	return steps.Result{Outputs: outputs, Preview: &pv, Note: note}, nil
}

// toolSet maps the tools input onto the job API's tool sets. What the job
// gets is jobs.grantToolSet's decision for the checked-out repository; an
// unknown value asks for the read-only tools.
func toolSet(env steps.Env) string {
	switch toolsInput(env) {
	case workflow.AgentToolsRun:
		return jobapi.ToolSetRun
	case workflow.AgentToolsEdit:
		return jobapi.ToolSetEdit
	case workflow.AgentToolsEditRun:
		return jobapi.ToolSetEditRun
	}
	return jobapi.ToolSetReadOnly
}

func workspace(env steps.Env) string {
	s, _ := env.Inputs["workspace"].(string)
	return s
}

func toolsInput(env steps.Env) string {
	s, _ := env.Inputs["tools"].(string)
	return s
}

// outputFields reads the output input, a literal mapping of field names to
// the catalog's types. Validation has checked it; a definition that
// somehow carries something else fails the step rather than asking the
// model for a result nobody checked.
func outputFields(env steps.Env) (map[string]string, error) {
	out := map[string]string{}
	m, ok := env.Inputs["output"].(map[string]any)
	if !ok && env.Inputs["output"] != nil {
		return nil, steps.Fail("The step's output is not a mapping of field names to types.", nil)
	}
	for k, v := range m {
		t, ok := v.(string)
		if !ok {
			return nil, steps.Fail(fmt.Sprintf("The output field %s has no type.", k), nil)
		}
		out[k] = t
	}
	if _, err := kit.CustomSchema(out); err != nil {
		return nil, steps.Fail("The step's output names a type an agent cannot return.", err)
	}
	return out, nil
}

// promptParts turns the resolved prompt into the kit's parts. The engine
// resolves a fenced input to []workflow.Part; the parts keep which piece
// the author wrote and which a template brought in, and the JSON shape is
// the one the kit reads.
func promptParts(v any) ([]kit.PromptPart, error) {
	ps, ok := v.([]workflow.Part)
	if !ok {
		return nil, errors.New("the prompt is not a list of parts")
	}
	raw, err := json.Marshal(ps)
	if err != nil {
		return nil, err
	}
	var out []kit.PromptPart
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// readLabels adds the repository's labels when repository_labels is on and
// returns the runner capabilities the job then needs.
func readLabels(ctx context.Context, env steps.Env, in *kit.AgentInputs) ([]string, error) {
	if !steps.BoolInput(env.Inputs, "repository_labels", false) {
		return nil, nil
	}
	if env.Target.ID == "" || env.TargetForge == nil {
		return nil, steps.Fail("The step has no repository to read labels from; leave repository_labels out, or use workspace: repository and name one under repository.", nil)
	}
	labels, err := env.TargetForge.ListLabels(ctx, env.Target.Repo)
	if err != nil {
		return nil, err
	}
	in.Context = append(slices.Clone(in.Context), kit.AgentContextLabels)
	size := 0
	for _, l := range labels {
		info := kit.LabelInfo{Name: l.Name, Description: safetext.ClipText(l.Description, kit.MaxAgentLabelDesc)}
		size += len(info.Name) + len(info.Description) + len(" - \n")
		if size > kit.MaxAgentLabelsBytes {
			in.Cut.Labels = len(labels)
			break
		}
		in.Labels = append(in.Labels, info)
	}
	return []string{jobapi.CapabilityRepositoryLabels}, nil
}

// readItem fetches what the context input asks for about the run's item.
// The subject always names the item (the kit says where it lives); title,
// description and labels only travel with the item entry.
func readItem(ctx context.Context, env steps.Env, in *kit.AgentInputs) (jobapi.Subject, []jobapi.Comment, error) {
	s := env.Item.Subject
	subject := jobapi.Subject{Kind: jobapi.SubjectIssue, Number: s.Number}
	if s.Pull {
		subject.Kind = jobapi.SubjectPull
	}
	has := map[string]bool{}
	for _, c := range in.Context {
		has[c] = c != kit.AgentContextLabels
	}
	if len(has) == 0 {
		return subject, nil, nil
	}
	fg, repo := env.Forge, env.Repository.Repo
	if has[kit.AgentContextItem] {
		if s.Pull {
			pr, err := fg.GetPull(ctx, repo, s.Number)
			if err != nil {
				return subject, nil, err
			}
			subject.Title, subject.Body, subject.Author, subject.URL = pr.Title, pr.Body, pr.Author.Login, pr.URL
			subject.Draft, subject.Fork, subject.Labels = pr.Draft, pr.IsFork, pr.Labels
		} else {
			is, err := fg.GetIssue(ctx, repo, s.Number)
			if err != nil {
				return subject, nil, err
			}
			subject.Title, subject.Body, subject.Author, subject.URL, subject.Labels = is.Title, is.Body, is.Author.Login, is.URL, is.Labels
		}
		if len(subject.Body) > kit.MaxAgentBodyBytes {
			subject.Body = kit.ClipBytes(subject.Body, kit.MaxAgentBodyBytes)
			in.Cut.Body = true
		}
	}
	if has[kit.AgentContextDiff] && s.Pull {
		d, err := fg.GetPullDiff(ctx, repo, s.Number)
		if err != nil {
			return subject, nil, err
		}
		in.Diff, in.Cut.DiffFiles, in.Cut.DiffPatches = capDiff(d)
	}
	var comments []jobapi.Comment
	if has[kit.AgentContextComments] {
		cs, err := fg.ListSubjectComments(ctx, repo, s)
		if err != nil {
			return subject, nil, err
		}
		self, err := fg.Self(ctx)
		if err != nil {
			return subject, nil, err
		}
		comments, in.Cut.Comments, in.Cut.CommentText = capComments(cs, self.Login)
		if comments == nil {
			comments = []jobapi.Comment{}
		}
	}
	return subject, comments, nil
}

// capDiff keeps at most MaxAgentDiffFiles files and MaxAgentDiffBytes of
// patches; a file whose patch does not fit keeps its line without one.
func capDiff(d forge.Diff) (files []kit.AgentFile, total int, patchesCut bool) {
	left := kit.MaxAgentDiffBytes
	for i, f := range d.Files {
		if i == kit.MaxAgentDiffFiles {
			break
		}
		af := kit.AgentFile{Path: f.Path, Status: string(f.Status), Additions: f.Additions, Deletions: f.Deletions}
		switch {
		case len(f.Patch) <= left:
			af.Patch = f.Patch
			left -= len(f.Patch)
		case left > 1024:
			af.Patch = kit.ClipBytes(f.Patch, left)
			left = 0
			patchesCut = true
		case f.Patch != "":
			patchesCut = true
		}
		files = append(files, af)
	}
	if len(d.Files) > len(files) || d.Truncated {
		total = max(len(d.Files), len(files)+1)
	}
	return files, total, patchesCut
}

// capComments keeps the newest comments that fit, oldest first, without the
// assistant's own: its comments are its earlier output, not the item's
// conversation.
func capComments(cs []forge.Comment, self string) (out []jobapi.Comment, total int, shortened bool) {
	var all []forge.Comment
	for _, c := range cs {
		if !strings.EqualFold(c.Author.Login, self) {
			all = append(all, c)
		}
	}
	left := kit.MaxAgentCommentsBytes
	for i := len(all) - 1; i >= 0 && len(out) < kit.MaxAgentComments; i-- {
		body := all[i].Body
		if len(body) > kit.MaxAgentCommentBytes {
			body = kit.ClipBytes(body, kit.MaxAgentCommentBytes)
			shortened = true
		}
		if len(body) > left {
			if left < 256 {
				break
			}
			body = kit.ClipBytes(body, left)
			shortened = true
		}
		left -= len(body)
		out = append(out, jobapi.Comment{Author: all[i].Author.Login, Body: body, CreatedAt: all[i].CreatedAt})
	}
	slices.Reverse(out)
	if len(out) < len(all) {
		total = len(all)
	}
	return out, total, shortened
}

// Block is the catalog entry and implementation of the step type agent.
func Block() steps.Block {
	return steps.Block{Impl: New(), Type: workflow.StepType{ID: StepType, Kind: workflow.KindAgent,
		Title: "Agent", Category: workflow.CategoryAI, Icon: "bot", Needs: workflow.NeedsRepository, Kit: "agent", Reads: true, DynamicOutput: "output", Presets: presets(),
		Description: "Gives the model a task you write. It works in a checkout of a repository's default branch or, with workspace none, without a repository. When a later step posts the output, mentions in it notify nobody.",
		Inputs: []workflow.Input{
			{Name: "workspace", Type: workflow.TypeString, Literal: true, Default: workflow.WorkspaceRepository, Enum: []string{workflow.WorkspaceRepository, workflow.WorkspaceNone},
				Description: "repository checks out a repository's default branch head for the model to work in; none checks nothing out, so the model works on the prompt alone with no tool but finish (a workflow started by a webhook, a schedule or a form needs no repository for it)."},
			{Name: "repository", Type: workflow.TypeRepository, Literal: true,
				Description: "The repository to check out, as account:owner/name; the run's repository when left out. The runner gets a read-only clone token for this repository alone, and its changes can only be committed there."},
			{Name: "tools", Type: workflow.TypeString, Literal: true, Default: workflow.AgentToolsRead, Enum: workflow.AgentTools,
				Description: "read gives read-only tools; run adds commands without network where the checked-out repository has reproduction on; edit lets the model change files, which become the changes output; edit_run is edit with commands. The server grants what the checked-out repository allows and never more."},
			{Name: "context", Type: "list<string>", Literal: true, Default: []any{workflow.ContextItem}, Enum: workflow.AgentContext, MaxItems: len(workflow.AgentContext),
				Description: "What the server fetches about the run's item and shows the model, fenced as untrusted: item (title, description, author, labels), item.diff (a pull request's changed files and patches) and item.comments. Each is capped, and the prompt says what was cut."},
			{Name: "repository_labels", Type: workflow.TypeBoolean, Literal: true, Default: false,
				Description: "Also gives the model the names and descriptions of the repository's labels, fenced as untrusted, so it can pick some for a later step to add."},
			{Name: "prompt", Type: workflow.TypeString, Required: true, MaxLength: 16000, Fenced: true,
				Description: "The task. Only the text written here reads as instructions; values placed into it with templates are untrusted data, fenced apart from it."},
			{Name: "output", Type: workflow.TypeSchema, Literal: true, Default: map[string]any{},
				Description: "The fields the model must return, at most 20, each mapped to string, integer, number, boolean or list<string>. Text is at most 8000 characters, a list at most 50 entries of 500."},
		},
		Outputs: []workflow.Output{
			{Name: "output", Type: workflow.TypeAny, Description: "The fields declared in the output input. Model text, never rendered."},
			{Name: "changes", Type: "changes", Description: "The files the model changed; only with tools edit or edit_run, and missing when it changed none."},
		}}}
}
