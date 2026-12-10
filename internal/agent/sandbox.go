package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Root confines paths to the repository checkout. Every file tool resolves
// its path through Root, so "..", absolute paths elsewhere and symlinks that
// point out of the checkout are refused the same way.
type Root struct {
	dir string // absolute, symlinks resolved
}

// NewRoot returns a Root for dir, which must exist.
func NewRoot(dir string) (Root, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Root{}, err
	}
	// The root itself is resolved too: every later check compares resolved
	// paths, and temp dirs on macOS sit behind the /var symlink.
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return Root{}, fmt.Errorf("agent: workspace root: %w", err)
	}
	fi, err := os.Stat(resolved)
	if err != nil || !fi.IsDir() {
		return Root{}, fmt.Errorf("agent: workspace root %q is not a directory", dir)
	}
	return Root{dir: resolved}, nil
}

// Dir is the real path of the checkout.
func (r Root) Dir() string { return r.dir }

// errEscape is the single message for every path outside the checkout, so
// the model learns one rule.
func errEscape(p string) error {
	return argErrorf("path %q is outside the repository; use a path relative to the repository root", p)
}

func errGit(p string) error {
	return argErrorf("path %q is inside .git, which is not readable; use git_log, git_diff or git_blame instead", p)
}

// Resolve maps a model-supplied path to a real path inside the checkout and
// returns it with its slash-separated path relative to the root ("." for the
// root). The path may not exist; then its nearest existing parent decides.
// The .git directory is refused: its config can hold clone credentials.
func (r Root) Resolve(p string) (abs, rel string, err error) {
	if strings.ContainsRune(p, 0) {
		return "", "", argErrorf("path contains a NUL byte")
	}
	p = strings.TrimSpace(p)
	if p == "" {
		p = "."
	}
	candidate := filepath.Join(r.dir, p)
	if filepath.IsAbs(p) {
		candidate = filepath.Clean(p)
		// An absolute path may spell the checkout through a symlink the
		// model saw (for example /tmp vs /private/tmp).
		if !within(r.dir, candidate) {
			if res, err := filepath.EvalSymlinks(filepath.Dir(candidate)); err == nil {
				candidate = filepath.Join(res, filepath.Base(candidate))
			}
		}
	}
	if !within(r.dir, candidate) {
		return "", "", errEscape(p)
	}

	// Resolve symlinks on the longest existing prefix; the remainder does
	// not exist and cannot contain links.
	prefix, suffix := candidate, ""
	for {
		res, err := filepath.EvalSymlinks(prefix)
		if err == nil {
			abs = filepath.Join(res, suffix)
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", "", argErrorf("cannot resolve path %q: %v", p, err)
		}
		if _, lerr := os.Lstat(prefix); lerr == nil {
			// Exists but does not resolve: a dangling symlink, whose target
			// could be anywhere.
			return "", "", errEscape(p)
		}
		parent := filepath.Dir(prefix)
		if parent == prefix || !within(r.dir, parent) {
			return "", "", errEscape(p)
		}
		suffix = filepath.Join(filepath.Base(prefix), suffix)
		prefix = parent
	}
	if !within(r.dir, abs) {
		return "", "", errEscape(p)
	}
	rel, err = filepath.Rel(r.dir, abs)
	if err != nil {
		return "", "", errEscape(p)
	}
	rel = filepath.ToSlash(rel)
	if rel == ".git" || strings.HasPrefix(rel, ".git/") {
		return "", "", errGit(p)
	}
	return abs, rel, nil
}

func within(root, p string) bool {
	if p == root {
		return true
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
