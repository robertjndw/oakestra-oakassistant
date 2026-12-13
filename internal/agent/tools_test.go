package agent

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func call(t *testing.T, tl Tool, args string) (string, error) {
	t.Helper()
	return tl.Call(t.Context(), json.RawMessage(args))
}

func TestToolSets(t *testing.T) {
	dir := gitRepo(t)
	ro, err := ReadOnlyTools(dir)
	if err != nil {
		t.Fatal(err)
	}
	withRun, err := WithRun(dir, RunLimits{})
	if err != nil {
		t.Fatal(err)
	}
	defer CloseAll(withRun)
	want := []string{"read_file", "list_dir", "grep", "git_diff", "git_log", "git_blame"}
	for _, tl := range ro {
		if tl.Name() == "run" {
			t.Fatal("ReadOnlyTools must not contain run")
		}
	}
	reg, err := NewRegistry(withRun...)
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.Names(); strings.Join(got, ",") != strings.Join(append(want, "run"), ",") {
		t.Fatalf("names = %v", got)
	}
	for _, tl := range withRun {
		if !json.Valid(tl.Schema()) {
			t.Errorf("%s schema is not JSON", tl.Name())
		}
		if _, err := CompileSchema(tl.Schema()); err != nil {
			t.Errorf("%s schema does not compile: %v", tl.Name(), err)
		}
	}
	if _, err := NewRegistry(ro[0], ro[0]); err == nil {
		t.Fatal("duplicate tool accepted")
	}
}

func TestSandboxEscapesRefusedByEveryFileTool(t *testing.T) {
	dir := gitRepo(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("TOPSECRET needle\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"link_file": filepath.Join(outside, "secret.txt"),
		"link_dir":  outside,
		"dangling":  filepath.Join(outside, "missing"),
	} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	if err := os.Symlink(".git", filepath.Join(dir, "link_git")); err != nil {
		t.Fatal(err)
	}

	r, err := NewRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	// grep is built with and without ripgrep so both paths are covered.
	tools := map[string]Tool{
		"read_file": readFileTool(r), "list_dir": listDirTool(r), "grep(go)": grepTool(r, ""),
		"git_diff": gitDiffTool(r, false), "git_log": gitLogTool(r), "git_blame": gitBlameTool(r),
	}
	if rg := lookupRipgrep(); rg != "" {
		tools["grep(rg)"] = grepTool(r, rg)
	}
	pathArg := map[string]func(p string) string{
		"read_file": func(p string) string { return `{"path":` + q(p) + `}` },
		"list_dir":  func(p string) string { return `{"path":` + q(p) + `}` },
		"grep(go)":  func(p string) string { return `{"pattern":"needle","path":` + q(p) + `}` },
		"grep(rg)":  func(p string) string { return `{"pattern":"needle","path":` + q(p) + `}` },
		"git_diff":  func(p string) string { return `{"base":"HEAD~1","head":"HEAD","path":` + q(p) + `}` },
		"git_log":   func(p string) string { return `{"path":` + q(p) + `}` },
		"git_blame": func(p string) string { return `{"path":` + q(p) + `}` },
	}
	paths := []string{
		"..", "../x", "sub/../../x", filepath.Dir(dir), "/etc/passwd", outside, filepath.Join(outside, "secret.txt"),
		"link_file", "link_dir", "link_dir/secret.txt", "dangling", "link_git/config", ".git/config", ".git", "a\x00b",
	}
	for name, tl := range tools {
		for _, p := range paths {
			t.Run(name+"/"+strings.ReplaceAll(p, "/", "_"), func(t *testing.T) {
				out, err := call(t, tl, pathArg[name](p))
				if err == nil {
					t.Fatalf("path %q accepted, output: %q", p, out)
				}
				if _, ok := errors.AsType[*ArgError](err); !ok {
					t.Fatalf("want an ArgError, got %T %v", err, err)
				}
				if strings.Contains(out, "TOPSECRET") || strings.Contains(err.Error(), "TOPSECRET") {
					t.Fatal("content of the outside file leaked")
				}
			})
		}
	}
}

func q(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestInsideSymlinkIsAllowed(t *testing.T) {
	dir := gitRepo(t)
	if err := os.Symlink("sub", filepath.Join(dir, "alias")); err != nil {
		t.Skip(err)
	}
	r, _ := NewRoot(dir)
	out, err := call(t, readFileTool(r), `{"path":"alias/b.go"}`)
	if err != nil || !strings.Contains(out, "package sub") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	// An absolute path that spells the root works too.
	if _, err := call(t, readFileTool(r), `{"path":`+q(filepath.Join(dir, "a.txt"))+`}`); err != nil {
		t.Fatal(err)
	}
}

func TestReadFile(t *testing.T) {
	dir := gitRepo(t)
	long := strings.Repeat("x", 5000)
	if err := os.WriteFile(filepath.Join(dir, "long.txt"), []byte(long+"\nsecond\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var many strings.Builder
	for i := 1; i <= 1000; i++ {
		many.WriteString("line\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "many.txt"), []byte(many.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin.dat"), []byte("ab\x00cd"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "empty.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r, _ := NewRoot(dir)
	tl := readFileTool(r)
	tests := []struct {
		name, args string
		want       []string
		notWant    []string
		wantErr    string
	}{
		{name: "whole file", args: `{"path":"a.txt"}`, want: []string{"1\tone", "2\tTWO", "3\tthree"}},
		{name: "range", args: `{"path":"a.txt","start_line":2,"end_line":2}`, want: []string{"2\tTWO", "more lines follow"}, notWant: []string{"1\tone"}},
		{name: "numbers as strings", args: `{"path":"a.txt","start_line":"3","end_line":"3"}`, want: []string{"3\tthree"}},
		{name: "long line cut", args: `{"path":"long.txt","start_line":1,"end_line":1}`, want: []string{"[line truncated]"}},
		{name: "default window", args: `{"path":"many.txt"}`, want: []string{"continue with start_line=401"}},
		{name: "empty", args: `{"path":"empty.txt"}`, want: []string{"is empty"}},
		{name: "past end", args: `{"path":"a.txt","start_line":50}`, wantErr: "past the end"},
		{name: "backwards", args: `{"path":"a.txt","start_line":3,"end_line":1}`, wantErr: "before start_line"},
		{name: "binary", args: `{"path":"bin.dat"}`, wantErr: "binary"},
		{name: "directory", args: `{"path":"sub"}`, wantErr: "directory"},
		{name: "missing", args: `{"path":"nope.txt"}`, wantErr: "does not exist"},
		{name: "no path", args: `{}`, wantErr: "missing required"},
		{name: "bad json", args: `{"path":`, wantErr: "invalid arguments"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := call(t, tl, tc.args)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("output lacks %q:\n%.300s", w, out)
				}
			}
			for _, w := range tc.notWant {
				if strings.Contains(out, w) {
					t.Errorf("output has %q", w)
				}
			}
		})
	}
}

func TestListDir(t *testing.T) {
	dir := gitRepo(t)
	r, _ := NewRoot(dir)
	tl := listDirTool(r)
	out, err := call(t, tl, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a.txt (") || !strings.Contains(out, "sub/") || strings.Contains(out, ".git") {
		t.Fatalf("listing:\n%s", out)
	}
	if strings.Contains(out, "b.go") {
		t.Fatal("depth 1 listed a nested file")
	}
	out, err = call(t, tl, `{"depth":"2"}`)
	if err != nil || !strings.Contains(out, "  b.go") {
		t.Fatalf("depth 2: %q, %v", out, err)
	}
	if _, err := call(t, tl, `{"path":"a.txt"}`); err == nil {
		t.Fatal("listing a file succeeded")
	}
}

func TestGrep(t *testing.T) {
	dir := gitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "bin.dat"), []byte("needle\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, _ := NewRoot(dir)
	impls := map[string]Tool{"go": grepTool(r, "")}
	if rg := lookupRipgrep(); rg != "" {
		impls["rg"] = grepTool(r, rg)
	}
	tests := []struct {
		name, args string
		want       string
		notWant    string
	}{
		{name: "match", args: `{"pattern":"needle"}`, want: "sub/b.go:3:", notWant: "bin.dat"},
		{name: "ignore case", args: `{"pattern":"NEEDLE","ignore_case":true}`, want: "sub/b.go:3:"},
		{name: "case sensitive", args: `{"pattern":"NEEDLE"}`, want: "no matches"},
		{name: "glob", args: `{"pattern":"two|TWO","glob":"*.go"}`, want: "no matches"},
		{name: "glob hit", args: `{"pattern":"TWO","glob":"*.txt"}`, want: "a.txt:2:"},
		{name: "path scope", args: `{"pattern":"needle","path":"sub"}`, want: "sub/b.go:3:"},
		{name: "path scope miss", args: `{"pattern":"needle","path":"a.txt"}`, want: "no matches"},
		{name: "never searches .git", args: `{"pattern":"first"}`, want: "no matches"},
		{name: "limit", args: `{"pattern":".","max_results":2}`, want: "stopped at 2 matches"},
	}
	for impl, tl := range impls {
		for _, tc := range tests {
			t.Run(impl+"/"+tc.name, func(t *testing.T) {
				out, err := call(t, tl, tc.args)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(out, tc.want) {
					t.Fatalf("output lacks %q:\n%s", tc.want, out)
				}
				if tc.notWant != "" && strings.Contains(out, tc.notWant) {
					t.Fatalf("output has %q:\n%s", tc.notWant, out)
				}
			})
		}
	}
	if _, err := call(t, impls["go"], `{"pattern":"("}`); err == nil {
		t.Fatal("invalid regexp accepted")
	}
}

func TestGitTools(t *testing.T) {
	dir := gitRepo(t)
	r, _ := NewRoot(dir)
	tests := []struct {
		name    string
		tool    Tool
		args    string
		want    string
		wantErr string
	}{
		{name: "diff", tool: gitDiffTool(r, false), args: `{"base":"HEAD~1","head":"HEAD"}`, want: "+TWO"},
		{name: "diff path", tool: gitDiffTool(r, false), args: `{"base":"HEAD~1","head":"HEAD","path":"sub"}`, want: "no differences"},
		{name: "diff stat", tool: gitDiffTool(r, false), args: `{"base":"HEAD~1","head":"HEAD","stat_only":true}`, want: "a.txt"},
		{name: "diff direct", tool: gitDiffTool(r, false), args: `{"base":"HEAD~1","head":"HEAD","merge_base":false}`, want: "-two"},
		{name: "diff option as ref", tool: gitDiffTool(r, false), args: `{"base":"--output=/tmp/x","head":"HEAD"}`, wantErr: "not a valid ref"},
		{name: "diff range as ref", tool: gitDiffTool(r, false), args: `{"base":"HEAD~1..HEAD","head":"HEAD"}`, wantErr: "not a valid ref"},
		{name: "diff unknown ref", tool: gitDiffTool(r, false), args: `{"base":"nope","head":"HEAD"}`, wantErr: "git diff failed"},
		{name: "diff needs refs", tool: gitDiffTool(r, false), args: `{}`, wantErr: "missing required"},
		{name: "log", tool: gitLogTool(r), args: `{}`, want: "second"},
		{name: "log limit", tool: gitLogTool(r), args: `{"limit":1}`, want: "second"},
		{name: "log path", tool: gitLogTool(r), args: `{"path":"sub/b.go"}`, want: "first"},
		{name: "blame", tool: gitBlameTool(r), args: `{"path":"a.txt","start_line":2,"end_line":2}`, want: "TWO"},
		{name: "blame needs path", tool: gitBlameTool(r), args: `{}`, wantErr: "missing required"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := call(t, tc.tool, tc.args)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || !strings.Contains(out, tc.want) {
				t.Fatalf("out = %q, err = %v, want %q", out, err, tc.want)
			}
		})
	}
	if out, _ := call(t, gitLogTool(r), `{"limit":1}`); strings.Contains(out, "first") {
		t.Fatalf("limit ignored: %s", out)
	}
}

func TestGitOutputCap(t *testing.T) {
	dir := gitRepo(t)
	big := strings.Repeat("line of text that is long enough\n", 6000)
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "big"}} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	r, _ := NewRoot(dir)
	out, err := call(t, gitDiffTool(r, false), `{"base":"HEAD~1","head":"HEAD"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > maxGitOutput+100 || !strings.Contains(out, "bytes omitted") {
		t.Fatalf("output is %d bytes, want it capped near %d", len(out), maxGitOutput)
	}
	out, err = call(t, gitDiffTool(r, false), `{"base":"HEAD~1","head":"HEAD","line_numbers":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > maxGitOutput+100 || !strings.Contains(out, "bytes omitted") {
		t.Fatalf("numbered output is %d bytes, want it capped near %d", len(out), maxGitOutput)
	}
	// The tail survives the cap with the numbers counted from the start.
	if !strings.Contains(out, " 6000 +line of text") {
		t.Fatalf("numbered tail is wrong:\n%s", out[len(out)-200:])
	}
}

func TestNumberDiff(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "two hunks",
			in: "diff --git a/a.go b/a.go\nindex 1..2 100644\n--- a/a.go\n+++ b/a.go\n" +
				"@@ -1,3 +1,3 @@ func A()\n one\n-two\n+TWO\n three\n" +
				"@@ -10,2 +10,3 @@\n ten\n+new\n eleven\n",
			want: "diff --git a/a.go b/a.go\nindex 1..2 100644\n--- a/a.go\n+++ b/a.go\n" +
				"@@ -1,3 +1,3 @@ func A()\n    1  one\n      -two\n    2 +TWO\n    3  three\n" +
				"@@ -10,2 +10,3 @@\n   10  ten\n   11 +new\n   12  eleven\n",
		},
		{
			name: "removed only hunk",
			in:   "--- a/a.go\n+++ b/a.go\n@@ -4,3 +4,1 @@\n-x\n-y\n keep\n",
			want: "--- a/a.go\n+++ b/a.go\n@@ -4,3 +4,1 @@\n      -x\n      -y\n    4  keep\n",
		},
		{
			name: "content that looks like headers",
			in:   "--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n--- old\n+++ new\n",
			want: "--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n      --- old\n    1 +++ new\n",
		},
		{
			name: "one line hunks without counts",
			in:   "--- a/a.go\n+++ b/a.go\n@@ -7 +7 @@\n-old\n+new\n\\ No newline at end of file\n",
			want: "--- a/a.go\n+++ b/a.go\n@@ -7 +7 @@\n      -old\n    7 +new\n      \\ No newline at end of file\n",
		},
		{
			name: "new file and second file",
			in: "diff --git a/n.go b/n.go\nnew file mode 100644\n--- /dev/null\n+++ b/n.go\n@@ -0,0 +1,2 @@\n+a\n+b\n" +
				"diff --git a/m.go b/m.go\n--- a/m.go\n+++ b/m.go\n@@ -100,1 +100,2 @@\n x\n+y\n",
			want: "diff --git a/n.go b/n.go\nnew file mode 100644\n--- /dev/null\n+++ b/n.go\n@@ -0,0 +1,2 @@\n    1 +a\n    2 +b\n" +
				"diff --git a/m.go b/m.go\n--- a/m.go\n+++ b/m.go\n@@ -100,1 +100,2 @@\n  100  x\n  101 +y\n",
		},
		{
			name: "wide line numbers",
			in:   "@@ -123456,1 +123456,1 @@\n-a\n+b\n",
			want: "@@ -123456,1 +123456,1 @@\n      -a\n123456 +b\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := numberDiff(tt.in); got != tt.want {
				t.Errorf("numberDiff =\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

func TestGitDiffLineNumbers(t *testing.T) {
	dir := gitRepo(t)
	r, _ := NewRoot(dir)
	out, err := call(t, gitDiffTool(r, false), `{"base":"HEAD~1","head":"HEAD","line_numbers":true}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"+++ b/a.txt\n", "    1  one\n", "      -two\n", "    2 +TWO\n", "    3  three"} {
		if !strings.Contains(out, want) {
			t.Errorf("numbered diff lacks %q:\n%s", want, out)
		}
	}
	out, err = call(t, gitDiffTool(r, false), `{"base":"HEAD~1","head":"HEAD","line_numbers":true,"stat_only":true}`)
	if err != nil || !strings.Contains(out, "a.txt") || strings.Contains(out, "    1 ") {
		t.Errorf("stat_only with line_numbers = %q, %v", out, err)
	}
}
