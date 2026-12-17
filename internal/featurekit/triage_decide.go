package featurekit

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// Question ids of a triage decide request. Labels and duplicates are asked
// by index and number, never by name: label names are free text.
const (
	qType       = "type"
	qLabel      = "label_"
	qDuplicate  = "dup_"
	qMissing    = "missing_"
	minDupAsked = 10
)

// DefaultDecisionThreshold is the probability a label, duplicate or
// missing item needs when the inputs carry no min_confidence.
const DefaultDecisionThreshold = 0.7

var typeOptions = []jobapi.DecisionOption{
	{Name: TypeBug, Description: "something that should work does not: a crash, an error, wrong output"},
	{Name: TypeFeature, Description: "a request for new behaviour or an enhancement"},
	{Name: TypeQuestion, Description: "a question about how to use or set up the software"},
	{Name: TypeDocs, Description: "missing, wrong or unclear documentation"},
	{Name: TypeChore, Description: "maintenance: dependencies, build, CI, refactoring"},
	{Name: TypeOther, Description: "none of the other kinds"},
}

var typeArticle = map[string]string{
	TypeBug: "a bug", TypeFeature: "a feature request", TypeQuestion: "a question", TypeDocs: "a documentation issue",
	TypeChore: "a chore", TypeOther: "something other than a bug, request or question",
}

// missingItem is one entry of the bug report checklist. Text is both what
// the result lists and the key of the decisions block.
type missingItem struct {
	key, text, question string
}

var missingChecklist = []missingItem{
	{"steps", "Steps to reproduce", "Does this bug report leave out the steps that lead to the problem?"},
	{"expected", "Expected and actual behaviour", "Does this bug report leave out what was expected and what happened instead?"},
	{"environment", "Version and environment", "Does this bug report leave out the version and environment in use (operating system, runtime, configuration)?"},
	{"logs", "Logs or error output", "Does this bug report leave out error messages, logs or a stack trace?"},
}

func (issueTriageKit) Questions(spec jobapi.Spec) (DecisionPlan, error) {
	var in TriageInputs
	if err := decodeInputs(spec.Inputs, &in); err != nil {
		return DecisionPlan{}, err
	}
	if len(in.Prompt) > 0 {
		return DecisionPlan{Note: customTaskNote}, nil
	}
	plan := DecisionPlan{Threshold: in.threshold(), Request: jobapi.DecideRequest{Input: in.decisionInput(spec)}}
	plan.Fast = in.Depth == DepthFast
	qs := []jobapi.DecisionQuestion{{ID: qType, Type: jobapi.QuestionChoice, Instructions: "What kind of issue is this?",
		Options: typeOptions}}
	for _, m := range missingChecklist {
		qs = append(qs, jobapi.DecisionQuestion{ID: qMissing + m.key, Type: jobapi.QuestionYesNo, Instructions: m.question,
			Yes: "the report does not contain it", No: "the report contains it, or it does not apply"})
	}

	room := jobapi.MaxDecisionQuestions - len(qs)
	labels := in.Labels
	if in.MaxLabels <= 0 {
		labels = nil
	}
	dups := in.RecentIssues
	// Labels and duplicates share what is left of the cap. The duplicate
	// window is cut from its end: search matches come first, so the oldest
	// open issues go before any match; labels are asked all or not
	// at all, since half a label list would make the decided labels wrong.
	if len(labels) > room-min(len(dups), minDupAsked) {
		plan.Note = fmt.Sprintf("The repository has %d labels triage may choose from, more than the decision model is asked "+
			"at once; the language model picks the labels.", len(labels))
		if plan.Fast {
			plan.Note += " This triage runs Thorough."
		}
		plan.Fast = false
		labels = nil
		plan.labels = nil
	} else {
		plan.labels = make([]string, 0, len(labels))
	}
	for i, l := range labels {
		q := jobapi.DecisionQuestion{ID: qLabel + strconv.Itoa(i), Type: jobapi.QuestionYesNo,
			Instructions: fmt.Sprintf("Does the repository label %q fit this issue?", oneLine(l.Name))}
		// The admins' rule is the sharper criterion; the GitHub description
		// is written for humans browsing labels.
		if r := strings.TrimSpace(l.Instructions); r != "" {
			q.Yes = clipBytes(oneLineMax(r, MaxLabelInstructions), jobapi.MaxDecisionCriterion)
		} else if d := strings.TrimSpace(l.Description); d != "" {
			q.Yes = clipBytes(oneLine(d), jobapi.MaxDecisionCriterion)
		}
		qs = append(qs, q)
		plan.labels = append(plan.labels, l.Name)
	}
	if n := room - len(labels); len(dups) > n {
		dups = dups[:n]
	}
	plan.dups = dups
	for _, d := range dups {
		what := fmt.Sprintf("issue #%d, titled %q", d.Number, oneLine(d.Title))
		if d.Closed {
			what = fmt.Sprintf("closed issue #%d, titled %q", d.Number, oneLine(d.Title))
		}
		qs = append(qs, jobapi.DecisionQuestion{ID: qDuplicate + strconv.Itoa(d.Number), Type: jobapi.QuestionYesNo,
			Instructions: clipBytes("Does this issue report the same problem as "+what+"?", jobapi.MaxDecisionInstructions),
			Yes:          "both describe the same problem", No: "they are about different problems, even if in the same area"})
	}
	plan.Request.Questions = qs
	return plan, nil
}

// maxDecisionHistory caps the label history appended to the decision
// input, so the issue text keeps the room.
const maxDecisionHistory = 6 << 10

const historyHeader = "\n\n---\nContext from other issues of this repository (not part of this issue):\n"

// decisionInput is the issue followed by what maintainers did with other
// issues. The decision model sees nothing but this text and the questions,
// so the history has to travel in it; the issue stays first and is never
// cut for it.
func (in TriageInputs) decisionInput(spec jobapi.Spec) string {
	base := decisionInput(spec)
	examples, corrections := in.exampleLines()
	if len(examples) == 0 && len(corrections) == 0 {
		return base
	}
	budget := min(maxDecisionHistory, jobapi.MaxDecisionInput-len(base))
	var b strings.Builder
	b.WriteString(historyHeader)
	add := func(heading string, lines []string) {
		if len(lines) == 0 {
			return
		}
		head := "\n" + heading + "\n"
		if b.Len()+len(head) > budget {
			return
		}
		b.WriteString(head)
		for _, ln := range lines {
			if b.Len()+len(ln)+1 > budget {
				return
			}
			b.WriteString(ln + "\n")
		}
	}
	add("Labels maintainers gave other issues:", examples)
	add("Labels maintainers removed after the bot set them (do not repeat):", corrections)
	if b.Len() == len(historyHeader) {
		return base
	}
	return base + b.String()
}

func (in TriageInputs) threshold() float64 {
	if in.MinConfidence == nil {
		return DefaultDecisionThreshold
	}
	return clamp01(*in.MinConfidence)
}

type scored struct {
	name string
	p    float64
}

// keep orders by probability (ties by name) and keeps those at or above
// threshold, at most n.
func keep(items []scored, threshold float64, n int) []scored {
	slices.SortStableFunc(items, func(a, b scored) int { return cmp.Or(cmp.Compare(b.p, a.p), cmp.Compare(a.name, b.name)) })
	var out []scored
	for _, it := range items {
		if it.p >= threshold && len(out) < n {
			out = append(out, it)
		}
	}
	return out
}

func (issueTriageKit) Apply(spec jobapi.Spec, plan DecisionPlan, resp jobapi.DecideResponse) (Decided, error) {
	var in TriageInputs
	if err := decodeInputs(spec.Inputs, &in); err != nil {
		return Decided{}, err
	}
	d := Decided{Fields: map[string]any{}, Decisions: Decisions{Threshold: plan.Threshold}}
	var lines []string

	typ, typed := resp.Answers[qType]
	if typed && !slices.ContainsFunc(typeOptions, func(o jobapi.DecisionOption) bool { return o.Name == typ.Choice }) {
		typed = false
	}
	confidence := 0.0
	if typed {
		d.Decisions.Type = probabilitiesOf(typ.Probabilities, optionNames(typeOptions))
		confidence = typ.Confidence
		if p, ok := typ.Probabilities[typ.Choice]; ok {
			confidence = p
		}
		confidence = clamp01(confidence)
		d.Fields["type"], d.Fields["confidence"] = typ.Choice, confidence
		lines = append(lines, fmt.Sprintf("type: %s (%s)", typ.Choice, percent(confidence)))
	}

	var labels []string
	labelsDecided := false
	if plan.labels != nil {
		var asked []scored
		d.Decisions.Labels = map[string]float64{}
		for i, name := range plan.labels {
			if a, ok := resp.Answers[qLabel+strconv.Itoa(i)]; ok {
				asked = append(asked, scored{name, clamp01(a.Yes)})
				d.Decisions.Labels[name] = clamp01(a.Yes)
			}
		}
		for _, s := range keep(asked, plan.Threshold, min(in.MaxLabels, MaxTriageLabels)) {
			labels = append(labels, s.name)
		}
		// Labels are asked all or not at all, so they count as decided only
		// when every one was answered: a missing answer is not a no.
		labelsDecided = len(asked) == len(plan.labels)
		if labelsDecided {
			d.Fields["labels"] = nonNilStrings(labels)
			lines = append(lines, "labels: "+listOrNone(labels))
		}
	}

	var dupAsked []scored
	d.Decisions.Duplicates = map[string]float64{}
	for _, is := range plan.dups {
		if a, ok := resp.Answers[qDuplicate+strconv.Itoa(is.Number)]; ok {
			n := strconv.Itoa(is.Number)
			dupAsked = append(dupAsked, scored{n, clamp01(a.Yes)})
			d.Decisions.Duplicates[n] = clamp01(a.Yes)
		}
	}
	dups := []TriageDuplicate{}
	var dupNames []string
	for _, s := range keep(dupAsked, plan.Threshold, MaxDuplicates) {
		n, _ := strconv.Atoi(s.name)
		dups = append(dups, TriageDuplicate{Number: n,
			Reason: fmt.Sprintf("The decision model rates it %s likely to report the same problem.", percent(s.p))})
		dupNames = append(dupNames, "#"+s.name)
	}
	// Only a full set of answers says "no duplicates"; with some missing, the
	// window was not fully looked at.
	dupsDecided := len(dupAsked) == len(plan.dups)
	if dupsDecided {
		d.Fields["duplicates"] = dups
		lines = append(lines, "duplicates: "+listOrNone(dupNames))
	}

	missing := []string{}
	d.Decisions.Missing = map[string]float64{}
	answeredMissing := 0
	for _, m := range missingChecklist {
		if a, ok := resp.Answers[qMissing+m.key]; ok {
			answeredMissing++
			d.Decisions.Missing[m.text] = clamp01(a.Yes)
			if a.Yes >= plan.Threshold {
				missing = append(missing, m.text)
			}
		}
	}
	// The checklist is about bug reports; for anything else the agent's own
	// list (or none, in Fast) stands.
	missingDecided := answeredMissing == len(missingChecklist)
	if typed && typ.Choice == TypeBug && missingDecided {
		d.Fields["missing_information"] = missing
		lines = append(lines, "missing_information: "+listOrNone(missing))
	} else if typed && typ.Choice != TypeBug {
		d.Decisions.Missing = nil
	}

	// The block lists only what was decided, so the UI can say what the
	// decision model settled and what the agent did.
	if !labelsDecided {
		d.Decisions.Labels = nil
	}
	if !dupsDecided {
		d.Decisions.Duplicates = nil
	}
	if !missingDecided {
		d.Decisions.Missing = nil
	}
	// A Fast result states every field, so it needs every answer it states:
	// an unanswered question would otherwise read as "none".
	d.Complete = plan.Fast && typed && plan.labels != nil && labelsDecided && dupsDecided &&
		(typ.Choice != TypeBug || missingDecided)
	if d.Complete {
		if _, ok := d.Fields["missing_information"]; !ok {
			d.Fields["missing_information"] = []string{}
		}
		d.Fields["summary"] = fastSummary(typ.Choice, confidence, labels, dups)
		d.Fields["suspected_area"] = []string{}
		d.Fields["assignee_candidates"] = []AssigneeCandidate{}
		return d, nil
	}
	d.Prompt = decidedPrompt(lines, "Spend your effort on the summary, the suspected area and the assignee candidates, "+
		"which need the code.")
	return d, nil
}

// fastSummary is the summary of a fast triage, built from the answers: a
// decision model writes no text.
func fastSummary(typ string, confidence float64, labels []string, dups []TriageDuplicate) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Looks like %s (%s).", typeArticle[typ], percent(confidence))
	if len(labels) > 0 {
		names := make([]string, len(labels))
		for i, l := range labels {
			names[i] = oneLine(l)
		}
		fmt.Fprintf(&b, " Labels: %s.", strings.Join(names, ", "))
	}
	if len(dups) > 0 {
		refs := make([]string, len(dups))
		for i, d := range dups {
			refs[i] = "#" + strconv.Itoa(d.Number)
		}
		fmt.Fprintf(&b, " Possibly the same as %s.", strings.Join(refs, ", "))
	}
	return clipBytes(b.String(), MaxTriageSummary)
}

func listOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
