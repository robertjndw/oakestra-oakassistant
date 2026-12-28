// Package forge is the forge-neutral layer: the types the rest of the
// addon sees (Repo, Issue, PullRequest, Comment, FilePatch, Review, Event,
// ...), the Forge interface every implementation satisfies, and the
// persistence of the two tables it owns, connections and repositories.
//
// Implementations (adapters) live in subpackages (github now; GitLab and
// Gitea/Forgejo later) and plug in as a Driver handed to NewFactory by
// cmd, so this package never imports them. Callers branch on
// Capabilities, never on Kind, and nothing here knows any one platform:
// what a connection is, which fields it has, how it is registered and how
// the setup checklist talks about it all come from the Driver. Errors from any implementation wrap the
// sentinels here (ErrNotFound, ErrUnauthorized, ErrForbidden,
// ErrNotInstalled, ErrInvalid, ErrSuspended, ErrUnavailable for server
// errors, ErrConflict for a branch that moved under CommitFiles) or are a
// *RateLimitError, so a caller never parses forge-specific errors.
// PlainError turns any such error into one sentence with a
// direction for fixing it, ConnectionProblem says whether the fault is the
// connection's, and Transient whether the same call may work later;
// neither sentence carries a URL, a body or a key, so it is safe to store
// and show. SkippedEvent is how a poller Sink accepts an event it chose
// not to act on, with a reason for the repository's warning. Titles and
// bodies an implementation hands out are clipped (ClipText,
// MaxTextBytes), and Page.Skipped counts list items it could not read.
//
// # The adapter contract
//
// A Driver describes its platform (Platform: kind, name, what a connection
// is there, the default API base, the admin-entered Fields kept in
// Connection.Config, the one sealed Secret, and whether a handle makes
// sense), validates a connection without calling out (errors start with
// the field's key), and builds a Forge. Three optional interfaces are
// found by type assertion through the Factory: Registrar (register the
// addon from the setup page: a RegistrationForm the admin's browser posts,
// and Registered, what the platform hands out for the code it answers
// with), Installer (InstallURL and Accounts for platforms where a
// connection is installed on accounts separately) and Guide (SetupText for
// the two connection steps of the checklist and Hint, where on the
// platform an error is fixed). The admin API has neutral text for a Driver
// without a Guide.
//
// Polling contract (ListChangedIssues, ListChangedPulls, ListComments):
// items updated at or after PollQuery.Since, oldest first, cursors
// inclusive (callers dedupe the boundary). PollQuery.ETag is sent as a
// conditional request; Page.NotModified means nothing changed. Page caps
// are surfaced as Page.Truncated, never silent. Comment ids grow with
// creation time within a repository on every supported forge.
//
// Writes are idempotent where it matters: PostReview skips a head SHA the
// bot already reviewed and never approves; UpsertComment finds the bot's
// own comment by a hidden marker (MarkerText) and edits it; CreateIssue
// puts the marker into the issue's body and, before creating, looks for the
// bot's own issue carrying it in a bounded, newest-first listing (never the
// lagging search), so a retry after a crash returns the first issue.
// NewIssue.Validate keeps callers' text from carrying a marker of its own.
// NewIssue.KeyMarker is a second hidden line that callers search open issues
// for themselves; adapters only write it (NewIssue.MarkedBody).
// ChangedLines, RangeInHunk and ReviewBody are shared
// by implementations and step types so inline comments are checked and
// folded the same way everywhere. ChangedLines records each new-side line
// with its hunk, because a forge takes a multi-line comment (StartLine
// before Line) only inside one hunk; a comment on a line off the diff, or
// a range across hunks, is folded whole into the body rather than moved
// to its last line, since a suggestion in it replaces exactly the range.
// ReviewBody appends the folded notes, clips to MaxReviewBodyRunes and
// then adds the review's Footer, so the bot's marker is always last.
// PostedReview reports the body and the comment lists as really posted.
//
// Fixing issues adds writes of code. CommitFiles makes one commit from
// whole files (FileChange; NewCommit.Validate refuses unsafe paths with
// ValidFilePath, bad branch names with ValidBranchName, odd modes and
// empty commits) and points a branch at it: it creates a missing branch,
// only fast-forwards an existing one whose head is the given parent
// (otherwise ErrConflict), never forces and never writes the default
// branch (ErrInvalid). It is the only call that needs write access to
// code, so a connection without it fails there alone, with ErrForbidden.
// OpenPull returns the open pull request of the same two branches instead
// of opening a second, RequestReviewers skips logins the forge refuses,
// GetBranch reads one branch. ListCommentReactions says who reacted how,
// so a reaction can count as someone's approval. ListPullFeedback lists
// submitted reviews with a body and inline review comments with their
// threads (Feedback, FeedbackReview and FeedbackInline), the bot's own
// included; ReplyFeedback answers in the thread or in the conversation,
// and ReactionTarget.Inline puts a reaction on an inline comment.
// Capabilities.Commits, ReactionUsers and ReviewReplies say which of
// these a forge supports. EventIssueAssigned is the bot (Self or the
// handle) newly among an issue's assignees.
//
// Issue step types read through narrow methods: ListSubjectComments (one
// issue's comments), ListRecentIssues (open issues, newest first, for
// duplicate hints), ListOpenIssues (every open issue up to the page cap,
// for a backfill) and DefaultBranch (name and head SHA, to pin a
// checkout). ParseCodeowners reads a CODEOWNERS file the way GitHub
// matches it (last matching line wins, teams and emails skipped) for the
// user owners of a path; PathPattern is one such pattern on its own.
//
// Issues and pull requests carry their assignees and when they were closed
// or merged (ClosedAt, MergedAt); a platform that lacks one leaves it empty.
//
// ParseCommand and CanCommand are the comment command hook: a command
// counts only at the start of a line outside code fences, and only from a
// user with write access who is not the bot itself. ParseCommandFor also
// takes "@handle" in place of the trigger.
//
// A connection's handle (Connection.Handle, Forge.Handle) is the login of
// an ordinary account that stands in for the bot where a forge only takes
// accounts (on GitHub nobody can request a review from an App or mention
// it); Platform.Handle says whether the admin API offers it.
// It is only compared with logins the forge reports and named in
// RemoveReviewRequest; nothing ever acts as it and no credential for it is
// stored.
//
// Store seals the connection's secret in connections.secret with
// store.SecretBox and the associated data "connections.secret:<id>", so a
// sealed secret copied into another row does not open; renaming the column
// would stop stored secrets from opening, since the name is part of the
// associated data. The secret only leaves Store
// into a Driver. Connection.Config (connections.config) holds the values
// of the platform's Fields; Connection.State (connections.driver_state) is
// a JSON object only the driver reads, for what it learns from the
// platform. A change of base_url or config resets the state, since it
// belongs to the old account. Factory caches one Forge per connection
// (token caches and rate limit state live there) and rebuilds it when the
// connection's updated_at changes; the Forge writes its state through
// Settings.UpdateState, a read-modify-write in one transaction that leaves
// updated_at alone, so two writers of one connection never lose each
// other's change and the write does not discard the Forge. Factory
// also keeps the last connection-level failure per connection in memory for
// the admin API, since the table has no column for it: ForConnection
// records a Forge that cannot be built and Observe records the outcome of
// any background use (poll, clone, publish), clearing it on success. The
// recorded text is a sentence, never the raw error.
//
// VerifyConnection and VerifyRepository return Checks with the stable ids
// Check* for the UI's setup checklist; their messages are written for
// people new to the forge and never carry raw API errors or secrets.
// Store.RecordVerification keeps a connection's last checks in
// connections.last_verification with a fingerprint of its address, config
// and sealed secret; LastVerification returns them and whether they still match, so
// the checklist can show them to readers who may not trigger checks.
//
// Capabilities.Suggestions says whether an inline comment may carry an
// applicable suggestion block; MaxCommentRunes is the forge's comment size
// limit (0 for the step types' default).
//
// # Adding a platform
//
//  1. Write a package internal/forge/<platform> that exports a Kind
//     constant and a Driver: Platform describes the connection form
//     (DefaultBaseURL, Fields, Secret with Multiline for a PEM file or not
//     for a token, Handle), Validate checks a connection offline, New
//     builds the Forge. Keep what the adapter learns (account ids, a slug)
//     in Connection.State through Settings.UpdateState.
//  2. Implement Forge with the polling, idempotency and error contracts
//     above: wrap the sentinels, return *RateLimitError, clip text, never
//     approve, set Capabilities honestly (RequestChanges false where
//     reviews cannot block, Suggestions with the platform's own syntax only when the
//     step types' "```suggestion" fence is what it applies). CloneCredentials
//     names the user git sends beside the token; the runner has no default.
//  3. Run forgetest.Contract: give the adapter's test double an Env (see
//     forgetest.Env; github/contract_test.go and forgetest/contract_test.go
//     are examples) and call forgetest.Contract(t, newEnv) from a test of
//     the adapter package. It checks polling (inclusive cursor, oldest
//     first, ETags when ConditionalRequests, issues never pull requests),
//     reads, once-per-head reviews that never approve, marker upserts,
//     labels and assignees, error mapping (not found, and with a Failer
//     unauthorized, forbidden, server error, rate limit), text clipping,
//     redacted clone credentials, and the calls behind fixing issues
//     where Capabilities report them: branches, commits (creation,
//     fast-forward, deletion, conflict, refusals), idempotent OpenPull,
//     reviewers, reactions with authors, review feedback and replies. It leaves platform rules (token
//     narrowing, forks, label events, issue types, search) to the
//     adapter's own tests. A failing subtest means the adapter or its
//     double breaks the contract; do not edit the suite to fit.
//  4. Add Registrar, Installer or Guide only if the platform has a
//     registration flow, separate installation or prose worth showing.
//  5. Register the Driver in cmd/oas-server: forge.NewFactory(forges, nil,
//     logger, github.Driver, <platform>.Driver). Only cmd and tests import
//     adapter packages.
//  6. A token-based platform needs no frontend code: the connection form
//     is built from GET /admin/v1/platforms. Only a custom onboarding flow
//     (like GitHub's manifest return page) needs a frontend module.
//
// forgetest.Driver is the smallest token-style adapter and a worked
// example. Known differences a GitLab adapter will meet: merge request
// discussions instead of one review object (RequestChanges false), the
// "suggestion:-0+0" syntax (Suggestions false until step types render it),
// nested group owners (ParseRepo already splits on the last slash) and no
// per-repository token narrowing.
package forge
