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
	"time"
	"unicode"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// GetIssue implements forge.Forge. A pull request number answers
// ErrNotFound: on GitHub every pull request is also an issue, which other
// forges do not share.
func (c *Client) GetIssue(ctx context.Context, repo forge.Repo, number int) (forge.Issue, error) {
	var is ghIssue
	if err := c.repoDo(ctx, repo, permIssuesRead, http.MethodGet, repoPath(repo)+"/issues/"+strconv.Itoa(number), nil, &is); err != nil {
		return forge.Issue{}, err
	}
	if is.isPull() {
		return forge.Issue{}, fmt.Errorf("github: #%d is a pull request: %w", number, forge.ErrNotFound)
	}
	return is.issue(), nil
}

// GetPull implements forge.Forge.
func (c *Client) GetPull(ctx context.Context, repo forge.Repo, number int) (forge.PullRequest, error) {
	var p ghPull
	if err := c.repoDo(ctx, repo, permPullsRead, http.MethodGet, repoPath(repo)+"/pulls/"+strconv.Itoa(number), nil, &p); err != nil {
		return forge.PullRequest{}, err
	}
	return p.pull(), nil
}

type ghFile struct {
	Filename         string `json:"filename"`
	PreviousFilename string `json:"previous_filename"`
	Status           string `json:"status"`
	Additions        int    `json:"additions"`
	Deletions        int    `json:"deletions"`
	Patch            string `json:"patch"`
}

func fileStatus(s string) forge.FileStatus {
	switch s {
	case "added":
		return forge.FileAdded
	case "removed":
		return forge.FileRemoved
	case "renamed":
		return forge.FileRenamed
	default: // modified, changed, copied, unchanged
		return forge.FileModified
	}
}

// GetPullDiff implements forge.Forge from the files listing, whose
// per-file patches are what inline comments must match.
func (c *Client) GetPullDiff(ctx context.Context, repo forge.Repo, number int) (forge.Diff, error) {
	r, err := c.repoRequest(ctx, repo, permPullsRead, http.MethodGet,
		repoPath(repo)+"/pulls/"+strconv.Itoa(number)+"/files?per_page="+strconv.Itoa(perPage), nil)
	if err != nil {
		return forge.Diff{}, err
	}
	d := forge.Diff{Files: []forge.FilePatch{}}
	res, err := c.paginate(ctx, r, maxFilePages, func(body []byte) (bool, error) {
		var files []ghFile
		if err := json.Unmarshal(body, &files); err != nil {
			return false, err
		}
		for _, f := range files {
			d.Files = append(d.Files, forge.FilePatch{Path: f.Filename, PreviousPath: f.PreviousFilename,
				Status: fileStatus(f.Status), Additions: f.Additions, Deletions: f.Deletions, Patch: f.Patch})
		}
		return true, nil
	})
	if err != nil {
		return forge.Diff{}, err
	}
	d.Truncated = res.truncated
	return d, nil
}

// listAll pages through a JSON array endpoint. Lists that hit the cap
// fail rather than return a partial list that would look complete.
func listAll[T any](ctx context.Context, c *Client, repo forge.Repo, p perms, path string) ([]T, error) {
	r, err := c.repoRequest(ctx, repo, p, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	out := []T{}
	res, err := c.paginate(ctx, r, maxListPages, func(body []byte) (bool, error) {
		var items []T
		if err := json.Unmarshal(body, &items); err != nil {
			return false, err
		}
		out = append(out, items...)
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	if res.truncated {
		return out, fmt.Errorf("github: %s has more than %d items", path, maxListPages*perPage)
	}
	return out, nil
}

// ListLabels implements forge.Forge.
func (c *Client) ListLabels(ctx context.Context, repo forge.Repo) ([]forge.Label, error) {
	ls, err := listAll[ghLabel](ctx, c, repo, permIssuesRead, repoPath(repo)+"/labels?per_page=100")
	if err != nil {
		return nil, err
	}
	out := make([]forge.Label, 0, len(ls))
	for _, l := range ls {
		out = append(out, forge.Label(l))
	}
	return out, nil
}

// issueTypesQuery reads a repository's issue types. The REST listing is
// per organization (GET /orgs/{org}/issue-types) and needs an
// organization permission the App does not ask for; the repository's
// GraphQL view works with the repository token every other read uses, and
// is empty for a repository a user owns.
const issueTypesQuery = `query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) { issueTypes(first: 100) { nodes { name description isEnabled } } }
}`

// ListIssueTypes implements forge.Forge.
func (c *Client) ListIssueTypes(ctx context.Context, repo forge.Repo) ([]forge.IssueType, error) {
	var out struct {
		Data struct {
			Repository *struct {
				IssueTypes *struct {
					Nodes []struct {
						Name        string `json:"name"`
						Description string `json:"description"`
						IsEnabled   bool   `json:"isEnabled"`
					} `json:"nodes"`
				} `json:"issueTypes"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	body := map[string]any{"query": issueTypesQuery, "variables": map[string]string{"owner": repo.Owner, "name": repo.Name}}
	if err := c.repoDo(ctx, repo, permIssuesRead, http.MethodPost, graphqlURL(c.api), body, &out); err != nil {
		return nil, err
	}
	if out.Data.Repository == nil || out.Data.Repository.IssueTypes == nil {
		// GraphQL answers 200 with errors. A server that predates issue
		// types does not know the field: that repository has none, and
		// issue types are never worth failing a job over.
		if len(out.Errors) > 0 {
			c.log.Debug("github: issue types unavailable", "repo", repo.String(), "error", truncate(out.Errors[0].Message, maxEchoed))
		}
		return []forge.IssueType{}, nil
	}
	types := []forge.IssueType{}
	for _, n := range out.Data.Repository.IssueTypes.Nodes {
		if n.IsEnabled && strings.TrimSpace(n.Name) != "" {
			types = append(types, forge.IssueType{Name: n.Name, Description: n.Description})
		}
	}
	return types, nil
}

// graphqlURL is the GraphQL endpoint next to the REST base:
// https://api.github.com/graphql, and <host>/api/graphql for GitHub
// Enterprise Server's <host>/api/v3.
func graphqlURL(api string) string {
	if base, ok := strings.CutSuffix(api, "/api/v3"); ok {
		return base + "/api/graphql"
	}
	return api + "/graphql"
}

// ListAssignableUsers implements forge.Forge.
func (c *Client) ListAssignableUsers(ctx context.Context, repo forge.Repo) ([]forge.User, error) {
	us, err := listAll[ghUser](ctx, c, repo, permIssuesRead, repoPath(repo)+"/assignees?per_page=100")
	if err != nil {
		return nil, err
	}
	out := make([]forge.User, 0, len(us))
	for _, u := range us {
		out = append(out, u.user())
	}
	return out, nil
}

// UserPermission implements forge.Forge. role_name carries the fine
// roles (maintain, triage); permission only the legacy admin/write/read.
func (c *Client) UserPermission(ctx context.Context, repo forge.Repo, login string) (forge.Permission, error) {
	var out struct {
		Permission string `json:"permission"`
		RoleName   string `json:"role_name"`
	}
	err := c.repoDo(ctx, repo, permMetadataRead, http.MethodGet,
		repoPath(repo)+"/collaborators/"+url.PathEscape(login)+"/permission", nil, &out)
	if errors.Is(err, forge.ErrNotFound) {
		return forge.PermissionNone, nil
	}
	if err != nil {
		return forge.PermissionNone, err
	}
	role := out.RoleName
	if role == "" {
		role = out.Permission
	}
	switch strings.ToLower(role) {
	case "admin":
		return forge.PermissionAdmin, nil
	case "maintain", "write":
		return forge.PermissionWrite, nil
	case "triage":
		return forge.PermissionTriage, nil
	case "read", "pull":
		return forge.PermissionRead, nil
	}
	// Custom organization roles report their base role in permission.
	switch strings.ToLower(out.Permission) {
	case "admin":
		return forge.PermissionAdmin, nil
	case "write":
		return forge.PermissionWrite, nil
	case "read":
		return forge.PermissionRead, nil
	}
	return forge.PermissionNone, nil
}

// maxRecentIssues caps ListRecentIssues at one page.
const maxRecentIssues = 100

// ListSubjectComments implements forge.Forge.
func (c *Client) ListSubjectComments(ctx context.Context, repo forge.Repo, s forge.Subject) ([]forge.Comment, error) {
	p := permIssuesRead
	if s.Pull {
		p = permPullsRead
	}
	cs, err := listAll[ghComment](ctx, c, repo, p, repoPath(repo)+"/issues/"+strconv.Itoa(s.Number)+"/comments?per_page=100")
	if err != nil {
		return nil, err
	}
	out := make([]forge.Comment, 0, len(cs))
	for _, x := range cs {
		out = append(out, x.comment(s))
	}
	return out, nil
}

// ListRecentIssues implements forge.Forge. The issues listing includes
// pull requests, so a page may hold fewer issues than limit; that is fine
// for a hint list and keeps it to one request.
func (c *Client) ListRecentIssues(ctx context.Context, repo forge.Repo, limit int) ([]forge.Issue, error) {
	limit = min(max(limit, 1), maxRecentIssues)
	v := url.Values{"state": {"open"}, "sort": {"created"}, "direction": {"desc"}, "per_page": {strconv.Itoa(limit)}}
	var items []ghIssue
	if err := c.repoDo(ctx, repo, permIssuesRead, http.MethodGet, repoPath(repo)+"/issues?"+v.Encode(), nil, &items); err != nil {
		return nil, err
	}
	out := make([]forge.Issue, 0, len(items))
	for _, it := range items {
		if !it.isPull() && len(out) < limit {
			out = append(out, it.issue())
		}
	}
	return out, nil
}

const (
	// maxSearchWords: GitHub allows at most five AND, OR and NOT
	// operators in a search, and n words joined with OR use n-1.
	maxSearchWords = 6
	// maxSearchWordLen keeps six words within the 256 characters GitHub
	// allows a query besides its qualifiers.
	maxSearchWordLen = 40
	// maxSearchResults keeps SearchIssues to one small page.
	maxSearchResults = 30
)

// searchWords turns free text words into plain search terms. Everything
// but letters, digits, '-', '_' and '.' separates terms, so no term can
// carry a qualifier (':'), a phrase (quotes) or a group; a leading '-'
// would exclude the term, and OR, AND and NOT would be operators.
func searchWords(words []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, w := range words {
		if strings.ContainsAny(w, `:"'`) {
			continue
		}
		parts := strings.FieldsFunc(w, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' && r != '.'
		})
		for _, p := range parts {
			p = strings.Trim(p, "-.")
			key := strings.ToLower(p)
			if p == "" || len(p) > maxSearchWordLen || seen[key] || key == "or" || key == "and" || key == "not" {
				continue
			}
			seen[key] = true
			out = append(out, p)
			if len(out) == maxSearchWords {
				return out
			}
		}
	}
	return out
}

// SearchIssues implements forge.Forge with the issue search, best match
// first. The search counts against its own, much smaller budget (30 a
// minute), so its limits are kept apart from the installation's other
// calls: a spent search budget must not stall polling and publishing.
func (c *Client) SearchIssues(ctx context.Context, repo forge.Repo, words []string, limit int) ([]forge.Issue, error) {
	terms := searchWords(words)
	if len(terms) == 0 {
		return nil, nil
	}
	limit = min(max(limit, 1), maxSearchResults)
	q := "repo:" + repo.Owner + "/" + repo.Name + " is:issue " + strings.Join(terms, " OR ")
	v := url.Values{"q": {q}, "per_page": {strconv.Itoa(limit)}}
	r, err := c.repoRequest(ctx, repo, permIssuesRead, http.MethodGet, "/search/issues?"+v.Encode(), nil)
	if err != nil {
		return nil, err
	}
	r.scope = searchScope(r.scope)
	var page struct {
		Items []ghIssue `json:"items"`
	}
	if _, err := c.do(ctx, r, &page); err != nil {
		return nil, err
	}
	out := make([]forge.Issue, 0, len(page.Items))
	for _, it := range page.Items {
		if !it.isPull() && len(out) < limit {
			out = append(out, it.issue())
		}
	}
	return out, nil
}

// searchScope is the rate limit bookkeeping key of an installation's
// searches; installation ids are positive and 0 is the App.
func searchScope(installation int64) int64 { return -installation }

// maxLabelEvents caps ListLabelEvents at one page.
const maxLabelEvents = 100

type ghIssueEvent struct {
	Event string  `json:"event"`
	Actor *ghUser `json:"actor"`
	Label *struct {
		Name string `json:"name"`
	} `json:"label"`
	Issue *struct {
		Number      int             `json:"number"`
		Title       string          `json:"title"`
		PullRequest json.RawMessage `json:"pull_request"`
	} `json:"issue"`
	CreatedAt time.Time `json:"created_at"`
}

// ListLabelEvents implements forge.Forge from the repository's issue
// events. The page holds every kind of event, on pull requests too, so it
// may yield fewer than limit label changes; that is fine for a hint list.
// A deleted account (no actor) keeps the event with an empty Actor.
func (c *Client) ListLabelEvents(ctx context.Context, repo forge.Repo, limit int) ([]forge.LabelEvent, error) {
	limit = min(max(limit, 1), maxLabelEvents)
	var items []ghIssueEvent
	if err := c.repoDo(ctx, repo, permIssuesRead, http.MethodGet,
		repoPath(repo)+"/issues/events?per_page="+strconv.Itoa(limit), nil, &items); err != nil {
		return nil, err
	}
	out := []forge.LabelEvent{}
	for _, it := range items {
		if (it.Event != "labeled" && it.Event != "unlabeled") || it.Label == nil || it.Issue == nil {
			continue
		}
		if pr := it.Issue.PullRequest; len(pr) > 0 && string(pr) != "null" {
			continue
		}
		ev := forge.LabelEvent{Issue: it.Issue.Number, Title: clipTitle(it.Issue.Title), Label: it.Label.Name,
			Added: it.Event == "labeled", At: it.CreatedAt}
		if it.Actor != nil {
			ev.Actor = it.Actor.Login
		}
		out = append(out, ev)
	}
	slices.SortStableFunc(out, func(a, b forge.LabelEvent) int { return b.At.Compare(a.At) })
	return out, nil
}

// IssueLabelEvents implements forge.Forge. The per-issue events carry no
// issue object, so the issue is read first: it supplies the title and
// answers ErrNotFound for a pull request like GetIssue does. One page of
// 100 events, oldest first; a busier issue loses its newest changes.
func (c *Client) IssueLabelEvents(ctx context.Context, repo forge.Repo, number int) ([]forge.LabelEvent, error) {
	is, err := c.GetIssue(ctx, repo, number)
	if err != nil {
		return nil, err
	}
	var items []ghIssueEvent
	if err := c.repoDo(ctx, repo, permIssuesRead, http.MethodGet,
		repoPath(repo)+"/issues/"+strconv.Itoa(number)+"/events?per_page="+strconv.Itoa(maxLabelEvents), nil, &items); err != nil {
		return nil, err
	}
	out := []forge.LabelEvent{}
	for _, it := range items {
		if (it.Event != "labeled" && it.Event != "unlabeled") || it.Label == nil {
			continue
		}
		ev := forge.LabelEvent{Issue: number, Title: is.Title, Label: it.Label.Name, Added: it.Event == "labeled", At: it.CreatedAt}
		if it.Actor != nil {
			ev.Actor = it.Actor.Login
		}
		out = append(out, ev)
	}
	return out, nil
}

// DefaultBranch implements forge.Forge: the repository names its default
// branch, the branch names its head commit.
func (c *Client) DefaultBranch(ctx context.Context, repo forge.Repo) (forge.Branch, error) {
	var meta struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := c.repoDo(ctx, repo, permMetadataRead, http.MethodGet, repoPath(repo), nil, &meta); err != nil {
		return forge.Branch{}, err
	}
	if meta.DefaultBranch == "" {
		return forge.Branch{}, fmt.Errorf("github: %s has no default branch: %w", repo, forge.ErrNotFound)
	}
	// Branch names may contain slashes, which GitHub expects unescaped.
	segs := strings.Split(meta.DefaultBranch, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	var br struct {
		Name   string `json:"name"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := c.repoDo(ctx, repo, permContentsRead, http.MethodGet, repoPath(repo)+"/branches/"+strings.Join(segs, "/"), nil, &br); err != nil {
		return forge.Branch{}, err
	}
	if br.Commit.SHA == "" {
		return forge.Branch{}, fmt.Errorf("github: branch %s has no head commit: %w", meta.DefaultBranch, forge.ErrNotFound)
	}
	return forge.Branch{Name: meta.DefaultBranch, SHA: br.Commit.SHA}, nil
}

// codeownersPaths are where GitHub looks, in its own order.
var codeownersPaths = []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"}

// Codeowners implements forge.Forge.
func (c *Client) Codeowners(ctx context.Context, repo forge.Repo) (string, error) {
	for _, p := range codeownersPaths {
		r, err := c.repoRequest(ctx, repo, permContentsRead, http.MethodGet, repoPath(repo)+"/contents/"+p, nil)
		if err != nil {
			return "", err
		}
		r.accept = "application/vnd.github.raw+json"
		resp, err := c.send(ctx, r)
		if errors.Is(err, forge.ErrNotFound) {
			continue
		}
		if err != nil {
			return "", err
		}
		return string(resp.body), nil
	}
	return "", nil
}

// webBase derives the web URL from the API base: api.github.com serves
// github.com, GitHub Enterprise serves the API under /api/v3 of its web
// host.
func webBase(api string) (string, error) {
	u, err := url.Parse(api)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("github: base URL %q is not a URL", api)
	}
	host := u.Host
	if h, ok := strings.CutPrefix(strings.ToLower(host), "api."); ok {
		host = h
	}
	path := strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/api/v3")
	return u.Scheme + "://" + host + path, nil
}

// CloneCredentials implements forge.Forge. GitHub wants a non-empty user
// name next to an installation token and documents x-access-token.
func (c *Client) CloneCredentials(ctx context.Context, repo forge.Repo, readOnly bool) (forge.CloneCredentials, error) {
	web, err := webBase(c.api)
	if err != nil {
		return forge.CloneCredentials{}, err
	}
	p := permContentsWrite
	if readOnly {
		p = permContentsRead
	}
	id, err := c.installationFor(ctx, repo.Owner)
	if err != nil {
		return forge.CloneCredentials{}, err
	}
	tok, err := c.mintToken(ctx, id, repo.Name, p)
	if err != nil {
		return forge.CloneCredentials{}, err
	}
	key := strconv.FormatInt(id, 10) + "|" + strings.ToLower(repo.Name) + "|" + p.key()
	c.mu.Lock()
	exp := c.tokens[key].expires
	c.mu.Unlock()
	return forge.CloneCredentials{URL: web + "/" + repo.Owner + "/" + repo.Name + ".git", Username: "x-access-token",
		Token: tok, ExpiresAt: exp}, nil
}

// Discover implements forge.Forge: installations from the App JWT, then
// each installation's repositories with a token that is not narrowed to a
// repository but only carries metadata read.
func (c *Client) Discover(ctx context.Context) (forge.Discovery, error) {
	c.mu.Lock()
	known := c.slug != ""
	c.mu.Unlock()
	if !known {
		// Only here to learn the slug for the install link; a failure
		// shows up in the calls below.
		_, _ = c.getApp(ctx)
	}
	inst, err := c.discoverInstallations(ctx)
	if err != nil {
		return forge.Discovery{}, err
	}
	d := forge.Discovery{Accounts: []string{}, Repositories: []forge.DiscoveredRepo{}}
	for login := range inst {
		d.Accounts = append(d.Accounts, login)
	}
	slices.Sort(d.Accounts)
	for _, login := range d.Accounts {
		id := inst[login]
		tok, err := c.mintToken(ctx, id, "", permMetadataRead)
		if err != nil {
			return forge.Discovery{}, fmt.Errorf("github: installation on %s: %w", login, err)
		}
		r := request{method: http.MethodGet, url: "/installation/repositories?per_page=100", auth: "Bearer " + tok, scope: id}
		res, err := c.paginate(ctx, r, maxListPages, func(body []byte) (bool, error) {
			var page struct {
				Repositories []struct {
					Name    string `json:"name"`
					Private bool   `json:"private"`
					Owner   ghUser `json:"owner"`
				} `json:"repositories"`
			}
			if err := json.Unmarshal(body, &page); err != nil {
				return false, err
			}
			for _, x := range page.Repositories {
				d.Repositories = append(d.Repositories, forge.DiscoveredRepo{
					Repo: forge.Repo{Owner: x.Owner.Login, Name: x.Name}, Private: x.Private})
			}
			return true, nil
		})
		if err != nil {
			return forge.Discovery{}, err
		}
		d.Truncated = d.Truncated || res.truncated
	}
	slices.SortFunc(d.Repositories, func(a, b forge.DiscoveredRepo) int {
		return strings.Compare(strings.ToLower(a.Repo.FullName()), strings.ToLower(b.Repo.FullName()))
	})
	return d, nil
}
