package runner

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// Fetch depths. The first fetch is shallow; if the merge base of head and
// base is not in it, the history is deepened, and as a last resort fetched
// whole. A merge-base diff needs the merge base, and git_blame and git_log
// are only as deep as the history: blame attributes older lines to the
// shallow boundary commit, which is acceptable for review context. A
// partial clone (--filter=blob:none) would fetch everything lazily, but
// lazily means later, after the token is gone, so it is not used.
const (
	initialDepth = 100
	deepenBy     = 500
	gitTimeout   = 10 * time.Minute
)

// gitEnv is the environment of every git process the runner starts: no
// user or system configuration, no prompts, no hooks from templates.
func gitEnv() []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		// Harden points TMPDIR at a runner-owned directory; /tmp itself is
		// writable by the sandbox user, who must not be able to plant a
		// .gitconfig in git's HOME.
		"HOME=" + os.TempDir(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=/bin/false",
		"SSH_ASKPASS=/bin/false",
		"LC_ALL=C",
	}
}

// authEnv passes the clone token as an HTTP header through git's
// environment-provided configuration (GIT_CONFIG_COUNT), so it exists only
// in the environment of the fetch processes: never in the URL, never in
// .git/config, never on disk. The user name is the forge's (its adapter
// sets CloneCredentials.Username, which the server forwards): each forge
// expects another one beside a token, so the runner has no default.
func authEnv(r jobapi.Repo) []string {
	if r.CloneToken == "" {
		return nil
	}
	cred := base64.StdEncoding.EncodeToString([]byte(r.CloneUsername + ":" + r.CloneToken))
	return []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.extraHeader", "GIT_CONFIG_VALUE_0=Authorization: Basic " + cred}
}

type gitRunner struct {
	dir    string
	secret string
}

func (g gitRunner) run(ctx context.Context, extraEnv []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	full := append([]string{"-c", "safe.directory=" + g.dir, "-c", "core.hooksPath=/dev/null", "-c", "protocol.version=2"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = g.dir
	cmd.Env = append(gitEnv(), extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if g.secret != "" {
			msg = strings.ReplaceAll(msg, g.secret, "***")
		}
		if len(msg) > 400 {
			msg = msg[:400]
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return stdout.String(), nil
}

// Checkout clones r into dir at r.HeadSHA (or the default ref when there
// is no head) with r.BaseRef, r.BaseSHA and r.DefaultSHA fetched as well. The token is
// only in the fetch processes' environment; the caller should drop it
// afterwards.
func Checkout(ctx context.Context, r jobapi.Repo, dir string) error {
	u, err := url.Parse(r.CloneURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "file") || u.User != nil {
		return errors.New("the clone URL must be an http(s) URL without credentials")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	g := gitRunner{dir: dir, secret: r.CloneToken}
	if _, err := g.run(ctx, nil, "init", "-q"); err != nil {
		return err
	}
	if _, err := g.run(ctx, nil, "remote", "add", "origin", r.CloneURL); err != nil {
		return err
	}
	var specs []string
	checkout := r.HeadSHA
	if r.HeadSHA != "" {
		specs = append(specs, r.HeadSHA)
	}
	if r.BaseRef != "" {
		specs = append(specs, "+refs/heads/"+r.BaseRef+":refs/remotes/origin/"+r.BaseRef)
	}
	if r.BaseSHA != "" {
		specs = append(specs, r.BaseSHA)
	}
	// The instruction files are read from this commit's tree, which may be
	// on neither side of a pull request.
	if r.DefaultSHA != "" && r.DefaultSHA != r.HeadSHA && r.DefaultSHA != r.BaseSHA {
		specs = append(specs, r.DefaultSHA)
	}
	if r.HeadSHA == "" {
		ref := r.DefaultRef
		if ref == "" {
			ref = "HEAD"
			specs = append(specs, "+HEAD:refs/remotes/origin/HEAD")
		} else {
			specs = append(specs, "+refs/heads/"+ref+":refs/remotes/origin/"+ref)
		}
		checkout = "refs/remotes/origin/" + ref
	}
	for _, s := range specs {
		if strings.HasPrefix(s, "-") {
			return fmt.Errorf("refusing ref %q", s)
		}
	}
	auth := authEnv(r)
	fetch := func(extra ...string) error {
		// Every deepening fetch adds a pack, so enough of them make fetch
		// start gc in the background, detached and still writing to .git
		// while the job (or a test's cleanup) goes on. The checkout is thrown
		// away after the job, so it never needs one.
		args := append([]string{"fetch", "-q", "--no-tags", "--no-recurse-submodules", "--no-auto-gc", "--no-auto-maintenance"}, extra...)
		_, err := g.run(ctx, auth, append(append(args, "origin"), specs...)...)
		return err
	}
	if err := fetch(fmt.Sprintf("--depth=%d", initialDepth)); err != nil {
		return err
	}
	base := r.BaseSHA
	if base == "" && r.BaseRef != "" {
		base = "refs/remotes/origin/" + r.BaseRef
	}
	if r.HeadSHA != "" && base != "" {
		if !g.hasMergeBase(ctx, base, r.HeadSHA) {
			if err := fetch(fmt.Sprintf("--deepen=%d", deepenBy)); err != nil {
				return err
			}
		}
		if !g.hasMergeBase(ctx, base, r.HeadSHA) {
			if err := fetch("--unshallow"); err != nil {
				return err
			}
		}
	}
	if _, err := g.run(ctx, nil, "-c", "advice.detachedHead=false", "checkout", "-q", "--detach", checkout); err != nil {
		return err
	}
	return assertNoSecret(dir, r.CloneToken)
}

func (g gitRunner) hasMergeBase(ctx context.Context, a, b string) bool {
	_, err := g.run(ctx, nil, "merge-base", a, b)
	return err == nil
}

// assertNoSecret refuses a checkout whose git configuration contains the
// token, which would make it readable by every tool and command later.
func assertNoSecret(dir, token string) error {
	if token == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, ".git", "config"))
	if err != nil {
		return err
	}
	if bytes.Contains(raw, []byte(token)) {
		return errors.New("the clone token ended up in .git/config")
	}
	return nil
}

// Git returns the read-only git function featurekit prompts use.
func Git(dir string) func(ctx context.Context, args ...string) (string, error) {
	g := gitRunner{dir: dir}
	return func(ctx context.Context, args ...string) (string, error) {
		return g.run(ctx, []string{"GIT_OPTIONAL_LOCKS=0"}, append([]string{"--no-pager"}, args...)...)
	}
}
