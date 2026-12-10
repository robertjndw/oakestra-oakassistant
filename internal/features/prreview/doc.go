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
// Prepare also passes the trimmed instructions option to the prompt
// (featurekit.ReviewInputs.Instructions), as trusted text like the agent
// notes.
//
// Publish validates the result again, caps it (noting every cut in the
// preview) and places each finding before rendering it (place), with one
// diff fetch: a line on the diff gets an inline comment, a range inside
// one hunk a multi-line one; a range across hunks is demoted to its last
// line. A finding without a path goes to the body section "General", one
// with line 0 to "Files", one on a line off the diff (or a file without a
// patch) to "Outside the diff". Inline candidates below the option
// inline_min_severity, or beyond max_inline_comments (the least severe
// first), go to a collapsed <details> section at the end of the body.
// Inline comments are ordered by severity, then path and line. The review
// carries the marker as forge.Review.Footer, so it stays last whatever
// ReviewBody clips. A dry run previews the planned review; a real one
// stores what forge.PostedReview reports as posted, naming any comment the
// forge folded. One review per head SHA, never an approval. The verdict is
// REQUEST_CHANGES only in apply mode with the option request_changes (on
// by default) and a forge that supports it; suggest always comments.
//
// The summary and every finding's title and body go through
// features.SafeText and paths are code spans with marker openers broken.
// A suggestion is code that may be applied, so it is quoted verbatim
// (only the bot's own marker is broken), but only when no line of it
// could close a code fence the text before it left open; otherwise it is
// a defused code block, named in the notes. It is a suggestion block only
// on an inline comment with a valid range and when it was not clipped,
// because a block replaces exactly the commented lines; otherwise it is a
// plain code block naming the lines. Model text inside the collapsed
// section is Markdown like anywhere else: a stray "</details>" only ends
// the collapse early.
//
// Layout (template.go): the options comment_template and summary_template
// are plain text with {{name}} placeholders (CommentPlaceholders,
// SummaryPlaceholders), filled in one pass with blocks the server already
// made safe, so a value is never expanded again. Validation rejects
// unknown placeholders, an unclosed "{{", the bot's marker opener and a
// block placeholder ({{suggestion}}, {{findings}}) sharing its line,
// because verbatim code is only code when its fence starts a line; a
// template without one of them gets it appended. A stored template that
// no longer validates falls back to the default with a note.
//
// Options (repo_features.options): {"review_drafts": false,
// "request_changes": true, "inline_min_severity": "minor",
// "max_inline_comments": 15, "instructions": "", "comment_template": "",
// "summary_template": ""}; an absent key means its default.
package prreview
