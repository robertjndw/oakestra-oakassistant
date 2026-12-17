// Package legacyimport carries an installation of the fixed features
// (pr_review, issue_triage, bug_enrichment, fix_issue) over to workflows,
// once, when the first server with workflows starts.
//
// Run reads repo_features, fix_runs and the jobs of the owner "features",
// decides everything, and then writes in one transaction: the workflows
// (engine.ImportTx, each checked like any Save), runs that carry over what
// the features were doing, the cancellation of the features' active jobs
// (jobs.EndOwnerTx) and the report under the setting
// store.SettingLegacyImport, which marks the import done. cmd/oas-server
// calls it before the poller, the engine and the job loop start. A crash
// before the commit leaves nothing, so the next start runs it again; a
// database without repositories gets an empty report. repo_features and
// fix_runs are only read and stay as they are.
//
// # Workflows
//
// A repository without a repo_features row had the feature in suggest
// mode, as the features' defaults said. Per feature, repositories with the
// same mode and the same effective options (parsed with the features'
// leniency: unknown keys ignored, out-of-range numbers clamped) share one
// workflow, at most 100 repositories each; off makes none. Each feature
// takes its one template (review, triage, enrichment, fix-issue), names
// the repositories in its one repository trigger and sets its settings to
// the options; the switch that gives the template its
// rights follows the mode alone: suggest has apply_changes and
// request_changes off and after_plan stop, apply has them on (review:
// request_changes as the option said) and after_plan ask, or build when
// require_approval is off. No workflow can do more than the mode it
// replaces: a suggest workflow runs no step that labels, assigns, sets a
// type, commits, opens a pull request or requests changes, whatever its
// options said; the settings switch those steps off or an end stops the
// run before them (TestSuggestNeverWrites).
//
// A feature with one group is named like its template ("Issue triage");
// with several, each is "<template name> (<mode>, <first repository>[ and N
// more])". A name already taken (case ignored) gets " 2", " 3" and so on.
// Enrichment is grouped before triage: a triage workflow's start_workflow
// step names the enrichment workflow of its own repositories, so the key
// of a triage group includes that name (the enrichment_workflow setting),
// and where enrichment was off the setting is empty, which switches the
// step off.
//
// Every option is the template's setting of the same name (fix_issue's
// require_approval is after_plan); what each setting reaches (optionTable
// in the tests fails for any option of the stored types that is missing or
// changes nothing in the expanded definition):
//
//	pr_review   auto_review          triggers pull.opened, pull.reopened, pull.ready_for_review, pull.head_changed
//	            review_drafts        without it (and with auto_review) a condition: drafts only on a request or command
//	            request_changes      review.request_changes and post.request_changes, apply only
//	            inline_min_severity  post.inline_min_severity
//	            max_inline_comments  post.max_inline_comments
//	            instructions         review.instructions
//	            comment_template     post.comment_template
//	            summary_template     post.summary_template
//	issue_triage label_allowlist, label_denylist, max_labels, assign, min_confidence, issue_type, depth,
//	            label_instructions, needs_info_label, comment: the triage step's inputs of the same names
//	bug_enrichment bug_label         the label in the workflow's condition; "" switches the issue triggers off
//	            reproduced_label, cannot_reproduce_label: the enrich step's inputs
//	fix_issue   require_approval     after_plan ask or build (apply mode only; suggest is stop)
//	            approvers            from on every command, thumbs-up and feedback matcher; assignment stays open
//	            draft, request_review, pr_labels, branch_prefix: the pr step's inputs
//	            max_changed_files, protected_paths: code, revise, pr and push
//	            max_feedback_rounds  hand_over.max_rounds
//	            plan_expiry_days     the approval wait's timeout and the expired status's days
//	            instructions         plan, code and revise
//
// An option the features would have corrected or ignored (out of range,
// not a label name, an invalid login) is a Problem in the report and a
// warning in the log, with the value that is used; a mode the features did
// not know, or a group whose definition does not pass the checks, makes no
// workflow and is reported too. Nothing stops the server.
//
// # What the features handled
//
// Every job the features ran for real whose trigger key a workflow trigger
// makes again becomes a run of the replacing workflow under the engine's
// dedupe key (imported, outcome "imported", the job's state; a job the
// import cancels is a cancelled run): a review's head SHA becomes the
// scope head:<sha>, triage's "auto" and enrichment's "bug" the scope item,
// and a key from an event (a command, an assignment) event:<repository
// id>/<trigger id>. A trigger the poller delivers again, also one the
// features saw before the update but the poller had not moved past, then
// finds its key taken: a done run is never run again, a failed or
// cancelled one only by a person. Dry runs, manual runs and the phases of
// a fix run handle nothing. engine.Retry refuses imported runs.
//
// # Fix runs
//
// fix_runs rows that wait become waiting runs of the fix workflow of their
// repository, as internal/steps/fix describes ("Waiting runs for an
// importer"): awaiting_approval waits for the approval (deadline
// plan_posted_at plus plan_expiry_days, thumbs-ups counted from
// plan_posted_at), pr_open waits for feedback with its published rounds
// and answered items kept, handed_over waits for the pull request to end.
// A pull request run needs apply mode; a run that does not fit its
// repository's workflow is reported and left alone. Rows that were
// planning or implementing end as cancelled runs whose finally steps put
// one sentence and the command to start again on the plan comment; the
// engine retries that write with a backoff (five tries over a few
// minutes) when the forge is down.
package legacyimport
