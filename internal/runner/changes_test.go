package runner

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// changeRepo commits files (path to content; a path ending in "*" is
// executable, "link -> target" in the content makes a symbolic link) and
// returns the repository and its head.
func changeRepo(t *testing.T, files map[string]string) (dir, head string) {
	t.Helper()
	dir = t.TempDir()
	git := func(args ...string) string {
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
	git("init", "-q", "-b", "main")
	for name, content := range files {
		mode := os.FileMode(0o644)
		if rest, ok := strings.CutSuffix(name, "*"); ok {
			name, mode = rest, 0o755
		}
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if target, ok := strings.CutPrefix(content, "link -> "); ok {
			if err := os.Symlink(target, p); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "-A", "-f")
	git("commit", "-q", "-m", "base")
	return dir, git("rev-parse", "HEAD")
}

func put(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func describe(cs jobapi.ChangeSet) []string {
	out := make([]string, 0, len(cs.Files))
	for _, f := range cs.Files {
		if f.Deleted {
			out = append(out, "D "+f.Path)
			continue
		}
		out = append(out, fmt.Sprintf("%s %s %q", f.Mode, f.Path, f.Content))
	}
	return out
}

var baseFiles = map[string]string{
	"a.txt":            "one\n",
	"keep.txt":         "same\n",
	"gone.txt":         "bye\n",
	"run.sh*":          "#!/bin/sh\n",
	"plain.sh":         "#!/bin/sh\n",
	"sub/b.go":         "package sub\n",
	"link":             "link -> a.txt",
	".gitignore":       "*.log\n/out/\n",
	"sub/.gitignore":   "!keep.log\ntmp/\n",
	"out/tracked.txt":  "tracked although ignored\n",
	"was-file":         "becomes a directory\n",
	"big-unchanged":    strings.Repeat("0123456789abcdef", 100_000),
	"win.bat":          "echo a\necho b\n",
	".gitattributes":   "*.bat text eol=crlf\n",
	"empty":            "",
	"dir/only/file.md": "x\n",
}

func TestCollectChanges(t *testing.T) {
	dir, head := changeRepo(t, baseFiles)
	// The checkout converted win.bat; an unchanged tree changes nothing.
	if raw, _ := os.ReadFile(filepath.Join(dir, "win.bat")); !bytes.Contains(raw, []byte("\r\n")) {
		// git add normalised the blob but left the work file; convert it as
		// a fresh checkout would.
		put(t, dir, "win.bat", "echo a\r\necho b\r\n")
	}
	cs, err := collectChanges(t.Context(), dir, workTree{dir: dir}, head, 0)
	if err != nil || len(cs.Files) != 0 || cs.BaseSHA != head {
		t.Fatalf("an untouched tree: %v %v", describe(cs), err)
	}

	put(t, dir, "a.txt", "one\ntwo\n")
	put(t, dir, "new/file.txt", "new\n")
	put(t, dir, "debug.log", "ignored\n")
	put(t, dir, "sub/keep.log", "not ignored: negated below\n")
	put(t, dir, "sub/tmp/x", "ignored dir\n")
	put(t, dir, "out/untracked.txt", "ignored dir\n")
	put(t, dir, "out/tracked.txt", "tracked files are never ignored\n")
	put(t, dir, "win.bat", "echo a\r\necho B\r\n")
	put(t, dir, "empty", "")
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "plain.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "was-file")); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "was-file/inside.txt", "now a directory\n")
	cs, err = collectChanges(t.Context(), dir, workTree{dir: dir}, head, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`100644 a.txt "one\ntwo\n"`,
		`D gone.txt`,
		`100644 new/file.txt "new\n"`,
		`100644 out/tracked.txt "tracked files are never ignored\n"`,
		`100755 plain.sh "#!/bin/sh\n"`,
		`100644 sub/keep.log "not ignored: negated below\n"`,
		`D was-file`,
		`100644 was-file/inside.txt "now a directory\n"`,
		// The commit's line endings, not the checkout's.
		`100644 win.bat "echo a\necho B\n"`,
	}
	if got := describe(cs); !slices.Equal(got, want) {
		t.Errorf("changes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// git agrees on which paths changed.
	cmd := exec.CommandContext(t.Context(), "git", "status", "--porcelain", "-z", "--untracked-files=all")
	cmd.Dir, cmd.Env = dir, gitEnv()
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var gitPaths, ours []string
	for rec := range strings.SplitSeq(strings.TrimRight(string(out), "\x00"), "\x00") {
		gitPaths = append(gitPaths, rec[3:])
	}
	for _, f := range cs.Files {
		ours = append(ours, f.Path)
	}
	slices.Sort(gitPaths)
	if !slices.Equal(gitPaths, ours) {
		t.Errorf("git status names %v, the collection %v", gitPaths, ours)
	}
}

func TestCollectChangesRefuses(t *testing.T) {
	big := strings.Repeat("x", MaxChangeFileBytes+1)
	tests := []struct {
		name   string
		change func(t *testing.T, dir string)
		max    int
		want   string
	}{
		{"a new symbolic link", func(t *testing.T, dir string) {
			if err := os.Symlink("/etc/passwd", filepath.Join(dir, "sub", "passwd")); err != nil {
				t.Fatal(err)
			}
		}, 0, `"sub/passwd" is a symbolic link`},
		{"a file replaced by a link", func(t *testing.T, dir string) {
			_ = os.Remove(filepath.Join(dir, "a.txt"))
			if err := os.Symlink("/etc/passwd", filepath.Join(dir, "a.txt")); err != nil {
				t.Fatal(err)
			}
		}, 0, `"a.txt" is a symbolic link`},
		{"a link pointed elsewhere", func(t *testing.T, dir string) {
			_ = os.Remove(filepath.Join(dir, "link"))
			if err := os.Symlink("/etc/passwd", filepath.Join(dir, "link")); err != nil {
				t.Fatal(err)
			}
		}, 0, `the symbolic link "link" was changed`},
		{"a directory replaced by a link", func(t *testing.T, dir string) {
			_ = os.RemoveAll(filepath.Join(dir, "sub"))
			if err := os.Symlink("/etc", filepath.Join(dir, "sub")); err != nil {
				t.Fatal(err)
			}
		}, 0, `"sub" is a symbolic link`},
		{"a pipe", func(t *testing.T, dir string) {
			if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o644); err != nil {
				t.Skip(err)
			}
		}, 0, `"pipe" is not a regular file`},
		{"a nested repository", func(t *testing.T, dir string) {
			put(t, dir, "vendor/lib/.git/HEAD", "ref: refs/heads/main\n")
			put(t, dir, "vendor/lib/x.go", "package lib\n")
		}, 0, `"vendor/lib" holds a git repository of its own`},
		{"a file over the size cap", func(t *testing.T, dir string) { put(t, dir, "huge.txt", big) }, 0,
			`"huge.txt" is 512 KiB, more than the 512 KiB`},
		{"a changed file over the size cap", func(t *testing.T, dir string) { put(t, dir, "big-unchanged", big) }, 0,
			`"big-unchanged" is 512 KiB`},
		{"too much in total", func(t *testing.T, dir string) {
			for i := range 9 {
				put(t, dir, fmt.Sprintf("part%d", i), big[:MaxChangeFileBytes])
			}
		}, 0, "larger than 4 MiB together"},
		{"too many files", func(t *testing.T, dir string) {
			for i := range jobapi.DefaultMaxChangedFiles + 1 {
				put(t, dir, fmt.Sprintf("n/%02d.txt", i), "x")
			}
		}, 0, "more than 20 files were changed"},
		{"too many files for the job's own cap", func(t *testing.T, dir string) {
			put(t, dir, "a.txt", "1")
			put(t, dir, "keep.txt", "2")
			_ = os.Remove(filepath.Join(dir, "gone.txt"))
		}, 2, "more than 2 files were changed"},
		{"a path with a backslash", func(t *testing.T, dir string) { put(t, dir, `back\slash.txt`, "x") }, 0,
			"cannot be committed: the path contains a backslash"},
		{"a path with a line break", func(t *testing.T, dir string) { put(t, dir, "line\nbreak.txt", "x") }, 0,
			"cannot be committed"},
		{"an oversized .gitignore", func(t *testing.T, dir string) {
			put(t, dir, "sub/.gitignore", strings.Repeat("pattern\n", maxIgnoreFileBytes/8+1))
		}, 0, `"sub/.gitignore" is`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, head := changeRepo(t, map[string]string{"a.txt": "one\n", "keep.txt": "k\n", "gone.txt": "g\n",
				"sub/b.go": "package sub\n", "link": "link -> a.txt", "big-unchanged": "small\n"})
			tt.change(t, dir)
			cs, err := collectChanges(t.Context(), dir, workTree{dir: dir}, head, tt.max)
			ce, ok := errors.AsType[*changesError](err)
			if !ok || !strings.Contains(ce.msg, tt.want) {
				t.Fatalf("err = %v, changes %v; want a refusal containing %q", err, describe(cs), tt.want)
			}
			if strings.Contains(ce.msg, dir) {
				t.Errorf("the message names the runner's directory: %s", ce.msg)
			}
		})
	}
}

// What the collection reads is data: a link is never followed, not even
// for the file that says what to ignore, and ignored links and pipes are
// simply not part of the change.
func TestCollectChangesNeverFollowsLinks(t *testing.T) {
	dir, head := changeRepo(t, map[string]string{"a.txt": "one\n", ".gitignore": "ignored-*\n"})
	outside := t.TempDir()
	put(t, outside, "rules", "a.txt\nsecret\n")
	put(t, outside, "secret/data.txt", "TOPSECRET\n")
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(dir, "ignored-dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret", "data.txt"), filepath.Join(dir, "ignored-file")); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "sub/x.txt", "x\n")
	if err := os.Symlink(filepath.Join(outside, "rules"), filepath.Join(dir, "sub", ".gitignore")); err != nil {
		t.Fatal(err)
	}
	cs, err := collectChanges(t.Context(), dir, workTree{dir: dir}, head, 0)
	if _, refused := errors.AsType[*changesError](err); !refused || !strings.Contains(err.Error(), `"sub/.gitignore" is a symbolic link`) {
		t.Fatalf("a linked .gitignore: %v %v", describe(cs), err)
	}
	if err := os.Remove(filepath.Join(dir, "sub", ".gitignore")); err != nil {
		t.Fatal(err)
	}
	cs, err = collectChanges(t.Context(), dir, workTree{dir: dir}, head, 0)
	if err != nil || !slices.Equal(describe(cs), []string{`100644 sub/x.txt "x\n"`}) {
		t.Fatalf("changes = %v, %v", describe(cs), err)
	}
}

func TestCollectChangesChecksTheCommit(t *testing.T) {
	dir, _ := changeRepo(t, map[string]string{"a.txt": "one\n"})
	if _, err := collectChanges(t.Context(), dir, workTree{dir: dir}, strings.Repeat("0", 40), 0); err == nil {
		t.Error("a checkout at another commit was accepted")
	}
}

// The tree's own .git says nothing: the commit comes from the runner's
// clone, so a rewritten index or HEAD in the tree hides no change.
func TestCollectChangesIgnoresTheTreesGit(t *testing.T) {
	checkout, head := changeRepo(t, map[string]string{"a.txt": "one\n", "b.txt": "two\n"})
	tree := t.TempDir()
	if out, err := exec.CommandContext(t.Context(), "cp", "-R", checkout+"/.", tree).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v %s", err, out)
	}
	put(t, tree, "a.txt", "changed\n")
	// The tree's git now believes the change is committed.
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "hide"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = tree
		cmd.Env = append(gitEnv(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	cs, err := collectChanges(t.Context(), checkout, workTree{dir: tree}, head, 0)
	if err != nil || cs.BaseSHA != head || !slices.Equal(describe(cs), []string{`100644 a.txt "changed\n"`}) {
		t.Errorf("changes = %v base %s, %v", describe(cs), cs.BaseSHA, err)
	}
}

func editJobSpec(cloneURL, head, toolSet string) jobapi.Spec {
	spec := jobapi.Spec{JobID: "j1", Feature: featurekit.IssueTriageID, Mode: "suggest", Model: "chat-model", Phase: "implement",
		Repo:    jobapi.Repo{FullName: "oak/app", CloneURL: cloneURL, HeadSHA: head, HeadRef: "main", DefaultRef: "main"},
		Subject: jobapi.Subject{Kind: jobapi.SubjectIssue, Number: 5, Title: "Crash on save", Body: "It crashes.", Author: "erin"},
		ToolSet: toolSet, ResultSchema: featurekit.IssueTriageSchema()}
	return spec
}

func TestRunPostsChangesBeforeTheResult(t *testing.T) {
	for _, toolSet := range []string{jobapi.ToolSetEdit, jobapi.ToolSetEditRun} {
		t.Run(toolSet, func(t *testing.T) {
			src, head, _ := gitRepo(t, 1, 0)
			spec := editJobSpec("file://"+src, head, toolSet)
			spec.Inputs = triageJobSpec(t, featurekit.DepthThorough, "", "").Inputs
			s := &jobServer{t: t, spec: spec, llm: agenttest.New(t,
				agenttest.ToolTurn("edit_file", `{"path":"base.txt","old_text":"base 0","new_text":"fixed"}`),
				agenttest.ToolTurn("write_file", `{"path":"docs/note.md","content":"# Note\n"}`),
				agenttest.ToolTurn("git_diff", `{}`),
				agenttest.FinishTurn(agentTriage))}
			s.run()
			if s.result.Status != jobapi.StatusCompleted || s.result.Transcript.ChangedFiles != 2 || s.result.Transcript.RunTool {
				t.Fatalf("result = %+v", s.result)
			}
			if !slices.Equal(s.posts, []string{"changes", "result"}) {
				t.Errorf("posts = %v", s.posts)
			}
			want := []string{`100644 base.txt "fixed\n"`, `100644 docs/note.md "# Note\n"`}
			if len(s.changes) != 1 || s.changes[0].BaseSHA != head || !slices.Equal(describe(s.changes[0]), want) {
				t.Errorf("changes = %+v", s.changes)
			}
			reqs := s.llm.Requests()
			if got := reqs[0].ToolNames(); !slices.Contains(got, "edit_file") || slices.Contains(got, "run") {
				t.Errorf("tools = %v", got)
			}
			if last := reqs[len(reqs)-1].LastToolContent(); !strings.Contains(last, "+fixed") || !strings.Contains(last, "docs/note.md") {
				t.Errorf("the working tree diff shows %q", last)
			}
			if toolSet == jobapi.ToolSetEditRun && !s.hasEvent("Continuing with the edit tools only.") {
				t.Errorf("events = %q", s.events)
			}
			if !s.hasEvent("Handed over 2 changed files.") {
				t.Errorf("events = %q", s.events)
			}
		})
	}
}

func TestRunPostsAnEmptyChangeSet(t *testing.T) {
	src, head, _ := gitRepo(t, 1, 0)
	spec := editJobSpec("file://"+src, head, jobapi.ToolSetEdit)
	spec.Inputs = triageJobSpec(t, featurekit.DepthThorough, "", "").Inputs
	s := &jobServer{t: t, spec: spec, llm: agenttest.New(t, agenttest.FinishTurn(agentTriage))}
	s.run()
	if s.result.Status != jobapi.StatusCompleted || len(s.changes) != 1 || len(s.changes[0].Files) != 0 ||
		!slices.Equal(s.posts, []string{"changes", "result"}) {
		t.Errorf("result %+v, changes %+v, posts %v", s.result, s.changes, s.posts)
	}
}

func TestRunOverAChangeCapIsIncomplete(t *testing.T) {
	src, head, _ := gitRepo(t, 1, 0)
	spec := editJobSpec("file://"+src, head, jobapi.ToolSetEdit)
	spec.Inputs = triageJobSpec(t, featurekit.DepthThorough, "", "").Inputs
	spec.Limits.MaxChangedFiles = 1
	s := &jobServer{t: t, spec: spec, llm: agenttest.New(t,
		agenttest.ToolTurn("write_file", `{"path":"one.txt","content":"1"}`),
		agenttest.ToolTurn("write_file", `{"path":"two.txt","content":"2"}`),
		agenttest.FinishTurn(agentTriage))}
	s.run()
	r := s.result
	if r.Status != jobapi.StatusIncomplete || r.ErrorKind != jobapi.ErrorChanges || !strings.Contains(r.Detail, "more than 1 files") ||
		len(r.Result) != 0 || r.Transcript.Steps != 3 || len(s.changes) != 0 {
		t.Errorf("result = %+v, changes %v", r, s.changes)
	}
}

func TestRunRefusedChangesAreIncomplete(t *testing.T) {
	src, head, _ := gitRepo(t, 1, 0)
	spec := editJobSpec("file://"+src, head, jobapi.ToolSetEdit)
	spec.Inputs = triageJobSpec(t, featurekit.DepthThorough, "", "").Inputs
	s := &jobServer{t: t, spec: spec, changesStatus: 409, llm: agenttest.New(t, agenttest.FinishTurn(agentTriage))}
	s.run()
	if r := s.result; r.Status != jobapi.StatusIncomplete || r.ErrorKind != jobapi.ErrorChanges ||
		!strings.Contains(r.Detail, "changes were already posted") {
		t.Errorf("result = %+v", r)
	}
}

func TestRunWithoutEditToolsPostsNoChanges(t *testing.T) {
	for _, toolSet := range []string{jobapi.ToolSetReadOnly, jobapi.ToolSetRun} {
		src, head, _ := gitRepo(t, 1, 0)
		spec := editJobSpec("file://"+src, head, toolSet)
		spec.Inputs = triageJobSpec(t, featurekit.DepthThorough, "", "").Inputs
		s := &jobServer{t: t, spec: spec, llm: agenttest.New(t,
			agenttest.ToolTurn("write_file", `{"path":"one.txt","content":"1"}`),
			agenttest.FinishTurn(agentTriage))}
		s.run()
		if s.result.Status != jobapi.StatusCompleted || len(s.changes) != 0 || s.result.Transcript.ChangedFiles != 0 {
			t.Errorf("%s: result %+v, changes %v", toolSet, s.result, s.changes)
		}
		if names := s.llm.Requests()[0].ToolNames(); slices.Contains(names, "write_file") {
			t.Errorf("%s offers %v", toolSet, names)
		}
	}
}

// An agent that did not finish hands nothing over, whatever it wrote.
func TestRunIncompleteAgentPostsNoChanges(t *testing.T) {
	src, head, _ := gitRepo(t, 1, 0)
	spec := editJobSpec("file://"+src, head, jobapi.ToolSetEdit)
	spec.Inputs = triageJobSpec(t, featurekit.DepthThorough, "", "").Inputs
	spec.Limits.MaxSteps = 1
	s := &jobServer{t: t, spec: spec, llm: agenttest.New(t,
		agenttest.ToolTurn("write_file", `{"path":"one.txt","content":"1"}`),
		agenttest.ToolTurn("write_file", `{"path":"two.txt","content":"2"}`))}
	s.run()
	if s.result.Status != jobapi.StatusIncomplete || len(s.changes) != 0 {
		t.Errorf("result %+v, changes %v", s.result, s.changes)
	}
}
