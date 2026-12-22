// Package decider answers the fixed questions of workflows: it is the
// steps.Decider a server hands to engine.New (cmd wires it; the engine
// itself never imports llm). The engine asks it a workflow's ask conditions
// and hands it to steps as steps.Env.Decider, where the decide.ask step
// asks it mid-run.
//
// A question goes to the decision model first, where one is configured
// (llm.EndpointStore.ResolveDecision). For a yes/no question its probability
// of yes is compared with the question's threshold (0.7 when the workflow
// names none). A choice question goes there with the author's answers as
// its options; the model's
// pick counts only when it is one of them (matched without regard to case
// and returned in the author's spelling), with that answer's probability,
// else the model's confidence. When there is no decision model, or it does
// not answer, the default language model decides at temperature 0 (or at
// its own when it refuses that). It must reply with exactly {"answer":
// "yes" or "no", "reason": ...}, or for a choice question {"answer": one of
// the listed answers, "reason": ...}; anything else, an answer outside the
// list included, is no answer, never a guess. When neither answers, Decide
// returns an error and the caller fails visibly (the engine fails the run,
// so it can be retried); a question is never skipped silently. A question
// that cannot be asked (a choice question with fewer than two answers, two
// answers that differ only in case, an unknown kind) is an error before any
// call. The answer names the model and whether it was a fallback, and the
// engine stores an ask condition's answer before acting on it, so a stored
// answer is never asked again.
//
// The question and a choice question's answers are the workflow author's
// text and the only instruction. What the question is about (an item with
// its title, author, labels, changed paths and body, an event, or values
// earlier steps produced, capped by the caller) reaches both models inside
// one agent.Fence. Keys stay in the llm configs: errors carry an HTTP
// status or a redacted, clipped message, never an upstream body, and
// nothing logs a key.
//
// The package imports steps (for the Decider contract), llm and agent (for
// Fence).
package decider
