// Package fix implements the step types of fixing an issue: the agent steps
// fix.plan, fix.implement and fix.answer_feedback, and the actions fix.post_plan,
// fix.push_and_reply, fix.hand_over and fix.post_status. Together with
// forge.open_pull and forge.unassign_assistant (package forgeact) they run the
// built-in templates plan-fix.yaml (the plan only), fix-with-approval.yaml (built once
// approved) and fix-now.yaml (built right away). What follows the plan is the
// template's steps; fix.plan's prompt is the same for all three, and
// fix.post_plan's next input only words the comment's last line, as
// fix.implement's commands input words the pull request description's last
// line (how to ask for changes and stop, only how to stop, or nothing). A fix keeps
// its state in the run's rows (outputs, claims, waits) and the plan comment on
// the forge.
//
// fix.plan, fix.implement and fix.answer_feedback each have a prompt input whose
// default is their phase's built-in task (kit.FixPlanPrompt,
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
// No runner ever gets a write token: fix.implement and fix.answer_feedback ask for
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
// posted. fix.post_status has four statuses: approved and opened while the
// run goes on; pull_ended, merged or closed as the pull request itself says
// (a gone one counts as closed); and run_ended, the one status of finally,
// which works the line out from run.* without knowing any step's id: a
// stop says who stopped it, a timeout without a pull request that the plan
// expired, a run that ended at fix.plan or fix.post_plan that no (new) plan
// came, any other failure or end short of a pull request (blocked, not
// approved, the build or the pull request failing) that no pull request
// came. A done run, one with a pull request, one that ended quietly (issue
// closed, plan comment deleted, replaced, workflow deleted) and a wait that
// failed or was cancelled add nothing. Once the plan step of the run ran (input posted), a comment that
// is gone was deleted by someone and no status posts it again; while the
// run waits for approval the engine ends it quietly (outcome
// comment_deleted). A status that only says where a live run stands
// (approved, opened) never replaces one that ended a run (fixplan.Final).
// In a dry run nothing was posted, so a status shows its line alone.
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
// PlanBlock, PostPlanBlock, ImplementBlock, FeedbackBlock, PushBlock,
// HandOverBlock and PostStatusBlock return the seven step types as
// steps.Block values: each catalog entry (inputs, outputs, title, category,
// icon, what a run needs) beside its implementation; internal/blocks lists
// them.
package fix
