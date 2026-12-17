package steps

import "github.com/robertjndw/oakestra-oakassistant/internal/workflow"

// MaxPromptLength bounds the prompt input of the built-in agent step types,
// in characters: room to rewrite the longest built-in task several times.
const MaxPromptLength = 16000

// PromptInput is the prompt input of a built-in agent step type: the
// model's task, whose default is the step's built-in text, so the designer
// shows the real prompt and the author edits it in place. It is fenced
// like the generic agent's prompt: every value a template brings in
// reaches the runner apart from the author's words. Package featurekit
// keeps the data, the rules the server relies on and the result section
// outside it, so no task can drop them.
func PromptInput(def string) workflow.Input {
	return workflow.Input{Name: "prompt", Type: workflow.TypeString, Default: def, MaxLength: MaxPromptLength, Fenced: true,
		Description: "The model's task, starting from the built-in text; the data, the rules the server relies on and the " +
			"result format are added whatever it says. Templated values are untrusted data, fenced in the prompt."}
}
