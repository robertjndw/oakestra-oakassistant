package features

import (
	"context"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// Helpers for publishers that render model output into forge comments.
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
// otherwise make another feature edit the wrong comment.
func NoMarkers(s string) string { return strings.ReplaceAll(s, "<!--", "<\u200b!--") }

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
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	return fence + lang + "\n" + strings.TrimRight(s, "\n") + "\n" + fence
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
		out += "\n\n[comment shortened to fit the forge's size limit]"
	}
	return out
}

// ValidLabelName reports whether l can name a forge label: not blank, at
// most featurekit.MaxLabelLen bytes and free of control characters.
func ValidLabelName(l string) bool {
	return strings.TrimSpace(l) != "" && len(l) <= featurekit.MaxLabelLen &&
		!strings.ContainsFunc(l, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// KeyBugReport is the dedupe key's last part of the automatic
// bug_enrichment job of an issue: issue_triage's follow-up and
// bug_enrichment's own bug label trigger both use it, so an issue that
// triage classifies as a bug and labels "bug" gets one enrichment job,
// not two.
const KeyBugReport = "bug"

// HasBotComment reports whether the bot already left a comment carrying
// marker on s.
func HasBotComment(ctx context.Context, fg forge.Forge, repo forge.Repo, s forge.Subject, marker string) (bool, error) {
	self, err := fg.Self(ctx)
	if err != nil {
		return false, err
	}
	cs, err := fg.ListSubjectComments(ctx, repo, s)
	if err != nil {
		return false, err
	}
	for _, c := range cs {
		if strings.EqualFold(c.Author.Login, self.Login) && forge.HasMarker(c.Body, marker) {
			return true, nil
		}
	}
	return false, nil
}

// ManualKey is the dedupe key of an admin API request on an issue. Issue
// content changes over time, so a later request must run again; the
// minute granularity only collapses a double click.
func ManualKey(now time.Time) string { return "manual:" + now.UTC().Format("200601021504") }

// Percent renders a confidence between 0 and 1.
func Percent(f float64) string { return strconv.Itoa(int(math.Round(f*100))) + "%" }
