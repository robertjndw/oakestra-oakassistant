# OakAssistant

OakAssistant is an addon for [Oakestra](https://oakestra.io), an open-source orchestrator for edge and
cloud clusters. It runs workflows that review pull requests, triage issues, fix bugs or do other tasks
you describe, using a language model you choose.

You build a workflow in the dashboard from a trigger and steps. OakAssistant runs each agent step in its
own short-lived container on one of your worker nodes and publishes the results from the server. It needs
no public URL, because it asks GitHub for changes instead of receiving webhooks.

![The workflow designer: a new issue is triaged, then a branch analyses bugs, answers questions or adds labels](docs/images/designer.png)

## Features

- A workflow designer with branches, loops, delays and approvals. You can also write YAML, or let an
  assistant draft the workflow from a description.
- Templates for pull request review, issue triage, bug analysis, fixing issues, documentation updates,
  alerts and reports.
- Workflows start from GitHub events, comment commands such as `/oak review`, webhooks, schedules or
  forms.
- Steps can run an agent on your own prompt, work on a repository, call an HTTP API or send a chat
  message.
- Dry runs show what a workflow would post before you switch it on.
- Works with any model server that has an OpenAI-compatible API and tool calling, for example
  [OakAI](https://github.com/robertjndw/oakestra-oakai).
- Agents never get a write token or your model's API key. OakAssistant never approves or merges a pull
  request and never writes to the default branch.

## Project status

OakAssistant is at an early stage. It has only been tested against the fake GitHub, Oakestra and model
server in this repository, not yet against the real ones. GitHub and GitHub Enterprise Server are the only
supported code hosts. See [Known limitations](docs/production.md#known-limitations) for the full list.

## Quick start

The demo runs against a fake Oakestra, a fake GitHub with one repository and a scripted model, so you need
no accounts or keys for them.

You need:

- Docker with Compose, and `curl` and `jq`
- a checkout of [dashboard-v2](https://github.com/oakestra/dashboard-v2) next to this repository
- a GitHub token with the `read:packages` scope, to download the dashboard's npm packages. The commands
  below take it from the GitHub CLI; `gh auth refresh --scopes read:packages` adds the scope

Run this in the root of this repository:

```sh
(cd ../dashboard-v2 && docker compose -f compose.dev.yml up -d --build)
NODE_AUTH_TOKEN=$(gh auth token) docker compose up -d --build
```

Print the keys of the fake services, and open an issue to work on:

```sh
curl -s http://127.0.0.1:10031/__fake/app | jq -r '.app_id, .private_key, .model_api_key'
curl -s http://127.0.0.1:10031/__fake/issues -H 'Content-Type: application/json' \
  -d '{"title":"Add crashes on empty input","body":"Calling Add with no arguments panics.","user":"alice"}'
```

Open <http://localhost:8080>, log in as `Admin` / `Admin` and go to **OakAssistant**:

1. **Models**: add a model server with the address `http://oas-fakeforge:10040/v1`, the model API key
   and the model `fake-model`.
2. **Integrations**: choose **Add account**, then **Have an App already**. Enter the App ID and the
   private key. Under **Using GitHub Enterprise Server?** in the same form, set the address to
   `http://oas-fakeforge:10040/api/v3`.
3. **Workflows**: create one from the **Issue triage** template, choose `demo-org/app` in its Repository
   trigger and save it.
4. Press **Run now** and pick the issue. The run's page shows each step and the comment.

To stop the demo and delete its data, run `docker compose down -v` here and
`docker compose -f compose.dev.yml down -v` in `../dashboard-v2`.

## Installation

To install OakAssistant on a real cluster you need:

- Oakestra with the addons engine on the root, and at least one worker node
- [dashboard-v2](https://github.com/oakestra/dashboard-v2), and Oakestra's support for addon pages, which
  is not merged yet
- a model server that the root can reach

Fill in the `CHANGE_ME` values in [`oakestra-addon.json`](oakestra-addon.json) and register the addon with
[`deploy/register-addon.py`](deploy/register-addon.py).
[Running on a real Oakestra](docs/production.md) describes each step. The [setup checklist](docs/setup.md)
in the dashboard then helps you connect GitHub and a model.

The addon's secrets become part of its definition in Oakestra. Read [Security](docs/security.md) before
you install it.

## Screenshots

| | |
|---|---|
| ![A finished run with its steps and the comment it drafted](docs/images/run.png) | ![The setup checklist, with a result for each step](docs/images/setup.png) |
| The steps of a finished run | The setup checklist |

## Documentation

**Using OakAssistant**

| | |
|---|---|
| [Setup checklist](docs/setup.md) | Connecting Oakestra, GitHub and a model, step by step |
| [Workflows](docs/workflows.md) | The designer, managing workflows, comment commands and the admin API |
| [Built-in workflows](docs/templates.md) | Every template, how to extend it, and how reviews and fixes work |
| [Runs](docs/runs.md) | Following, retrying and answering runs, dry runs and working through a backlog |
| [Writing a workflow](docs/writing-workflows.md) | The YAML format: triggers, conditions, steps, settings and limits |
| [Step types](docs/step-types.md) | Every step with its inputs and outputs |

**Running OakAssistant**

| | |
|---|---|
| [Running on a real Oakestra](docs/production.md) | Requirements, installation, operations, backups and known limitations |
| [Configuration](docs/configuration.md) | Every environment variable and setting |
| [Model servers](docs/models.md) | Connecting a model server and the optional decision model |
| [Reproduction mode](docs/reproduction.md) | Letting agents run commands, and how they are contained |
| [Security](docs/security.md) | Secrets, tokens and untrusted content |

**Working on OakAssistant**

| | |
|---|---|
| [Architecture](docs/architecture.md) | How the server, the job containers and Oakestra fit together |
| [Development](docs/development.md) | Building, testing and the demo stacks |
| [Extending](docs/extending.md) | Adding a code host, a step type or a trigger |
