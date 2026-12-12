package triage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// Candidate is an assignee candidate after the publisher's checks.
type Candidate struct {
	Login  string
	Reason string
	Detail string
}

// plan is what Publish renders and, in apply mode, writes.
type plan struct {
	res        featurekit.TriageResult
	labels     []string
	duplicates []featurekit.TriageDuplicate
	// closed marks the accepted duplicates that are closed issues.
	closed     map[int]bool
	areas      []string
	candidates []Candidate
	missing    []string
	notes      []string

	apply     bool
	confident bool
	setLabels []string
	// heldLabels counts labels apply mode left off the issue because the
	// confidence was below the threshold.
	heldLabels int
	// needsInfo is the needs_info_label in the repository's spelling when
	// the issue carries it already or apply mode adds it (setLabels then
	// holds it too).
	needsInfo string
	assign    string
	issueType string
	threshold float64
	// comment is the comment option in force.
	comment string
	// trigger starts comment commands, for the fast triage's footer.
	trigger string
}

// Publish implements features.Feature.
func (f *Feature) Publish(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job, raw json.RawMessage, dryRun bool) (features.Preview, error) {
	res, err := features.DecodeResult[featurekit.TriageResult](raw, "the triage result")
	if err != nil {
		return features.Preview{}, features.Permanent(err)
	}
	if job.Subject.Pull {
		return features.Preview{}, features.Permanent(fmt.Errorf("issue triage publishes on issues only"))
	}
	p, err := buildPlan(ctx, fg, repo.Repo, job, res)
	if err != nil {
		return features.Preview{}, err
	}
	p.trigger = f.Trigger
	if p.trigger == "" {
		p.trigger = forge.DefaultTrigger
	}
	s := forge.IssueSubject(job.Subject.Number)
	// Set the type before rendering so a refused type does not show up in
	// the comment. Setting it again on a retry is harmless.
	if p.issueType != "" && !dryRun {
		err := fg.SetIssueType(ctx, repo.Repo, s.Number, p.issueType)
		switch {
		case errors.Is(err, forge.ErrInvalid) || errors.Is(err, forge.ErrForbidden):
			p.notes = append(p.notes, fmt.Sprintf("The forge did not accept the issue type %q, so it was not set.", p.issueType))
			p.issueType = ""
		case err != nil:
			return features.Preview{}, err
		}
	}
	body := features.CapComment(render(p), fg.Capabilities())
	skip := p.skipComment()
	if skip != "" {
		p.notes = append(p.notes, skip)
	}
	preview := features.Preview{Kind: "comment", Body: body, Notes: p.notes, Labels: p.setLabels, IssueType: p.issueType,
		NoComment: skip != ""}
	if p.assign != "" {
		preview.Assignees = []string{p.assign}
	}
	if res.Type == featurekit.TypeBug {
		preview.FollowUps = []features.FollowUp{{Feature: features.BugEnrichment, Key: features.KeyBugReport,
			Reason: "triage classified the issue as a bug"}}
	}
	if dryRun {
		return preview, nil
	}
	// A skipped comment leaves an earlier triage comment as it is: it is
	// what people read until now, and editing or deleting it would be a
	// write the option asked to avoid.
	if skip == "" {
		c, err := fg.UpsertComment(ctx, repo.Repo, s, Marker, body)
		if err != nil {
			return features.Preview{}, err
		}
		preview.Posted, preview.URL = true, c.URL
	}
	if len(p.setLabels) > 0 {
		if err := fg.AddLabels(ctx, repo.Repo, s, p.setLabels); err != nil {
			return features.Preview{}, err
		}
	}
	if p.assign != "" {
		if err := fg.SetAssignees(ctx, repo.Repo, s, []string{p.assign}); err != nil {
			return features.Preview{}, err
		}
	}
	// Posted makes the job a published one (outcome check, accuracy), so
	// it holds whenever the forge was changed, with or without a comment.
	if p.changes() {
		preview.Posted = true
	}
	return preview, nil
}

// changes reports whether apply mode writes anything besides the comment.
// The issue type counts only once the forge took it: Publish clears a
// refused one before this is asked.
func (p plan) changes() bool {
	return len(p.setLabels) > 0 || p.assign != "" || p.issueType != ""
}

// skipComment returns the note that explains a comment the comment option
// leaves out, "" when the comment is posted. Suggest mode always posts:
// the comment is all it writes. when_needed posts whatever the changes
// cannot say on their own (duplicates, missing information, labels held
// back for low confidence), and also when nothing changes, so a triage
// never vanishes without a trace.
func (p plan) skipComment() string {
	if !p.apply {
		return ""
	}
	switch p.comment {
	case CommentNever:
		return "The repository's comment option is never; no comment was posted."
	case CommentWhenNeeded:
		if len(p.duplicates) > 0 || len(p.missing) > 0 || p.heldLabels > 0 || !p.changes() {
			return ""
		}
		return "The repository's comment option is when_needed and the comment had nothing the changes do not show " +
			"(no possible duplicates, no missing information, no labels held back); no comment was posted."
	default:
		return ""
	}
}

// buildPlan checks every part of the result against what the forge says
// now: labels must exist (and pass the allow or deny list), duplicates
// must be issues of the repository other than the subject, candidates
// must be assignable.
// Whatever is dropped is noted, so the preview explains the comment.
func buildPlan(ctx context.Context, fg forge.Forge, repo forge.Repo, job features.Job, res featurekit.TriageResult) (plan, error) {
	opts := features.ParseOptions[Options](job.Options)
	p := plan{res: res, apply: job.Mode == features.ModeApply, threshold: opts.minConfidence(), comment: opts.comment()}
	p.confident = res.Confidence >= p.threshold

	is, err := fg.GetIssue(ctx, repo, job.Subject.Number)
	if err != nil {
		return p, err
	}
	labels, err := fg.ListLabels(ctx, repo)
	if err != nil {
		return p, err
	}
	all := features.LabelSet(labels)
	eligible := opts.eligibleLabels(labels)
	for _, l := range res.Labels {
		k := strings.ToLower(strings.TrimSpace(l))
		lb, ok := eligible[k]
		switch {
		case !ok && all[k] != "":
			p.notes = append(p.notes, fmt.Sprintf("Dropped the label %q: the repository's label allow or deny list excludes it.", l))
		case !ok:
			p.notes = append(p.notes, fmt.Sprintf("Dropped the label %q: the repository has no such label.", features.ClipText(l, featurekit.MaxLabelLen)))
		case slices.Contains(p.labels, lb.Name):
		case len(p.labels) >= opts.maxLabels():
			p.notes = append(p.notes, fmt.Sprintf("Dropped the label %q: at most %d labels per issue.", lb.Name, opts.maxLabels()))
		default:
			p.labels = append(p.labels, lb.Name)
		}
	}

	if err := p.checkDuplicates(ctx, fg, repo, job.Subject.Number, res.Duplicates); err != nil {
		return p, err
	}

	for _, a := range res.SuspectedArea {
		c := forge.CleanPath(a)
		if c == "" || c == ".." || strings.HasPrefix(c, "../") || strings.Contains(c, "/../") {
			p.notes = append(p.notes, fmt.Sprintf("Dropped the suspected path %q: not a repository path.", features.ClipText(a, 80)))
			continue
		}
		if !slices.Contains(p.areas, c) {
			p.areas = append(p.areas, c)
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
	p.candidates, dropped = Rank(res.AssigneeCandidates, p.areas, forge.ParseCodeowners(co), users, self.Login)
	for _, d := range dropped {
		p.notes = append(p.notes, fmt.Sprintf("Dropped the assignee candidate %q: not assignable in this repository.", features.ClipText(d, featurekit.MaxLoginLen)))
	}

	for _, m := range res.MissingInformation {
		if m = strings.TrimSpace(m); m != "" {
			p.missing = append(p.missing, m)
		}
	}

	if !p.apply {
		return p, nil
	}
	// Each decided label already passed the threshold on its own. The
	// result's confidence is only the type's probability and says nothing
	// about a label.
	decided := decidedLabels(res, p.threshold)
	for _, l := range p.labels {
		switch {
		case features.HasLabel(is.Labels, l):
		case p.confident || decided[strings.ToLower(l)]:
			p.setLabels = append(p.setLabels, l)
		default:
			p.heldLabels++
		}
	}
	p.planNeedsInfo(is, labels, opts.NeedsInfoLabel)
	if !p.confident {
		what := "nothing was set"
		if len(p.setLabels) > 0 {
			what = "only the labels the decision model rated at least that likely were set, and nobody was assigned"
		}
		p.notes = append(p.notes, fmt.Sprintf("Confidence %s is below the threshold of %s; %s.",
			features.Percent(res.Confidence), features.Percent(p.threshold), what))
		return p, nil
	}
	switch {
	case !opts.assign() || len(p.candidates) == 0:
	case len(is.Assignees) > 0:
		// People decided already; the bot never overrides that.
		p.notes = append(p.notes, "The issue is assigned already, so nobody else was assigned.")
	default:
		p.assign = p.candidates[0].Login
	}
	if opts.issueType() {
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
func (p *plan) checkDuplicates(ctx context.Context, fg forge.Forge, repo forge.Repo, subject int, dups []featurekit.TriageDuplicate) error {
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
	p.closed = map[int]bool{}
	for _, d := range dups {
		switch {
		case d.Number == subject:
			p.notes = append(p.notes, fmt.Sprintf("Dropped the duplicate #%d: it is the issue itself.", d.Number))
			continue
		case slices.ContainsFunc(p.duplicates, func(x featurekit.TriageDuplicate) bool { return x.Number == d.Number }):
			continue
		case open[d.Number]:
			p.duplicates = append(p.duplicates, d)
			continue
		}
		is, err := fg.GetIssue(ctx, repo, d.Number)
		switch {
		case errors.Is(err, forge.ErrNotFound):
			p.notes = append(p.notes, fmt.Sprintf("Dropped the duplicate #%d: the repository has no such issue.", d.Number))
		case err != nil:
			return err
		default:
			p.duplicates = append(p.duplicates, d)
			p.closed[d.Number] = is.State != forge.StateOpen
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
func (p *plan) planNeedsInfo(is forge.Issue, labels []forge.Label, name string) {
	name = strings.TrimSpace(name)
	if name == "" || p.res.Type != featurekit.TypeBug || len(p.missing) == 0 || !(p.confident || decidedMissing(p.res, p.threshold)) {
		return
	}
	canon := features.LabelSet(labels)[strings.ToLower(name)]
	switch {
	case canon == "":
		p.notes = append(p.notes, fmt.Sprintf("The needs_info_label %q is not a label of the repository, so it was not set.",
			features.ClipText(name, featurekit.MaxLabelLen)))
	case features.HasLabel(is.Labels, canon):
		p.needsInfo = canon
	default:
		p.needsInfo = canon
		if !slices.Contains(p.setLabels, canon) {
			p.setLabels = append(p.setLabels, canon)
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
func (p *plan) planIssueType(is forge.Issue, typ string, types []forge.IssueType) {
	if len(types) == 0 {
		return
	}
	name := PickIssueType(typ, types)
	switch {
	case name == "":
		p.notes = append(p.notes, fmt.Sprintf("No issue type of this repository fits the triage type %q, so none was set.", typ))
	case is.Type == "":
		p.issueType = name
	case !strings.EqualFold(is.Type, name):
		p.notes = append(p.notes, fmt.Sprintf("The issue has the type %q already, so it was kept.", is.Type))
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

// render writes the comment. Model text goes through SafeText, and
// logins and labels are code spans: a code span never notifies anyone,
// and in apply mode the assignment notifies the assignee by itself.
func render(p plan) string {
	var b strings.Builder
	b.WriteString("**OakAssistant triage**\n\n")
	t := typeText[p.res.Type]
	if t == "" {
		t = "Other"
	}
	fmt.Fprintf(&b, "**Type:** %s (confidence %s)", t, features.Percent(p.res.Confidence))
	if p.issueType != "" {
		fmt.Fprintf(&b, ", issue type set to %s", features.Code(p.issueType))
	}
	b.WriteString("\n")
	// A Fast summary only recaps the type, labels and duplicates listed
	// right here, so the comment leaves it out.
	if d := p.res.Decisions; d == nil || d.Depth != featurekit.DepthFast {
		summary, _ := features.Clip(strings.TrimSpace(p.res.Summary), featurekit.MaxTriageSummary)
		b.WriteString("\n" + features.SafeText(summary) + "\n")
	}

	if len(p.labels) > 0 {
		head := "Suggested labels"
		if p.apply && p.heldLabels == 0 {
			head = "Labels"
		}
		fmt.Fprintf(&b, "\n**%s:** %s\n", head, codes(p.labels))
	}
	if len(p.duplicates) > 0 {
		b.WriteString("\n**Possible duplicates:**\n")
		for _, d := range p.duplicates {
			state := ""
			if p.closed[d.Number] {
				state = " (closed)"
			}
			fmt.Fprintf(&b, "- #%d%s: %s\n", d.Number, state, features.Line(d.Reason, featurekit.MaxReasonLen))
		}
	}
	if len(p.areas) > 0 {
		fmt.Fprintf(&b, "\n**Suspected area:** %s\n", codes(p.areas))
	}
	if len(p.candidates) > 0 {
		head := "Who could look at it"
		if p.assign != "" {
			head = "Assigned " + features.Code(p.assign) + ". Candidates"
		}
		fmt.Fprintf(&b, "\n**%s:**\n", head)
		for _, c := range p.candidates {
			why := reasonText[c.Reason]
			if why == "" {
				why = "other"
			}
			if d := features.Line(c.Detail, featurekit.MaxReasonLen); d != "" {
				why += ": " + d
			}
			fmt.Fprintf(&b, "- %s (%s)\n", features.Code(c.Login), why)
		}
	}
	if len(p.missing) > 0 {
		b.WriteString("\n**Missing information.** It would help if the reporter added:\n")
		for _, m := range p.missing {
			fmt.Fprintf(&b, "- [ ] %s\n", features.Line(m, featurekit.MaxReasonLen))
		}
		if p.needsInfo != "" {
			fmt.Fprintf(&b, "\nLabeled %s until the report is complete.\n", features.Code(p.needsInfo))
		}
	}
	if d := p.res.Decisions; d != nil && d.Depth == featurekit.DepthFast {
		fmt.Fprintf(&b, "\n<sub>Quick triage by a decision model. Comment %s for a look at the code.</sub>\n",
			features.Code(p.trigger+" "+CommandName+" "+ArgThorough))
	}
	switch {
	case p.apply && !p.confident && len(p.setLabels) > 0:
		fmt.Fprintf(&b, "\n<sub>The confidence is below this repository's threshold of %s, so OakAssistant set only the labels "+
			"the decision model rated at least that likely and assigned nobody.</sub>\n", features.Percent(p.threshold))
	case p.apply && !p.confident:
		fmt.Fprintf(&b, "\n<sub>The confidence is below this repository's threshold of %s, so OakAssistant set no labels "+
			"and assigned nobody.</sub>\n", features.Percent(p.threshold))
	case !p.apply:
		b.WriteString("\n<sub>Suggestions only: OakAssistant changed nothing on this issue.</sub>\n")
	}
	return b.String()
}

func codes(items []string) string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = features.Code(s)
	}
	return strings.Join(out, ", ")
}
