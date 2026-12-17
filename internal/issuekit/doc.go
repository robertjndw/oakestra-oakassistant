// Package issuekit holds what the issue step types (triage, enrich) and
// legacyimport both need from the forge and from a job's result: reading an
// issue for a prompt (ReadIssue), the label helpers (LabelSet, HasLabel,
// ValidLabelName), whether the bot left a comment with a marker
// (HasBotComment), confidence text (Percent) and the strict result decoder.
// There is one copy of each, so the step types cannot drift apart. The package
// imports forge, featurekit and jobapi only, and no step or engine.
package issuekit
