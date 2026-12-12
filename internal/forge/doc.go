// Package forge is the forge-neutral layer: the types the rest of the
// addon sees (Repo, Issue, PullRequest, Comment, FilePatch, Review, Event,
// ...), the Forge interface every implementation satisfies, and the
// persistence of the two tables it owns, connections and repositories.
//
// Implementations live in subpackages (github now; GitLab and
// Gitea/Forgejo later) and plug in as a Driver handed to NewFactory by
// cmd, so this package never imports them. Callers branch on
// Capabilities, never on Kind. Errors from any implementation wrap the
// sentinels here (ErrNotFound, ErrUnauthorized, ErrForbidden,
// ErrNotInstalled, ErrInvalid, ErrSuspended, ErrUnavailable for server
// errors) or are a *RateLimitError, so a caller never parses forge-specific
// errors. PlainError turns any such error into one sentence with a
// direction for fixing it, ConnectionProblem says whether the fault is the
// connection's, and Transient whether the same call may work later;
// neither sentence carries a URL, a body or a key, so it is safe to store
// and show. SkippedEvent is how a poller Sink accepts an event it chose
// not to act on, with a reason for the repository's warning. Titles and
// bodies an implementation hands out are clipped (ClipText,
// MaxTextBytes), and Page.Skipped counts list items it could not read.
// AppRegistration and RegisteredApp are the two halves of registering an
// App from the setup page: a form the admin's browser posts to the forge,
// and what the forge hands out for the code it answers with.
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
// own comment by a hidden marker (MarkerText) and edits it.
// ChangedLines, SplitReviewComments, RangeInHunk and ReviewBody are shared
// by implementations and features so inline comments are checked and
// folded the same way everywhere. ChangedLines records each new-side line
// with its hunk, because a forge takes a multi-line comment (StartLine
// before Line) only inside one hunk; a comment on a line off the diff, or
// a range across hunks, is folded whole into the body rather than moved
// to its last line, since a suggestion in it replaces exactly the range.
// ReviewBody appends the folded notes, clips to MaxReviewBodyRunes and
// then adds the review's Footer, so the bot's marker is always last.
// PostedReview reports the body and the comment lists as really posted.
//
// Issue features read through narrow methods: ListSubjectComments (one
// issue's comments), ListRecentIssues (open issues, newest first, for
// duplicate hints), ListOpenIssues (every open issue up to the page cap,
// for a backfill) and DefaultBranch (name and head SHA, to pin a
// checkout). ParseCodeowners reads a CODEOWNERS file the way GitHub
// matches it (last matching line wins, teams and emails skipped) for the
// user owners of a path.
//
// ParseCommand and CanCommand are the comment command hook: a command
// counts only at the start of a line outside code fences, and only from a
// user with write access who is not the bot itself. ParseCommandFor also
// takes "@handle" in place of the trigger.
//
// A connection's handle (Connection.Handle, Forge.Handle) is the login of
// an ordinary account that stands in for the bot where a forge only takes
// accounts: GitHub lets nobody request a review from an App or mention it.
// It is only compared with logins the forge reports and named in
// RemoveReviewRequest; nothing ever acts as it and no credential for it is
// stored.
//
// Store seals connections.private_key with store.SecretBox and the
// associated data "connections.private_key:<id>", so a sealed key copied
// into another row does not open. The key only leaves Store into a
// Driver. Factory caches one Forge per connection (token caches and rate
// limit state live there) and rebuilds it when the connection's updated_at
// changes; installation ids the Forge rediscovers are saved without
// bumping updated_at, and so is the App's slug (Settings.SaveAppSlug, kept
// in connections.app_slug), from which the Driver builds InstallURL. Factory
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
// connections.last_verification with a fingerprint of its address, App id
// and key; LastVerification returns them and whether they still match, so
// the checklist can show them to readers who may not trigger checks.
package forge
