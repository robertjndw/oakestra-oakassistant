# Architecture

```
 Browser -> dashboard -> addonui-oakassistant (nginx, /api -> /admin) --+
                                                                        v  admin listener :8081
 GitHub API  <-- poll (ETags) / publish ------------------------  root_oas  (oas-server, SQLite in /data)
                                                                   |   one Oakestra service per job
 model server <-- LLM proxy (adds the API key) ---------------+    v
                                                              |  worker node: job container (oas-runner)
 job container -- spec, result, LLM calls -> OAS_PUBLIC_URL --+    (public listener, host port 8098)
 job container -- git fetch, read-only token -> GitHub
```

## What runs where

The server (`oas`) and the UI container (`oas_ui`) run on the root
orchestrator as an addon. Each job runs on a worker node as an Oakestra service with
`one_shot: true`, using the runner image (`oakestra-oakassistant-runner`).

## Private-network model

All connections to GitHub and to the model server go outward from your
machines. There is no webhook (the GitHub App is created with its webhook switched off), no
tunnel and no public URL. The only inbound connection is from your worker nodes to the server's
public listener (`OAS_PUBLIC_URL`, host port 8098), which can stay inside your network:

| From | To | Why |
| --- | --- | --- |
| server (root) | GitHub API, HTTPS | polling and publishing |
| server (root) | your model server | the LLM proxy forwards the jobs' model requests |
| server (root) | system manager, each cluster's resource abstractor (port 11012) | create and delete job services, list worker nodes |
| worker nodes | server, `OAS_PUBLIC_URL` | job spec, model requests, result |
| worker nodes | GitHub, HTTPS | `git fetch` of the repository with a read-only token |
| your services (optional) | server, `/hooks/<id>` on the public listener | only for workflows with a webhook trigger, which you choose to expose |

Worker nodes never talk to the model server directly and never receive the model's API key.

## Job flow

1. The poller checks every repository that a workflow's repository trigger has added, on its
   interval (60 seconds by default): changed issues, changed pull requests and new comments, each
   with its own cursor and ETag. The first poll of a repository only records a baseline, so a
   new repository never works through its backlog.
2. Each [workflow](workflows.md) whose repository trigger names the repository decides whether an
   event starts a run (for example "pull request got a new head commit"). Workflows with a
   webhook, schedule or form trigger start without the poller. A run has a dedupe key, so the
   same trigger never yields two runs. The server walks the run through its steps: steps that
   need the model queue a job, the others run on the server.
3. The server creates an Oakestra service for the job. Its environment holds only
   `OAS_PUBLIC_URL`, `OAS_JOB_ID` and a random per-job token.
4. The runner fetches its spec with that token, once, and gets a session token back that only lives
   in its memory and authorizes everything after the spec. It checks the repository out at the
   pinned commit with a read-only token that it never writes to disk, runs the model in a
   tool-calling loop over the checkout (read files, grep, git log and blame, and for reproduction a
   shell), and posts a structured result.
5. The server checks the result against the step type's schema, drops anything that does not
   belong (labels the repository does not have, users who cannot be assigned, paths that do not
   exist), and only then a later step of the run writes to GitHub with a token minted for that one
   repository. The job's service is deleted as soon as its result is accepted.

Job states: `queued -> launching -> running -> done`, and from any live state
`failed` or `cancelled`. A run is `running`, `waiting` (for a person or an event), `done`,
`skipped`, `failed` or `cancelled`.
