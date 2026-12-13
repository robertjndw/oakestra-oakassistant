package fakeforge

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
)

// gitTimeout bounds every git command the fake runs itself.
const gitTimeout = time.Minute

// repoGit is one fake repository on disk: a bare repository that git
// clients fetch from over HTTP, and a working clone the control API
// commits in and pushes from.
type repoGit struct {
	bin  string
	bare string
	work string
}

// gitEnv keeps the user's and the system's git configuration out, so the
// fake behaves the same on every machine, and fixes identity and dates
// the commits need.
func gitEnv() []string {
	return append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C",
		"GIT_AUTHOR_NAME=OakAssistant fake", "GIT_AUTHOR_EMAIL=fake@oakassistant.invalid",
		"GIT_COMMITTER_NAME=OakAssistant fake", "GIT_COMMITTER_EMAIL=fake@oakassistant.invalid")
}

func runGit(ctx context.Context, bin, dir string, args ...string) (string, error) {
	out, err := runGitRaw(ctx, bin, dir, args...)
	return strings.TrimSpace(out), err
}

func runGitRaw(ctx context.Context, bin, dir string, args ...string) (string, error) {
	return runGitWith(ctx, bin, dir, nil, "", args...)
}

// runGitWith runs git with extra environment and stdin.
func runGitWith(ctx context.Context, bin, dir string, env []string, stdin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = append(gitEnv(), env...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out.String(), nil
}

func (g *repoGit) inWork(ctx context.Context, args ...string) (string, error) {
	return runGit(ctx, g.bin, g.work, args...)
}

// newRepoGit creates the bare repository root/<owner>/<name>.git and its
// working clone under work, with main as the default branch.
func newRepoGit(ctx context.Context, bin, root, work, owner, name string) (*repoGit, error) {
	g := &repoGit{bin: bin, bare: filepath.Join(root, owner, name+".git"), work: filepath.Join(work, owner, name)}
	for _, d := range []string{g.bare, g.work} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	if _, err := runGit(ctx, bin, g.bare, "init", "-q", "--bare", "-b", "main"); err != nil {
		return nil, err
	}
	// The runner fetches pull request heads by SHA, which GitHub serves;
	// stock git only serves advertised refs unless told otherwise.
	for _, kv := range [][2]string{{"uploadpack.allowAnySHA1InWant", "true"}, {"http.receivepack", "false"}} {
		if _, err := runGit(ctx, bin, g.bare, "config", kv[0], kv[1]); err != nil {
			return nil, err
		}
	}
	if _, err := g.inWork(ctx, "init", "-q", "-b", "main"); err != nil {
		return nil, err
	}
	if _, err := g.inWork(ctx, "remote", "add", "origin", g.bare); err != nil {
		return nil, err
	}
	return g, nil
}

// commit writes files (path to content; "" deletes) on branch, which is
// created from from when it does not exist, commits with msg and pushes
// the branch. It returns the new commit.
func (g *repoGit) commit(ctx context.Context, branch, from, msg string, files map[string]string) (string, error) {
	// Checked up front: a refused path halfway through would leave files
	// behind that the next commit's add -A picks up.
	for p := range files {
		if err := safeRelPath(p); err != nil {
			return "", err
		}
	}
	if _, err := g.inWork(ctx, "rev-parse", "--verify", "-q", "refs/heads/"+branch); err == nil {
		if _, err := g.inWork(ctx, "checkout", "-q", branch); err != nil {
			return "", err
		}
	} else if from == "" {
		if _, err := g.inWork(ctx, "checkout", "-q", "--orphan", branch); err != nil {
			return "", err
		}
	} else if _, err := g.inWork(ctx, "checkout", "-q", "-b", branch, from); err != nil {
		return "", err
	}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		abs := filepath.Join(g.work, filepath.FromSlash(p))
		if files[p] == "" {
			if err := os.Remove(abs); err != nil && !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(abs, []byte(files[p]), 0o644); err != nil {
			return "", err
		}
	}
	if _, err := g.inWork(ctx, "add", "-A"); err != nil {
		return "", err
	}
	if _, err := g.inWork(ctx, "commit", "-q", "--allow-empty", "-m", msg); err != nil {
		return "", err
	}
	if _, err := g.inWork(ctx, "push", "-q", "-f", "origin", branch); err != nil {
		return "", err
	}
	return g.inWork(ctx, "rev-parse", "HEAD")
}

// setRef points ref of the bare repository at sha, as GitHub keeps
// refs/pull/N/head.
func (g *repoGit) setRef(ctx context.Context, ref, sha string) error {
	_, err := runGit(ctx, g.bin, g.bare, "update-ref", ref, sha)
	return err
}

// commitTree makes c, a commit of the API fake's Git Data API, a real
// commit of the bare repository: the same files and modes, parents and
// message, built in an index of its own so the working clone is
// untouched. It returns the new commit's id, under which the API fake then
// stores c, so a runner can fetch by SHA exactly what the API reported.
// Blob ids agree already (the API fake hashes blobs the way git does);
// trees and commits do not, which is why the id comes from here.
func (g *repoGit) commitTree(ctx context.Context, c forgetest.GHCommit) (string, error) {
	index, err := os.CreateTemp("", "oas-fakeforge-index-")
	if err != nil {
		return "", err
	}
	name := index.Name()
	_ = index.Close()
	// git wants to create the index itself; an empty file is not one.
	_ = os.Remove(name)
	defer func() { _ = os.Remove(name) }()
	env := []string{"GIT_INDEX_FILE=" + name}
	git := func(stdin string, args ...string) (string, error) {
		out, err := runGitWith(ctx, g.bin, g.bare, env, stdin, args...)
		return strings.TrimSpace(out), err
	}
	var entries strings.Builder
	for _, p := range slices.Sorted(maps.Keys(c.Files)) {
		if err := safeRelPath(p); err != nil {
			return "", err
		}
		blob, err := git(c.Files[p], "hash-object", "-w", "--stdin")
		if err != nil {
			return "", err
		}
		mode := c.Modes[p]
		if mode == "" {
			mode = "100644"
		}
		fmt.Fprintf(&entries, "%s %s\t%s\n", mode, blob, p)
	}
	if _, err := git(entries.String(), "update-index", "--add", "--index-info"); err != nil {
		return "", err
	}
	tree, err := git("", "write-tree")
	if err != nil {
		return "", err
	}
	args := []string{"commit-tree", tree, "-m", c.Message}
	for _, p := range c.Parents {
		args = append(args, "-p", p)
	}
	return git("", args...)
}

func (g *repoGit) head(ctx context.Context, branch string) (string, error) {
	return runGit(ctx, g.bin, g.bare, "rev-parse", "refs/heads/"+branch)
}

// files returns the tracked files of rev with their contents.
func (g *repoGit) files(ctx context.Context, rev string) (map[string]string, error) {
	list, err := runGit(ctx, g.bin, g.bare, "ls-tree", "-r", "--name-only", rev)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for p := range strings.SplitSeq(list, "\n") {
		if p == "" {
			continue
		}
		c, err := runGitRaw(ctx, g.bin, g.bare, "show", rev+":"+p)
		if err != nil {
			return nil, err
		}
		out[p] = c
	}
	return out, nil
}

// pullFiles lists what a pull request changes the way GitHub's files
// listing does: against the merge base, one entry per file, the patch
// being the hunks without the file headers.
func (g *repoGit) pullFiles(ctx context.Context, base, head string) ([]forgetest.GHFile, error) {
	rng := base + "..." + head
	status, err := runGit(ctx, g.bin, g.bare, "diff", "--no-color", "--no-renames", "--name-status", rng)
	if err != nil {
		return nil, err
	}
	nums, err := runGit(ctx, g.bin, g.bare, "diff", "--no-color", "--no-renames", "--numstat", rng)
	if err != nil {
		return nil, err
	}
	counts := map[string][2]int{}
	for l := range strings.SplitSeq(nums, "\n") {
		f := strings.SplitN(l, "\t", 3)
		if len(f) == 3 {
			a, _ := strconv.Atoi(f[0])
			d, _ := strconv.Atoi(f[1])
			counts[f[2]] = [2]int{a, d}
		}
	}
	var out []forgetest.GHFile
	for l := range strings.SplitSeq(status, "\n") {
		code, path, ok := strings.Cut(l, "\t")
		if !ok {
			continue
		}
		st := map[string]string{"A": "added", "D": "removed"}[code[:1]]
		if st == "" {
			st = "modified"
		}
		patch, err := runGit(ctx, g.bin, g.bare, "diff", "--no-color", "--no-renames", rng, "--", path)
		if err != nil {
			return nil, err
		}
		if i := strings.Index(patch, "\n@@"); i >= 0 {
			patch = patch[i+1:]
		}
		c := counts[path]
		out = append(out, forgetest.GHFile{Filename: path, Status: st, Additions: c[0], Deletions: c[1], Patch: patch})
	}
	return out, nil
}

func safeRelPath(p string) error {
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(p)))
	if p == "" || filepath.IsAbs(p) || clean != p || clean == ".git" || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, ".git/") || clean == ".." {
		return fmt.Errorf("path %q must be a clean relative path outside .git", p)
	}
	return nil
}

// gitHTTP serves git's smart HTTP protocol for the bare repositories under
// root through git http-backend. Like GitHub it wants an installation
// token as the Basic password (any user name, x-access-token by
// convention) whose grant reaches the repository with contents read, and
// it serves fetches only.
type gitHTTP struct {
	gh   *forgetest.GitHub
	root string
	cgi  *cgi.Handler
}

func newGitHTTP(gh *forgetest.GitHub, bin, root string) *gitHTTP {
	return &gitHTTP{gh: gh, root: root, cgi: &cgi.Handler{
		Path: bin,
		Args: []string{"http-backend"},
		Dir:  root,
		Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1",
			"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"},
		InheritEnv: []string{"PATH", "HOME", "TMPDIR"},
	}}
}

// repoOf returns "owner/name" of a smart HTTP path such as
// /owner/name.git/info/refs.
func repoOf(path string) (string, bool) {
	parts := strings.SplitN(strings.TrimPrefix(path, "/"), "/", 3)
	if len(parts) < 3 || !strings.HasSuffix(parts[1], ".git") || parts[0] == "" || parts[1] == ".git" {
		return "", false
	}
	return parts[0] + "/" + strings.TrimSuffix(parts[1], ".git"), true
}

func (h *gitHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	full, ok := repoOf(r.URL.Path)
	if !ok || strings.Contains(r.URL.Path, "..") {
		http.NotFound(w, r)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/git-receive-pack") || r.URL.Query().Get("service") == "git-receive-pack" {
		http.Error(w, "this fake serves fetches only", http.StatusForbidden)
		return
	}
	token := basicPassword(r.Header.Get("Authorization"))
	if token == "" {
		w.Header().Set("WWW-Authenticate", `Basic realm="GitHub"`)
		http.Error(w, "Authentication required", http.StatusUnauthorized)
		return
	}
	if !h.gh.TokenCan(token, full, "contents", "read") {
		// GitHub does not tell a wrong token from a repository the token
		// cannot see.
		http.Error(w, "Repository not found.", http.StatusNotFound)
		return
	}
	if _, err := os.Stat(filepath.Join(h.root, filepath.FromSlash(full)+".git")); err != nil {
		http.Error(w, "Repository not found.", http.StatusNotFound)
		return
	}
	h.cgi.ServeHTTP(w, r)
}

func basicPassword(h string) string {
	raw, ok := strings.CutPrefix(h, "Basic ")
	if !ok {
		return ""
	}
	dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	_, pass, _ := strings.Cut(string(dec), ":")
	return pass
}
