package prreview

import (
	"cmp"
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

// Marker is the hidden key in every review body this feature posts. It
// carries the head SHA, so a human (or a later tool) can tell which commit
// a review was about.
func Marker(headSHA string) string { return "oakassistant:" + featurekit.PRReviewID + ":" + headSHA }

// Publish implements features.Feature.
func (*Feature) Publish(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job, raw json.RawMessage, dryRun bool) (features.Preview, error) {
	res, err := features.DecodeResult[featurekit.ReviewResult](raw, "the review result")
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
	opts := features.ParseOptions[Options](job.Options)
	var notes []string

	var lines map[string]map[int]int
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
	placed, placeNotes := place(findings, lines, caps.InlineReviews, opts)
	notes = append(notes, placeNotes...)

	commentTmpl, err := compileTemplate("comment_template", opts.CommentTemplate, DefaultCommentTemplate,
		CommentPlaceholders, MaxCommentTemplate, "suggestion")
	if err != nil {
		notes = append(notes, "Used the default comment layout because the comment_template option is invalid: "+err.Error()+".")
	}
	summaryTmpl, err := compileTemplate("summary_template", opts.SummaryTemplate, DefaultSummaryTemplate,
		SummaryPlaceholders, MaxSummaryTemplate, "findings")
	if err != nil {
		notes = append(notes, "Used the default summary layout because the summary_template option is invalid: "+err.Error()+".")
	}

	r := renderer{tmpl: commentTmpl, suggestions: caps.Suggestions}
	comments := make([]forge.ReviewComment, 0, len(placed))
	for _, p := range placed {
		if p.where == placeInline {
			comments = append(comments, forge.ReviewComment{Path: p.path, StartLine: p.start, Line: p.f.Line,
				Body: r.finding(p, true)})
		}
	}
	findingsBlock := r.sections(placed)
	notes = append(notes, r.notes...)

	verdict := forge.VerdictComment
	summary, cut := features.Clip(strings.TrimSpace(res.Summary), featurekit.MaxSummaryLen)
	if cut {
		notes = append(notes, "Shortened the summary to the length limit.")
	}
	verdictNote := ""
	if res.Verdict == featurekit.VerdictRequestChanges {
		if verdictAllowed(job.Mode, opts, caps) {
			verdict = forge.VerdictRequestChanges
		} else {
			verdictNote = "_The reviewer asked for changes before merging. This repository only lets OakAssistant comment, so the review does not block the merge._"
			notes = append(notes, "Posted request_changes as a comment (suggest mode, the request_changes option is off, or the forge cannot request changes).")
		}
	}
	body := summaryTmpl.render(map[string]string{
		"sha":          featurekit.ShortSHA(job.HeadSHA),
		"summary":      features.SafeText(summary),
		"verdict_note": verdictNote,
		"stats":        stats(findings),
		"findings":     findingsBlock,
	})
	if utf8.RuneCountInString(body) > forge.MaxReviewBodyRunes {
		notes = append(notes, "Shortened the review body to fit the forge's size limit.")
	}
	rv := forge.Review{HeadSHA: job.HeadSHA, Verdict: verdict, Body: body,
		Footer: forge.MarkerText(Marker(job.HeadSHA)), Comments: comments}

	preview := features.Preview{Kind: "review", Verdict: string(verdict), Notes: notes,
		Body: forge.ReviewBody(rv.Body, nil, rv.Footer), Comments: previewComments(comments)}
	if dryRun {
		return preview, nil
	}
	posted, err := fg.PostReview(ctx, repo.Repo, job.Subject.Number, rv)
	if err != nil {
		return features.Preview{}, err
	}
	preview.URL, preview.AlreadyPosted, preview.Posted = posted.URL, posted.AlreadyPosted, !posted.AlreadyPosted
	if !posted.AlreadyPosted {
		// What the forge accepted is what people see on the pull request,
		// so the stored preview shows that rather than the plan.
		preview.Body, preview.Comments = posted.Body, previewComments(posted.Inline)
		if n := len(posted.Folded); n > 0 {
			preview.Notes = append(preview.Notes, fmt.Sprintf("The forge did not accept %d inline comment(s); they were added to the review body instead.", n))
		}
	}
	// The bot reviewed, not the handle, so the forge would show the
	// handle's request as open for good. Taking it off also lets a new
	// request ask for another review once there is a new commit. The
	// review is out either way, so a failure is only a note.
	if clearHandleRequest(ctx, fg, repo.Repo, job.Subject.Number, nil) {
		preview.Notes = append(preview.Notes, "Could not take the review request for "+fg.Handle()+" off the pull request; remove it by hand if it is still shown.")
	}
	return preview, nil
}

func previewComments(cs []forge.ReviewComment) []features.PreviewComment {
	out := make([]features.PreviewComment, 0, len(cs))
	for _, c := range cs {
		out = append(out, features.PreviewComment{Path: c.Path, StartLine: c.StartLine, Line: c.Line, Body: c.Body})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Severities from most to least severe, with their labels.
var (
	severityRank = map[string]int{
		featurekit.SeverityCritical: 0,
		featurekit.SeverityMajor:    1,
		featurekit.SeverityMinor:    2,
		featurekit.SeverityNit:      3,
	}
	severityOrder = []string{featurekit.SeverityCritical, featurekit.SeverityMajor, featurekit.SeverityMinor, featurekit.SeverityNit}
	severityLabel = map[string]string{
		featurekit.SeverityCritical: "Critical",
		featurekit.SeverityMajor:    "Major",
		featurekit.SeverityMinor:    "Minor",
		featurekit.SeverityNit:      "Nit",
	}
)

// rank orders a severity; one the schema does not know sorts last.
func rank(severity string) int {
	if r, ok := severityRank[severity]; ok {
		return r
	}
	return len(severityRank)
}

// placement is where a finding ends up in the review.
type placement int

const (
	placeInline    placement = iota // a comment on its line or range
	placeGeneral                    // body section "General": no path
	placeFiles                      // body section "Files": line 0
	placeOutside                    // body section "Outside the diff"
	placeLines                      // body section "Line comments": forge without inline reviews
	placeCollapsed                  // collapsed body section: under the threshold or over the cap
)

// placed is a finding with its cleaned path and its place.
type placed struct {
	f     featurekit.ReviewFinding
	path  string
	where placement
	// start opens the range of an inline comment; 0 for a single line.
	start int
	// demoted marks a range that crosses hunks and was moved to its last
	// line, so its suggestion cannot replace the range.
	demoted bool
}

// isRange reports whether the finding asked for a range of lines.
func (p placed) isRange() bool { return p.f.StartLine > 0 && p.f.StartLine < p.f.Line }

// place decides where each finding goes, before anything is rendered,
// because the rendering depends on it (only an inline comment on a valid
// range can carry an applicable suggestion). The result is sorted by
// severity, then path and line, which is also the order of the comments.
func place(findings []featurekit.ReviewFinding, lines map[string]map[int]int, inlineReviews bool, opts Options) (out []placed, notes []string) {
	out = make([]placed, 0, len(findings))
	outside := 0
	for _, f := range findings {
		p := placed{f: f, path: forge.CleanPath(features.ClipText(f.Path, featurekit.MaxPathLen))}
		_, onDiff := lines[p.path][f.Line]
		switch {
		case p.path == "":
			p.where = placeGeneral
		case f.Line <= 0:
			p.where = placeFiles
		case !inlineReviews:
			p.where = placeLines
		case !onDiff:
			p.where = placeOutside
			outside++
		default:
			p.where = placeInline
			if p.isRange() {
				if forge.RangeInHunk(lines, p.path, f.StartLine, f.Line) {
					p.start = f.StartLine
				} else {
					p.demoted = true
					notes = append(notes, fmt.Sprintf("The finding %q spans lines %d-%d across separate parts of the diff, so it was placed on line %d and its suggestion shown as text.",
						features.ClipText(f.Title, 80), f.StartLine, f.Line, f.Line))
				}
			}
		}
		out = append(out, p)
	}
	if outside > 0 {
		notes = append(notes, fmt.Sprintf("%d finding(s) not on a changed line were placed in the review body.", outside))
	}
	slices.SortStableFunc(out, func(a, b placed) int {
		return cmp.Or(cmp.Compare(rank(a.f.Severity), rank(b.f.Severity)),
			cmp.Compare(a.path, b.path), cmp.Compare(a.f.Line, b.f.Line))
	})

	minRank, limit := opts.inlineMinRank(), opts.maxInline()
	below, over, kept := 0, 0, 0
	for i := range out {
		if out[i].where != placeInline {
			continue
		}
		switch {
		case rank(out[i].f.Severity) > minRank:
			out[i].where = placeCollapsed
			below++
		case kept >= limit:
			// Sorted most severe first, so the least severe overflow.
			out[i].where = placeCollapsed
			over++
		default:
			kept++
		}
	}
	if below > 0 {
		notes = append(notes, fmt.Sprintf("%d finding(s) below the inline severity threshold (%s) were placed in a collapsed section of the review body.",
			below, severityOrder[minRank]))
	}
	if over > 0 {
		notes = append(notes, fmt.Sprintf("Kept %d inline comment(s) (max_inline_comments); %d less severe finding(s) were placed in a collapsed section of the review body.",
			kept, over))
	}
	return out, notes
}

// stats counts the findings per severity, on one line.
func stats(findings []featurekit.ReviewFinding) string {
	if len(findings) == 0 {
		return "No findings."
	}
	counts := map[string]int{}
	for _, f := range findings {
		counts[f.Severity]++
	}
	var parts []string
	other := len(findings)
	for _, s := range severityOrder {
		if n := counts[s]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, s))
			other -= n
		}
	}
	if other > 0 {
		parts = append(parts, fmt.Sprintf("%d other", other))
	}
	return "Findings: " + strings.Join(parts, ", ")
}

// renderer renders findings with the comment template and collects the
// notes about what it had to change.
type renderer struct {
	tmpl compiledTemplate
	// suggestions is the forge's Capabilities.Suggestions.
	suggestions bool
	notes       []string
}

// sectionTitles are the body sections, in order.
var sectionTitles = []struct {
	where placement
	title string
}{
	{placeGeneral, "General"},
	{placeFiles, "Files"},
	{placeOutside, "Outside the diff"},
	{placeLines, "Line comments"},
}

// sections renders every finding that is not inline as the findings block
// of the review body. The collapsed section uses <details>; model text in
// it is Markdown that went through SafeText like everywhere else, so a
// stray "</details>" in it only ends the collapse early and cannot forge
// a mention or a marker.
func (r *renderer) sections(all []placed) string {
	var blocks []string
	for _, s := range sectionTitles {
		var items []string
		for _, p := range all {
			if p.where == s.where {
				items = append(items, r.finding(p, false))
			}
		}
		if len(items) > 0 {
			blocks = append(blocks, "#### "+s.title+"\n\n"+strings.Join(items, "\n\n"))
		}
	}
	var collapsed []string
	for _, p := range all {
		if p.where == placeCollapsed {
			collapsed = append(collapsed, r.finding(p, false))
		}
	}
	if n := len(collapsed); n > 0 {
		what := "1 more finding"
		if n > 1 {
			what = fmt.Sprintf("%d more findings", n)
		}
		blocks = append(blocks, "<details>\n<summary>"+what+" (lower severity or over the inline limit)</summary>\n\n"+
			strings.Join(collapsed, "\n\n")+"\n\n</details>")
	}
	return strings.Join(blocks, "\n\n")
}

// location renders where a finding points as a code span: path, path:line
// or path:start-end. Paths come from the model unchecked.
func (p placed) location() string {
	switch {
	case p.path == "":
		return ""
	case p.f.Line <= 0:
		return codeSpan(p.path)
	case p.isRange():
		return codeSpan(p.path + ":" + strconv.Itoa(p.f.StartLine) + "-" + strconv.Itoa(p.f.Line))
	default:
		return codeSpan(p.path + ":" + strconv.Itoa(p.f.Line))
	}
}

// codeSpan is features.Code with marker openers broken, because marker
// lookups search the raw body, code spans included.
func codeSpan(s string) string { return features.NoMarkers(features.Code(s)) }

// finding renders one finding with the comment template. inline is true
// for a comment that sits on its line or range; only such a comment can
// carry an applicable suggestion. In the body the location goes in front
// unless the template places the path itself. Title and body go through
// SafeText; the suggestion is code that may be applied, so it stays intact
// (see quotable).
func (r *renderer) finding(p placed, inline bool) string {
	f := p.f
	title, c1 := features.Clip(features.OneLine(f.Title), featurekit.MaxFindingTitle)
	body, c2 := features.Clip(strings.TrimSpace(f.Body), featurekit.MaxFindingBody)
	if c1 || c2 {
		r.notes = append(r.notes, fmt.Sprintf("Shortened the finding %q to the length limits.", features.ClipText(f.Title, 80)))
	}
	label := severityLabel[f.Severity]
	if label == "" {
		label = "Note"
	}
	lines := ""
	switch {
	case p.isRange():
		lines = fmt.Sprintf("lines %d-%d", f.StartLine, f.Line)
	case f.Line > 0:
		lines = fmt.Sprintf("line %d", f.Line)
	}
	path := ""
	if p.path != "" {
		path = codeSpan(p.path)
	}
	out := r.tmpl.render(map[string]string{
		"severity":   label,
		"title":      features.SafeText(title),
		"body":       features.SafeText(body),
		"suggestion": r.suggestion(p, inline && !p.demoted),
		"path":       path,
		"lines":      lines,
	})
	if loc := p.location(); !inline && loc != "" && !r.tmpl.uses("path") {
		out = loc + "\n\n" + out
	}
	return out
}

// suggestion renders the finding's suggestion. It becomes a suggestion
// block only on a forge that applies them (Capabilities.Suggestions) and
// when applicable is true (an inline comment whose
// range, if any, the forge accepts), no line of it could close a code
// fence and it was not cut at the length limit: a suggestion block
// replaces exactly the commented lines, so a shortened one would delete
// code when applied. Otherwise it is a plain code block that names the
// lines it was meant for.
func (r *renderer) suggestion(p placed, applicable bool) string {
	f := p.f
	sugg, cut := features.Clip(strings.TrimRight(f.Suggestion, "\n"), featurekit.MaxSuggestionLen)
	if strings.TrimSpace(sugg) == "" {
		return ""
	}
	title := features.ClipText(f.Title, 80)
	label := "Suggested replacement:"
	if p.isRange() {
		label = fmt.Sprintf("Suggested replacement for lines %d-%d:", f.StartLine, f.Line)
	}
	if !quotable(sugg) {
		r.notes = append(r.notes, fmt.Sprintf("Showed the suggestion of the finding %q as text, because it contains a code fence line.", title))
		return label + "\n\n" + features.CodeBlock(features.SafeText(sugg), "")
	}
	// Only the bot's own marker is broken: the code stays applicable, but
	// cannot pose as the review of another head.
	sugg = strings.ReplaceAll(sugg, markerOpener, "<\u200b!-- oakassistant:")
	fence := codeFence(sugg)
	if cut {
		r.notes = append(r.notes, fmt.Sprintf("The suggestion of the finding %q was cut at the length limit, so it is shown as text instead of a suggestion to apply.", title))
		label = strings.TrimSuffix(label, ":") + " (shortened to the length limit):"
	} else if applicable && r.suggestions {
		return fence + "suggestion\n" + sugg + "\n" + fence
	}
	return label + "\n\n" + fence + "\n" + sugg + "\n" + fence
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
