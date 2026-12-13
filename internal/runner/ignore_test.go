package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The matcher has to agree with git, which is what decides elsewhere what
// an ignored file is. Every path is checked the way the walk asks: parents
// first, and nothing below an ignored directory.
func TestIgnoredAgreesWithGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ignores := map[string]string{
		"": strings.Join([]string{
			"# comment", "", "*.log", "!keep.log", "/build", "node_modules/", "docs/*.tmp", "**/cache/", "a/**/z.txt",
			"vendor/**", "!vendor/keep/", "foo[0-9].txt", "[!a]bc.txt", `\#literal`, `\!bang`, "trail.txt   ", `space\ `,
			"dir/", "*.o", "nested/deep/file.bin", "**/everywhere.txt", "one/*/three", "q?.md", "sub/", "CRLF.txt\r",
		}, "\n") + "\n",
		"pkg":       "!*.log\n/local.txt\ngen/\n*.o\n!important.o\n",
		"pkg/inner": "*.log\n/build\n",
	}
	paths := []string{
		"x.log", "keep.log", "build/out.txt", "src/build", "node_modules/a/b.js", "src/node_modules/c.js",
		"docs/a.tmp", "docs/sub/a.tmp", "cache/x", "a/cache/x", "a/z.txt", "a/b/z.txt", "a/b/c/z.txt", "b/a/z.txt",
		"vendor/x/y.go", "vendor/keep/z.go", "foo1.txt", "fooa.txt", "abc.txt", "xbc.txt", "#literal", "!bang",
		"trail.txt", "space ", "dir/f", "src/dir/f", "main.o", "nested/deep/file.bin", "other/nested/deep/file.bin",
		"everywhere.txt", "p/q/everywhere.txt", "one/two/three", "one/two/x/three", "one/three", "qa.md", "qab.md", "sub/x",
		"CRLF.txt", "pkg/x.log", "pkg/local.txt", "pkg/sub/local.txt", "pkg/gen/a.go", "pkg/a.o", "pkg/important.o",
		"pkg/inner/y.log", "pkg/inner/build", "pkg/inner/sub/build", "pkg/inner/keep.log", "plain.txt", "pkg/plain.go",
	}
	dir := t.TempDir()
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = gitEnv()
		out, err := cmd.Output()
		return string(out), err
	}
	if _, err := run("init", "-q"); err != nil {
		t.Fatal(err)
	}
	files := map[string]*ignoreFile{}
	for base, content := range ignores {
		if err := os.MkdirAll(filepath.Join(dir, base), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, base, ".gitignore"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		files[base] = parseIgnore(base, []byte(content))
	}
	for _, p := range paths {
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, p), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Ours: walk down from the root as the collector does.
	ours := func(p string) bool {
		segs := strings.Split(p, "/")
		var stack []*ignoreFile
		for i := range segs {
			parent := strings.Join(segs[:i], "/")
			if f, ok := files[parent]; ok {
				stack = append(stack, f)
			}
			if ignored(stack, strings.Join(segs[:i+1], "/"), i < len(segs)-1) {
				return true
			}
		}
		return false
	}
	out, err := run("ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		t.Fatal(err)
	}
	kept := strings.Split(strings.TrimRight(out, "\x00"), "\x00")
	for _, p := range paths {
		gitIgnores := !slices.Contains(kept, p)
		if got := ours(p); got != gitIgnores {
			t.Errorf("%q: ignored = %v, git says %v", p, got, gitIgnores)
		}
	}
}

func TestIgnoreMatchIsBounded(t *testing.T) {
	f := parseIgnore("", []byte(strings.Repeat("**/a/", 12)+"b\n"))
	if ignored([]*ignoreFile{f}, strings.Repeat("a/", 60)+"c", false) {
		t.Error("matched")
	}
}
