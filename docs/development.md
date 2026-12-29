# Development

The code layout, conventions and invariants are in [AGENTS.md](../AGENTS.md). To add a forge, a step
type or a trigger, see [Extending](extending.md).

Requires Go (see `go.mod`), Docker with Compose for the demo stacks, and for the UI Node 24 with
pnpm; the UI builds against the published `@oakestra/*` dashboard packages. The demo stack
(`make up`) also needs a checkout of [dashboard-v2](https://github.com/oakestra/dashboard-v2)
next to this repository.

```sh
make help             # list targets
make check            # tidy-check, fmt-check, lint, test-race: what CI runs
make test             # go test -shuffle=on ./...
make build            # bin/oas-server, bin/oas-runner, bin/oas-fakeoak, bin/oas-fakeforge
make vuln             # govulncheck
make up-standalone    # fake Oakestra, fake GitHub and model, server in Docker, no dashboard
make smoke            # deploy/smoke.sh against the standalone stack (about three minutes)
make down-standalone  # stop it and drop its volume
make up / make down   # the stack with the UI next to the dashboard's dev stack
```

## Standalone stack

`compose.standalone.yaml` runs a fake Oakestra with two simulated nodes, a fake
GitHub with a fake model server (`oas-fakeforge`) and the server, with `OAS_ADMIN_AUTH=none` and a
public example secret key. The admin API is on `http://127.0.0.1:8099/admin/v1`, the public
listener on port 8098, the fake Oakestra's control API on `127.0.0.1:10030` and the fake forge's
on `127.0.0.1:10031` (`OAS_ADMIN_PORT`, `OAS_PORT`, `OAS_FAKEOAK_PORT` and `OAS_FAKEFORGE_PORT`
change them). The fake Oakestra runs in exec mode: it starts each job's `oas-runner` as a
subprocess inside its own container, which reaches the server at `http://oas-server:8080`, clones
from `http://oas-fakeforge:10040` over git's smart HTTP and talks to the model through the
server's LLM proxy. The runner there is not root, so it runs without privilege separation and
without the run tool.

`oas-fakeforge` serves a fake GitHub REST API under `/api/v3` (App JWTs checked against a key it
generates at start, installation tokens narrowed and enforced per repository and permission,
ETags), git over HTTP for one seeded repository (`demo-org/app`, a small Go project with history
and a CODEOWNERS file), a scripted OpenAI-compatible model under `/v1` and a control API under
`/__fake` that hands out the App id, private key and model key and opens issues and pull
requests, pushes commits, comments, reacts, assigns, reviews and merges as any user; see
`cmd/oas-fakeforge/doc.go`. To use it by hand, create a GitHub account under Integrations with base URL
`http://oas-fakeforge:10040/api/v3`, the App id as its `app_id` and the private key as its secret
(both from `curl -s http://127.0.0.1:10031/__fake/app`), and a model server under Models with base URL
`http://oas-fakeforge:10040/v1`, that file's `model_api_key` and model `fake-model`, plus the
decision model `fake-judge` for Fast triage (`POST /__fake/decisions {"enabled": false}` makes it
answer 501).

## Smoke test

`deploy/smoke.sh` checks the standalone stack in two parts. Without a forge it covers health, the listener
split, the job API refusing unknown tokens, the routes of the removed fixed features answering 404, the eleven workflow
templates and the catalog, the setup checklist states and settings validation. It also checks
that an account and model servers with failing checks explain them without
echoing a secret, and workflows (a bad definition is a 422 with its path,
versions, a lost update, the YAML export imported again). Last come a repository named by a
workflow's Repository trigger (an enabled workflow with a trigger that names none is refused), a
run refused while the forge cannot be read, and the delete rules.

The second part is a full run against the fake forge, every job a real `oas-runner` process, with
workflows made from the templates, with the repository chosen in their Repository trigger. Every
template and the variants an author makes of them (triage with the steps that write, review with the
automatic pull request events, enrichment with the verdict label) are validated first, and a
condition on a setting is refused:

- the account and the model server pass all their checks, and the setup checklist is walked to a
  dry-run review that posts nothing;
- a pull request gets exactly one review per head commit, with an inline comment, and a
  `/oak review` from a user without write access starts no run;
- an issue gets a Fast triage by the decision model (no agent run) and a bug enrichment run that
  the triage run started;
- the default triage run has only its triage, comment and enrich steps and its comment claims no
  label or assignee; the triage workflow, saved again with the steps that write before its comment,
  sets the type, the label and one assignee through the language model after the decision model
  was switched off, and its comment then lists the label as set;
- the fix with approval workflow (`fix-with-approval`) plans, waits for approval, opens a pull request,
  answers review feedback and ends on `/oak stop` or a merge;
- a second workflow on the assignment trigger (`fix-now` or `plan-fix`) is refused, and the server
  accepts the [docs follow-up](writing-workflows.md#a-second-example-the-docs-follow-up);
- before any of that, a webhook workflow without a repository runs: a signed call (and no other)
  starts it, a repeated delivery id does not start a second run, an agent with `workspace: none`,
  a `branch`, `forge.open_issue` and a `parallel` of `http.request` and `notify.send` ran once each
  against the fake forge's recorder, a form without its required field is refused, and a schedule
  shows its next time and loses it while disabled;
- no job service is left behind, and no key or token (nor a webhook or integration secret) shows up
  in the server log, the job output or any run.

The docs follow-up (a checkout agent over two repositories) cannot run there: the fake forge serves
one repository, so the script only checks that the server accepts it. Every wait is bounded (`SMOKE_TIMEOUT`, 120 seconds by
default) and a failure prints the end of the server log. The script needs `docker` for the logs and
follows `COMPOSE_PROJECT_NAME`, so an isolated run next to other stacks looks like this:

```sh
export COMPOSE_PROJECT_NAME=oas-smoke OAS_IMAGE_TAG=smoke \
  OAS_PORT=18098 OAS_ADMIN_PORT=18099 OAS_FAKEOAK_PORT=18030 OAS_FAKEFORGE_PORT=18031
make up-standalone && make smoke
docker compose -f compose.standalone.yaml down --volumes --rmi all   # also drops the smoke-tagged images
```

The fakes stand in for GitHub and the model, so the smoke run proves the wiring (polling,
narrowed tokens, git clones over HTTP, the job lifecycle on Oakestra's API, the LLM proxy,
publishing) but not GitHub's or a model's real behaviour; the same flows also run in-process in
`internal/e2e`.

## With the dashboard

This stack is in `compose.yaml`. Start the dashboard's dev stack first
(`docker compose -f compose.dev.yml up -d --build` in `../dashboard-v2`), then `make up`. The
UI build pulls `@oakestra/*` from GitHub Packages, which needs a token with `read:packages`:
`NODE_AUTH_TOKEN=$(gh auth token) make up`. The compose file joins the dashboard's network and
registers the addon at the dashboard's mock addons manager. Open
<http://localhost:8080> and log in as `Admin` / `Admin`.

## Without Docker

```sh
make build
bin/oas-fakeoak -exec -exec-bin-dir bin &
OAS_OAKESTRA_API=http://localhost:10000 \
OAS_CLUSTER_ABSTRACTOR_OVERRIDES=cluster1=http://localhost:10000/cluster/cluster1 \
OAS_OAKESTRA_USER=dev OAS_OAKESTRA_PASSWORD=dev \
OAS_SECRET_KEY="$(openssl rand -base64 32)" OAS_ADMIN_AUTH=none OAS_ADMIN_LISTEN=127.0.0.1:8081 \
OAS_DATA_DIR=./data OAS_PUBLIC_URL=http://127.0.0.1:8080 \
bin/oas-server
```

The fake accepts any login without `-user`; `cmd/oas-fakeoak/doc.go` lists its flags and its
`/__fake` control API. With a `localhost` public URL the checklist's second step fails on
purpose, but jobs still reach the server. A fresh random secret key per start makes stored keys
unreadable after a restart; keep one in a file for longer sessions.

## UI

The UI is in `frontend/addon`. The dashboard packages come from GitHub Packages, which needs a token
with `read:packages` even for public packages. pnpm ignores credentials in the repo's `.npmrc`, so
set it once in your user config:

```sh
pnpm config set --global //npm.pkg.github.com/:_authToken "$(gh auth token)"
cd frontend/addon
pnpm install
pnpm typecheck && pnpm lint && pnpm test && pnpm build
OAKASSISTANT_DEV_API=http://127.0.0.1:8099 pnpm dev   # Vite on port 5183, /api -> the admin listener
```

To build against unreleased dashboard changes, run `pnpm pack:local` in dashboard-v2, then
`pnpm deps:local` here. It installs the packed tarballs without touching `pnpm-workspace.yaml` or
the lockfile; `pnpm deps:published` switches back. Set `DASHBOARD_DIR` if the dashboard isn't next
to this repository.
