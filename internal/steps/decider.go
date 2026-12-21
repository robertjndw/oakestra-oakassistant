package steps

import "context"

// Decider answers one fixed question about untrusted text: the decision
// model first, the language model at temperature 0 when there is none or
// it fails. Package decider implements it; cmd hands it to the engine,
// which uses it for a workflow's ask conditions and hands it to steps as
// Env.Decider. An error means no model answered; it never holds a key or
// an upstream body.
type Decider interface {
	Decide(ctx context.Context, q Question) (Answer, error)
}

// Kinds of a Question.
const (
	// QuestionYesNo is answered with Answer.Yes: the probability of yes
	// reaches Threshold.
	QuestionYesNo = "yes_no"
	// QuestionChoice is answered with Answer.Choice, one of Choices.
	QuestionChoice = "choice"
)

// Question is one question with what it is about.
type Question struct {
	// Text is the question. It is the workflow author's words and the only
	// thing a model reads as its instruction.
	Text string
	// Kind is QuestionYesNo ("" means the same) or QuestionChoice.
	Kind string
	// Threshold is the probability of yes a yes_no question needs.
	Threshold float64
	// Choices are the answers a choice question may take, as the author
	// wrote them.
	Choices []string
	// Subject is what the question is about as untrusted text (an item, an
	// event, values earlier steps produced), capped by the caller; the
	// decider fences it and never reads it as instructions.
	Subject string
	RunID   string
}

// Answer is a model's answer to a Question.
type Answer struct {
	// Yes answers a yes_no question; Choice a choice question, exactly one
	// of Question.Choices.
	Yes    bool
	Choice string
	// Probability is the decision model's probability of yes, or of the
	// chosen answer. A language model gives none: 1 for what it answered,
	// 0 for no.
	Probability float64
	Reason      string
	// Source is SourceDecisionModel or SourceLanguageModel, Model the
	// model's name. Fallback is true when the decision model was asked
	// first and did not answer.
	Source   string
	Model    string
	Fallback bool
}

// Sources of an Answer.
const (
	SourceDecisionModel = "decision_model"
	SourceLanguageModel = "language_model"
)
