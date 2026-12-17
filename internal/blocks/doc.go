// Package blocks is the list of the step types the server ships: one line
// per block, in catalog order. A step type is a steps.Block that its own
// package exports (catalog entry and implementation together); Steps
// collects them, Catalog builds the workflow.Catalog definitions are
// validated against (with the events and object types of the workflow
// package) and Registry the steps.Registry the engine runs them from. A
// duplicate id, an implementation that does not fit its kind, or a missing
// one is an error; start_workflow is the one block without an
// implementation, because the engine implements it (steps.EngineImplemented).
//
// Adding a step type is one package under internal/steps that exports its
// block, plus one line in Steps.
//
// Triggers lists the triggers without an item the same way (webhook,
// schedule, manual, one line each): Catalog appends their events after
// the forge's, and DefaultTriggers is the triggers.Registry the engine
// fires them from.
//
// Integrations adapts the integrations package (store and client) to
// steps.Integrations, the small interface http.request and notify.send
// call through: cmd hands it to the engine, so step packages never import
// integrations and no step sees an address or a credential. Its errors
// carry the client's outcome (not sent, unknown, answered) and a sentence.
//
// Only cmd and tests import this package: it imports every step package,
// and everything else gets the catalog from the engine (Engine.Catalog) or
// the registry it was handed.
package blocks
