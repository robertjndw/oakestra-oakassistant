// Package jobs is the job queue and its loop: it runs each job as one
// Oakestra one_shot service, serves the job API the runner talks to
// (Handler, mounted on the public listener under /internal/v1/jobs/)
// including the LLM proxy, and hands accepted results to the job's owner.
// A job's feature column only picks the runner's kit (featurekit); what
// the job is for is its owner's business.
//
// # Owners
//
// Every job belongs to an Owner, named on the row (jobs.owner, migration
// 00015) and registered with AddOwner under that name, so a restarted
// server hands each job back to the owner it was queued by. Rows from
// before owners existed carry "features", the fixed features, which are
// gone: package legacyimport cancels their live jobs (EndOwnerTx) when it
// carries them over to workflows, and their rows stay readable (List, Get,
// FeatureOutcomes for the outcomes they collected). Enqueue needs the owner and the owner's own idempotency
// key (jobs.dedupe_key is unique): the same key never yields a second job,
// and with Requeue set a failed or cancelled job under it runs again. The
// owner prepares the spec inputs (Prepare: mode, subject, refs, the tool
// set asked for, which repository is checked out and which ref), names the
// result schema (ResultSchema, checked when the result is posted) and hears of every move into a terminal state
// (JobEnded). A job whose owner is not registered fails with a sentence
// that says so instead of guessing.
//
// The terminal state on the row is what counts: JobEnded is called after
// the commit, not durably, so an owner that must not miss an end re-reads
// its jobs (Get) after a restart. Optional interfaces: a ChangeKeeper keeps an
// editing job's change set past its end until it calls ReleaseChanges; a
// Wording names the work in the sentence of an incomplete result.
//
// # States
//
//	queued -> launching -> running -> done
//	   any live state -> failed | cancelled
//
// A job goes from running to done once its result is accepted; its owner
// acts on the result. publishing is a state only the fixed features' jobs
// had; a row still in it is cancelled by the next tick.
//
// Tick advances every live job by at most one idempotent step; each step
// writes with a guarded UPDATE (WHERE state = <expected>), so a step that
// lost a race to a cancel or a result changes nothing. Failures are also
// guarded by the outcome the step read, so a result the runner delivered
// meanwhile survives a timeout decided on the stale read. A failure while
// launching or running goes back to queued with exponential backoff while
// attempts remain (MaxAttempts); auth, quota, steps, budget, refused
// request, model, invalid-result and timeout failures are final,
// and each gets a sentence that names the limit or the problem and what to
// change (incompleteReason). The automatic retry budget
// counts attempts since retry_base: a manual retry (Retry, or an Enqueue
// with Requeue of a finished job) sets retry_base to the current
// attempt, so a person retrying gets the full budget again.
//
// Every move into a terminal state goes through execEnding (setStateIf for
// the tick and the job API, Cancel, startTokenReused), which tells the
// job's owner once the transaction is committed (Owner.JobEnded). A failure
// that goes back to queued is no terminal move and tells nothing.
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
// At launch, a job whose kit (featurekit.Lookup of its feature) is a
// featurekit.Decider (triage, enrichment) is given the decision model
// llm.ResolveDecision picks, when the LLMResolver also implements
// DecisionResolver; decision_model and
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
// # Flood caps
//
// Enqueue checks the caps for automatic jobs inside its transaction: per
// repository by the jobs waiting or running (max_auto_jobs_per_repo) and per
// author by the jobs of the last hour (max_auto_jobs_per_author_hour). A job
// over a cap is not queued and Enqueue answers a *forge.SkippedEvent, which
// shows as a warning on the repository. Phase is stored in jobs.phase and
// handed to the runner as jobapi.Spec.Phase.
//
// # Results
//
// POST result is accepted once and validated against the owner's schema
// (ValidateResult checks it the same way for an owner that reads it
// later). The outcome columns (published_mode, outcome_check and the
// columns of its tries) were written for the fixed features' jobs and are
// only read now.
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
// for the owner (Changes reads the stored set). The set is kept in
// job_changes, one row per job, replaced by a later upload. The queued step
// deletes it before launching another attempt (automatic or manual retry),
// so an attempt never starts with an earlier one's files. A move to a
// terminal state deletes it in the same transaction (execEnding), unless
// the owner is a ChangeKeeper: its jobs' files stay readable after the end
// until it calls ReleaseChanges. They are never logged; the job event only
// counts the files.
//
// published_mode records the mode a feature's result was published in,
// empty when nothing was written for real.
//
// # Checkouts and tool sets
//
// A job may belong to no repository (Enqueue.RepositoryID "", NULL in
// jobs.repository_id): an agent step of a workflow run without an item that
// checks nothing out. It takes the default LLM endpoint and model, the
// default runner image (no per-repository override) and no placement, and
// the per-repository concurrency cap counts all such jobs as one bucket.
// Prepared.Workspace jobapi.WorkspaceNone asks for a spec without a
// workspace: no clone token is minted, no repository is recorded, the tool
// set is read_only (the runner offers none of it without a checkout) and
// no change set is taken. Only a runner that announces
// jobapi.CapabilityWorkspaceNone on GET spec gets one; an older runner
// image fails the job with a sentence instead of cloning and offering
// tools. Prepared.Needs names further capabilities the job cannot run
// without (jobapi.CapabilityCustomPrompt for a step whose prompt was
// changed); a runner that lacks one fails the job the same way, with a
// sentence naming what it cannot run (runnerNeeds), never running the
// built-in prompt in its place.
//
// Prepared.Repository names the repository the runner checks out when it
// is not the job's own; clone credentials, the default branch, the
// reproduction settings, the admins' agent notes and the run tool all
// follow that repository. The job's row records it as
// checkout_repository_id when the runner fetches its spec, in a guarded
// update before the answer (and so the clone token) leaves the server; a
// change set can only come after it. Owners that commit a change set read
// that record (Job.CheckoutRepositoryID) to know where it may go. Every spec names
// the checked-out repository's default branch head as Repo.DefaultSHA, the
// commit the runner reads the repository's instruction files from;
// buildSpec asks the forge for it where Prepare did not, and leaves it
// empty only when the forge knows no default branch. The tool set a job
// gets is grantToolSet of the one Prepare asked for, judged by the
// checked-out repository and Prepared.Checkout, never by the subject:
// read_only_run only on the default branch head of a repository with
// reproduction enabled; edit as asked (what it changes reaches the forge
// only through the owner); edit_run only with reproduction enabled and on
// the default branch head or a head inside that repository, else edit;
// anything else read_only. A fork head (CheckoutForkHead) or an unknown
// ref never gets the run tool. read_only_run and edit_run carry the
// reproduction commands and the run limits (half the job timeout for all
// commands, at most ten minutes each). Limits.MaxChangedFiles comes from
// Prepared.MaxChangedFiles. The clone token is read-only whatever the tool
// set: the server commits.
//
// Errors stored on a job are plain sentences for the admin UI; they never
// contain tokens, keys or raw upstream bodies.
package jobs
