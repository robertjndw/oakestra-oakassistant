package forge

import (
	"regexp"
	"strconv"
	"strings"
)

// ChangedLines returns, per file, the new-side lines of a diff that an
// inline review comment can point at: added and context lines.
func ChangedLines(d Diff) map[string]map[int]bool {
	out := map[string]map[int]bool{}
	for _, f := range d.Files {
		DiffLines(f.Patch, f.Path, out)
	}
	return out
}

// CleanPath normalizes a path from a model or a user to the form diffs use.
func CleanPath(p string) string {
	return strings.TrimLeft(strings.TrimPrefix(strings.TrimSpace(p), "./"), "/")
}

var hunkRe = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// DiffLines adds the added and context lines of a unified diff to out, by
// new-side line number. A whole diff names its files in "+++ b/<path>"
// headers; a per-file patch has none and belongs to path. The hunk
// headers' line counts tell content from headers, so an added line that
// starts with "++" is not mistaken for a file header.
func DiffLines(diff, path string, out map[string]map[int]bool) {
	var line, oldLeft, newLeft int
	add := func() {
		if path == "" {
			return
		}
		if out[path] == nil {
			out[path] = map[int]bool{}
		}
		out[path][line] = true
	}
	for l := range strings.SplitSeq(diff, "\n") {
		l = strings.TrimSuffix(l, "\r")
		if oldLeft > 0 || newLeft > 0 {
			switch {
			case strings.HasPrefix(l, "+"):
				add()
				line++
				newLeft--
			case strings.HasPrefix(l, "-"):
				oldLeft--
			case strings.HasPrefix(l, `\`): // "\ No newline at end of file"
			default:
				add()
				line++
				oldLeft--
				newLeft--
			}
			continue
		}
		if m := hunkRe.FindStringSubmatch(l); m != nil {
			oldLeft, newLeft = hunkCount(m[1]), hunkCount(m[3])
			line, _ = strconv.Atoi(m[2])
			continue
		}
		switch {
		case strings.HasPrefix(l, "diff --git "):
			path = ""
		case strings.HasPrefix(l, "+++ "):
			p := strings.TrimPrefix(l, "+++ ")
			if p == "/dev/null" {
				path = ""
			} else {
				path = strings.TrimPrefix(p, "b/")
			}
		}
	}
}

// hunkCount reads a hunk length, which a one-line hunk leaves out.
func hunkCount(s string) int {
	if s == "" {
		return 1
	}
	n, _ := strconv.Atoi(s)
	return n
}

// SplitReviewComments separates the comments that can sit on a changed
// line from the ones that must go into the body. Comments with an empty
// body are dropped.
func SplitReviewComments(comments []ReviewComment, lines map[string]map[int]bool) (inline, folded []ReviewComment) {
	for _, c := range comments {
		c.Path = CleanPath(c.Path)
		c.Body = strings.TrimSpace(c.Body)
		if c.Body == "" {
			continue
		}
		if c.Line > 0 && lines[c.Path][c.Line] {
			inline = append(inline, c)
		} else {
			folded = append(folded, c)
		}
	}
	return inline, folded
}

// ReviewBody is the review text with the folded comments appended as a
// list, so nothing the reviewer said is lost when a line cannot take it.
// body and the comment bodies must already be safe Markdown; the paths
// come from the model unchecked, so they are rendered as code spans they
// cannot leave.
func ReviewBody(body string, folded []ReviewComment) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(body))
	if len(folded) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("Other notes:")
		for _, c := range folded {
			switch {
			case c.Path == "":
				b.WriteString("\n- " + c.Body)
			case c.Line > 0:
				b.WriteString("\n- " + codeSpan(c.Path+":"+strconv.Itoa(c.Line)) + ": " + c.Body)
			default:
				b.WriteString("\n- " + codeSpan(c.Path) + ": " + c.Body)
			}
		}
	}
	return b.String()
}

// codeSpan renders s as an inline code span on one line, delimited by a
// backtick run longer than any inside s, so s can neither end the span nor
// start a new line of Markdown. A marker opener is broken because marker
// lookups search the raw body, code spans included.
func codeSpan(s string) string {
	s = strings.ReplaceAll(strings.Join(strings.Fields(s), " "), "<!--", "<\u200b!--")
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		return fence + " " + s + " " + fence
	}
	return fence + s + fence
}
