package triageplan

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/issuekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
)

// CommandName is the comment command that asks for triage.
const CommandName = "triage"

// ArgThorough after the command ("/oak triage thorough") runs that one
// triage Thorough whatever the workflow's depth.
const ArgThorough = "thorough"

// Candidate is an assignee candidate after the publisher's checks.
type Candidate struct {
	Login  string
	Reason string
	Detail string
}

// Plan is what a triage renders and, in apply mode, writes.
type Plan struct {
	Res        featurekit.TriageResult
	Labels     []string
	Duplicates []featurekit.TriageDuplicate
	// closed marks the accepted duplicates that are closed issues.
	Closed     map[int]bool
	Areas      []string
	Candidates []Candidate
	Missing    []string
	Notes      []string

	Apply     bool
	Confident bool
	SetLabels []string
	// heldLabels counts labels apply mode left off the issue because the
	// confidence was below the threshold.
	HeldLabels int
	// needsInfo is the needs_info_label in the repository's spelling when
	// the issue carries it already or apply mode adds it (setLabels then
	// holds it too).
	NeedsInfo string
	Assign    string
	IssueType string
	Threshold float64
	// comment is the comment option in force.
	Comment string
	// trigger starts comment commands, for the fast triage's footer.
	Trigger string
}

// Changes reports whether apply mode writes anything besides the comment.
// The issue type counts only once the forge took it: Publish clears a
// refused one before this is asked.
func (p Plan) Changes() bool {
	return len(p.SetLabels) > 0 || p.Assign != "" || p.IssueType != ""
}

// WithoutIssueType is the plan for the case that the forge refuses the issue
// type: the same plan with no type set, so the comment does not claim one
// and the comment option and the follow-up judge what is left. It is the
// one place the rule lives; callers render and judge the copy exactly as
// they do the original.
func (p Plan) WithoutIssueType() Plan {
	p.IssueType = ""
	return p
}

// SkipComment returns the note that explains a comment the comment option
// leaves out, "" when the comment is posted. Suggest mode always posts:
// the comment is all it writes. when_needed posts whatever the changes
// cannot say on their own (duplicates, missing information, labels held
// back for low confidence), and also when nothing changes, so a triage
// never vanishes without a trace.
func (p Plan) SkipComment() string {
	if !p.Apply {
		return ""
	}
	switch p.Comment {
	case CommentNever:
		return "The repository's comment option is never; no comment was posted."
	case CommentWhenNeeded:
		if len(p.Duplicates) > 0 || len(p.Missing) > 0 || p.HeldLabels > 0 || !p.Changes() {
			return ""
		}
		return "The repository's comment option is when_needed and the comment had nothing the changes do not show " +
			"(no possible duplicates, no missing information, no labels held back); no comment was posted."
	default:
		return ""
	}
}

// Build checks every part of the model's result against what the forge says
// now: labels must exist (and pass the allow or deny list), duplicates must
// be issues of the repository other than the subject, candidates must be
// assignable. Whatever is dropped is noted, so the preview explains the
// comment. With apply it also decides what to set: labels the confidence
// (or the decision model) allows, an assignee when the issue has none, the
// forge's issue type that fits.
func Build(ctx context.Context, fg forge.Forge, repo forge.Repo, number int, opts Options, apply bool, res featurekit.TriageResult) (Plan, error) {
	p := Plan{Res: res, Apply: apply, Threshold: opts.Threshold(), Comment: opts.CommentMode()}
	p.Confident = res.Confidence >= p.Threshold

	is, err := fg.GetIssue(ctx, repo, number)
	if err != nil {
		return p, err
	}
	labels, err := fg.ListLabels(ctx, repo)
	if err != nil {
		return p, err
	}
	all := issuekit.LabelSet(labels)
	eligible := opts.Eligible(labels)
	for _, l := range res.Labels {
		k := strings.ToLower(strings.TrimSpace(l))
		lb, ok := eligible[k]
		switch {
		case !ok && all[k] != "":
			p.Notes = append(p.Notes, fmt.Sprintf("Dropped the label %q: the repository's label allow or deny list excludes it.", l))
		case !ok:
			p.Notes = append(p.Notes, fmt.Sprintf("Dropped the label %q: the repository has no such label.", safetext.ClipText(l, featurekit.MaxLabelLen)))
		case slices.Contains(p.Labels, lb.Name):
		case len(p.Labels) >= opts.MaxCount():
			p.Notes = append(p.Notes, fmt.Sprintf("Dropped the label %q: at most %d labels per issue.", lb.Name, opts.MaxCount()))
		default:
			p.Labels = append(p.Labels, lb.Name)
		}
	}

	if err := p.checkDuplicates(ctx, fg, repo, number, res.Duplicates); err != nil {
		return p, err
	}

	for _, a := range res.SuspectedArea {
		c := forge.CleanPath(a)
		if c == "" || c == ".." || strings.HasPrefix(c, "../") || strings.Contains(c, "/../") {
			p.Notes = append(p.Notes, fmt.Sprintf("Dropped the suspected path %q: not a repository path.", safetext.ClipText(a, 80)))
			continue
		}
		if !slices.Contains(p.Areas, c) {
			p.Areas = append(p.Areas, c)
		}
	}

	users, err := fg.ListAssignableUsers(ctx, repo)
	if err != nil {
		return p, err
	}
	self, err := fg.Self(ctx)
	if err != nil {
		return p, err
	}
	co, err := fg.Codeowners(ctx, repo)
	if err != nil {
		return p, err
	}
	var dropped []string
	p.Candidates, dropped = Rank(res.AssigneeCandidates, p.Areas, forge.ParseCodeowners(co), users, self.Login)
	for _, d := range dropped {
		p.Notes = append(p.Notes, fmt.Sprintf("Dropped the assignee candidate %q: not assignable in this repository.", safetext.ClipText(d, featurekit.MaxLoginLen)))
	}

	for _, m := range res.MissingInformation {
		if m = strings.TrimSpace(m); m != "" {
			p.Missing = append(p.Missing, m)
		}
	}

	if !p.Apply {
		return p, nil
	}
	// Each decided label already passed the threshold on its own. The
	// result's confidence is only the type's probability and says nothing
	// about a label.
	decided := decidedLabels(res, p.Threshold)
	for _, l := range p.Labels {
		switch {
		case issuekit.HasLabel(is.Labels, l):
		case p.Confident || decided[strings.ToLower(l)]:
			p.SetLabels = append(p.SetLabels, l)
		default:
			p.HeldLabels++
		}
	}
	p.planNeedsInfo(is, labels, opts.NeedsInfoLabel)
	if !p.Confident {
		what := "nothing was set"
		if len(p.SetLabels) > 0 {
			what = "only the labels the decision model rated at least that likely were set, and nobody was assigned"
		}
		p.Notes = append(p.Notes, fmt.Sprintf("Confidence %s is below the threshold of %s; %s.",
			issuekit.Percent(res.Confidence), issuekit.Percent(p.Threshold), what))
		return p, nil
	}
	switch {
	case !opts.AssignOn() || len(p.Candidates) == 0:
	case len(is.Assignees) > 0:
		// People decided already; the bot never overrides that.
		p.Notes = append(p.Notes, "The issue is assigned already, so nobody else was assigned.")
	default:
		p.Assign = p.Candidates[0].Login
	}
	if opts.TypeOn() {
		types, err := fg.ListIssueTypes(ctx, repo)
		if err != nil {
			return p, err
		}
		p.planIssueType(is, res.Type, types)
	}
	return p, nil
}

// checkDuplicates keeps the duplicates that are issues of the repository
// other than the subject. The newest open issues are known from one
// listing; anything else (a search match triage was shown, often closed)
// is looked up on its own, so a number the model made up is dropped even
// though Publish no longer knows which issues the search returned.
func (p *Plan) checkDuplicates(ctx context.Context, fg forge.Forge, repo forge.Repo, subject int, dups []featurekit.TriageDuplicate) error {
	if len(dups) == 0 {
		return nil
	}
	recent, err := fg.ListRecentIssues(ctx, repo, recentIssueHints)
	if err != nil {
		return err
	}
	open := map[int]bool{}
	for _, r := range recent {
		open[r.Number] = true
	}
	p.Closed = map[int]bool{}
	for _, d := range dups {
		switch {
		case d.Number == subject:
			p.Notes = append(p.Notes, fmt.Sprintf("Dropped the duplicate #%d: it is the issue itself.", d.Number))
			continue
		case slices.ContainsFunc(p.Duplicates, func(x featurekit.TriageDuplicate) bool { return x.Number == d.Number }):
			continue
		case open[d.Number]:
			p.Duplicates = append(p.Duplicates, d)
			continue
		}
		is, err := fg.GetIssue(ctx, repo, d.Number)
		switch {
		case errors.Is(err, forge.ErrNotFound):
			p.Notes = append(p.Notes, fmt.Sprintf("Dropped the duplicate #%d: the repository has no such issue.", d.Number))
		case err != nil:
			return err
		default:
			p.Duplicates = append(p.Duplicates, d)
			p.Closed[d.Number] = is.State != forge.StateOpen
		}
	}
	return nil
}

// planNeedsInfo adds the needs_info_label to a bug report that lacks
// information. The missing items count when the result is confident or
// when the decision model rated one of them at or above the threshold on
// its own, as with labels. The label bypasses the allow or deny list and
// max_labels: the admin named it explicitly, and it marks the report's
// state rather than classifying it.
func (p *Plan) planNeedsInfo(is forge.Issue, labels []forge.Label, name string) {
	name = strings.TrimSpace(name)
	if name == "" || p.Res.Type != featurekit.TypeBug || len(p.Missing) == 0 || !(p.Confident || decidedMissing(p.Res, p.Threshold)) {
		return
	}
	canon := issuekit.LabelSet(labels)[strings.ToLower(name)]
	switch {
	case canon == "":
		p.Notes = append(p.Notes, fmt.Sprintf("The needs_info_label %q is not a label of the repository, so it was not set.",
			safetext.ClipText(name, featurekit.MaxLabelLen)))
	case issuekit.HasLabel(is.Labels, canon):
		p.NeedsInfo = canon
	default:
		p.NeedsInfo = canon
		if !slices.Contains(p.SetLabels, canon) {
			p.SetLabels = append(p.SetLabels, canon)
		}
	}
}

// decidedMissing reports whether the decision model rated a missing item
// at least threshold likely.
func decidedMissing(res featurekit.TriageResult, threshold float64) bool {
	if res.Decisions == nil {
		return false
	}
	for _, p := range res.Decisions.Missing {
		if p >= threshold {
			return true
		}
	}
	return false
}

// issueTypeNames are the issue type names that fit each triage type, best
// first: GitHub's defaults (Bug, Feature, Task) and common custom ones.
// A question only gets a type called Question, "other" never gets one.
var issueTypeNames = map[string][]string{
	featurekit.TypeBug:      {"Bug"},
	featurekit.TypeFeature:  {"Feature", "Enhancement", "Feature request"},
	featurekit.TypeQuestion: {"Question"},
	featurekit.TypeDocs:     {"Documentation", "Docs", "Task"},
	featurekit.TypeChore:    {"Chore", "Maintenance", "Task"},
}

// PickIssueType returns the name of the issue type in types that fits the
// triage type typ, "" when none does.
func PickIssueType(typ string, types []forge.IssueType) string {
	for _, want := range issueTypeNames[typ] {
		for _, t := range types {
			if strings.EqualFold(strings.TrimSpace(t.Name), want) {
				return t.Name
			}
		}
	}
	return ""
}

// planIssueType picks the issue type to set. An issue that has one keeps
// it: like an assignee, a type someone chose is never overridden.
func (p *Plan) planIssueType(is forge.Issue, typ string, types []forge.IssueType) {
	if len(types) == 0 {
		return
	}
	name := PickIssueType(typ, types)
	switch {
	case name == "":
		p.Notes = append(p.Notes, fmt.Sprintf("No issue type of this repository fits the triage type %q, so none was set.", typ))
	case is.Type == "":
		p.IssueType = name
	case !strings.EqualFold(is.Type, name):
		p.Notes = append(p.Notes, fmt.Sprintf("The issue has the type %q already, so it was kept.", is.Type))
	}
}

// decidedLabels is the labels the decision model rated at least threshold
// likely, keyed by lower-cased name. Only the runner writes the decisions
// block (the agent's is stripped), so its ratings are the model's own.
func decidedLabels(res featurekit.TriageResult, threshold float64) map[string]bool {
	out := map[string]bool{}
	if res.Decisions == nil {
		return out
	}
	for name, p := range res.Decisions.Labels {
		if p >= threshold {
			out[strings.ToLower(strings.TrimSpace(name))] = true
		}
	}
	return out
}

// Rank orders assignee candidates deterministically: candidates the model
// named who own a suspected path in CODEOWNERS first (in its order), then
// owners of the suspected paths it did not name (in path order), then its
// other candidates (in its order). Only assignable users other than the
// bot remain; dropped lists the model's candidates that were not.
func Rank(cands []featurekit.AssigneeCandidate, areas []string, co forge.Codeowners, assignable []forge.User, self string) (ranked []Candidate, dropped []string) {
	canon := map[string]string{}
	for _, u := range assignable {
		if !strings.EqualFold(u.Login, self) {
			canon[strings.ToLower(u.Login)] = u.Login
		}
	}
	owners := map[string]string{} // lower login -> first owned area
	var ownerOrder []string
	for _, a := range areas {
		for _, o := range co.UserOwners(a) {
			k := strings.ToLower(o)
			if _, seen := owners[k]; !seen {
				owners[k] = a
				ownerOrder = append(ownerOrder, k)
			}
		}
	}
	seen := map[string]bool{}
	add := func(c Candidate) {
		k := strings.ToLower(c.Login)
		if !seen[k] {
			seen[k] = true
			ranked = append(ranked, c)
		}
	}
	var named []Candidate
	for _, c := range cands {
		login, ok := canon[strings.ToLower(strings.TrimPrefix(strings.TrimSpace(c.Login), "@"))]
		if !ok {
			dropped = append(dropped, c.Login)
			continue
		}
		named = append(named, Candidate{Login: login, Reason: c.Reason, Detail: c.Detail})
	}
	for _, c := range named {
		if area, ok := owners[strings.ToLower(c.Login)]; ok {
			add(Candidate{Login: c.Login, Reason: featurekit.ReasonCodeowner, Detail: "owns " + area})
		}
	}
	for _, k := range ownerOrder {
		if login, ok := canon[k]; ok {
			add(Candidate{Login: login, Reason: featurekit.ReasonCodeowner, Detail: "owns " + owners[k]})
		}
	}
	for _, c := range named {
		add(c)
	}
	if len(ranked) > featurekit.MaxCandidates {
		ranked = ranked[:featurekit.MaxCandidates]
	}
	return ranked, dropped
}

var reasonText = map[string]string{
	featurekit.ReasonCodeowner:    "code owner",
	featurekit.ReasonRecentAuthor: "recent author",
	featurekit.ReasonAreaExpert:   "knows the area",
	featurekit.ReasonOther:        "other",
}

var typeText = map[string]string{
	featurekit.TypeBug:      "Bug",
	featurekit.TypeFeature:  "Feature request",
	featurekit.TypeQuestion: "Question",
	featurekit.TypeDocs:     "Documentation",
	featurekit.TypeChore:    "Chore",
	featurekit.TypeOther:    "Other",
}

// Render writes the comment. Model text goes through SafeText, and
// logins and labels are code spans: a code span never notifies anyone,
// and in apply mode the assignment notifies the assignee by itself.
func Render(p Plan) string {
	var b strings.Builder
	b.WriteString("**OakAssistant triage**\n\n")
	t := typeText[p.Res.Type]
	if t == "" {
		t = "Other"
	}
	fmt.Fprintf(&b, "**Type:** %s (confidence %s)", t, issuekit.Percent(p.Res.Confidence))
	if p.IssueType != "" {
		fmt.Fprintf(&b, ", issue type set to %s", safetext.Code(p.IssueType))
	}
	b.WriteString("\n")
	// A Fast summary only recaps the type, labels and duplicates listed
	// right here, so the comment leaves it out.
	if d := p.Res.Decisions; d == nil || d.Depth != featurekit.DepthFast {
		summary, _ := safetext.Clip(strings.TrimSpace(p.Res.Summary), featurekit.MaxTriageSummary)
		b.WriteString("\n" + safetext.SafeText(summary) + "\n")
	}

	if len(p.Labels) > 0 {
		head := "Suggested labels"
		if p.Apply && p.HeldLabels == 0 {
			head = "Labels"
		}
		fmt.Fprintf(&b, "\n**%s:** %s\n", head, codes(p.Labels))
	}
	if len(p.Duplicates) > 0 {
		b.WriteString("\n**Possible duplicates:**\n")
		for _, d := range p.Duplicates {
			state := ""
			if p.Closed[d.Number] {
				state = " (closed)"
			}
			fmt.Fprintf(&b, "- #%d%s: %s\n", d.Number, state, safetext.Line(d.Reason, featurekit.MaxReasonLen))
		}
	}
	if len(p.Areas) > 0 {
		fmt.Fprintf(&b, "\n**Suspected area:** %s\n", codes(p.Areas))
	}
	if len(p.Candidates) > 0 {
		head := "Who could look at it"
		if p.Assign != "" {
			head = "Assigned " + safetext.Code(p.Assign) + ". Candidates"
		}
		fmt.Fprintf(&b, "\n**%s:**\n", head)
		for _, c := range p.Candidates {
			why := reasonText[c.Reason]
			if why == "" {
				why = "other"
			}
			if d := safetext.Line(c.Detail, featurekit.MaxReasonLen); d != "" {
				why += ": " + d
			}
			fmt.Fprintf(&b, "- %s (%s)\n", safetext.Code(c.Login), why)
		}
	}
	if len(p.Missing) > 0 {
		b.WriteString("\n**Missing information.** It would help if the reporter added:\n")
		for _, m := range p.Missing {
			fmt.Fprintf(&b, "- [ ] %s\n", safetext.Line(m, featurekit.MaxReasonLen))
		}
		if p.NeedsInfo != "" {
			fmt.Fprintf(&b, "\nLabeled %s until the report is complete.\n", safetext.Code(p.NeedsInfo))
		}
	}
	if d := p.Res.Decisions; d != nil && d.Depth == featurekit.DepthFast {
		fmt.Fprintf(&b, "\n<sub>Quick triage by a decision model. Comment %s for a look at the code.</sub>\n",
			safetext.Code(p.Trigger+" "+CommandName+" "+ArgThorough))
	}
	switch {
	case p.Apply && !p.Confident && len(p.SetLabels) > 0:
		fmt.Fprintf(&b, "\n<sub>The confidence is below this repository's threshold of %s, so OakAssistant set only the labels "+
			"the decision model rated at least that likely and assigned nobody.</sub>\n", issuekit.Percent(p.Threshold))
	case p.Apply && !p.Confident:
		fmt.Fprintf(&b, "\n<sub>The confidence is below this repository's threshold of %s, so OakAssistant set no labels "+
			"and assigned nobody.</sub>\n", issuekit.Percent(p.Threshold))
	case !p.Apply:
		b.WriteString("\n<sub>Suggestions only: OakAssistant changed nothing on this issue.</sub>\n")
	}
	return b.String()
}

func codes(items []string) string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = safetext.Code(s)
	}
	return strings.Join(out, ", ")
}

// recentIssueHints is how many of the newest open issues Prepare shows as
// duplicate candidates, after up to searchHints search matches.
const (
	recentIssueHints = 30
	searchHints      = 10
)

// labelEventWindow is how many of the newest label changes Prepare reads
// for examples and corrections: one request's worth.
const labelEventWindow = 100
