package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	maxGitOutput = 64 << 10
	// maxNumberedInput bounds the raw diff kept for numbering. Numbering
	// needs the hunks from their start, so the raw output cannot be cut in
	// the middle like plain output; only its head is kept, numbered, and
	// then capped to maxGitOutput.
	maxNumberedInput = 1 << 20
	lineNumberWidth  = 5
	gitTimeout       = time.Minute
	defaultLog       = 20
	maxLog           = 100
	defaultBlame     = 200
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
	out := newHeadTail(maxGitOutput*2/3, maxGitOutput/3)
	if err := runGitTo(ctx, root, out, args...); err != nil {
		return "", err
	}
	return out.String(), nil
}

func runGitTo(ctx context.Context, root Root, out io.Writer, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	// A working tree diff would start the repository's fsmonitor hook.
	full := append([]string{"-c", "safe.directory=" + root.Dir(), "-c", "core.fsmonitor=false", "--no-pager"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = root.Dir()
	cmd.Env = append(ScrubEnv(os.Environ(), nil),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_OPTIONAL_LOCKS=0", "GIT_LITERAL_PATHSPECS=1", "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = out, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("git %s: %w", args[0], ctx.Err())
		}
		if _, ok := errors.AsType[*exec.ExitError](err); ok {
			return fmt.Errorf("git %s failed: %s", args[0], preview(stderr.String(), 400))
		}
		return fmt.Errorf("git %s: %w", args[0], err)
	}
	return nil
}

// runGitNumbered runs a diff and numbers its new-side lines before the
// output cap, because the cap drops the middle and the walker could not
// tell content from headers after the gap.
func runGitNumbered(ctx context.Context, root Root, args ...string) (string, error) {
	out := newHeadTail(maxNumberedInput, 0)
	if err := runGitTo(ctx, root, out, args...); err != nil {
		return "", err
	}
	s := numberDiff(strings.ToValidUTF8(string(out.first), "?"))
	if out.dropped > 0 {
		// The kept head may end inside a line; that partial line is
		// numbered like any other, which is harmless next to the marker.
		s += fmt.Sprintf("\n[... %d more bytes of the diff omitted; diff fewer paths at a time ...]\n", out.dropped)
	}
	return shorten(s, maxGitOutput), nil
}

var diffHunkRe = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// numberDiff prefixes every added and context line of a unified diff with
// its line number in the new version of the file, and removed lines with
// blanks of the same width, so a model can cite new-side lines without
// counting. Headers stay as they are. Like forge.DiffLines it tells hunk
// content from headers by the counts in the hunk header, so an added line
// that starts with "++" or a removed one that starts with "--" is still
// content.
func numberDiff(diff string) string {
	blank := strings.Repeat(" ", lineNumberWidth+1)
	var b strings.Builder
	b.Grow(len(diff) + len(diff)/4)
	var line, oldLeft, newLeft int
	lines := strings.Split(diff, "\n")
	for i, l := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		// git writes a context line as a space plus the text, so an empty
		// line is never content; it is the end of the output.
		if (oldLeft > 0 || newLeft > 0) && l != "" {
			switch {
			case strings.HasPrefix(l, "+"):
				fmt.Fprintf(&b, "%*d %s", lineNumberWidth, line, l)
				line++
				newLeft--
			case strings.HasPrefix(l, "-"):
				b.WriteString(blank + l)
				oldLeft--
			case strings.HasPrefix(l, `\`): // "\ No newline at end of file"
				b.WriteString(blank + l)
			default:
				fmt.Fprintf(&b, "%*d %s", lineNumberWidth, line, l)
				line++
				oldLeft--
				newLeft--
			}
			continue
		}
		if m := diffHunkRe.FindStringSubmatch(l); m != nil {
			oldLeft, newLeft = diffHunkCount(m[1]), diffHunkCount(m[3])
			line, _ = strconv.Atoi(m[2])
		} else if strings.HasPrefix(l, `\`) {
			// The marker after a hunk's last line is aligned with the content.
			b.WriteString(blank)
		}
		b.WriteString(l)
	}
	return b.String()
}

// diffHunkCount reads a hunk length, which a one-line hunk leaves out.
func diffHunkCount(s string) int {
	if s == "" {
		return 1
	}
	n, _ := strconv.Atoi(s)
	return n
}

type gitDiffArgs struct {
	Base        string    `json:"base"`
	Head        string    `json:"head"`
	Path        string    `json:"path"`
	StatOnly    flexBool  `json:"stat_only"`
	LineNumbers flexBool  `json:"line_numbers"`
	MergeBase   *flexBool `json:"merge_base"`
}

// worktreeDiffNote is added to git_diff's description for the tool sets
// that can edit: without refs it shows what the job changed so far.
const worktreeDiffNote = " Leave base and head out to see your own uncommitted changes against the checked-out commit; " +
	"files you created are listed after the diff."

// maxNewFilesListed bounds the untracked files a working tree diff names.
const maxNewFilesListed = 100

// gitDiffTool compares two refs. With worktree it also offers the diff of
// the working tree against HEAD, which only makes sense for a job that
// edits; the read-only tool sets keep base and head required.
func gitDiffTool(root Root, worktree bool) Tool {
	desc := fmt.Sprintf("Show the diff between two refs (branch, tag, sha), optionally limited to one path. By default it compares head "+
		"with its merge base with base, which is what a pull request changes. stat_only returns just the changed files. "+
		"line_numbers puts each added and context line's number in the new version of the file in a %d-character column "+
		"before the line (removed lines get blanks there, file and hunk headers stay unchanged), for example "+
		"\"   12 +added\" or \"      -removed\".", lineNumberWidth)
	required := `"required":["base","head"]`
	if worktree {
		desc += worktreeDiffNote
		required = `"required":[]`
	}
	return newTool("git_diff", desc,
		`{"type":"object","properties":{
			"base":{"type":"string","description":"Base ref, for example origin/main."},
			"head":{"type":"string","description":"Head ref, for example HEAD."},
			"path":{"type":"string","description":"Limit the diff to this path."},
			"stat_only":{"type":"boolean","description":"Only list changed files with line counts."},
			"line_numbers":{"type":"boolean","description":"Prefix added and context lines with their line number in the new version of the file."},
			"merge_base":{"type":"boolean","description":"Diff against the merge base (default true); false compares the two refs directly."}},
		`+required+`}`,
		func(ctx context.Context, a gitDiffArgs) (string, error) {
			args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color"}
			if a.StatOnly {
				args = append(args, "--stat")
			}
			own := worktree && a.Base == "" && a.Head == ""
			if own {
				// A submodule's own configuration is not this repository's
				// and must not be read on the way.
				args = append(args, "--ignore-submodules=all", "HEAD")
			} else {
				if worktree && (a.Base == "") != (a.Head == "") {
					return "", argErrorf("give both base and head to compare two refs, or neither to see your uncommitted changes")
				}
				if err := checkRef("base", a.Base); err != nil {
					return "", err
				}
				if err := checkRef("head", a.Head); err != nil {
					return "", err
				}
				if a.MergeBase == nil || bool(*a.MergeBase) {
					args = append(args, a.Base+"..."+a.Head)
				} else {
					args = append(args, a.Base, a.Head)
				}
			}
			rel := ""
			if a.Path != "" {
				var err error
				if _, rel, err = root.Resolve(a.Path); err != nil {
					return "", err
				}
				args = append(args, "--", rel)
			}
			run := runGit
			if a.LineNumbers && !a.StatOnly {
				run = runGitNumbered
			}
			out, err := run(ctx, root, args...)
			if err != nil {
				return "", err
			}
			if own {
				created, err := newFiles(ctx, root, rel)
				if err != nil {
					return "", err
				}
				out = strings.TrimRight(out, "\n") + created
			}
			if strings.TrimSpace(out) == "" {
				if own {
					return "no changes yet", nil
				}
				return "no differences", nil
			}
			return out, nil
		})
}

// newFiles lists the untracked, not ignored files below rel, which a diff
// against HEAD leaves out.
func newFiles(ctx context.Context, root Root, rel string) (string, error) {
	args := []string{"ls-files", "--others", "--exclude-standard", "-z"}
	if rel != "" {
		args = append(args, "--", rel)
	}
	out, err := runGit(ctx, root, args...)
	if err != nil {
		return "", err
	}
	names := strings.Split(strings.TrimRight(out, "\x00"), "\x00")
	if len(names) == 1 && names[0] == "" {
		return "", nil
	}
	var b strings.Builder
	b.WriteString("\n\nNew files (not in the diff above; read them with read_file):\n")
	for i, n := range names {
		if i == maxNewFilesListed {
			fmt.Fprintf(&b, "[%d more]\n", len(names)-i)
			break
		}
		fmt.Fprintf(&b, "%q\n", n)
	}
	return b.String(), nil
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
