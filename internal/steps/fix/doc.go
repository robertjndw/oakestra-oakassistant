// Package fix implements the step types of fixing an issue: the agent steps
// fix.plan, fix.implement and fix.feedback, and the actions fix.post_plan,
// fix.push_and_reply, fix.hand_over and fix.post_status. Together with
// forge.open_pull and forge.unassign_assistant (package forgeact) they run the
// built-in template fix-issue.yaml, whose after_plan setting stops at the plan
// (suggest), asks for approval or builds right away, in the words of the
// fix_issue feature they replace. There is no fix_runs table any more: what
// the feature kept there is the run's rows (outputs, claims, waits) and the
// plan comment on the forge.
//
// fix.plan, fix.implement and fix.feedback each have a prompt input whose
// default is their phase's built-in task (featurekit.FixPlanPrompt,
// FixImplementPrompt, FixFeedbackPrompt; steps.PromptInput). baseInputs
// hands a changed one on as FixInputs.Prompt and prepared asks for a runner
// that can use it; the editing rules, limits and result section stay.
//
// What reaches a repository is decided in internal/fixplan: the plan comment
// and its status lines, the pull request's title, body and commit messages,
// the tested line, the change set checks and the answers to review feedback.
//
// # Safety
//
// No runner ever gets a write token: fix.implement and fix.feedback ask for
// the edit tools (and the run tool, which package jobs grants only on the
// default head or the assistant's own branch with reproduction on), and only
// the server commits. The engine records the commit each job's runner was
// given (steps.AgentResult.Checkout) and refuses a change set based on another
// one, so a commit always goes on top of what the job worked on.
// forge.open_pull and fix.push_and_reply validate the files again before every
// commit (fixplan.CheckChanges), commit through CommitFiles, which only
// fast-forwards, and write only a branch the run claimed: forge.open_pull
// saves the first free name of <prefix>issue-<n>, -2 to -9 in its claim before
// the first commit. Both save a commit's id before the branch moves to it, so
// a retry knows its own commit from a push by someone else. A branch that
// moved under fix.push_and_reply is outcome moved, answered again on the new
// head, never overwritten. Model text goes through safetext; the title and
// body fix.implement renders are marked rendered in the catalog, everything
// else a template brings is defused.
//
// # Plan comment and statuses
//
// fix.post_plan upserts the one comment under fixplan.Marker and has the
// watcher look for a thumbs-up given after its current text. fix.post_status
// and fix.hand_over only replace its last line, so the plan stays as
// posted. Once the plan step of the run ran (input posted), a comment that
// is gone was deleted by someone and no status posts it again; while the
// run waits for approval the engine ends it quietly (outcome
// comment_deleted). A status that only says where a live run stands
// (approved, opened) never replaces one that ended a run (fixplan.Final).
//
// # Feedback rounds
//
// A round answers the items its request counted (the pull.feedback
// event's list or the "/oak fix <change>" comment) plus the items earlier
// rounds of the run took and left unanswered (steps.Env.Earlier holds the
// requests of the step's earlier rows). fix.push_and_reply answers each
// item at most once in a run: it skips what its earlier rows answered,
// names an answer in its claim before writing it and looks for it on the
// forge after a crash. Its rounds output counts the rounds it published
// (outcome pushed or nothing); fix.hand_over reads it and hands over once
// after max_rounds, after which the templates only wait for the pull
// request to end.
//
// # Waiting runs for an importer
//
// Package legacyimport turns the fix_issue feature's live fix_runs rows
// into waiting runs. A run needs, per state of the feature:
//
//   - awaiting_approval: done rows of plan (outputs plan, summary; outcome
//     planned) and post (outputs comment {id, url, body, author}, url;
//     watch {comment_id: plan_comment_id, since: plan_posted_at} in the
//     run's repository), and an open approval wait whose deadline is
//     plan_posted_at plus plan_expiry_days. A revision count is not needed:
//     loop.index only bounds the repeat.
//   - pr_open: the planning repeat done (until), done rows of approved,
//     code (outcome done; outputs title and body, no changes, which are
//     released), pr (outputs pull with number, head_ref = branch and
//     repository, url, number, branch; claim {branch, commit, made, pull,
//     url, labeled, reviewed} set, so a retry never commits or opens
//     again; watch {pull: pr_number}; a run_targets row for the pull
//     request) and opened, then the feedback repeat with an open review
//     wait. Answered items and published rounds belong to
//     done push rows: one per round with outputs answered (fix_runs
//     answered) and rounds (feedback_rounds), outcome nothing, so the
//     next round skips those items and the hand-over count is kept;
//     run_events rows of use seen for every answered item, so the watcher
//     does not count them again.
//   - handed_over: as pr_open, with a done hand_over row (output handed
//     true) ending the repeat by until, and an open handed wait.
//
// PlanBlock, PostPlanBlock, ImplementBlock, FeedbackBlock, PushBlock,
// HandOverBlock and PostStatusBlock return the seven step types as
// steps.Block values: each catalog entry (inputs, outputs, title, category,
// icon, what a run needs) beside its implementation; internal/blocks lists
// them.
//
// Waiting runs are not automatic for the flood caps. The templates run
// once per event, so a carried-over run takes the key of the trigger that
// started the feature's run (the event scope), and while it waits
// if_running keeps a second run off the issue.
package fix
