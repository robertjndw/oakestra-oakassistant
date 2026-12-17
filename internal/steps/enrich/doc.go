// Package enrich is the workflow step type enrich: the agent step that
// restates a bug report, lists what is missing, suspects files and commits
// and, where the repository allows reproduction, tries to reproduce the bug in
// the sandbox. Prepare offers the run tool only when the repository enabled
// reproduction, on the default branch head. Finalize drops a reproduction
// verdict the runner's report does not back (no run tool, or no run call),
// renders the comment (Output.Rendered, so forge.comment posts it as it is)
// and names the label the verdict earns as an output; forge.add_labels checks
// it against the repository and the issue before it writes. The rendering is
// in package enrichplan.
//
// The prompt input holds the model's task, featurekit.EnrichPrompt by
// default (steps.PromptInput); a changed one goes to the runner as
// EnrichInputs.Prompt, needs a runner that announces it can use it, and
// leaves the severity to the agent instead of the decision model.
//
// Block returns the step type as a steps.Block: its catalog entry (inputs,
// outputs, title, category, icon, what a run needs) beside its
// implementation; internal/blocks lists it.
//
// The package imports steps, workflow, enrichplan, issuekit, jobs and
// featurekit, and no engine or adapter.
package enrich
