package featurekit

import (
	"fmt"
	"math"

	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

const qSeverity = "severity"

// severityLevels are the score levels of the severity question, lowest
// first; each is also a value of the result's severity enum.
var severityLevels = []string{BugSeverityLow, BugSeverityMedium, BugSeverityHigh, BugSeverityCritical}

// The decision model only pre-answers the severity: files, commits, the
// recipe and a reproduction need the code, so enrichment always runs the
// agent.
func (bugEnrichmentKit) Questions(spec jobapi.Spec) (DecisionPlan, error) {
	var in EnrichInputs
	if err := decodeInputs(spec.Inputs, &in); err != nil {
		return DecisionPlan{}, err
	}
	if len(in.Prompt) > 0 {
		return DecisionPlan{Note: customTaskNote}, nil
	}
	return DecisionPlan{Threshold: DefaultDecisionThreshold, Request: jobapi.DecideRequest{Input: decisionInput(spec),
		Questions: []jobapi.DecisionQuestion{{ID: qSeverity, Type: jobapi.QuestionScore, Levels: severityLevels,
			Instructions: "How severe is this bug for the people using the software? low: cosmetic, or an easy workaround " +
				"exists; medium: a feature misbehaves but most work goes on; high: an important feature is broken without a " +
				"good workaround; critical: data loss, a security problem, or the software is unusable."}}}}, nil
}

func (bugEnrichmentKit) Apply(_ jobapi.Spec, plan DecisionPlan, resp jobapi.DecideResponse) (Decided, error) {
	d := Decided{Fields: map[string]any{}, Decisions: Decisions{Threshold: plan.Threshold}}
	a, ok := resp.Answers[qSeverity]
	if !ok {
		return d, nil
	}
	sev := SeverityFromScore(a.Score)
	d.Fields["severity"] = sev
	d.Decisions.Severity = probabilitiesOf(a.Probabilities, severityLevels)
	d.Prompt = decidedPrompt([]string{fmt.Sprintf("severity: %s", sev)}, "")
	return d, nil
}

// SeverityFromScore maps the expected 0-based level of the severity
// question to the nearest level.
func SeverityFromScore(score float64) string {
	if math.IsNaN(score) {
		return BugSeverityUnknown
	}
	i := int(math.Round(score))
	return severityLevels[min(max(i, 0), len(severityLevels)-1)]
}
