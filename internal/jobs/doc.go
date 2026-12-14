// Package jobs is the job queue and its loop: it turns forge events into
// jobs (Sink, the poller's sink), runs each job as one Oakestra one_shot
// service, serves the job API the runner talks to (Handler, mounted on the
// public listener under /internal/v1/jobs/) including the LLM proxy, and
// hands results to the feature's Publish.
//
// # States
//
//	queued -> launching -> running -> publishing -> done
//	   any live state -> failed | cancelled
//
// Tick advances every live job by at most one idempotent step; each step
// writes with a guarded UPDATE (WHERE state = <expected>), so a step that
// lost a race to a cancel or a result changes nothing. Failures are also
// guarded by the outcome the step read, so a result the runner delivered
// meanwhile survives a timeout decided on the stale read, and the publish
// step claims its job before publishing and again before queuing
// follow-ups, so a cancel stops a publish the tick had already scheduled. A failure while
// launching or running goes back to queued with exponential backoff while
// attempts remain (MaxAttempts); auth, quota, steps, budget, refused
// request, model, invalid-result, timeout and publish failures are final,
// and each gets a sentence that names the limit or the problem and what to
// change (incompleteReason). The automatic retry budget
// counts attempts since retry_base: a manual retry (Retry, or a comment
// command requeueing a finished job) sets retry_base to the current
// attempt, so a person retrying gets the full budget again.
//
// Every move into a terminal state goes through execEnding (setStateIf for
// the tick and the job API, Cancel, startTokenReused). When it moved a row
// into failed or cancelled, a feature that implements
// features.JobEndObserver is told once the transaction is committed
// (jobEnded, ended.go): in a goroutine of its own tracked like the outcome
// step, with a detached context and a one minute timeout, so neither the
// tick nor an admin's cancel request waits on the forge and no transaction
// is open while the feature writes. It re-reads the row and gives up when
// the job is a dry run, is no longer failed or cancelled (retried
// meanwhile), the feature is off, or another real job of the feature on
// the same subject is still live; otherwise JobEnded gets the job, the
// repository's current mode and the stored error. Errors are logged only.
// A failure that goes back to queued is no terminal move and tells
// nothing. The call is not durable: a crash right after the move loses it.
//
// # Services
//
// One service per attempt, named ServiceName(job id, attempt): a
// deterministic hash, written to the row before CreateService, so a
// server that crashed between creating the service and recording its id
// adopts it by name. The service is deleted on every terminal path, on
// the result (the runner is done), on cancel and on timeout; the
// service_deleted flag keeps that step in the work list until it
// succeeded. ScanOrphans deletes services with the job prefix that no
// row owns.
//
// # Job tokens
//
// Each attempt gets a random start token; only its SHA-256 is stored. The
// service environment carries OAS_PUBLIC_URL, OAS_JOB_ID and the start
// token, nothing else. The start token is accepted by GET spec only, and
// only once: one guarded UPDATE replaces the stored hash with that of a
// fresh session token, which the spec answer carries, and keeps the spent
// hash in bootstrap_hash. Every other route takes only the session token.
// The start token presented again (someone else read the service
// definition, or won the race against the runner) gets a 409, a job event
// and fails the job for good. Tokens are accepted only while the job is
// launching or running and the hash is cleared when the result is
// accepted or the job ends. Every other auth failure gets the same 401.
//
// # Limits
//
// A job's limits are derived once, when the queued step launches it
// (jobLimits in limits.go), and stored in jobs.limits:
//
//   - steps: the job_max_steps setting (per feature, whatever the
//     phase), else the feature kit's default for the job's phase
//     (featurekit.StepsFor)
//   - output cap per request: 8192 tokens, 32768 for a model the endpoint
//     lists with the reasoning feature (its thinking counts against the
//     cap), and never more than a quarter of the window
//   - context size: the window minus the output cap, at most 64000; 32000
//     when the endpoint does not report a window (contextwindow.go)
//   - token ceiling: job_token_budget when set, else steps times (context
//     size plus output cap)
//   - request ceiling: twice the steps plus 16
//
// An automatic retry keeps the limits and shares the ceilings with the
// earlier attempts. A manual retry clears them, so the next launch takes
// the current settings. The spec hands the runner the steps, context size,
// output cap and the tokens left under the ceiling. A job launched before
// limits were stored gets them on its first use.
//
// # LLM proxy
//
// The runner's LLM client points at /internal/v1/jobs/{id}/llm/v1. The
// proxy resolves the job's endpoint, rebuilds the request from an
// allowlist of fields (proxyFields), injects the real API key, forces the
// job's model, clamps max_tokens or max_completion_tokens to the rest of
// the job's token ceiling and of the model's context window
// (contextwindow.go), sets the job's output cap on a request that names
// none, and enforces the job's request and token ceilings; over one it
// answers 429 with code llm.CodeJobLimit, never the endpoint's quota code.
// An answer without usage is charged estimates of the request and of the
// answer itself. The key is scrubbed from upstream responses and never
// logged.
//
// # Decision model
//
// At launch, a job whose feature's kit is a featurekit.Decider (triage,
// enrichment) is given the decision model llm.ResolveDecision picks, when
// the LLMResolver also implements DecisionResolver; decision_model and
// decision_endpoint_id are stored on the row and the spec carries
// jobapi.DecisionSpec. Having none never holds a job back: the event "No
// decision model is available; the language model decides." says so.
// POST /internal/v1/jobs/{id}/decide (proxyDecide) is the only way to the
// decision model: session token, the job's request and token ceilings
// (input_tokens and output_tokens, or an estimate without usage), the
// model stored at launch forced and re-resolved from the stored endpoint
// (gone means 404), the request rebuilt from questions that pass
// jobapi.DecideRequest.Validate (choice, yes/no or score only, at most 64,
// bounded sizes), the key injected and scrubbed through the same forward
// as chat, and only the normalised answers sent back, never the upstream
// body. A job without a decision model gets 404 there.
//
// # Sink and flood caps
//
// Sink asks every feature that is not off for triggers. It returns an
// error (the poller delivers the event again) for storage errors and
// transient forge trouble only; permanent forge errors drop the event for
// that feature with a log line. Automatic triggers (not comment commands,
// not manual or follow-up jobs) are capped per repository by the jobs
// waiting or running (max_auto_jobs_per_repo) and per author by the jobs
// of the last hour (max_auto_jobs_per_author_hour), checked inside
// Enqueue's transaction; a trigger over a cap is skipped and comes back to
// the poller as a *forge.SkippedEvent, which shows as a warning on the
// repository.
// A trigger whose job exists starts nothing, unless it is manual or marked
// Rerun and that job failed or was cancelled, which requeues it; a feature
// that implements features.ExistingJobObserver is told about the others,
// and one that implements features.QueuedObserver about each event trigger
// that did become a job (from Handle only, not Polled).
// Trigger.Phase is stored in jobs.phase and handed back as Job.Phase and
// jobapi.Spec.Phase; a non-empty Trigger.Author replaces the event's author
// for the flood caps and the stored author.
//
// Sink.Polled is the poller's after-poll hook (poller.PollObserver): every
// implemented feature that is not off and implements features.Watcher is
// asked for the jobs that are due, which are enqueued like Handle's
// without an event (event {}), manual ones uncapped and the others as
// automatic with Trigger.Author as the author. A flood cap skip comes back
// as a *forge.SkippedEvent, a transient forge error of Watch is returned
// for the poller to log, and other Watch errors are only logged: the next
// poll asks again, and nothing of the poller's cursors depends on it.
//
// # Backfill
//
// The poller's first poll emits nothing, so items that were open before
// a repository was added are never triggered. PlanBackfill asks a
// features.Backfiller for its candidates and gives each the status of the
// real (not dry run) jobs it has: new, failed (only failed or cancelled
// jobs), active or done. Backfill queues the requested numbers of a fresh
// plan that are new or failed, at most MaxBackfill per request, and skips
// the rest with a reason. The jobs are manual (an admin picked them), so
// the flood caps do not apply and a failed job under the same key runs
// again; the candidates carry the automatic trigger's key, so a
// backfilled subject is never also run automatically. The mode follows
// Trigger: an off feature only takes dry runs.
//
// # Results and publishing
//
// POST result is accepted once and validated against the feature's schema;
// publishing validates again, then calls Feature.Publish with the
// repository's current mode (off cancels). A dry run stores the preview
// and writes nothing to the forge.
//
// # Changes
//
// An editing job (tool set edit or edit_run) uploads the files it changed
// with POST /internal/v1/jobs/{id}/changes (serveChanges, changes.go)
// before its result: session token, only while the job is running and
// before its result was accepted, a body of at most
// jobapi.MaxChangesBytes. The server checks only the shape (base_sha set,
// paths that pass jobapi.CheckChangePath and appear once, a known mode or
// a deletion without content); which paths may be written and how many is
// for the feature's Publish, which gets the stored set as
// features.Job.Changes (nil when nothing was uploaded). The set is kept in
// job_changes, one row per job, replaced by a later upload. The queued step
// deletes it before launching another attempt (automatic or manual retry),
// and every move to a terminal state deletes it in the same transaction
// (execEnding), so file contents never outlive the job. They are never
// logged; the job event only counts the files.
//
// After a real publish, the preview's FollowUps are queued as new jobs on
// the same subject with parent_job_id set (see package features for the
// rules that keep them from chaining). Their mode is the target's mode on
// the repository; a target that is off or unknown is skipped with an
// event on the parent job.
//
// published_mode records the mode a result was published in, empty when
// nothing was written for real (preview.Posted false: a dry run, a result
// the forge already had, or a publish that changed nothing); a triage that
// only set labels, an assignee or a type without its comment counts as
// published. With it a done job's finished_at is its publish time.
// Follow-ups do not depend on it: a real publish queues them either way.
//
// # Outcomes
//
// A feature that implements features.OutcomeChecker (issue triage) gets
// each published job checked once, OutcomeDelay (7 days) after it was
// published: CheckOutcome reads the forge, and its answer is stored on the
// job (outcome_check, outcome_checked_at) in a guarded update; a subject
// that is gone (forge.ErrNotFound) stores {"gone":true}. Only published
// jobs (published_mode set) up to 60 days old are checked. Tick starts the
// step every OutcomeInterval (a minute) and it runs beside the tick, so a
// slow forge never holds up job work; one run checks at most three jobs,
// oldest first, each bounded by a timeout, because each check is several
// forge reads on the installation's rate limit. Other errors back off
// (outcome_check_tries, outcome_check_next_at; 15 minutes, doubled) and
// after five failed tries the job is left without an outcome; a rate
// limit postpones the job to the forge's reset without using up a try and
// stops the run from asking that connection again. Failures are logged,
// never recorded as job events. Outcomes reads a repository's window for
// the admin API from the database only.
//
// # Issue jobs and tool sets
//
// Issue features pin the checkout to the default branch head (a SHA in
// the spec). Every spec names that head as Repo.DefaultSHA, the commit the
// runner reads the repository's instruction files from; buildSpec asks the
// forge for it where the feature's Prepare did not (jobs on a pull
// request), and leaves it empty only when the forge knows no default
// branch. The tool set a job gets is grantToolSet of the one its
// feature's Prepare asked for: read_only_run only for an issue job on a
// repository with reproduction enabled; edit as asked (what it changes
// reaches the forge only through Publish); edit_run only with reproduction
// enabled and on an issue or a pull request whose head is in the
// repository itself, else edit; anything else read_only. read_only_run and
// edit_run carry the reproduction commands and the run limits (half the
// job timeout for all commands, at most ten minutes each), so code from a
// fork is never run. Limits.MaxChangedFiles comes from
// Prepared.MaxChangedFiles. The clone token is read-only whatever the tool
// set: the server commits. Whether the runner actually
// offered the run tool and how often it was called comes from the
// runner's transcript (features.Job.Runner), not from the model's result.
//
// Errors stored on a job are plain sentences for the admin UI; they never
// contain tokens, keys or raw upstream bodies.
package jobs
