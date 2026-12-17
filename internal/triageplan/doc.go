// Package triageplan holds what issue triage does with a result for the
// triage step types (internal/steps/triage). Build turns the model's result
// into a Plan: labels from the repository's own list, the confidence
// threshold, duplicates that exist, the ranked assignee and the forge's issue
// type, each dropped item named in notes, and what the steps after the
// triage may write. Plan.Draft is what the triage comment is worded from;
// Render words it from a draft and the issue as it is when it is posted, so
// it only says something is set when the issue shows it, and Draft.Unneeded
// says when a comment posted only when needed has nothing to add. Inputs
// builds the prompt inputs (labels with their rules, recent issues, label
// history, code owners). OutcomeOf, Summarize and SummarizeOutcomes read what
// came of a triage some days later. The package imports forge, featurekit,
// issuekit and safetext, and no step or engine.
package triageplan
