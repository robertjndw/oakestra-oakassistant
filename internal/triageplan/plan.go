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
	Login  string `json:"login"`
	Reason string `json:"reason"`
	Detail string `json:"detail"`
}

// Plan is what a triage comes to once the forge was asked again: the
// vetted lists the comment names and what the steps after it may write.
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

	Confident bool
	// SetLabels are the labels to add: chosen labels the issue lacks that
	// the confidence (or the decision model) allows, and the needs_info
	// label when it applies.
	SetLabels []string
	// NeedsInfo is the needs_info_label in the repository's spelling when
	// the report lacks information and the label should be on (SetLabels
	// holds it too unless the issue carries it already).
	NeedsInfo string
	Assign    string
	IssueType string
	Threshold float64
	// trigger starts comment commands, for the fast triage's footer.
	Trigger string
}

// Build checks every part of the model's result against what the forge says
// now: labels must exist (and pass the allow or deny list), duplicates must
// be issues of the repository other than the subject, candidates must be
// assignable. Whatever is dropped is noted, so the preview explains the
// comment. It also works out what the steps after it may write, whether or
// not the workflow has such steps: labels the confidence (or the decision
// model) allows, an assignee when the issue has none, the forge's issue type
// that fits when it has none.
func Build(ctx context.Context, fg forge.Forge, repo forge.Repo, number int, opts Options, res featurekit.TriageResult) (Plan, error) {
	p := Plan{Res: res, Threshold: opts.Threshold()}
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

	// Each decided label already passed the threshold on its own. The
	// result's confidence is only the type's probability and says nothing
	// about a label.
	decided := decidedLabels(res, p.Threshold)
	for _, l := range p.Labels {
		switch {
		case issuekit.HasLabel(is.Labels, l):
		case p.Confident || decided[strings.ToLower(l)]:
			p.SetLabels = append(p.SetLabels, l)
		}
	}
	p.planNeedsInfo(is, labels, opts.NeedsInfoLabel)
	if !p.Confident {
		what := "no labels, assignee or issue type"
		if len(p.SetLabels) > 0 {
			what = "only the labels the decision model rated at least that likely, and no assignee or issue type"
		}
		p.Notes = append(p.Notes, fmt.Sprintf("Confidence %s is below the threshold of %s, so the triage offers %s.",
			issuekit.Percent(res.Confidence), issuekit.Percent(p.Threshold), what))
		return p, nil
	}
	switch {
	case len(p.Candidates) == 0:
	case len(is.Assignees) > 0:
		// People decided already; the bot never overrides that.
		p.Notes = append(p.Notes, "The issue is assigned already, so no assignee is offered.")
	default:
		p.Assign = p.Candidates[0].Login
	}
	types, err := fg.ListIssueTypes(ctx, repo)
	if err != nil {
		return p, err
	}
	p.planIssueType(is, res.Type, types)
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

// planNeedsInfo offers the needs_info_label for a bug report that lacks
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
		p.Notes = append(p.Notes, fmt.Sprintf("The needs_info_label %q is not a label of the repository, so it is not offered.",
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

// planIssueType picks the issue type to offer. An issue that has one keeps
// it: like an assignee, a type someone chose is never overridden.
func (p *Plan) planIssueType(is forge.Issue, typ string, types []forge.IssueType) {
	if len(types) == 0 {
		return
	}
	name := PickIssueType(typ, types)
	switch {
	case name == "":
		p.Notes = append(p.Notes, fmt.Sprintf("No issue type of this repository fits the triage type %q, so none is offered.", typ))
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

// recentIssueHints is how many of the newest open issues Prepare shows as
// duplicate candidates, after up to searchHints search matches.
const (
	recentIssueHints = 30
	searchHints      = 10
)

// labelEventWindow is how many of the newest label changes Prepare reads
// for examples and corrections: one request's worth.
const labelEventWindow = 100
