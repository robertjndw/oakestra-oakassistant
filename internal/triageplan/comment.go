package triageplan

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/issuekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
)

// Draft is what the triage comment is worded from: the vetted parts of a
// triage and what it offered the steps after it, handed from the triage
// step to triage.post. It says nothing about what was written. The comment
// learns that from the issue as it is when it is posted, so it stays true
// whichever writing steps a workflow has, and whatever the forge refused
// or a person changed in between.
type Draft struct {
	Type       string  `json:"type"`
	Confidence float64 `json:"confidence"`
	// Summary is the model's summary; empty for a fast triage, whose
	// summary only recaps the lists the comment has anyway.
	Summary    string      `json:"summary"`
	Fast       bool        `json:"fast"`
	Labels     []string    `json:"labels"`
	Duplicates []Duplicate `json:"duplicates"`
	Areas      []string    `json:"areas"`
	Candidates []Candidate `json:"candidates"`
	Missing    []string    `json:"missing"`
	// NeedsInfo is the needs_info_label the triage offered, "" for none.
	NeedsInfo string `json:"needs_info"`
	// Assignee and IssueType are what the triage offered, "" for none.
	Assignee  string  `json:"assignee"`
	IssueType string  `json:"issue_type"`
	Confident bool    `json:"confident"`
	Threshold float64 `json:"threshold"`
	Trigger   string  `json:"trigger"`
}

// Duplicate is a possible duplicate the triage kept.
type Duplicate struct {
	Number int    `json:"number"`
	Reason string `json:"reason"`
	Closed bool   `json:"closed"`
}

// Draft is the plan as triage.post needs it.
func (p Plan) Draft() Draft {
	d := Draft{Type: p.Res.Type, Confidence: p.Res.Confidence, Labels: nonNil(p.Labels), Areas: nonNil(p.Areas),
		Missing: nonNil(p.Missing), Duplicates: []Duplicate{}, Candidates: []Candidate{}, NeedsInfo: p.NeedsInfo,
		Assignee: p.Assign, IssueType: p.IssueType, Confident: p.Confident, Threshold: p.Threshold, Trigger: p.Trigger}
	if dec := p.Res.Decisions; dec != nil && dec.Depth == featurekit.DepthFast {
		d.Fast = true
	} else {
		d.Summary, _ = safetext.Clip(strings.TrimSpace(p.Res.Summary), featurekit.MaxTriageSummary)
	}
	for _, x := range p.Duplicates {
		d.Duplicates = append(d.Duplicates, Duplicate{Number: x.Number, Reason: x.Reason, Closed: p.Closed[x.Number]})
	}
	d.Candidates = append(d.Candidates, p.Candidates...)
	return d
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// draftListCap bounds every list of a draft. A draft only comes from the
// triage step, whose lists are smaller; the cap keeps a value of the wrong
// origin from growing a comment without end.
const draftListCap = 20

// DecodeDraft reads a draft from a step input. Unknown fields and lists or
// texts past the triage's own caps are refused rather than cut: a draft that
// does not fit came from somewhere else than the triage step.
func DecodeDraft(v any) (Draft, error) {
	var d Draft
	if v == nil {
		return d, errors.New("there is no triage draft")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return d, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return d, fmt.Errorf("the triage draft cannot be read: %w", err)
	}
	if _, ok := typeText[d.Type]; !ok {
		return d, fmt.Errorf("the triage draft has the type %q", safetext.ClipText(d.Type, 40))
	}
	if len(d.Labels) > draftListCap || len(d.Duplicates) > draftListCap || len(d.Areas) > draftListCap ||
		len(d.Candidates) > draftListCap || len(d.Missing) > draftListCap {
		return d, errors.New("the triage draft lists too much")
	}
	short := func(s string, n int) bool { return len([]rune(s)) <= n }
	ok := short(d.Summary, featurekit.MaxTriageSummary) && short(d.NeedsInfo, featurekit.MaxLabelLen) &&
		short(d.Assignee, featurekit.MaxLoginLen) && short(d.IssueType, featurekit.MaxLabelLen) && short(d.Trigger, 40)
	for _, l := range d.Labels {
		ok = ok && short(l, featurekit.MaxLabelLen)
	}
	for _, a := range d.Areas {
		ok = ok && short(a, 500)
	}
	for _, c := range d.Candidates {
		ok = ok && short(c.Login, featurekit.MaxLoginLen)
	}
	if !ok {
		return d, errors.New("the triage draft has a text that is too long")
	}
	return d, nil
}

// shown is what the issue as it is now confirms of a draft: each item is
// only said to be on the issue when it is.
type shown struct {
	on, off   []string // the draft's labels on the issue and not on it
	assigned  bool     // the offered assignee is an assignee
	issueType bool     // the issue has the offered issue type
	needsInfo bool     // the issue carries the needs_info_label
}

func (d Draft) shown(is forge.Issue) shown {
	var s shown
	for _, l := range d.Labels {
		if issuekit.HasLabel(is.Labels, l) {
			s.on = append(s.on, l)
		} else {
			s.off = append(s.off, l)
		}
	}
	s.assigned = d.Assignee != "" && hasLogin(is.Assignees, d.Assignee)
	s.issueType = d.IssueType != "" && strings.EqualFold(strings.TrimSpace(is.Type), d.IssueType)
	s.needsInfo = d.NeedsInfo != "" && issuekit.HasLabel(is.Labels, d.NeedsInfo)
	return s
}

// set reports whether the comment says anything is on the issue.
func (s shown) set() bool {
	return len(s.on) > 0 || s.assigned || s.issueType || s.needsInfo
}

func hasLogin(logins []string, login string) bool {
	for _, l := range logins {
		if strings.EqualFold(l, login) {
			return true
		}
	}
	return false
}

// Unneeded returns why a comment posted only when needed is left out, ""
// when it is needed: it is whenever it says something the issue does not
// show by itself (possible duplicates, missing information, labels that are
// not on the issue), and also when the issue shows nothing of the triage,
// so there is always some sign that it ran.
func (d Draft) Unneeded(is forge.Issue) string {
	s := d.shown(is)
	if len(d.Duplicates) > 0 || len(d.Missing) > 0 || len(s.off) > 0 || !s.set() {
		return ""
	}
	return "The comment is posted only when needed, and the issue shows everything it would say " +
		"(no possible duplicates, no missing information, every label on the issue); no comment was posted."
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

// Render writes the comment for the issue as it is now. Model text goes
// through SafeText, and logins and labels are code spans: a code span never
// notifies anyone, and an assignment notifies the assignee by itself. What
// it says is on the issue (labels, the assignee, the issue type, the
// needs_info_label) it reads from is, never from the draft alone.
func Render(d Draft, is forge.Issue) string {
	s := d.shown(is)
	var b strings.Builder
	b.WriteString("**OakAssistant triage**\n\n")
	t := typeText[d.Type]
	if t == "" {
		t = "Other"
	}
	fmt.Fprintf(&b, "**Type:** %s (confidence %s)", t, issuekit.Percent(d.Confidence))
	if s.issueType {
		fmt.Fprintf(&b, ", issue type set to %s", safetext.Code(d.IssueType))
	}
	b.WriteString("\n")
	if !d.Fast {
		summary, _ := safetext.Clip(strings.TrimSpace(d.Summary), featurekit.MaxTriageSummary)
		b.WriteString("\n" + safetext.SafeText(summary) + "\n")
	}

	if len(s.on) > 0 {
		fmt.Fprintf(&b, "\n**Labels:** %s\n", codes(s.on))
	}
	if len(s.off) > 0 {
		fmt.Fprintf(&b, "\n**Suggested labels:** %s\n", codes(s.off))
	}
	if len(d.Duplicates) > 0 {
		b.WriteString("\n**Possible duplicates:**\n")
		for _, x := range d.Duplicates {
			state := ""
			if x.Closed {
				state = " (closed)"
			}
			fmt.Fprintf(&b, "- #%d%s: %s\n", x.Number, state, safetext.Line(x.Reason, featurekit.MaxReasonLen))
		}
	}
	if len(d.Areas) > 0 {
		fmt.Fprintf(&b, "\n**Suspected area:** %s\n", codes(d.Areas))
	}
	if len(d.Candidates) > 0 {
		head := "Who could look at it"
		if s.assigned {
			head = "Assigned " + safetext.Code(d.Assignee) + ". Candidates"
		}
		fmt.Fprintf(&b, "\n**%s:**\n", head)
		for _, c := range d.Candidates {
			why := reasonText[c.Reason]
			if why == "" {
				why = "other"
			}
			if dt := safetext.Line(c.Detail, featurekit.MaxReasonLen); dt != "" {
				why += ": " + dt
			}
			fmt.Fprintf(&b, "- %s (%s)\n", safetext.Code(c.Login), why)
		}
	}
	if len(d.Missing) > 0 {
		b.WriteString("\n**Missing information.** It would help if the reporter added:\n")
		for _, m := range d.Missing {
			fmt.Fprintf(&b, "- [ ] %s\n", safetext.Line(m, featurekit.MaxReasonLen))
		}
		if s.needsInfo {
			fmt.Fprintf(&b, "\nLabeled %s until the report is complete.\n", safetext.Code(d.NeedsInfo))
		}
	}
	if d.Fast {
		fmt.Fprintf(&b, "\n<sub>Quick triage by a decision model. Comment %s for a look at the code.</sub>\n",
			safetext.Code(d.Trigger+" "+CommandName+" "+ArgThorough))
	}
	if !d.Confident {
		fmt.Fprintf(&b, "\n<sub>The confidence is below this workflow's threshold of %s.</sub>\n", issuekit.Percent(d.Threshold))
	}
	// Only said when the issue proves it: none of the labels is on, nobody
	// named is assigned, the issue has no type at all. Without that proof the
	// comment says nothing about what was or was not changed.
	if !s.set() && strings.TrimSpace(is.Type) == "" && !d.candidateAssigned(is) && (len(d.Labels) > 0 || len(d.Candidates) > 0) {
		b.WriteString("\n<sub>Suggestions only: nothing named here is set on the issue.</sub>\n")
	}
	return b.String()
}

func (d Draft) candidateAssigned(is forge.Issue) bool {
	for _, c := range d.Candidates {
		if hasLogin(is.Assignees, c.Login) {
			return true
		}
	}
	return false
}

func codes(items []string) string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = safetext.Code(s)
	}
	return strings.Join(out, ", ")
}
