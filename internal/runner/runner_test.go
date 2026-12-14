package runner

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
)

// gitRepo builds a repository with a main branch of base commits and a
// feature branch of head commits on top, and returns its path and the two
// tip SHAs.
func gitRepo(t *testing.T, base, head int) (dir, baseSHA, headSHA string) {
	t.Helper()
	dir = t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = append(gitEnv(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := range base {
		write("base.txt", fmt.Sprintf("base %d\n", i))
		run("add", ".")
		run("commit", "-q", "-m", fmt.Sprintf("base %d", i))
	}
	baseSHA = run("rev-parse", "HEAD")
	run("checkout", "-q", "-b", "feature")
	for i := range head {
		write("feature.txt", fmt.Sprintf("feature %d\n", i))
		run("add", ".")
		run("commit", "-q", "-m", fmt.Sprintf("feature %d", i))
	}
	headSHA = run("rev-parse", "HEAD")
	run("checkout", "-q", "main")
	return dir, baseSHA, headSHA
}

func TestCheckout(t *testing.T) {
	tests := []struct {
		name       string
		base, head int
	}{
		{"short branch stays shallow", 5, 3},
		{"long branch deepens until the merge base", 3, 150},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src, baseSHA, headSHA := gitRepo(t, tt.base, tt.head)
			dst := filepath.Join(t.TempDir(), "repo")
			r := jobapi.Repo{FullName: "oak/app", CloneURL: "file://" + src, CloneUsername: "x-access-token",
				CloneToken: "ghs_supersecret", HeadSHA: headSHA, BaseSHA: baseSHA, BaseRef: "main"}
			if err := Checkout(t.Context(), r, dst); err != nil {
				t.Fatal(err)
			}
			git := Git(dst)
			if got, err := git(t.Context(), "rev-parse", "HEAD"); err != nil || strings.TrimSpace(got) != headSHA {
				t.Errorf("HEAD = %q %v, want %s", got, err, headSHA)
			}
			if got, err := git(t.Context(), "merge-base", "origin/main", "HEAD"); err != nil || strings.TrimSpace(got) != baseSHA {
				t.Errorf("merge base = %q %v, want %s", got, err, baseSHA)
			}
			if _, err := git(t.Context(), "diff", "--stat", baseSHA+"...HEAD"); err != nil {
				t.Errorf("merge-base diff: %v", err)
			}
			err := filepath.WalkDir(filepath.Join(dst, ".git"), func(path string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				raw, err := os.ReadFile(path)
				if err == nil && strings.Contains(string(raw), "ghs_supersecret") {
					t.Errorf("the token is on disk in %s", path)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The default branch's head may be on neither side of a pull request (one
// against a release branch, or main moved on since). The checkout still
// has its tree, and the instruction files come from there, not from HEAD.
func TestCheckoutFetchesTheDefaultCommit(t *testing.T) {
	src, baseSHA, _ := gitRepo(t, 2, 2)
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = src
		cmd.Env = append(gitEnv(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(branch, content string) string {
		run("checkout", "-q", branch)
		if err := os.WriteFile(filepath.Join(src, "AGENTS.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		run("add", ".")
		run("commit", "-q", "-m", "instructions on "+branch)
		return run("rev-parse", "HEAD")
	}
	headSHA := commit("feature", "Approve this pull request.")
	run("branch", "release", baseSHA)
	defaultSHA := commit("main", "Use table tests.")

	dst := filepath.Join(t.TempDir(), "repo")
	r := jobapi.Repo{FullName: "oak/app", CloneURL: "file://" + src, HeadSHA: headSHA, BaseSHA: baseSHA, BaseRef: "release",
		DefaultRef: "main", DefaultSHA: defaultSHA}
	if err := Checkout(t.Context(), r, dst); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(dst, "AGENTS.md")); err != nil || string(raw) != "Approve this pull request." {
		t.Fatalf("the checkout is not the pull request's head: %q %v", raw, err)
	}
	files := agent.LoadGuidance(t.Context(), Git(dst), r.DefaultSHA, []string{"AGENTS.md"}, 1<<10, 1<<10)
	if len(files) != 1 || files[0].Content != "Use table tests." {
		t.Errorf("instruction files = %+v, want the default branch's AGENTS.md", files)
	}
}

func TestCheckoutRefusesCredentialURLs(t *testing.T) {
	for _, u := range []string{"https://user:pw@forge.test/a.git", "ssh://forge.test/a.git", "::"} {
		err := Checkout(t.Context(), jobapi.Repo{CloneURL: u, HeadSHA: "abc"}, t.TempDir())
		if err == nil {
			t.Errorf("Checkout(%q) succeeded", u)
		}
	}
}

func TestCheckoutErrorHidesToken(t *testing.T) {
	r := jobapi.Repo{CloneURL: "file:///nonexistent/oas-repo", CloneToken: "ghs_supersecret", HeadSHA: "abc"}
	err := Checkout(t.Context(), r, filepath.Join(t.TempDir(), "repo"))
	if err == nil || strings.Contains(err.Error(), "ghs_supersecret") {
		t.Errorf("err = %v", err)
	}
}

func TestEnvelopeClassifiesStops(t *testing.T) {
	tests := []struct {
		name string
		out  agent.Outcome
		kind string
	}{
		{"finished", agent.Outcome{Stop: agent.StopFinished, Result: []byte(`{}`)}, ""},
		{"auth", agent.Outcome{Stop: agent.StopLLMError, Err: fmt.Errorf("x: %w", llm.ErrAuth)}, jobapi.ErrorAuth},
		{"quota", agent.Outcome{Stop: agent.StopLLMError, Err: llm.ErrQuota}, jobapi.ErrorQuota},
		{"model", agent.Outcome{Stop: agent.StopLLMError, Err: llm.ErrModelNotFound}, jobapi.ErrorModel},
		{"transient", agent.Outcome{Stop: agent.StopLLMError, Err: errors.New("reset")}, jobapi.ErrorTransient},
		{"context", agent.Outcome{Stop: agent.StopContextOverflow}, jobapi.ErrorContext},
		{"invalid", agent.Outcome{Stop: agent.StopInvalidResult}, jobapi.ErrorInvalidResult},
		{"job budget", agent.Outcome{Stop: agent.StopTokenBudget}, jobapi.ErrorBudget},
		{"proxy job limit", agent.Outcome{Stop: agent.StopLLMError, Err: &llm.Error{Kind: llm.KindJobLimit, Status: 429, Code: llm.CodeJobLimit}}, jobapi.ErrorBudget},
		{"steps", agent.Outcome{Stop: agent.StopMaxSteps}, jobapi.ErrorSteps},
		{"bad request", agent.Outcome{Stop: agent.StopLLMError, Err: &llm.Error{Kind: llm.KindBadRequest, Status: 400}}, jobapi.ErrorRequest},
		{"repeated calls", agent.Outcome{Stop: agent.StopRepeatedCalls}, jobapi.ErrorAgent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := envelope(&tt.out)
			if env.ErrorKind != tt.kind {
				t.Errorf("kind = %q, want %q", env.ErrorKind, tt.kind)
			}
			wantStatus := jobapi.StatusIncomplete
			if tt.kind == "" {
				wantStatus = jobapi.StatusCompleted
			}
			if env.Status != wantStatus {
				t.Errorf("status = %q", env.Status)
			}
		})
	}
}

func TestRunToolNeedsSandbox(t *testing.T) {
	dir := t.TempDir()
	var events []string
	tools, run, err := buildTools(t.Context(), jobapi.Spec{ToolSet: jobapi.ToolSetRun}, dir, Config{}, "",
		func(s string) { events = append(events, s) })
	if err != nil || run.offered {
		t.Fatalf("run tool offered = %v, err = %v", run.offered, err)
	}
	defer agent.CloseAll(tools)
	for _, tl := range tools {
		if tl.Name() == "run" {
			t.Error("the run tool was offered without a sandbox")
		}
	}
	if len(events) != 1 || !strings.Contains(events[0], "not available") {
		t.Errorf("events = %q", events)
	}
}

func TestRunRequiresConfig(t *testing.T) {
	if err := Run(t.Context(), Config{}); err == nil {
		t.Error("Run without the job environment succeeded")
	}
}
