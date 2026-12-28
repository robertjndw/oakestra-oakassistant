// Package steps is the contract between the workflow engine and the step
// types of the catalog. A step type's package exports it as a Block: its
// catalog entry (workflow.StepType) beside its implementation, so the two
// change together. internal/blocks lists the blocks and builds the
// workflow.Catalog and the Registry from them. An implementation is one of
// two interfaces, checked against the entry's kind when it is registered
// under its catalog id:
//
//   - AgentStep for the catalog's agent kind: Prepare builds the job's part
//     of the runner spec (jobs.Prepared, with the repository to check out
//     and its CheckoutRef), ResultSchema is the JSON Schema of the model's
//     result, and Finalize turns the validated result, the runner's report
//     and the change set into vetted outputs and an outcome. The engine
//     queues the job (owner "engine") and calls Finalize once the job is
//     done; Prepare runs when the runner fetches its spec.
//   - ActionStep for the action kind: Run does the work against the forge.
//     In a dry run it writes nothing and returns a Preview of what it
//     would do (the shape of the dashboard's job preview).
//
// PromptInput is the catalog entry of the prompt input every built-in
// agent step type has: its default is the kit's built-in task, it is fenced
// like the generic agent's prompt, and package kit keeps the data,
// the server's rules and the result section outside it.
//
// Integrations (Env.Integrations) is how a step reaches an outside service
// an admin set up: Lookup, Request (HTTP) and Send (chat), by name only.
// SendOnce makes such a call at most once where repeating it is unsafe: it
// marks the call pending in the claim before making it and keeps the
// answer after, retries what never left (unless the IntegrationError is
// Permanent), retries a 429 or 503 with Retry-After, and fails with a
// sentence when a write may have gone out without an answer. ReadOnlyIntegrations refuses every call in dry runs.
// CreatedMarker and CreatedByRun are the marker forge.open_issue puts on
// an issue and how the engine reads the run back from it.
//
// Both get an Env: the inputs already resolved against the run's data
// (fenced inputs as []workflow.Part, so model-facing text keeps untrusted
// values apart), the run's repository and forge, the step's Target
// repository and TargetForge (the one its repository input names, else the
// run's; both forges are read-only in dry runs), the item, the triggering forge event, the whole template data,
// the step's iteration in a repeat, and Previous, the latest output of the
// same step of the same workflow on the same item from an earlier real
// run (a plan to revise, a review to compare against), and Earlier, the
// rows of the same step that finished before in this run (inside a repeat:
// what the iterations before took and did, such as the feedback a failed
// round left unanswered). In a run without an item (Run.ItemLess: a
// webhook, a schedule or a form started it) the run's repository, forge and
// item are zero and a step reaches only its Target, or for an action with
// an on input the repository of the item an earlier step produced; no step
// may read the zero ones.
//
// Finalize gets AgentResult.Checkout, the commit the job's runner was
// given as the engine recorded it at Prepare. The engine has already
// failed the step when the change set says it was made on another commit,
// so an action that commits on the change set's base commits on what the
// job worked on, never on what a runner claims.
//
// Env.Changes hands an action the change set a changes value refers to
// together with Changes.Repository, the repository the job that made it
// was given a clone token for, as the job's row recorded it when the
// runner fetched its spec. An action commits a change set to that
// repository or nowhere; neither the runner nor a workflow input decides
// it.
//
// A Watch a step returns is in its Target repository: the engine records
// which, so a pull request opened elsewhere is never confused with the run
// repository's item of the same number. Each call has a deadline (the
// context's); running past it is retried like a RetryError.
//
// Run may be called again for the same step after a crash or a retryable
// error, so a step that writes keeps a Claim: a small JSON value stored on
// its step row. It saves the claim before the external write (the branch
// name it takes, the comment it is about to post) and reads it back on the
// next try to find the write it made instead of making a second one.
// Saving fails with ErrStopped once the run moved on (cancelled), and the
// step must then stop without writing.
//
// Errors steer what the engine does: SkipError skips the step (whatever
// needs its outputs is skipped too), FailError fails it with a sentence for
// people, RetryError asks for another try after a backoff that honours the
// forge's rate limit; any other error is retried when forge.Transient says
// so and fails the step otherwise. Reasons are plain sentences; raw errors
// only go to the log.
//
// Optional interfaces: OutcomeChecker reads the forge some days after a
// real write to record what came of it; TriggerObserver acts when a
// trigger of a workflow using the step type was settled (removing the
// handle's review request for a head reviewed already). Phased names the
// job phase of an agent step type whose kit has several prompts, and Wording
// names its work in the sentence of a job that ran out of steps. InputChecker
// judges inputs the catalog cannot (review layouts) when a workflow is saved.
//
// StartChecker lets a step type refuse an automatic trigger before any run,
// job or model call exists (a reopened issue the assistant triaged already);
// commands are never asked. Env.Provenance says, per input, whether the value
// was written by the workflow's author or is the rendered output of a step
// whose catalog output is marked Rendered (the comment of enrich); text the
// forge or a model wrote has neither, and a step that posts it defuses
// mentions and markers. Done.Writes lists the steps that took a step's
// outputs and wrote for real, which is what an OutcomeChecker of a step
// that only decides (triage, whose comment triage.post writes) looks at.
//
// Env.Decider is how a step puts one fixed question about untrusted text to
// the decision model (decide.ask): the Decider contract takes a Question
// (the author's text, a yes_no or choice kind, the subject as plain text)
// and returns an Answer with its source; the server's decider fences the
// subject and falls back to the language model, and nil means no model is
// set up. A step that only asks writes nothing, so it keeps no claim and a
// dry run gets the decider too.
//
// workflow.start and workflow.call are the step types without an
// implementation here: they start runs, which only the engine may, so the
// engine implements them and their entries (StartWorkflowBlock,
// CallWorkflowBlock) live in this package, where the engine and
// internal/blocks both see them (EngineImplemented). workflow.start hands
// on the run's item (Needs item); workflow.call hands values to another
// workflow's form and works in any run, which is why it is a step type of
// its own rather than a mode: what a run needs for a step is its catalog
// entry's.
//
// The input readers (StringInput, BoolInput, Int, IntInput, Strings,
// NonBlankStrings, DistinctStrings, ...) are the one copy every step type
// reads its resolved inputs with, whichever numeric or list type the
// definition's decoding left a value as.
//
// The package imports workflow, jobs, jobapi and forge, and nothing of the
// engine, so step types never reach into engine internals.
package steps
