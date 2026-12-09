package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const (
	maxGitOutput = 64 << 10
	gitTimeout   = time.Minute
	defaultLog   = 20
	maxLog       = 100
	defaultBlame = 200
)

// refPattern admits branch names, tags, shas and the usual revision
// operators. A leading "-" is excluded so a ref can never become an option.
var refPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/@^~{}+-]*$`)

func checkRef(field, ref string) error {
	if ref == "" {
		return argErrorf("missing required argument %q", field)
	}
	if len(ref) > 200 || !refPattern.MatchString(ref) || strings.Contains(ref, "..") {
		return argErrorf("%q is not a valid ref for %s; use a branch, tag, commit sha or HEAD~N", ref, field)
	}
	return nil
}

// runGit runs a read-only git command in the checkout. User and system git
// configuration are ignored so neither a job container's environment nor a
// hostile repository setting can change what the command does.
func runGit(ctx context.Context, root Root, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	full := append([]string{"-c", "safe.directory=" + root.Dir(), "--no-pager"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = root.Dir()
	cmd.Env = append(ScrubEnv(os.Environ(), nil),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_OPTIONAL_LOCKS=0", "GIT_LITERAL_PATHSPECS=1", "LC_ALL=C")
	out := newHeadTail(maxGitOutput*2/3, maxGitOutput/3)
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = out, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("git %s: %w", args[0], ctx.Err())
		}
		if _, ok := errors.AsType[*exec.ExitError](err); ok {
			return "", fmt.Errorf("git %s failed: %s", args[0], preview(stderr.String(), 400))
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return out.String(), nil
}

type gitDiffArgs struct {
	Base      string    `json:"base"`
	Head      string    `json:"head"`
	Path      string    `json:"path"`
	StatOnly  flexBool  `json:"stat_only"`
	MergeBase *flexBool `json:"merge_base"`
}

func gitDiffTool(root Root) Tool {
	return newTool("git_diff",
		fmt.Sprintf("Show the diff between two refs (branch, tag, sha), optionally limited to one path. By default it compares head "+
			"with its merge base with base, which is what a pull request changes. stat_only returns just the changed files. "+
			"Output is capped at %d KiB.", maxGitOutput>>10),
		`{"type":"object","properties":{
			"base":{"type":"string","description":"Base ref, for example origin/main."},
			"head":{"type":"string","description":"Head ref, for example HEAD."},
			"path":{"type":"string","description":"Limit the diff to this path."},
			"stat_only":{"type":"boolean","description":"Only list changed files with line counts."},
			"merge_base":{"type":"boolean","description":"Diff against the merge base (default true); false compares the two refs directly."}},
		"required":["base","head"]}`,
		func(ctx context.Context, a gitDiffArgs) (string, error) {
			if err := checkRef("base", a.Base); err != nil {
				return "", err
			}
			if err := checkRef("head", a.Head); err != nil {
				return "", err
			}
			args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color"}
			if a.StatOnly {
				args = append(args, "--stat")
			}
			if a.MergeBase == nil || bool(*a.MergeBase) {
				args = append(args, a.Base+"..."+a.Head)
			} else {
				args = append(args, a.Base, a.Head)
			}
			if a.Path != "" {
				_, rel, err := root.Resolve(a.Path)
				if err != nil {
					return "", err
				}
				args = append(args, "--", rel)
			}
			out, err := runGit(ctx, root, args...)
			if err != nil {
				return "", err
			}
			if strings.TrimSpace(out) == "" {
				return "no differences", nil
			}
			return out, nil
		})
}

type gitLogArgs struct {
	Ref   string  `json:"ref"`
	Path  string  `json:"path"`
	Limit flexInt `json:"limit"`
}

func gitLogTool(root Root) Tool {
	return newTool("git_log",
		fmt.Sprintf("Show recent commits (short sha, date, author, subject), newest first, optionally only those touching a path. "+
			"Default limit %d, maximum %d.", defaultLog, maxLog),
		`{"type":"object","properties":{
			"ref":{"type":"string","description":"Start from this ref; defaults to HEAD."},
			"path":{"type":"string","description":"Only commits that touch this file or directory."},
			"limit":{"type":"integer","minimum":1,"maximum":100}}}`,
		func(ctx context.Context, a gitLogArgs) (string, error) {
			ref := a.Ref
			if ref == "" {
				ref = "HEAD"
			}
			if err := checkRef("ref", ref); err != nil {
				return "", err
			}
			limit := int(a.Limit)
			if limit <= 0 {
				limit = defaultLog
			}
			limit = min(limit, maxLog)
			args := []string{"log", "--no-color", "--date=short", "--format=%h %ad %an: %s", fmt.Sprintf("--max-count=%d", limit), ref}
			if a.Path != "" {
				_, rel, err := root.Resolve(a.Path)
				if err != nil {
					return "", err
				}
				args = append(args, "--", rel)
			}
			out, err := runGit(ctx, root, args...)
			if err != nil {
				return "", err
			}
			if strings.TrimSpace(out) == "" {
				return "no commits", nil
			}
			return out, nil
		})
}

type gitBlameArgs struct {
	Path      string  `json:"path"`
	StartLine flexInt `json:"start_line"`
	EndLine   flexInt `json:"end_line"`
	Ref       string  `json:"ref"`
}

func gitBlameTool(root Root) Tool {
	return newTool("git_blame",
		fmt.Sprintf("Show which commit and author last changed each line of a file in a line range (default the first %d lines).", defaultBlame),
		`{"type":"object","properties":{
			"path":{"type":"string","description":"File relative to the repository root."},
			"start_line":{"type":"integer","minimum":1},
			"end_line":{"type":"integer","minimum":1},
			"ref":{"type":"string","description":"Blame as of this ref; defaults to HEAD."}},
		"required":["path"]}`,
		func(ctx context.Context, a gitBlameArgs) (string, error) {
			if err := requireString("path", a.Path); err != nil {
				return "", err
			}
			_, rel, err := root.Resolve(a.Path)
			if err != nil {
				return "", err
			}
			ref := a.Ref
			if ref == "" {
				ref = "HEAD"
			}
			if err := checkRef("ref", ref); err != nil {
				return "", err
			}
			start := max(int(a.StartLine), 1)
			end := int(a.EndLine)
			if end <= 0 {
				end = start + defaultBlame - 1
			}
			if end < start {
				return "", argErrorf("end_line %d is before start_line %d", end, start)
			}
			return runGit(ctx, root, "blame", "--date=short", "-L", fmt.Sprintf("%d,%d", start, end), ref, "--", rel)
		})
}
