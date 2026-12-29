// Package api serves the admin REST API under /admin/v1 on the admin
// listener, which the addon UI reaches through its nginx. Every route needs
// an authenticated dashboard user (auth.Require); every mutation, and every
// route that makes the server call the forge with a connection's
// credentials, needs an admin (auth.RequireAdmin). The package knows no
// platform: connection fields, registration, the connection steps' wording
// and error hints come from the drivers registered in the forge.Factory.
//
//	GET    /me                              {username, admin}
//	GET    /platforms                       the registered adapters (bare array, by kind):
//	                                        {kind, name, identity, default_base_url,
//	                                        base_url_help, fields: [{key, label, help,
//	                                        required, max_len}], secret: {... , multiline},
//	                                        handle, registration}
//	GET    /connections                     list (bare array)
//	POST   /connections                     admin; {kind, name, base_url, config, secret,
//	                                        handle}; kind may be left out when one platform
//	                                        is registered, base_url "" is its default;
//	                                        config holds the platform's fields; handle is
//	                                        the optional account that stands in for the
//	                                        bot ("@" is dropped), only where the platform
//	                                        offers one
//	GET    /connections/registration-url    admin; ?kind=&org=&name=&base_url=&public= -> {url}:
//	                                        the pre-filled page for registering by hand
//	POST   /connections/registration        admin; {kind, org, name, public, base_url,
//	                                        redirect_url, connection_id, handle} -> {url,
//	                                        manifest}: the form the browser posts to the
//	                                        platform (field "manifest"); handle "" removes
//	                                        a replaced connection's, left out it stays
//	POST   /connections/registration/complete
//	                                        admin; {code, state} from the address the
//	                                        platform sent the browser back to -> the
//	                                        connection, 201 when created, 200 when one was
//	                                        replaced
//	GET    /connections/{id}
//	PATCH  /connections/{id}                admin; any of name, base_url, config (replaces
//	                                        the whole object), secret, handle ("" removes
//	                                        it; needs no secret)
//	DELETE /connections/{id}                admin; 409 while it has repositories
//	POST   /connections/{id}/sync           admin; rediscover the accounts and list
//	                                        the repositories the connection sees
//	POST   /connections/{id}/verify         admin; {checks: [{id, ok, message, hint}]}
//	GET    /repositories                    list (bare array); each carries workflows:
//	                                        [{id, name, enabled}], the workflows whose
//	                                        current version listens there, and cap_skips:
//	                                        {at, count, text} or null, the last poll in
//	                                        which a cap on automatic runs skipped triggers
//	POST   /repositories                    admin; adds a repository (a workflow listens to
//	                                        it only by naming it in a repository trigger)
//	GET    /repositories/{id}
//	PATCH  /repositories/{id}               admin; null clears poll_interval_seconds
//	                                        and llm_endpoint_id
//	DELETE /repositories/{id}               admin; saves a version of every workflow that
//	                                        names it without it and deletes it and its jobs,
//	                                        all in one transaction (409 naming the workflow
//	                                        when one cannot be saved so, e.g. enabled with a
//	                                        trigger left without repositories; then nothing
//	                                        changed)
//	POST   /repositories/{id}/verify        admin; {checks: [...]}
//	GET    /repositories/{id}/labels        admin; {labels: [{name, color, description}]}
//	                                        read from the forge now, sorted by name;
//	                                        color is six hex digits or empty
//	GET    /jobs                            list (bare array), newest first, at most 200;
//	                                        ?repository_id= and ?state= filter; a job is {id,
//	                                        repository_id, run_id?, kit, phase?, subject
//	                                        ({kind, number, title, url}, null for a job of a
//	                                        run without an item), state (queued, launching,
//	                                        running, done, failed, cancelled), error?,
//	                                        created_at, started_at?, finished_at?, dry_run,
//	                                        head_sha?, attempt, model?, decision_model?,
//	                                        llm_usage, error_kind?, limits?}
//	GET    /jobs/{id}                       one job plus outcome, result, transcript
//	                                        and events; a job carries decision_model when it
//	                                        was given one at launch, and a triage or
//	                                        enrichment result its decisions block; list and
//	                                        detail carry llm_usage.steps, error_kind (when
//	                                        the runner classified a failure) and limits
//	                                        (once launched)
//	POST   /jobs/{id}/cancel                admin; ends a job that has not ended
//	GET    /workflow-templates              bare array of {id, name, description, category,
//	                                        yaml, definition}: the built-in templates; the
//	                                        category (Code, Issues, Messages and alerts) is
//	                                        where a builder lists it
//	GET    /workflow-catalog                the catalog definitions are checked against:
//	                                        {triggers, events, steps, types, settings, groups};
//	                                        groups are the tabs of a builder's step picker
//	                                        ({id, title, categories}); triggers
//	                                        are the trigger nodes ({id, title, description,
//	                                        icon, category, events: [names], requires?}:
//	                                        repository first, requires connection, then
//	                                        webhook, schedule, manual); events and steps carry
//	                                        title, category and icon for a builder, and a step
//	                                        its presets ({id, title, description, icon, with}):
//	                                        ready-made inputs a builder offers
//	GET    /workflows                       bare array; ?repository_id= keeps those whose
//	                                        current version listens there
//	POST   /workflows                       admin; {definition} or {yaml}, enabled? -> 201
//	                                        {...workflow, warnings}
//	POST   /workflows/validate              admin (it reads the forge for visibility);
//	                                        {definition} or {yaml} -> 200 {problems: [{path,
//	                                        message}], warnings, definition, yaml}, problems or
//	                                        not; definition (canonical JSON) and yaml (the export
//	                                        encoding) are the input as written, settings
//	                                        references included, and absent when it did not decode
//	POST   /workflows/assist                admin; the workflow assistant (package assist), stores
//	                                        nothing: {messages: [{role (user|assistant), content}]
//	                                        (oldest first, the last the admin's; at most 20, 32 KiB
//	                                        in all, none empty: else 400), definition?} -> 200
//	                                        {message, definition?, yaml?, questions: [{topic,
//	                                        question, assumption?, options?, path?}] (at most 5),
//	                                        problems, warnings, attempts, model}; definition and
//	                                        yaml as validate encodes them, left out when the model
//	                                        only asked, problems empty when valid (an invalid draft
//	                                        after the last repair is still a 200); 409
//	                                        invalid_state without a chat model, 502 sentences when
//	                                        the model fails or never answers in the asked form. The
//	                                        model sees the names of accounts, repositories and
//	                                        integrations, never addresses, config or secrets
//	GET    /workflows/{id}                  {id, name, description, enabled, version,
//	                                        definition (as written, settings included),
//	                                        repositories (refs, the union over its
//	                                        repository triggers), repository_ids,
//	                                        triggers?, used_by: [{id, name}], created_at,
//	                                        updated_at}; used_by (not in lists) are the
//	                                        workflows that start or call it by name; triggers
//	                                        lists a workflow without an item's triggers:
//	                                        [{key, event, url?, has_secret, needs_secret,
//	                                        min_secret?, next_due_at?, last_error?,
//	                                        last_fired_at?}], url being a webhook's address
//	                                        (OAS_WEBHOOK_URL, else OAS_PUBLIC_URL, plus
//	                                        /hooks/<id>); never a secret
//	PUT    /workflows/{id}/triggers/{trigger}/secret  admin; {secret} (24 to 512 characters,
//	                                        no surrounding spaces) -> 204; {trigger} is the
//	                                        trigger's key; sealed, never
//	                                        returned; 422 secret, 404 for another trigger
//	PUT    /workflows/{id}                  admin; {definition} or {yaml}, base_version,
//	                                        enabled? -> a new version; 409 when base_version
//	                                        is not the current one
//	DELETE /workflows/{id}                  admin; cancels its live runs
//	POST   /workflows/{id}/enable           admin; also /disable; the workflow
//	GET    /workflows/{id}/versions         bare array of {version, definition, created_by,
//	                                        created_at}, newest first
//	GET    /workflows/{id}/versions/{n}     one version, also of a deleted workflow
//	GET    /workflows/{id}/export           application/yaml; ?version=n
//	POST   /workflows/{id}/runs             admin; {repository_id, kind (issue|pull), number,
//	                                        dry_run} -> 201 the run, as GET /runs/{id}; a
//	                                        workflow without an item takes {trigger?, inputs?,
//	                                        body?, dry_run} instead (trigger: a key, left out
//	                                        for the only trigger or the manual.started one;
//	                                        inputs: a form's values; body: a sample payload
//	                                        for a webhook) and refuses repository_id and
//	                                        number; 422 details {problems: [{field,
//	                                        message}]} with fields inputs.<name>, body, trigger
//	GET    /workflows/{id}/backfill         admin; ?repository_id=&kind= (issue, the
//	                                        default, or pull) -> {workflow_id,
//	                                        repository_id, kind, truncated, max_batch, items:
//	                                        [{number, title, url, author, labels, created_at,
//	                                        draft?, status (new|failed|active|done), run_id?}]}
//	POST   /workflows/{id}/backfill         admin; {repository_id, kind?, numbers, dry_run} ->
//	                                        {started: [runs], skipped: [{number, reason}]},
//	                                        201 when one started
//	GET    /workflows/{id}/outcomes         ?repository_id=&days=30 (1 to 365) -> {workflow_id,
//	                                        repository_id, days, delay_days, windows:
//	                                        [{step_id, uses, checked, pending, summary}]}; reads
//	                                        only the database
//	GET    /runs                            bare array, newest first, at most 200;
//	                                        ?repository_id=, workflow_id=, state=, limit=, and kind
//	                                        with number for one item
//	GET    /runs/{id}                       the run with its steps
//	POST   /runs/{id}/retry                 admin; a failed or cancelled run again
//	POST   /runs/{id}/cancel                admin; a run that has not ended
//	POST   /runs/{id}/answer                admin; {step, case, note?} answers a case
//	                                        on dashboard.answered of the run's open wait
//	                                        (note at most 1000 characters, event.note;
//	                                        event.by is the admin) -> the run, as GET
//	                                        /runs/{id}; 404 unknown run, 409
//	                                        invalid_state when the run no longer waits
//	                                        there (answered, timed out, cancelled), 422
//	                                        a field, or a case the dashboard does not answer
//	GET    /llm-endpoints                   list (bare array); never the key, only has_api_key
//	POST   /llm-endpoints                   admin; {name, base_url, api_key, default_model,
//	                                        kit_models, is_default, decision_model};
//	                                        default_model may be "" only with a decision_model
//	                                        (a decisions-only endpoint, never the default:
//	                                        422 is_default)
//	GET    /llm-endpoints/{id}
//	PATCH  /llm-endpoints/{id}              admin; api_key "" removes the key; decision_model
//	                                        moves the one decision model here ("" removes it)
//	DELETE /llm-endpoints/{id}              admin; 409 while a repository uses it
//	POST   /llm-endpoints/{id}/verify       admin; {checks: [...]} (reachable, model, chat, tools;
//	                                        only the first two for a decisions-only endpoint)
//	POST   /llm-endpoints/{id}/verify-decision admin; {checks (endpoint, model, decision), api,
//	                                        latency_ms?, sample?: {question, answers: [{label,
//	                                        probability}]}}; 422 without a decision_model
//	GET    /llm-endpoints/{id}/models       admin; {models: [...], capabilities?}
//	GET    /integrations                    list (bare array of {id, name, kind (http, slack,
//	                                        mattermost, discord), base_url, auth, username,
//	                                        header_name, has_secret, allow_private_network,
//	                                        created_at, updated_at}); never the secret
//	POST   /integrations                    admin; the same fields plus secret -> 201; 422 names
//	                                        the field (integrations.FieldError), 409 for a name
//	                                        taken in any case
//	GET    /integrations/{id}
//	PATCH  /integrations/{id}               admin; any field but kind; a secret is kept unless
//	                                        given, and needed again for another scheme, host or
//	                                        port or another auth; 409 naming the workflows when a
//	                                        rename would break them (Options.IntegrationUsers)
//	DELETE /integrations/{id}               admin; 409 naming the workflows that use it
//	POST   /integrations/{id}/test          admin; {path?} -> 200 {ok, status?, message}: http
//	                                        kinds get a GET to path (default the base URL), chat
//	                                        kinds a fixed test message; only a status and a
//	                                        sentence come back, never the service's answer
//	POST   /llm-endpoints/probe-models      admin; {base_url, api_key?, endpoint_id?} -> {models: [...],
//	                                        capabilities?: {model: ["chat"|"decisions"]}} (only the
//	                                        models the server reported capabilities for);
//	                                        without api_key the stored key of endpoint_id is used,
//	                                        only for the same scheme, host and port (else 422 api_key);
//	                                        failures are 502 sentences from llm.ExplainListError
//	GET    /settings                        string map of the keys below, defaults filled in
//	PATCH  /settings                        admin; any of max_concurrent_jobs,
//	                                        max_concurrent_jobs_per_repo, default_poll_interval,
//	                                        runner_image, runner_image_overrides, job_timeout,
//	                                        job_launch_timeout, job_token_budget ("" or
//	                                        null: automatic), job_max_steps (by runner kit),
//	                                        job_memory_mb,
//	                                        max_auto_runs_per_repo,
//	                                        max_auto_runs_per_author_hour,
//	                                        max_auto_runs_per_workflow; all-or-nothing,
//	                                        422 names the key
//	GET    /setup                           {complete, steps: [{id, title, description,
//	                                        status, message, hint, checks, action, platform?,
//	                                        optional, checked_at?}]}
//	POST   /setup/{step}/verify             admin; re-runs one step now, returns that step
//
// The setup checklist runs the steps oakestra, public_url, forge_connection,
// forge_access, llm_endpoint, decision_model, workflow and test_run in that
// order; a step is blocked until the required step before it is done. The
// steps that only read stored state (llm_endpoint, decision_model, workflow,
// test_run) still show done behind an unfinished step; forcing one stays
// blocked.
// forge_connection, forge_access and decision_model are optional: they never
// count against complete and never block later steps (only repository
// triggers need an account). workflow is done once a workflow is enabled; it
// reads only the engine's tables. The status is done, todo
// (something to do), failing (set up but a check fails; message and hint say
// what and where to fix) or blocked. Results are cached for 20 seconds and any
// admin write drops the cache; the verify route bypasses it. Each step's check runs at most
// once at a time, detached from the request, and is cached even when the
// request that started it was cancelled. Only an admin's GET runs checks
// that leave the addon; anyone else gets the cache or stored results: the
// connection's last checks (forge.Store.LastVerification, written by the
// connection verify route and the checklist), and otherwise a todo saying nobody checked the step since the start. The
// llm_endpoint step never calls the model on a GET: it shows the default
// endpoint's stored last Verify (llm.EndpointStore.LastVerification) with
// checked_at, and todo with a Check hint when there is none or the endpoint
// changed since; only the verify routes run the model. The decision_model
// step works the same way on the decision model's stored last check
// (llm.EndpointStore.LastDecisionVerification): todo when none is set, it
// was never checked or its settings changed, failing when the current check
// failed, done when it passed. The test_run step asks the Engine option
// whether a workflow's dry run finished done and stays todo without one.
//
// The job routes read and drive package jobs through the JobService option,
// the workflow and run routes package engine through the Engine option;
// without them they answer 503. Jobs are started by workflow runs, never by
// a route: retrying is the run's retry.
//
// Workflow definitions travel as the canonical JSON of workflow.Definition
// ({definition}) or as YAML text ({yaml}), exactly one of them, inside a
// JSON body; GET answers JSON and export YAML that decodes to the same
// definition. A definition Save refuses is a 422 whose message names the
// first problem and whose details are {problems: [{path, message}]}: what
// workflow.Validate finds, a step type the server lacks, a connection that
// does not exist or a repository it cannot see, an enabled workflow whose
// repository trigger names no repository, private input feeding a public
// repository, a second workflow taking assignments of the assistant on a
// repository, a name another workflow has. Validate answers the same list
// with 200 and saves nothing. A create or update that names a repository
// nobody added yet, which its connection can see, adds it with the defaults
// of POST /repositories, once every other check passed (taken back if the
// save fails after all and no workflow listens to it by then); validate accepts it and adds nothing. Definitions are readable by every user, as
// a repository's settings are: they hold admin text and repository
// references, never a secret. Saving, enabling, starting and
// backfilling are admin only; backfill planning too, since it reads the
// forge. A version is immutable; PUT saves a new one on base_version, and the 409 for a stale one names the current version.
//
// A run carries {id, workflow_id, workflow_name (of the pinned version),
// version, repository_id ("" without an item), item {kind, number, title,
// url} (null without an item), trigger_event? (the event that started a run
// without an item), started_by {kind (event, command, webhook, schedule,
// manual, workflow, backfill), name, trigger? (the trigger's key for a run
// without an item)} for every run (engine.StartedByOf), state, finally_state?, outcome?, reason?, end_step?, note?, problem?,
// problem_since?, decisions, automatic, author?, dry_run, parent_run_id?,
// created_at, updated_at, ended_at?}. A list adds
// waiting? {kind (dashboard: an admin answers on the run's page,
// event, delay), deadline?} for a live run in an open wait or a delay,
// nothing_done? (done with every step skipped, the finally steps included;
// never set for a dry run or a run with a reason) and, for admins,
// started_with? (the first values of a form). GET /runs/{id} adds event?
// {name, data, truncated} (admins only, since it can hold a webhook's body or
// a form's values; at most 64 KiB, truncated when texts were cut or data
// left out) and steps: [{id,
// path, iteration?, step_id?, kind (uses, wait, delay, repeat, end, branch,
// parallel; a branch's outcome is the arm it took), uses?, state, outcome?, outputs,
// event?, preview?, inputs?, error?, note?, attempt, job_id?, usage?, job?,
// deadline?, waits_for?, started_at, finished_at?}], where usage sums up an
// agent step's job ({model?, decision_model?, tokens_used, token_ceiling, turns_used,
// max_turns, duration_ms}; ceilings 0 before its first launch, duration_ms
// 0 until it started and finished; all jobs of a run read in one query), job is where that job stands while
// the step runs ({state, attempt, error?}; attempt 0 before the first launch,
// error why it has to be tried again) and an open wait carries its
// deadline and waits_for {cases, timeout, on_timeout, message?, answers?}
// from the pinned version with its settings filled in: answers are the cases POST /runs/{id}/answer
// takes, message the text the run's page shows above them, rendered when
// the wait opened (plain text that may carry a model's or a webhook's
// words). A delay that still pauses (state waiting) carries its deadline. A run that cannot be retried or cancelled in its state is a 409
// invalid_state with the engine's sentence.
//
// Outcomes are the engine's windows (one per writing step that has
// outcomes or pending checks), each summarized by its step type.
//
// An endpoint's JSON also carries serves_chat (false without a
// default_model), decision_model, decision_api (the route the last decision
// check found, read-only) and decision_verification ({checks, checked_at,
// current} or null). A repository cannot name a decisions-only endpoint
// (422 llm_endpoint_id), and an endpoint a repository names cannot become
// one (422 default_model).
//
// Timestamps are unix milliseconds. runner_image_overrides and job_max_steps (runner kit
// id such as review or agent to steps, 5 to 500, unknown ids rejected)
// travel as a JSON object string (every setting is
// a string on the wire); PATCH also accepts a plain object.
// max_auto_runs_per_repo and max_auto_runs_per_author_hour keep their
// names but cap automatic workflow runs (running ones per repository, and
// started per author and hour); max_concurrent_jobs and its per repository
// twin cap the jobs those runs start.
// job_token_budget is optional: GET shows "" while it is unset, which
// means the ceiling is derived from the steps, and PATCH with "" or null
// unsets it.
//
// The two connection steps talk about one platform, named in their
// platform member: the first connection's kind, else the only registered
// platform (left out when neither says). Title, description and hints come
// from that driver's forge.Guide, with neutral text where it has none.
// forge_connection offers {kind: registration, platform, label, method,
// route} when the platform has a forge.Registrar; forge_access offers
// {kind: install, platform, label, url} once the driver's forge.Installer
// knows the install page.
//
// A connection carries {id, kind, name, base_url, config, has_secret,
// handle, install_url, accounts, created_at, updated_at, last_error?}:
// config is always an object, accounts (from the forge.Installer, sorted)
// always an array, install_url "" while unknown. Validation checks name
// and base_url, then walks the platform's fields and secret (required,
// max_len, no unknown config keys), then runs the driver's Validate; every
// message starts with the field's key (a config key, or the secret's key
// such as private_key).
//
// The registration routes work for kinds whose driver is a
// forge.Registrar and answer 503 for the rest. The start route draws a
// state, remembers it (in memory, for two hours, at most 32 at a time)
// with the kind, the platform address and the connection to replace, and
// answers with the form; redirect_url comes from the UI, the only side
// that knows the dashboard's address, and has to be an http(s) URL on the
// request's Origin when the browser sent one, since whoever receives the
// redirect receives the code. With connection_id the connection's own
// kind and base_url count and its config and secret are replaced (the
// driver state starts over); without, a connection named after what was
// registered is created (with its config values appended when the name is
// taken). The complete route accepts only a state this server handed out,
// once: a code the platform refuses spends it (422), a platform that
// cannot be reached keeps it for another try (502). The answer's config,
// secret and driver state go to the connection store, so install_url is
// known at once; the secret is in no response and no log line.
//
// Secrets never leave: a connection shows has_secret, never the secret or
// its sealed form. A stored secret (a connection's secret, an endpoint's
// API key) is only reused for the scheme, host and port it was entered for:
// a PATCH that moves base_url elsewhere without the secret is a 422 naming
// the platform's secret key or api_key. Errors use the httpx envelope. Validation failures are
// 422 naming the field, duplicates 409. Answers from the forge are never
// passed through: sync and verify translate them into neutral sentences
// plus the platform's hint (forge.Guide.Hint: where on the platform to fix
// it), and the cause is only logged. A connection whose Forge cannot even
// be built (unusable secret, OAS_SECRET_KEY changed) gets a failing credentials check from
// verify instead of an error. The last sync or verify failure of a
// connection is kept in memory by forge.Factory and shown as last_error;
// polling and publishing record connection-level failures there too (see
// forge.Factory.Observe), and a repository's last_error is written by the
// poller as a sentence (forge.PlainError).
package api
