// Package triageplan holds what issue triage does with a result for the
// triage step type (internal/steps/triage); legacyimport reads its Options
// to carry stored issue_triage options over. Build turns the model's
// result into a Plan: labels from the repository's own list, the confidence
// threshold, duplicates that exist, the ranked assignee and the forge's issue
// type, each dropped item named in notes; Render words the comment. Inputs
// builds the prompt inputs (labels with their rules, recent issues, label
// history, code owners). OutcomeOf, Summarize and SummarizeOutcomes read what
// came of a triage some days later. The package imports forge, featurekit,
// issuekit and safetext, and no step or engine.
package triageplan
