// Package agent is the workflow step type agent: a task the workflow's
// author wrote, run by the model over a checkout of a repository.
//
// The checkout is always the default branch head of the step's target
// repository (its repository input, else the run's), pinned in Prepare, so
// a pull request's head, a fork's above all, is never checked out, and the
// job's clone token is minted for that one repository. The tools input asks
// for a tool set; jobs.grantToolSet decides what the job gets for the
// checked-out repository and commit.
//
// With the workspace input none, Prepare asks for a spec without a
// workspace (jobs.Prepared.Workspace): no checkout, no clone token, no
// tool but finish, no changes output. In a run without an item the
// context input is ignored (there is no item) and a workspace needs the
// repository input.
//
// The prompt input is the only instruction: the engine resolves it to
// workflow parts, and every value a template placed into it travels apart
// from the author's text to the runner, which fences each one
// (kit.AgentID). The context input names what Prepare reads about
// the run's item from the run's repository (item, item.diff,
// item.comments), cut to the kit's caps with a record of what was cut.
// repository_labels adds the names and descriptions of the repository's
// labels, fenced like the rest; the job then needs a runner that knows them
// (jobapi.CapabilityRepositoryLabels). It is not a context entry because runs
// without an item can use it too, if the step names a repository.
//
// The result schema is built from the output input (kit.CustomSchema);
// the job API checks a result against it when it is posted, the engine
// before Finalize and Finalize once more. The output output is model text
// and never rendered. With tools edit or edit_run a non-empty change set
// becomes the changes output; an empty one is no output and a note, so
// the steps that need it skip. Only the repository the job checked out may
// receive the changes (steps.Changes.Repository).
//
// Block returns the step type as a steps.Block: its catalog entry (inputs,
// outputs, title, category, icon, what a run needs) beside its
// implementation; internal/blocks lists it. The entry carries presets
// (presets.go): complete, editable prompts with context and output for the
// common tasks (classify, summarize, extract, answer, draft a reply, review
// changes, change files), which name no other step or trigger.
//
// The package imports steps, workflow, kit, jobs, jobapi and forge, and
// no engine or adapter.
package agent
