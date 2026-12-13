package runner

import (
	"path"
	"slices"
	"strings"
)

// maxIgnoreFileBytes bounds one .gitignore the change collection reads.
const maxIgnoreFileBytes = 256 << 10

// ignoreRule is one pattern line of a .gitignore.
type ignoreRule struct {
	// segs is the pattern split at slashes; a pattern without a slash
	// matches a name at any depth and so starts with "**".
	segs    []string
	negate  bool
	dirOnly bool
}

// ignoreFile holds the rules of the .gitignore in the directory base
// ("" for the root, otherwise a slash-separated path).
type ignoreFile struct {
	base  string
	rules []ignoreRule
}

// parseIgnore reads a .gitignore the way git does: blank lines and
// comments are skipped, "!" negates, a trailing slash restricts the
// pattern to directories, and a slash anywhere else anchors it to the
// file's directory. The change collection evaluates the patterns itself
// instead of asking git, because git must not run against a working tree
// the sandbox user can write, and its own checkout no longer has the
// tree's .gitignore files.
func parseIgnore(base string, raw []byte) *ignoreFile {
	f := &ignoreFile{base: base}
	for line := range strings.SplitSeq(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Trailing spaces count only when a backslash quotes them.
		for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, `\ `) {
			line = strings.TrimSuffix(line, " ")
		}
		var r ignoreRule
		if strings.HasPrefix(line, "!") {
			r.negate, line = true, line[1:]
		}
		if rest, ok := strings.CutSuffix(line, "/"); ok {
			r.dirOnly, line = true, rest
		}
		anchored := strings.Contains(line, "/")
		line = strings.TrimPrefix(line, "/")
		if line == "" {
			continue
		}
		// path.Match negates a class with "^" only.
		line = strings.ReplaceAll(line, "[!", "[^")
		if anchored {
			r.segs = strings.Split(line, "/")
		} else {
			r.segs = []string{"**", line}
		}
		f.rules = append(f.rules, r)
	}
	return f
}

// ignored reports whether rel (slash-separated, relative to the tree's
// root) is ignored by the stack of .gitignore files from the root down to
// its directory. As in git the deepest file wins, within a file the last
// matching line, and a negated match means not ignored. It does not look
// at parent directories: the walk never asks about a path below an
// ignored directory.
func ignored(stack []*ignoreFile, rel string, isDir bool) bool {
	for _, f := range slices.Backward(stack) {
		sub := rel
		if f.base != "" {
			sub = strings.TrimPrefix(rel, f.base+"/")
		}
		segs := strings.Split(sub, "/")
		for _, r := range slices.Backward(f.rules) {
			if r.dirOnly && !isDir {
				continue
			}
			steps := maxIgnoreSteps
			if matchSegments(r.segs, segs, &steps) {
				return !r.negate
			}
		}
	}
	return false
}

// maxIgnoreSteps bounds the work one pattern may cost on one path. A
// pattern of many "**" would otherwise try every split of a deep path; out
// of steps it simply does not match.
const maxIgnoreSteps = 10_000

// matchSegments matches a pattern against a path, both split at slashes:
// "**" stands for any number of directories, also none, and every other
// segment matches one name with shell wildcards (a "*" never crosses a
// slash). A segment path.Match cannot parse matches nothing.
func matchSegments(pat, segs []string, steps *int) bool {
	*steps--
	if *steps < 0 {
		return false
	}
	if len(pat) == 0 {
		return len(segs) == 0
	}
	if pat[0] == "**" {
		if len(pat) == 1 {
			// "dir/**" is everything inside dir, not dir itself.
			return len(segs) > 0
		}
		for i := range len(segs) + 1 {
			if matchSegments(pat[1:], segs[i:], steps) {
				return true
			}
		}
		return false
	}
	if len(segs) == 0 {
		return false
	}
	if ok, err := path.Match(pat[0], segs[0]); err != nil || !ok {
		return false
	}
	return matchSegments(pat[1:], segs[1:], steps)
}
