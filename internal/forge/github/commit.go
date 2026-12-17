package github

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// branchPath escapes each segment of a branch name; GitHub expects the
// slashes of names like "oakassistant/issue-7" unescaped.
func branchPath(name string) string {
	segs := strings.Split(name, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

type ghBranch struct {
	Name   string `json:"name"`
	Commit struct {
		SHA string `json:"sha"`
	} `json:"commit"`
}

// GetBranch implements forge.Forge.
func (c *Client) GetBranch(ctx context.Context, repo forge.Repo, name string) (forge.Branch, error) {
	if err := forge.ValidBranchName(name); err != nil {
		return forge.Branch{}, err
	}
	var br ghBranch
	if err := c.repoDo(ctx, repo, permContentsRead, http.MethodGet, repoPath(repo)+"/branches/"+branchPath(name), nil, &br); err != nil {
		return forge.Branch{}, err
	}
	if br.Commit.SHA == "" {
		return forge.Branch{}, fmt.Errorf("github: branch %s has no head commit: %w", name, forge.ErrNotFound)
	}
	return forge.Branch{Name: name, SHA: br.Commit.SHA}, nil
}

// errNoContentsWrite is CommitFiles on an installation that has not
// accepted Contents: Read and write. It wraps only ErrForbidden: the 422
// GitHub answers the token request with is not the caller's mistake.
var errNoContentsWrite = fmt.Errorf("github: the App's installation lacks the Contents: Read and write permission that fixing issues needs: %w", forge.ErrForbidden)

// CommitFiles implements forge.Forge with the Git Data API: a blob per
// file, a tree on top of the parent's, a commit, then the ref. It is the
// only call that mints a contents:write token. The branch is read before
// any object is made, so a branch that moved fails early; between that
// read and the ref update GitHub's own fast-forward check (force false)
// keeps the update from dropping anyone's commits.
func (c *Client) CommitFiles(ctx context.Context, repo forge.Repo, nc forge.NewCommit) (string, error) {
	if err := nc.Validate(); err != nil {
		return "", err
	}
	var meta struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := c.repoDo(ctx, repo, permMetadataRead, http.MethodGet, repoPath(repo), nil, &meta); err != nil {
		return "", err
	}
	if meta.DefaultBranch == "" || nc.Branch == meta.DefaultBranch {
		return "", fmt.Errorf("github: refusing to commit to the default branch %q: %w", meta.DefaultBranch, forge.ErrInvalid)
	}
	w, err := c.writeRequester(ctx, repo)
	if err != nil {
		return "", err
	}
	base := repoPath(repo)

	exists := true
	var br ghBranch
	err = w(ctx, http.MethodGet, base+"/branches/"+branchPath(nc.Branch), nil, &br)
	switch {
	case errors.Is(err, forge.ErrNotFound):
		exists = false
	case err != nil:
		return "", err
	case br.Commit.SHA != nc.ParentSHA:
		return "", fmt.Errorf("github: branch %s is at %s, not at the expected %s: %w", nc.Branch, short(br.Commit.SHA), short(nc.ParentSHA), forge.ErrConflict)
	}

	var parent struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if err := w(ctx, http.MethodGet, base+"/git/commits/"+nc.ParentSHA, nil, &parent); err != nil {
		return "", err
	}
	if parent.Tree.SHA == "" {
		return "", fmt.Errorf("github: commit %s has no tree: %w", short(nc.ParentSHA), forge.ErrNotFound)
	}

	// A deleted path is a tree entry with a null sha; a pointer without
	// omitempty marshals as exactly that.
	type entry struct {
		Path string  `json:"path"`
		Mode string  `json:"mode"`
		Type string  `json:"type"`
		SHA  *string `json:"sha"`
	}
	tree := make([]entry, 0, len(nc.Files))
	for _, f := range nc.Files {
		if f.Deleted {
			tree = append(tree, entry{Path: f.Path, Mode: forge.ModeFile, Type: "blob"})
			continue
		}
		var blob struct {
			SHA string `json:"sha"`
		}
		err := w(ctx, http.MethodPost, base+"/git/blobs",
			map[string]string{"content": base64.StdEncoding.EncodeToString(f.Content), "encoding": "base64"}, &blob)
		if err != nil {
			return "", err
		}
		tree = append(tree, entry{Path: f.Path, Mode: f.Mode, Type: "blob", SHA: &blob.SHA})
	}
	var newTree struct {
		SHA string `json:"sha"`
	}
	if err := w(ctx, http.MethodPost, base+"/git/trees", map[string]any{"base_tree": parent.Tree.SHA, "tree": tree}, &newTree); err != nil {
		return "", err
	}
	var commit struct {
		SHA string `json:"sha"`
	}
	err = w(ctx, http.MethodPost, base+"/git/commits",
		map[string]any{"message": nc.Message, "tree": newTree.SHA, "parents": []string{nc.ParentSHA}}, &commit)
	if err != nil {
		return "", err
	}
	if commit.SHA == "" {
		return "", errors.New("github: the new commit came back without an id")
	}

	if nc.Created != nil {
		if err := nc.Created(ctx, commit.SHA); err != nil {
			return "", err
		}
	}

	if exists {
		err = w(ctx, http.MethodPatch, base+"/git/refs/heads/"+branchPath(nc.Branch), map[string]any{"sha": commit.SHA, "force": false}, nil)
	} else {
		err = w(ctx, http.MethodPost, base+"/git/refs", map[string]string{"ref": "refs/heads/" + nc.Branch, "sha": commit.SHA}, nil)
	}
	// GitHub answers 422 both for an update that is not a fast-forward and
	// for a ref someone created since the branch was read.
	if statusOf(err) == http.StatusUnprocessableEntity {
		return "", fmt.Errorf("github: branch %s moved while the commit was made: %w", nc.Branch, forge.ErrConflict)
	}
	if err != nil {
		return "", err
	}
	return commit.SHA, nil
}

// writeRequester mints the contents:write token for repo and returns a
// function that sends requests with it. GitHub refuses the token with 422
// both for a permission the installation has not accepted and for a
// repository it cannot reach; a read token for the same repository tells
// the two apart.
func (c *Client) writeRequester(ctx context.Context, repo forge.Repo) (func(ctx context.Context, method, path string, body, out any) error, error) {
	tok, id, err := c.repoToken(ctx, repo, permContentsWrite)
	if statusOf(err) == http.StatusUnprocessableEntity {
		if _, _, rerr := c.repoToken(ctx, repo, permContentsRead); rerr == nil {
			return nil, errNoContentsWrite
		}
	}
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, method, path string, body, out any) error {
		_, err := c.do(ctx, request{method: method, url: path, auth: "Bearer " + tok, scope: id, body: body}, out)
		return err
	}, nil
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// OpenPull implements forge.Forge. The open pull requests from the head
// branch are looked up first, so a retried publish returns the one it
// opened; a 422 on creation (one was opened in between) looks again.
func (c *Client) OpenPull(ctx context.Context, repo forge.Repo, p forge.NewPull) (forge.PullRequest, error) {
	if err := forge.ValidBranchName(p.Head); err != nil {
		return forge.PullRequest{}, err
	}
	if err := forge.ValidBranchName(p.Base); err != nil {
		return forge.PullRequest{}, err
	}
	if p.Head == p.Base || strings.TrimSpace(p.Title) == "" {
		return forge.PullRequest{}, fmt.Errorf("github: pull request needs a title and two different branches: %w", forge.ErrInvalid)
	}
	if pr, ok, err := c.findPull(ctx, repo, p); err != nil || ok {
		return pr, err
	}
	var out ghPull
	body := map[string]any{"title": p.Title, "body": p.Body, "head": p.Head, "base": p.Base, "draft": p.Draft}
	err := c.repoDo(ctx, repo, permPullsWrite, http.MethodPost, repoPath(repo)+"/pulls", body, &out)
	if statusOf(err) == http.StatusUnprocessableEntity {
		if pr, ok, ferr := c.findPull(ctx, repo, p); ferr == nil && ok {
			return pr, nil
		}
	}
	if err != nil {
		return forge.PullRequest{}, err
	}
	return out.pull(), nil
}

func (c *Client) findPull(ctx context.Context, repo forge.Repo, p forge.NewPull) (forge.PullRequest, bool, error) {
	v := url.Values{"state": {"open"}, "head": {repo.Owner + ":" + p.Head}, "base": {p.Base}, "per_page": {"10"}}
	var items []ghPull
	if err := c.repoDo(ctx, repo, permPullsRead, http.MethodGet, repoPath(repo)+"/pulls?"+v.Encode(), nil, &items); err != nil {
		return forge.PullRequest{}, false, err
	}
	for _, it := range items {
		if pr := it.pull(); pr.HeadRef == p.Head && pr.BaseRef == p.Base && !pr.IsFork {
			return pr, true, nil
		}
	}
	return forge.PullRequest{}, false, nil
}

// RequestReviewers implements forge.Forge. GitHub refuses the whole
// request with 422 when one login cannot be asked (not a collaborator, the
// author), so after a 422 each login is asked on its own and the refused
// ones are skipped.
func (c *Client) RequestReviewers(ctx context.Context, repo forge.Repo, number int, logins []string) error {
	if len(logins) == 0 {
		return nil
	}
	path := repoPath(repo) + "/pulls/" + strconv.Itoa(number) + "/requested_reviewers"
	err := c.repoDo(ctx, repo, permPullsWrite, http.MethodPost, path, map[string][]string{"reviewers": logins}, nil)
	if statusOf(err) != http.StatusUnprocessableEntity || len(logins) == 1 {
		if statusOf(err) == http.StatusUnprocessableEntity {
			return nil
		}
		return err
	}
	for _, l := range logins {
		err := c.repoDo(ctx, repo, permPullsWrite, http.MethodPost, path, map[string][]string{"reviewers": {l}}, nil)
		if err != nil && statusOf(err) != http.StatusUnprocessableEntity {
			return err
		}
	}
	return nil
}
