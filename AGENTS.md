# AGENTS.md

OakAssistant: an Oakestra root addon for AI-assisted repository maintenance (PR review, issue
triage, bug enrichment, fix issue). It polls the forge (no inbound webhooks), runs every job as its own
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
`GET /__fake/app` hands out the App id, key and model key for the connection and the LLM
endpoint (`cmd/oas-fakeforge/doc.go`).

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
internal/httpx        JSON helpers, error envelope, middleware, Serve
internal/oakestra     Oakestra client, SLA builder (BuildJobService), oakestratest fake
internal/forge        neutral types, Forge interface, the adapter contract (Driver, Platform, optional
                      Registrar/Installer/Guide), connections/repositories store, Factory, CODEOWNERS
internal/forge/github the GitHub adapter: GitHub App (JWT, narrowed installation tokens, ETags), manifest
                      registration, install links, setup wording and hints
internal/forge/forgetest  in-process Fake forge with a token-style Driver (kind "fake") and a GitHub API
                      fake (test clock or NewLiveGitHub)
internal/fakeforge    forgetest.GitHub + git http-backend over seeded bare repos + agenttest.Demo
                      model + the /__fake control API; only cmd/oas-fakeforge and its tests use it
internal/features     Feature interface and Registry (Builtin), modes and options in repo_features
internal/features/prreview  pr_review server side: triggers, /oak review, Prepare, Publish
internal/features/triage    issue_triage: opened/reopened, /oak triage, backfill, labels and assignee ranking
internal/features/enrich    bug_enrichment: bug label, /oak enrich, triage follow-up, reproduction
internal/features/fixissue  fix_issue: assignment or /oak fix, plan, approval, pull request, review feedback;
                      fix_runs state, Watcher for reactions and feedback, Publish commits through the forge
internal/featurekit   runner-safe half of each feature: prompt and result schema (Kit, Lookup; PhasedKit
                      for fix_issue's plan, implement and feedback prompts),
                      decision questions and how answers fill a result (Decider, decisions block)
internal/jobapi       job API wire types (Spec, ResultEnvelope, ChangeSet, decide request and answers), env names, runner client
internal/jobs         queue, state machine, Oakestra services, job API handlers (incl. changes), LLM and decide
                      proxy, Sink (incl. Watcher calls after each poll), tool set grants, outcome checks of published jobs (OutcomeChecker, OutcomeDelay)
internal/runner       runner logic: decision model first, checkout without persisting the token, agent loop,
                      change collection for editing jobs, Harden
internal/agent        agent loop, tools (read-only, run, edit), schema check, agenttest fake LLM
                      (agenttest.Demo: scripted answers that make every feature finish)
internal/e2e          in-process end-to-end tests only
internal/poller       per-repository reconciliation loop, cursors in poll_state, Sink
internal/auth         dashboard token introspection, OAS_ADMIN_AUTH=none dev mode
internal/llm          OpenAI-compatible client, llm_endpoints store (sealed keys, one default, one optional
                      decision model), Resolve, ResolveDecision, Decide (/systemone, /decisions), endpoint self-checks
internal/api          admin API under /admin/v1 (admin listener only); platforms, connections and the
                      registration routes are built from the registered drivers, never from one platform
                      (also the setup checklist, GET /admin/v1/setup, and the settings routes: max_concurrent_jobs,
                      max_concurrent_jobs_per_repo, default_poll_interval, runner_image, runner_image_overrides,
                      job_timeout, job_launch_timeout, job_max_steps, job_token_budget, job_memory_mb,
                      max_auto_jobs_per_repo, max_auto_jobs_per_author_hour; per feature options through PATCH /repositories/{id})
frontend/addon        dashboard addon UI (Module Federation, prefix oas), its Dockerfile and nginx template
oakestra-addon.json   marketplace manifest: services oas (host port 8098) and oas_ui, ui block
deploy/               register-addon.py (stdlib), env.example (every OAS_ variable), smoke.sh
compose.yaml          demo next to the dashboard dev stack (UI, mock addons manager registration)
compose.standalone.yaml  fake Oakestra (exec mode), fake forge and model, server; what deploy/smoke.sh targets
Dockerfile            targets server, runner, fakeoak, fakeoak-exec (runner image + fake, for compose),
                      fakeforge (Alpine with git for http-backend)
```

Keep `oakestra-addon.json`, `deploy/env.example` and the README's configuration tables in step
with `internal/config/config.go` and the settings in `internal/api/settings.go`. The Settings
pages (`frontend/addon/src/pages/settings/specs.ts`) repeat each setting's default and bounds in
`SPECS`, and their counters must stay within the backend's limits. Host port 8098 is chosen to avoid the sibling addons (8090, 8095, 8097).

Tables and their owners (see the `Owner:` lines in `internal/store/migrations/00001_init.sql`,
`00002_jobs_runtime.sql`, `00003_jobs_followups.sql` and later): `forge` (connections, repositories), `poller`
(repositories.poll_state and last_* columns), `features` (repo_features), `features/fixissue` (fix_runs),
`jobs` (jobs incl. jobs.phase, job_events, job_changes), `llm` (llm_endpoints). Publishing is each feature's `Publish`, called by `jobs`;
there is no separate publisher package. The frontend lives in `frontend/addon`.

Import direction: `cmd/oas-server -> api -> {jobs, poller, features, auth} -> {forge, llm,
oakestra, store, httpx, config}`; `jobs -> {features, featurekit, jobapi, agent}` plus the
lower layer; `features -> {featurekit, jobapi, forge, store}`; the packages under `features/`
are only imported by cmd, which registers them (`features.Builtin(prreview.New(), triage.New(),
enrich.New(), fixissue.New(db))`; fixissue gets the database for its own table), and by tests. The runner side is
`cmd/oas-runner -> runner -> {featurekit, jobapi, agent, llm}` and must never import `store`,
`forge`, `oakestra`, `jobs` or `features` (the runner image holds no server code and no
secrets beyond its job token); `featurekit` imports only `agent` and `jobapi`, `jobapi` only the
standard library. A feature is split accordingly: triggers, Prepare and Publish in
`features/<id>`, prompt and schema in `featurekit`. `forge/github` and `forge/forgetest` import
`forge`, never the other way (cmd hands drivers to `forge.NewFactory(store, client, logger,
drivers...)`). Only `cmd` and tests import an adapter package (`forge/github`, later others);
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
  associated data. A connection's secret stays in `connections.private_key` whatever the
  platform, since renaming the column would stop stored secrets from opening.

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

- The admin API is never served on the public listener, and the two listeners must differ.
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
- A step the tick decided on a stale read never overrides a newer state: the publish step claims
  the job in a guarded update (and checks again before queuing follow-ups), and a failure only
  applies while the outcome is the one the step read.
- Automatic jobs from public input are capped per repository (waiting or running) and per
  author and hour (`max_auto_jobs_per_repo`, `max_auto_jobs_per_author_hour`); a trigger over a
  cap is skipped with a warning on the repository. Comment commands of people with write access,
  manual runs, backfills, follow-ups and a fix_issue approval or feedback an approver caused are
  not capped; assigning the bot to an issue and fix_issue with `require_approval` off are. A backfill queues at most
  `jobs.MaxBackfill` jobs per request, only on subjects without a real job that is live or done,
  under the automatic trigger's key, so a subject is never backfilled and also run automatically.
- The LLM API key never leaves the server: the runner talks to the job's LLM proxy, which
  injects the key, forces the resolved model, enforces the token and request ceilings stored on
  the job and scrubs the key from answers. The same holds for the decide route (`jobapi.RouteDecide`): it forces the
  decision model stored on the job at launch, takes only validated choice, yes/no and score
  questions (at most 64) and returns only the parsed answers. Decision calls happen only in the
  runner and only through that proxy; a job without a decision model, or one whose decision
  model fails, runs the language model as if there were none.
- Only the runner writes a result's `decisions` block: the agent's finish tool never offers it
  (`featurekit.AgentSchema`) and the runner strips it from the agent's result.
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
  `grantToolSet` gives the run tool only on repositories with reproduction enabled: read-only
  jobs only on issues (default branch head), editing jobs on issues or on a pull request whose
  head is in the repository itself (the bot's own branch), never fork code.
- Editing jobs (fix_issue implement and feedback) get the agent's edit tools (`edit_file`,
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
- Results are validated against the feature's schema when posted and again before publishing;
  a job's stored `error` is plain language and never contains tokens, keys or raw upstream
  bodies.
- `jobs.dedupe_key` is unique: the same trigger never yields two jobs.
- Secrets are never returned by the API and never logged (`config.SecretKey` redacts itself).
  A stored secret is only reused for the scheme, host and port it was entered for; moving
  `base_url` elsewhere needs the secret again.
- `GET /admin/v1/setup` never makes the model generate (only the verify routes do), and for
  non-admins it never calls out at all: cached or stored results only. `OAS_ADMIN_AUTH=none`
  needs a loopback `OAS_ADMIN_LISTEN` or `OAS_ADMIN_AUTH_NONE_ANY_ADDRESS=true`.
- Text people see (`repositories.last_error`, a connection's `last_error`, job `error`) is a sentence
  (`forge.PlainError`, `forge.ConnectionProblem`), never a raw forge, transport or LLM error.
- Runner containers never get a forge write token, editing jobs included: the clone token is
  read-only whatever the tool set, and the server publishes. `contents: write` is minted only by
  `CommitFiles` (the Git Data API); an installation that has not accepted it keeps the other
  features and fails there with `ErrForbidden`.
- A change set is only data until Publish: the job API checks its shape, and fix_issue's Publish
  validates it again (not empty, `base_sha` equal to the run's, safe paths, regular files, no
  `protected_paths` prefix, at most `max_changed_files`) before anything is written. The bot
  never merges, never forces, never writes the default branch and never writes a branch its run
  did not create (`oakassistant/issue-<n>`, or the first free `-2` to `-9` when that name is
  taken; the name is claimed in `fix_runs` before the commit, and a branch that moved is a
  conflict, not an overwrite).
- A fix_issue job that ends failed or cancelled before it published tells the feature
  (`features.JobEndObserver`, called by `jobs` after the terminal update, best effort, never for
  dry runs or retries): the run stops and the plan comment says why in one sentence and how to
  retry. It only acts while the run is still in the state that job's phase put it in.
- fix_issue acts only on people with write access, narrowed by `approvers`. Approval is the
  `approve` command or a thumbs-up by an approver on the plan comment given after the current
  plan text was posted (a revision makes older reactions void), and only in apply mode; with
  `require_approval` off nobody approves. Feedback goes to at most `max_feedback_rounds` jobs,
  then the bot hands over once. `Watch` (features.Watcher) runs after each poll, never moves a
  cursor, and returns each trigger once.
- A pull request is reviewed only when someone asks (a review request, a comment command, a
  manual run) unless the repository's `auto_review` option is on. A review request works on
  drafts and may rerun a failed review of the same head, but stays under the caps for automatic
  jobs, because its event does not say who asked.
- A connection's config and driver state (`connections.config`, `connections.driver_state`) are
  only interpreted by its driver. The driver writes its state through `Settings.UpdateState`
  (read-modify-write in one transaction, no `updated_at` bump); a changed `base_url` or config
  resets it, and the verification fingerprint covers `base_url`, config and the sealed secret.
- A connection's handle (`connections.handle`) is only a login, offered only where the
  platform says a handle makes sense (`Platform.Handle`): a review request or a line-start
  `@handle` command naming it reaches the bot. The handle's request is removed after a real
  review, and when it asks for a head whose review job has ended; a pull request that does not
  ask the handle is never written to for this. The addon never acts as that account and stores
  no credential for it. Assigning it (or the App) to an open issue starts fix_issue, as an
  automatic job under the caps; `/oak stop` takes it off the assignees again.
- Forge tokens are minted per repository with the minimal permissions of the call; write
  tokens only for publishing and committing. The bot never approves a pull request and posts at most one
  review per head SHA.
- The poller moves a cursor only after the Sink accepted the events, and the first poll of a
  repository emits nothing. The Sink fails (so the event comes again) only for storage errors
  and transient forge trouble; the poller skips an event after `MaxRedeliveries` failures and an
  item a forge cannot read at all, with a warning, so nothing wedges a stream. Polls of one
  repository never overlap.
- Publishers never invent labels or users: labels come from the repository's label list,
  assignees from its assignable users, anything else is dropped and named in the preview.
  Model text in comments goes through `features.SafeText` (no notifying @mentions, not even in
  code, no upsert markers); logins and paths are code spans; a review suggestion is quoted
  verbatim only when none of its lines could close a code fence, and it is an applicable
  suggestion block only on an inline comment whose range the diff accepts and when it was not
  shortened. Review templates (`comment_template`, `summary_template`) are admin text but may
  not carry the marker opener, only place server-rendered values, keep `{{suggestion}}` and
  `{{findings}}` on lines of their own and cannot drop either. Suggest mode writes only the bot's one upserted comment (for fix_issue the plan, and on a
  forge that cannot commit that is all it ever writes), plus reactions on a command, an assignment or a
  review request (the last two only once the job is queued, `features.QueuedObserver`); apply mode may leave issue triage's comment out (its `comment` option) but never edits or deletes an
  earlier one; labels and assignees are only added, never removed (fix_issue's `/oak stop`
  removes only the bot's own account from an issue).
- A job's limits (steps, token and request ceilings, context size, output cap) are computed once at launch
  and stored in `jobs.limits`; a settings change never reaches a running job, an automatic retry keeps
  them and a manual retry recomputes them.
- Follow-up jobs (`Preview.FollowUps`) are queued only after a real publish, never by a job
  that is itself a follow-up (`parent_job_id`), and never for the same feature.
- Outcome checks (`features.OutcomeChecker`) only read the forge, run at most once per job that
  published for real (`published_mode`), `jobs.OutcomeDelay` after the publish and beside the
  tick (a few per minute, never blocking it); only `jobs` writes the outcome columns, and
  `GET /admin/v1/repositories/{id}/outcomes/{feature}` reads only the database, never the forge.
