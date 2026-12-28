package safetext

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// Model text is untrusted: an issue can instruct the model to write
// anything, so it is defused before it reaches a forge.

// mentionRe matches what forges turn into a notification: "@login" and
// "@org/team" at a word start.
var mentionRe = regexp.MustCompile(`(^|[^\w@])@([A-Za-z0-9][A-Za-z0-9_.-]*(?:/[A-Za-z0-9_.-]+)?)`)

// entityMentionRe matches an "@" written as an HTML character reference
// ("&#64;", "&#x40;", "&commat;") followed by a login: Markdown renderers
// decode those before they look for mentions.
var entityMentionRe = regexp.MustCompile(`(?i)(&(?:#0*64;?|#x0*40;?|commat;))([A-Za-z0-9])`)

// SafeText defuses model text for a comment body. Every @mention gets a
// zero width space after the "@", so nobody is notified (and an issue
// cannot make the model ping people), and so does an "@" written as an
// HTML character reference. Code is not exempt: telling code from text
// the way the forge's Markdown renderer does (fences with odd info
// strings, indented lines, escaped backticks, lists and quotes) is easy to
// get wrong in the direction that notifies, while a zero width space in a
// code sample of a comment only costs a reader a retype. Code meant to be
// applied (review suggestions, reproduction commands) is rendered with
// CodeBlock and never goes through SafeText. NoMarkers is applied as well.
func SafeText(s string) string {
	s = mentionRe.ReplaceAllString(s, "$1@\u200b$2")
	s = entityMentionRe.ReplaceAllString(s, "$1\u200b$2")
	return NoMarkers(s)
}

// NoMarkers breaks every HTML comment opener in s with a zero width
// space. Comment upserts find the bot's comment by a marker string in the
// raw body, code blocks included, so model text quoting a marker could
// otherwise make another step edit the wrong comment.
func NoMarkers(s string) string { return strings.ReplaceAll(s, "<!--", "<\u200b!--") }

var commentRe = regexp.MustCompile(`(?s)<!--.*?-->`)

// WithoutComments removes the complete HTML comments of s, such as markers
// and an issue form's hints. An unclosed opener stays; SafeText and NoMarkers
// break it.
func WithoutComments(s string) string { return commentRe.ReplaceAllString(s, " ") }

// OneLine collapses whitespace, for list items and titles.
func OneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// Code renders s as an inline code span, which forges never turn into a
// mention or a link. Backticks inside s get a longer delimiter.
func Code(s string) string {
	s = OneLine(s)
	fence := "`"
	for strings.Contains(s, fence) {
		fence += "`"
	}
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		return fence + " " + s + " " + fence
	}
	return fence + s + fence
}

// CodeBlock renders s as a fenced block whose fence no backtick run in s
// can close.
func CodeBlock(s, lang string) string {
	fence := Fence(s)
	return fence + lang + "\n" + strings.TrimRight(s, "\n") + "\n" + fence
}

// Fence returns a backtick fence longer than any backtick run in s, so the
// text cannot close the fence it is quoted in.
func Fence(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return strings.Repeat("`", max(3, longest+1))
}

// Clip cuts s to n runes and reports whether it did.
func Clip(s string, n int) (string, bool) {
	if utf8.RuneCountInString(s) <= n {
		return s, false
	}
	r := []rune(s)
	return string(r[:n]), true
}

// ClipText is Clip for callers that do not report the cut.
func ClipText(s string, n int) string {
	out, _ := Clip(s, n)
	return out
}

// Line renders model text as a single list line of at most n runes.
func Line(s string, n int) string {
	return SafeText(ClipText(OneLine(s), n))
}

// MaxCommentRunes is the comment size limit for a forge that names none
// (forge.Capabilities.MaxCommentRunes 0); it fits the common 65536
// character limits with room for the marker.
const MaxCommentRunes = 60000

// CommentLimit is the longest comment body caps allows.
func CommentLimit(caps forge.Capabilities) int {
	if caps.MaxCommentRunes > 0 {
		return caps.MaxCommentRunes
	}
	return MaxCommentRunes
}

// CapComment breaks markers in a rendered issue comment and cuts it to the
// forge's CommentLimit, saying so at the end when it did.
func CapComment(s string, caps forge.Capabilities) string {
	out, cut := Clip(NoMarkers(s), CommentLimit(caps))
	if cut {
		out += "\n\n[comment shortened to fit the code host's size limit]"
	}
	return out
}
