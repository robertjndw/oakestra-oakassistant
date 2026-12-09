package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

type ghReview struct {
	ID       int64  `json:"id"`
	User     ghUser `json:"user"`
	CommitID string `json:"commit_id"`
	HTMLURL  string `json:"html_url"`
}

// PostReview implements forge.Forge. A retried publish finds the review
// the bot already gave on the head SHA and reports it instead of posting
// a second one.
func (c *Client) PostReview(ctx context.Context, repo forge.Repo, number int, rv forge.Review) (forge.PostedReview, error) {
	// Never APPROVE: an approval from the bot could satisfy branch
	// protection on its own, and the decision to merge stays with people.
	event := ""
	switch rv.Verdict {
	case forge.VerdictComment:
		event = "COMMENT"
	case forge.VerdictRequestChanges:
		event = "REQUEST_CHANGES"
	default:
		return forge.PostedReview{}, fmt.Errorf("github: review verdict %q: %w", rv.Verdict, forge.ErrInvalid)
	}
	if rv.HeadSHA == "" {
		return forge.PostedReview{}, fmt.Errorf("github: review without head SHA: %w", forge.ErrInvalid)
	}
	me, err := c.Self(ctx)
	if err != nil {
		return forge.PostedReview{}, err
	}
	base := repoPath(repo) + "/pulls/" + strconv.Itoa(number)
	existing, err := listAll[ghReview](ctx, c, repo, permPullsRead, base+"/reviews?per_page=100")
	if err != nil {
		return forge.PostedReview{}, err
	}
	for _, x := range existing {
		if strings.EqualFold(x.User.Login, me.Login) && x.CommitID == rv.HeadSHA {
			return forge.PostedReview{URL: x.HTMLURL, AlreadyPosted: true}, nil
		}
	}
	// Only a line comment needs the diff; a review without one skips the
	// file listing.
	var lines map[string]map[int]bool
	if slices.ContainsFunc(rv.Comments, func(c forge.ReviewComment) bool { return c.Line > 0 }) {
		d, err := c.GetPullDiff(ctx, repo, number)
		if err != nil {
			return forge.PostedReview{}, err
		}
		lines = forge.ChangedLines(d)
	}
	inline, folded := forge.SplitReviewComments(rv.Comments, lines)
	out, err := c.sendReview(ctx, repo, base, rv, event, inline, folded)
	// One inline comment GitHub does not accept (a line it does not count
	// as part of the diff) fails the whole review, so the second try puts
	// every comment into the body.
	if s := statusOf(err); len(inline) > 0 && (s == http.StatusUnprocessableEntity || s == http.StatusBadRequest) {
		folded = append(inline, folded...)
		inline = nil
		out, err = c.sendReview(ctx, repo, base, rv, event, nil, folded)
	}
	if err != nil {
		return forge.PostedReview{}, err
	}
	return forge.PostedReview{URL: out.HTMLURL, Inline: len(inline), Folded: len(folded)}, nil
}

func (c *Client) sendReview(ctx context.Context, repo forge.Repo, base string, rv forge.Review, event string, inline, folded []forge.ReviewComment) (ghReview, error) {
	body := map[string]any{"commit_id": rv.HeadSHA, "body": forge.ReviewBody(rv.Body, folded), "event": event}
	if len(inline) > 0 {
		cs := make([]map[string]any, 0, len(inline))
		for _, x := range inline {
			cs = append(cs, map[string]any{"path": x.Path, "line": x.Line, "side": "RIGHT", "body": x.Body})
		}
		body["comments"] = cs
	}
	var out ghReview
	_, err := c.repoDo(ctx, repo, permPullsWrite, http.MethodPost, base+"/reviews", body, &out)
	return out, err
}

// UpsertComment implements forge.Forge.
func (c *Client) UpsertComment(ctx context.Context, repo forge.Repo, s forge.Subject, marker, body string) (forge.Comment, error) {
	if err := forge.ValidMarker(marker); err != nil {
		return forge.Comment{}, err
	}
	me, err := c.Self(ctx)
	if err != nil {
		return forge.Comment{}, err
	}
	p := permSubjectWrite(s)
	issue := repoPath(repo) + "/issues/" + strconv.Itoa(s.Number)
	all, err := listAll[ghComment](ctx, c, repo, p, issue+"/comments?per_page=100")
	if err != nil {
		return forge.Comment{}, err
	}
	text := forge.WithMarker(marker, body)
	var out ghComment
	for _, x := range all {
		if strings.EqualFold(x.User.Login, me.Login) && forge.HasMarker(x.Body, marker) {
			_, err := c.repoDo(ctx, repo, p, http.MethodPatch,
				repoPath(repo)+"/issues/comments/"+strconv.FormatInt(x.ID, 10), map[string]string{"body": text}, &out)
			if err != nil {
				return forge.Comment{}, err
			}
			return out.comment(s), nil
		}
	}
	if _, err := c.repoDo(ctx, repo, p, http.MethodPost, issue+"/comments", map[string]string{"body": text}, &out); err != nil {
		return forge.Comment{}, err
	}
	return out.comment(s), nil
}

// AddLabels implements forge.Forge. Pull requests share the issues label
// API on GitHub.
func (c *Client) AddLabels(ctx context.Context, repo forge.Repo, s forge.Subject, labels []string) error {
	if len(labels) == 0 {
		return nil
	}
	_, err := c.repoDo(ctx, repo, permSubjectWrite(s), http.MethodPost,
		repoPath(repo)+"/issues/"+strconv.Itoa(s.Number)+"/labels", map[string][]string{"labels": labels}, nil)
	return err
}

// RemoveLabel implements forge.Forge. GitHub answers 404 for a label that
// is not set, which is success here.
func (c *Client) RemoveLabel(ctx context.Context, repo forge.Repo, s forge.Subject, label string) error {
	_, err := c.repoDo(ctx, repo, permSubjectWrite(s), http.MethodDelete,
		repoPath(repo)+"/issues/"+strconv.Itoa(s.Number)+"/labels/"+url.PathEscape(label), nil, nil)
	if errors.Is(err, forge.ErrNotFound) {
		return nil
	}
	return err
}

// SetAssignees implements forge.Forge by replacing the assignee list.
func (c *Client) SetAssignees(ctx context.Context, repo forge.Repo, s forge.Subject, logins []string) error {
	// An empty list must reach GitHub as [], not null, to clear.
	if logins == nil {
		logins = []string{}
	}
	_, err := c.repoDo(ctx, repo, permSubjectWrite(s), http.MethodPatch,
		repoPath(repo)+"/issues/"+strconv.Itoa(s.Number), map[string][]string{"assignees": logins}, nil)
	return err
}

// AddReaction implements forge.Forge.
func (c *Client) AddReaction(ctx context.Context, repo forge.Repo, t forge.ReactionTarget, r forge.Reaction) error {
	path := repoPath(repo) + "/issues/" + strconv.Itoa(t.Subject.Number) + "/reactions"
	if t.CommentID != 0 {
		path = repoPath(repo) + "/issues/comments/" + strconv.FormatInt(t.CommentID, 10) + "/reactions"
	}
	_, err := c.repoDo(ctx, repo, permSubjectWrite(t.Subject), http.MethodPost, path, map[string]string{"content": string(r)}, nil)
	return err
}
