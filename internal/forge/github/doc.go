// Package github is the GitHub adapter: forge.Forge for GitHub.com and
// GitHub Enterprise Server through a GitHub App with its webhook switched
// off. Driver (kind Kind, "github") plugs it into forge.NewFactory and is
// the only thing the core sees of it. Its Platform describes a connection
// as a GitHub App: base URL https://api.github.com by default, one config
// field app_id, the PEM private key as the multiline secret (key
// private_key), and a handle. Driver also implements forge.Registrar with
// GitHub's App manifest flow (AppManifest builds the form,
// ConvertManifest exchanges the code for the App's id, slug and key,
// AppRegistrationURL builds the pre-filled page for creating the App by
// hand), forge.Installer (InstallURL, and Accounts from the cached
// installations) and forge.Guide (the setup steps "Create the GitHub App"
// and "Install the App on your repositories" and where in GitHub's
// settings an error is fixed).
//
// The driver state (connections.driver_state) is {"slug": ...,
// "installations": {login: id}}, either member left out while unknown. The
// two are written from different calls, so each write goes through
// forge.Settings.UpdateState as a read-modify-write that only changes its
// own member. A changed base URL or App id resets the state in the store.
// CompleteRegistration hands the slug over as the new connection's state,
// so the install link works before the first call to GitHub.
//
// # Registering the App
//
// The manifest is posted by the admin's browser as the form field
// "manifest" to <web base>/settings/apps/new?state=... (or
// /organizations/<org>/settings/apps/new): name (AppName: the one given,
// else "<org>-oakassistant" cut to GitHub's 34 characters, since App names
// are unique across GitHub), homepage, description,
// redirect_url, public, default_permissions (the four VerifyConnection
// checks), no events, and hook_attributes with active false. GitHub shows
// one page and redirects the browser to redirect_url with ?code=&state=.
// POST <api>/app-manifests/<code>/conversions, sent without credentials,
// answers once within an hour with id, slug, name and pem. A 404 or 422
// there is forge.ErrNotFound (the code is spent); the code is checked to
// be a plain token before it goes into the path, and neither it nor the
// answer's body ends up in an error.
//
// # Authentication
//
// The App signs an RS256 JWT (iat backdated 60s, exp 9m, iss the App id)
// with its private key, by hand with crypto/rsa, and reuses it for 8
// minutes. PKCS#1 and PKCS#8 PEM keys are accepted. Every repository call
// uses an installation token minted with
// POST /app/installations/{id}/access_tokens and narrowed to one
// repository ({"repositories": [name]}) and to the permissions of that
// kind of call:
//
//	ListChangedIssues, GetIssue, ListLabels,
//	ListAssignableUsers, ListIssueTypes,
//	ListRecentIssues, ListOpenIssues,
//	SearchIssues,
//	ListLabelEvents, IssueLabelEvents   issues:read
//	ListChangedPulls, ListOpenPulls,
//	GetPull, GetPullDiff                pull_requests:read
//	ListComments                        issues:read + pull_requests:read
//	UserPermission                      metadata:read
//	Codeowners, CloneCredentials(ro)    contents:read
//	CloneCredentials(rw)                contents:write
//	PostReview                          pull_requests:read (list), pull_requests:write (post)
//	UpsertComment, AddLabels,
//	RemoveLabel, SetAssignees,
//	AddReaction                         issues:write, or pull_requests:write on a pull request
//	SetIssueType                        issues:write
//	Discover                            metadata:read, not narrowed to a repository
//
// Tokens are cached per installation, repository and permission set and
// retired five minutes before expires_at. Installation ids come from the
// driver state (account login, case-insensitive); an unknown owner
// triggers GET /app/installations at most once a minute, and the result
// is saved through forge.Settings.UpdateState. An owner without an
// installation yields forge.ErrNotInstalled.
//
// Self is GET /app with the JWT: the App acts as "<slug>[bot]". Whenever
// /app is fetched (Self, VerifyConnection, and Discover while the slug is
// unknown) a slug that differs from the stored one is saved through
// forge.Settings.UpdateState. The Driver's InstallURL is
// <web base>/apps/<slug>/installations/new, with the web base derived from
// the API base like the registration link and clone URLs. Validate errors
// start with the field they are about (private_key, app_id, base_url), as
// the admin API's own validation messages do. A 403 that says the App or
// installation is suspended unwraps to forge.ErrSuspended (also an
// ErrForbidden).
//
// Capabilities report Suggestions (GitHub applies "```suggestion" blocks
// on inline comments) and MaxCommentRunes 60000, under GitHub's 65536
// characters. CloneCredentials names x-access-token as git's user name.
//
// # Requests and rate limits
//
// One round trip at a time per Client (GitHub asks integrations not to
// send concurrent requests), with Accept application/vnd.github+json,
// X-GitHub-Api-Version 2022-11-28 and User-Agent oakassistant. The client
// never sleeps. X-RateLimit-Remaining 0 blocks the installation (or the
// App JWT) until X-RateLimit-Reset; a 403 or 429 with Retry-After is a
// secondary limit; a 403 or 429 mentioning a secondary rate limit without
// Retry-After waits a minute. While blocked, calls fail fast with
// *forge.RateLimitError without a request. Searches have a budget of their
// own at GitHub (30 a minute), so their limits are kept per installation
// apart from the other calls and block only searches. 401, 403, 404 and
// 422 unwrap to forge.ErrUnauthorized, ErrForbidden, ErrNotFound and
// ErrInvalid; echoed messages are cut to 200 bytes, and no error carries
// a token, JWT or key.
//
// # Polling
//
//	issues    GET /repos/{o}/{r}/issues?state=all&sort=updated&direction=asc&since=...
//	          (pull requests, marked by a pull_request object, are dropped)
//	comments  GET /repos/{o}/{r}/issues/comments?sort=updated&direction=asc&since=...
//	          (the subject number comes from issue_url, "/pull/" in html_url marks a pull request)
//	pulls     GET /repos/{o}/{r}/pulls?state=all&sort=updated&direction=desc,
//	          read until the first one older than since, returned oldest first
//
// The first page carries If-None-Match; a 304 is Page.NotModified. Pages
// are 100 items and Link rel="next" is followed only to the API's own
// origin, up to 10 pages for polling and lists (30 for pull request
// files). A polling call that hits the cap sets Page.Truncated; ListLabels,
// ListAssignableUsers and the review and comment lookups fail instead of
// returning a list that looks complete.
//
// An answer over the response cap (16 MiB) is an error, never a cut body.
// A list page over it is fetched again from the same position with
// smaller per_page values (powers of two, down to one); an item too large
// on its own is skipped, logged and counted in Page.Skipped, so one huge
// comment never wedges a poll. Titles are clipped to 1 KiB and issue,
// pull request and comment bodies to forge.MaxTextBytes as they are
// mapped, before they reach stored events, specs or prompts.
//
// # Writes
//
// PostReview lists the pull request's reviews and does nothing when the
// bot already reviewed the head SHA. It does not list the files: the
// caller checked the lines against the same listing, so every comment
// with a line goes out inline (line plus side RIGHT, and start_line plus
// start_side RIGHT for a range) and only line 0 comments are folded into
// the body. GitHub refuses a whole review over one comment it does not
// accept, so on 422 or 400 it retries in steps: once more with the ranges
// folded and the single-line comments kept (skipped when there are no
// ranges), then with everything folded. The returned PostedReview holds
// the body and comment lists of the attempt that was accepted. Events
// are COMMENT or REQUEST_CHANGES; APPROVE is never sent. UpsertComment
// edits the bot's own comment carrying the marker (PATCH
// /issues/comments/{id}) or posts a new one. RemoveLabel treats 404 as
// done. SetAssignees replaces the list with PATCH /issues/{n}.
//
// # Hints for triage
//
// Each is a single request, a hint list rather than a complete listing.
// ListRecentIssues reads GET /repos/{o}/{r}/issues?state=open&sort=created
// and drops pull requests. SearchIssues sends GET /search/issues with
// q=repo:{o}/{r} is:issue w1 OR w2 ..., best match first: the words are
// cut into plain terms of letters, digits, '-', '_' and '.' (a word with a
// colon or a quote is dropped, a leading '-' is trimmed, OR, AND and NOT
// are dropped, so no word becomes a qualifier or an operator), at most six
// of them since GitHub allows five operators, and no words means no
// request. ListLabelEvents reads GET /repos/{o}/{r}/issues/events (up to
// 100), keeps labeled and unlabeled events on issues, not pull requests,
// and returns them newest first; the bot's own changes carry its login
// "<slug>[bot]", which Self also returns. IssueLabelEvents reads the issue
// first (a pull request is ErrNotFound, and the issue gives the title, as
// the per-issue events carry none), then GET /repos/{o}/{r}/issues/{n}/events
// (up to 100) and keeps labeled and unlabeled events, oldest first.
//
// Issues map state_reason when it is completed, not_planned or duplicate
// (reopened and null are ""), and comments map the "+1" and "-1" counts of
// their reactions object into Comment.Reactions.
//
// Issue types are an organization's. ListIssueTypes reads the enabled ones
// through GraphQL (repository.issueTypes, POST <api>/graphql, or
// <host>/api/graphql beside GitHub Enterprise Server's /api/v3) with the
// repository's issues:read token, since the REST listing needs an
// organization permission; a GraphQL error, such as a server that predates
// issue types, is an empty list. SetIssueType sends the type's name with
// PATCH /issues/{n} and checks the answer, because GitHub drops a type
// change it does not allow without an error; that is ErrForbidden.
//
// # Self-checks
//
// VerifyConnection checks GET /app with the JWT (credentials), the App's
// granted permissions against issues:write, pull_requests:write,
// contents:read and metadata:read (naming each missing one), and that at
// least one installation exists. VerifyRepository checks that a token
// narrowed to the repository can be minted (GitHub answers 422 for a
// repository the installation was not given) and that GET /repos/{o}/{r}
// works with it. Messages say where in GitHub to fix things and never
// repeat GitHub's error text.
//
// # Facts taken from memory, not from reference code
//
// These GitHub behaviours were not covered by the code this package was
// adapted from and should be checked against a real GitHub when in doubt:
// the "repositories" (names) and "permissions" fields of the token
// request and the 422 for an inaccessible repository; issue comments,
// labels, assignees and reactions on pull requests being allowed with
// pull_requests:write alone; collaborators/{user}/permission needing only
// metadata:read and its role_name field; GET /installation/repositories
// and its {"repositories": [...]} envelope; the issues comment listing's
// since, sort and direction parameters; the raw media type for contents;
// the CODEOWNERS search order; Repository.issueTypes answering to an
// installation token with issues:read; the issue search answering to a
// repository-narrowed installation token with issues:read (including
// closed issues of private repositories), its default best-match order
// and its 30-a-minute budget reported in the usual X-RateLimit headers;
// the repository's issue events listing newest first and carrying the
// issue (with pull_request for pull requests) on each event;
// PATCH /issues/{n} taking the issue
// type's name in "type" with issues:write, and the issue's "type" object
// carrying it in "name"; that an App's bot cannot be requested as a
// reviewer (so Capabilities.ReviewRequests is only true with a handle);
// DELETE .../pulls/{n}/requested_reviewers with {"reviewers": [login]}
// under pull_requests:write answering 200 also for a login that was not
// requested; and the App
// registration URL parameters (name, description, url, public,
// webhook_active and <permission>=<level>); and of the manifest flow, that
// hook_attributes with active false and a URL is accepted with no events,
// that the state query parameter of the form's action is echoed on the
// redirect, that the page lets the person change the name and that names
// are limited to 34 characters, and the 201 answer's id, slug, name and pem fields. The JWT claims, Link
// pagination, review posting and the 422 fallback follow the reference
// implementations.
package github
