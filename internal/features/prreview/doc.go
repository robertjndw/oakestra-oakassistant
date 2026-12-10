// Package prreview is the server side of the pull request review feature
// (pr_review): which events create a review job, what the runner's spec
// carries, and how a review result is posted. The prompt and the result
// schema live in featurekit, which the runner shares.
//
// Triggers: a pull request that is opened, reopened, marked ready for
// review, gets a new head commit or requests the bot as reviewer. Drafts
// are skipped unless the option review_drafts is true, and pull requests
// opened by the bot itself are always skipped. A "/oak review" comment on
// a pull request from a user with write access (forge.CanCommand) also
// triggers, for drafts too; the comment gets an "eyes" reaction so its
// author sees it was picked up. The dedupe key ends in the head SHA, so a
// pull request is reviewed at most once per head commit; a command on a
// head whose review failed runs it again.
//
// Prepare re-reads the pull request: a closed one, or one whose head moved
// on (a newer job covers that head), cancels the job. The runner gets the
// changed file list from the forge, the bot's previous review round from
// the job history, and only the read-only tool set; fork pull requests are
// never given the run tool.
//
// Publish validates the result again, caps it (noting every cut in the
// preview), turns findings into inline comments on changed lines and folds
// the others into the review body (forge.SplitReviewComments, paths as
// code spans), and posts
// one review per head SHA, never an approval. The verdict is
// REQUEST_CHANGES only in apply mode with the option request_changes (on
// by default) and a forge that supports it; suggest always comments. A dry
// run renders the same review into the preview and writes nothing.
//
// The summary and every finding's title and body go through
// features.SafeText. A suggestion is code that may be applied, so it is
// quoted verbatim (only the bot's own marker is broken), but only when no
// line of it could close a code fence the body before it left open;
// otherwise it is shown as a defused code block and named in the notes.
//
// Options (repo_features.options): {"review_drafts": false,
// "request_changes": true}.
package prreview
