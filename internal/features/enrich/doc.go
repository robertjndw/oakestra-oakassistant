// Package enrich is the server side of the bug enrichment feature
// (bug_enrichment): which events create an enrichment job, what the
// runner's spec carries, and how the result is published. The prompt and
// the result schema live in featurekit.
//
// Triggers: an open issue (never a pull request, never one the bot opened)
// that carries the bug_label option's label (default "bug") on
// issue_opened, issue_reopened or issue_updated; issue_triage's follow-up
// when it classified an issue as a bug; and a "/oak enrich" comment on an
// issue from a user with write access, which gets an "eyes" reaction. The
// label trigger and the triage follow-up share the dedupe key
// features.KeyBugReport, so an issue gets one automatic enrichment however
// often it is updated; the command uses the comment's TriggerID and always
// runs.
//
// Prepare reads the issue and its conversation (without the bot's own
// comments) and pins the default branch head as a SHA. The checkout is
// therefore always code the repository holds, never a fork's. A static job
// gets read-only tools. When the repository has reproduction on, the spec
// asks for the run tool with the repository's setup and test commands and
// the per-command and per-job limits; the runner offers it only when its
// privilege separation is active and otherwise runs the static analysis.
//
// Publish trusts the runner's report over the model: a reproduction verdict
// counts only when the runner offered the run tool and the model called
// it; otherwise the verdict is dropped (noted in the preview), and the
// comment says why the analysis is static (reproduction off, or on but
// without separation). The comment restates the bug, lists missing
// information as a checklist, and folds suspected files, suspected
// commits (labelled as suspicions), the reproduction recipe and the
// commands and trimmed log into <details>. Mentions in model text are
// defused and HTML comment openers broken, and the comment is upserted
// under Marker.
//
// suggest posts or updates that comment and changes nothing else. apply
// also adds reproduced_label after a "reproduced" verdict or
// cannot_reproduce_label after "not_reproduced", only when the repository
// has that label and the issue lacks it; labels are never removed. A dry
// run renders the comment and the label into the preview and writes
// nothing.
//
// With a decision model, the runner has it pre-answer the severity (a
// score over low, medium, high and critical) and writes that over the
// agent's estimate; Publish renders the severity as it comes.
//
// Options (repo_features.options), all optional; "" turns a label off:
//
//	{"bug_label": "bug", "reproduced_label": "reproduced",
//	 "cannot_reproduce_label": "cannot-reproduce"}
package enrich
