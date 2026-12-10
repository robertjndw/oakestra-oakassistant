package jobapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"unicode/utf8"
)

// RouteDecide is the job's decision model proxy: POST a DecideRequest,
// get a DecideResponse. It is not OpenAI-compatible, so it lives beside
// RouteLLM rather than under it.
const RouteDecide = "/decide"

// DecisionSpec is set on a Spec when the job was given a decision model at
// launch. The proxy forces that model whatever the runner sends.
type DecisionSpec struct {
	Model string `json:"model"`
}

// Question types of a DecisionQuestion.
const (
	QuestionChoice = "choice"
	QuestionYesNo  = "yesno"
	QuestionScore  = "score"
)

// Caps of a decide request. The proxy refuses anything larger, so one job
// cannot turn the decision model into a general text endpoint.
const (
	MaxDecisionQuestions    = 64
	MaxDecisionInput        = 32 << 10
	MaxDecisionIDLen        = 64
	MaxDecisionInstructions = 1000
	MaxDecisionOptions      = 16
	MaxDecisionNameLen      = 100
	MaxDecisionCriterion    = 500
	MaxDecisionLevels       = 10
)

// DecideRequest asks the job's decision model fixed questions about Input.
type DecideRequest struct {
	// Input is the text the questions are about; it is untrusted.
	Input     string             `json:"input"`
	Questions []DecisionQuestion `json:"questions"`
}

// DecisionQuestion is one question; which fields count depends on Type.
type DecisionQuestion struct {
	// ID keys the answer and is unique within a request.
	ID   string `json:"id"`
	Type string `json:"type"`
	// Instructions is the question itself.
	Instructions string `json:"instructions"`
	// Options are a choice question's options, in the order shown.
	Options []DecisionOption `json:"options,omitempty"`
	// Yes and No say when a yes/no question is answered yes or no.
	Yes string `json:"yes,omitempty"`
	No  string `json:"no,omitempty"`
	// Levels are a score question's level names, lowest first.
	Levels []string `json:"levels,omitempty"`
}

// DecisionOption is one option of a choice question.
type DecisionOption struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// DecideResponse holds an answer for every question the model answered
// readably; a question it left out is missing from Answers.
type DecideResponse struct {
	Model          string                    `json:"model"`
	Answers        map[string]DecisionAnswer `json:"answers"`
	DurationMillis int64                     `json:"duration_ms"`
}

// DecisionAnswer is one answer. Choice is set for a choice question, Yes
// (the probability of yes) for a yes/no question and Score (the expected
// 0-based level) for a score question. Probabilities are keyed by option,
// by "yes" and "no", or by level name.
type DecisionAnswer struct {
	Choice        string             `json:"choice,omitempty"`
	Yes           float64            `json:"yes,omitempty"`
	Score         float64            `json:"score,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
	Confidence    float64            `json:"confidence,omitempty"`
}

// Decide asks the job's decision model through the server. It does not
// retry: the runner falls back to the language model instead of waiting.
func (c *Client) Decide(ctx context.Context, req DecideRequest) (DecideResponse, error) {
	var out DecideResponse
	err := c.do(ctx, http.MethodPost, RouteDecide, req, &out)
	return out, err
}

// Validate checks the request against the caps and the question types.
// The proxy refuses a request that fails; kits build theirs within them.
func (r DecideRequest) Validate() error {
	switch {
	case len(r.Questions) == 0:
		return errors.New("a decide request needs at least one question")
	case len(r.Questions) > MaxDecisionQuestions:
		return fmt.Errorf("a decide request may ask at most %d questions", MaxDecisionQuestions)
	case len(r.Input) > MaxDecisionInput:
		return fmt.Errorf("the input may be at most %d bytes", MaxDecisionInput)
	case !utf8.ValidString(r.Input):
		return errors.New("the input is not valid UTF-8")
	}
	seen := map[string]bool{}
	for i, q := range r.Questions {
		if q.ID == "" || len(q.ID) > MaxDecisionIDLen || seen[q.ID] {
			return fmt.Errorf("question %d: the id must be unique and 1 to %d bytes", i, MaxDecisionIDLen)
		}
		seen[q.ID] = true
		if q.Instructions == "" || len(q.Instructions) > MaxDecisionInstructions {
			return fmt.Errorf("question %s: instructions must be 1 to %d bytes", q.ID, MaxDecisionInstructions)
		}
		if len(q.Yes) > MaxDecisionCriterion || len(q.No) > MaxDecisionCriterion {
			return fmt.Errorf("question %s: yes and no may be at most %d bytes", q.ID, MaxDecisionCriterion)
		}
		switch q.Type {
		case QuestionChoice:
			if len(q.Options) < 2 || len(q.Options) > MaxDecisionOptions {
				return fmt.Errorf("question %s: a choice needs 2 to %d options", q.ID, MaxDecisionOptions)
			}
			names := map[string]bool{}
			for _, o := range q.Options {
				if o.Name == "" || len(o.Name) > MaxDecisionNameLen || names[o.Name] || len(o.Description) > MaxDecisionCriterion {
					return fmt.Errorf("question %s: options need unique names of 1 to %d bytes and descriptions of at most %d",
						q.ID, MaxDecisionNameLen, MaxDecisionCriterion)
				}
				names[o.Name] = true
			}
		case QuestionYesNo:
			if len(q.Options) > 0 || len(q.Levels) > 0 {
				return fmt.Errorf("question %s: a yes/no question has no options or levels", q.ID)
			}
		case QuestionScore:
			if len(q.Levels) < 2 || len(q.Levels) > MaxDecisionLevels {
				return fmt.Errorf("question %s: a score needs 2 to %d levels", q.ID, MaxDecisionLevels)
			}
			for _, l := range q.Levels {
				if l == "" || len(l) > MaxDecisionNameLen {
					return fmt.Errorf("question %s: level names must be 1 to %d bytes", q.ID, MaxDecisionNameLen)
				}
			}
		default:
			return fmt.Errorf("question %s: the type must be %s, %s or %s", q.ID, QuestionChoice, QuestionYesNo, QuestionScore)
		}
	}
	return nil
}
