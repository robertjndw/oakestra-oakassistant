package featurekit

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

func triageSpec(t *testing.T, in TriageInputs) jobapi.Spec {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	return jobapi.Spec{Feature: IssueTriageID, Repo: jobapi.Repo{FullName: "oak/app"},
		Subject: jobapi.Subject{Kind: jobapi.SubjectIssue, Number: 7, Title: "Crash on save", Body: "It crashes.", Author: "erin"},
		Inputs:  raw, Decisions: &jobapi.DecisionSpec{Model: "judge"}}
}

func yes(p float64) jobapi.DecisionAnswer {
	return jobapi.DecisionAnswer{Yes: p, Probabilities: map[string]float64{"yes": p, "no": 1 - p}}
}

// answers says yes to the given label and duplicate questions of plan
// with their probability, and no (0.1) to every other yes/no question.
func answers(plan DecisionPlan, typ string, labels map[string]float64, dups map[int]float64, missing map[string]float64) jobapi.DecideResponse {
	resp := jobapi.DecideResponse{Answers: map[string]jobapi.DecisionAnswer{}}
	for _, q := range plan.Request.Questions {
		switch {
		case q.ID == qType:
			if typ != "" {
				resp.Answers[q.ID] = jobapi.DecisionAnswer{Choice: typ, Probabilities: map[string]float64{typ: 0.9, TypeOther: 0.1}}
			}
		case strings.HasPrefix(q.ID, qLabel):
			i, _ := strconv.Atoi(strings.TrimPrefix(q.ID, qLabel))
			p, ok := labels[plan.labels[i]]
			if !ok {
				p = 0.1
			}
			resp.Answers[q.ID] = yes(p)
		case strings.HasPrefix(q.ID, qDuplicate):
			n, _ := strconv.Atoi(strings.TrimPrefix(q.ID, qDuplicate))
			p, ok := dups[n]
			if !ok {
				p = 0.1
			}
			resp.Answers[q.ID] = yes(p)
		case strings.HasPrefix(q.ID, qMissing):
			resp.Answers[q.ID] = yes(missing[strings.TrimPrefix(q.ID, qMissing)])
		}
	}
	return resp
}

func TestTriageDecideFast(t *testing.T) {
	threshold := 0.7
	in := TriageInputs{
		Labels:       []LabelInfo{{Name: "bug", Description: "Something is broken"}, {Name: "ui"}, {Name: "docs"}, {Name: "perf"}},
		RecentIssues: []IssueRef{{Number: 3, Title: "Crash when saving"}, {Number: 4, Title: "Dark mode"}},
		MaxLabels:    2, Depth: DepthFast, MinConfidence: &threshold,
	}
	spec := triageSpec(t, in)
	kit := issueTriageKit{}
	plan, err := kit.Questions(spec)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Fast || plan.Note != "" || plan.Threshold != 0.7 {
		t.Fatalf("plan = fast %v note %q threshold %v", plan.Fast, plan.Note, plan.Threshold)
	}
	if err := plan.Request.Validate(); err != nil {
		t.Fatal(err)
	}
	if n := len(plan.Request.Questions); n != 1+len(missingChecklist)+4+2 {
		t.Fatalf("questions = %d", n)
	}
	if !strings.Contains(plan.Request.Input, "Crash on save") {
		t.Errorf("input = %q", plan.Request.Input)
	}
	for _, q := range plan.Request.Questions {
		if q.ID == qLabel+"0" && (q.Yes != "Something is broken" || !strings.Contains(q.Instructions, `"bug"`)) {
			t.Errorf("label question = %+v", q)
		}
	}

	// Three labels pass the threshold, max_labels keeps the two most
	// likely; the one at 0.69 and an invented answer are not kept.
	resp := answers(plan, TypeBug, map[string]float64{"bug": 0.95, "ui": 0.8, "perf": 0.75, "docs": 0.69},
		map[int]float64{3: 0.9, 4: 0.6}, map[string]float64{"steps": 0.9, "logs": 0.2})
	resp.Answers[qLabel+"99"] = yes(1)
	d, err := kit.Apply(spec, plan, resp)
	if err != nil {
		t.Fatal(err)
	}
	if !d.Complete {
		t.Fatal("a fast triage with every answer is not complete")
	}
	block := d.Decisions
	block.Model, block.Depth = "judge", DepthFast
	raw, err := Overlay(nil, d.Fields, block)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := agent.CompileSchema(IssueTriageSchema())
	if err := s.Validate(raw); err != nil {
		t.Fatalf("fast result does not fit the schema: %v\n%s", err, raw)
	}
	var res TriageResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	if res.Type != TypeBug || res.Confidence != 0.9 || !slices.Equal(res.Labels, []string{"bug", "ui"}) ||
		len(res.Duplicates) != 1 || res.Duplicates[0].Number != 3 || !slices.Equal(res.MissingInformation, []string{"Steps to reproduce"}) ||
		len(res.SuspectedArea) != 0 || len(res.AssigneeCandidates) != 0 {
		t.Errorf("result = %+v", res)
	}
	if !strings.Contains(res.Summary, "Looks like a bug (90%)") || !strings.Contains(res.Summary, "#3") {
		t.Errorf("summary = %q", res.Summary)
	}
	if res.Decisions == nil || res.Decisions.Labels["docs"] != 0.69 || res.Decisions.Duplicates["4"] != 0.6 ||
		len(res.Decisions.Labels) != 4 || res.Decisions.Threshold != 0.7 {
		t.Errorf("decisions = %+v", res.Decisions)
	}
}

func TestTriageDecideThresholdAndThorough(t *testing.T) {
	threshold := 0.9
	in := TriageInputs{Labels: []LabelInfo{{Name: "bug"}, {Name: "ui"}}, MaxLabels: 3, Depth: DepthThorough, MinConfidence: &threshold}
	spec := triageSpec(t, in)
	kit := issueTriageKit{}
	plan, _ := kit.Questions(spec)
	if plan.Fast {
		t.Fatal("thorough planned fast")
	}
	d, err := kit.Apply(spec, plan, answers(plan, TypeFeature, map[string]float64{"bug": 0.95, "ui": 0.85}, nil,
		map[string]float64{"steps": 0.99}))
	if err != nil {
		t.Fatal(err)
	}
	if d.Complete {
		t.Error("thorough is complete")
	}
	if got, _ := d.Fields["labels"].([]string); !slices.Equal(got, []string{"bug"}) {
		t.Errorf("labels = %v", got)
	}
	// The checklist is for bugs only: a feature request keeps the agent's.
	if _, ok := d.Fields["missing_information"]; ok || d.Decisions.Missing != nil {
		t.Errorf("missing decided for a feature request: %v %v", d.Fields["missing_information"], d.Decisions.Missing)
	}
	for _, k := range []string{"summary", "suspected_area", "assignee_candidates"} {
		if _, ok := d.Fields[k]; ok {
			t.Errorf("thorough decided %s", k)
		}
	}
	if !strings.Contains(d.Prompt, "Already decided") || !strings.Contains(d.Prompt, "type: feature") {
		t.Errorf("prompt = %q", d.Prompt)
	}
}

func TestTriageDecideNoTypeIsNotComplete(t *testing.T) {
	spec := triageSpec(t, TriageInputs{MaxLabels: 3, Depth: DepthFast})
	kit := issueTriageKit{}
	plan, _ := kit.Questions(spec)
	d, err := kit.Apply(spec, plan, answers(plan, "", nil, nil, nil))
	if err != nil || d.Complete {
		t.Fatalf("complete without a type: %+v %v", d, err)
	}
	// An answer that is not one of the options counts as no answer.
	resp := answers(plan, "", nil, nil, nil)
	resp.Answers[qType] = jobapi.DecisionAnswer{Choice: "invented"}
	if d, _ := kit.Apply(spec, plan, resp); d.Complete || d.Fields["type"] != nil {
		t.Errorf("invented type accepted: %+v", d.Fields)
	}
}

func TestTriageDecideTooManyLabels(t *testing.T) {
	var labels []LabelInfo
	for i := range 60 {
		labels = append(labels, LabelInfo{Name: fmt.Sprintf("area/%d", i)})
	}
	var recent []IssueRef
	for i := range 30 {
		recent = append(recent, IssueRef{Number: 100 + i, Title: "t"})
	}
	spec := triageSpec(t, TriageInputs{Labels: labels, RecentIssues: recent, MaxLabels: 3, Depth: DepthFast})
	kit := issueTriageKit{}
	plan, _ := kit.Questions(spec)
	if plan.Fast || !strings.Contains(plan.Note, "60 labels") || !strings.Contains(plan.Note, "Thorough") {
		t.Fatalf("plan fast %v note %q", plan.Fast, plan.Note)
	}
	if err := plan.Request.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, q := range plan.Request.Questions {
		if strings.HasPrefix(q.ID, qLabel) {
			t.Fatal("labels asked although there are too many")
		}
	}
	d, _ := kit.Apply(spec, plan, answers(plan, TypeBug, nil, nil, nil))
	if _, ok := d.Fields["labels"]; ok || d.Complete {
		t.Errorf("labels decided: %+v", d.Fields)
	}

	// Fewer labels fit when the duplicate window gives way.
	spec = triageSpec(t, TriageInputs{Labels: labels[:45], RecentIssues: recent, MaxLabels: 3, Depth: DepthFast})
	plan, _ = kit.Questions(spec)
	if !plan.Fast || len(plan.Request.Questions) != jobapi.MaxDecisionQuestions || len(plan.dups) != 14 {
		t.Errorf("45 labels: fast %v, %d questions, %d duplicates", plan.Fast, len(plan.Request.Questions), len(plan.dups))
	}
}

func TestEnrichDecideSeverity(t *testing.T) {
	spec := jobapi.Spec{Feature: BugEnrichmentID, Subject: jobapi.Subject{Number: 1, Title: "x"}}
	kit := bugEnrichmentKit{}
	plan, err := kit.Questions(spec)
	if err != nil || plan.Fast || len(plan.Request.Questions) != 1 || plan.Request.Validate() != nil {
		t.Fatalf("plan = %+v %v", plan, err)
	}
	for score, want := range map[float64]string{-1: "low", 0.4: "low", 1.5: "high", 2.2: "high", 3: "critical", 9: "critical"} {
		d, _ := kit.Apply(spec, plan, jobapi.DecideResponse{Answers: map[string]jobapi.DecisionAnswer{
			qSeverity: {Score: score, Probabilities: map[string]float64{"low": 0.5}}}})
		if d.Fields["severity"] != want || d.Complete {
			t.Errorf("score %v: severity %v", score, d.Fields["severity"])
		}
	}
	d, _ := kit.Apply(spec, plan, jobapi.DecideResponse{})
	if len(d.Fields) != 0 || d.Prompt != "" {
		t.Errorf("no answer decided %+v", d)
	}
}

func TestAgentSchemaAndOverlay(t *testing.T) {
	for _, schema := range []json.RawMessage{IssueTriageSchema(), BugEnrichmentSchema()} {
		if !strings.Contains(string(schema), `"decisions"`) || strings.Contains(string(AgentSchema(schema)), `"decisions"`) {
			t.Error("AgentSchema keeps the decisions property")
		}
		if _, err := agent.CompileSchema(AgentSchema(schema)); err != nil {
			t.Error(err)
		}
	}
	out, err := Overlay(json.RawMessage(`{"severity":"low","decisions":{"model":"forged"},"x":1}`),
		map[string]any{"severity": "high"}, Decisions{Model: "judge", Depth: DepthThorough})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	_ = json.Unmarshal(out, &got)
	block, _ := got["decisions"].(map[string]any)
	if got["severity"] != "high" || got["x"] != 1.0 || block["model"] != "judge" {
		t.Errorf("overlay = %s", out)
	}
	if s := string(StripDecisions(json.RawMessage(`{"a":1,"decisions":{}}`))); s != `{"a":1}` {
		t.Errorf("strip = %s", s)
	}
}

// A question the engine left out must not read as "no": a Fast result with
// a gap is not complete, and the gap's field is left to the agent.
func TestTriageDecidePartialAnswersAreNotComplete(t *testing.T) {
	in := TriageInputs{
		Labels:       []LabelInfo{{Name: "bug"}, {Name: "ui"}},
		RecentIssues: []IssueRef{{Number: 3, Title: "Crash when saving"}},
		MaxLabels:    2, Depth: DepthFast,
	}
	spec := triageSpec(t, in)
	kit := issueTriageKit{}
	plan, err := kit.Questions(spec)
	if err != nil {
		t.Fatal(err)
	}
	full := func() jobapi.DecideResponse {
		return answers(plan, TypeBug, map[string]float64{"bug": 0.9, "ui": 0.1}, map[int]float64{3: 0.1}, nil)
	}
	for _, tc := range []struct {
		name, drop, field string
	}{
		{"label", qLabel + "1", "labels"},
		{"duplicate", qDuplicate + "3", "duplicates"},
		{"missing item", qMissing + missingChecklist[0].key, "missing_information"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := full()
			delete(resp.Answers, tc.drop)
			d, err := kit.Apply(spec, plan, resp)
			if err != nil {
				t.Fatal(err)
			}
			if d.Complete {
				t.Error("complete with an unanswered question")
			}
			if _, ok := d.Fields[tc.field]; ok {
				t.Errorf("%s decided from a partial set of answers", tc.field)
			}
		})
	}
	if d, _ := kit.Apply(spec, plan, full()); !d.Complete {
		t.Error("every answer given, but not complete")
	}
}

func TestDecisionProbabilitiesClampedAndFiltered(t *testing.T) {
	kit := bugEnrichmentKit{}
	d, err := kit.Apply(jobapi.Spec{}, DecisionPlan{}, jobapi.DecideResponse{Answers: map[string]jobapi.DecisionAnswer{
		qSeverity: {Score: 2, Probabilities: map[string]float64{"high": 1.0000001, "low": -0.01, "extra": 0.5}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	got := d.Decisions.Severity
	if len(got) != 2 || got["high"] != 1 || got["low"] != 0 {
		t.Errorf("severity probabilities = %v", got)
	}
}

func TestTriageLabelCriterion(t *testing.T) {
	long := strings.Repeat("x", 800)
	tests := []struct {
		name string
		l    LabelInfo
		want string
	}{
		{"instructions win", LabelInfo{Name: "a", Description: "desc", Instructions: "rule\nline"}, "rule line"},
		{"description fallback", LabelInfo{Name: "a", Description: "desc"}, "desc"},
		{"blank instructions fall back", LabelInfo{Name: "a", Description: "desc", Instructions: "  "}, "desc"},
		{"clipped", LabelInfo{Name: "a", Instructions: long}, long[:jobapi.MaxDecisionCriterion]},
		{"none", LabelInfo{Name: "a"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := issueTriageKit{}.Questions(triageSpec(t, TriageInputs{Labels: []LabelInfo{tt.l}, MaxLabels: 1}))
			if err != nil {
				t.Fatal(err)
			}
			for _, q := range plan.Request.Questions {
				if q.ID == qLabel+"0" && q.Yes != tt.want {
					t.Errorf("Yes = %q, want %q", q.Yes, tt.want)
				}
			}
		})
	}
}

func TestTriageDuplicateQuestionClosed(t *testing.T) {
	spec := triageSpec(t, TriageInputs{MaxLabels: 1,
		RecentIssues: []IssueRef{{Number: 3, Title: "Old crash", Closed: true}, {Number: 4, Title: "Dark mode"}}})
	plan, _ := issueTriageKit{}.Questions(spec)
	got := map[string]string{}
	for _, q := range plan.Request.Questions {
		got[q.ID] = q.Instructions
	}
	if !strings.Contains(got[qDuplicate+"3"], "closed issue #3") {
		t.Errorf("closed question: %q", got[qDuplicate+"3"])
	}
	if strings.Contains(got[qDuplicate+"4"], "closed") {
		t.Errorf("open question: %q", got[qDuplicate+"4"])
	}
}

func TestTriageDecisionInputHistory(t *testing.T) {
	var examples []LabelExample
	for i := range 40 {
		examples = append(examples, LabelExample{Number: i + 1, Title: "example " + strconv.Itoa(i), Labels: []string{"bug"}})
	}
	var corrections []LabelCorrection
	for i := range 30 {
		corrections = append(corrections, LabelCorrection{Number: 100 + i, Title: "wrong " + strconv.Itoa(i), Label: "docs"})
	}
	spec := triageSpec(t, TriageInputs{MaxLabels: 1, Examples: examples, Corrections: corrections})
	plan, _ := issueTriageKit{}.Questions(spec)
	in := plan.Request.Input
	if !strings.HasPrefix(in, "Issue #7 in oak/app") {
		t.Errorf("issue is not first: %q", in[:30])
	}
	for _, want := range []string{"Context from other issues", "#1 example 0 -> bug", "#20 example 19 -> bug", "#100 wrong 0: not docs",
		"#109 wrong 9: not docs"} {
		if !strings.Contains(in, want) {
			t.Errorf("input lacks %q", want)
		}
	}
	for _, not := range []string{"#21 example", "#110 wrong"} {
		if strings.Contains(in, not) {
			t.Errorf("input has %q beyond the caps", not)
		}
	}
	if err := plan.Request.Validate(); err != nil {
		t.Fatal(err)
	}

	// Enrichment's input is untouched and a triage without history adds nothing.
	if plain := decisionInput(spec); !strings.HasPrefix(in, plain) || strings.Contains(plain, "Context from") {
		t.Error("history leaked into the base input")
	}
	plan, _ = issueTriageKit{}.Questions(triageSpec(t, TriageInputs{MaxLabels: 1}))
	if strings.Contains(plan.Request.Input, "Context from") {
		t.Error("context block without history")
	}
}

func TestTriageDecisionInputSizeLimits(t *testing.T) {
	huge := strings.Repeat("title ", 100)
	var examples []LabelExample
	for i := range MaxTriageExamples {
		examples = append(examples, LabelExample{Number: i, Title: huge, Labels: []string{"bug"}})
	}
	tests := []struct {
		name        string
		body        string
		wantContext bool
		maxHistory  int
	}{
		{"short body, history capped", "x", true, maxDecisionHistory},
		{"huge body keeps the issue", strings.Repeat("y", 100<<10), true, maxDecisionHistory},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := triageSpec(t, TriageInputs{MaxLabels: 1, Examples: examples})
			spec.Subject.Body = tt.body
			plan, _ := issueTriageKit{}.Questions(spec)
			in := plan.Request.Input
			base := decisionInput(spec)
			if len(in) > jobapi.MaxDecisionInput {
				t.Errorf("input is %d bytes, over %d", len(in), jobapi.MaxDecisionInput)
			}
			if !strings.HasPrefix(in, base) {
				t.Error("the issue text was cut for the history")
			}
			if extra := len(in) - len(base); extra > tt.maxHistory || (extra > 0) != tt.wantContext {
				t.Errorf("history is %d bytes, want context %v within %d", extra, tt.wantContext, tt.maxHistory)
			}
			if err := plan.Request.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
