package forge

import (
	"context"
	"strconv"
	"time"
)

// Forge is one forge account the addon acts as (one connection). Every
// method takes the repository it is about, so one Forge serves all
// repositories of its connection. Implementations are safe for concurrent
// use; they serialize their own requests where the forge asks for that.
//
// Errors wrap the sentinels in this package (ErrNotFound, ...) and
// *RateLimitError, so callers never inspect forge-specific errors.
type Forge interface {
	// Kind is the implementation, for logs and the admin API only. Branch
	// on Capabilities, never on Kind.
	Kind() Kind
	Capabilities() Capabilities

	// Self is the account the connection acts as. Its comments, reviews
	// and review requests are recognised by this login.
	Self(ctx context.Context) (User, error)
	// Handle is the login of the ordinary account that stands in for Self
	// where the forge only accepts accounts, "" for none: a review request
	// or a "@handle" command naming it reaches the bot. The connection
	// never acts as it.
	Handle() string
	// Discover lists the accounts and repositories the connection can see,
	// refreshing any cached installation data.
	Discover(ctx context.Context) (Discovery, error)
	// VerifyConnection runs the connection self-checks (credentials,
	// granted permissions, installations). A failed check is a Check with
	// OK false, not an error; the error is only for a context that ended.
	VerifyConnection(ctx context.Context) ([]Check, error)
	// VerifyRepository runs the self-checks for one repository (installed
	// there, readable with a narrowed token).
	VerifyRepository(ctx context.Context, repo Repo) ([]Check, error)

	// ListChangedIssues returns issues (never pull requests) updated at or
	// after q.Since.
	ListChangedIssues(ctx context.Context, repo Repo, q PollQuery) (Page[Issue], error)
	// ListChangedPulls returns pull requests updated at or after q.Since.
	ListChangedPulls(ctx context.Context, repo Repo, q PollQuery) (Page[PullRequest], error)
	// ListComments returns conversation comments on issues and pull
	// requests updated at or after q.Since.
	ListComments(ctx context.Context, repo Repo, q PollQuery) (Page[Comment], error)
	// ListOpenPulls returns the open pull requests, newest first, up to the
	// page cap (truncated reports when it was hit). The poller uses it once
	// per repository to learn the head of every open pull request.
	ListOpenPulls(ctx context.Context, repo Repo) (pulls []PullRequest, truncated bool, err error)
	// ListOpenIssues returns the open issues (never pull requests), newest
	// first, up to the page cap (truncated reports when it was hit). It is
	// the listing behind a backfill, which covers what existed before the
	// first poll.
	ListOpenIssues(ctx context.Context, repo Repo) (issues []Issue, truncated bool, err error)

	GetIssue(ctx context.Context, repo Repo, number int) (Issue, error)
	GetPull(ctx context.Context, repo Repo, number int) (PullRequest, error)
	GetPullDiff(ctx context.Context, repo Repo, number int) (Diff, error)
	ListLabels(ctx context.Context, repo Repo) ([]Label, error)
	ListAssignableUsers(ctx context.Context, repo Repo) ([]User, error)
	// ListIssueTypes returns the issue types an issue of repo can be
	// given, enabled ones only. It is empty, not an error, where the forge
	// or the repository's owner has none.
	ListIssueTypes(ctx context.Context, repo Repo) ([]IssueType, error)
	// UserPermission is login's access level on repo; PermissionNone for
	// users without access.
	UserPermission(ctx context.Context, repo Repo, login string) (Permission, error)
	// Codeowners returns the CODEOWNERS file of the default branch, "" when
	// there is none.
	Codeowners(ctx context.Context, repo Repo) (string, error)
	// ListSubjectComments returns the conversation comments on s, oldest
	// first. A conversation longer than the implementation's page cap fails
	// rather than come back partial.
	ListSubjectComments(ctx context.Context, repo Repo, s Subject) ([]Comment, error)
	// ListRecentIssues returns up to limit open issues (never pull
	// requests), newest first, from a single request: it is a cheap hint
	// list (triage's duplicate candidates), not a complete listing.
	ListRecentIssues(ctx context.Context, repo Repo, limit int) ([]Issue, error)
	// SearchIssues returns up to limit issues, open or closed (never pull
	// requests), that match any of words, best match first, from a single
	// request. Like ListRecentIssues it is a hint list (triage's duplicate
	// candidates beyond the newest open issues), not a complete search.
	// Empty words return nothing.
	SearchIssues(ctx context.Context, repo Repo, words []string, limit int) ([]Issue, error)
	// ListLabelEvents returns the newest label changes on the repository's
	// issues (never on pull requests), newest first, up to limit, from a
	// single request: a hint of how people label, for triage's examples
	// and corrections, not a complete history.
	ListLabelEvents(ctx context.Context, repo Repo, limit int) ([]LabelEvent, error)
	// IssueLabelEvents returns the label changes of one issue, oldest
	// first, up to the implementation's page cap (at least 100). A pull
	// request or unknown number is ErrNotFound.
	IssueLabelEvents(ctx context.Context, repo Repo, number int) ([]LabelEvent, error)
	// DefaultBranch returns the default branch and the commit at its head,
	// so issue jobs can pin the code they look at.
	DefaultBranch(ctx context.Context, repo Repo) (Branch, error)
	// CloneCredentials returns an HTTPS clone URL and a short-lived token
	// for repo. readOnly tokens cannot push.
	CloneCredentials(ctx context.Context, repo Repo, readOnly bool) (CloneCredentials, error)

	// PostReview posts r on pull request number unless the bot already
	// reviewed r.HeadSHA. It never approves.
	PostReview(ctx context.Context, repo Repo, number int, r Review) (PostedReview, error)
	// RemoveReviewRequest takes login off the requested reviewers of pull
	// request number. It succeeds when login was not requested.
	RemoveReviewRequest(ctx context.Context, repo Repo, number int, login string) error
	// UpsertComment edits the bot's comment carrying marker on s, or posts
	// a new one. marker is a short key such as "oakassistant:pr_review";
	// see MarkerText.
	UpsertComment(ctx context.Context, repo Repo, s Subject, marker, body string) (Comment, error)
	// CreateIssue opens an issue carrying n.Marker as a hidden line in its
	// body, unless the bot already opened one with that marker, which is
	// returned instead (so a retry after a crash never opens a second).
	// The lookup lists the bot's own issues newest first, a bounded
	// number of them, and never relies on search. A repository without
	// issues, or a token without the permission, wraps ErrForbidden.
	CreateIssue(ctx context.Context, repo Repo, n NewIssue) (Issue, error)
	AddLabels(ctx context.Context, repo Repo, s Subject, labels []string) error
	// RemoveLabel succeeds when the label is not set.
	RemoveLabel(ctx context.Context, repo Repo, s Subject, label string) error
	// SetAssignees replaces the assignees.
	SetAssignees(ctx context.Context, repo Repo, s Subject, logins []string) error
	// SetIssueType gives issue number the type name, one of
	// ListIssueTypes. A forge that refuses or ignores it answers an error
	// wrapping ErrInvalid or ErrForbidden.
	SetIssueType(ctx context.Context, repo Repo, number int, name string) error
	AddReaction(ctx context.Context, repo Repo, t ReactionTarget, r Reaction) error

	// ListCommentReactions returns who reacted how on conversation comment
	// commentID, oldest first, up to the implementation's page cap.
	ListCommentReactions(ctx context.Context, repo Repo, commentID int64) ([]UserReaction, error)
	// GetBranch returns branch name and its head commit; ErrNotFound when
	// there is no such branch.
	GetBranch(ctx context.Context, repo Repo, name string) (Branch, error)
	// CommitFiles makes one commit of c.Files on top of c.ParentSHA and
	// points c.Branch at it, and returns the commit's id. A missing branch
	// is created; an existing one only moves when its head is c.ParentSHA
	// (a fast-forward), otherwise the error wraps ErrConflict. It never
	// forces. A commit that fails NewCommit.Validate, or that names the
	// repository's default branch, is ErrInvalid and nothing is sent.
	// c.Created runs between making the commit and moving the branch. This
	// is the only call that needs write access to the repository's code;
	// without it the error wraps ErrForbidden.
	CommitFiles(ctx context.Context, repo Repo, c NewCommit) (sha string, err error)
	// OpenPull opens a pull request from p.Head into p.Base, or returns the
	// open one that already exists for the same two branches, so a retried
	// publish never opens a second.
	OpenPull(ctx context.Context, repo Repo, p NewPull) (PullRequest, error)
	// RequestReviewers asks logins to review pull request number. Logins
	// the forge refuses (no access to the repository, the pull request's
	// author, unknown accounts) are skipped; the call fails only for the
	// pull request itself (missing, permissions) or the forge being
	// unavailable. Empty logins send nothing.
	RequestReviewers(ctx context.Context, repo Repo, number int, logins []string) error
	// ListPullFeedback returns the review feedback on pull request number,
	// oldest first: the submitted reviews whose body is not empty
	// (FeedbackReview) and every inline review comment, replies and the
	// bot's own included (FeedbackInline), so callers filter by Author.
	// Past the implementation's page cap the newest are left out.
	ListPullFeedback(ctx context.Context, repo Repo, number int) ([]Feedback, error)
	// ReplyFeedback answers fb on pull request number: an inline comment
	// gets a reply in its thread (to the thread's first comment when fb is
	// itself a reply), a review a conversation comment on the pull request.
	ReplyFeedback(ctx context.Context, repo Repo, number int, fb Feedback, body string) error
}

// EventKind says what happened. Values are stored in jobs.event, so they
// never change once released.
type EventKind string

// Event kinds.
const (
	EventIssueOpened   EventKind = "issue_opened"
	EventIssueReopened EventKind = "issue_reopened"
	// EventIssueUpdated covers edits, labels and anything else that bumps
	// the issue without fitting another kind. A reopened issue the poller
	// had never seen before also comes as an update.
	EventIssueUpdated EventKind = "issue_updated"
	EventIssueClosed  EventKind = "issue_closed"
	// EventIssueAssigned: the bot (Self, or the connection's Handle) newly
	// appears in Issue.Assignees.
	EventIssueAssigned EventKind = "issue_assigned"

	EventPullOpened   EventKind = "pull_opened"
	EventPullReopened EventKind = "pull_reopened"
	// EventPullHeadChanged: new commits (or a force push) since the head
	// the poller saw last. PreviousHeadSHA is set.
	EventPullHeadChanged EventKind = "pull_head_changed"
	// EventPullReviewRequested: the bot was added as requested reviewer.
	EventPullReviewRequested EventKind = "pull_review_requested"
	// EventPullReadyForReview: a draft was marked ready.
	EventPullReadyForReview EventKind = "pull_ready_for_review"
	EventPullUpdated        EventKind = "pull_updated"
	EventPullClosed         EventKind = "pull_closed"

	// EventCommentCreated: a new conversation comment by someone other
	// than the bot. Edits do not produce events.
	EventCommentCreated EventKind = "comment_created"
)

// Event is one change the poller found. Exactly one of Issue, Pull and
// Comment is set, matching the kind.
type Event struct {
	Kind EventKind `json:"kind"`
	Repo Repo      `json:"repo"`
	// Subject is the issue or pull request the event is about (for a
	// comment, the one it was written on).
	Subject         Subject      `json:"subject"`
	Issue           *Issue       `json:"issue,omitempty"`
	Pull            *PullRequest `json:"pull,omitempty"`
	Comment         *Comment     `json:"comment,omitempty"`
	PreviousHeadSHA string       `json:"previous_head_sha,omitempty"`
	// At is when the forge recorded the change (the item's updated_at).
	At time.Time `json:"at"`
}

// TriggerID identifies the change for deduplication: the same change
// found twice (after a restart, or because cursors are inclusive) yields
// the same id. It is the last element of a job's dedupe key.
func (e Event) TriggerID() string {
	switch {
	case e.Comment != nil:
		return string(e.Kind) + ":" + strconv.FormatInt(e.Comment.ID, 10)
	case e.Pull != nil && (e.Kind == EventPullOpened || e.Kind == EventPullHeadChanged ||
		e.Kind == EventPullReopened || e.Kind == EventPullReviewRequested || e.Kind == EventPullReadyForReview):
		return string(e.Kind) + ":" + e.Pull.HeadSHA
	default:
		return string(e.Kind) + ":" + strconv.FormatInt(e.At.UnixMilli(), 10)
	}
}
