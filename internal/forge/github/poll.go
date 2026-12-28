package github

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// Page caps. A poll that hits them reports Truncated; the poller decides
// what that means for its cursor.
const (
	maxPollPages = 10
	maxListPages = 10
	maxFilePages = 30
	perPage      = 100
)

type ghUser struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

func (u ghUser) user() forge.User {
	return forge.User{Login: u.Login, Bot: strings.EqualFold(u.Type, "Bot")}
}

type ghLabel struct {
	Name        string `json:"name"`
	Color       string `json:"color"`
	Description string `json:"description"`
}

func labelNames(ls []ghLabel) []string {
	out := make([]string, 0, len(ls))
	for _, l := range ls {
		out = append(out, l.Name)
	}
	return out
}

func logins(us []ghUser) []string {
	out := make([]string, 0, len(us))
	for _, u := range us {
		out = append(out, u.Login)
	}
	return out
}

type ghIssue struct {
	Number      int             `json:"number"`
	Title       string          `json:"title"`
	Body        string          `json:"body"`
	State       string          `json:"state"`
	StateReason string          `json:"state_reason"`
	User        ghUser          `json:"user"`
	Labels      []ghLabel       `json:"labels"`
	Assignees   []ghUser        `json:"assignees"`
	Type        *ghIssueType    `json:"type"`
	HTMLURL     string          `json:"html_url"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
	ClosedAt    time.Time       `json:"closed_at"`
	PullRequest json.RawMessage `json:"pull_request"`
}

// isPull: the issues API lists pull requests too, marked by a
// pull_request object.
func (i ghIssue) isPull() bool { return len(i.PullRequest) > 0 && string(i.PullRequest) != "null" }

type ghIssueType struct {
	Name string `json:"name"`
}

func (i ghIssue) issue() forge.Issue {
	is := forge.Issue{Number: i.Number, Title: clipTitle(i.Title), Body: forge.ClipText(i.Body, forge.MaxTextBytes), State: state(i.State), Author: i.User.user(),
		Labels: labelNames(i.Labels), Assignees: logins(i.Assignees), URL: i.HTMLURL, CreatedAt: i.CreatedAt, UpdatedAt: i.UpdatedAt, ClosedAt: i.ClosedAt}
	if i.Type != nil {
		is.Type = i.Type.Name
	}
	// GitHub also sends "reopened" (and null); neither says why a closed
	// issue was closed.
	switch i.StateReason {
	case forge.StateReasonCompleted, forge.StateReasonNotPlanned, forge.StateReasonDuplicate:
		is.StateReason = i.StateReason
	}
	return is
}

func state(s string) forge.State {
	if strings.EqualFold(s, "closed") {
		return forge.StateClosed
	}
	return forge.StateOpen
}

type ghRef struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo *struct {
		FullName string `json:"full_name"`
	} `json:"repo"`
}

type ghPull struct {
	Number             int       `json:"number"`
	Title              string    `json:"title"`
	Body               string    `json:"body"`
	State              string    `json:"state"`
	Draft              bool      `json:"draft"`
	MergedAt           time.Time `json:"merged_at"`
	ClosedAt           time.Time `json:"closed_at"`
	User               ghUser    `json:"user"`
	Labels             []ghLabel `json:"labels"`
	Assignees          []ghUser  `json:"assignees"`
	Head               ghRef     `json:"head"`
	Base               ghRef     `json:"base"`
	RequestedReviewers []ghUser  `json:"requested_reviewers"`
	HTMLURL            string    `json:"html_url"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

func (p ghPull) pull() forge.PullRequest {
	// A head without a repository is a fork that was deleted; treat it as
	// foreign like any other fork.
	fork := p.Head.Repo == nil || p.Base.Repo == nil || !strings.EqualFold(p.Head.Repo.FullName, p.Base.Repo.FullName)
	return forge.PullRequest{Number: p.Number, Title: clipTitle(p.Title), Body: forge.ClipText(p.Body, forge.MaxTextBytes), State: state(p.State), Merged: !p.MergedAt.IsZero(),
		Draft: p.Draft, Author: p.User.user(), Labels: labelNames(p.Labels), Assignees: logins(p.Assignees), HeadSHA: p.Head.SHA, BaseSHA: p.Base.SHA,
		HeadRef: p.Head.Ref, BaseRef: p.Base.Ref, IsFork: fork, RequestedReviewers: logins(p.RequestedReviewers),
		URL: p.HTMLURL, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt, ClosedAt: p.ClosedAt, MergedAt: p.MergedAt}
}

type ghComment struct {
	ID        int64     `json:"id"`
	Body      string    `json:"body"`
	User      ghUser    `json:"user"`
	HTMLURL   string    `json:"html_url"`
	IssueURL  string    `json:"issue_url"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Reactions struct {
		Up   int `json:"+1"`
		Down int `json:"-1"`
	} `json:"reactions"`
}

var issueNumberRe = regexp.MustCompile(`/issues/(\d+)$`)

// comment maps a comment. The repository-wide listing names its issue only
// by issue_url, and only html_url tells a pull request ("/pull/") from an
// issue.
func (c ghComment) comment(s forge.Subject) forge.Comment {
	if s.Number == 0 {
		if m := issueNumberRe.FindStringSubmatch(c.IssueURL); m != nil {
			s.Number, _ = strconv.Atoi(m[1])
		}
		s.Pull = strings.Contains(c.HTMLURL, "/pull/")
	}
	return forge.Comment{ID: c.ID, Subject: s, Author: c.User.user(), Body: forge.ClipText(c.Body, forge.MaxTextBytes), URL: c.HTMLURL,
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt, Reactions: forge.Reactions{Up: c.Reactions.Up, Down: c.Reactions.Down}}
}

// clipTitle bounds a title; GitHub allows 256 characters, and anything
// longer did not come from GitHub's own checks.
func clipTitle(s string) string { return forge.ClipText(s, 1024) }

func sinceParam(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// ListChangedIssues implements forge.Forge.
func (c *Client) ListChangedIssues(ctx context.Context, repo forge.Repo, q forge.PollQuery) (forge.Page[forge.Issue], error) {
	v := url.Values{"state": {"all"}, "sort": {"updated"}, "direction": {"asc"}, "per_page": {strconv.Itoa(perPage)}}
	if !q.Since.IsZero() {
		v.Set("since", sinceParam(q.Since))
	}
	r, err := c.repoRequest(ctx, repo, permIssuesRead, http.MethodGet, repoPath(repo)+"/issues?"+v.Encode(), nil)
	if err != nil {
		return forge.Page[forge.Issue]{}, err
	}
	r.etag = q.ETag
	out := forge.Page[forge.Issue]{Items: []forge.Issue{}}
	res, err := c.paginate(ctx, r, maxPollPages, func(body []byte) (bool, error) {
		var items []ghIssue
		if err := json.Unmarshal(body, &items); err != nil {
			return false, err
		}
		for _, it := range items {
			if !it.isPull() {
				out.Items = append(out.Items, it.issue())
			}
		}
		return true, nil
	})
	if err != nil {
		return forge.Page[forge.Issue]{}, err
	}
	out.ETag, out.NotModified, out.Truncated, out.Skipped = res.etag, res.notModified, res.truncated, res.skipped
	if out.NotModified {
		out.Items = nil
	}
	return out, nil
}

// ListChangedPulls implements forge.Forge. The pulls API has no since
// parameter, so it lists by updated_at descending and stops at the first
// pull request older than the cursor.
func (c *Client) ListChangedPulls(ctx context.Context, repo forge.Repo, q forge.PollQuery) (forge.Page[forge.PullRequest], error) {
	v := url.Values{"state": {"all"}, "sort": {"updated"}, "direction": {"desc"}, "per_page": {strconv.Itoa(perPage)}}
	r, err := c.repoRequest(ctx, repo, permPullsRead, http.MethodGet, repoPath(repo)+"/pulls?"+v.Encode(), nil)
	if err != nil {
		return forge.Page[forge.PullRequest]{}, err
	}
	r.etag = q.ETag
	out := forge.Page[forge.PullRequest]{Items: []forge.PullRequest{}}
	res, err := c.paginate(ctx, r, maxPollPages, func(body []byte) (bool, error) {
		var items []ghPull
		if err := json.Unmarshal(body, &items); err != nil {
			return false, err
		}
		for _, it := range items {
			if it.UpdatedAt.Before(q.Since) {
				return false, nil
			}
			out.Items = append(out.Items, it.pull())
		}
		return true, nil
	})
	if err != nil {
		return forge.Page[forge.PullRequest]{}, err
	}
	out.ETag, out.NotModified, out.Truncated, out.Skipped = res.etag, res.notModified, res.truncated, res.skipped
	if out.NotModified {
		out.Items = nil
	}
	slices.Reverse(out.Items)
	// GitHub's order is by updated_at already; a stable sort only guards
	// against ties coming back in another order.
	slices.SortStableFunc(out.Items, func(a, b forge.PullRequest) int { return a.UpdatedAt.Compare(b.UpdatedAt) })
	return out, nil
}

// ListComments implements forge.Forge.
func (c *Client) ListComments(ctx context.Context, repo forge.Repo, q forge.PollQuery) (forge.Page[forge.Comment], error) {
	v := url.Values{"sort": {"updated"}, "direction": {"asc"}, "per_page": {strconv.Itoa(perPage)}}
	if !q.Since.IsZero() {
		v.Set("since", sinceParam(q.Since))
	}
	r, err := c.repoRequest(ctx, repo, permCommentsRead, http.MethodGet, repoPath(repo)+"/issues/comments?"+v.Encode(), nil)
	if err != nil {
		return forge.Page[forge.Comment]{}, err
	}
	r.etag = q.ETag
	out := forge.Page[forge.Comment]{Items: []forge.Comment{}}
	res, err := c.paginate(ctx, r, maxPollPages, func(body []byte) (bool, error) {
		var items []ghComment
		if err := json.Unmarshal(body, &items); err != nil {
			return false, err
		}
		for _, it := range items {
			out.Items = append(out.Items, it.comment(forge.Subject{}))
		}
		return true, nil
	})
	if err != nil {
		return forge.Page[forge.Comment]{}, err
	}
	out.ETag, out.NotModified, out.Truncated, out.Skipped = res.etag, res.notModified, res.truncated, res.skipped
	if out.NotModified {
		out.Items = nil
	}
	return out, nil
}

// ListOpenPulls implements forge.Forge.
func (c *Client) ListOpenPulls(ctx context.Context, repo forge.Repo) ([]forge.PullRequest, bool, error) {
	v := url.Values{"state": {"open"}, "sort": {"created"}, "direction": {"desc"}, "per_page": {strconv.Itoa(perPage)}}
	r, err := c.repoRequest(ctx, repo, permPullsRead, http.MethodGet, repoPath(repo)+"/pulls?"+v.Encode(), nil)
	if err != nil {
		return nil, false, err
	}
	out := []forge.PullRequest{}
	res, err := c.paginate(ctx, r, maxListPages, func(body []byte) (bool, error) {
		var items []ghPull
		if err := json.Unmarshal(body, &items); err != nil {
			return false, err
		}
		for _, it := range items {
			out = append(out, it.pull())
		}
		return true, nil
	})
	if err != nil {
		return nil, false, err
	}
	return out, res.truncated, nil
}

// ListOpenIssues implements forge.Forge. The issues listing includes pull
// requests, which count against the page cap but are dropped, so a
// repository with many open pull requests reaches the cap with fewer
// issues.
func (c *Client) ListOpenIssues(ctx context.Context, repo forge.Repo) ([]forge.Issue, bool, error) {
	v := url.Values{"state": {"open"}, "sort": {"created"}, "direction": {"desc"}, "per_page": {strconv.Itoa(perPage)}}
	r, err := c.repoRequest(ctx, repo, permIssuesRead, http.MethodGet, repoPath(repo)+"/issues?"+v.Encode(), nil)
	if err != nil {
		return nil, false, err
	}
	out := []forge.Issue{}
	res, err := c.paginate(ctx, r, maxListPages, func(body []byte) (bool, error) {
		var items []ghIssue
		if err := json.Unmarshal(body, &items); err != nil {
			return false, err
		}
		for _, it := range items {
			if !it.isPull() {
				out = append(out, it.issue())
			}
		}
		return true, nil
	})
	if err != nil {
		return nil, false, err
	}
	return out, res.truncated, nil
}
