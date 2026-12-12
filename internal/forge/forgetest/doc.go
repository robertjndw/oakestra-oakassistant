// Package forgetest holds test doubles for the forge layer.
//
// Fake is an in-memory forge.Forge for the poller, the admin API and the
// later job and publisher phases. Tests add repositories, issues, pull
// requests and comments, push new head SHAs, edit comments, and then
// inspect what was posted: reviews (Reviews), comments (Comments), labels
// and assignees (GetIssue, GetPull) and reactions (Reactions). Every
// change advances the Fake's own clock by one second (starting at Epoch),
// so updated_at values are distinct and ordered without sleeping.
//
// Polling behaves like a forge with ETags: a page's ETag is a hash of
// what it would return, and a query that repeats it gets NotModified
// (counted by NotModified). MaxItems caps pages and sets Truncated.
// FailNext injects an error into the next call of one method,
// RateLimitUntil makes every call fail with *forge.RateLimitError until
// the Fake's clock passes a time, and FailCheck makes a self-check of
// VerifyConnection or VerifyRepository fail.
//
// PostReview, UpsertComment and the label calls follow the same rules as
// the real implementations (one review per head SHA, comments off the
// diff or ranges across hunks folded into the body before the footer,
// markers found and edited in place), using the shared helpers in package
// forge. AddLabels and RemoveLabel record a label event by the Fake's own
// login on issues when the label really changes, AddLabelAs and
// RemoveLabelAs do the same for anyone else, and ListLabelEvents lists
// them newest first. SearchIssues matches any of its words in titles and
// bodies of open and closed issues, case-insensitively, and ranks by the
// number of distinct words matched, newest first among equals.
// IssueLabelEvents lists one issue's events oldest first, ErrNotFound for
// a pull request or unknown number; SetCommentReactions sets a comment's
// thumbs, and UpdateIssue can set an issue's StateReason.
//
// Driver(f) wraps a Fake as a forge.Driver of Kind "fake" so code that
// goes through forge.Factory can run against it; the Fake's own Kind is
// the same. Its Platform is a token-based one (no config fields, a
// one-line secret under the key "token", no handle) and it implements none
// of Registrar, Installer and Guide, which makes it the smallest example
// of an adapter and lets tests prove the core needs no GitHub field. The
// Fake reports GitHub-like Capabilities, Suggestions included.
//
// Contract is the suite every adapter must pass. It takes a function that
// builds an Env, the small interface an adapter's test double implements
// to hand out the forge.Forge under test and its repository and to seed
// issues, pull requests (with a head and a diff), comments and pushes.
// Clock (advance time), Failer (make the next call fail as unauthorized,
// forbidden, a server error or rate limited) and ReviewLog (reviews the
// double received, to prove none approves) are optional abilities the
// subtests look for by type assertion and skip without. The Fake is run
// through it in this package (TestFakeContract), the github adapter
// against GitHub in its own (TestContract); both Env implementations are
// worked examples. FailNext of GitHub answers the next request with a
// status for Failer.
//
// GitHub is a fake of the GitHub REST API subset the github package uses,
// for that package's tests (NewGitHub, on a test clock that SetNow moves)
// and for the long-running fake of cmd/oas-fakeforge (NewLiveGitHub, on
// the real clock, with bounded request logs, mounted below BasePath).
// It serves the issue search (GET /search/issues with a repo: qualifier,
// is:issue or is:pr and OR'd words, ranked like the Fake's SearchIssues)
// and the repository's issue events, which hold the label changes made
// through its API (by "<slug>[bot]") and through AddLabelAs and
// RemoveLabelAs, newest first, pull requests included as GitHub lists
// them. GET /repos/{o}/{r}/issues/{n}/events serves one issue's changes
// oldest first without an issue object, as GitHub does. Issues serve
// state_reason (GHIssue.StateReason, or CloseIssue) and comments serve
// their reactions counts (GHComment.Up and Down, or SetCommentReactions).
// TokenCan lets a git server in front of it check installation tokens the
// way GitHub does for git over HTTP. ManifestCode issues a code of the App
// manifest flow, and POST /app-manifests/{code}/conversions answers it
// once, without credentials, with the fake's App and key.
// Like GitHub, it answers 422 to a review whose comment is not on a
// new-side line of the patches given to SetFiles or whose range crosses a
// hunk (a pull request without SetFiles is not checked); RejectInline and
// RejectRanges force that answer for any inline or multi-line comment.
package forgetest
