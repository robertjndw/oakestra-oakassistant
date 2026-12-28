// Package decide is the action step type decide.ask: one fixed question,
// written by the workflow's author, put to the decision model through
// steps.Env.Decider (package decider; the language model at temperature 0
// answers when there is no decision model or it fails). Its answer becomes
// outputs (yes or choice, probability, reason, model, source), so later
// steps check it in an if or a branch; a workflow's top-level ask condition
// can only start or skip the whole run.
//
// What the question looks at is built on the server as plain text and
// handed to the decider as the question's subject, which it fences: what
// the context input names about the run's item (item, item.diff,
// item.comments, read through the run's forge with caps like the agent
// step's, the assistant's own comments left out), then the about input
// (templated values, anything that is not text as JSON). A run without an
// item fetches no context and, when about renders to nothing, uses the
// run's event, as an ask condition does. The whole is capped at MaxSubject;
// the step's note says what was cut or ignored.
//
// The step writes nothing, so it saves no claim: asking again after a
// crash only costs a model call, and a dry run decides like a real one.
// Without a decider, when no model answers, or when a choice answer is not
// one of the author's choices, the step fails with a sentence; the
// decider's error is only logged. A shutdown (the context ending) is
// returned as it is, so the engine asks again after the restart. The
// reason output is model text and never rendered.
//
// CheckInputs refuses at save time what the catalog cannot say: a choice
// question without 2 to 10 distinct one-line choices, choices on a yes_no
// question, a threshold on a choice question or outside (0, 1], and a
// question with neither context nor about.
package decide
