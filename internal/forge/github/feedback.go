package github

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

type ghReaction struct {
	User      *ghUser   `json:"user"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
}

// ListCommentReactions implements forge.Forge. The comment may sit on an
// issue or a pull request, which the id does not say, so the token reads
// both. A reaction of a deleted account (no user) is left out.
func (c *Client) ListCommentReactions(ctx context.Context, repo forge.Repo, commentID int64) ([]forge.UserReaction, error) {
	path := repoPath(repo) + "/issues/comments/" + strconv.FormatInt(commentID, 10) + "/reactions?per_page=" + strconv.Itoa(perPage)
	out := []forge.UserReaction{}
	if err := pages(ctx, c, repo, permCommentsRead, path, func(items []ghReaction) {
		for _, r := range items {
			if r.User != nil && r.User.Login != "" {
				out = append(out, forge.UserReaction{Login: r.User.Login, Reaction: forge.Reaction(r.Content), At: r.CreatedAt})
			}
		}
	}); err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(a, b forge.UserReaction) int { return a.At.Compare(b.At) })
	return out, nil
}

// pages reads a JSON array listing up to maxListPages pages and hands each
// page to each. Hitting the cap is not an error: the callers document that
// the rest is left out.
func pages[T any](ctx context.Context, c *Client, repo forge.Repo, p perms, path string, each func([]T)) error {
	r, err := c.repoRequest(ctx, repo, p, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	_, err = c.paginate(ctx, r, maxListPages, func(body []byte) (bool, error) {
		var items []T
		if err := json.Unmarshal(body, &items); err != nil {
			return false, err
		}
		each(items)
		return true, nil
	})
	return err
}

type ghFeedbackReview struct {
	ID          int64      `json:"id"`
	User        *ghUser    `json:"user"`
	Body        string     `json:"body"`
	State       string     `json:"state"`
	CommitID    string     `json:"commit_id"`
	HTMLURL     string     `json:"html_url"`
	SubmittedAt *time.Time `json:"submitted_at"`
}

type ghReviewComment struct {
	ID          int64     `json:"id"`
	User        *ghUser   `json:"user"`
	Body        string    `json:"body"`
	Path        string    `json:"path"`
	Line        *int      `json:"line"`
	DiffHunk    string    `json:"diff_hunk"`
	InReplyToID int64     `json:"in_reply_to_id"`
	CommitID    string    `json:"commit_id"`
	HTMLURL     string    `json:"html_url"`
	CreatedAt   time.Time `json:"created_at"`
}

// reviewState maps GitHub's review states; pending (not submitted) and
// anything unknown map to "" and are dropped.
func reviewState(s string) string {
	switch strings.ToUpper(s) {
	case "COMMENTED":
		return forge.ReviewCommented
	case "CHANGES_REQUESTED":
		return forge.ReviewChangesRequested
	case "APPROVED":
		return forge.ReviewApproved
	}
	return ""
}

// maxDiffHunk bounds the diff hunk an inline comment carries; GitHub sends
// the whole hunk up to the commented line, which can be long.
const maxDiffHunk = 8 << 10

// ListPullFeedback implements forge.Forge from GET .../reviews (in the
// order submitted) and GET .../pulls/{n}/comments (oldest first), up to
// maxListPages pages of each. A dismissed review keeps no state worth
// acting on and is dropped with the pending ones.
func (c *Client) ListPullFeedback(ctx context.Context, repo forge.Repo, number int) ([]forge.Feedback, error) {
	base := repoPath(repo) + "/pulls/" + strconv.Itoa(number)
	out := []forge.Feedback{}
	err := pages(ctx, c, repo, permPullsRead, base+"/reviews?per_page="+strconv.Itoa(perPage), func(items []ghFeedbackReview) {
		for _, r := range items {
			st := reviewState(r.State)
			if st == "" || r.User == nil || r.SubmittedAt == nil || strings.TrimSpace(r.Body) == "" {
				continue
			}
			out = append(out, forge.Feedback{ID: r.ID, Kind: forge.FeedbackReview, Author: r.User.Login,
				Body: forge.ClipText(r.Body, forge.MaxTextBytes), State: st, CommitSHA: r.CommitID, URL: r.HTMLURL, CreatedAt: *r.SubmittedAt})
		}
	})
	if err != nil {
		return nil, err
	}
	path := base + "/comments?sort=created&direction=asc&per_page=" + strconv.Itoa(perPage)
	err = pages(ctx, c, repo, permPullsRead, path, func(items []ghReviewComment) {
		for _, x := range items {
			if x.User == nil {
				continue
			}
			fb := forge.Feedback{ID: x.ID, Kind: forge.FeedbackInline, Author: x.User.Login, Body: forge.ClipText(x.Body, forge.MaxTextBytes),
				Path: x.Path, DiffHunk: forge.ClipText(x.DiffHunk, maxDiffHunk), InReplyTo: x.InReplyToID, CommitSHA: x.CommitID,
				URL: x.HTMLURL, CreatedAt: x.CreatedAt}
			if x.Line != nil {
				fb.Line = *x.Line
			}
			out = append(out, fb)
		}
	})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(a, b forge.Feedback) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// ReplyFeedback implements forge.Forge. GitHub only takes replies to the
// first comment of a thread, so a reply to a reply goes to its root.
func (c *Client) ReplyFeedback(ctx context.Context, repo forge.Repo, number int, fb forge.Feedback, body string) error {
	if strings.TrimSpace(body) == "" {
		return fmt.Errorf("github: empty reply: %w", forge.ErrInvalid)
	}
	switch fb.Kind {
	case forge.FeedbackInline:
		root := cmp.Or(fb.InReplyTo, fb.ID)
		if root == 0 {
			return fmt.Errorf("github: reply to an inline comment without id: %w", forge.ErrInvalid)
		}
		return c.repoDo(ctx, repo, permPullsWrite, http.MethodPost,
			repoPath(repo)+"/pulls/"+strconv.Itoa(number)+"/comments/"+strconv.FormatInt(root, 10)+"/replies",
			map[string]string{"body": body}, nil)
	case forge.FeedbackReview:
		return c.repoDo(ctx, repo, permPullsWrite, http.MethodPost,
			repoPath(repo)+"/issues/"+strconv.Itoa(number)+"/comments", map[string]string{"body": body}, nil)
	}
	return fmt.Errorf("github: feedback kind %q: %w", fb.Kind, forge.ErrInvalid)
}
