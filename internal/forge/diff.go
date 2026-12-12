package forge

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ChangedLines returns, per file, the new-side lines of a diff that an
// inline review comment can point at (added and context lines), each with
// the 1-based index of the hunk it belongs to in its file.
func ChangedLines(d Diff) map[string]map[int]int {
	out := map[string]map[int]int{}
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
// new-side line number, with the 1-based index of their hunk within the
// file, so a range can be checked against hunk boundaries (a forge only
// accepts a multi-line comment inside one hunk). A whole diff names its
// files in "+++ b/<path>" headers; a per-file patch has none and belongs
// to path. The hunk headers' line counts tell content from headers, so an
// added line that starts with "++" is not mistaken for a file header.
func DiffLines(diff, path string, out map[string]map[int]int) {
	var line, oldLeft, newLeft, hunk int
	add := func() {
		if path == "" {
			return
		}
		if out[path] == nil {
			out[path] = map[int]int{}
		}
		out[path][line] = hunk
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
			hunk++
			continue
		}
		switch {
		case strings.HasPrefix(l, "diff --git "):
			path, hunk = "", 0
		case strings.HasPrefix(l, "+++ "):
			p := strings.TrimPrefix(l, "+++ ")
			if p == "/dev/null" {
				path = ""
			} else {
				path = strings.TrimPrefix(p, "b/")
			}
			hunk = 0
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

// RangeInHunk reports whether lines start to end of path are both on the
// new side of the diff and in the same hunk, which is what a forge needs
// to accept a multi-line comment. It is false for start >= end.
func RangeInHunk(lines map[string]map[int]int, path string, start, end int) bool {
	if start <= 0 || start >= end {
		return false
	}
	a, ok1 := lines[path][start]
	b, ok2 := lines[path][end]
	return ok1 && ok2 && a == b
}

// IsRange reports whether c spans several lines.
func (c ReviewComment) IsRange() bool { return c.StartLine > 0 && c.StartLine < c.Line }

// normalizeComment cleans the path and body and drops a StartLine that
// does not start a range before Line.
func normalizeComment(c ReviewComment) ReviewComment {
	c.Path = CleanPath(c.Path)
	c.Body = strings.TrimSpace(c.Body)
	if !c.IsRange() {
		c.StartLine = 0
	}
	return c
}

// SplitReviewComments separates the comments that can sit on the diff from
// the ones that must go into the body. A comment is inline when its line
// is on the new side of the diff and, for a range, when the whole range is
// in one hunk. A range that is not is folded whole rather than shortened
// to its last line: its body may carry a suggestion that replaces exactly
// the range, which on a single line would replace the wrong code. Choosing
// a different anchor is up to the caller. Comments with an empty body are
// dropped.
func SplitReviewComments(comments []ReviewComment, lines map[string]map[int]int) (inline, folded []ReviewComment) {
	for _, c := range comments {
		c = normalizeComment(c)
		if c.Body == "" {
			continue
		}
		_, onDiff := lines[c.Path][c.Line]
		if c.Line > 0 && onDiff && (!c.IsRange() || RangeInHunk(lines, c.Path, c.StartLine, c.Line)) {
			inline = append(inline, c)
		} else {
			folded = append(folded, c)
		}
	}
	return inline, folded
}

// SplitAnchored is SplitReviewComments for a forge that leaves the diff
// check to the caller and to its own API: every comment with a line stays
// inline, the others are folded.
func SplitAnchored(comments []ReviewComment) (inline, folded []ReviewComment) {
	for _, c := range comments {
		c = normalizeComment(c)
		if c.Body == "" {
			continue
		}
		if c.Line > 0 {
			inline = append(inline, c)
		} else {
			folded = append(folded, c)
		}
	}
	return inline, folded
}

// MaxReviewBodyRunes caps a review body, footer excluded. It fits the
// common 65536 character limits (GitHub's among them) with room for the
// footer.
const MaxReviewBodyRunes = 60000

// reviewShortened ends a body that was clipped to MaxReviewBodyRunes.
const reviewShortened = "\n\n[review shortened to fit the forge's size limit]"

// foldedHeader introduces the folded comments in a review body.
const foldedHeader = "Could not be placed on a line:"

// ReviewBody is the review text with the folded comments appended as a
// list, so nothing the reviewer said is lost when a line cannot take it.
// The result is clipped to MaxReviewBodyRunes and the footer (typically
// the bot's marker) follows after a blank line, so the footer is always
// last and survives the cut. body and the comment bodies must already be
// safe Markdown; the paths come from the model unchecked, so they are
// rendered as code spans they cannot leave.
func ReviewBody(body string, folded []ReviewComment, footer string) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(body))
	if len(folded) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(foldedHeader)
		for _, c := range folded {
			switch {
			case c.Path == "":
				b.WriteString("\n- " + c.Body)
			case c.IsRange():
				b.WriteString("\n- " + codeSpan(c.Path+":"+strconv.Itoa(c.StartLine)+"-"+strconv.Itoa(c.Line)) + ": " + c.Body)
			case c.Line > 0:
				b.WriteString("\n- " + codeSpan(c.Path+":"+strconv.Itoa(c.Line)) + ": " + c.Body)
			default:
				b.WriteString("\n- " + codeSpan(c.Path) + ": " + c.Body)
			}
		}
	}
	out := clipReviewBody(b.String())
	if footer = strings.TrimSpace(footer); footer != "" {
		if out != "" {
			out += "\n\n"
		}
		out += footer
	}
	return out
}

// clipReviewBody keeps s within MaxReviewBodyRunes, notice included.
func clipReviewBody(s string) string {
	if utf8.RuneCountInString(s) <= MaxReviewBodyRunes {
		return s
	}
	keep := MaxReviewBodyRunes - utf8.RuneCountInString(reviewShortened)
	n := 0
	for i := range s {
		if n == keep {
			return strings.TrimRightFunc(s[:i], unicode.IsSpace) + reviewShortened
		}
		n++
	}
	return s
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
