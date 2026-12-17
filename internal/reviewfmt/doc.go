// Package reviewfmt lays a pull request review out: where each finding goes
// (an inline comment, or a section of the body), how a finding and the body
// are rendered from the admins' templates, which verdict is posted, and
// how the handle's review request is taken off afterwards, for the step
// type review.post (internal/steps/review); legacyimport checks stored
// pr_review layout options with it.
//
// Build turns a validated featurekit.ReviewResult into a Plan: it fetches
// the diff once (only on a forge with inline reviews), caps and places the
// findings (place), renders them through the templates and sets the
// verdict. Placement: a line on the diff gets an inline comment, a range
// inside one hunk a multi-line one, a range across hunks is demoted to its
// last line. A finding without a path goes to the body section "General",
// one with line 0 to "Files", one on a line off the diff (or a file without
// a patch) to "Outside the diff". Inline candidates below the inline
// severity, or beyond the cap (the least severe first), go to a collapsed
// <details> section at the end of the body. The review carries the marker
// as forge.Review.Footer, so it stays last whatever ReviewBody clips. The
// verdict is request_changes only when the caller allows it and the forge
// supports it; otherwise the review comments and says so.
//
// Model text goes through safetext.SafeText, paths are code spans with
// marker openers broken. A suggestion is code that may be applied, so it is
// quoted verbatim (only the bot's own marker is broken), but only when no
// line of it could close a code fence the text before it left open;
// otherwise it is a defused code block, named in the notes. It is a
// suggestion block only on a forge that applies them
// (forge.Capabilities.Suggestions), on an inline comment with a valid range
// and when it was not clipped, because a block replaces exactly the
// commented lines.
//
// Templates (template.go) are plain text with {{name}} placeholders
// (CommentPlaceholders, SummaryPlaceholders), filled in one pass with blocks
// the server already made safe, so a value is never expanded again.
// ValidateTemplate rejects unknown placeholders, an unclosed "{{", the
// bot's marker opener and a block placeholder ({{suggestion}},
// {{findings}}) sharing its line, because verbatim code is only code when
// its fence starts a line; a template without one of them gets it
// appended. A stored template that no longer validates falls back to the
// default with a note.
//
// Plan.Dry and Plan.After are the previews of a dry run and of a real post;
// the latter shows what the forge accepted, naming any comment it folded
// into the body. ClearHandleRequest takes the handle's review request off
// the pull request when it is there and nothing else is written for a pull
// request that does not ask the handle.
package reviewfmt
