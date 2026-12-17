// Package review holds the workflow step types review (agent) and review.post
// (action): the pull request review, split into the model's part and the
// posting. The prompt and the result schema are featurekit's pr_review kit,
// which the runner shares; the layout and the posting rules are in package
// reviewfmt.
//
// review. Prepare re-reads the pull request: a closed one, or one whose
// head moved on from the head the run started with (a newer run covers
// that head), skips the step, except in a dry run, which reviews whatever
// the pull request is now. The runner gets the changed file list from the
// forge, the review of an earlier run on the pull request at another head
// (Env.Previous, the same step of the same workflow), the trimmed
// instructions input and request_changes (which tells the model whether its
// verdict blocks the merge), and only the read-only tool set. The checkout
// is the head: own_head for a pull request of the repository, fork_head for
// a fork's, so the run tool is never granted on fork code. Finalize checks
// the result again (strictly, with the verdict) and returns it as the
// review value with the head commit it was written for (head_sha, which the
// model cannot set), plus the verdict and the findings count the catalog
// declares.
//
// Its first input, prompt, holds the model's task with featurekit's
// ReviewPrompt as default (steps.PromptInput). Prepare hands a changed one
// on as ReviewInputs.Prompt (featurekit.CustomTask) and asks for a runner
// that can use it (Prepared.Needs); left as it is, the spec is unchanged.
//
// review.post. One review per head commit, never an approval. Run lays the
// review out (reviewfmt.Build), and in a dry run returns the preview and
// writes nothing. Otherwise it saves a claim naming the head before it
// posts: the forge recognises its own earlier review by the bot's login and
// the head (PostedReview.AlreadyPosted), which cannot tell a review this
// step wrote before a crash from one an earlier run left, so a step that
// finds its claim and the review on the forge reports the review as its own
// (posted, with a note). Saving the claim fails with steps.ErrStopped once
// the run was cancelled or replaced by a newer head, and then nothing is
// posted. After the review the handle's review request is taken off the
// pull request when it is there; a failure is only a note. request_changes
// is posted only when the input allows it and the forge supports it.
//
// TriggerSettled (steps.TriggerObserver) takes the handle's request off for
// a review request whose head has a finished run already (done, failed or
// cancelled), since that starts no second review. The thumbs-up on a review
// request that started a run and the eyes on a command are the engine's.
//
// CheckInputs (steps.InputChecker) refuses layouts at save time that use
// placeholders the review does not offer, move {{suggestion}} or {{findings}}
// off lines of their own or carry a marker. A layout that gets past that (an
// older stored workflow) falls back to the default at run time with a note.
//
// Block (review) and PostBlock (review.post) return the two step types as
// steps.Block values: each catalog entry (inputs, outputs, title, category,
// icon, what a run needs) beside its implementation; internal/blocks lists
// them.
//
// pr_review has no outcome check, so review.post has none either.
package review
