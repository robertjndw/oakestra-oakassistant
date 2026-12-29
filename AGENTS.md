# AGENTS.md

OakAssistant: a general workflow engine on Oakestra, packaged as a root addon, that runs assistants;
maintaining code repositories (PR review, issue triage, bug enrichment, fix issue) is its first use case, not
its shape. A workflow is trigger nodes plus steps; everything about repositories sits in one grouped Repository
trigger, set up through an account under Integrations. It polls the forge (no inbound forge webhooks; workflows
may expose webhook triggers of their own), runs every job as its own
Oakestra one_shot service, and publishes results from the server. Go 1.26 module
`github.com/robertjndw/oakestra-oakassistant`, `CGO_ENABLED=0`, env prefix `OAS_`, Oakestra
application `oakassistant` in namespace `oas`.

## Commands

```sh
make check      # tidy-check, fmt-check, lint, test-race: must pass before you are done
make fmt        # gofmt + goimports
make test       # go test -shuffle=on ./...
make build      # every cmd/* into bin/
make vuln       # govulncheck
make up-standalone && make smoke && make down-standalone   # compose.standalone.yaml + deploy/smoke.sh (full run, ~3 min)
make up / make down   # compose.yaml next to the dashboard's dev stack (needs ../dashboard-v2)
docker build --target server .    # or --target fakeoak, --target runner, --target fakeoak-exec, --target fakeforge
docker run --rm -e OAS_JOB_TOKEN=selfcheck-secret oas-runner oas-runner -selfcheck   # privilege drop, run tool, limits (Linux only)
```

Frontend (`frontend/addon`, depends on `@oakestra/dashboard-sdk`, `@oakestra/ui` and
`@oakestra/eslint-config` from GitHub Packages): `pnpm install && pnpm typecheck && pnpm lint &&
pnpm test && pnpm build`. The build must report no `oakestra-addon:classes` issues. The registry
needs a token even for public packages and pnpm ignores credentials in the repo's `.npmrc`, so set
it once with `pnpm config set --global //npm.pkg.github.com/:_authToken "$(gh auth token)"`. Docker
builds take it as the build secret `NODE_AUTH_TOKEN`, which compose reads from the environment
variable of that name. To build against unreleased dashboard changes, run `pnpm pack:local` in
dashboard-v2 and then `pnpm deps:local` here (set `DASHBOARD_DIR` if the dashboard isn't next to
this repository); `pnpm deps:published` switches back. Never commit `overrides` or local paths in
`pnpm-workspace.yaml` or `pnpm-lock.yaml`.

Tools (golangci-lint, govulncheck) are pinned in `tools/go.mod` and run via
`go tool -modfile=tools/go.mod`; never add them to the root `go.mod`.

Golden SLA files live in `internal/oakestra/testdata`; regenerate them with
`go test ./internal/oakestra -run Golden -update` and review the diff.

Local loop: `bin/oas-fakeoak` serves a fake Oakestra on :10000 and logs the `OAS_OAKESTRA_API`
and `OAS_CLUSTER_ABSTRACTOR_OVERRIDES` values for the server. Its instances exit 0 after
`-job-duration`; with `-exec -exec-bin-dir bin` it runs each job's cmd (`oas-runner`) as a local
subprocess instead, so jobs run end to end without containers (read-only tools only, since the
privilege drop needs Linux and root); see `cmd/oas-fakeoak/doc.go`. `bin/oas-fakeforge` (port 10040)
is the fake GitHub (API under `/api/v3`, git over HTTP) plus a scripted model under `/v1`; its
`GET /__fake/app` hands out the App id, key and model key for the account and the model
server (`cmd/oas-fakeforge/doc.go`).

Smoke runs next to other stacks: set `COMPOSE_PROJECT_NAME`, `OAS_IMAGE_TAG` (image tags in both
compose files) and the four host ports (`OAS_PORT`, `OAS_ADMIN_PORT`, `OAS_FAKEOAK_PORT`,
`OAS_FAKEFORGE_PORT`), and tear down with `docker compose -f compose.standalone.yaml down --volumes
--rmi all`. The script reads the logs through `docker compose`, so it needs the same environment.

## Layout and ownership

```
cmd/oas-server        wiring only
cmd/oas-runner        job container entrypoint: env, privilege drop, runner.Run, -selfcheck
cmd/oas-fakeoak       fake Oakestra with simulated nodes and job exits (or -exec subprocesses)
cmd/oas-fakeforge     wiring for internal/fakeforge (fake GitHub, git over HTTP, fake model)
internal/config       env parsing and validation
internal/store        SQLite, migrations, settings (keys listed in settings.go), SecretBox
internal/httpx        JSON helpers, error envelope, middleware, Serve, SameOrigin (what a stored secret is bound to)
internal/oakestra     Oakestra client, SLA builder (BuildJobService), oakestratest fake
internal/forge        neutral types, Forge interface, the adapter contract (Driver, Platform, optional
                      Registrar/Installer/Guide), connections/repositories store, Factory, CODEOWNERS
internal/forge/github the GitHub adapter: GitHub App (JWT, narrowed installation tokens, ETags), manifest
                      registration, install links, setup wording and hints
internal/forge/forgetest  in-process Fake forge with a token-style Driver (kind "fake") and a GitHub API
                      fake (test clock or NewLiveGitHub)
internal/fakeforge    forgetest.GitHub + git http-backend over seeded bare repos + agenttest.Demo
                      model + the /__fake control API; only cmd/oas-fakeforge and its tests use it
internal/kit          runner-safe half of each agent step type: prompt and result schema (Kit, Lookup; PhasedKit
                      for the fix kit's plan, implement and feedback prompts), the built-in tasks an author may
                      replace (ReviewPrompt, TriagePrompt, ...; CustomTask, TaskNeeds in task.go),
                      decision questions and how answers fill a result (Decider, decisions block)
internal/jobapi       job API wire types (Spec, ResultEnvelope, ChangeSet, decide request and answers), env names, runner client
internal/jobs         container executor: queue, state machine, Oakestra services, job API handlers (incl. changes),
                      LLM and decide proxy, tool set grants; each job belongs to an Owner named on its row
                      (Prepare, ResultSchema, JobEnded; optional ChangeKeeper, Wording)
internal/workflow     workflow definitions: decode (YAML, JSON; a top-level `repositories` is an unknown key),
                      triggers (a Repository trigger with its repositories and events,
                      or one event without an item; Listeners, ListenedRepositories), the catalog's shape
                      (NewCatalog: trigger nodes, events, step categories from general to coding, the groups the
                      picker's tabs show, a step type's presets), its events and
                      object types and the inputs step types share (no step type itself), settings and their
                      expansion (Expand), Validate, Warnings (what may be saved but is rarely meant), templates and conditions, the one step-tree walker (Walk,
                      WalkList, Step.Children, StepAt; branch, parallel and delay steps, a wait's message and its
                      dashboard.answered cases), the built-in templates (review,
                      triage, enrichment, plan-fix, fix-with-approval and fix-now, each holding only steps and events that can
                      run in it and a Repository trigger naming no repository, plus issue-assistant, pull-summary, pull-labeler,
                      docs-after-merge, needs-info-reminder, alert-to-issue, alert-to-issue-approved, weekly-docs, question-to-chat,
                      scheduled-report, scheduled-check, webhook-to-chat, task-to-pull, note-to-issue, issue-digest and stale-pulls; a setting only where a value is shared or
                      must be filled in; each has a category in templates.go)
internal/steps        the contract step types implement for the engine (Block, AgentStep, ActionStep, Env, Claim,
                      Skip/Fail/Retry, optional OutcomeChecker, TriggerObserver, Phased, Wording, InputChecker),
                      their Registry and the catalog entries of workflow.start and workflow.call (the engine
                      implements them); Integrations
                      (the interface to outside services cmd hands in), SendOnce, CreatedMarker
internal/blocks       the list of every step block and every trigger, one line each: builds the workflow.Catalog
                      (with the triggers' events), the steps.Registry and the triggers.Registry, refusing duplicate
                      ids and implementations that do not fit their kind; Integrations, the adapter from
                      package integrations to steps.Integrations
internal/triggers     the contract of the triggers without an item (Block, Trigger, Scheduled, Addressed,
                      Secretive, Host: Start, Hook, Due; Registry); the engine implements Host (TriggerHost)
internal/triggers/webhook  webhook.received: POST /hooks/{id} on the public listener (rate limits and body cap
                      before the database, Bearer or X-Hub-Signature-256 in constant time, delivery-id dedupe)
internal/triggers/schedule schedule.due: cron (robfig/cron/v3 parser) in a time zone (embedded tzdata), spacing
                      check, Runner that fires due schedules
internal/triggers/manual   manual.started: a form (fields input) an admin fills on POST /workflows/{id}/runs
internal/steps/review  the step types review.run (agent) and review.post (action); review.post claims the head
                      before it posts
internal/steps/triage  the step types triage.run (agent: decides, writes nothing, hands on a draft) and triage.post (action:
                      the one triage comment, worded from the issue as it is when it posts), with start and outcome checks
internal/steps/enrich  the step type enrich.run (agent): bug analysis and reproduction
internal/steps/fix     the fix step types: fix.plan, fix.implement, fix.answer_feedback (agents), fix.post_plan,
                      fix.push_and_reply, fix.hand_over, fix.post_status (actions; its run_ended status works from
                      run.* alone) for the templates plan-fix, fix-with-approval and fix-now; a fix's state is kept in
                      run rows, claims and the plan comment
internal/steps/decide  decide.ask (action): one fixed question to the decision model through Env.Decider, about what its
                      context input fetches of the item and its about input; outputs yes or choice, probability, reason
                      (model text), model, source; writes nothing, so no claim
internal/steps/httpreq  http.request (action): one call to an HTTP integration, never resent when it may have gone out;
                      a written-out path, a body with GET or HEAD and the names in headers (no credential, none the
                      client sets) are checked at save
internal/steps/notify  notify.send (action): one message to a chat integration, never sent twice
internal/steps/agent  the generic step type agent.run: a task the workflow's author wrote, over a checkout of the
                      target's default branch head; context fetched and capped on the server, result schema
                      built from its output input, changes output for tools edit and edit_run
internal/steps/forgeact  forge.comment, forge.add_labels, forge.assign, forge.set_issue_type, forge.open_issue,
                      forge.open_pull, forge.unassign_assistant: generic, safe alone (repository labels and assignable users
                      only, add never remove, the bot's own marked comment only, each claims before it writes;
                      open_pull validates the change set again and commits only to a branch it claimed, only
                      in the repository the change set's job checked out; open_issue is found again by its run marker
                      after a crash); forge.list_items (open, or lately closed or merged, issues or pull requests,
                      filtered after the listing, as capped text), forge.get_item (the item as it is now) and
                      forge.changed_files (a pull request's changed paths against patterns, no model) only read
internal/issuekit     what the issue step types share: ReadIssue, label helpers, HasBotComment
internal/triageplan   triage's plan and draft, the comment rendered from a draft and the issue's current state, prompt
                      inputs, label history, outcome and options
internal/enrichplan   enrichment's analysis, comment and options
internal/fixplan      the fix steps' plan comment and status lines, pull request text, commit messages, tested
                      line, change set checks, branch names, approvers and pending feedback, answers
internal/reviewfmt    review.post's layout: placement of findings, templates, verdict, preview, taking the
                      handle's request off
internal/safetext     SafeText, NoMarkers, Code, CodeBlock, Fence, Clip, CapComment: the one copy of the text-safety
                      helpers
internal/engine       workflow runtime: workflows and versions (Save with server-side checks, lost-update guard),
                      trigger matching, durable runs, waits, delays, dashboard answers (Answer), repeats, decisions
                      (Decider), dry runs, workflow.start and workflow.call, the jobs.Owner "engine", Sink and
                      PollObserver for the poller, the watcher
internal/decider      the steps.Decider of a server (the engine's too, its ask conditions): the decision model, else the language
                      model at temperature 0 with a strict {answer, reason}; neither answering is an error
internal/assist       the workflow assistant: the model drafts a definition from an admin's words and asks where
                      something is unclear; the system prompt (catalog, format rules, three templates, fenced names),
                      a defensive parser of one JSON object, at most three calls per turn repairing what Validate
                      refuses, questions the server adds for names that do not exist; stores nothing
internal/runner       runner logic: decision model first, checkout without persisting the token, agent loop,
                      change collection for editing jobs, Harden
internal/agent        agent loop, tools (read-only, run, edit), schema check, agenttest fake LLM
                      (agenttest.Demo: scripted answers that make every agent step type finish)
internal/e2e          in-process end-to-end tests only
internal/poller       per-repository reconciliation loop, cursors in poll_state, Sink, the last triggers a cap skipped (CapSkips)
internal/auth         dashboard token introspection, OAS_ADMIN_AUTH=none dev mode
internal/integrations  outside services for workflow steps (HTTP APIs, chat webhooks): sealed secrets, the guarded client
internal/llm          OpenAI-compatible client, llm_endpoints store (sealed keys, one default, one optional
                      decision model), Resolve, ResolveDecision, Decide (/systemone, /decisions), endpoint self-checks
internal/api          admin API under /admin/v1 (admin listener only); platforms, connections (the UI's accounts)
                      and the registration routes are built from the registered drivers, never from one platform;
                      repositories; llm-endpoints (the UI's model servers: CRUD, verify, verify-decision, models,
                      probe-models); integrations (the UI's services: CRUD and test); jobs (list, get, cancel: a job
                      is the container of an agent step); me
                      (also the setup checklist, GET /admin/v1/setup, whose forge steps are optional and whose `workflow` step replaces the repository step, and the settings routes: max_concurrent_jobs,
                      max_concurrent_jobs_per_repo, default_poll_interval, runner_image, runner_image_overrides,
                      job_timeout, job_launch_timeout, job_max_steps, job_token_budget, job_memory_mb,
                      max_auto_runs_per_repo, max_auto_runs_per_author_hour, max_auto_runs_per_workflow); workflows
                      (CRUD in JSON or YAML, versions, export, validate, assist, enable/disable, runs on a
                      number or from a trigger with inputs, trigger secrets, backfill,
                      outcomes; a save adds the repositories its triggers name; no attach routes),
                      workflow-templates, workflow-catalog (trigger nodes, events, steps), runs (list, get, retry,
                      cancel, answer; a step row carries its model `usage` and, while it runs, where its `job` stands, an open wait
                      its message and the cases the dashboard answers)
frontend/addon        dashboard addon UI (Module Federation, prefix oas), its Dockerfile and nginx template. Sidebar:
                      Workflows, Runs, Integrations, Models (route `models`, the model servers; `llm-endpoints` redirects), Setup,
                      Settings. Workflows: a designer (`src/designer`)
                      whose Repository node holds repositories and events; `src/designer/data.ts` is the one model
                      of what a step can read and gives out, typed like `workflow.Validate`, so change both
                      together (`dataAtUntil` is the scope of a repeat's stop condition, `withSampleFields` adds the keys a
                      recent run held below open data); every problem of a node shows in its inspector: a control that shows
                      one names its field (`shownFields`, `shownInputs`), `NodeProblems` lists the rest; `test/catalog.json` is `blocks.MustCatalog()` as JSON, regenerate it with
                      `go test ./internal/blocks -run FrontendCatalog -update` when the catalog changes; the buttons that change the canvas float in it (`toolbar.tsx`), and a line pulled out of a
                      node's handle adds or moves a step into the slot after it (`slotAfter`: the stored form stays
                      nested lists, never a free graph); live problems float in it too (`problem-panel.tsx`), and only a click on Save or
                      Validate opens their list and moves the focus there (`attention`); every edit on the canvas says where the
                      focus goes next (`apply` in `designer.tsx`), and shortcuts act on the focused node before the selected one;
                      `lookMemory` (`viewport.ts`) keeps selection and view above the editor, since a save remounts it; one editor frame (`src/components/workflow-editor.tsx`: Designer, YAML, Assistant; Validate and Save
                      in its top row) serves saved and new workflows alike (a workflow's page and the new-workflow page hold an
                      `UnsavedChangesGuard` from `@oakestra/ui` while the draft is dirty); `src/assistant` is the chat that takes the
                      inspector's place over `POST /workflows/assist`, its proposal shown on the same canvas with what
                      it touched outlined and reaching the draft only through "Use this"; a workflow's page has no
                      overview: the switch is in its header and a trigger's live facts (`src/designer/live.ts`, webhook
                      address and secret) are on its node and in its inspector; new ones open on an unsaved draft at
                      `workflows/new?template=<id>`. Runs is the only execution list (a job is the detail of a run's
                      step, `runs/:runId/jobs/:jobId`); a run's page answers a wait's dashboard cases with buttons. Integrations has Accounts (`integrations/accounts/:id`) and
                      Services, and a repository's settings at `integrations/repositories/:id`; the old paths
                      (connections, repositories, jobs) redirect
oakestra-addon.json   marketplace manifest: services oas (host port 8098) and oas_ui, ui block
deploy/               register-addon.py (stdlib), env.example (every OAS_ variable), smoke.sh
compose.yaml          demo next to the dashboard dev stack (UI, mock addons manager registration)
compose.standalone.yaml  fake Oakestra (exec mode), fake forge and model, server; what deploy/smoke.sh targets
Dockerfile            targets server, runner, fakeoak, fakeoak-exec (runner image + fake, for compose),
                      fakeforge (Alpine with git for http-backend)
```

README.md is the landing page and `docs/` the user documentation; details go into `docs/`, not the README.
Keep `docs/step-types.md` in step with the catalog. `deploy/smoke.sh` reads the example behind the
`smoke:docs-follow-up` marker in `docs/writing-workflows.md`.

Keep `oakestra-addon.json`, `deploy/env.example` and the tables in `docs/configuration.md` in step
with `internal/config/config.go` and the settings in `internal/api/settings.go`. The Settings
pages (`frontend/addon/src/pages/settings/specs.ts`) repeat each setting's default and bounds in
`SPECS`, and their counters must stay within the backend's limits. Host port 8098 is chosen to avoid the sibling addons (8090, 8095, 8097).

Tables and their owners (see the `Owner:` lines in `internal/store/migrations`; schema changes are new
migrations): `forge` (connections, repositories), `poller`
(repositories.poll_state, cap_skips and last_* columns), `jobs` (jobs incl. jobs.phase, jobs.owner,
jobs.checkout_repository_id, job_events, job_changes), `llm` (llm_endpoints), `integrations` (integrations; the admin routes under
`/admin/v1/integrations` list, read, create, update, delete and test them, see `internal/api/doc.go`),
`engine` (workflows, workflow_versions, workflow_repositories incl. its `triggers` column, runs, run_steps, run_jobs,
run_events, run_targets, workflow_triggers). runs.repository_id and jobs.repository_id are nullable (runs without
an item, jobs that check nothing out). The frontend lives in `frontend/addon`.

Import direction: `cmd/oas-server -> api -> {jobs, engine, poller, auth, assist, kit, integrations, workflow} -> {forge, llm,
oakestra, store, httpx, config}`; `jobs -> {kit, jobapi, agent}` plus the lower layer (it runs containers for any owner);
`engine -> {workflow, steps, triggers, jobs, jobapi, forge, store}` and never `llm` (the
decider is handed in); `triggers -> workflow` only, `triggers/<name> -> {triggers, workflow}` only (never `engine`,
`store`, `forge` or `jobs`: they ask the engine through `triggers.Host`), imported by `blocks`, `cmd` and tests; `decider -> {steps, llm, agent}`, imported only by `cmd` and tests; `assist -> {llm, workflow, agent}` only (never `engine`,
`store`, `forge`, `jobs`, `steps` or `blocks`: the API hands it the catalog, the engine's Validate and the names),
imported by `api` and tests; `steps -> {workflow, jobs, jobapi,
forge}`, never `engine` (step types see the contract, not engine internals); the step types themselves live in
`steps/<name>` and import `steps -> {workflow, kit, jobs, jobapi, forge, reviewfmt, safetext, issuekit,
triageplan, enrichplan, fixplan}` but never `engine`, `integrations` or `forge/github`; each exports its
`steps.Block` (catalog entry and implementation together), and `blocks -> {steps, steps/<name>, triggers, triggers/<name>, workflow, integrations}` lists
them, imported only by `cmd` and tests (everything else gets the catalog from the engine or its registry); `reviewfmt -> {kit, forge, safetext}`, `issuekit -> {kit, forge, jobapi}`, `triageplan` and `enrichplan -> {issuekit, kit, forge,
safetext}`, `fixplan -> {kit, forge, safetext, jobapi}` (never `steps` or `engine`) and `safetext -> forge`, so a
security-relevant function has one copy; `workflow` imports no internal package. The runner side is
`cmd/oas-runner -> runner -> {kit, jobapi, agent, llm}` and must never import `store`,
`forge`, `oakestra`, `jobs`, `engine` or `steps` directly (the runner holds no secrets beyond its
job token and never opens a database). It does link `store` and goose transitively: `agent` and
`runner` import `llm`, which imports `store` for its endpoint store; splitting `llm`'s client
from its store would restore the stronger statement that the runner image holds no server
code. `kit` imports only `agent` and `jobapi`, `jobapi` only the standard library. An agent step type is split accordingly: Prepare and what follows the result in
`steps/<name>`, prompt and schema in `kit`. `forge/github` and `forge/forgetest` import
`forge`, never the other way (cmd hands drivers to `forge.NewFactory(store, client, logger,
drivers...)`, where `store` is a `*forge.Store`). Only `cmd` and tests import an adapter package (`forge/github`, later others);
everything else learns about platforms through `forge.Factory` (`Platforms`, `Platform`,
`Registrar`, `Guide`, `InstallURL`, `Accounts`). Adding a platform is one adapter package plus one
argument in `cmd/oas-server` (see "Adding a platform" in `internal/forge/doc.go`). `fakeforge` imports only
the test doubles (`forgetest`, `agenttest`) and `httpx`, and only `cmd/oas-fakeforge` imports it.
Rules that follow from
it:

- Only `internal/oakestra` builds requests to Oakestra; only `internal/forge/*` builds requests
  to a forge, and everything above it uses the neutral types and `Capabilities`, never `Kind`.
- No GitHub App concept (App id, slug, installations, PEM keys, manifest) outside
  `internal/forge/github`, `internal/forge/forgetest`, `internal/fakeforge`, `cmd/*` and tests: a
  connection is `{kind, base_url, config, secret, handle}` plus the driver's opaque state.
- `config` imports no internal package; `store` does not import `config` (cmd passes the key).
- A table is written only by its owner package; the `settings` table goes through `store`.
- Secret columns are only written through `store.SecretBox`, with table, column and row id as
  associated data. A connection's secret is in `connections.secret` whatever the platform;
  renaming the column would stop stored secrets from opening.

## Conventions

- Every package has a `doc.go`; update it when behaviour changes.
- Errors for HTTP go through the `httpx` helpers and the error envelope.
- Timestamps are unix milliseconds (`store.Millis`, `store.FromMillis`); ids come from
  `store.NewID` with the prefixes in `internal/store/ids.go`.
- New schema changes are new goose migrations; never edit an applied one.
- Tests use the standard library only, table style where it fits, and run against in-process
  fakes (`oakestratest`, `forgetest`), never a real Oakestra or forge.
- No em dashes or en dashes anywhere (code, docs, commits); use plain hyphens or rephrase.
- Comments explain why, not what, and never announce that something was changed.
- Conventional Commits: `type: subject`, lowercase, no trailing period (`feat`, `fix`, `refactor`,
  `docs`, `chore`, `test`, `build`, `ci`, `perf`).
- Never stage or commit unless asked.
- `CLAUDE.md` is a symlink to this file; edit `AGENTS.md`.

## Oakestra API traps

Recorded in `internal/oakestra/doc.go`; read it before touching the client. In short:

- No service accounts. The addon logs in as a normal user; access tokens last 10 minutes and a
  refresh returns no new refresh token. Services are only visible to their creator, and listing
  them goes through `GET /api/user/{name}` then `GET /api/applications/{id}`.
- `DEAD` and `FAILED` instances are redeployed forever, every 15 seconds. `one_shot` plus exit
  code 0 gives `COMPLETED`. Every finished or crashed job service has to be deleted.
- `POST /api/application/` returns all applications and 409 means it exists.
  `POST /api/service/` answers 200 even when the service failed (`failed_services`), and
  `POST .../instance` always answers ok. `DELETE` of an unknown service answers 500.
- `cmd` replaces the image's entrypoint and command; `args` is ignored. `code` goes to
  containerd unnormalized, so images must carry their registry (`QualifyImage`).
- `vcpus` and `memory` only filter scheduling. Only the `direct` constraint is implemented, and
  it matches cluster and node names, not ids. The scheduler ignores architecture for containers.
- Nodes come from each cluster's resource abstractor, not the system manager.

## Invariants

- The admin API is never served on the public listener, and the two listeners must differ. The public listener
  serves only the probes, the job API and `POST /hooks/{id}` (webhook triggers).
- A job service's name is derived from the job id (`oakestra.HashedName`) and stored before the
  service is created, so a crash in between is adopted, not duplicated.
- A job service is deleted once its job reaches a terminal state, whatever Oakestra reports,
  and as soon as its result is accepted; `ScanOrphans` deletes `oasjob*` services no job owns.
- A job service's environment holds only `OAS_PUBLIC_URL`, `OAS_JOB_ID` and `OAS_JOB_TOKEN`.
  That start token is good for one `GET spec`, which swaps it in one guarded update for a session
  token (in the spec answer, kept only in the runner's memory) that every other job API route
  requires; a second use of the start token stops the job for good. Only SHA-256 hashes are
  stored, tokens are accepted only while the job is launching or running, and they are cleared
  when the result is accepted or the job ends.
- A step the tick decided on a stale read never overrides a newer state: every move of a job is a
  guarded update, and a failure only applies while the outcome is the one the step read.
- Automatic runs from public input are capped per repository (running ones) and per
  author and hour (`max_auto_runs_per_repo`, `max_auto_runs_per_author_hour`); a trigger over a
  cap is skipped with a warning on the repository, and the last poll with skips stays in `repositories.cap_skips`,
  since the next good poll clears `last_error` and the events do not come again. The engine counts automatic runs (see the
  engine flood caps below); `jobs.Enqueue` checks no cap.
- The LLM API key never leaves the server: the runner talks to the job's LLM proxy, which
  injects the key, forces the resolved model, enforces the token and request ceilings stored on
  the job and scrubs the key from answers. The same holds for the decide route (`jobapi.RouteDecide`): it forces the
  decision model stored on the job at launch, takes only validated choice, yes/no and score
  questions (at most 64) and returns only the parsed answers. A job's decision calls happen only in the
  runner and only through that proxy; a job without a decision model, or one whose decision
  model fails, runs the language model as if there were none. The only other decision calls are the
  workflows' ask conditions and the `decide.ask` step, made in the server by `decider` (the step through
  `steps.Env.Decider`, never the runner): the
  question is the author's text (for `decide.ask` a literal input and the only instruction), the item (title, author,
  labels, changed paths, body; for `decide.ask` what its `context` names, and its `about`, at most 16 KiB of it) is
  fenced and capped at 32 KiB in all, the decision model answers first and the language model at temperature 0 when it cannot, the
  answer and the model that gave it are stored before anything acts on it, and neither answering fails
  the run visibly. `decide.ask` writes nothing, so it keeps no claim (asking again after a crash costs a model call),
  decides in dry runs too, takes a choice answer only from the author's list, and its `reason` output is model text,
  not `Rendered`. Keys stay in the `llm` configs; errors carry a status or a redacted message.
- Only the runner writes a result's `decisions` block: the agent's finish tool never offers it
  (`kit.AgentSchema`) and the runner strips it from the agent's result.
- The runner never writes the clone token to disk or `.git/config` (git gets it through
  `GIT_CONFIG_*` env per fetch) and drops it after the checkout. It drops root to uid 10001,
  keeping CAP_SETUID, CAP_SETGID and CAP_KILL plus one capability to read the sandbox for the
  disk guard (CAP_DAC_READ_SEARCH, or CAP_DAC_OVERRIDE where the container lacks it; permitted
  only, raised on one thread per walk), and sets PR_SET_DUMPABLE 0. None of these reaches a
  child it execs.
- `run` commands execute as a sandbox uid of their own per job (`SandboxUIDFor`: RLIMIT_NPROC
  counts per uid across a node) in a copy of the checkout, and every one starts through the
  launcher (`oas-runner sandbox-exec`), which applies Landlock (writes only beneath the sandbox
  directory) and a seccomp deny list before the shell runs; `/tmp` and `/var/tmp` are symlinks
  into the sandbox. The model's commands never get a network: a network namespace with
  loopback only, or Internet sockets denied where user namespaces are blocked. Only the
  repository's setup command, which the runner runs once before the agent, has the
  container's network.
- Around each command: hard rlimits set before its text, a disk guard (4 GiB, 500k files and
  a free-space floor; over a limit a command can only delete), a polling memory watchdog (best
  effort, job containers have no cgroup limit), and a stop-then-kill of every process of the
  sandbox uid afterwards. Measuring and killing happen in the runner process: while a command
  can be alive, nothing of the sandbox uid runs outside the launcher.
- If the separation or the network confinement cannot be set up (non-Linux, not root, a
  world-writable directory that cannot be closed, neither isolation works), the `run` tool is
  not offered. `-selfcheck` proves all of the above; `internal/runner/doc.go` has the details.
  `grantToolSet` judges the checked-out repository and ref (`Prepared.Repository`,
  `Prepared.Checkout`), never the subject: the run tool only with reproduction enabled on the
  checked-out repository, read-only jobs only on its default branch head (for example issue
  jobs), editing jobs on that head or on a head inside that repository (the bot's own branch),
  never fork code or an unknown ref.
- Editing jobs (the fix kit's implement and feedback phases) get the agent's edit tools (`edit_file`,
  `write_file`, `delete_file`): paths resolve inside the checkout, with no symbolic link on the
  way and no `.git` at any depth, files are at most 512 KiB. With the run tool they work through
  a helper started like a command (`oas-runner sandbox-tool`), so the runner never opens the
  sandbox tree for a tool. Nothing commits in the runner: after the finish it collects the files
  that differ from its clone's HEAD (plain files only, size, count and walk caps; a link,
  device or nested repository ends the job) and posts them once as a `jobapi.ChangeSet` before
  the result. Over a cap nothing is uploaded and the job ends incomplete.
- Repository instruction files (`AGENTS.md`, `CLAUDE.md`, `CONTRIBUTING.md`, for reviews
  `REVIEW.md`) are the only repository content a prompt shows unfenced, as text to follow. They
  are read from the tree of `Spec.Repo.DefaultSHA` (the default branch's head, named by the
  server) through git objects, never from the working tree, a ref name or a pull request's head
  or base, and they rank below the admins' notes and instructions.
- Results are validated against the owner's schema when posted, and a step type decodes and checks
  them again before it acts on them; a job's stored `error` is plain language and never contains tokens, keys or raw upstream
  bodies.
- The built-in agent step types (review.run, triage.run, enrich.run, fix.*) take a `prompt` whose default is the kit's own
  task. An author's text replaces only that task: the fenced data, the rules the server relies on and the result
  section are added whatever it says, and templated values are fenced in the user message, never in the system
  prompt. The default leaves the spec as an older runner knows it; a changed one needs
  `jobapi.CapabilityCustomPrompt`, without which the job fails with a sentence. With a changed prompt the decision
  model is not asked.
- A connection's name may hold spaces and colons (`workflow.ConnectionNameProblem` is the rule, used by the API
  too): a repository reference splits at its last colon.
- `jobs.dedupe_key` is unique: the same trigger never yields two jobs.
- Secrets are never returned by the API and never logged (`config.SecretKey` redacts itself).
  A stored secret is only reused for the scheme, host and port it was entered for; moving
  `base_url` elsewhere needs the secret again.
- `GET /admin/v1/runs/{id}` returns the run's stored `event` (a webhook's body, a form's inputs) to admins only, at most
  64 KiB, and a run list shows a form's first values (`started_with`) to admins only. A list's `waiting` and
  `nothing_done` are derived from the step rows (`internal/api/run_rows.go`). An open wait is read from the pinned
  version's expansion, as the engine runs it; the workflow, version and export routes return it as written.
- A setup step that only reads stored state (`local`) shows as done behind a step that is not; a forced check there stays
  blocked, since it may call the model.
- `GET /admin/v1/setup` never makes the model generate (only the verify routes do), and for
  non-admins it never calls out at all: cached or stored results only. `OAS_ADMIN_AUTH=none`
  needs a loopback `OAS_ADMIN_LISTEN` or `OAS_ADMIN_AUTH_NONE_ANY_ADDRESS=true`.
- Text people see (`repositories.last_error`, a connection's `last_error`, job `error`) is a sentence
  (`forge.PlainError`, `forge.ConnectionProblem`), never a raw forge, transport or LLM error.
- Runner containers never get a forge write token, editing jobs included: the clone token is
  read-only whatever the tool set, and the server publishes. `contents: write` is minted only by
  `CommitFiles` (the Git Data API); an installation that has not accepted it keeps the other
  step types and fails there with `ErrForbidden`.
- A change set is deleted before every new attempt and, for jobs whose owner keeps none, in the same
  transaction as every move to a terminal state; an owner that is a `jobs.ChangeKeeper` reads it
  after the end (`Changes`) until it calls `ReleaseChanges`.
- Every job row names its owner (`jobs.owner`); a job whose owner is not registered fails with a
  sentence. A job goes
  from running to done once the result is accepted. An owner learns a job's end from the row
  (`Get`); `Owner.JobEnded` is a courtesy after the commit.
- A change set is only data until a step commits it: the job API checks its shape, and
  `forge.open_pull` and `fix.push_and_reply` validate it again (not empty, `base_sha` equal to the
  run's, safe paths, regular files, no `protected_paths` prefix, at most `max_changed_files`)
  before anything is written. The bot never merges, never forces, never writes the default branch
  and never writes a branch its run did not create (`oakassistant/issue-<n>`, or the first free
  `-2` to `-9` when that name is taken; the name is claimed in the step's claim before the commit,
  and a branch that moved is a conflict, not an overwrite).
- A fix job that ends failed or cancelled ends its run; the templates' finally status step
  (`fix.post_status`, `run_ended`) puts why on the plan comment in one sentence, with how to retry.
- The fix templates act only on people with write access, narrowed by `from` (the templates' `approvers`
  setting). Approval is the `approve` command or a thumbs-up by an approver on the plan comment given after
  the current plan text was posted (a revision makes older reactions void), and only in `fix-with-approval`, which
  waits for it; `fix-now` has no approval and builds right away, `plan-fix` ends after the plan and has no
  writing step. Which one a workflow is follows from its steps; no setting turns the build on. Feedback goes to
  at most `max_rounds` (an input of `fix.hand_over`) published rounds, then the bot hands over once. The
  engine's watcher runs after each poll, never moves a cursor, and takes each watched event once.
- A pull request is reviewed only when someone asks (a review request, a comment command, a
  manual run) unless its review workflow has the automatic pull events (`pull.opened`, `pull.reopened`,
  `pull.ready_for_review`, `pull.head_changed`), which the review template does not have: an author adds them. A review request works on
  drafts and may rerun a failed review of the same head, but stays under the caps for automatic
  runs, because its event does not say who asked.
- A connection's config and driver state (`connections.config`, `connections.driver_state`) are
  only interpreted by its driver. The driver writes its state through `Settings.UpdateState`
  (read-modify-write in one transaction, no `updated_at` bump); a changed `base_url` or config
  resets it, and the verification fingerprint covers `base_url`, config and the sealed secret.
- A connection's handle (`connections.handle`) is only a login, offered only where the
  platform says a handle makes sense (`Platform.Handle`): a review request or a line-start
  `@handle` command naming it reaches the bot. The handle's request is removed after a real
  review, and when it asks for a head whose review job has ended; a pull request that does not
  ask the handle is never written to for this. The addon never acts as that account and stores
  no credential for it. Assigning it (or the App) to an open issue starts the fix workflow that
  listens to `issue.assigned_to_assistant`, as an automatic run under the caps; `/oak stop` takes
  it off the assignees again.
- Forge tokens are minted per repository with the minimal permissions of the call; write
  tokens only for publishing and committing. The bot never approves a pull request and posts at most one
  review per head SHA.
- `review.post` saves a claim naming the head before it posts, which fails once the run was cancelled or
  replaced by a new head, so a stopped run never posts; a retried step that finds the claim and the review on
  the forge reports it as its own. The review is laid out by `reviewfmt`.
- The poller moves a cursor only after the Sink accepted the events, and the first poll of a
  repository emits nothing. The Sink fails (so the event comes again) only for storage errors
  and transient forge trouble; the poller skips an event after `MaxRedeliveries` failures and an
  item a forge cannot read at all, with a warning, so nothing wedges a stream. Polls of one
  repository never overlap.
- Writing steps never invent labels or users: labels come from the repository's label list,
  assignees from its assignable users, anything else is dropped and named in the preview.
  Model text in comments goes through `safetext.SafeText` (no notifying @mentions, not even in
  code, no upsert markers); logins and paths are code spans; a review suggestion is quoted
  verbatim only when none of its lines could close a code fence, and it is an applicable
  suggestion block only on an inline comment whose range the diff accepts and when it was not
  shortened. Review templates (`comment_template`, `summary_template`) are admin text but may
  not carry the marker opener, only place server-rendered values, keep `{{suggestion}}` and
  `{{findings}}` on lines of their own and cannot drop either. As shipped (the `request_changes`
  setting off) review, triage, enrichment and plan-fix write only the bot's one upserted comment
  (for a fix the plan), plus reactions on a command, an assignment or a review request (the last two
  only once the run started, `steps.TriggerObserver`); they hold no step that does more. A workflow that leaves triage's comment out has no `triage.post`;
  none edits or deletes an earlier comment; labels and assignees are only added, never removed
  (`/oak stop` on a fix removes only the bot's own account from an issue). `fix-with-approval` and `fix-now`
  also commit to the bot's own branch and open a pull request.
- A job's limits (steps, token and request ceilings, context size, output cap) are computed once at launch
  and stored in `jobs.limits`; a settings change never reaches a running job, an automatic retry keeps
  them and a retry of the run recomputes them.
- A manual run is checked against the workflow's condition like any other, with `event.name` `manual`: a
  condition that lets a person's command pass where an automatic trigger may not (drafts, the bug label)
  names it too. The review template's draft condition lists `pull.review_requested`, `comment.created` and
  `manual` beside `item.draft is false`, so there is one copy of it whatever events an author adds.
- Workflow settings are constants: `workflow.Expand` replaces every `{{ settings.x }}` once, before
  anything else reads the definition, and never reads a value as a template (a value with `{{` is
  refused unless the input is verbatim). Validate and the engine's checks (step types, repositories,
  visibility, the assignment listener) judge the expansion, so a setting cannot carry what a literal
  input would refuse; problems point at the setting. Storage, export and the API keep the definition
  as written. A setting holds what two or more places share or what
  the author must fill in, and never switches a step: a condition may compare a field with one (`is`, `in`, `contains`), but a
  condition on `settings.x` itself, and an `if` on a trigger, an event or a matcher (which could only look
  at settings), are problems (`workflow.SettingConditionProblem`) that say to delete the step or the event.
  So the expansion holds every step, trigger and matcher the written definition does, and no step shows
  skipped because of a setting.
- Where a workflow listens is its repository triggers (`repository: {repositories, events}`), nothing else:
  there is no top-level `repositories` and no attach or detach (`POST /repositories` takes no `workflows`). A
  trigger starts runs only on its own repositories: Save resolves each reference to an id and stores per repository
  the indexes of the repository triggers naming it (`workflow_repositories.triggers`), and an event on a repository
  is matched only against those triggers' matchers, never by reference text at run time (connections can be
  renamed); `workflow.start` (`workflow.started`), a manual run and a backfill need such a row too. A top-level
  `repositories` is a decode problem (an unknown key). Outside a repository trigger a trigger
  names only events without an item. Save adds a repository its triggers or steps name that is not added yet but
  its connection can see (`SaveRequest.Repositories`, only after every other check passed, taken back when the
  save fails after all unless a workflow listens to it by then; `Validate` accepts and stores nothing); one the
  connection cannot see is a problem, and past a truncated discovery the repository's own checks decide.
  No repositories is valid in a draft or template, but an enabled workflow (Save, `SetEnabled`) with a
  repository trigger without any is refused at `triggers[i].repository.repositories` (judged again inside the
  transaction), and a repository delete that would leave one so is a 409 that changes nothing: the delete and
  every workflow's new version are one transaction (`engine.DetachRepository`).
- Workflow versions are immutable and a run pins the version it started with. Disabling a workflow
  only stops new runs; deleting it cancels its live runs (finally runs). Save refuses what
  `workflow.Validate` refuses plus step types the server lacks, repositories or connections that do
  not exist or cannot be seen, a private repository feeding a public one without `allow_private_to_public` (judged per
  run: what a run on each listened repository reads, itself plus the repositories its steps name,
  against what it writes; unknown visibility fails closed) and a second enabled workflow listening to
  `issue.assigned_to_assistant` on a repository. A real run checks visibility again before its condition,
  with today's visibility, and fails with a sentence before any model call when its flow would let private
  content out (a private checkout feeding a public comment or pull request included). Retry refuses a
  deleted workflow's run and one beside another live run of the workflow on the same item.
- Every engine change is one guarded transaction (main steps only while the run is running, finally
  only while `finally_state` is pending, a wait's event only while it waits), so a stale tick never
  overrides a newer cancel. Every transaction that inserts a run reads again whether its workflow still exists and
  is switched on (`stillOpen`; a dry run may use one that is off, never a deleted one). `runs.dedupe_key` and `run_steps (run_id, path, iteration)` are unique, an
  event a run took is in `run_events` (taken in the transaction that acts on it), an agent step's job
  key is `engine|<row>|<attempt>`, and an action that writes saves its `steps.Claim` before the write:
  a crash between any two statements resumes without a second run, job or write. `JobEnded` only wakes
  a run; the run reads the job row itself. Kept early commands are read in the transaction that opens
  the wait, and a superseded run's dedupe key is renamed only in the transaction that inserts its
  successor.
- A step acts on its target repository (its repository input, else the run's); `steps.Env` carries
  both repositories and forges, read-only in dry runs. What it watches, its `run_targets` and every
  incoming event carry the repository id, and a watched item is polled through its own repository's
  connection, so the same number in another repository is never the run's item.
- A run's `item` is what it was when the run started and is never refreshed; `forge.get_item` reads it again, and
  `workflow.Warnings` names a check on a changing field of it after a wait or delay.
- A step's inputs are resolved on every look at it (`resolveInputs`): a missing value skips the step, a wrong one (another
  shape, outside an input's fixed list or bounds) fails it with a sentence that names the input but not the value.
  Only trouble with the forge or storage is retried.
- What identifies a step's write (the `workflow.call` scope, `steps.CreatedMarker`, forge.comment's own marker,
  http.request's Idempotency-Key) uses `steps.Info.IterationPath`, never `Iteration`, which repeats in every outer round
  of nested repeats.
- Every step reads `run.id`, and `run.url` when `OAS_DASHBOARD_URL` is set (`Config.RunURL`, handed to the engine as
  `Options.RunURL`; missing otherwise); the other `run.*` values exist only in finally.
- `by: item_author` (`comment.created` only, never with a command or `of`) matches only a comment of whoever opened the
  item. It is the only matcher on a person that needs no write access.
- An output with `Requires` exists only when the literal input it names, or that input's default, has the value;
  `workflow.Validate` and the designer's `data.ts` both drop it otherwise.
- Every engine job key is in `run_jobs` before its job can exist; cancelling jobs and releasing change
  sets go by that ledger (job found by id or by key), never by a row's current `job_id`. A few
  workers advance runs, never one run twice at once, and no pass waits for a slow one; every call out of
  the server has a deadline (past it is a retry, for a decision a visible failure; a shutdown stores
  nothing), and outcome checks run beside them. Trouble
  that will not pass by itself shows as the run's `problem` and fails its step after a day; transient
  trouble only backs it off.
- Engine flood caps count automatic runs (running ones per repository, waiting excluded but a run in a delay
  included, and per
  author and hour) in the transaction that inserts the run, before any model call; comment commands
  of people with write access (narrowed by `from`, which never widens) and admin runs are manual and
  never capped. An ask condition is decided once per run, its answer stored before it is acted on;
  skipped runs are pruned after 30 days.
- Change sets of engine jobs are kept until the step that consumes them finished or the run ended,
  then released by the sweep, also after a crash. So Retry also runs a finished agent step again when a step that
  runs again or has not run yet needs its released change set (`resetProducers`, by the definition's references);
  one whose change set was used stays done. Dry runs write nothing to the forge, reactions
  included: their steps get a read-only forge, and a wait ends the dry run with a note (a delay is passed
  at once with a note). `if_running`, retries and events do not count a dry run as a live run.
- Runs without an item (no repository trigger, all triggers webhook, schedule or manual; `workflow.IsItemLess`) store `repository_id`
  NULL (`Run.RepositoryID` ""), `item_kind` '' and `item_number` 0; their jobs belong to the repository the step
  checks out, or to none (NULL). No step reads `Env.Repository`, `Env.Forge` or `Env.Item` there
  (`steps.Run.ItemLess`): a step acts only on what its repository input names, or on the item an earlier step
  produced through its on input. Validate refuses mixing repository triggers with the others, `cancel_on`, once_per item
  or head, `item.*`, waits without `of`, item steps without an on input, and repository steps without a repository
  input (an agent with `workspace: none` excepted). `if_running` defaults to allow there. Such runs are started by
  their triggers, an admin, or another run's `workflow.call` through a form trigger (`manual.started`).
- A trigger start (`triggers.Host.Start`) is one transaction: the dedupe key
  `wf|<workflow>|-|trigger:<key>|<scope>` (unique), if_running, the cap `max_auto_runs_per_workflow` (automatic
  starts only, running runs, before any model call) and a schedule's due-time move, guarded by its old value, so
  a repeated delivery, two ticks or a crash between any two statements never give two runs. A schedule's due time
  is recomputed on save and enable (from now), cleared while disabled; after downtime the missed times give one run.
  A clock change neither drops nor repeats a time of a schedule with fixed hours. An automatic start skipped by
  the cap or `if_running`, and a schedule whose condition did not hold, leave a sentence in the trigger's
  `last_error` until the next start; a webhook call the condition turns away leaves none.
- `workflow.call` starts a workflow through its form, from a run with or without an item, in that same transaction
  with the calling run as parent and the scope `call:<hash of run, step path, iteration path>` (no attempt: a crash, a
  replay or a person's retry finds the run it started). Its values go through the trigger's own check (`Manual`,
  `workflow.FillForm`); Save judges them first (`workflow.Calls`, `workflow.CheckCall`: unknown or missing fields,
  written-out values that do not fit, references of the wrong type, data from outside never into a choice) and
  refuses a target that does not exist or has no form; a target changed since fails the step with a sentence, a
  switched off or deleted one skips it. The started run is automatic exactly when the calling run is (capped by
  `max_auto_runs_per_workflow`; over it the step backs off), its event has no `by`, and a run with a parent never
  starts another (`workflow.start` and `workflow.call` are skipped there), so workflows never chain or loop. Both
  go by name: a save that renames a workflow or takes away its form warns with the workflows that name it
  (`Engine.WorkflowUsers`, also in the delete dialog) and does not rewrite them. The
  caller's reads are judged against what the target writes (`allow_private_to_public` of the caller; Save and again
  at run time with today's visibility; unknown fails closed), a target that sends to a service is a warning.
  `event.inputs` is typed per field and every reference to it is templated, so whoever filled the form, agents get
  it fenced and comments defuse it. Dry runs start nothing.
- A webhook accepts nothing until an admin set its secret (at least 24 characters), sealed through
  `store.SecretBox` with associated data `workflow_triggers.secret:<id>`, never returned or logged. Rate limits
  (per address, plus one shared by every address that has not accepted a call yet, so made-up addresses cannot shut out webhooks in use; bounded memory) and the 256 KiB body cap apply before any database work; the
  credential (Bearer or `X-Hub-Signature-256`) is compared in constant time; unknown, disabled, deleted and
  secret-less addresses answer the same 404; no credential or raw header is stored. The public id is random and
  says nothing about the workflow.
- `data` (a webhook's body) is assignable only to text, number, boolean and data inputs (http.request's body, decide.ask's about, workflow.call's inputs, whose values the target's form then types: never a choice) and prompt values, never to a
  login, label, branch, repository, issue, pull, command or an input with an enum or format, not even inside
  templated text; a runtime shape that does not fit fails the step with a sentence (`workflow.MismatchError`; for a list or an
  object inside text it names the path). It may be compared in any condition, where another shape is no match, and a
  path it does not have is a missing value. It is
  fenced for agents, goes through `SafeText` in comments and is fenced and capped for ask conditions.
- An agent step with `workspace: none` gets a spec without a workspace (`jobapi.WorkspaceNone`): no clone token,
  no checkout, no tool but finish, no change set; only a runner that announces `jobapi.CapabilityWorkspaceNone`
  gets it, and an older image fails the job with a sentence.
- A branch stores its arm (case name, `else` or "") on its row in the transaction that inserts it, with skipped
  rows for the untaken arms' top steps; a replay or a retry never takes another arm (a retry decides again only
  when the branch row itself failed). Steps inside a container that did not run in an iteration read as skipped,
  whatever they did in an earlier one. Parallel lanes advance side by side in the run's one worker (never two
  workers on a run), the run parks until the earliest lane is due, and a lane failing for good ends the run and
  cancels the other lanes' jobs. Lanes hold no wait, end or parallel at any depth, never read each other, and
  never share a literal comment marker (`workflow.Input.Exclusive`).
- Steps reach outside services only through `steps.Env.Integrations` (cmd hands `blocks.Integrations` to the
  engine; step packages never import `integrations`), by name: no address or credential is in a definition,
  preview, row or log. `steps.SendOnce` saves "pending" in the claim before a call and the answer after: what
  never left is retried (a request or address the client refuses, `IntegrationError.Permanent`, fails at once), a 429 or 503 with Retry-After is retried only because the service answered, GET and
  HEAD are retried (also on a 500, 502, 503 or 504, unless on_error_status is continue), and any other call that may have gone out without an answer fails with a sentence and is
  never resent (a person's retry is a new attempt). http.request sends an Idempotency-Key from run, path,
  iteration path and attempt. A link in a Slack message always shows its address. Save refuses unknown integrations and wrong kinds, and warns when a run that reads a
  private or unknown-visibility repository sends to an integration unless `allow_private_to_public`. Dry runs
  call no integration (`steps.ReadOnlyIntegrations`).
- `forge.open_issue` puts a marker naming the run on the issue (`steps.CreatedMarker`) and saves it in its
  claim before it writes, so a retry finds the issue instead of opening another; an automatic trigger never
  starts the workflow of the run that opened an issue (by the assistant, with that marker) again. With its `key`
  input the issue carries a second marker, a hash of workflow, target repository and key, and an open issue by the
  assistant's own account with it is returned (`existing`) instead of opening another. The key may hold `data`, since it
  can only find an issue this workflow opened there. The look-up is best effort (two runs at once can open two). Commands
  are read only from comments, never from an issue's text.
- Workflow text comes in two kinds: output the catalog marks `Rendered` (the enrichment comment, the title and body `fix.implement` renders; the triage comment is not an output, `triage.post` posts it itself)
  and everything else. `steps.Env.Provenance` says which each input of a step is, by provenance (the input is
  one exact reference to a rendered output, or text the workflow's author wrote), never by looking at the
  content. `forge.comment` runs anything else through `SafeText`; every comment goes through `CapComment`
  and no input can place an upsert marker. `forge.add_labels` and `forge.assign` take only what the repository
  lists, never remove, never assign the assistant's own account or handle, and `forge.assign` only when the
  issue has no assignee unless its input says otherwise.
- A step type that is a `steps.StartChecker` can refuse an automatic trigger before a run exists (triage: the
  issue carries the assistant's triage comment, checked before any model call). Commands skip the check.
  `if_running: replace` in the triage and enrichment templates lets a command replace the live automatic run
  of the item; an automatic trigger and a follow-up never replace or double a run a person started.
  One enrichment follows a bug label and a triage that found a bug, in either order (one dedupe key).
- A step never states what other steps do. `triage.run` decides and writes nothing; it hands on a vetted draft
  (`triage_draft`), and `triage.post` words the comment from that draft and the issue as it is when it
  posts: a label is listed as set only when the issue has it (otherwise under suggested labels), "Assigned"
  and the issue type only when the issue has them, the needs-info sentence only when its label is on. So
  the comment is true whichever of `forge.add_labels`, `forge.assign` and `forge.set_issue_type` the
  workflow has before it, and whatever the forge refused or a person changed (`forge.set_issue_type` has no
  `refused` output). The same holds for `fix.post_status`: its `run_ended` status works from `run.outcome`,
  `run.reason` and `run.uses` (the type of the step the run ended at), never from step ids, so a changed
  workflow still gets a true status line. A step's `Result.Note` is stored on its `run_steps` row (`note`,
  500 bytes, cleared on retry).
- Every step type that writes to the forge decides about `workflow.StepType.Changes`: true when it does more
  than comment or review (labels, assignees, an issue type, an issue, a commit, a pull request), which a
  builder shows so an author sees which steps change the repository; `TestChangesFlag` fails for a writing
  step type that is neither marked nor listed there as one that only writes a comment or a review.
- Engine outcome checks: the producer of a write is armed by the first write that used it (not by its own
  finish), checked once `engine.OutcomeDelay` later, at most five tries with backoff, a rate limit
  uses no try, a gone item stores `{"gone":true}`, nothing older than 60 days. They only read the forge;
  `engine.OutcomeWindows` reads only the database. `engine.Backfill` starts the
  workflow on open issues without a live or finished real run, at most 100, as manual runs under the
  automatic trigger's key, so an issue is handled by a trigger or a backfill, never both. It also takes
  pull requests (`Pulls`, `kind: pull` in the API). With `once_per: head` only runs on the current head count as
  handled. Their `event.name` is `manual`, so the review template's condition accepts a picked draft.
- An agent step's job is pinned to the commit its runner is given (`Prepared.Refs.HeadSHA`, stored in the
  row's claim at Prepare, before the spec leaves the server); a change set based on another commit fails
  the step (`steps.AgentResult.Checkout`). The fix step types commit only on that base, through
  `CommitFiles`, which only fast-forwards: `forge.open_pull` claims the first free `<prefix>issue-<n>`,
  `-2` to `-9` before its first commit and never writes a branch it did not claim (both save the commit's id,
  `NewCommit.Created`, before the branch moves: after a crash a branch is the run's own only while its head is that commit) or
  the default branch, and commits a change set only to the repository its job checked out
  (`jobs.checkout_repository_id`, recorded when the runner fetched its spec, before the clone token left
  the server; never the runner's word or an input; unknown counts as wrong), which may be another
  repository than the run's and on another connection; a branch there is named after the issue input only
  when the issue belongs to that repository, else `<prefix>run-<id>`, claimed the same way; `fix.push_and_reply` turns a moved branch into outcome `moved` (the
  round is done again on the new head) and answers each feedback item at most once per run, naming an
  answer in its claim before writing it.
- A wait on `pull.closed` of a watched pull request is also met by the pull request's state, read on every
  poll while it waits (merged or closed while the run was busy, or gone), and a wait on `comment.thumbs_up`
  whose comment is gone ends the run (`engine.OutcomeCommentDeleted`) without a status. A comment command
  that names a command of a listening workflow but finds nothing to act on gets the confused reaction.
- The fix templates keep the fix kit's words: statuses only replace the plan comment's last line, a line of
  a live run (approved, opened) never replaces one that ended it (`fixplan.Final`), and once the plan was
  posted a deleted comment is never posted again. Only published rounds count toward
  `max_rounds` of `fix.hand_over`; the hand-over happens once, after which the run only waits for the pull request
  to end.
- The agent.run step type's prompt input is the only instruction its job gets: every templated value and every
  context item (item, item.diff, item.comments, the repository's labels with `repository_labels`, earlier outputs placed by templates) reaches the runner apart
  from the author's text (`kit.PromptPart`) and is fenced there, judged by where it came from, never
  by its content. The checkout is always the default branch head of the step's target (the run's repository
  when the input is left out), so a pull request's head is never checked out; the tool set is
  `grantToolSet`'s for that repository. Its result schema is built from the output input (catalog types,
  bounded, at most 20 fields, never `decisions`), checked when posted, before Finalize and in Finalize; its
  output output is never rendered. An empty change set is no changes output and a note, so the steps that
  need it skip.
- `forge.list_items` writes nothing and declares `Reads`, so its repository counts as read in the private-to-public
  and integration checks. Its `text` output is text built on the server (titles and excerpts through `safetext.Line`,
  logins and labels as code spans, at most 100 items and 24 KiB) and is not `Rendered`: issue text from the public reaches
  a model only fenced, as any templated value, and `forge.comment` defuses it again. Closed and merged items are filtered
  by `ClosedAt` and `MergedAt`, not by the last update. `forge.get_item` and `forge.changed_files` write nothing and
  declare `Reads` too; the latter's `text` output is not `Rendered` either.
- A `delay` step (`delay: 2h`, 1m to 365d, settings allowed, an id required, never in `finally` or a lane) writes
  its row (kind `delay`, state `waiting`) with its deadline and parks the run until then; the run stays `running`,
  so it keeps its flood-cap slot (a delay first must not let capped triggers pile up runs that wake together), and
  no event is offered to it. Its end (outcome `elapsed`) is one transaction guarded by the row waiting and the run
  running, so a cancel, a `cancel_on` case or a workflow delete in between wins; the deadline is the row's, so a
  restart resumes it. A retry starts a cancelled delay over; a dry run passes it with a note.
- `dashboard.answered` (`workflow.EventDashboardAnswered`, a `Dashboard` event) exists only in wait cases, without
  `of` or `from`, in runs with or without an item (exempt from the item-less `of` rule); each case holding it is a
  button on the run's page. `POST /admin/v1/runs/{id}/answer` (admin only, admin listener only) takes `{step, case,
  note?}`; `engine.Answer` consumes it like any wait event in one transaction guarded by that wait's row still
  waiting, its deadline not passed and the run waiting, under trigger id `dashboard:<row>` in `run_events`, so a
  cancel, a timeout (also one the tick has not written yet) or an earlier answer wins (409); a case that is not a
  dashboard case of that wait is a 422 that changes nothing. The event holds `by` (the admin's name from `auth`)
  and `note` (at most 1000 characters, no control characters but line breaks and tabs), which is typed text: fenced
  for agents, defused in comments, never a login, label, branch or repository. The wait's `message` is rendered once
  when it opens, stored in the row's inputs and shown by the dashboard as plain text, never as HTML or markdown.
- The workflow assistant (`POST /admin/v1/workflows/assist`, package `assist`) is admin only and stores nothing.
  The model sees the names of accounts, repositories and integrations, never an address, a config or a secret;
  the admin's messages are its instruction and the current draft and the names are fenced data. Its output is
  only a draft: the server runs it through `workflow.Validate` and the engine's checks (`Engine.Validate`) before
  it answers, and an admin who saves it goes through Save like hand-written text. Every call has a deadline (one
  per call, one per turn, at most three calls); the key stays in the `llm` config and its failures are sentences
  built from the error's kind, never an upstream body.
