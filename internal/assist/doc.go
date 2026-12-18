// Package assist is the workflow assistant: an admin describes a workflow
// in plain language, a language model drafts its definition and asks where
// something is unclear, and the server validates and repairs the draft
// before it answers. It stores nothing; the admin API serves it on
// POST /admin/v1/workflows/assist and the admin saves a draft like any
// definition written by hand, through Save and its checks.
//
// It imports llm, workflow and agent (for Fence) only. What it needs of the
// engine, the forge and the integrations comes in as values: the catalog,
// a ValidateFunc (the engine's Validate, which runs workflow.Validate plus
// the checks that need outside data) and Names, the names of accounts,
// repositories and integrations. Names only: the model never sees an
// address, a configuration or a secret. The model is the default
// endpoint's, or its feature_models["assistant"] (Feature); the API key
// stays in the llm config, and every failure is a sentence (ModelError)
// built from the error's kind, never an upstream body.
//
// # A turn
//
// CheckMessages applies the limits first (at most MaxMessages messages,
// MaxMessageBytes in all, none empty, roles user and assistant, the last
// one the admin's). The system prompt (SystemPrompt) opens with Marker and
// holds the task, the answer's format, the rules for asking, the
// definition format, the catalog in a terse text form, three built-in
// templates as worked examples (settings expanded away) and, fenced, the
// names. The admin's messages are the instruction and go in as they are;
// the workflow as it is now is fenced data in the last of them.
//
// The model answers one JSON object {message, definition, questions}. No
// tool calling and no response_format: local models garble both. The
// parser takes the first object in the text that decodes and has one of
// those keys (so a code fence, prose or thinking around it does not
// matter) and accepts the definition as an object or as YAML or JSON text.
//
// Up to MaxAttempts calls per turn: an answer that is not the object, a
// definition that does not decode or one Validate finds problems in is
// sent back with one correction message listing the problems (capped), and
// the model tries again. A definition whose only problems are names that
// do not exist ends the loop at once, since another round could only make
// a name up. The answer is the last definition that decoded, with its
// problems (an invalid draft after the last call is no error), else the
// questions of an answer whose definition did not decode, else a
// ModelError. An error of Validate itself (a forge that does not answer)
// ends the turn.
//
// # Questions
//
// The model asks at most MaxQuestions; each states the assumption the
// draft made, may offer up to six options and may name the path of its
// trigger or step. The server adds its own first, from what the checks
// know better: a repository trigger without repositories, and a trigger or
// step whose repository, account or integration does not exist or has the
// wrong kind, matched by the problem's path against the places that hold
// names (through settings too), never by its wording. Each lists the known
// names as options; a model question about the same place is dropped.
//
// Model text is plain text in an admin UI: the message is clipped to 600
// bytes, each question field to 300, each option to 80, control characters
// are dropped, a question without text is dropped and a path that is not a
// trigger's or a step's is removed.
package assist
