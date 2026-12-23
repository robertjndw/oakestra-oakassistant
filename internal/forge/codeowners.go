package forge

import (
	"regexp"
	"slices"
	"strings"
)

// Codeowners is a parsed CODEOWNERS file. GitHub, GitLab and Gitea share
// the core format: one gitignore-style pattern per line followed by
// owners, and the last matching line wins.
type Codeowners struct {
	rules []codeownersRule
}

type codeownersRule struct {
	re     *regexp.Regexp
	owners []string
}

// ParseCodeowners parses text. Lines it cannot understand (GitLab
// sections, broken patterns) are skipped rather than failing the file: a
// partial ownership map is still useful for ranking.
func ParseCodeowners(text string) Codeowners {
	var c Codeowners
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if i := strings.Index(line, " #"); i >= 0 {
			line = line[:i]
		}
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "[") || strings.HasPrefix(line, "^[") {
			continue
		}
		fields := strings.Fields(line)
		re, err := codeownersPattern(fields[0])
		if err != nil {
			continue
		}
		c.rules = append(c.rules, codeownersRule{re: re, owners: fields[1:]})
	}
	return c
}

// UserOwners returns the user logins (without "@") that own path, in the
// file's order. Teams ("@org/team") and e-mail owners are left out:
// neither can be assigned an issue. A matching line without owners
// un-owns the path, as on GitHub.
func (c Codeowners) UserOwners(path string) []string {
	path = strings.TrimPrefix(CleanPath(path), "/")
	for _, r := range slices.Backward(c.rules) {
		if !r.re.MatchString(path) {
			continue
		}
		var out []string
		for _, o := range r.owners {
			login, ok := strings.CutPrefix(o, "@")
			if ok && login != "" && !strings.Contains(login, "/") {
				out = append(out, login)
			}
		}
		return out
	}
	return nil
}

var matchAll = regexp.MustCompile(`^.*$`)

// PathPattern compiles a CODEOWNERS pattern into a matcher of
// slash-separated repository paths: docs/** or docs/ for everything beneath
// docs, *.md for a name at any depth, /*.md at the top only.
func PathPattern(p string) (*regexp.Regexp, error) { return codeownersPattern(p) }

// codeownersPattern turns a gitignore-style pattern into a regexp over
// slash-separated repository paths. A pattern matches a path or any path
// below it; without a slash other than a trailing one it matches at any
// depth.
func codeownersPattern(p string) (*regexp.Regexp, error) {
	anchored := strings.HasPrefix(p, "/")
	p = strings.TrimPrefix(p, "/")
	// A trailing slash limits the pattern to directories. Suspected areas
	// name directories without one, so the directory itself matches too.
	p = strings.TrimSuffix(p, "/")
	if p == "" {
		return matchAll, nil
	}
	if strings.Contains(p, "/") {
		anchored = true
	}
	var b strings.Builder
	b.WriteString("^")
	if !anchored {
		b.WriteString("(?:.*/)?")
	}
	for i := 0; i < len(p); i++ {
		switch ch := p[i]; {
		case ch == '*' && i+1 < len(p) && p[i+1] == '*':
			i++
			if i+1 < len(p) && p[i+1] == '/' {
				i++
				b.WriteString("(?:.*/)?")
			} else {
				b.WriteString(".*")
			}
		case ch == '*':
			b.WriteString("[^/]*")
		case ch == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(p[i : i+1]))
		}
	}
	b.WriteString("(?:/.*)?$")
	return regexp.Compile(b.String())
}
