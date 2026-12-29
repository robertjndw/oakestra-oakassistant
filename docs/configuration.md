# Configuration

## Environment

The server is configured with environment variables only (`internal/config/config.go` is the
source of truth). Invalid values stop the server at start with one message listing every problem.

| Variable | Default | Meaning |
| --- | --- | --- |
| `OAS_OAKESTRA_USER` | none, required | Oakestra user the addon logs in as. |
| `OAS_OAKESTRA_PASSWORD` | none, required | Its password. |
| `OAS_SECRET_KEY` | none, required | Base64 of 32 random bytes; encrypts stored App keys, API keys and the secrets of services and webhooks. |
| `OAS_PUBLIC_URL` | empty | Base URL worker nodes use to reach the public listener. Empty means no job can report back (the server warns). |
| `OAS_WEBHOOK_URL` | empty | Base URL outside services call workflow webhooks at (`POST <url>/hooks/<id>` on the public listener), when it differs from `OAS_PUBLIC_URL`; empty means `OAS_PUBLIC_URL`. Only used to show each webhook's address. |
| `OAS_DASHBOARD_URL` | empty | Base URL people open the Oakestra dashboard at. A workflow's `{{ run.url }}` is built from it (`<url>/addons/oakassistant/runs/<id>`); while it is empty, `run.url` is missing and a step that needs it is skipped. |
| `OAS_OAKESTRA_ORGANIZATION` | empty | Organization name sent at login; empty means root. |
| `OAS_OAKESTRA_API` | `http://system_manager:10000` | System manager base URL. |
| `OAS_AUTH_URL` | `http://system_manager:10000/api` | API base used to check dashboard tokens (`GET <url>/user/<name>`). |
| `OAS_ADMIN_AUTH` | `introspect` | `introspect`, or `none`, which treats every admin request as an admin. Tests and demos only. |
| `OAS_ADMIN_AUTH_NONE_ANY_ADDRESS` | `false` | `none` is refused unless `OAS_ADMIN_LISTEN` is a loopback address; `true` allows it on any address, for a container whose admin port is published on `127.0.0.1` only (the standalone compose file sets it). |
| `OAS_LISTEN` | `:8080` | Public listener: job API, `/healthz`, `/readyz` and `POST /hooks/{id}` (webhook triggers). |
| `OAS_ADMIN_LISTEN` | `:8081` | Admin listener: `/admin/v1` for the UI. Must differ from `OAS_LISTEN`; do not publish it. |
| `OAS_DATA_DIR` | `/data` | Directory of the SQLite database. |
| `OAS_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `OAS_CLUSTER_ABSTRACTOR_PORT` | `11012` | Port of each cluster's resource abstractor at the cluster IP. |
| `OAS_CLUSTER_ABSTRACTOR_OVERRIDES` | empty | Abstractor URL per cluster name or id, `name=url,name2=url2`, for clusters whose advertised IP is not reachable. |
| `OAS_APP_NAME` | `oakassistant` | Oakestra application that owns every job service. `^[a-zA-Z0-9]{1,32}$`. |
| `OAS_APP_NS` | `oas` | Its namespace. Same pattern. |
| `OAS_RUNNER_IMAGE` | `ghcr.io/robertjndw/oakestra-oakassistant-runner:latest` | Seeds the `runner_image` setting on the first start; the Settings page decides after that. |

The server logs a warning at start for `OAS_ADMIN_AUTH=none` (and another when
`OAS_ADMIN_AUTH_NONE_ANY_ADDRESS` lifts its loopback rule), for `Admin`/`Admin` as the Oakestra
user and for an empty `OAS_PUBLIC_URL`.

## Settings

Runtime settings live in the database and are changed on the Settings page (admins only) or with
`PATCH /admin/v1/settings`. A change with one invalid value is refused as a whole.

| Key | Default | Range | Meaning |
| --- | --- | --- | --- |
| `max_concurrent_jobs` | `2` | 1 to 64 | jobs launching or running at once |
| `max_concurrent_jobs_per_repo` | `2` | 1 to 64 | the same per repository |
| `default_poll_interval` | `1m0s` | 15s to 24h | poll interval of repositories without their own |
| `job_timeout` | `30m` | 1m to 24h | wall clock of one job, from the runner start to its result |
| `job_launch_timeout` | `10m` | 1m to 2h | from claiming a job to its container running |
| `job_max_steps` | `{}` | 5 to 500 per kind | steps (model turns) of a job, `{"review": 120}`; the keys name the kind of job, and one not named uses its default: `review` 80, `triage` 25, `enrich` 60, `agent` 80 (the generic agent step), `fix` 40 to plan, 100 to implement and 60 for feedback (a value set here applies to all three) |
| `job_token_budget` | unset | 1000 to 50000000 | optional token ceiling per job, enforced by the proxy; unset derives steps times (context tokens plus the per-call output cap), so it cannot run out before the steps do; the request ceiling is always steps times 2 plus 16 |
| `job_memory_mb` | `2048` | 128 to 1048576 | memory the job service asks Oakestra for (scheduling), and the base of the run tool memory watchdog cap |
| `runner_image` | `OAS_RUNNER_IMAGE` | | the job container image |
| `runner_image_overrides` | `{}` | | per repository images, `{"owner/name": "image"}` |
| `max_auto_runs_per_repo` | `20` | 1 to 1000 | automatic runs of one repository that are running (waiting runs do not count); more are skipped, and the repository's page and the Runs page say which |
| `max_auto_runs_per_author_hour` | `10` | 1 to 1000 | automatic runs one author's issues, pull requests and comments may start on one repository per hour |
| `max_auto_runs_per_workflow` | `10` | 1 to 1000 | running automatic runs of one workflow without an item (webhooks, schedules); more are skipped (a webhook answers 429) and the trigger shows why |
