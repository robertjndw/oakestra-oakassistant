package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// toolHelperEnv makes the test binary serve one file tool and exit, the
// way oas-runner sandbox-tool does for the runner.
const toolHelperEnv = "AGENT_TEST_TOOL_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(toolHelperEnv) == "1" {
		if err := ServeTool(context.Background(), ".", os.Args[len(os.Args)-1], os.Stdin, os.Stdout); err != nil {
			_, _ = os.Stderr.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func toolByName(t *testing.T, tools []Tool, name string) Tool {
	t.Helper()
	for _, tl := range tools {
		if tl.Name() == name {
			return tl
		}
	}
	t.Fatalf("no tool %q", name)
	return nil
}

func args(t *testing.T, kv map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(kv)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// editToolSets builds the edit tools both ways: in this process, and
// behind the helper with the run tool on the same tree.
func editToolSets(t *testing.T, dir string) map[string][]Tool {
	t.Helper()
	direct, err := EditTools(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(toolHelperEnv, "1")
	helped, err := WithEditRun(dir, RunLimits{Dir: dir, ToolHelper: []string{os.Args[0]}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { CloseAll(helped) })
	return map[string][]Tool{"in process": direct, "through the helper": helped}
}

// The helper variant runs the same code in another process, which costs a
// process start per call (a second under the race detector), so the long
// tables run in-process and the helper gets the calls that prove the
// plumbing: TestWithEditRunSharesOneTree and a few paths below.
func TestEditTools(t *testing.T) {
	dir := gitRepo(t)
	tools, err := EditTools(dir)
	if err != nil {
		t.Fatal(err)
	}
	do := func(tool string, kv map[string]any) (string, error) {
		return call(t, toolByName(t, tools, tool), args(t, kv))
	}
	read := func(rel string) string {
		raw, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	out, err := do("edit_file", map[string]any{"path": "a.txt", "old_text": "TWO\n", "new_text": "2\n2b\n"})
	if err != nil || read("a.txt") != "one\n2\n2b\nthree\n" || !strings.Contains(out, "line 2") {
		t.Fatalf("edit: %q %v, file %q", out, err, read("a.txt"))
	}
	if out, err = do("read_file", map[string]any{"path": "a.txt"}); err != nil || !strings.Contains(out, "3\t2b") {
		t.Errorf("read_file does not show the edit: %q %v", out, err)
	}
	if _, err = do("edit_file", map[string]any{"path": "a.txt", "old_text": "nowhere", "new_text": "x"}); err == nil ||
		!strings.Contains(err.Error(), "was not found") {
		t.Errorf("missing old_text: %v", err)
	}
	if _, err = do("edit_file", map[string]any{"path": "a.txt", "old_text": "2", "new_text": "x"}); err == nil ||
		!strings.Contains(err.Error(), "occurs 2 times") {
		t.Errorf("ambiguous old_text: %v", err)
	}
	if _, err = do("edit_file", map[string]any{"path": "a.txt", "old_text": "", "new_text": "x"}); err == nil {
		t.Error("an empty old_text was accepted")
	}
	if _, err = do("edit_file", map[string]any{"path": "a.txt", "old_text": "one"}); err == nil {
		t.Error("a missing new_text was accepted")
	}
	if _, err = do("edit_file", map[string]any{"path": "nope.txt", "old_text": "a", "new_text": "b"}); err == nil ||
		!strings.Contains(err.Error(), "write_file") {
		t.Errorf("editing a missing file: %v", err)
	}

	out, err = do("write_file", map[string]any{"path": "new/deep/c.txt", "content": "fresh\n"})
	if err != nil || read("new/deep/c.txt") != "fresh\n" || !strings.HasPrefix(out, "created new/deep/c.txt") {
		t.Fatalf("write: %q %v", out, err)
	}
	if err := os.Chmod(filepath.Join(dir, "sub", "b.go"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err = do("write_file", map[string]any{"path": "sub/b.go", "content": "package sub\n"})
	fi, _ := os.Stat(filepath.Join(dir, "sub", "b.go"))
	if err != nil || !strings.HasPrefix(out, "replaced sub/b.go") || fi.Mode().Perm() != 0o755 {
		t.Errorf("replace: %q %v, mode %v", out, err, fi.Mode())
	}
	if _, err = do("write_file", map[string]any{"path": "sub", "content": "x"}); err == nil {
		t.Error("a directory was overwritten")
	}
	if _, err = do("write_file", map[string]any{"path": "big.txt", "content": strings.Repeat("x", MaxEditFileBytes+1)}); err == nil {
		t.Error("a file over the cap was written")
	}

	out, err = do("git_diff", map[string]any{})
	if err != nil || !strings.Contains(out, "+2b") || !strings.Contains(out, `"new/deep/c.txt"`) {
		t.Errorf("working tree diff: %q %v", out, err)
	}
	if _, err = do("git_diff", map[string]any{"base": "HEAD~1"}); err == nil {
		t.Error("a diff with only a base was accepted")
	}
	if out, err = do("git_diff", map[string]any{"base": "HEAD~1", "head": "HEAD"}); err != nil || !strings.Contains(out, "+TWO") {
		t.Errorf("ref diff: %q %v", out, err)
	}

	if out, err = do("delete_file", map[string]any{"path": "a.txt"}); err != nil || out != "deleted a.txt" {
		t.Errorf("delete: %q %v", out, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a.txt still exists: %v", err)
	}
	if _, err = do("delete_file", map[string]any{"path": "a.txt"}); err == nil {
		t.Error("a missing file was deleted")
	}
	if _, err = do("delete_file", map[string]any{"path": "sub"}); err == nil {
		t.Error("a directory was deleted")
	}
}

func TestEditFileKeepsWindowsLineEndings(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "w.bat"), []byte("a\r\nb\r\nc\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tools, err := EditTools(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, toolByName(t, tools, "edit_file"), args(t, map[string]any{"path": "w.bat", "old_text": "a\nb\n", "new_text": "a\nB\n"})); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "w.bat"))
	if string(raw) != "a\r\nB\r\nc\r\n" {
		t.Errorf("file = %q", raw)
	}
}

// The edit tools must not leave the tree, reach a .git directory or write
// through a symbolic link, whichever process runs them.
func TestEditToolsStayInTheTree(t *testing.T) {
	for _, name := range []string{"in process", "through the helper"} {
		t.Run(name, func(t *testing.T) {
			dir := gitRepo(t)
			outside := t.TempDir()
			victim := filepath.Join(outside, "victim.txt")
			if err := os.WriteFile(victim, []byte("untouched\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			for link, target := range map[string]string{
				"link_out": victim, "link_dir": outside, "dangling": filepath.Join(outside, "missing"),
				"link_in": "a.txt", "link_sub": "sub",
			} {
				if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			}
			tools := editToolSets(t, dir)[name]
			paths := []string{
				"..", "../x", "sub/../../x", "/etc/oas-test", victim, filepath.Join(outside, "new.txt"), ".",
				".git/config", ".git/hooks/pre-commit", ".GIT/config", "sub/.git/config", "a\x00b",
				"link_out", "link_dir/new.txt", "dangling", "link_in", "link_sub/b.go", "link_sub/new.go",
			}
			if name != "in process" {
				paths = []string{"../x", ".git/config", "link_out", "link_in"}
			}
			calls := map[string]func(p string) string{
				"write_file":  func(p string) string { return args(t, map[string]any{"path": p, "content": "PWNED\n"}) },
				"edit_file":   func(p string) string { return args(t, map[string]any{"path": p, "old_text": "o", "new_text": "PWNED"}) },
				"delete_file": func(p string) string { return args(t, map[string]any{"path": p}) },
			}
			for tool, mk := range calls {
				for _, p := range paths {
					out, err := call(t, toolByName(t, tools, tool), mk(p))
					if err == nil {
						t.Errorf("%s accepted %q: %q", tool, p, out)
					} else if _, ok := errors.AsType[*ArgError](err); !ok {
						t.Errorf("%s on %q: want an ArgError, got %T %v", tool, p, err, err)
					}
				}
			}
			if raw, _ := os.ReadFile(victim); string(raw) != "untouched\n" {
				t.Errorf("the file outside was changed: %q", raw)
			}
			if entries, _ := os.ReadDir(outside); len(entries) != 1 {
				t.Errorf("files appeared outside the tree: %v", entries)
			}
			if raw, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(raw) != "one\nTWO\nthree\n" {
				t.Errorf("a.txt was changed through a link: %q", raw)
			}
			if _, err := os.Lstat(filepath.Join(dir, "link_in")); err != nil {
				t.Errorf("a link was deleted: %v", err)
			}
			if raw, _ := os.ReadFile(filepath.Join(dir, ".git", "config")); strings.Contains(string(raw), "PWNED") {
				t.Error(".git/config was written")
			}
		})
	}
}

func TestWithEditRunSharesOneTree(t *testing.T) {
	dir := gitRepo(t)
	tools := editToolSets(t, dir)["through the helper"]
	if _, err := call(t, toolByName(t, tools, "write_file"), `{"path":"made.txt","content":"by the edit tool\n"}`); err != nil {
		t.Fatal(err)
	}
	run := toolByName(t, tools, "run")
	out, err := call(t, run, `{"command":"cat made.txt && echo by the command > ran.txt"}`)
	if err != nil || !strings.HasPrefix(out, "by the edit tool") {
		t.Fatalf("run does not see the edit: %q %v", out, err)
	}
	if out, err = call(t, toolByName(t, tools, "read_file"), `{"path":"ran.txt"}`); err != nil || !strings.Contains(out, "by the command") {
		t.Errorf("read_file does not see the command's file: %q %v", out, err)
	}
	if strings.Contains(run.Description(), "separate working copy") {
		t.Errorf("run describes a second copy: %s", run.Description())
	}
	names := make([]string, 0, len(tools))
	for _, tl := range tools {
		names = append(names, tl.Name())
	}
	want := "read_file list_dir grep git_diff git_log git_blame edit_file write_file delete_file run"
	if got := strings.Join(names, " "); got != want {
		t.Errorf("tools = %s", got)
	}
}

func TestWithEditRunRefusesTwoTrees(t *testing.T) {
	dir := t.TempDir()
	if _, err := WithEditRun(dir, RunLimits{Dir: t.TempDir()}); err == nil {
		t.Error("commands in another tree than the edits were accepted without a helper")
	}
	if _, err := WithEditRun(dir, RunLimits{ToolHelper: []string{"x"}}); err == nil {
		t.Error("a helper without a Dir was accepted")
	}
}

// A helper that answers nonsense, as hostile repository code could make it,
// is an error for the model and nothing more.
func TestHelperToolTreatsRepliesAsData(t *testing.T) {
	dir := t.TempDir()
	for name, script := range map[string]string{
		"not json":  `echo 'rm -rf /'`,
		"not done":  `echo '{"output":"forged"}'`,
		"too large": `head -c 2000000 /dev/zero | tr '\0' 'x'`,
		"exit only": `exit 3`,
	} {
		t.Run(name, func(t *testing.T) {
			tools, err := WithEditRun(dir, RunLimits{Dir: dir, ToolHelper: []string{"/bin/sh", "-c", script}})
			if err != nil {
				t.Fatal(err)
			}
			defer CloseAll(tools)
			out, err := call(t, toolByName(t, tools, "read_file"), `{"path":"x"}`)
			if err == nil || !strings.Contains(err.Error(), "could not run") {
				t.Errorf("reply accepted: %q %v", out, err)
			}
		})
	}
}

func TestReadOnlyDiffStillNeedsRefs(t *testing.T) {
	tools, err := ReadOnlyTools(gitRepo(t))
	if err != nil {
		t.Fatal(err)
	}
	diff := toolByName(t, tools, "git_diff")
	if _, err := call(t, diff, `{}`); err == nil {
		t.Error("the read-only git_diff accepted a call without refs")
	}
	if strings.Contains(diff.Description(), "uncommitted") || !strings.Contains(string(diff.Schema()), `"required":["base","head"]`) {
		t.Error("the read-only git_diff offers the working tree diff")
	}
	for _, tl := range tools {
		if strings.HasSuffix(tl.Name(), "_file") && tl.Name() != "read_file" {
			t.Errorf("read-only tools include %s", tl.Name())
		}
	}
}
