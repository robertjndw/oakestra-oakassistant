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
// Backfill: issues that were open before the first poll are never
// triggered, so BackfillCandidates offers every open issue the bot did not
// open, under KeyAutomatic as well. An admin's backfill of an issue and its
// automatic triage therefore share one dedupe key and never both run.
//
// Depth: with a decision model available, a Fast triage (the default) is
// made by it alone in the runner: type, labels (one yes/no per eligible
// label, kept at min_confidence, at most max_labels), duplicates among the
// shown issues, a missing information checklist for bugs, the
// confidence from the type's probability and a summary built from those
// answers; suspected area and assignee stay empty. Thorough runs the agent
// over the code, with the decision model's answers handed in as decided.
// "/oak triage thorough" forces Thorough for that run: Prepare reads the
// command from the job's stored triggering event. Without a decision model
// every triage is Thorough with nothing handed in.
//
// Prepare gathers the issue and its conversation (without the bot's own
// comments), the label list with descriptions filtered by the allow or
// deny list (each label with its label_instructions rule, matched by name
// in any case), the assignable users, the CODEOWNERS text, the duplicate
// candidates and the label history, and the default branch head, which
// pins the checkout as a SHA. The duplicate candidates are up to 10 issues,
// open or closed, from a forge search on the title's distinctive words
// (searchWords: at most 6, no stopwords or words every issue uses), then
// the 30 newest open issues, without the issue itself; featurekit cuts the
// list from its end. The label history (labelHistory) comes from the 100
// newest label changes: examples are other issues with the eligible labels
// people (not the bot) gave them and that are still on, at most 20 issues;
// corrections are eligible labels the bot added and a person removed and
// nobody put back, newest first, at most 10. Search and history are hints:
// when the forge cannot answer them, triage runs without them, unless the
// job's context ended. The runner gets only read-only tools; the prompt
// asks it to locate the code and use git_log and git_blame on the suspected
// files to find owners.
//
// Publish trusts nothing in the result: labels must be repository labels
// that pass the allow or deny list (at most max_labels), duplicates must be
// issues of the repository other than the issue itself (one of the newest
// open issues, or found with GetIssue; a pull request or unknown number is
// dropped, and a closed one is rendered "(closed)"), suspected paths must be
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
// a type the forge refuses is noted and left out of the comment. With
// needs_info_label set, apply adds that label to a bug whose checked
// missing information list is not empty, when the confidence reaches
// min_confidence or the decision model rated a missing item at least that
// likely; it bypasses max_labels and the allow or deny list, a repository
// without the label gets a note instead, and the comment says the issue is
// labeled until the report is complete.
//
// The comment option decides whether apply mode posts the comment:
// always (the default); when_needed only when it says something the
// changes do not (possible duplicates, missing information, labels held
// back for low confidence) or when nothing was changed, so a triage never
// vanishes silently; never not at all. A skipped comment still renders
// into the preview with NoComment set and a note saying why, the labels,
// assignee and type are set as usual, and an earlier triage comment is
// neither edited nor deleted. The preview counts as posted when anything
// was written (comment, labels, assignee or type). Suggest mode ignores
// the option, since its comment is all it writes. Without a comment the
// Triggers check for the bot's comment finds nothing, so a reopened issue
// is kept from a second automatic triage by the dedupe key alone
// (KeyAutomatic); an issue only triaged by a command and later reopened
// gets an automatic triage. A dry
// run renders the comment, the labels and the assignee into the preview
// and writes nothing; NoComment and its note show as they would for real. A result of type bug asks for a bug_enrichment
// follow-up (features.FollowUp with features.KeyBugReport), which the
// jobs package queues when enrichment is not off on the repository.
//
// Outcome: the jobs package calls CheckOutcome once per published triage,
// a week later (jobs.OutcomeDelay). It only reads the forge: the issue, its
// label changes (IssueLabelEvents, the first 100), the label list and the
// comments. A label change counts as a person acting on the triage when
// its actor is neither empty nor the bot (Self) and it came after the
// publish (features.Job.PublishedAt). The labels the comment named are the
// result's labels the repository still has plus the ones Publish set
// (preview.Labels, which holds the needs_info_label too). A label Publish
// set is kept (still on) or removed; one it only suggested (suggest mode,
// or held back for low confidence) is adopted (a person added it and it
// is still on) or ignored (off now); a suggested label that was on the
// issue before the triage and still is says nothing about the suggestion
// and is left out. missed are labels a person added after the triage that
// it did not name, that are still on and that it could have chosen
// (the allow or deny list in force at the check). The assignee and the issue type
// Publish set are kept or changed ("" when it set none); duplicates counts
// the result's duplicates; closed_as_duplicate is a closed issue with
// state reason duplicate; reactions are the thumbs on the bot's comment
// under Marker (none when the job posted no comment, even if an earlier
// triage's comment is there); depth is fast when the decisions block says so, thorough
// otherwise; mode is the mode the job published in. SummarizeOutcomes adds
// the outcomes up for the admin API, leaving gone issues out: label
// totals (set is kept plus removed, suggested is adopted plus ignored),
// per label worst first (removed plus missed plus ignored, then name, at
// most 20), assignee, issue type, duplicates, reactions and the label
// totals per depth; it answers null when no outcome counts.
//
// Options (repo_features.options), all optional:
//
//	{"label_allowlist": [], "label_denylist": [], "max_labels": 3,
//	 "assign": true, "issue_type": true, "min_confidence": 0.7, "depth": "fast",
//	 "label_instructions": {}, "needs_info_label": "", "comment": "always"}
//
// label_allowlist and label_denylist are exclusive; max_labels is 0 to
// 10; min_confidence is 0 to 1; depth is fast or thorough;
// label_instructions maps at most 100 label names to a rule of 1 to 500
// characters (line breaks and tabs are the only control characters
// allowed); needs_info_label is empty or a label name; comment is always,
// when_needed or never.
package triage
