// Package fixissue is the server side of the fix issue feature
// (fix_issue): a maintainer hands an issue to the bot, approves a short
// plan, gets a small pull request and has its review feedback answered.
// The three prompts and the result schema live in featurekit.
//
// One feature id covers three kinds of job, told apart by the job's phase:
// plan (on the issue), implement (on the issue, after approval) and
// feedback (on the bot's pull request). Where a run stands is one row of
// fix_runs per repository and issue, the table this package owns: planning,
// awaiting_approval, implementing, pr_open, handed_over, stopped, done. A
// new request on an issue whose run is stopped or done starts over in the
// same row.
//
// Who may steer a run: people with write access, and when the approvers
// option is set only those of them on the list. Everyone else's commands,
// reactions and review comments are ignored.
//
// # Triggers
//
//   - issue_assigned on an open issue: a plan job. The event does not say
//     who assigned, so the job is automatic (capped) but may rerun a failed
//     plan. Ignored while a plan waits or is being built.
//   - "/oak fix [note]" on an issue: a plan job. On an issue that has a plan
//     the note is a change request, and the previous plan goes into the
//     prompt with it. While the run is being built the command gets a
//     "confused" reaction instead.
//   - "/oak approve" on the issue while the plan waits, in apply mode: the
//     implement job, keyed "implement:<plan revision>". The run moves to
//     implementing at once. The command works again while implementing, to
//     rerun a job that is still live or whose end was never reported
//     (see Ended jobs); a reported failure stops the run.
//   - "/oak fix <change>" on the bot's own pull request: a feedback job
//     with that comment as an item.
//   - "/oak stop" on the issue or the pull request: no job. The run is
//     stopped, the plan comment says so, the bot's account and handle are
//     taken off the issue's assignees, and the pull request stays open.
//   - issue_closed ends a run that is still planning or waiting.
//
// Accepted commands get "eyes" (stop a thumbs-up), commands that do not
// apply right now "confused". An assignment gets a thumbs-up on the issue
// once its plan job is queued (features.QueuedObserver). A manual run from
// the admin API plans.
//
// # Watch
//
// Approval by reaction and review feedback arrive through no event, so
// Watch looks after every poll, in apply mode only and only at runs that
// wait (at most maxWatched per call, the longest unseen first; one query
// when there are none):
//
//   - a waiting plan: a thumbs-up on the plan comment by an approver, given
//     after the current text was posted, approves it like the command. With
//     require_approval off the implement job is asked for right away as an
//     automatic job. A plan older than plan_expiry_days is stopped.
//   - an open pull request: merged or closed ends the run. Review texts and
//     inline comments by approvers that are neither the bot's own nor
//     answered nor an approving review start a feedback job, keyed by the
//     head commit and the newest item. After max_feedback_rounds the bot
//     says once on the pull request that people take over (handed_over).
//
// Watch triggers that an approver caused are manual, and a manual trigger
// reruns a failed job, so each is returned once: the approval moves the run
// on, and the last feedback key is kept in the row.
//
// # Prepare
//
// plan: read-only tools on the default branch head; the run goes (back) to
// planning. implement: the edit tools with the run tool asked for (package
// jobs grants it only with reproduction on), pinned to the default branch
// head, which is stored as base_sha; the plan comment's last line becomes
// "Approved by `x`, working on it.". feedback: the edit tools on the
// current head of the run's own branch, with the waiting feedback, the
// issue and the plan as inputs. A closed issue, a merged or closed pull
// request and a stopped run are skips.
//
// # Publish
//
// plan: one upserted comment under Marker, the only comment the bot keeps
// on the issue. Its last line says what the reader can do, and is replaced
// by a status line as the run moves. In suggest mode, and on a forge that
// cannot take commits, this comment is all the feature ever writes.
//
// implement: the uploaded files are validated again (not empty, based on
// base_sha, safe paths, regular files, protected_paths, max_changed_files),
// then committed to "<branch_prefix>issue-<n>" (or, when a branch of that
// name exists and is not this run's claim, the first free one of "-2" to
// "-9": the branch of an earlier run's closed pull request usually is
// still there), a pull request is opened
// against the default branch, pr_labels the repository has are added, the
// approver is asked to review, and the plan comment says "Opened #n.". A
// blocked result, an empty or refused change set ends the run instead: no
// branch, no pull request, one sentence in the plan comment, and so do nine
// taken branch names. The preview's Title is the pull request's title and
// its Body the description. The "Tested" line
// follows the runner's report: without the run tool or a run call it says
// "Not run", whatever the result claims.
//
// feedback: one commit on the branch when files changed (a branch that
// moved meanwhile is a skip, and the next Watch starts a job on the new
// head), then one answer per item: a thumbs-up for an inline comment fixed
// as asked, a reply of at most MaxFixReply characters otherwise, nothing
// for ignored. A claimed fix without a commit is answered with why nothing
// was committed.
//
// Every write is safe to repeat or guarded by what the row records (the
// branch is claimed before the first commit and the commit id stored after
// it, answered feedback marked one by one, the publishing job's id kept),
// so a retried publish continues instead of repeating. The bot never merges,
// never forces, and never writes to a branch its run did not create: only
// the claim in the row, never the name, makes a branch the run's own, and
// a restart clears the claim, so a new run never adopts an old branch.
//
// # Ended jobs
//
// JobEnded (features.JobEndObserver) hears of a job that failed or was
// cancelled before it published. It acts only while the run is still where
// the job left it, so a status the feature wrote itself (a Skip, a refused
// change set, /oak stop) is never overwritten. The reason is the job's
// stored error cut to its first sentence and at most maxEndReason runes,
// through features.SafeText.
//
//   - plan, run still planning: the run stops and the plan comment, or a
//     new short one when there is none yet, ends with "No plan: <reason>
//     `/oak fix` to try again.", or "No new plan: <reason> `/oak fix
//     <change>` to try again." under an earlier plan.
//   - implement, run still implementing: the run stops with "No pull
//     request: <reason> `/oak fix <change>` to try again.", the status of a
//     refused change set. /oak approve does not apply to a stopped run;
//     /oak fix plans again with the last plan as the previous one.
//   - feedback: nothing changes. The pull request stays open and watched,
//     and the watch key is kept: clearing it would rerun the failed job
//     after every poll. New feedback, a new head or "/oak fix <change>" on
//     the pull request start a new job, which takes the unanswered feedback
//     with it.
//
// Options (repo_features.options), all optional:
//
//	{"require_approval": true, "approvers": [], "draft": true,
//	 "request_review": true, "pr_labels": [], "branch_prefix": "oakassistant/",
//	 "max_changed_files": 20, "max_feedback_rounds": 5,
//	 "protected_paths": [".github/"], "plan_expiry_days": 14,
//	 "instructions": ""}
package fixissue
