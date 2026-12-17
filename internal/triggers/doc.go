// Package triggers is the contract of the triggers without an item: the
// events that start a workflow from outside the forge (webhook.received,
// schedule.due, manual.started). Each trigger package (webhook, schedule,
// manual) exports a Block, its catalog event (workflow.EventType with a
// source of its own, its inputs and the event fields its runs get) beside
// its implementation, and internal/blocks lists them, one line each.
//
// A trigger never sees the engine's tables. It asks a Host, which the
// engine implements (engine.Engine.TriggerHost), to start a run (Start:
// workflow, trigger key, event name, dedupe scope, event fields, automatic
// or by whom) and reads what belongs to a trigger outside its definition:
// a webhook's public id and sealed secret (Hook), a schedule's due times
// (Due). A start is one transaction in the engine: the dedupe check, the
// flood cap (max_auto_runs_per_workflow, automatic starts only), if_running
// and a schedule's due-time move (Advance, guarded by its old value) go
// with the run insert, so a crash or a repeated call never gives two runs.
//
// Import direction: triggers imports only workflow; triggers/<name> import
// triggers and workflow (and nothing of the server: no store, engine or
// forge); engine imports triggers for the contract; blocks and cmd import
// the trigger packages.
package triggers
