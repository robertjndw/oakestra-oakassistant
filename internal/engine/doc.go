// Package engine runs workflows: it stores workflows and their versions,
// matches forge events to triggers, and drives each run through its steps
// durably, so a crash at any point resumes where the run was.
//
// # Workflows and versions
//
// Save validates a definition (workflow.Validate, plus what only the
// server knows: step types it implements, repositories and connections
// that exist, a private repository never feeding a public one unless
// allow_private_to_public, judged per run: for each listened repository,
// what a run on it reads, itself and the repositories its steps name,
// against what it writes; unknown visibility fails closed; and one
// enabled workflow per repository listening to
// issue.assigned_to_assistant) and stores it as a new immutable version. A
// run pins the version it started with; editing a workflow never changes
// a run in progress. Versions stored in the older form (repositories at the
// top) decode through workflow's lift, so runs pinned to them go on.
//
// Each repository trigger listens only on the repositories it names: Save
// resolves them to ids and stores, per repository, the indexes of the
// repository triggers that name it (workflow_repositories.triggers) and
// whether one of those listens to the assignment, never matching on
// reference text at run time, since connections can be renamed. An event on
// a repository is matched only against those triggers' matchers, and
// start_workflow, a manual run and a backfill need the repository to be
// listened to (start_workflow by a trigger with workflow.started). A
// repository the definition names (a trigger's or a step's) that nobody
// added yet but its connection can see (in its discovery, or, where the
// discovery stopped at its cap, by the repository's own checks) is added on
// the way by SaveRequest.Repositories, the admin API's way of adding one,
// only once every other check passed, and taken back when the save fails
// after all unless a workflow listens to it by then (the delete itself
// decides); Validate accepts it and adds nothing, and a definition naming
// one the connection cannot see is refused. An enabled workflow (Save and
// SetEnabled, judged again inside their transactions) with a repository
// trigger without repositories is refused at
// triggers[i].repository.repositories; switched off it saves.
// DetachRepository takes a repository out of every workflow and deletes it
// in one transaction, or changes nothing.
//
// Disabling stops new runs only: live runs go on with
// their version. Deleting is soft (the name is free again, the runs stay
// readable) and cancels live runs like a person's cancel, finally
// included. start_workflow names its target; a target that is missing,
// disabled or lacks the workflow.started trigger is a warning when saving
// and a skipped step at run time, never a crash; a target that exists and
// has no item (a webhook, schedule or form workflow) is refused, since
// start_workflow hands on the run's item.
//
// Integrations: Save refuses an integration input (FormatIntegration,
// FormatChat) naming no integration or one of the wrong kind
// (Options.Integrations.Lookup), and warns, unless allow_private_to_public,
// when a run reads a private repository or one of unknown visibility and
// also sends to an integration. The steps check the name and kind again at
// run time and fail with a sentence. IntegrationUsers names the workflows
// whose current version (expanded, deleted ones left out) uses an
// integration, for the API's rename and delete guard.
//
// A version is stored as written, settings and references included
// (workflow_versions); the engine runs its expansion (workflow.Expand,
// cached per version, which is immutable), so a run keeps the settings of
// its version. Save checks step types, repositories, visibility and the
// assignment listener on the expansion and translates their problems back
// to the setting that caused them; a setting nothing uses is a warning. A
// step the settings switched off is never prepared, started or recognised
// as a command and shows as skipped with SkipSwitchedOff, apart from a
// data condition's SkipCondition; a trigger the settings switched off is
// not there, so its event stores no run.
//
// # Tables (owner engine, migration 00016)
//
//   - workflows: one row per workflow, its current version and enabled.
//   - workflow_versions: the canonical JSON of every version.
//   - workflow_repositories: where each workflow listens, with the indexes
//     of the repository triggers naming the repository (triggers, 00021)
//     and a flag for the assignment trigger among them (checked inside the
//     save's transaction).
//   - runs: one per run, with the dedupe key (unique), state, the
//     condition's stored answers, the template data the run started with
//     (item, event, and the forge event), how it ended (outcome, reason,
//     step, event, row) and the finally state.
//   - run_steps: one per step execution, keyed by run, path and iteration
//     (unique). It holds outputs, outcome, preview, the step's claim, the
//     watch target with its repository, an agent step's current job key,
//     job id and result schema, a wait's deadline and outcome checks.
//   - run_jobs: the ledger of every job key a run handed out, written with
//     the key and so before its job exists: the job once known, whether the
//     key still serves its row (retired), whether its job needs no more
//     cancelling, and the state of its change set (held, release,
//     released). Cleanup goes by this ledger, never by what a row holds
//     now, so a retry that gives a row a new key, a cancel the job had not
//     heard of yet or a crash between Enqueue and recording the job id
//     leaks neither a job nor a change set.
//   - run_events: every event a run took (start, wait, cancel), early
//     commands kept for a wait still to come, and feedback items counted
//     (seen:<repository>:<kind>:<id>), keyed by run and trigger id, so a
//     redelivered event is never taken twice. Trigger ids start with the
//     repository id, since a run takes events from every repository its
//     steps opened pull requests in.
//   - run_targets: pull requests a run's steps opened, in whatever
//     repository, so events there reach the run.
//   - workflow_triggers (migration 00019): one row per trigger without an
//     item of a workflow's current version, kept in step by Save,
//     SetEnabled and Delete in their transactions and matched by trigger
//     key (workflow.TriggerKey), so a webhook's public id and sealed
//     secret survive edits; a schedule's next due time and the spec it was
//     computed from; the last error and when it last fired.
//
// A run also has a problem: a sentence while trouble that will not pass by
// itself (revoked credentials, a repository removed after the workflow was
// saved) keeps it from advancing. After stuckLimit the current step fails
// with it, freeing the run's flood-cap slot for a retry once fixed.
// Transient trouble and storage errors only back the run off.
//
// # States
//
// A run is running, waiting (an open wait), done, skipped (the workflow's
// condition said no; pruned after SkippedRetention), failed or cancelled.
// A step row is running, waiting, done, skipped, failed or cancelled. Every
// change is a guarded update: main steps only while the run is running,
// finally steps only while finally_state is pending, a wait's event only
// while the run is waiting, a cancel only while the run is live. A move
// decided on a stale read therefore changes nothing, and a cancel always
// wins over a tick that read the run before it.
//
// # Advancing
//
// The walker is stateless: it replays the definition over the run's rows
// and finds the next move (start a step, settle it, open or time out a
// wait, iterate a repeat, end the run). Each move is one transaction.
// Due runs (next_at passed or unset) are advanced oldest first, a bounded
// number of moves each, Workers at once and never one run twice at once.
// Run starts these advances without waiting for them, so a slow call holds
// up only its own run; Tick is the same pass for callers that wait. Wake
// starts a pass early.
// Every call out of the server (a step's Run or Finalize, a decision, an
// outcome check, a watched-event read) has CallTimeout: passing it is a
// retry, except for a decision, which fails the run visibly. A server
// shutdown stores nothing, neither a failure nor a counted try. Outcome
// checks run beside the advances (Run), never inside a pass. Agent steps queue a job under the key engine|row|attempt and park;
// JobEnded only wakes the run, which reads the job row itself. Actions run
// inline; a retryable error parks the row with a backoff.
//
// A branch decides its arm once, in the transaction that inserts its row
// (outcome: the case name, "else" or "" for none) together with skipped
// rows (SkipArm) for the top-level steps of the arms not taken; a replay
// reads the arm from the row and never evaluates the cases again, and
// steps of an untaken arm read as skipped at any depth. Retry keeps a
// stored arm unless the branch row itself failed (its cases could not be
// checked), which decides again. Inside a repeat the arm is per iteration.
//
// A parallel's lanes are walked side by side within the run's one worker:
// every advance gives each lane its next move in order, so a lane parked
// on a job or a backoff never holds up another; a lane with trouble backs
// off alone. The run parks until the earliest lane is due. A step failing
// for good without on_failure: continue ends the run, which cancels the
// other lanes' jobs through the ledger as any end does; a retry resets
// only the failed lane's rows and keeps what the others finished. The
// parallel's row is done when every lane is. Because lanes of one run never
// run at once, two claims of one run (a branch name, a comment marker)
// never race; validation still refuses one comment marker in two lanes.
//
// A step acts on its target repository: the one its repository input
// names, else the run's. Its Env carries both repositories with their
// forges (read-only in dry runs); what it watches (steps.Watch) is stored
// with the target's id, matched against events of that repository and
// read by the poll of that repository through its own connection.
//
// # Crash safety
//
// Every window between two writes is closed by one of: the guard of the
// next write (a repeated move finds its row present: insert ... on
// conflict do nothing), the dedupe key (a run, or a job by its key, is
// created once), run_events (an event is taken once, in the transaction
// that acts on it), or the step's claim (an action reads what it did
// before). Writes outside the database that cannot be keyed (releasing a
// change set, cancelling a job) are marked first in run_jobs and done by
// the sweep, which finds the job by id or by key and repeats until marked
// done. Kept commands are read in the transaction that opens a wait, so a
// command kept meanwhile fails keepEarly's guard and is offered to the
// open wait instead. Tests abort at every write and
// every step call and rebuild the engine on the same database.
//
// # Waits
//
// A wait records its deadline when it opens; timeouts are computed from it,
// never from memory. Events go to the live runs of their item (and of the pull
// requests their steps opened) before any trigger: a run's cancel_on (workflow
// level, then each repeat the run is inside), the open wait's cases, or an
// early command for a wait still ahead, kept in run_events and taken oldest
// first when that wait opens. A workflow one of whose runs took an event
// starts no new run from it. Watched events (comment.thumbs_up, pull.feedback)
// have no forge event: after each poll the watcher reads the reactions or the
// feedback a waiting run's case points at, a bounded number of runs per poll,
// least recently looked at first. A thumbs-up counts only when given after the
// watched comment's current text was posted (Watch.Since); each feedback item
// counts once, and the pull.feedback event lists the items it counted
// (event.feedback) for the step that answers them. A pull.closed case with of
// is also met by the watched pull request's state, read on every poll while
// the run waits: the event of a merge or close that happened while the run was
// busy found no open wait and is gone, and a deleted pull request (not found)
// counts as closed. A thumbs-up case whose comment is gone ends the run with
// outcome comment_deleted (OutcomeCommentDeleted). A comment command that
// names a command of a listening workflow (a trigger, a cancel_on or a wait
// case, on the subject's kind, from an allowed author, and with of on an item
// of one of its runs) but that nothing took gets the confused reaction.
//
// An agent step's job is pinned to the commit its runner checks out: the
// owner's Prepare stores Prepared.Refs.HeadSHA in the row's claim before
// the spec leaves the server, Finalize gets it as AgentResult.Checkout, and
// a change set based on another commit fails the step.
//
// # Triggers, dedupe and caps
//
// A trigger's once_per (item, head or event) makes the run's dedupe key,
// unique in the database. A failed, cancelled or skipped run under the
// same key is run again only by a manual command or an event the catalog
// marks rerun (a review request); its key is renamed aside in the
// transaction that inserts the new run, and only when one is inserted. if_running skip refuses a second live run on the item,
// replace cancels the live one in the transaction that inserts the new.
// Commands need write access (narrowed by from; from never widens), and
// runs they start are manual. Runs from other events are automatic and
// capped by the settings max_auto_jobs_per_repo (automatic runs running
// on the repository; waiting runs do not count) and
// max_auto_jobs_per_author_hour, checked in the transaction that inserts
// the run and before any model call. A trigger over a cap comes back to
// the poller as forge.SkippedEvent.
//
// # Runs without an item
//
// A workflow whose triggers are all without an item (webhook.received,
// schedule.due, manual.started; workflow.IsItemLess) has no repository and
// no item: its runs store repository_id NULL (Run.RepositoryID ""),
// an empty item_kind and item_number 0 (Run.ItemLess), and their template data
// has an empty item and the trigger's event. A step reaches only the
// repository its repository input names (steps.Env.Target through
// TargetForge), or for an action with an on input the repository of the
// item an earlier step produced; Env.Repository, Forge and Item stay zero
// (steps.Run.ItemLess). An agent job belongs to the repository its step
// checks out, or to none for workspace: none, and then takes the default
// LLM endpoint and model, the default runner image and no placement.
// Triggers start such runs through TriggerHost (see package triggers);
// their dedupe key is wf|<workflow>|-|trigger:<key>|<scope>. if_running
// defaults to allow: runs go side by side unless the workflow says skip
// or replace, which then look at the workflow's live runs without an item.
// Automatic starts (a webhook, a schedule) are capped per workflow by
// max_auto_runs_per_workflow (running runs; waiting ones do not count), in
// the transaction that inserts the run; manual ones are not. Visibility
// judges what the steps name (fail closed); an ask condition reads the
// event, capped like an item and fenced by the decider. Retry works (with
// if_running checked against the workflow's live runs); Start on an item
// and Backfill refuse with a sentence; dry runs, cancel and finally work as
// for any run; previous outputs come from the workflow's earlier runs
// without an item. Outcome checks never run for them.
//
// # Conditions and decisions
//
// The workflow's if is decided once per run, after the run exists and
// passed the caps: field checks are free, each ask goes to the Decider and
// its answer is stored on the run before anything acts on it. A condition
// that does not hold stores the run as skipped with the question, the
// answer the model gave (a yes under not), the probability and the reason;
// a decision error fails the run with a sentence, and a retry asks again.
// A decision cut short by a shutdown only backs the run off; one past
// CallTimeout fails the run like any decision error. The Decider is
// package decider in a server (cmd hands it in, so the engine never
// imports llm): the decision model first, the language model when there
// is none or it fails. A question about a pull request carries its changed
// paths, read from the forge when the question is asked (trouble reading
// them backs the run off); the item text is capped at 32 KiB. The stored
// answer names the model that gave it (Decision.Source, Model, Fallback),
// and the skip sentence says which model answered. A condition the trigger
// check cannot evaluate starts nothing and is logged.
//
// Before its condition, a real run checks again what Save checked about
// visibility, with the forge's visibility of today, for the flow of its own
// repository: a run that would carry private content into a public
// repository without allow_private_to_public fails with a sentence before
// any model call or job, and can be retried once that changed. Only a run
// whose steps name another repository than the ones they read asks the
// forge; dry runs write nothing and are not checked.
//
// # Ends
//
// cancel_on, end steps, a failure without on_failure: continue, a wait's
// timeout with on_timeout end, or the last step end the run. Steps that
// need a skipped step's outputs are skipped. finally runs once after done,
// failed or cancelled (not skipped), also after a person's cancel; a
// failure inside it is recorded and changes nothing. Retry resumes a
// failed or cancelled run at the step that ended it, keeping earlier
// outputs and claims; it refuses a deleted workflow's run and one beside
// another live run of the workflow on the same item, checked in its
// transaction.
//
// # Dry runs
//
// A dry run (admin only) writes nothing to the forge, reactions included:
// its steps get a read-only forge and return previews. A wait ends a dry
// run with a note saying what a real run would wait for.
//
// # Text and limits
//
// Reasons and notes people see are sentences; raw errors only reach the
// log. Rows hold no secrets. Outputs are capped at 256 KiB per step,
// previews and stored inputs likewise bounded.
//
// # Step types
//
// A step type may implement optional parts of steps: TriggerObserver (after
// a trigger was settled, on the type of each step of the workflow),
// OutcomeChecker, Phased, Wording (the engine's jobs.Wording takes the
// sentence of a job out of steps from the step type of the job's row) and
// InputChecker (Save refuses the inputs it judges bad, with the path of the
// input).
//
// An issue the assistant opened with forge.create_issue carries a marker
// naming the run (steps.CreatedMarker); an automatic trigger on it never
// starts the workflow of that run again, nor one further back in the chain
// of issues and start_workflow steps that led to it, so issue.opened cannot
// loop, not through a second workflow either. A marker in somebody else's
// issue counts for nothing.
//
// StartedByOf derives what started a run (event, command, webhook,
// schedule, manual, workflow, backfill) from the stored event and dedupe
// key, so it also reads runs stored before it existed.
//
// StartChecker (CheckStart) is asked before an automatic trigger starts a
// run, once per step type of the workflow; a refusal starts nothing and is
// logged. if_running: replace lets a command take the place of the live
// automatic run of the item, while an automatic trigger (or a follow-up from
// start_workflow) never replaces or doubles a run a person started.
// start_workflow does not supersede a failed or cancelled run under its key.
//
// Outcome checks: when a step that wrote for real finishes, the producers
// whose outputs it used (the triage behind a comment, labels, assignee and
// type) get their clock, once; OutcomeDelay later, a few per tick, the step
// type reads the forge with the writes in Done.Writes. A check that fails is
// tried at most five times with a backoff, one that meets a rate limit uses
// no try, an item that is gone stores {"gone":true}, and nothing older than
// 60 days is checked. OutcomeWindows and OutcomeSummaries read the stored
// outcomes of a workflow on a repository (database only).
//
// Backfill starts a workflow on open issues nobody handled (not the
// assistant's own, no live or finished real run, nothing a step type refuses),
// at most MaxBackfill at a time, as manual runs under the automatic trigger's
// key.
//
// A step's steps.Result.Note (what it did, in one sentence: "Started the
// workflow ...", "Dry run: ...") is stored on its run_steps row, cut to 500
// bytes, cleared when the step is retried, and shown as RunStep.Note; a skip
// or a failure keeps its sentence in the row's error.
//
// ImportTx writes, inside the caller's transaction, workflows and runs as
// they stand (rows, run_events, run_targets), for package legacyimport,
// which carries the fixed features over once. Such runs are marked
// imported (runs.imported, migration 00018): they have no rows of what came
// before them, so Retry refuses them; a waiting one goes on like any run.
// cmd/oas-server runs the engine beside the poller and the job loop.
package engine
