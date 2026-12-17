// Package triage is the workflow step type triage: the agent step that works
// out an issue's type, labels, likely duplicates and assignee candidates. The
// checks live in package triageplan.
//
// Prepare reads the issue and builds the model's inputs (the labels it may
// choose, the users it may name, duplicate candidates, what people did with
// labels before); "/oak triage thorough" makes that one run thorough.
// Finalize checks the result against the forge again and hands on vetted
// outputs: labels the repository has and the lists allow, an assignable
// assignee, an issue type of the repository, a rendered comment
// (Output.Rendered, so forge.comment takes it as it is) and whether the
// comment option asks for it. It writes nothing: forge.comment,
// forge.add_labels, forge.assign and forge.set_issue_type do, each safe
// alone. What Finalize dropped and why is in the step's preview.
//
// A forge may refuse the issue type (an App without the permission). The
// type is therefore written first, and forge.set_issue_type reports
// refused; Finalize renders the comment twice from the same plan, once as
// is (comment, post_comment) and once for a refused type (comment_refused,
// post_comment_refused: the plan without its type, so the comment never says
// a type was set that was not, and the comment option judges what is
// left). The built-in triage template, with apply_changes on, picks the
// variant by refused, under the same marker.
//
// CheckOutcome (a week after the first write that took the outputs) is one
// check for all of the triage's writes and answers the same shape the
// issue_triage feature stored. CheckStart refuses an automatic trigger on an
// issue that carries the assistant's triage comment before any run or model
// call.
//
// The prompt input holds the model's task, featurekit.TriagePrompt by
// default (steps.PromptInput). A changed task goes to the runner as
// TriageInputs.Prompt and needs a runner that announces it can use it
// (Prepared.Needs); with it the decision model is not asked, so depth fast
// cannot let the decision model triage alone without the author's words.
//
// Block returns the step type as a steps.Block: its catalog entry (inputs,
// outputs, title, category, icon, what a run needs) beside its
// implementation; internal/blocks lists it.
//
// The package imports steps, workflow, triageplan, issuekit, forge, jobs and
// featurekit, and no engine or adapter.
package triage
