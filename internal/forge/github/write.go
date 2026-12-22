package github

import (
	"context"
	"encoding/json"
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
	// The caller checked the lines against the same file listing, so the
	// review goes out as given; whatever GitHub still refuses is handled
	// by the retries below instead of a second listing.
	inline, folded := forge.SplitAnchored(rv.Comments)
	attempts := [][]forge.ReviewComment{inline}
	// One inline comment GitHub does not accept (a line it does not count
	// as part of the diff, a range across hunks) fails the whole review.
	// Ranges are the likelier culprit, so the second try keeps the
	// single-line comments and folds the ranges; the last folds everything.
	if slices.ContainsFunc(inline, forge.ReviewComment.IsRange) {
		single := slices.DeleteFunc(slices.Clone(inline), forge.ReviewComment.IsRange)
		attempts = append(attempts, single)
	}
	if len(inline) > 0 {
		attempts = append(attempts, nil)
	}
	var posted forge.PostedReview
	var out ghReview
	for _, keep := range attempts {
		posted = forge.PostedReview{Inline: keep, Folded: foldedAfter(inline, keep, folded)}
		posted.Body = forge.ReviewBody(rv.Body, posted.Folded, rv.Footer)
		out, err = c.sendReview(ctx, repo, base, rv.HeadSHA, event, posted.Body, keep)
		if s := statusOf(err); s != http.StatusUnprocessableEntity && s != http.StatusBadRequest {
			break
		}
	}
	if err != nil {
		return forge.PostedReview{}, err
	}
	posted.URL = out.HTMLURL
	return posted, nil
}

// foldedAfter is the list of comments for the body when only keep of the
// inline comments stay on lines: the ones folded from the start, followed
// by the inline ones that were dropped, in their original order.
func foldedAfter(inline, keep, folded []forge.ReviewComment) []forge.ReviewComment {
	out := slices.Clone(folded)
	for _, c := range inline {
		if !slices.Contains(keep, c) {
			out = append(out, c)
		}
	}
	return out
}

func (c *Client) sendReview(ctx context.Context, repo forge.Repo, base, headSHA, event, text string, inline []forge.ReviewComment) (ghReview, error) {
	body := map[string]any{"commit_id": headSHA, "body": text, "event": event}
	if len(inline) > 0 {
		cs := make([]map[string]any, 0, len(inline))
		for _, x := range inline {
			m := map[string]any{"path": x.Path, "line": x.Line, "side": "RIGHT", "body": x.Body}
			if x.IsRange() {
				m["start_line"], m["start_side"] = x.StartLine, "RIGHT"
			}
			cs = append(cs, m)
		}
		body["comments"] = cs
	}
	var out ghReview
	err := c.repoDo(ctx, repo, permPullsWrite, http.MethodPost, base+"/reviews", body, &out)
	return out, err
}

// RemoveReviewRequest implements forge.Forge. GitHub answers 200 for a
// login that was not requested, so only a pull request it cannot find
// fails.
func (c *Client) RemoveReviewRequest(ctx context.Context, repo forge.Repo, number int, login string) error {
	return c.repoDo(ctx, repo, permPullsWrite, http.MethodDelete,
		repoPath(repo)+"/pulls/"+strconv.Itoa(number)+"/requested_reviewers", map[string][]string{"reviewers": {login}}, nil)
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
			err := c.repoDo(ctx, repo, p, http.MethodPatch,
				repoPath(repo)+"/issues/comments/"+strconv.FormatInt(x.ID, 10), map[string]string{"body": text}, &out)
			if err != nil {
				return forge.Comment{}, err
			}
			return out.comment(s), nil
		}
	}
	if err := c.repoDo(ctx, repo, p, http.MethodPost, issue+"/comments", map[string]string{"body": text}, &out); err != nil {
		return forge.Comment{}, err
	}
	return out.comment(s), nil
}

// errNoIssuesWrite is CreateIssue on an installation that has not accepted
// Issues: Read and write. It wraps only ErrForbidden.
var errNoIssuesWrite = fmt.Errorf("github: the App's installation lacks the Issues: Read and write permission that creating issues needs: %w", forge.ErrForbidden)

// issueLookupPages bounds how far back CreateIssue looks for the bot's own
// issue: its newest 300. A retry comes right after the first attempt, so
// the issue it is looking for is among the newest.
const issueLookupPages = 3

// CreateIssue implements forge.Forge. The bot's issues are listed (not
// searched: the search index lags, which would let a retry open a second
// one) newest first and the one carrying the marker is returned. GitHub
// answers 410 for a repository with issues turned off, which is a refusal
// like a missing permission.
func (c *Client) CreateIssue(ctx context.Context, repo forge.Repo, n forge.NewIssue) (forge.Issue, error) {
	if err := n.Validate(); err != nil {
		return forge.Issue{}, err
	}
	// GitHub refuses the token request with 422 both for a permission the
	// installation has not accepted and for an unreachable repository; a
	// read token tells the two apart, so the caller gets a refusal and not
	// an "invalid" that looks like its own mistake.
	if _, _, err := c.repoToken(ctx, repo, permIssuesWrite); statusOf(err) == http.StatusUnprocessableEntity {
		if _, _, rerr := c.repoToken(ctx, repo, permIssuesRead); rerr == nil {
			return forge.Issue{}, errNoIssuesWrite
		}
	}
	me, err := c.Self(ctx)
	if err != nil {
		return forge.Issue{}, err
	}
	if is, ok, err := c.findOwnIssue(ctx, repo, me.Login, n.Marker); err != nil || ok {
		return is, issuesOff(err)
	}
	labels := n.Labels
	if labels == nil {
		labels = []string{}
	}
	var out ghIssue
	body := map[string]any{"title": n.Title, "body": forge.WithMarker(n.Marker, n.Body), "labels": labels}
	if err := c.repoDo(ctx, repo, permIssuesWrite, http.MethodPost, repoPath(repo)+"/issues", body, &out); err != nil {
		return forge.Issue{}, issuesOff(err)
	}
	return out.issue(), nil
}

func (c *Client) findOwnIssue(ctx context.Context, repo forge.Repo, login, marker string) (forge.Issue, bool, error) {
	v := url.Values{"creator": {login}, "state": {"all"}, "sort": {"created"}, "direction": {"desc"}, "per_page": {strconv.Itoa(perPage)}}
	r, err := c.repoRequest(ctx, repo, permIssuesWrite, http.MethodGet, repoPath(repo)+"/issues?"+v.Encode(), nil)
	if err != nil {
		return forge.Issue{}, false, err
	}
	var found forge.Issue
	var ok bool
	_, err = c.paginate(ctx, r, issueLookupPages, func(body []byte) (bool, error) {
		var items []ghIssue
		if err := json.Unmarshal(body, &items); err != nil {
			return false, err
		}
		for _, it := range items {
			if !it.isPull() && strings.EqualFold(it.User.Login, login) && forge.HasMarker(it.Body, marker) {
				found, ok = it.issue(), true
				return false, nil
			}
		}
		return true, nil
	})
	return found, ok, err
}

// issuesOff turns GitHub's 410 ("Issues are disabled for this repo") into
// a refusal, so callers stop instead of retrying.
func issuesOff(err error) error {
	if statusOf(err) == http.StatusGone {
		return fmt.Errorf("github: issues are switched off for this repository: %w", forge.ErrForbidden)
	}
	return err
}

// AddLabels implements forge.Forge. Pull requests share the issues label
// API on GitHub.
func (c *Client) AddLabels(ctx context.Context, repo forge.Repo, s forge.Subject, labels []string) error {
	if len(labels) == 0 {
		return nil
	}
	err := c.repoDo(ctx, repo, permSubjectWrite(s), http.MethodPost,
		repoPath(repo)+"/issues/"+strconv.Itoa(s.Number)+"/labels", map[string][]string{"labels": labels}, nil)
	return err
}

// RemoveLabel implements forge.Forge. GitHub answers 404 for a label that
// is not set, which is success here.
func (c *Client) RemoveLabel(ctx context.Context, repo forge.Repo, s forge.Subject, label string) error {
	err := c.repoDo(ctx, repo, permSubjectWrite(s), http.MethodDelete,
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
	err := c.repoDo(ctx, repo, permSubjectWrite(s), http.MethodPatch,
		repoPath(repo)+"/issues/"+strconv.Itoa(s.Number), map[string][]string{"assignees": logins}, nil)
	return err
}

// SetIssueType implements forge.Forge with PATCH /issues/{n} and the
// type's name. GitHub drops a type change it does not allow without an
// error, so the answer is checked.
func (c *Client) SetIssueType(ctx context.Context, repo forge.Repo, number int, name string) error {
	var out ghIssue
	err := c.repoDo(ctx, repo, permIssuesWrite, http.MethodPatch,
		repoPath(repo)+"/issues/"+strconv.Itoa(number), map[string]string{"type": name}, &out)
	if err != nil {
		return err
	}
	if out.Type == nil || !strings.EqualFold(out.Type.Name, name) {
		return fmt.Errorf("github: issue #%d kept its type: %w", number, forge.ErrForbidden)
	}
	return nil
}

// AddReaction implements forge.Forge. Inline review comments have their
// own reactions route under pulls.
func (c *Client) AddReaction(ctx context.Context, repo forge.Repo, t forge.ReactionTarget, r forge.Reaction) error {
	path := repoPath(repo) + "/issues/" + strconv.Itoa(t.Subject.Number) + "/reactions"
	p := permSubjectWrite(t.Subject)
	switch {
	case t.CommentID != 0 && t.Inline:
		path, p = repoPath(repo)+"/pulls/comments/"+strconv.FormatInt(t.CommentID, 10)+"/reactions", permPullsWrite
	case t.CommentID != 0:
		path = repoPath(repo) + "/issues/comments/" + strconv.FormatInt(t.CommentID, 10) + "/reactions"
	}
	return c.repoDo(ctx, repo, p, http.MethodPost, path, map[string]string{"content": string(r)}, nil)
}
