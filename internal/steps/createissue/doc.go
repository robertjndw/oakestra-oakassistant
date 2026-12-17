// Package createissue is the action step type forge.create_issue: it opens
// an issue in the step's target repository (its repository input, else the
// run's), so it works in runs without an item too.
//
// Text that is not the author's own or a rendered output
// (steps.Env.Provenance) goes through safetext.SafeText, and no text keeps
// an HTML comment of its own; the title is one line of at most MaxTitle,
// the body capped for the forge. Labels the repository does not list are
// dropped and named in the note.
//
// The issue carries a marker derived from the run, the step's place and
// its iteration (steps.CreatedMarker), saved in the claim before the
// issue is opened: a retry after a crash finds that issue instead of
// opening another, and a stopped run opens none. The marker also names
// the run, so the engine never lets an issue the assistant opened in a run
// start that run's workflow again (no loop through issue.opened); commands
// are only read from comments, never from an issue's text. A dry run opens
// nothing and previews the issue.
package createissue
