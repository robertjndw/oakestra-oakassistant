# Running on a real Oakestra

## Requirements

- An Oakestra installation with the addons engine (marketplace-manager and addons-manager) on the
  root orchestrator, and at least one worker node that is online. The dashboard part of the addon
  needs the addons-v2 UI support in the dashboard and the addons engine (see
  [Known limitations](#known-limitations)); everything else works
  without it.
- A dedicated Oakestra user for the addon. Oakestra has no service accounts, so the addon logs in
  as a normal user and owns every job service it creates.
- Worker nodes that can pull `ghcr.io/robertjndw/oakestra-oakassistant-runner` (amd64 and arm64
  are published) and reach github.com (or your GitHub Enterprise host) over HTTPS.
- An owner for the GitHub App. We recommend the organization that holds the repositories, which
  needs an owner of it or a member with the "GitHub App manager" role. Your personal account, or
  a GitHub account made for the assistant when one App should serve several accounts, work too.
  You do not need to have built a GitHub App before; the setup checklist walks you through it.
- An OpenAI-compatible model server reachable from the root orchestrator, with a model that
  supports tool calling (see [Model servers](models.md)).

## Install

1. **Create an Oakestra user** for the addon in the Oakestra dashboard. Do not use `Admin`.

2. **Generate the secret key.** It encrypts the GitHub App private key, the model API keys and the
   secrets of services and webhooks in the addon's database:

   ```sh
   openssl rand -base64 32
   # or, without openssl:
   python3 -c 'import base64, os; print(base64.b64encode(os.urandom(32)).decode())'
   ```

   Keep a copy somewhere safe. If it is lost or changed, the stored keys cannot be read anymore
   and have to be entered again.

3. **Fill in the manifest.** Edit the `CHANGE_ME` values in the `environment` of the `oas` service
   in `oakestra-addon.json`:

   | Variable | Value |
   | --- | --- |
   | `OAS_PUBLIC_URL` | `http://<root orchestrator address as the workers see it>:8098`. Not `localhost` and not a container name. |
   | `OAS_OAKESTRA_USER`, `OAS_OAKESTRA_PASSWORD` | the user from step 1 |
   | `OAS_SECRET_KEY` | the key from step 2 |

   `OAS_OAKESTRA_API` and `OAS_AUTH_URL` point at the system manager by its name on the root
   orchestrator and normally stay as they are. Every other variable is optional; see the
   [configuration reference](configuration.md) and `deploy/env.example`. The manifest
   publishes the public listener on host port 8098 (the sibling addons use 8090, 8095 and 8097)
   and keeps the database on the volume `oas_data`.

4. **Register and install it** at the marketplace:

   ```sh
   MARKETPLACE_URL=http://<root>:11102 ADDONS_MANAGER_URL=http://<root>:11101 \
     deploy/register-addon.py oakestra-addon.json
   ```

   The script uses only the Python standard library, refuses a manifest that still contains
   `CHANGE_ME`, is safe to run again and waits until the addon is active. Images:
   `ghcr.io/robertjndw/oakestra-oakassistant` (server), `...-addon-ui` and `...-runner`.

5. **Open the firewall** for one thing only: worker nodes to the root orchestrator on port 8098.
   Nothing has to be reachable from the internet.

Then open **OakAssistant** in the dashboard and follow the [setup checklist](setup.md).

Read [Security model](security.md) before you install: the values in the manifest's
`environment`, including the secret key and the Oakestra password, become part of the addon
definition.

## Operations

### Logs

The server logs JSON lines to stdout (`OAS_LOG_LEVEL`). Each job keeps its own history,
shown in the detail of its run's step in the UI: its events and errors, the model's transcript, the token usage and
the preview of what was or would be written.
The job's service is deleted as soon as the job ends, so do not count on finding the runner's
output on the worker.

### Failures and retry

A job that fails while launching or running goes back to the queue with a
back-off of 30 seconds, doubled per attempt, up to 3 attempts. A rejected model key, an exhausted
quota, an unknown model, an invalid result and a timeout are final,
as is a job that reaches a limit (steps, token ceiling or request ceiling), which fails with a
sentence naming the limit. A job's limits are computed and stored when it launches, so a settings
change never reaches a running job; an automatic retry keeps them, a retry of the run recomputes them. A
failed or cancelled run can be retried from the Runs page (`POST /admin/v1/runs/<id>/retry`), which
resumes it at the step that ended it; a comment command on the same item starts a new run (see
[Runs](runs.md)). Live runs can be cancelled (`POST /admin/v1/runs/<id>/cancel`) and live jobs
(`POST /admin/v1/jobs/<id>/cancel`), which deletes their service.

### Restarts

Everything lives in SQLite on the `oas_data` volume: poll cursors, workflows,
runs, jobs and their state. After a restart the poller resumes from its cursors, the engine
resumes each run at the step it was on (a step that writes saves what it is about to write
first, so a crash never writes twice), and the job loop continues each job from its state. A job
service is named after its job before it is created, so a service created just before a crash is
adopted rather than duplicated. Every 5 minutes, and at start, the server
deletes job services that no job owns. Back-off after poll failures is kept in memory and starts
over after a restart.

### Rate limits and polling

An unchanged repository costs three conditional requests per poll
interval (GitHub documents that a not-modified answer does not count against the rate limit).
Requests to GitHub go one at a time per connection and honour `X-RateLimit-*` and `Retry-After`;
a rate limit pauses every repository of that connection until it resets, and failed polls back
off per repository (doubling, capped) with the reason on the repository. Raise the poll interval
for many repositories or quiet ones.

### Backup

Back up the `oas_data` volume and `OAS_SECRET_KEY` together; one without the other
loses the stored keys.

## Known limitations

- **Nothing has run against a real GitHub App, a real Oakestra cluster or a real model yet.**
  Everything is tested against in-process fakes (`forgetest`, `oakestratest`, a scripted
  OpenAI-compatible server) and the standalone compose stack, where those fakes serve over HTTP and
  the fake Oakestra starts real runner processes instead of containers. Several GitHub behaviours
  were written from memory rather than from reference code and are listed in
  `internal/forge/github/doc.go`, for example the token narrowing request fields, issue writes on
  pull requests with `pull_requests: write` alone and the App registration URL parameters.
- The dashboard UI part needs the addons-v2 work in Oakestra and the dashboard (support for the
  manifest's `ui` block), which is not merged yet; today the real marketplace rejects a
  definition with a `ui` block. The server, the jobs and the admin API do not depend on it.
- Some versions of the addons engine give an addon's services no DNS names for each other. The UI
  container then cannot reach the server at `root_oas:8081`, and the dashboard pages cannot load
  data. Not tested on a real engine.
- The manifest's environment, including `OAS_SECRET_KEY` and the Oakestra password, is part of
  the addon definition (see [Security model](security.md)).
- The per-job start token is visible in the job's Oakestra service definition. Whoever reads it
  and calls `GET spec` before the runner does can take over that one job; the runner then stops
  the job with an error (see [Security model](security.md)), but a forged result that was
  already published stays published.
- Accounts and model servers accept plain `http://` base URLs, for local fakes and gateways
  inside a trusted network; credentials then cross that network unencrypted.
- The dashboard roles behind the admin API are cached for 60 seconds, so taking away someone's
  admin role takes up to a minute to apply.
- GitHub installation tokens are cached and shared by the jobs of a repository for their
  lifetime (about an hour); a read-only clone token handed to one job stays valid that long.
- Reproduction has no CPU limit, and memory is bounded only by the best-effort watchdog.
- Requesting the App itself as a reviewer is not possible on GitHub (as far as the driver
  assumes; not verified), hence the assistant account. That GitHub only offers accounts with
  read access as reviewers, and that removing a review request that is not there answers 200,
  have not been checked against GitHub either.
- A pull request that is not among the open pull requests seen at the first poll (more than the
  page cap) reports its first later push as an update; closed items are forgotten 30 days after
  their last change; a repository that was disabled catches up on what changed in between when
  it is enabled again.
- The fix workflows' commits, branches and pull requests are tested against the fake forge only,
  like the rest; the Git Data API details are listed in `internal/forge/github/doc.go` among the
  behaviours not yet checked against GitHub.
- The `ask` conditions and a workflow that works over two repositories (the docs follow-up) run
  in-process in `internal/e2e` over two fake connections, but `deploy/smoke.sh` cannot run them:
  the standalone fake forge serves one repository. The smoke run does run an `agent.run` step with
  `workspace: none`, whose result the scripted model fills in. How well a real model answers an
  `ask` question or follows an `agent.run` prompt is not verified.
- Only GitHub is implemented.
