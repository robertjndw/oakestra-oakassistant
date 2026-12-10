// Package triage is the server side of the issue triage feature
// (issue_triage): which events create a triage job, what the runner's spec
// carries, and how a triage result is published. The prompt and the
// result schema live in featurekit, which the runner shares.
//
// Triggers: an issue that is opened or reopened, unless it is a pull
// request, the bot opened it, or it already carries the bot's triage
// comment (a reopened issue keeps its triage). A "/oak triage" comment on
// an issue from a user with write access (forge.CanCommand) always
// triggers and gets an "eyes" reaction. Automatic triggers of an issue all
// end their dedupe key in KeyAutomatic, so opening and reopening it any
// number of times yields one automatic job; a command's key ends in the
// event's TriggerID, so one comment never yields two jobs, and a plain and
// a "/oak triage thorough" comment are two jobs.
//
// Depth: with a decision model available, a Fast triage (the default) is
// made by it alone in the runner: type, labels (one yes/no per eligible
// label, kept at min_confidence, at most max_labels), duplicates among the
// shown open issues, a missing information checklist for bugs, the
// confidence from the type's probability and a summary built from those
// answers; suspected area and assignee stay empty. Thorough runs the agent
// over the code, with the decision model's answers handed in as decided.
// "/oak triage thorough" forces Thorough for that run: Prepare reads the
// command from the job's stored triggering event. Without a decision model
// every triage is Thorough with nothing handed in.
//
// Prepare gathers the issue and its conversation (without the bot's own
// comments), the label list with descriptions filtered by the allow or
// deny list, the assignable users, the CODEOWNERS text, the 30 newest open
// issues as duplicate candidates, and the default branch head, which pins
// the checkout as a SHA. The runner gets only read-only tools; the prompt
// asks it to locate the code and use git_log and git_blame on the suspected
// files to find owners.
//
// Publish trusts nothing in the result: labels must be repository labels
// that pass the allow or deny list (at most max_labels), duplicates must be
// among the open issues triage was shown, suspected paths must be
// repository paths, and assignee candidates must be assignable. Dropped
// items are listed in the preview's notes. Candidates are ranked by Rank:
// named code owners of a suspected path, then other code owners of those
// paths, then the model's order. The comment renders every login and label
// as a code span and defuses mentions in model text, so it notifies
// nobody; it is upserted under Marker, so a rerun edits it in place. A
// result whose decisions block says fast ends with a line offering
// "/oak triage thorough" (the configured trigger) for a look at the code.
//
// suggest posts or updates that comment and changes nothing else. apply
// also adds the labels and assigns the top candidate, but only when the
// confidence reaches min_confidence, the option assign is on, and the
// issue has no assignee yet; labels are only added, never removed. Labels
// the decision model decided (rated at or above min_confidence in the
// decisions block) are added even when the confidence is lower, because
// that confidence is only the type's probability.
// With the option issue_type on (the default) and the confidence reached,
// apply also gives an issue that has no type yet the forge's issue type
// that fits the triage type (PickIssueType: Bug, Feature, Question, and
// Documentation or Chore before Task); an issue with a type keeps it, and
// a type the forge refuses is noted and left out of the comment. A dry
// run renders the comment, the labels and the assignee into the preview
// and writes nothing. A result of type bug asks for a bug_enrichment
// follow-up (features.FollowUp with features.KeyBugReport), which the
// jobs package queues when enrichment is not off on the repository.
//
// Options (repo_features.options), all optional:
//
//	{"label_allowlist": [], "label_denylist": [], "max_labels": 3,
//	 "assign": true, "issue_type": true, "min_confidence": 0.7, "depth": "fast"}
//
// label_allowlist and label_denylist are exclusive; max_labels is 0 to
// 10; min_confidence is 0 to 1; depth is fast or thorough.
package triage
