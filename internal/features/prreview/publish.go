package prreview

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// maxBodyRunes keeps the review body under GitHub's 65536 character
// limit with room for the marker.
const maxBodyRunes = 60000

// Marker is the hidden key in every review body this feature posts. It
// carries the head SHA, so a human (or a later tool) can tell which commit
// a review was about.
func Marker(headSHA string) string { return "oakassistant:" + featurekit.PRReviewID + ":" + headSHA }

// Publish implements features.Feature.
func (*Feature) Publish(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job, raw json.RawMessage, dryRun bool) (features.Preview, error) {
	res, err := decodeResult(raw)
	if err != nil {
		return features.Preview{}, features.Permanent(err)
	}
	if res.Verdict != featurekit.VerdictComment && res.Verdict != featurekit.VerdictRequestChanges {
		return features.Preview{}, features.Permanent(fmt.Errorf("the review verdict %q is not comment or request_changes", res.Verdict))
	}
	if job.HeadSHA == "" {
		return features.Preview{}, features.Permanent(fmt.Errorf("the job has no head commit"))
	}
	caps := fg.Capabilities()
	opts := parseOptions(job.Options)
	var notes []string

	lines := map[string]map[int]bool{}
	if caps.InlineReviews {
		diff, err := fg.GetPullDiff(ctx, repo.Repo, job.Subject.Number)
		if err != nil {
			return features.Preview{}, err
		}
		lines = forge.ChangedLines(diff)
	}

	findings := res.Findings
	if len(findings) > featurekit.MaxFindings {
		notes = append(notes, fmt.Sprintf("Kept the first %d of %d findings.", featurekit.MaxFindings, len(findings)))
		findings = findings[:featurekit.MaxFindings]
	}
	comments := make([]forge.ReviewComment, 0, len(findings))
	starts := map[string]int{}
	for _, f := range findings {
		c, cut, plain := renderFinding(f)
		if cut {
			notes = append(notes, fmt.Sprintf("Shortened the finding %q to the length limits.", clip(f.Title, 80)))
		}
		if plain {
			notes = append(notes, fmt.Sprintf("Showed the suggestion of the finding %q as text, because it contains a code fence line.", clip(f.Title, 80)))
		}
		comments = append(comments, c)
		if f.StartLine > 0 && f.StartLine < f.Line {
			starts[forge.CleanPath(f.Path)+":"+strconv.Itoa(f.Line)] = f.StartLine
		}
	}
	inline, folded := forge.SplitReviewComments(comments, lines)
	if len(folded) > 0 {
		notes = append(notes, fmt.Sprintf("%d finding(s) not on a changed line were folded into the review body.", len(folded)))
	}

	verdict := forge.VerdictComment
	var b strings.Builder
	fmt.Fprintf(&b, "**OakAssistant review** of %s\n\n", shortSHA(job.HeadSHA))
	summary, cut := clipRunes(strings.TrimSpace(res.Summary), featurekit.MaxSummaryLen)
	if cut {
		notes = append(notes, "Shortened the summary to the length limit.")
	}
	b.WriteString(features.SafeText(summary))
	if res.Verdict == featurekit.VerdictRequestChanges {
		if verdictAllowed(job.Mode, opts, caps) {
			verdict = forge.VerdictRequestChanges
		} else {
			b.WriteString("\n\n_The reviewer asked for changes before merging. This repository only lets OakAssistant comment, so the review does not block the merge._")
			notes = append(notes, "Posted request_changes as a comment (suggest mode, the request_changes option is off, or the forge cannot request changes).")
		}
	}
	body := forge.ReviewBody(b.String(), folded)
	if body, cut = clipRunes(body, maxBodyRunes); cut {
		body += "\n\n[review shortened to fit the forge's size limit]"
		notes = append(notes, "Shortened the review body to fit the forge's size limit.")
	}
	body += "\n\n" + forge.MarkerText(Marker(job.HeadSHA))

	preview := features.Preview{Kind: "review", Verdict: string(verdict), Body: body, Notes: notes}
	for _, c := range inline {
		pc := features.PreviewComment{Path: c.Path, Line: c.Line, Body: c.Body}
		pc.StartLine = starts[c.Path+":"+strconv.Itoa(c.Line)]
		preview.Comments = append(preview.Comments, pc)
	}
	if dryRun {
		return preview, nil
	}
	posted, err := fg.PostReview(ctx, repo.Repo, job.Subject.Number, forge.Review{HeadSHA: job.HeadSHA, Verdict: verdict, Body: body, Comments: inline})
	if err != nil {
		return features.Preview{}, err
	}
	preview.URL, preview.AlreadyPosted, preview.Posted = posted.URL, posted.AlreadyPosted, !posted.AlreadyPosted
	return preview, nil
}

var severityLabel = map[string]string{
	featurekit.SeverityCritical: "Critical",
	featurekit.SeverityMajor:    "Major",
	featurekit.SeverityMinor:    "Minor",
	featurekit.SeverityNit:      "Nit",
}

// renderFinding turns a finding into a review comment and reports whether
// it was shortened and whether the suggestion had to be shown as defused
// text. A suggestion becomes a GitHub suggestion block only for a single
// line, because the forge interface places comments on one line and a
// suggestion replaces exactly the commented range; a multi-line suggestion
// is shown as a plain code block instead of silently replacing the wrong
// lines. Title and body go through SafeText; the suggestion is code that
// may be applied, so it stays intact (see quotable).
func renderFinding(f featurekit.ReviewFinding) (forge.ReviewComment, bool, bool) {
	title, c1 := clipRunes(oneLine(f.Title), featurekit.MaxFindingTitle)
	body, c2 := clipRunes(strings.TrimSpace(f.Body), featurekit.MaxFindingBody)
	sugg, c3 := clipRunes(strings.TrimRight(f.Suggestion, "\n"), featurekit.MaxSuggestionLen)
	title, body = features.SafeText(title), features.SafeText(body)
	label := severityLabel[f.Severity]
	if label == "" {
		label = "Note"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**%s: %s**", label, title)
	multi := f.StartLine > 0 && f.StartLine < f.Line
	if multi {
		fmt.Fprintf(&b, " (lines %d-%d)", f.StartLine, f.Line)
	}
	b.WriteString("\n\n" + body)
	plain := strings.TrimSpace(sugg) != "" && !quotable(sugg)
	switch {
	case strings.TrimSpace(sugg) == "":
	case plain:
		fmt.Fprintf(&b, "\n\nSuggested replacement:\n\n%s", features.CodeBlock(features.SafeText(sugg), ""))
	default:
		// Only the bot's own marker is broken: the code stays applicable,
		// but cannot pose as the review of another head.
		sugg = strings.ReplaceAll(sugg, "<!-- oakassistant:", "<\u200b!-- oakassistant:")
		fence := codeFence(sugg)
		if multi {
			fmt.Fprintf(&b, "\n\nSuggested replacement for lines %d-%d:\n\n%s\n%s\n%s", f.StartLine, f.Line, fence, sugg, fence)
		} else {
			fmt.Fprintf(&b, "\n\n%ssuggestion\n%s\n%s", fence, sugg, fence)
		}
	}
	return forge.ReviewComment{Path: clip(f.Path, featurekit.MaxPathLen), Line: f.Line, Body: b.String()}, c1 || c2 || c3, plain
}

// fenceLineRe matches a line that could close a code fence in some
// container (list item, block quote), whatever its indentation.
var fenceLineRe = regexp.MustCompile("^[ \t>]*(?:`{3,}|~{3,})[ \t]*$")

// quotable reports whether s can be shown verbatim in a fenced block. Its
// own fence is longer than any backtick run in s, but the text before it
// (the body, the summary, other findings) may have left a fence open that
// the forge sees and this package does not; a line of s that closes such a
// fence would turn the rest of s into Markdown that notifies people. A
// suggestion without fence-like lines stays code whatever is open around
// it. Markdown line endings include a lone carriage return.
func quotable(s string) bool {
	lines := strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' })
	return !slices.ContainsFunc(lines, fenceLineRe.MatchString)
}

// codeFence returns a backtick fence longer than any backtick run in s, so
// the text cannot close the fence it is quoted in.
func codeFence(s string) string {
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

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func clipRunes(s string, n int) (string, bool) {
	if utf8.RuneCountInString(s) <= n {
		return s, false
	}
	r := []rune(s)
	return string(r[:n]), true
}

func clip(s string, n int) string {
	out, _ := clipRunes(s, n)
	return out
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
