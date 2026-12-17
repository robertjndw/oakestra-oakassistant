package e2e

// Helpers shared by the workflow flow tests: the local git repository, the
// fake forge that clones from it, the fixed model endpoints and the scripted
// results. They import nothing of the removed features.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
)

const secretKey = "sk-e2e-endpoint-key"

var repoA = forge.Repo{Owner: "oak", Name: "app"}

// localForge is the fake forge with clone credentials that point at a
// local repository, so the runner's real checkout code runs.
type localForge struct {
	*forgetest.Fake
	cloneURL string
}

func (f localForge) CloneCredentials(ctx context.Context, r forge.Repo, readOnly bool) (forge.CloneCredentials, error) {
	c, err := f.Fake.CloneCredentials(ctx, r, readOnly)
	c.URL = f.cloneURL
	return c, err
}

// localDriver is the fake's driver handing out the forge that clones from
// the local repository.
type localDriver struct {
	forge.Driver
	f forge.Forge
	// byName hands out another forge for the connection of that name, so a
	// test can put a repository on a second connection.
	byName map[string]forge.Forge
}

func (d localDriver) New(c forge.Connection, _ []byte, _ forge.Settings) (forge.Forge, error) {
	if fg, ok := d.byName[c.Name]; ok {
		return fg, nil
	}
	return d.f, nil
}

// fixedLLM resolves every job to the fake LLM, and hands out the decision
// model judge on the same server when it is set.
type fixedLLM struct{ base, judge string }

func (r fixedLLM) Resolve(context.Context, string, string, string) (llm.Resolved, error) {
	cfg := llm.Config{BaseURL: r.base, APIKey: secretKey, Model: "review-model"}
	return llm.Resolved{Config: cfg, Model: "review-model", EndpointID: "ep1"}, nil
}

func (r fixedLLM) ResolveDecision(ctx context.Context) (*llm.DecisionTarget, error) {
	if r.judge == "" {
		return nil, nil
	}
	return r.DecisionTargetFor(ctx, "ep1", r.judge)
}

func (r fixedLLM) DecisionTargetFor(_ context.Context, endpointID, model string) (*llm.DecisionTarget, error) {
	if r.judge == "" || endpointID != "ep1" {
		return nil, llm.ErrNoDecisionModel
	}
	return &llm.DecisionTarget{Config: llm.Config{BaseURL: r.base, APIKey: secretKey, Model: model}, Model: model,
		API: llm.DecisionAPISystemOne, EndpointID: "ep1"}, nil
}

// runGit runs git in dir with stdin and the user's configuration kept out.
func runGit(ctx context.Context, dir, stdin string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x")
	cmd.Env = append(cmd.Env, env...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %w\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

// gitRepo creates a repository whose main branch has main.go with one line
// and whose feature branch adds two functions to it.
func gitRepo(t *testing.T) (dir, base, head string) {
	t.Helper()
	dir = t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := runGit(t.Context(), dir, "", nil, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	write := func(content string) {
		if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	write("package main\n")
	git("add", ".")
	git("commit", "-q", "-m", "init")
	base = git("rev-parse", "HEAD")
	git("checkout", "-q", "-b", "feature")
	write("package main\nfunc a() {}\nfunc b() {}\n")
	git("commit", "-q", "-am", "add functions")
	head = git("rev-parse", "HEAD")
	git("checkout", "-q", "main")
	return dir, base, head
}

// commitInRepo makes c a real commit in the repository at dir, with the
// same parent and the files it changes, points c.Branch at it and returns
// its id. The index lives in scratch, so the repository's own checkout is
// untouched.
func commitInRepo(ctx context.Context, dir, scratch string, c forgetest.FakeCommit) (string, error) {
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(scratch, "index")}
	git := func(stdin string, args ...string) (string, error) { return runGit(ctx, dir, stdin, env, args...) }
	if _, err := git("", "read-tree", c.Parent); err != nil {
		return "", err
	}
	for _, f := range c.Changed {
		if f.Deleted {
			if _, err := git("", "update-index", "--force-remove", "--", f.Path); err != nil {
				return "", err
			}
			continue
		}
		blob, err := git(string(f.Content), "hash-object", "-w", "--stdin")
		if err != nil {
			return "", err
		}
		if _, err := git("", "update-index", "--add", "--cacheinfo", f.Mode+","+blob+","+f.Path); err != nil {
			return "", err
		}
	}
	tree, err := git("", "write-tree")
	if err != nil {
		return "", err
	}
	sha, err := git("", "commit-tree", tree, "-p", c.Parent, "-m", c.Message)
	if err != nil {
		return "", err
	}
	_, err = git("", "update-ref", "refs/heads/"+c.Branch, sha)
	return sha, err
}

// hasEvent reports whether one of msgs contains sub.
func hasEvent(msgs []string, sub string) bool {
	for _, m := range msgs {
		if strings.Contains(m, sub) {
			return true
		}
	}
	return false
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

const triageResult = `{"type":"bug","confidence":0.9,"labels":["bug","invented"],"duplicates":[],
	"suspected_area":["main.go"],"assignee_candidates":[{"login":"alice","reason":"recent_author","detail":"wrote main.go"},
	{"login":"mallory","reason":"other","detail":""}],"missing_information":["The Go version"],
	"summary":"main.go panics on start; @alice knows it."}`

const enrichResult = `{"restatement":"Starting the program panics.","missing_information":["The command line"],
	"suspected_files":[{"path":"main.go","reason":"the only file"}],"suspected_commits":[],
	"reproduction_recipe":"1. go run .","severity":"high","confidence":0.6,
	"reproduction":{"verdict":"reproduced","commands":["go run ."],"log":"panic","notes":""}}`

const (
	fixHandle  = "oak-helper"
	fixMarker  = "oakassistant:fix_issue"
	fixBranch1 = "oakassistant/issue-1"
)
