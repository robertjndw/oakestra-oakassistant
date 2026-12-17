// Package decider answers the ask conditions of workflows: it is the
// engine.Decider a server hands to engine.New (cmd wires it; the engine
// itself never imports llm).
//
// A question goes to the decision model first, where one is configured
// (llm.EndpointStore.ResolveDecision), as one yes/no question; its probability
// of yes is compared with the condition's threshold (0.7 when the workflow
// names none). When there is no decision model, or it does not answer, the
// default language model decides at temperature 0 (or at its own when it
// refuses that). It must reply with exactly {"answer": "yes" or "no",
// "reason": ...}; anything else is no answer. When neither answers, Decide
// returns an error and the engine fails the run visibly, so it can be retried;
// a question is never skipped silently. The answer names the model and whether
// it was a fallback, and the engine stores it before acting on it, so a stored
// answer is never asked again.
//
// The question is the workflow author's text and the only instruction. The
// item (title, author, labels, changed paths, body, capped by the engine)
// reaches both models inside one agent.Fence. Keys stay in the llm
// configs: errors carry an HTTP status or a redacted, clipped message,
// never an upstream body, and nothing logs a key.
//
// The package imports engine (for its types), llm and agent (for Fence).
package decider
