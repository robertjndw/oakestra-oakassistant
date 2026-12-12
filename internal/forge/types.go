package forge

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Kind names a forge adapter (Platform.Kind). It is stored in
// connections.kind; each adapter package exports its own constant.
type Kind string

// Repo names a repository on a forge. Owner may contain slashes on forges
// with nested groups (GitLab), so FullName splits on the last slash only.
type Repo struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

// FullName is "owner/name".
func (r Repo) FullName() string { return r.Owner + "/" + r.Name }

func (r Repo) String() string { return r.FullName() }

var (
	ownerRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*$`)
	nameRe  = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
)

// ParseRepo parses "owner/name". The name is the part after the last slash.
func ParseRepo(fullName string) (Repo, error) {
	s := strings.Trim(strings.TrimSpace(fullName), "/")
	i := strings.LastIndex(s, "/")
	if i <= 0 {
		return Repo{}, fmt.Errorf("repository %q must look like owner/name", fullName)
	}
	r := Repo{Owner: s[:i], Name: s[i+1:]}
	if err := r.Validate(); err != nil {
		return Repo{}, err
	}
	return r, nil
}

// Validate rejects names that could not be a repository on any supported
// forge. ".." is rejected because the names end up in URL paths.
func (r Repo) Validate() error {
	if !ownerRe.MatchString(r.Owner) || !nameRe.MatchString(r.Name) ||
		strings.Contains(r.FullName(), "..") || len(r.FullName()) > 200 {
		return fmt.Errorf("repository %q must look like owner/name", r.FullName())
	}
	return nil
}

// User is an account on the forge. Bot is true for app and bot accounts
// where the forge says so.
type User struct {
	Login string `json:"login"`
	Bot   bool   `json:"bot,omitempty"`
}

// Label is a repository label.
type Label struct {
	Name        string `json:"name"`
	Color       string `json:"color,omitempty"`
	Description string `json:"description,omitempty"`
}

// State is the open or closed state of an issue or pull request. Merged
// pull requests are closed.
type State string

// States.
const (
	StateOpen   State = "open"
	StateClosed State = "closed"
)

// Issue is an issue that is not a pull request.
type Issue struct {
	Number    int      `json:"number"`
	Title     string   `json:"title"`
	Body      string   `json:"body"`
	State     State    `json:"state"`
	Author    User     `json:"author"`
	Labels    []string `json:"labels"`
	Assignees []string `json:"assignees"`
	// Type is the name of the issue's type (see IssueType), "" for none.
	Type string `json:"type,omitempty"`
	// StateReason says why a closed issue was closed: one of the
	// StateReason constants, "" when open or when the forge does not say.
	StateReason string    `json:"state_reason,omitempty"`
	URL         string    `json:"url"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// LabelEvent is one label added to or removed from an issue.
type LabelEvent struct {
	Issue int `json:"issue"`
	// Title is the issue's title when the event was read.
	Title string `json:"title"`
	Label string `json:"label"`
	// Added is true for a label that was added, false for one removed.
	Added bool `json:"added"`
	// Actor is the login that made the change; it is the bot's own login
	// (Self) for changes the addon made.
	Actor string    `json:"actor"`
	At    time.Time `json:"at"`
}

// IssueType is a kind an issue can be given in a field of its own, apart
// from its labels (GitHub's issue types, which an organization defines).
type IssueType struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// PullRequest is a pull or merge request.
type PullRequest struct {
	Number int      `json:"number"`
	Title  string   `json:"title"`
	Body   string   `json:"body"`
	State  State    `json:"state"`
	Merged bool     `json:"merged,omitempty"`
	Draft  bool     `json:"draft,omitempty"`
	Author User     `json:"author"`
	Labels []string `json:"labels"`
	// HeadSHA is the commit to review; BaseSHA the base branch commit the
	// forge diffed against.
	HeadSHA string `json:"head_sha"`
	BaseSHA string `json:"base_sha"`
	HeadRef string `json:"head_ref"`
	BaseRef string `json:"base_ref"`
	// IsFork is true when the head lives in another repository (or one
	// that was deleted). Such heads carry untrusted code.
	IsFork bool `json:"is_fork,omitempty"`
	// RequestedReviewers are the users (not teams) asked to review.
	RequestedReviewers []string  `json:"requested_reviewers,omitempty"`
	URL                string    `json:"url"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// Branch is a branch and the commit at its head.
type Branch struct {
	Name string `json:"name"`
	SHA  string `json:"sha"`
}

// Subject is the issue or pull request an operation targets. Forges with
// separate APIs for both (GitLab notes on issues and merge requests) need
// to know which one a number means.
type Subject struct {
	Number int  `json:"number"`
	Pull   bool `json:"pull,omitempty"`
}

// IssueSubject and PullSubject are shorthands for Subject literals.
func IssueSubject(n int) Subject { return Subject{Number: n} }

// PullSubject is the Subject of pull request n.
func PullSubject(n int) Subject { return Subject{Number: n, Pull: true} }

// Comment is a conversation comment on an issue or pull request (not an
// inline review comment). IDs grow with creation time within a repository
// on every supported forge; the poller relies on that.
type Comment struct {
	ID        int64     `json:"id"`
	Subject   Subject   `json:"subject"`
	Author    User      `json:"author"`
	Body      string    `json:"body"`
	URL       string    `json:"url"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// Reactions counts the thumbs on the comment, where the forge reports
	// them with the comment; zero otherwise.
	Reactions Reactions `json:"reactions"`
}

// Reactions counts a comment's thumbs up and down.
type Reactions struct {
	Up   int `json:"up"`
	Down int `json:"down"`
}

// Reasons a closed issue was closed (Issue.StateReason).
const (
	StateReasonCompleted  = "completed"
	StateReasonNotPlanned = "not_planned"
	StateReasonDuplicate  = "duplicate"
)

// FileStatus says how a file changed in a pull request.
type FileStatus string

// File statuses.
const (
	FileAdded    FileStatus = "added"
	FileModified FileStatus = "modified"
	FileRemoved  FileStatus = "removed"
	FileRenamed  FileStatus = "renamed"
)

// FilePatch is one changed file of a pull request. Patch holds the unified
// diff hunks without file headers; it is empty for binary files and for
// files the forge considers too large to show.
type FilePatch struct {
	Path         string     `json:"path"`
	PreviousPath string     `json:"previous_path,omitempty"`
	Status       FileStatus `json:"status"`
	Additions    int        `json:"additions"`
	Deletions    int        `json:"deletions"`
	Patch        string     `json:"patch,omitempty"`
}

// Diff is the changed files of a pull request. Truncated is true when the
// forge (or the page cap) did not return every file.
type Diff struct {
	Files     []FilePatch `json:"files"`
	Truncated bool        `json:"truncated,omitempty"`
}

// Verdict is the outcome of a review. There is deliberately no approval:
// an approval from the bot could satisfy branch protection on its own.
type Verdict string

// Verdicts.
const (
	VerdictComment        Verdict = "comment"
	VerdictRequestChanges Verdict = "request_changes"
)

// ReviewComment is a review note on a line, or a range of lines, of the
// new side of the diff. Line 0 means the file as a whole; such notes and
// notes on lines the diff does not contain are folded into the review
// body.
type ReviewComment struct {
	Path string `json:"path"`
	// StartLine is the first line of a range ending at Line; 0, or a value
	// not below Line, means the comment is on Line alone.
	StartLine int    `json:"start_line,omitempty"`
	Line      int    `json:"line,omitempty"`
	Body      string `json:"body"`
}

// Review is a pull request review to post.
type Review struct {
	// HeadSHA is the commit the review is about; it makes PostReview
	// idempotent.
	HeadSHA  string          `json:"head_sha"`
	Verdict  Verdict         `json:"verdict"`
	Body     string          `json:"body"`
	Comments []ReviewComment `json:"comments,omitempty"`
	// Footer goes after the body and any folded comments, so it stays the
	// last thing in the posted text (ReviewBody).
	Footer string `json:"footer,omitempty"`
}

// PostedReview reports what PostReview did.
type PostedReview struct {
	URL string `json:"url,omitempty"`
	// AlreadyPosted is true when the bot had reviewed HeadSHA before and
	// nothing was sent; the other fields are then empty.
	AlreadyPosted bool `json:"already_posted,omitempty"`
	// Body is the review text as posted, folded comments and footer
	// included.
	Body string `json:"body,omitempty"`
	// Inline are the comments placed on lines and Folded the ones that
	// ended up in Body, after any fallback the forge needed.
	Inline []ReviewComment `json:"inline,omitempty"`
	Folded []ReviewComment `json:"folded,omitempty"`
}

// Permission is a user's access level on a repository, ordered so that
// comparisons work: PermissionWrite and above may push.
type Permission int

// Permission levels. Forge roles map onto the nearest level (GitHub
// maintain is write; GitLab reporter is triage, developer write, maintainer
// and owner admin).
const (
	PermissionNone Permission = iota
	PermissionRead
	PermissionTriage
	PermissionWrite
	PermissionAdmin
)

func (p Permission) String() string {
	switch p {
	case PermissionNone:
		return "none"
	case PermissionRead:
		return "read"
	case PermissionTriage:
		return "triage"
	case PermissionWrite:
		return "write"
	case PermissionAdmin:
		return "admin"
	}
	return fmt.Sprintf("permission(%d)", int(p))
}

// Reaction is an emoji reaction. Forges that lack one map it to the
// nearest they have or ignore it.
type Reaction string

// Reactions the addon uses.
const (
	ReactionEyes     Reaction = "eyes"
	ReactionThumbsUp Reaction = "+1"
	ReactionRocket   Reaction = "rocket"
	ReactionConfused Reaction = "confused"
)

// ReactionTarget is what a reaction goes on: the issue or pull request
// itself, or one of its comments when CommentID is set.
type ReactionTarget struct {
	Subject   Subject `json:"subject"`
	CommentID int64   `json:"comment_id,omitempty"`
}

// CloneCredentials let git clone or push one repository over HTTPS. Token
// is short lived and must never be logged or persisted.
type CloneCredentials struct {
	URL       string
	Username  string
	Token     string
	ExpiresAt time.Time
}

// String hides the token.
func (c CloneCredentials) String() string {
	return fmt.Sprintf("{URL:%s Username:%s Token:[redacted] ExpiresAt:%s}", c.URL, c.Username, c.ExpiresAt.Format(time.RFC3339))
}

// Capabilities says what a forge supports, so callers branch on features
// instead of on the forge's name.
type Capabilities struct {
	// InlineReviews: review comments can sit on diff lines.
	InlineReviews bool
	// RequestChanges: a review can block merging (otherwise a
	// request_changes verdict is posted as a comment).
	RequestChanges bool
	// HTMLMarkers: comment bodies keep HTML comments hidden, so UpsertComment
	// markers are invisible.
	HTMLMarkers bool
	// RepoScopedTokens: tokens are minted per repository and per permission
	// set, so a leaked token reaches one repository only.
	RepoScopedTokens bool
	// ConditionalRequests: polling honours ETags and a not-modified answer
	// is cheap.
	ConditionalRequests bool
	// ReviewRequests: the bot can be asked for a review (itself or through
	// Forge.Handle), so EventPullReviewRequested can happen.
	ReviewRequests bool
	// Reactions: AddReaction does something.
	Reactions bool
	// Suggestions: an inline review comment may carry a code block fenced
	// as "```suggestion", which the forge offers to apply to the commented
	// lines. Without it a suggestion is shown as a plain code block.
	Suggestions bool
	// MaxCommentRunes is the longest comment or review body the forge
	// takes; 0 means features.MaxCommentRunes.
	MaxCommentRunes int
}

// PollQuery asks a polling call for what changed since a cursor. ETag is
// the value a previous call with the same Since returned; the forge sends
// it as a conditional request.
type PollQuery struct {
	Since time.Time
	ETag  string
}

// Page is the answer to a polling call. Items are ordered by UpdatedAt,
// oldest first, and include items updated exactly at Since (cursors are
// inclusive; callers dedupe). NotModified means the forge answered that
// nothing changed since the call that returned ETag; Items is then empty.
// Truncated means the page cap was reached: for issues and comments the
// newest changes follow on the next call from the advanced cursor, for pull
// requests the oldest changes were not listed.
//
// Skipped counts items the forge could not hand over (one item larger than
// any page the implementation can read); they are left out and the stream
// goes on, so one oversized item never wedges a poll.
type Page[T any] struct {
	Items       []T
	ETag        string
	NotModified bool
	Truncated   bool
	Skipped     int
}

// Discovery is what a connection can see.
type Discovery struct {
	// Accounts are the users or organizations the connection is installed
	// on (GitHub App installations).
	Accounts []string `json:"accounts"`
	// Repositories are the repositories the connection may access.
	Repositories []DiscoveredRepo `json:"repositories"`
	// Truncated is true when the listing hit its cap.
	Truncated bool `json:"truncated,omitempty"`
}

// DiscoveredRepo is one repository from Discover.
type DiscoveredRepo struct {
	Repo    Repo `json:"repo"`
	Private bool `json:"private"`
}

// Errors every implementation maps its answers to, so callers can use
// errors.Is without knowing the forge.
var (
	// ErrNotFound: the repository, issue, pull request or comment does not
	// exist, or the connection cannot see it.
	ErrNotFound = errors.New("forge: not found")
	// ErrUnauthorized: the forge rejected the connection's credentials.
	ErrUnauthorized = errors.New("forge: credentials rejected")
	// ErrForbidden: the credentials are valid but lack a permission.
	ErrForbidden = errors.New("forge: permission denied")
	// ErrSuspended: the forge refuses the connection because its account
	// (for GitHub, the App or its installation) was suspended. It is also a permission error.
	ErrSuspended = fmt.Errorf("forge: suspended: %w", ErrForbidden)
	// ErrNotInstalled: the connection has no access to the repository's
	// owner (no GitHub App installation there).
	ErrNotInstalled = errors.New("forge: not installed on this account")
	// ErrInvalid: the forge refused the request as invalid (HTTP 422).
	ErrInvalid = errors.New("forge: request refused as invalid")
	// ErrUnavailable: the forge answered with a server error (HTTP 5xx);
	// a later try may work.
	ErrUnavailable = errors.New("forge: server error")
)

// Transient reports whether err is worth trying again later as it is: a
// rate limit, a server error, a timeout, a cancelled call or trouble on
// the network. Anything else (refusals, missing objects, bad credentials)
// fails the same way again.
func Transient(err error) bool {
	if err == nil {
		return false
	}
	if _, ok := AsRateLimit(err); ok {
		return true
	}
	return errors.Is(err, ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, context.Canceled) || isTransport(err)
}

// SkippedEvent is what a poller Sink returns for an event it accepts but
// deliberately did not act on, when people should hear why (a flood cap
// was reached, for example). The poller moves on and shows Reason, a
// sentence, as a warning on the repository.
type SkippedEvent struct{ Reason string }

func (e *SkippedEvent) Error() string { return e.Reason }

// MaxTextBytes caps the title and body of an issue, a pull request or a
// comment as the forge implementations hand them out. Bodies end up in
// stored events, job specs and prompts; nobody needs more of one than
// this, and an attacker could otherwise make every copy of it huge.
const MaxTextBytes = 64 << 10

// ClipText cuts s to at most n bytes without splitting a UTF-8 sequence
// and marks the cut.
func ClipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	const mark = "\n[truncated]"
	cut := max(0, n-len(mark))
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + mark
}

// RateLimitError means the forge asked to wait. RetryAt is when the next
// request may go out. Callers back off instead of retrying in a loop.
type RateLimitError struct {
	RetryAt time.Time
	// Secondary is true for abuse or concurrency limits, which are not
	// tied to the hourly budget.
	Secondary bool
}

func (e *RateLimitError) Error() string {
	kind := "rate limit"
	if e.Secondary {
		kind = "secondary rate limit"
	}
	return fmt.Sprintf("forge: %s reached, retry at %s", kind, e.RetryAt.UTC().Format(time.RFC3339))
}

// AsRateLimit returns the RateLimitError in err's chain.
func AsRateLimit(err error) (*RateLimitError, bool) {
	return errors.AsType[*RateLimitError](err)
}

// Check is one self-check of a connection or repository, for the setup
// checklist in the UI. ID is stable so the UI can key on it; Message and
// Hint are written for people new to the forge (what is wrong, where to fix
// it) and never carry raw API errors or secrets.
type Check struct {
	ID      string `json:"id"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

// Check ids. Every implementation reports these, in this order, so the UI
// renders one checklist for any forge.
const (
	// Connection checks.
	CheckCredentials   = "credentials"
	CheckPermissions   = "permissions"
	CheckInstallations = "installations"
	// Repository checks.
	CheckRepoInstalled = "repository_installed"
	CheckRepoReadable  = "repository_readable"
)
