// Package api serves the admin REST API under /admin/v1 on the admin
// listener, which the addon UI reaches through its nginx. Every route needs
// an authenticated dashboard user (auth.Require); every mutation, and every
// route that makes the server call the forge with a connection's
// credentials, needs an admin (auth.RequireAdmin). The package knows no
// platform: connection fields, registration, the connection steps' wording
// and error hints come from the drivers registered in the forge.Factory.
//
//	GET    /me                              {username, admin}
//	GET    /features                        the feature list with modes, default_options
//	                                        and default_max_steps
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
//	GET    /repositories                    list (bare array)
//	POST   /repositories                    admin
//	GET    /repositories/{id}
//	PATCH  /repositories/{id}               admin; null clears poll_interval_seconds
//	                                        and llm_endpoint_id; features.<id> takes
//	                                        {mode}, {options} or both (options null
//	                                        resets to {}), validated by the feature
//	DELETE /repositories/{id}               admin; also deletes its feature modes and jobs
//	POST   /repositories/{id}/verify        admin; {checks: [...]}
//	GET    /repositories/{id}/labels        admin; {labels: [{name, color, description}]}
//	                                        read from the forge now, sorted by name;
//	                                        color is six hex digits or empty
//	GET    /repositories/{id}/outcomes/{feature}?days=30
//	                                        what became of the feature's published
//	                                        results (days 1 to 365, by publish time):
//	                                        {feature, days, delay_days, pending, summary};
//	                                        summary is the feature's SummarizeOutcomes
//	                                        answer, null when none; 400 for a feature
//	                                        without outcomes; reads only the database
//	GET    /jobs                            list (bare array), newest first, at most 200;
//	                                        ?repository_id= and ?state= filter
//	GET    /jobs/{id}                       one job plus outcome, result, preview, transcript
//	                                        and events; a job carries decision_model when it
//	                                        was given one at launch, and a triage or
//	                                        enrichment result its decisions block; list and
//	                                        detail carry llm_usage.steps, error_kind (when
//	                                        the runner classified a failure) and limits
//	                                        (once launched)
//	POST   /jobs                            admin; {repository_id, feature, number, dry_run}:
//	                                        201 with a new job, 200 with the job that exists
//	                                        for the same trigger; 422 for a feature that cannot
//	                                        run jobs, 409 while the feature is off (a dry run
//	                                        runs anyway), 404 for an unknown issue or pull
//	                                        request, forge failures as plain sentences
//	POST   /jobs/{id}/retry                 admin; requeues a failed or cancelled job
//	POST   /jobs/{id}/cancel                admin; ends a job that has not ended
//	GET    /llm-endpoints                   list (bare array); never the key, only has_api_key
//	POST   /llm-endpoints                   admin; {name, base_url, api_key, default_model,
//	                                        feature_models, is_default, decision_model};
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
//	                                        null: automatic), job_max_steps, job_memory_mb,
//	                                        max_auto_jobs_per_repo,
//	                                        max_auto_jobs_per_author_hour; all-or-nothing,
//	                                        422 names the key
//	GET    /setup                           {complete, steps: [{id, title, description,
//	                                        status, message, hint, checks, action, platform?,
//	                                        optional, checked_at?}]}
//	POST   /setup/{step}/verify             admin; re-runs one step now, returns that step
//
// The setup checklist runs the steps oakestra, public_url, forge_connection,
// forge_access, llm_endpoint, decision_model, repository and test_run in
// that order; a step is blocked until the required step before it is done.
// decision_model is optional: it never counts against complete and never
// blocks later steps. The status is done, todo
// (something to do), failing (set up but a check fails; message and hint say
// what and where to fix) or blocked. Results are cached for 20 seconds and any
// admin write drops the cache; the verify route bypasses it, and for the
// repository step also polls the repository. Each step's check runs at most
// once at a time, detached from the request, and is cached even when the
// request that started it was cancelled. Only an admin's GET runs checks
// that leave the addon; anyone else gets the cache or stored results: the
// connection's last checks (forge.Store.LastVerification, written by the
// connection verify route and the checklist), the repository's last poll,
// and otherwise a todo saying nobody checked the step since the start. The
// llm_endpoint step never calls the model on a GET: it shows the default
// endpoint's stored last Verify (llm.EndpointStore.LastVerification) with
// checked_at, and todo with a Check hint when there is none or the endpoint
// changed since; only the verify routes run the model. The decision_model
// step works the same way on the decision model's stored last check
// (llm.EndpointStore.LastDecisionVerification): todo when none is set, it
// was never checked or its settings changed, failing when the current check
// failed, done when it passed. The test_run step asks the job
// system (*jobs.Manager) through the TestRunSource option and stays todo without one.
//
// The job routes read and drive package jobs through the JobService option;
// without it they answer 503. A dry run started through POST /jobs that
// ends done is what completes the test_run step.
//
// GET /repositories/{id}/backfill/{feature} lists the feature's backfill
// candidates (open issues for issue_triage) with the status of their jobs,
// the repository's mode and max_batch; POST to the same path with
// {numbers, dry_run} queues jobs on up to max_batch of them and answers
// {queued, skipped}, each skip with a sentence. Both are admin only, as the
// plan reads the forge. A feature without a backfill is a 422 on feature.
//
// An endpoint's JSON also carries serves_chat (false without a
// default_model), decision_model, decision_api (the route the last decision
// check found, read-only) and decision_verification ({checks, checked_at,
// current} or null). A repository cannot name a decisions-only endpoint
// (422 llm_endpoint_id), and an endpoint a repository names cannot become
// one (422 default_model).
//
// The JSON shapes follow frontend/addon/src/api/types.ts. Timestamps are
// unix milliseconds. A repository's features map always lists every known
// feature as {mode, options}, with suggest and {} for those without a
// stored row; GET /features carries each feature's default_options, so
// the UI can show what {} means. A rejected options object is a 422 naming
// features.<id>.options, and nothing of the request is applied.
// runner_image_overrides and job_max_steps (feature id to steps, 5 to 500,
// unknown ids rejected) travel as a JSON object string (every setting is
// a string on the wire); PATCH also accepts a plain object.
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
