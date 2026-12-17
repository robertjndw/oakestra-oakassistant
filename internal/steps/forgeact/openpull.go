package forgeact

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/fixplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// OpenPull is the action step type forge.open_pull. It commits an editing
// agent's change set to a new branch of the assistant's own and opens a pull
// request against the default branch. Whatever step made the changes, it holds
// them to the same rules as the fix steps: the files are validated again
// (paths, protected prefixes, file count, regular files only), the commit goes
// on top of the commit the job was given (the engine checked the change set's
// base against the commit it pinned), the branch is new and claimed before the
// first commit, the default branch is never written, nothing is forced, and
// labels come from the repository's list.
type OpenPull struct{}

// NewOpenPull returns the forge.open_pull step type.
func NewOpenPull() *OpenPull { return &OpenPull{} }

var _ steps.ActionStep = (*OpenPull)(nil)

// pullClaim is what Run saves before each write. Branch is the name the
// run picked, and Made the commit it was about to put there: a branch of
// that name is the run's own only while its head is that commit, never
// because of its name. Job is the job whose changes the commit holds.
// Commit, Pull and the two flags record how far it got, so a retry after a
// crash continues instead of writing again.
type pullClaim struct {
	Branch   string `json:"branch"`
	Job      string `json:"job,omitempty"`
	Made     string `json:"made,omitempty"`
	Commit   string `json:"commit,omitempty"`
	Pull     int    `json:"pull,omitempty"`
	URL      string `json:"url,omitempty"`
	Labeled  bool   `json:"labeled,omitempty"`
	Reviewed bool   `json:"reviewed,omitempty"`
}

// Sentences of a pull request that cannot be opened.
const (
	noCommits  = "This forge connection cannot push branches or open pull requests, so nothing is built."
	changesGon = "The changed files are no longer available, so nothing was committed."
	otherRepo  = "The changes were made in another repository than the one this step opens the pull request in, so nothing was committed. Give the step the repository the agent step checked out."
)

// Run implements steps.ActionStep.
func (*OpenPull) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	fg, repo := env.TargetForge, env.Target
	caps := fg.Capabilities()
	if !caps.Commits {
		return steps.Result{}, steps.Fail(noCommits, nil)
	}
	ch, err := env.Changes(ctx, env.Inputs["changes"])
	if err != nil {
		return steps.Result{}, err
	}
	if ch == nil || ch.Set == nil {
		return steps.Result{}, steps.Fail(changesGon, nil)
	}
	// A change set fits only the repository its job checked out: its base
	// commit means nothing anywhere else, and files read from one
	// repository must never land in another. Which repository that was is
	// the job's row, written when the clone token was minted, so neither
	// the runner nor a template can point the commit elsewhere. An unknown
	// one ("") is refused like a wrong one.
	if ch.Repository == "" || ch.Repository != repo.ID {
		return steps.Result{}, steps.Fail(otherRepo, fmt.Errorf("changes from repository %q, step targets %q", ch.Repository, repo.ID))
	}
	cs := ch.Set
	maxFiles := fixplan.DefaultMaxChangedFiles
	if n, ok := intOf(env.Inputs["max_changed_files"]); ok && n >= 1 && n <= fixplan.MaxChangedFilesLimit {
		maxFiles = n
	}
	protected := []string{fixplan.DefaultProtectedPath}
	if v, ok := env.Inputs["protected_paths"]; ok && v != nil {
		protected = stringList(v)
	}
	files, shown, reason := fixplan.CheckChanges(cs, "", maxFiles, protected)
	if reason != "" {
		return steps.Result{}, steps.Fail(reason, nil)
	}
	issue := issueOf(env)
	title, _ := env.Inputs["title"].(string)
	body, _ := env.Inputs["body"].(string)
	// Text a model or an issue wrote is defused; the definition author's
	// own words and the vetted output of a step type that rendered it (as
	// fix.implement renders the title and body) go as they are.
	if p := env.Provenance["title"]; p != steps.ProvRendered && p != steps.ProvAuthored {
		title = safetext.SafeText(strings.TrimRight(safetext.ClipText(safetext.OneLine(title), featurekit.MaxChangeTitle), ". "))
	}
	if p := env.Provenance["body"]; p != steps.ProvRendered && p != steps.ProvAuthored {
		body = safetext.SafeText(body)
	}
	if strings.TrimSpace(title) == "" {
		return steps.Result{}, steps.Fail("The pull request has no title.", nil)
	}
	body = safetext.CapComment(body, caps)
	prefix, _ := env.Inputs["branch_prefix"].(string)
	if prefix == "" {
		prefix = fixplan.DefaultBranchPrefix
	}
	base := fmt.Sprintf("%srun-%s", prefix, shortID(env.Run.ID))
	if issue > 0 {
		base = fixplan.Branch(prefix, issue)
	}
	names := fixplan.BranchNames(base)
	pv := steps.Preview{Kind: "pull", Title: title, Body: body, Branch: base}
	for _, f := range shown {
		pv.Files = append(pv.Files, steps.PreviewFile{Path: f.Path, Deleted: f.Deleted})
	}
	if env.Run.DryRun {
		pv.Notes = append(pv.Notes, "Dry run: nothing was committed and no pull request was opened.")
		return steps.Result{Preview: &pv, Note: "Dry run: the pull request is only shown."}, nil
	}
	def, err := fg.DefaultBranch(ctx, repo.Repo)
	if err != nil {
		return steps.Result{}, err
	}
	var cl pullClaim
	if _, err := claim.Load(&cl); err != nil {
		return steps.Result{}, err
	}
	job, _ := steps.ChangesJob(env.Inputs["changes"])
	if cl.Pull == 0 && cl.Job != job {
		// A retried run had its changes made again: the commit of the
		// earlier ones does not belong under this title and description.
		cl = pullClaim{Job: job}
	}
	if cl.Branch != "" && cl.Commit == "" {
		// An earlier try broke off, or found the name taken after all. The
		// name is free, holds this run's commit, or is somebody else's.
		b, err := fg.GetBranch(ctx, repo.Repo, cl.Branch)
		switch {
		case errors.Is(err, forge.ErrNotFound):
		case err != nil:
			return steps.Result{}, err
		case cl.Made != "" && b.SHA == cl.Made:
			cl.Commit = b.SHA
		default:
			cl = pullClaim{Job: job}
		}
	}
	if cl.Branch == "" {
		for _, name := range names {
			if name == def.Name {
				continue
			}
			_, err := fg.GetBranch(ctx, repo.Repo, name)
			if errors.Is(err, forge.ErrNotFound) {
				cl.Branch = name
				break
			}
			if err != nil {
				return steps.Result{}, err
			}
		}
		if cl.Branch == "" {
			return steps.Result{}, steps.Fail(fixplan.ReasonAllBranchesTaken(names), nil)
		}
		if err := claim.Save(ctx, cl); err != nil {
			return steps.Result{}, err
		}
	}
	if cl.Branch == def.Name {
		return steps.Result{}, steps.Fail("The pull request's branch would be the default branch.", nil)
	}
	pv.Branch = cl.Branch
	if cl.Commit == "" {
		sha, err := fg.CommitFiles(ctx, repo.Repo, forge.NewCommit{Branch: cl.Branch, ParentSHA: cs.BaseSHA,
			Message: fixplan.CommitMessage(title, issue), Files: files,
			Created: func(ctx context.Context, sha string) error {
				cl.Made = sha
				return claim.Save(ctx, cl)
			}})
		switch {
		case errors.Is(err, forge.ErrConflict):
			// Someone created the branch between the look and the commit.
			return steps.Result{}, steps.Fail(fixplan.ReasonForeignBranch(cl.Branch), err)
		case errors.Is(err, forge.ErrForbidden):
			return steps.Result{}, steps.Fail(fixplan.ReasonForbidden, err)
		case errors.Is(err, forge.ErrInvalid):
			return steps.Result{}, steps.Fail(fixplan.ReasonRefused, err)
		case err != nil:
			return steps.Result{}, err
		}
		cl.Commit = sha
		if err := claim.Save(ctx, cl); err != nil {
			return steps.Result{}, err
		}
	}
	pv.Commit = cl.Commit
	var pull forge.PullRequest
	if cl.Pull == 0 {
		// OpenPull answers the open pull request of the same branches when
		// there is one, so a try that broke off after it opens nothing new.
		pull, err = fg.OpenPull(ctx, repo.Repo, forge.NewPull{Title: title, Body: body, Head: cl.Branch, Base: def.Name,
			Draft: boolInput(env.Inputs, "draft", true)})
		switch {
		case errors.Is(err, forge.ErrForbidden):
			return steps.Result{}, steps.Fail(fixplan.ReasonForbidden, err)
		case errors.Is(err, forge.ErrInvalid):
			return steps.Result{}, steps.Fail(fixplan.ReasonPullRefused(cl.Branch), err)
		case err != nil:
			return steps.Result{}, err
		}
		cl.Pull, cl.URL = pull.Number, pull.URL
		if err := claim.Save(ctx, cl); err != nil {
			return steps.Result{}, err
		}
	} else if pull, err = fg.GetPull(ctx, repo.Repo, cl.Pull); err != nil {
		return steps.Result{}, err
	}
	pv.URL, pv.Posted = cl.URL, true
	labels, notes, err := fixplan.RepoLabels(ctx, fg, repo.Repo, stringList(env.Inputs["pr_labels"]))
	if err != nil {
		return steps.Result{}, err
	}
	pv.Labels, pv.Notes = labels, notes
	if len(labels) > 0 && !cl.Labeled {
		if err := fg.AddLabels(ctx, repo.Repo, forge.PullSubject(cl.Pull), labels); err != nil {
			return steps.Result{}, err
		}
		cl.Labeled = true
		if err := claim.Save(ctx, cl); err != nil {
			return steps.Result{}, err
		}
	}
	reviewer, _ := env.Inputs["reviewer"].(string)
	if boolInput(env.Inputs, "request_review", true) && reviewer != "" && !cl.Reviewed {
		if err := fg.RequestReviewers(ctx, repo.Repo, cl.Pull, []string{reviewer}); err != nil {
			return steps.Result{}, err
		}
		cl.Reviewed = true
		if err := claim.Save(ctx, cl); err != nil {
			return steps.Result{}, err
		}
	}
	return steps.Result{
		Outputs: map[string]any{"pull": pullValue(pull, targetRef(env)), "url": cl.URL, "number": int64(cl.Pull), "branch": cl.Branch},
		Preview: &pv,
		Watch:   &steps.Watch{Pull: cl.Pull},
		Note:    fmt.Sprintf("Opened #%d from %s.", cl.Pull, cl.Branch),
	}, nil
}

// issueOf is the number of the issue input, 0 when there is none or it is
// not an issue of the repository the pull request is opened in: the branch
// name and the description's link would name another repository's issue.
// An issue that names no repository belongs to the run's.
func issueOf(env steps.Env) int {
	m, ok := env.Inputs["issue"].(map[string]any)
	if !ok || m["kind"] != "issue" {
		return 0
	}
	repo, _ := m["repository"].(string)
	if repo == "" {
		repo = env.RepositoryRef
	}
	if !strings.EqualFold(repo, targetRef(env)) {
		return 0
	}
	n, _ := intOf(m["number"])
	return n
}

// targetRef names the repository the step acts on, as workflows do.
func targetRef(env steps.Env) string {
	if r, _ := env.Inputs["repository"].(string); r != "" {
		return r
	}
	return env.RepositoryRef
}

func shortID(id string) string {
	id = sanitize(strings.ToLower(id))
	if len(id) > 12 {
		id = id[len(id)-12:]
	}
	return id
}

// pullValue is a pull request as the catalog type pull.
func pullValue(p forge.PullRequest, ref string) map[string]any {
	labels := make([]any, 0, len(p.Labels))
	for _, l := range p.Labels {
		labels = append(labels, l)
	}
	return map[string]any{
		"kind": "pull", "number": int64(p.Number), "title": p.Title, "body": p.Body, "url": p.URL, "state": string(p.State),
		"author": p.Author.Login, "by_assistant": true, "labels": labels, "assignees": []any{}, "repository": ref,
		"draft": p.Draft, "merged": p.Merged, "fork": p.IsFork, "head_sha": p.HeadSHA, "head_ref": p.HeadRef, "base_ref": p.BaseRef,
	}
}

// OpenPullBlock is the catalog entry and implementation of the step type forge.open_pull.
func OpenPullBlock() steps.Block {
	return steps.Block{Impl: NewOpenPull(), Type: workflow.StepType{ID: OpenPullStep, Kind: workflow.KindAction,
		Title: "Open pull request", Category: workflow.CategoryRepository, Icon: "git-pull-request-create", Needs: workflow.NeedsRepository, Writes: true, Changes: true,
		Description: "Commits changes to a new branch of the assistant's own and opens a pull request against the default branch. Never merges, never forces, never writes a branch it did not create.",
		Inputs: []workflow.Input{
			{Name: "repository", Type: workflow.TypeRepository, Literal: true,
				Description: "Where to open it; the run's repository when left out. Changes are only ever committed to the repository their agent step checked out, so name the same one."},
			{Name: "changes", Type: "changes", Required: true, Description: "An editing agent's changes."},
			{Name: "title", Type: workflow.TypeString, Required: true, MaxLength: 256, Description: "The pull request's title."},
			{Name: "body", Type: workflow.TypeString, Default: "", MaxLength: workflow.MaxCommentLength, Description: "Its description."},
			{Name: "issue", Type: workflow.OnIssue, Description: "The issue it fixes: the branch is named after it and the description links it. Only an issue of the repository it opens the pull request in; otherwise the branch is named after the run."},
			{Name: "branch_prefix", Type: workflow.TypeString, Literal: true, Default: "oakassistant/", MaxLength: workflow.MaxBranchPrefix, Format: workflow.FormatBranchPrefix,
				Description: "Comes before issue-<number> in the branch name."},
			{Name: "draft", Type: workflow.TypeBoolean, Default: true, Description: "Opens it as a draft."},
			{Name: "pr_labels", Type: "list<string>", Default: []any{}, MaxItems: workflow.MaxPRLabels, MaxLength: workflow.MaxLabelLength, Format: workflow.FormatLabel,
				Description: "Labels to set where the repository has them."},
			workflow.ProtectedPathsInput(),
			workflow.MaxChangedFilesInput(),
			{Name: "request_review", Type: workflow.TypeBoolean, Default: true, Description: "Asks reviewer to review it."},
			{Name: "reviewer", Type: workflow.TypeLogin, Description: "Who to ask, for example whoever approved the plan."},
		},
		Outputs: []workflow.Output{
			{Name: "pull", Type: workflow.OnPull, Description: "The pull request."},
			{Name: "url", Type: workflow.TypeString, Description: "Link to it."},
			{Name: "number", Type: workflow.TypeInteger, Description: "Its number."},
			{Name: "branch", Type: workflow.TypeBranch, Description: "The branch it claimed."},
		}}}
}
