// Package triage holds the workflow step types triage (agent) and
// triage.post (action). The checks and the comment's wording live in
// package triageplan.
//
// triage works out an issue's type, labels, likely duplicates and assignee
// candidates. Prepare reads the issue and builds the model's inputs (the
// labels it may choose, the users it may name, duplicate candidates, what
// people did with labels before); "/oak triage thorough" makes that one run
// thorough. Finalize checks the result against the forge again and offers
// what the steps after it may write, whether or not the workflow has them:
// labels the issue lacks that the repository has and the lists allow (and
// needs_info_label for a bug report that lacks information), an assignable
// assignee when the issue has none, the repository's issue type when it has
// none, each only when the triage is confident enough (min_confidence). It
// writes nothing and renders no comment; its draft output is what
// triage.post words the comment from. What Finalize dropped and why is in
// the step's preview.
//
// triage.post posts the one triage comment (marker oakassistant:issue_triage)
// and edits it in place on later runs. It reads the issue just before it
// writes and words the comment from the draft and that state: a label is
// listed as set only when it is on the issue (the others as suggested), "Assigned"
// and "issue type set" only when the issue has them, the needs_info sentence
// only when the label is on. So the comment is true whichever writing steps
// (forge.add_labels, forge.assign, forge.set_issue_type) come before it,
// whatever the forge refused and whatever a person changed in between; the
// templates put it after the writing steps. Its when input is always or
// when_needed: when_needed skips with a sentence when the issue already shows
// everything the comment would say (no possible duplicates, no missing
// information, every label on), and posts when the issue shows nothing of
// the triage, so there is always some sign that it ran. A workflow that
// wants no comment has no triage.post. It saves a claim before the write, so
// a cancelled or replaced run never posts and a step tried again after a
// crash edits the same comment; a dry run renders the comment from the issue
// as it is and writes nothing; a pull request or a deleted issue skips it.
// The draft is decoded strictly and bounded, and every text the model wrote
// goes through safetext as in a comment of its own.
//
// CheckOutcome (a week after the first write that took the triage's outputs,
// triage.post included) is one check for all of the triage's writes; its mode
// is apply when a label, an assignee or an issue type was written, suggest
// otherwise. CheckStart refuses an automatic trigger on an issue that carries
// the assistant's triage comment before any run or model call.
//
// The prompt input holds the model's task, featurekit.TriagePrompt by
// default (steps.PromptInput). A changed task goes to the runner as
// TriageInputs.Prompt and needs a runner that announces it can use it
// (Prepared.Needs); with it the decision model is not asked, so depth fast
// cannot let the decision model triage alone without the author's words.
//
// Block and PostBlock return the step types as steps.Block: each catalog
// entry (inputs, outputs, title, category, icon, what a run needs) beside
// its implementation; internal/blocks lists them.
//
// The package imports steps, workflow, triageplan, issuekit, forge, jobs,
// safetext and featurekit, and no engine or adapter.
package triage
