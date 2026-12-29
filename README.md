# oakestra-oakassistant

A workflow engine on Oakestra that runs assistants.

OakAssistant is an [Oakestra](https://oakestra.io) root addon. What it does is written down in
**workflows**: a **trigger** says when to start, an optional condition says whether to go on, and
**steps** say what to do, with a language model you choose where a step needs one. A trigger is an
event in a code repository, a call to a webhook, a schedule or a form someone fills in. Steps can
run an agent on a task you write, call an HTTP API, send a chat message, or work on a repository.

Maintaining code repositories is the first use case, and it comes with built-in workflow
templates:

- **Pull request review**: reviews a pull request at its head commit when someone asks, with inline
  comments on changed lines. It comments or requests changes; it never approves.
- **Issue triage**: suggests a type, labels from the repository's own labels, likely duplicates
  and an assignee for new issues, in one comment. It shows the model how people labeled recent
  issues and which labels they removed after OakAssistant set them, and searches open and closed
  issues for duplicates. Add steps to it and it also sets the labels, the assignee and the type.
- **Bug enrichment**: answers bug reports with what is missing, the files and commits it
  suspects and a reproduction recipe, and, if you allow it, tries to reproduce the bug.
- **Fix issue**, in three templates: **Plan a fix** posts a plan for people to build, **Fix with
  approval** posts the plan, waits for a maintainer's thumbs-up, then writes the change, opens the
  pull request and answers its review comments, and **Fix right away** does the same without
  waiting.

Review, triage, enrichment and Plan a fix only comment. You add steps that write anything else in
the designer. Your own workflows use the same steps, plus a generic `agent.run` step that runs a task
you write. A workflow can, for example, open a docs pull request in the docs repository and
link it whenever a pull request changes documented behaviour (see [the docs
follow-up](#a-second-example-the-docs-follow-up)).

It is built for private networks: it asks GitHub for changes instead of receiving webhooks, so it
needs no public URL and no inbound connection from the internet. Every job runs as its own
short-lived container on one of your Oakestra worker nodes, and the model is any server with an
OpenAI-compatible API, for example the
[Oakestra OpenAI API addon](https://github.com/robertjndw/oakestra-openai-api).

What it does **not** do: it never approves or merges pull requests, never pushes code except to a
branch of its own that a pull request step creates (the fix templates, after a maintainer approved
the plan in Fix with approval and without waiting in Fix right away, and any workflow you wrote that
opens a pull request, such as the weekly docs template), never removes labels, never creates labels or invents users, never acts on repositories no workflow
names, and never processes the backlog that existed before a repository was first polled, unless
you ask for a backfill. Only GitHub is supported today (github.com and GitHub Enterprise Server
through a GitHub App).

Contents:

- [How it works](#how-it-works)
- [Requirements](#requirements)
- [Install](#install)
- [First start: the setup checklist](#first-start-the-setup-checklist)
- [Workflows](#workflows)
- [Writing a workflow](#writing-a-workflow)
- [Reproduction mode](#reproduction-mode)
- [Model servers](#model-servers)
- [Configuration reference](#configuration-reference)
- [Security model](#security-model)
- [Operations](#operations)
- [Local development](#local-development)
- [Extending](#extending)
- [Known limitations and what has not been
  verified](#known-limitations-and-what-has-not-been-verified)

## How it works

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

**What runs where.** The server (`oas`) and the UI container (`oas_ui`) run on the root
orchestrator as an addon. Each job runs on a worker node as an Oakestra service with
`one_shot: true`, using the runner image (`oakestra-oakassistant-runner`).

**Private-network model.** All connections to GitHub and to the model server go outward from your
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

**Job flow.**

1. The poller checks every repository that a workflow's repository trigger has added, on its
   interval (60 seconds by default): changed issues, changed pull requests and new comments, each
   with its own cursor and ETag. The first poll of a repository only records a baseline, so a
   new repository never works through its backlog.
2. Each [workflow](#workflows) whose repository trigger names the repository decides whether an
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

## Requirements

- An Oakestra installation with the addons engine (marketplace-manager and addons-manager) on the
  root orchestrator, and at least one worker node that is online. The dashboard part of the addon
  needs the addons-v2 UI support in the dashboard and the addons engine (see
  [Known limitations](#known-limitations-and-what-has-not-been-verified)); everything else works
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
  supports tool calling (see [Model servers](#model-servers)).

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
   [configuration reference](#configuration-reference) and `deploy/env.example`. The manifest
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

Read [Security model](#security-model) before you install: the values in the manifest's
`environment`, including the secret key and the Oakestra password, become part of the addon
definition.

## First start: the setup checklist

Open **OakAssistant** in the dashboard. Until setup is complete it opens on a checklist of eight
steps, three of them optional; the checklist stays reachable later under **Setup**, and once it is
complete the addon opens on **Workflows**. Each step checks itself against the real system, shows
"done" only when the check passes, and otherwise says in plain words what is wrong and where to fix
it. A step stays blocked until the required step before it is done; the language model, decision
model, workflow and test run steps show as done even then if they already are. An optional step
never counts against "complete" and never blocks the steps after it. The GitHub steps (3 and 4) and
the decision model (6) are optional: only workflows with a repository trigger need a GitHub account,
so a workflow that starts from a webhook, a schedule or a form works without them. Results
are cached for 20 seconds; the step's check button runs it again at once. Each check runs at most
once at a time and finishes even when the page that asked for it was closed. Only admins make the
page check anything: other users see the cached results, or the stored results of the last checks of
the GitHub App and the language model, and "not checked since the addon started" for the rest.

![The setup checklist with all steps done, each with a one-line result such as "2 worker node(s) are online"](docs/images/setup.png)

1. **Connect to Oakestra.** The addon logs in with `OAS_OAKESTRA_USER` and
   `OAS_OAKESTRA_PASSWORD` and asks each cluster's resource abstractor for its nodes. The check
   passes when the login works and at least one worker node is online; a wrong password, an
   unreachable system manager and an abstractor that cannot be asked are told apart.

2. **Make the addon reachable from your worker nodes.** Jobs report back to `OAS_PUBLIC_URL`. The
   check fails when it is empty or points at `localhost`, and otherwise calls
   `<OAS_PUBLIC_URL>/healthz` from the server. That proves the address leads to the addon from
   the root host; it cannot prove that every worker can reach it, so keep the firewall rule from
   the install in mind.

3. **Create the GitHub App (optional).** This is the account that makes the Repository trigger
   usable; it is set up here and later managed under **Integrations**. First choose who owns it:

   | Owner | App | Installable on |
   | --- | --- | --- |
   | The organization that holds the repositories (recommended) | private | that organization only |
   | A GitHub account made for the assistant | public | any account, for one App that serves several organizations |
   | Your personal account | private | your own repositories only |

   An App owned by the organization needs no extra GitHub account and can be installed nowhere
   else; creating it needs an owner of the organization or a member with the "GitHub App
   manager" role. GitHub installs a private App only on the account that owns it, which is why
   an App owned by an assistant account is created public. Public means anyone could install
   it; that does no harm, because nothing runs on a repository until a workflow's repository
   trigger names it, but such repositories do show up in the trigger's repository picker. Whoever owns it,
   what the App posts appears as the App's bot, `<app name>[bot]`.

   **Assistant account (optional).** GitHub lets nobody request a review from an App or mention it,
   so people cannot pick the App in a pull request's "Reviewers" box. Give the step a normal GitHub
   account that stands in for it, and requesting that account as a reviewer starts a review (see
   [Triggers and comment commands](#triggers-and-comment-commands)), and `@account review` works
   like `/oak review`. The account needs read access to the repositories (as an organization member
   or an outside collaborator with read), or GitHub does not offer it as a reviewer. OakAssistant
   only stores its login: it never signs in as the account and holds no password or token for it.
   With an assistant account as the App's owner it is filled in for you when the App carries the
   account's name; for the other owners create one if you want reviewer requests, for example
   `acme-oakassistant`. It can be changed later on the account's page under **Integrations**. Assigning the account to an
   issue starts the fix workflow of that repository, and `@account fix` works like `/oak fix`.

   App names are unique across GitHub and may not be another account's login, unless that
   account is the one creating the App. The setup page therefore suggests
   `<organization>-oakassistant` for an organization (cut to GitHub's limit of 34 characters)
   and asks you for a name for the other owners; for an assistant account, sign in to GitHub as
   that account first and give the App the account's name.

   The button sends you to GitHub with the App's settings (GitHub's App manifest flow): the name,
   the webhook switched off, whether it is public, and the permissions Issues: read and write, Pull
   requests: read and write, Contents: read and write, Metadata: read. GitHub shows one page; change
   the name there if it says the name is taken and press "Create GitHub App". GitHub then sends your
   browser back to the setup page with a one-time code, and OakAssistant exchanges it with GitHub
   for the App ID and a private key, which it stores encrypted. You copy nothing, and the key never
   passes through your clipboard or downloads folder. GitHub does not have to reach the addon for
   this, only your browser does, so it works behind a firewall. For GitHub Enterprise Server, open
   "Using GitHub Enterprise Server?" first and enter the API address (`https://<host>/api/v3`). The
   check signs in as the App and lists any of the four permissions that is missing by name.

   Contents: Read and write is only needed for the fix templates, and only to make the one commit and
   branch of a fix. An App created before they existed has Contents read-only: the
   check still passes and says that fixing issues needs more. To enable it, open the App's
   settings > "Permissions & events", set Contents to "Read and write" and save; then the owner
   of each installation accepts the new permission. Until then plans are posted and the other
   workflows work as before, and the fix workflows stop at the commit with a message that names
   "Contents: Read and write".

   Every OakAssistant instance has an App of its own. One App shared by all instances is not
   possible without a service in the middle: an App has one private key, and whoever holds it
   can act on every repository the App is installed on.

   If the way back fails (the code is good once and for an hour, and the registration is
   forgotten when the addon restarts or after two hours), press the button again, and delete
   the App of the failed attempt on GitHub. To use an App you already have, or to create one
   by hand, open "Have an App already, or prefer to enter the App ID and key by hand?": it
   takes the App ID from the top of the App's page and the `.pem` file from "Credentials" >
   "Key pairs" > "New key", and offers GitHub's pre-filled "new App" form for the by-hand path.

   Already created the App somewhere else? Move it instead of starting over: on the App's
   settings page open "Advanced" > "Transfer ownership" and enter the account that should own
   it. The transfer waits until that account accepts it; the App ID, the key and the connection
   in OakAssistant stay as they are. When a private App moves to an assistant account, also
   choose "Make public" under "Advanced", or it cannot be installed on your organization.

4. **Install the App on your repositories (optional).** On the App's settings page choose "Install App",
   pick the account that holds the repositories and select them (or all). For a private App
   GitHub only offers the account that owns it (see above). Installing it on an organization
   needs an owner of that organization: a member can only send a request, which waits for an
   owner's approval. The check passes when at least one installation exists and names the
   repositories the App can see.

5. **Connect a language model.** Add a model server: enter the base URL of an OpenAI-compatible server (usually
   ending in `/v1`), the model name and, if needed, an API key. The check asks for the model list
   with the key, confirms the model is listed, sends a short chat request and then a request that
   offers a tool, which must come back as a tool call. A model served without tool calling fails
   here with the server flags to turn it on. Because this check makes the model generate (which
   can cost money), it only runs when an admin presses the step's Check button, saves the
   model server here or verifies it on the Models page. Loading the checklist shows the stored
   result of that last check with its age, and asks for a new check when the address, key or
   models changed since. The result is kept in the database, so a restart does not reset it.

6. **Add a decision model (optional).** See [Optional: decision model](#optional-decision-model).
   The step is done when the configured decision model passed its last check, failing when that
   check failed (jobs then use the language model), and otherwise stays a to-do that you can
   leave. Like the language model step, only the Check button makes the model decide.

7. **Create a workflow.** Start from a template or a blank workflow. This step is done once a
   workflow is switched on; it reads only the addon's own database. A workflow with a Repository
   trigger gets its repositories there, see [Workflows](#workflows).

8. **Try a test run.** Dry run a workflow on a pull request or issue. Nothing is posted; the
   run shows the review or comment it would have written. The step is done once a dry run has
   finished successfully.

## Workflows

A **workflow** says when OakAssistant acts, whether it should, and what it does. It is stored in
the addon's database, not in your repositories, and it is global. A workflow has:

- **triggers**, each a node of one kind. A **Repository** trigger holds the repositories to
  listen on, written as `connection:owner/name` (the account's name, then the repository), and
  the events and comment commands it reacts to (an issue was opened, a pull request got a new head
  commit, the assistant was assigned, `/oak review`). A **Webhook**, a **Schedule** and a **Form**
  trigger start a workflow without a repository, see [Triggers without an item](#triggers-without-an-item-webhook-schedule-form);
- an optional **condition** (`if`): free field checks on the item, and `ask` questions that a
  model answers;
- **steps** that run in order: a step type from the catalog (review a pull request, post a
  comment, add labels, run your own agent task, open a pull request), a **wait** for a person or
  an event (also an answer given with a button on the run's page), a **delay**, a **repeat**, or
  an early **end**;
- optional **finally** steps that run when the run ended, however it ended.

Every save makes a new, immutable **version**. A run keeps the version it started with, so
editing a workflow never changes a run in progress. Workflows are written in the UI (the
designer, a YAML view or the assistant) and are imported and exported as YAML or JSON; see
[Writing a workflow](#writing-a-workflow).

**A new installation has no workflows**, so nothing happens until you create one. On the Workflows
page, **New workflow** asks only for a blank workflow, a template (grouped as Code, Issues,
Messages and alerts) or "Describe it to the assistant", then opens the editor on an unsaved draft
(`workflows/new?template=<id>`). A template
for repositories arrives with one Repository trigger that says "Choose a repository". Pick the
repositories there (any the account can see, private ones marked; typing a name works too) and the
events to react to. A repository nobody added yet that the account can see is added when you
save. While a
Repository trigger has no repository the workflow is saved switched off, and the page says so;
it cannot be switched on before. Otherwise saving a new workflow switches it on; the menu beside the
button saves it switched off. `GET /admin/v1/workflow-templates` returns the templates as YAML and
as definitions.

### The designer

One editor serves new and saved workflows. Its top row switches between **Designer**, **YAML** and
**Assistant** and holds **Validate** and **Save**. The designer draws the workflow as a flow of
boxes. Selecting one opens its settings in the panel on the right. The buttons that change the
canvas float in it, and a line pulled out of a box's handle adds a step after it.

Problems are marked on their boxes while you edit, and a button at the top right of the canvas lists
them. Save and Validate open the list too. A step with a **Run only if** condition carries a filter
icon. The shortcuts (Delete, Alt+Up and Alt+Down, Ctrl+D, Insert) act on the box with the keyboard
focus, else on the selected one.

The **Assistant** is a chat in place of the settings panel: describe what the workflow should do
and the model proposes a definition, asking where something is unclear. The proposal is shown on
the same canvas with what it touched outlined, and it reaches your draft only when you press
"Use this"; saving still goes through the same checks as hand-written text.

The line below a box shows the data it passes on, for example `triage { type, confidence, +8 }`.
Click it for types, descriptions and everything else that can be read at that point. Once a run has
finished, its values appear next to the fields. For admins they include the event that
started the run, so after one webhook call the pickers list the keys of its body.

To use a field in a text input, type `{{` or click the braces button. In a JSON input (an HTTP body,
or what a decision is about) the button inserts at the cursor, and anything that is not JSON is
sent as text.

A condition is a list of lines such as "Issue state is open". Click a line to edit it, and click the
**and** or **or** between two lines to change how the whole group is joined. The comparisons and
values on offer depend on the type of the field. For data from outside you also choose the type of
the value: text, number, or true or false.

The step picker has a rail with Suggested, All, AI, Flow control, Code and Messages and alerts. The
**Agent** step takes your own prompt. Classify, Summarize, Review changes and the other presets are
Agent steps with a prompt already filled in. **Filter** ends the run unless its condition holds.
A step that can't be added at that point stays in the list, dimmed, with the reason.

Review, triage, enrichment and the fix steps show their built-in prompt, which you can edit. Your
text replaces only the task: the server still adds the data, its own rules and the result format.
Steps with an edited prompt don't use the [decision model](#optional-decision-model), and they need a
runner image as new as the server.

To make a workflow do more, add steps or events; to make it do less, delete them. The workflow
panel, which shows when nothing is selected, holds the [settings](#settings-of-a-workflow).

### The sidebar and Integrations

The sidebar has **Workflows**, **Runs**, **Integrations**, **Models**, **Setup** and **Settings**
(admins).

**Integrations** has two lists. **Accounts** are GitHub Apps and their installations (see
[the setup checklist](#first-start-the-setup-checklist)). The Repository trigger needs at least
one; without it the trigger is disabled and links here. An account's
page (`integrations/accounts/<id>`) shows its state and check, lets an admin edit or delete it
and lists the repositories in use. A repository's own settings (pause, poll interval, model, notes,
reproduction, placement) are at `integrations/repositories/<id>`, reached from there or from a
workflow; the page also lists the workflows that name it. **Services** are what steps send to: an
HTTP API or a chat webhook (see [`http.request`](#httprequest) and
[`notify.send`](#notifysend)). Accounts and services are separate in the API (`/connections` and
`/integrations`) because their credentials and drivers differ. **Models** lists the model servers
(`/llm-endpoints` in the API), see [Model servers](#model-servers).

Old addresses still work: `connections` and `repositories` lead to Integrations, `repositories/<id>`
to the repository's page, `llm-endpoints` to Models and `jobs` to Runs.

### The built-in workflows

Six templates cover a repository: review, triage, enrichment and three for fixing issues. As
shipped each only comments, except the two fix templates, which also write code to a branch of
their own. To make a template do more, add steps or events (see [Making a template do
more](#making-a-template-do-more)); to make it do less, delete them.

| Template | Starts on | What it does |
| --- | --- | --- |
| `review` (Pull request review) | a review request for the assistant's account, `/oak review` on a pull request | One review per head commit, posted as a comment with inline comments on changed lines. It never approves; with `request_changes` off (the default setting) it never requests changes either. Afterwards it takes the assistant account's review request off the pull request. |
| `triage` (Issue triage) | an issue is opened or reopened, `/oak triage` (`/oak triage thorough`) | One triage comment, edited in place on later runs: type, labels from the repository's own, likely duplicates, a suggested assignee. It words the comment from the issue as it is when it posts. A bug starts the Bug enrichment workflow on the same issue (delete the `enrich` step to start none). No settings. |
| `enrichment` (Bug enrichment) | an issue with the `bug` label is opened, reopened or updated, triage found a bug, `/oak enrich` | One comment, edited in place: what is missing, suspected files and commits, a reproduction recipe and, with [reproduction](#reproduction-mode) on, a verdict. No settings. |
| `plan-fix` (Plan a fix) | the assistant account assigned to an open issue, `/oak fix [note]` | The plan, as one comment that says it is only a suggestion, and the status line under it. `/oak fix <change>` revises it; the run ends after 14 days without one. `/oak stop` takes the assistant off the assignees. It never writes code. Setting: `approvers`. |
| `fix-with-approval` (Fix with approval) | the same | The plan, then a wait for a maintainer's approval (a thumbs-up on the plan comment or `/oak approve`). Once approved it writes one commit on `oakassistant/issue-<n>` and opens a draft pull request that closes the issue, then answers the pull request's review feedback with commits and replies until the pull request ends or `max_rounds` (5) published rounds are reached. Settings: `approvers`, `plan_expiry_days`, `max_changed_files`, `protected_paths`, `instructions`. |
| `fix-now` (Fix right away) | the same | The same as Fix with approval without the wait: it plans, posts the plan, builds and opens the pull request right away, as an automatic run under the caps for automatic runs. Settings: `approvers`, `max_changed_files`, `protected_paths`, `instructions`. |

Every repository template starts with one Repository trigger that names no repository: you give it
the repositories it works on. The review template starts only on a request until you add the
pull request events.

More use the plain Agent step, so you can change what they do by editing the prompt. They have a
Repository trigger that names no repository, like the ones above:

| Template | Starts on | What it does |
| --- | --- | --- |
| `issue-assistant` (Issue assistant) | an issue is opened, `/oak ask` | One new comment that answers the issue from the issue and the code. |
| `pull-summary` (Pull request summary) | a pull request is opened or a draft is marked ready | One comment (marker `summary`), edited in place on later runs: what the change does and what a reviewer should look at. Drafts and the assistant's own pull requests are skipped. |
| `pull-labeler` (Pull request labeler) | a pull request is opened | An agent picks from the repository's labels by what the pull request changes, and `forge.add_labels` adds them. Only labels the repository already lists are added, and none is ever removed. |
| `docs-after-merge` (Docs after merge) | a pull request is merged | `decide.ask` first asks the decision model whether the change needs a documentation update; only on a yes does an editing agent update the documentation for what was merged and `forge.open_pull` proposes it as a draft pull request. Pull requests the assistant opened do not start it. |
| `needs-info-reminder` (Needs-info reminder) | an issue is updated and carries the `needs_info_label` setting | The run waits `days` days for a comment by whoever opened the issue or for the issue to close; on a timeout, `forge.comment` posts one reminder. The run sees the issue as it was when it started, so removing the label does not stop it. |

Eleven templates show what workflows without an item can do. Like the others they are saved
disabled; their placeholders are settings (`repository`, `chat`, `service`) whose example values name
nothing that exists, so saving is refused until you fill them in, and the error names the setting.

| Template | Starts on | What it does |
| --- | --- | --- |
| `alert-to-issue` (Alert to issue) | a call to the workflow's webhook | A model reads the alert without any repository; when a person has to act, a `branch` opens an issue in the `repository` setting and tells the `chat` integration about it. The model also names what the alert is about: while an issue the workflow opened for the same key is open, a repeated alert opens no other and sends no message. |
| `alert-to-issue-approved` (Alert to issue, approved) | a call to the workflow's webhook | The same, but the run first tells the `chat` integration that an issue is drafted, then waits up to two days for an admin to press approved or rejected on the run's page, which shows the drafted title; only an approval opens the issue (or finds the open one with the same key) and tells the chat. |
| `weekly-docs` (Weekly docs pull request) | Mondays at 6:00 UTC | An editing agent fixes the documentation of the `repository` setting and `forge.open_pull` proposes it as a draft pull request on a branch of its own. |
| `question-to-chat` (Question to chat) | an admin's form on the workflow page | A model answers the question without any repository and `notify.send` posts the question and the answer to the `chat` integration. |
| `scheduled-report` (Scheduled report) | Mondays at 7:00 UTC | An agent reads the `repository` setting and writes the report its prompt asks for, and `notify.send` posts it to the `chat` integration. |
| `scheduled-check` (Scheduled check) | every hour | `http.request` makes one GET to the `path` of the `service` integration. A status that is not a success goes to the `chat` integration at once; for a good one a model without any repository decides from the answer whether there is a problem, and only then a message is sent. When the run fails, for example because the service cannot be reached, a `finally` step tells the chat. |
| `webhook-to-chat` (Webhook to chat) | a call to the workflow's webhook | A model summarizes the body in two or three sentences without any repository and `notify.send` posts it to the `chat` integration. |
| `task-to-pull` (Task to pull request) | an admin's form on the workflow page | An editing agent does the task in the `repository` setting and `forge.open_pull` proposes the result as a draft pull request. It never merges. |
| `note-to-issue` (Note to issue) | an admin's form on the workflow page | A model turns the rough note into a clear title and description without any repository and `forge.open_issue` opens the issue in the `repository` setting. |
| `issue-digest` (Issue digest) | Mondays at 7:00 UTC | `forge.list_items` lists the newest open issues of the `repository` setting and those nobody updated for the longest, an agent without a workspace writes a digest from the lists (new, stuck, needs an owner), and `notify.send` posts it to the `chat` integration. Without open issues nothing is asked or sent. |
| `stale-pulls` (Stale pull requests) | Mondays at 8:00 UTC | `forge.list_items` lists the open pull requests of the `repository` setting nobody updated for `stale_after` days (drafts left out), and a `branch` posts them to the `chat` integration only when there are any. No model is involved. |

### Making a template do more

A template is a normal workflow: open it in the designer, add the steps or events you want and
save.

**Triage** offers what it found as outputs and writes none of it. Add the steps that write before
the comment step, each taking what the triage offers (only what it is confident enough about,
`min_confidence` on the triage step; labels the repository lacks and assignees that cannot be
assigned are dropped and named in the step's preview). These are the workflow's `steps` with the
three writing steps added; `when: when_needed` leaves the comment out when the issue already shows
everything it would say:

```yaml
steps:
  - id: triage
    uses: triage.run
  - id: issue_type
    uses: forge.set_issue_type
    with:
      issue_type: "{{ steps.triage.issue_type }}"
  - id: labels
    uses: forge.add_labels
    with:
      labels: "{{ steps.triage.labels }}"
  - id: assign
    uses: forge.assign
    with:
      assignees: ["{{ steps.triage.assignee }}"]
  - id: comment
    uses: triage.post
    with:
      draft: "{{ steps.triage.draft }}"
      when: when_needed
  - id: enrich
    if:
      field: steps.triage.type
      is: bug
    uses: workflow.start
    with:
      workflow: Bug enrichment
```

The comment reads the issue when it posts, so it says a label, the assignee or the issue type is
set only when the issue has it: with these steps, without some of them, or when the forge refused
one. Delete the `comment` step for a triage without a comment. Further inputs of the `triage.run` step
(`label_allowlist`, `label_denylist`, `max_labels`, `needs_info_label`, `depth`) narrow what it
offers.

**Enrichment** only comments. To add a label for the reproduction verdict, add a step after the
comment (`verdict_label` is empty when the verdict earns no label, which skips the step; the
`reproduced_label` and `not_reproduced_label` inputs of the `enrich.run` step name the labels):

```yaml
  - id: verdict
    uses: forge.add_labels
    with:
      labels: ["{{ steps.enrich.verdict_label }}"]
```

The bug label it looks for is the literal `bug` in the workflow's condition; change it there. To
start only from triage and the command, delete the three issue events of the trigger.

**Review** starts on a review request and `/oak review`. To review every pull request without
being asked, add the events to the Repository trigger:

```yaml
triggers:
  - repository:
      repositories: [github:oakestra/oakestra]
      events:
        - event: pull.review_requested
        - command: review
          on: pull
        - event: pull.opened
        - event: pull.reopened
        - event: pull.ready_for_review
        - event: pull.head_changed
```

A draft is then only reviewed when somebody asked (a review request, the command or a manual run):
that is the `any` part of the workflow's condition, which changes nothing while only those events
start it. Delete it to review drafts automatically too. `request_changes` is the one setting, since
the `review.run` and `review.post` steps share it: the model is told what its verdict does.

### Managing workflows

- **Where it listens** is set in its Repository triggers: add or remove a repository there and
  save, which makes a new version. A repository's page under Integrations lists the
  workflows that name it but changes none of them. A trigger starts runs only on the repositories
  it names itself, so a second Repository trigger can listen to other repositories and other
  events.
- **Enable and disable**: a disabled workflow starts no new runs, and its live runs go on. A
  disabled workflow can still be run as a dry run. Enabling, or saving a workflow that stays
  enabled, is refused while a Repository trigger names no repository ("Choose at least one
  repository, or save the workflow switched off."); a workflow saved switched off may have one.
- **Delete**: cancels the workflow's live runs (their `finally` steps run), frees the name and
  keeps the runs readable. The dialog lists the workflows that start this one; those steps are
  skipped once it is gone.
- **Versions**: the workflow's Versions tab and `GET /workflows/{id}/versions` list them, newest first.
  Saving needs the version you edited (`base_version`); if somebody saved in between, the save is
  refused as a lost update and nothing is overwritten.
- **Names are unique** (`workflow.start` and `workflow.call` find their target by name). Renaming
  a workflow warns about the workflows that start it, since they keep the old name.
- A repository that is deleted is first taken out of every workflow that names it; that is
  refused (409, naming the workflow) when a workflow would be left enabled with a Repository
  trigger without repositories, so switch it off first. A refused delete changes nothing.

Everything above is also in the admin API: `GET/POST /admin/v1/workflows`,
`POST /workflows/validate` (checks a definition and saves nothing; it also returns the input as
canonical `definition` JSON and as `yaml`, settings references kept, whenever it decoded),
`POST /workflows/assist` (the workflow assistant, admin only: the model drafts a definition from
the conversation in `messages`, optionally starting from `definition`, asks `questions` where
something is unclear, and the server validates the draft and lets the model repair it, at most
three model calls; it saves nothing, and the model sees the names of accounts, repositories and
integrations but never their addresses or secrets; a model server's `kit_models` key `assistant`
picks its model),
`GET/PUT/DELETE /workflows/{id}`, `POST /workflows/{id}/enable` and `/disable`,
`GET /workflows/{id}/versions`, `GET /workflows/{id}/export` (YAML), `POST /workflows/{id}/runs`,
`GET /workflows/{id}/backfill`, `GET /workflows/{id}/outcomes`, `GET /runs`, `GET /runs/{id}`,
`POST /runs/{id}/retry` and `/cancel`, `POST /runs/{id}/answer` (`{step, case, note?}`: answers a
wait's `dashboard.answered` case; 409 once the run no longer waits there), `GET /workflow-templates`
and `GET /workflow-catalog`.

Outside services that workflows send to are services, called integrations in the API (an HTTP API, or a Slack, Mattermost or
Discord incoming webhook), kept by name with their secret sealed and never returned:
`GET/POST /admin/v1/integrations`, `GET/PATCH/DELETE /integrations/{id}` (a delete or rename is
refused with the names of the workflows that use it) and `POST /integrations/{id}/test` (admin;
a GET to `path` for HTTP, a fixed test message for chat; it returns a status and a short message, never the service's answer).
Reading needs a signed-in user, changing and testing an administrator.

### Triggers and comment commands

The poller checks each repository on its interval (see [How it works](#how-it-works)) and hands
every event to the Repository triggers that name it; an event on one repository is matched only
against the triggers that name that repository. An event or command that matches and passes the
workflow's `once_per` rule starts a run. The first poll of a repository only records a baseline,
so a new repository never works through its backlog.

A comment whose line starts with `/oak <command>` is a command. Commands are not built in: a
command works when a workflow that runs on the repository names it, as a trigger, in `cancel_on`
or in a wait. The built-in templates use these:

| Command | Where | Used by |
| --- | --- | --- |
| `/oak review` | on a pull request | review |
| `/oak triage` | on an issue | triage |
| `/oak triage thorough` | on an issue; that one triage reads the code even when the triage step's `depth` is `fast` | triage |
| `/oak enrich` | on an issue | enrichment |
| `/oak ask` | on an issue | issue assistant |
| `/oak fix [note]` | on an issue: plan a fix (with a note, or while the plan waits, revise the plan); on the assistant's pull request: ask for changes | plan-fix, fix-with-approval, fix-now |
| `/oak approve` | on an issue whose plan waits: approve it, same as a thumbs-up | fix-with-approval |
| `/oak stop` | on the issue or the assistant's pull request: end the run | plan-fix, fix-with-approval, fix-now |

With an assistant account (see setup step 3), a mention of it at the start of a line works in
place of `/oak`: `@OakAssistant review`, `@OakAssistant, triage thorough`, `@OakAssistant fix`.
A mention later in a sentence is not a command.

Commands count only from users with write access to the repository (a workflow can narrow that
further with `from`, never widen it), only at the start of a line, not inside code blocks or
quotes, and never from the App itself. The App reacts with "eyes" to show it picked a command up
and with "confused" when a command names something a workflow listens to but nothing could act
on it right now. A thumbs-up on a command means it cancelled a run (`/oak stop`). Assigning the
assistant account to an issue, or requesting its review on a pull request, gets a thumbs-up there
once the run started. No reaction means nothing started: no workflow listens, the workflow is
disabled, the condition said no, or a cap for automatic runs skipped it (the repository's page and
the Runs page then say so).

Every comment the App writes carries a hidden marker and is edited in place on the next run
instead of posting a new one. Text from the model has `@mentions` defused (code samples in it
included), so nobody is notified by it, and logins, labels and file paths are shown as code.

**Caps.** A run that a person started (a command from someone with write access, a manual run,
a backfill) is manual and never capped. Every other run is automatic, and automatic runs are
capped before any model call: `max_auto_runs_per_repo` running automatic runs per repository
(waiting runs do not count, runs in a delay do) and `max_auto_runs_per_author_hour` per author and hour (see
[Settings](#settings)). A trigger over a cap is skipped for good; the repository's page and the Runs
page say which. Review requests and assignments are automatic, since the forge does not say who made
them. `max_concurrent_jobs` and `max_concurrent_jobs_per_repo` limit how many job containers run at
once.

### Runs

A run is one execution of a workflow: on one issue or pull request for a Repository trigger, or
one call, schedule time or form submission for the other triggers. The Runs page is the only list
of executions (running, waiting, done, skipped, failed, cancelled). One run shows its steps as a
timeline or a diagram: state, the inputs a step got, what it wrote or would have written, a note in
one sentence, the model usage of an agent step, the job behind it (also while it waits for a free
slot, starts or is tried again), and for a wait what it waits for and until when. The list says when
a run needs an answer, waits for an event or is paused, and when a done run skipped every step.
Admins also see the event that started a run (a form's values, a webhook's body, at most 64 KiB).
The detail of an agent step (`runs/<run>/jobs/<job>` in the UI) shows its
events, the model's tool calls, its token usage and the preview of what was or
would be written. A "job" is only the container an agent step starts. A run
that cannot go on for a reason that will not pass by itself (revoked credentials, a repository
removed after the workflow was saved) shows that as its `problem`, and fails its step after a
day.

- **Skipped** means the workflow's condition said no. The run keeps the question, the answer and
  the model that gave it, and is pruned after 30 days.
- **Retry** resumes a failed or cancelled run at the step that ended it, keeping the earlier
  outputs. An agent step whose code change a later step still needs runs again too, since a run
  keeps its changes only until it ends. It is refused for a deleted workflow's run and when another
  live run of the workflow is on the same item.
- **Run again** (admins, on an ended run without an issue or pull request) opens the start dialog filled
  in with the form values or webhook body the run had, as a dry run unless you switch that off. It
  starts a new run of the current version. It is not offered for a run whose event is too large to
  show in full.
- **Cancel** ends a live run; its `finally` steps run.
- **Answer**: a run that waits on `dashboard.answered` cases shows the wait's message and one
  button per case on its page, with an optional note (admins only). The first answer counts; a
  cancel or the wait's timeout wins over a later one.
- A job's service on Oakestra is deleted as soon as the job ends.

**Dry runs.** A dry run (admin only: `POST /admin/v1/workflows/{id}/runs` with
`{"repository_id", "kind": "issue" or "pull", "number", "dry_run": true}`) runs the whole workflow
on one item and shows what each writing step would have written, without writing anything to the
forge, reactions included. A wait ends a dry run with a
note saying what a real run would wait for; a delay is passed at once with a note. It also works on a disabled workflow, which makes it
the safe way to judge a model and a definition before switching one on. `if_running` ignores dry
runs, and they take no events. **Run now** also starts a schedule once, without moving its next time.
It always runs the saved version, also while the page has unsaved changes.

**Triage existing issues (backfill).** OakAssistant only reacts to what happens after a
repository's first poll. To catch up on the backlog, use the backfill of a workflow: it lists the
repository's open issues (newest first, marking those a run handled or is handling), and lets you
pick up to 100 per batch, for example only the ones without labels
(`GET /workflows/{id}/backfill?repository_id=` and `POST` to the same path with
`{"repository_id", "numbers": [12, 15], "dry_run": false}`). The runs are manual and sit under the
automatic trigger's key, so an issue is handled by a trigger or by a backfill, never both.
A batch can be a dry run. A disabled workflow can only be backfilled as a dry run. To run a
handled issue again, use "Run again" on its row.

Workflows on pull requests, such as the review, list the open pull requests instead. In the API that is
`kind=pull` in the query and `"kind": "pull"` in the body; the default is `issue`. With `once_per: head`, a
pull request can be picked again after a new commit. These runs have `event.name` `manual`, like a run by number.

**Accuracy (outcomes).** A week after a triage workflow wrote to an issue (its comment, labels, assignee or type; not a dry run), the
server checks once what people did with it: labels kept or removed, suggested labels someone
added, labels people added that triage missed, whether the assignee and issue type stayed,
whether the issue was closed as a duplicate, and the thumbs on the comment. Only changes by people
count, and the check only reads the forge. A check that fails is tried at most five times, an
issue that is gone is left out, and nothing older than 60 days is checked. The results per
label and for Fast and Thorough come from `GET
/admin/v1/workflows/{id}/outcomes?repository_id=&days=30` (`days` 1 to 365), which reads only
the database. Triages younger than a week count as pending.

Per repository you can also set, on its page under **Integrations** (`integrations/repositories/<id>`),
whether it is paused (a paused repository is not polled), a poll interval (15 seconds to 24 hours), a
model server and a model other than the default, notes for the model (`agent_notes`, added to every prompt for the
repository, after its own `AGENTS.md` and `REVIEW.md` from the default branch), and a cluster or
cluster and node the repository's jobs must run on.

### How a review is laid out

Each finding is placed before anything is rendered:

| Finding | Where it goes |
| --- | --- |
| a line on the diff | inline comment on that line |
| a range within one hunk of the diff | multi-line inline comment on the range |
| a range across hunks | inline comment on its last line; the suggestion is shown as plain code naming the lines |
| a file as a whole (`line` 0) | body section "Files" |
| no file (cross-cutting) | body section "General" |
| a line not in the diff, or a file without a patch | body section "Outside the diff", shown as `path:line` |
| below `inline_min_severity`, or over `max_inline_comments` | a collapsed section at the end of the body |

Inline comments are ordered by severity, then path and line; when there are more than
`max_inline_comments`, the least severe go to the collapsed section. A suggestion becomes an
applicable suggestion block only on an inline comment whose range the diff accepts, when it was
not shortened to the length limit (a shortened block would delete code when applied) and when
none of its lines could end a code block; otherwise it is shown as plain code. If the forge still
refuses an inline comment, the review is posted without it and the comment is listed in the body
under "Could not be placed on a line:". The run step's preview shows what was really posted.

`comment_template` and `summary_template` (inputs of `review.post`) are plain text with
`{{name}}` placeholders of their own; they are not workflow templates, and the server fills them
after it made every value safe. A value is never expanded again. Placeholders for a finding
(inline or in the body): `{{severity}}`, `{{title}}`, `{{body}}`, `{{suggestion}}` (the
suggestion block or plain code block, empty when there is none), `{{path}}` (code span) and
`{{lines}}` (`line 7` or `lines 3-5`). Placeholders for the body: `{{sha}}`, `{{summary}}`,
`{{verdict_note}}` (the note when a requested change is posted as a comment), `{{stats}}` (one
line with the count per severity) and `{{findings}}` (the General, Files, Outside the diff and
collapsed sections). The defaults are:

```text
**{{severity}}: {{title}}**

{{body}}

{{suggestion}}
```

```text
**OakAssistant review** of {{sha}} · {{stats}}

{{summary}}

{{verdict_note}}

{{findings}}
```

`{{suggestion}}` and `{{findings}}` must stand on a line of their own, and a template that leaves
one of them out gets it appended, so a template cannot hide what the reviewer found. Lines left
empty by an empty placeholder disappear. Unknown placeholders, an unclosed `{{` and the App's
marker text (`<!-- oakassistant:`) are refused when the workflow is saved. In the body, findings
are preceded by their location unless the comment template uses `{{path}}`. The hidden marker
and the size limit are applied after the template.

### Fix issue

Three templates hand an issue to the assistant while a maintainer stays in charge of what lands.
They start the same way (the assistant account assigned to an open issue, or `/oak fix`) and differ
in the steps they hold:

- `plan-fix` (Plan a fix) ends after the plan: steps 1 and 2 below, with no approval and no
  writing. It never writes code.
- `fix-with-approval` (Fix with approval) goes through all five steps.
- `fix-now` (Fix right away) skips the approval in step 2 and builds right away, as an automatic
  run under the caps for automatic runs.

To move from one to another, start a new workflow from the other template. There is no setting
that turns the build on.

1. Assign the assistant account to the issue, or comment `/oak fix` (with a note if you want to
   steer it). The `fix.plan` step writes a plan and `fix.post_plan` posts it as one comment.
2. In `fix-with-approval`, the run waits for an approval: a thumbs-up on the plan comment, given after its
   current text, or `/oak approve`. `/oak fix <change>` while it waits writes a different plan (the
   previous plan and the change go into the prompt) and posts the comment again, which makes older
   thumbs-ups void. `/oak stop` ends the run. A `/oak fix <note>` that arrives while a plan is still
   being written is kept and revises it once it is posted. A plan revised 20 times without an
   approval ends the run without building (outcome `not_approved`). In `plan-fix`, `/oak fix
   <change>` revises the plan the same way.
3. `fix.implement` writes the change with the edit tools, and `forge.open_pull` commits it to
   `oakassistant/issue-<n>` and opens a draft pull request that closes the issue (in `fix-with-approval`
   asking whoever approved to review).
4. Review as usual. `fix.answer_feedback` answers feedback from approvers: each item gets a fix commit
   and a thumbs-up, or a reply of two sentences at most when the bot disagrees or cannot tell.
   `/oak fix <change>` on the pull request works too. `fix.push_and_reply` commits and answers.
5. Merging or closing the pull request ends the run. After `max_rounds` (5, an input of
   `fix.hand_over`) published rounds the bot says so once and leaves the rest to people.

The plan comment is the one place to look: `fix.post_status` writes its last line, which says
where the run stands (waiting for approval, working, the pull request, or why it stopped and
how to retry). The status steps in the template's `finally` block work the line out from how the
run ended, so it stays right if you change the steps. A retry after a closed pull request uses a new branch
(`oakassistant/issue-<n>-2`), never the old one. A plan that is neither approved nor revised for
`plan_expiry_days` (14) is dropped: in `fix-with-approval` the run ends as expired, in `plan-fix` (which
waits 14 days for a revision) it ends as done.

Only people with write access can steer a run, narrowed by the `approvers` setting (`from` on
the matchers of the commands, the approval, the stop and the feedback): empty means everyone with
write access. A workflow that listens to `issue.assigned_to_assistant` on a repository must be
the only enabled one there, so enable one of the three per repository. The plan comment is one
comment that is edited in place (in `fix-with-approval`; the last line differs in the others):

```text
**OakAssistant plan**

Reject expired tokens in the session check instead of treating them as anonymous.

1. `auth/session.go`: return ErrExpired when the token's expiry is in the past
2. `auth/session_test.go`: add a case for an expired token

**Open question:** Should an expired token also be revoked on the server?

👍 to start · `/oak fix <change>` to revise · `/oak stop` to cancel
```

The pull request description:

```text
Closes #12

Expired session tokens are now rejected with ErrExpired.

- Session.Check returns ErrExpired before the signature is verified
- Adds a test for an expired token

Tested: `go test ./...` passed

`/oak fix <change>` or a review to ask for changes · `/oak stop` to end
```

Tests run only where the repository has [reproduction](#reproduction-mode) switched on with a
test command; otherwise the description says "Not run: no test command configured". The line
follows what the runner really did, not what the model claims. The title is a Conventional
Commit subject and the commit message refers to the issue.

## Writing a workflow

A definition is YAML (or the same structure as JSON). The server checks it when you save it, or
earlier with `POST /admin/v1/workflows/validate`, and answers every problem with a path such as
`steps[2].with.title` and a sentence that says what to do. An unknown step type, input or step id
names the closest one. The canonical form is JSON with every default filled in; the YAML export
decodes to the same definition.

### A first example

```yaml
# Asks for what a bug report lacks, once per issue. A maintainer can ask again
# with "/oak needinfo".
name: Ask for missing information
description: Comments with what a bug report is missing and adds the needs-info label.
triggers:
  - repository:                              # the one trigger for events in code repositories
      repositories: [github:oakestra/oakestra]   # connection:owner/name
      events:
        - event: issue.opened
        - command: needinfo                  # "/oak needinfo" on an issue
          on: issue
          once_per: event                    # every command runs, not once per issue
once_per: item                               # item, head or event
if_running: skip                             # skip, replace or allow
if:
  all:
    - field: item.by_assistant               # free checks come first
      is: false
    - field: item.labels
      contains: bug
    - ask: Is information missing that is needed to reproduce this bug, such as steps or a version?
steps:
  - id: check
    uses: agent.run
    with:
      tools: read                            # the model reads the default branch, nothing more
      context: [item, item.comments]
      prompt: |
        List what is missing from this bug report. Write one friendly sentence that asks for it.
      output:                                # at most 20 fields
        missing: list<string>
        question: string
  - id: comment
    uses: forge.comment
    with:
      body: "{{ steps.check.output.question }}"
      marker: needinfo                       # one comment, edited in place
  - id: label
    uses: forge.add_labels
    with:
      labels: [needs-info]                   # only added when the repository has it
```

The pieces, in the order a run goes through them:

1. A **trigger** matches an event or a command: a repository trigger on the events it lists for
   the repositories it names. A run starts when it matches and the dedupe key is new.
2. The **condition** (`if`) decides whether the run goes on. A run it stops is stored as
   skipped.
3. The **steps** run in order. A step may have its own `if`: a step whose condition is false
   is skipped, and so is a step that needs an output of a skipped step.
4. **finally** steps run when the run ended.

### Settings of a workflow

A `settings` block at the top holds the workflow's fixed values: what two or more places share
(the approvers of a fix, the paths it never writes) or what the author must fill in (the repository
and chat of the alert and report templates). A setting is only a value, so it cannot turn a step on
or off: to change what a workflow does, add or delete a step or an event. In the designer you edit a setting in the step that uses it. Settings
that several steps use are in the workflow panel, which shows when nothing is selected. Saving a
changed value makes a new version, and a run keeps the settings of the version it started with.

```yaml
name: Ask for missing information
settings:
  maintainers: [alice, bob]              # short form: the value alone, its type follows from it
  label:
    value: needs-info                    # long form: value, type and what the designer shows
    type: label
    label: Label to add                  # shown next to the field
    group: Labels
  extra_labels:
    value: [question]
    type: labels
    max_items: 5
  wait_days:
    value: 7
    type: integer
    min: 1
    max: 30
    help: Days to wait for an answer before the run ends.
triggers:
  - repository:
      repositories: [github:oakestra/oakestra]
      events:
        - event: issue.opened
        - command: needinfo
          on: issue
          from: ["{{ settings.maintainers }}"]   # the list is spliced in
          once_per: event
once_per: item
if:
  not:
    field: item.labels
    contains: "{{ settings.label }}"             # a field compared with the setting's value
steps:
  - id: ask
    uses: forge.comment
    with:
      body: "Could you add steps to reproduce this? I will check back in {{ settings.wait_days }} days."
      marker: needinfo
  - id: label
    uses: forge.add_labels
    with:
      labels: ["{{ settings.label }}", "{{ settings.extra_labels }}"]
  - id: answer
    wait:
      for:
        answered:
          - command: needinfo
            from: ["{{ settings.maintainers }}"]
      timeout: "{{ settings.wait_days }}d"
```

- **Names and types.** A name is lower-case letters, digits and `_`, at most 40 characters, and
  a workflow has at most 50 settings. The short form is the value alone: `true` or `false` is a
  `boolean`, a number a `number`, text a `text` (a `longtext` when it has a line break) and a list
  of text a `list`. The long form is a mapping with `value` and `type` (inferred when left out),
  and optionally `label` (100 characters), `help` (1000), `group` (60), `min` and `max`
  (numbers), `max_length`, `max_items` and `options` (a `choice`: 1 to 20 entries of `value` and
  `label`). A `map` is always long form. Unknown keys are refused.

  | Type | Value | Bounds |
  | --- | --- | --- |
  | `boolean` | `true` or `false` | |
  | `number`, `integer` | a number, a whole number | `min`, `max` |
  | `text` | one line | 1000 characters |
  | `longtext` | text over several lines | 16000 characters |
  | `choice` | one of the `options` values | |
  | `label` | one label name, empty for none | 100 characters |
  | `labels` | a list of label names | 100 entries of 100 characters |
  | `list` | a list of lines, such as path prefixes | 100 entries of 500 characters |
  | `logins` | a list of logins | 50 entries |
  | `map` | names to text, such as a rule per label | 100 entries of 16000 characters |

  `max_length` and `max_items` can only tighten what the type allows.
- **Using a setting.** `"{{ settings.x }}"` as a whole input takes the value with its type (a
  number stays a number, a list a list); inside text it becomes text, for scalar settings only. A
  list setting placed as one element of a list is spliced in, in an input and in `from`
  (`labels: ["triage", "{{ settings.extra }}"]`). A wait's `timeout` may be
  `"{{ settings.days }}d"`. A condition may use settings in `is`, `in` and `contains`, as the value
  a field is compared with.
- **No conditions on a setting.** A condition on a setting itself (`field: settings.x`), and an
  `if` on a trigger or on an event or command of a repository trigger (it could only look at
  settings), are refused. Delete the step or the event instead.
- **Constants.** `workflow.Expand` puts every value in place once, before the definition is
  checked or run, so nothing an issue, a pull request, a comment or a model says can reach or
  change a setting. The checks judge the result: a setting cannot carry what a literal input would
  refuse (an invalid label, a private repository feeding a public one), and the problem points at
  `settings.<name>.value`. A value that holds `{{` is refused wherever it would become a template;
  the inputs that are taken as written (`comment_template`, `summary_template`, `instructions` and
  `label_instructions`) accept it.
- **Storage.** The definition is stored, exported and returned as written, with the settings and
  their references. A setting nothing refers to is a warning when you save, not a problem.

### Triggers

A trigger is exactly one of `repository` or `event`. In the designer they are trigger nodes:
Repository, Webhook, Schedule and Form (`GET /admin/v1/workflow-catalog` lists them as `triggers`).

```yaml
triggers:
  - repository:
      repositories: [github:oakestra/oakestra]   # connection:owner/name; empty in a draft or template
      events:                                    # at least one
        - event: issue.opened
        - command: triage                        # "/oak triage"
          on: issue
          once_per: event
        - event: pull.opened
```

A **repository trigger** names the repositories it listens to and, under `events`, the matchers
that start a run: an `event: <name>` or a `command: <name>`, one of the two, each with its own
`on`, `from`, `by` and `once_per`. It may carry an `id` next to `repository`. A workflow may have several repository triggers, for other repositories or
other events. A trigger starts runs only on the repositories it names itself: saving resolves
each reference to the repository's id, so renaming an account later changes nothing. Naming no
repository is fine in a draft or a template, not in a workflow that is switched on. Any other
trigger names an event without an item (webhook, schedule, form), like `- {id: alert, event:
webhook.received}`, and cannot name a command or an event with an item; a repository trigger and
those cannot be mixed in one workflow. Events:

| Event | Meaning |
| --- | --- |
| `issue.opened`, `issue.reopened`, `issue.closed` | an issue was opened, reopened or closed |
| `issue.updated` | an issue was edited, labeled or changed in a way no other event covers |
| `issue.assigned_to_assistant` | the assistant's account or handle was assigned to an issue; the forge does not say by whom |
| `pull.opened`, `pull.reopened`, `pull.closed` | a pull request was opened, reopened, closed or merged (`item.merged` tells which) |
| `pull.head_changed` | a pull request got new commits or was force-pushed |
| `pull.ready_for_review` | a draft pull request was marked ready |
| `pull.review_requested` | the assistant's handle was asked to review a pull request; the forge does not say by whom |
| `pull.updated` | a pull request changed in a way no other event covers |
| `comment.created` | someone other than the assistant commented on an issue or pull request |
| `workflow.started` | another workflow's `workflow.start` step started this one on its item (listed under Other workflows) |
| `comment.thumbs_up`, `pull.feedback` | found by watching, so only in a wait (see below) |

`GET /admin/v1/workflow-catalog` lists them with the forge event each one comes from.

The designer groups the events of a repository trigger as Issues, Pull requests, Comments and Other
workflows, and comment commands are added there too.

- `on: issue` or `on: pull` narrows a command or a `comment.created` to one kind of item.
- `from: [login, ...]` narrows who may cause an event or command (at most 50 logins). It applies
  only to events that say who caused them, and it never widens the write access that commands,
  reactions and feedback need anyway.
- `by: item_author` on a `comment.created`, in a trigger or a wait, takes only comments of whoever
  opened the issue or pull request, for example to wait for a reporter's answer. They need no write
  access. It cannot be combined with a command or `of`.
- `once_per` is the dedupe key of the run: `item` (one run per issue or pull request, ever),
  `head` (one per head commit, pull requests only) or `event` (one per event, so every
  command runs). The workflow-level value is the default (`item`) and an event or command of a
  repository trigger may override it. Without `once_per: event` a command works only
  once per item; the designer sets it, and saving warns when it is missing. `once_per`, `if_running`
  and `cancel_on` stay at the top of the workflow. The same key never yields two runs. A failed,
  cancelled or skipped run under a key runs again only by a command, a retry, or an event that asks
  for it again (a review request).
- `if_running: skip` (the default) refuses a second live run on the same item. `replace`
  lets a command cancel the live automatic run of the item and take its place; an automatic
  trigger never replaces a run a person started. `allow` starts another run beside the live ones;
  it is the default of a workflow without an item (see below).
- `cancel_on` ends a live run as cancelled when one of its cases matches, wherever the run is:
  `cancel_on: {stopped: [{command: stop}]}`. The case's name becomes `run.outcome`.

#### Triggers without an item: webhook, schedule, form

Three more events start a workflow from outside the forge. Their runs have **no repository and
no item**: a workflow's triggers are either all repository triggers or all of these, and
such a workflow has no repository trigger, no `cancel_on`, wait cases need `of` (except
`dashboard.answered`), and every step that needs a
repository names it in its `repository` input (an `agent.run` with `workspace: none` needs none).
`item.*` does not exist there; `event.*` holds what the trigger brings. `once_per` is `event`
and `if_running` defaults to `allow` (runs go side by side; `skip` and `replace` still work).

| Event | Inputs (`with`) | `event.*` |
| --- | --- | --- |
| `webhook.received` | none; the trigger needs an `id` | `body` (the JSON body, data from outside), `received_at`, `delivery` |
| `schedule.due` | `cron` (five fields), `timezone` (default `UTC`) | `scheduled_at` |
| `manual.started` | `fields`: the form | `inputs.<field>` (typed as declared), `by` |

```yaml
name: Alert summary
triggers:
  - {id: alerts, event: webhook.received}
steps:
  - uses: agent.run
    with:
      workspace: none
      prompt: "Summarize this alert for the on-call team: {{ event.body.alert }}"
      output: {summary: string}
```

- **Webhook.** The workflow page shows the trigger's address, `POST <OAS_WEBHOOK_URL or
  OAS_PUBLIC_URL>/hooks/<id>`, on the public listener. It accepts nothing until an admin sets its
  secret (`PUT /admin/v1/workflows/{id}/triggers/{key}/secret`, at least 24 characters; stored
  encrypted, never shown again). A caller sends the secret as `Authorization: Bearer <secret>` or
  signs the raw body as GitHub does (`X-Hub-Signature-256: sha256=<HMAC>`). The body is JSON of at
  most 256 KiB, nested at most 32 deep. A delivery id (`X-GitHub-Delivery`, `Idempotency-Key` or
  `X-Delivery-ID`) makes a repeated delivery start nothing. Answers: 202 accepted (also for a
  repeat or a run the condition skipped), 401 wrong credential, 404 for an unknown, disabled or
  secret-less address alike, 405 for any method but POST, 413, 400, 429 with `Retry-After` over a
  rate limit or the cap, and 503 when the server cannot look the address up or start the run just
  now (the sender may retry).
  An edit that keeps the trigger's `id` keeps its address and secret.
- **Schedule.** Standard cron fields (minute, hour, day of month, month, day of week) in a named
  time zone; times must be at least 5 minutes apart over a whole year. Sunday is 0 or 7, and with both
  a day of month and a day of week the schedule fires when either matches. When the
  clocks change, a schedule with fixed hours runs an hour later if its hour is skipped and once if
  it repeats. After the server was down, the times it missed give one run. A disabled workflow never
  fires, and enabling it starts from the next time, not from the ones it missed. A time that started
  no run, because one was still in progress (`if_running: skip`), the cap was reached or the condition did
  not hold, leaves the reason on the trigger until the next start.
- **Form.** `fields` maps names to `{type, label?, description?, required?, default?, enum?, min?,
  max?, max_length?}` with type `text`, `longtext`, `choice` (with `enum`), `boolean`, `number`
  or `integer`. The workflow's run button sends `inputs`; a wrong value is refused per field.
  Another workflow's `workflow.call` step fills the same form, checked the same way; such a run
  has no `event.by`, and its `event.inputs` are untrusted text like any templated value.
- `event.body` is **data from outside**: a step input that takes text, a number or a boolean may
  use it (a number or boolean must be one at run time, else the step fails), but
  never a login, label, branch, repository, issue, pull request, command or a value from a fixed
  list. It is fenced for agents and defused in comments like any untrusted text.
- Automatic runs from webhooks and schedules are capped by `max_auto_runs_per_workflow` (running
  runs of the workflow); runs from the form, an admin's run and dry runs are not. A dry run of a
  webhook or schedule workflow takes a sample `body`.
- Retry, cancel, dry runs and finally work as for any run; a backfill and a run on an issue are
  refused, and `workflow.start` cannot start or be used in such a workflow. `workflow.call` can:
  it starts a workflow through its form from any run, with or without an item.

### Conditions

```yaml
if:
  all:                                  # all, any and not combine conditions
    - field: item.state
      is: open
    - any:
        - field: item.labels
          contains: bug
        - field: item.author
          in: [alice, bob]
    - not:
        field: item.assignees
        exists: true
    - ask: Does this change how users configure the addon?   # a question for a model
      threshold: 0.8                                         # default 0.7
```

A field check is `field: <path>` and exactly one of `is`, `in` (a list), `contains`, `exists`,
`gt`, `gte`, `lt` or `lte`. Text compares without regard to case. A missing value only
satisfies `exists: false`, and so does an empty list: `item.assignees` exists only when somebody is
assigned. The paths are the ones templates use (below), and the server rejects a
field that does not exist, naming the ones that do. The value is written out or a setting; it cannot
be a template that reads the run. Data from outside (a webhook's body, an API's answer) compares with
text, numbers and booleans, and only a value of the same type matches: the text `"5"` is not the
number `5`.

`item` stays as it was when the run started. Saving warns about a condition on its state, labels,
draft, merged or assignees after a wait or a delay: read the item again with
[`forge.get_item`](#forgeget_item), or end the run on closing with `cancel_on`.

Conditions hold for manual runs and dry runs too. Their `event.name` is `manual`, so a condition
that asks whether a person wanted the run lists it next to `comment.created`, as the built-in
templates do.

Field checks are free and settle first. An `ask` goes to the decision model only when the free
checks cannot decide, in order, and stops as soon as the result is known. It is allowed only in
the workflow's own `if` (not in a step's `if`), at most 5 per workflow, each at most 500
characters, and the question must be written out. The item (title, author, labels, changed paths
of a pull request, body, at most 32 KiB) goes to the model fenced as untrusted data; the question
is the only instruction. The decision model answers first, as one yes/no question; the language
model answers at temperature 0 when there is no decision model or it does not answer. A
probability of yes of `threshold` or more is a yes. The answer, the probability, the reason and
the model that gave it are stored on the run before anything acts on it, and each question is
asked once per run. When neither model answers, the run fails with a sentence you can read on
the run, and a retry asks again.

### Templates and references

`{{ path }}` is a plain lookup: no expressions, filters or functions. An input that is exactly
one template takes the value with its type (an object, a list, a number); templates inside text
become text, and only scalar values may be placed there. A text with `{{` must be a valid
template. A few inputs are used as written (the review layouts, which have placeholders of their
own, and `instructions`). `settings.<name>` reads a [setting](#settings-of-a-workflow).

| Path | What it is |
| --- | --- |
| `item` | the issue or pull request the run is about, as it was when the run started: `kind`, `number`, `title`, `body`, `url`, `state`, `author`, `by_assistant`, `labels`, `assignees`, `repository`, and on pull requests also `draft`, `merged`, `fork`, `head_sha`, `head_ref`, `base_ref` |
| `event` | what started the run (or ended a wait): `name`, `author`, `item`, `comment` (`id`, `url`, `body`, `author`), `command` (`name`, `args`, `note`: everything after the name to the end of the comment) and, for `pull.feedback`, `feedback` |
| `steps.<id>` | a step's record: `state` (done, skipped, failed), `outcome` where the step has one, and its outputs. A step reads only steps before it, and after a repeat its steps read as their last iteration |
| `loop.index`, `loop.previous.<id>` | inside a repeat: the iteration (from 0) and a step of the previous iteration |
| `run` | in every step: `id` and `url` (the link to the run's page, missing while `OAS_DASHBOARD_URL` is not set); only in `finally` also `state`, `outcome`, `reason`, `step` (the id of the step that ended the run), `uses` (that step's type, such as `fix.plan`, so a finally step can tell where the run stood without knowing the ids an author gave the steps) and `event` |

A reference to a missing value skips the step that needs it (and so on down the chain) when the
input is required; an optional input falls back to its default or stays unset. A message with
`{{ run.url }}` is skipped while the server has no `OAS_DASHBOARD_URL`.

Below data from outside a path may use any key of letters, digits, `_` and `-`, and a number for an
element of a list: `event.body.alerts.0.labels.severity`. Keys with dots, slashes or spaces cannot be
reached, and a path the data does not have is a missing value. Inside text, name a field; a list or
an object cannot be placed there. A templated value outside an input's fixed list or bounds fails the
step.

### Steps, wait, delay, repeat, end and finally

A step is exactly one of `uses` (a step type with its inputs under `with`), `wait`, `delay`, `repeat`,
`end`, `branch` or `parallel`. `wait`, `delay`, `repeat` and `end` need an `id`. Ids are lower-case letters, digits and `_`, at most 64.
`on_failure: continue` on a step type step lets the run go on when it fails: its outputs are
missing, so the steps that need them are skipped. Without it a failure fails the run.

```yaml
# Asks which version someone runs, up to three times a week apart, until a
# maintainer says the question is answered or the issue is closed.
name: Ask for the version
description: Asks for the version up to three times and gives up politely.
triggers:
  - repository:
      repositories: [github:oakestra/oakestra]
      events:
        - command: version
          on: issue
          once_per: event
if_running: skip
cancel_on:
  stopped:
    - command: stop
steps:
  - id: asking
    repeat:
      max: 3                            # 1 to 100
      until:
        field: steps.reply.outcome
        in: [answered, closed]
      steps:
        - id: ask
          uses: forge.comment
          with:
            body: Which version of Oakestra do you run? A maintainer can close this with `/oak answered`.
            marker: ask_version
        - id: reply
          wait:
            for:                        # the first case that matches wins
              answered:
                - command: answered
              closed:
                - event: issue.closed
            timeout: 7d                 # 1m to 365d, written as 30m, 12h or 14d
            on_timeout: continue        # end (the default) cancels the run with outcome timeout
  - id: closed
    if:
      field: steps.reply.outcome
      is: closed
    end:                                # stops the run on purpose
      state: done                       # done, failed or cancelled
      outcome: closed_early
      reason: The issue was closed.
  - id: give_up
    if:
      field: steps.reply.outcome
      is: timeout
    uses: forge.comment
    with:
      body: Nobody answered, so this is closed from our side for now.
      marker: give_up
finally:
  - uses: forge.comment
    if:
      field: run.outcome
      is: stopped
    with:
      body: "Stopped by {{ run.event.author }}."
      marker: version_stopped
```

- **wait** parks the run until one of its cases matches. The case's name becomes
  `steps.<id>.outcome` and the matching event `steps.<id>.event`. The timeout is required. When
  it passes, `on_timeout: end` (the default) ends the run as cancelled with `run.outcome` set to
  `timeout` and `run.step` to the wait's id, and `continue` goes on with outcome `timeout`. A
  matcher is about the run's item, or, with `of: <step id>`, about the comment or pull request an
  earlier step posted or opened (how the fix workflows wait for a thumbs-up on their plan or for
  feedback on their pull request). `comment.thumbs_up` and `pull.feedback` are only found by
  watching: the server looks for them after each poll, and only in a wait, always with `of`.
  `early: true` on a command lets it count when it arrived while the run was busy before the
  wait opened; it is kept for the run and used once. Never put it on an approval. A wait also
  ends when its pull request was merged or closed while the run was busy. Two waits on one comment
  need the thumbs-ups of two people. A wait on a thumbs-up whose comment was deleted ends the run
  quietly. A case on `{event: dashboard.answered}`
  is a button an admin presses on the run's page, in workflows with or without an item, without
  `of` or `from`; an optional `message` (at most 1000 characters, templates allowed) is shown above
  the buttons as plain text, and the event has `by` (the admin) and `note` (their optional note,
  text that is fenced for agents and defused in comments like any other):

  ```yaml
  - id: approve
    wait:
      message: "Open an issue titled: {{ steps.draft.output.title }}"
      timeout: 2d
      for:
        approved: [{event: dashboard.answered}]
        rejected: [{event: dashboard.answered}]
  ```
- **delay** pauses the run for a fixed time: `- {id: cool_down, delay: 2h}` (a whole number of
  `m`, `h` or `d`, 1m to 365d; a setting works as `"{{ settings.hours }}h"`). Its outcome is
  `elapsed`. The run stays `running` while it pauses, so it keeps counting against the caps for
  automatic runs, and a cancel or a `cancel_on` case ends it. Not in `finally` or a parallel lane.
- **repeat** runs its steps at most `max` times, until its `until` condition holds after an
  iteration. Its outcome is `until` or `max`. It may nest three deep. `cancel_on` on a repeat
  cancels the run only while it is inside it (the fix templates: closing the issue while it plans).
- **end** ends the run as `done`, `failed` or `cancelled`, with an `outcome` (a name, used as
  `run.outcome`) and a `reason` (a sentence people read, at most 1000 characters; templates are
  allowed). This is how a step's verdict stops a workflow: a step type declares outcomes
  (`fix.plan`: `planned` or `cannot_plan`) and an `end` step with an `if` acts on it.
- **branch** takes the first of its `cases` whose `if` holds, else its `else` steps, else nothing:

  ```yaml
  - id: route
    branch:
      cases:                            # 1 to 10, names like ids; "else" is reserved
        - name: bug
          if: {field: steps.triage.type, is: bug}
          steps:
            - uses: forge.add_labels
              with: {labels: [bug]}
        - name: question
          if: {field: steps.triage.type, is: question}
          steps: []                     # an arm may be empty
      else:
        - uses: forge.comment
          with: {body: Thanks, we will look at it., marker: thanks}
  ```

  The arm is decided once and stored before any of its steps starts: `steps.route.outcome` is the
  case's name, `else`, or empty when nothing matched, and a restart or a retry never takes
  another arm (unless the branch itself failed because its cases could not be checked). Steps of
  the arms not taken show as skipped. Arms may hold waits, repeats, ends and further branches; an
  arm cannot read the steps of a sibling arm. Inside a repeat each iteration decides again.
- **parallel** runs 2 to 5 `lanes` side by side, each in order, and goes on when every lane
  finished:

  ```yaml
  - id: both
    parallel:
      lanes:
        - name: review
          steps:
            - id: check
              uses: agent.run
              with: {prompt: Check the docs for this change., output: {verdict: string}}
        - name: tell
          steps:
            - uses: notify.send
              with: {integration: team-chat, text: "Checking {{ item.url }}"}
  - uses: forge.comment
    with: {body: "Docs: {{ steps.check.output.verdict }}", marker: docs}
  ```

  A lane waiting for a long job never holds up the other. A lane may hold repeats and branches but
  no `wait`, `end` or `parallel` at any depth, cannot read another lane's steps, and two lanes
  cannot write the same comment marker; the steps after the parallel read every lane. A step that
  fails in a lane ends the run and stops the other lanes' jobs, unless it has
  `on_failure: continue`; retrying the run runs the failed lane again and keeps what the others did.
- **finally** runs after the run ended as done, failed or cancelled (not after a skipped run),
  also after a person cancelled it. It holds step types, branches and parallels, and `run` holds
  the end state. A
  failing finally step is recorded and changes nothing.
- **workflow.start** starts another workflow on the same item (the target needs the
  `workflow.started` trigger). A run started this way cannot start another. A target without an
  item (a webhook, schedule or form workflow) is refused when saving.
- **workflow.call** starts another workflow through its form (a `manual.started` trigger) and
  hands it values, from any run, so several workflows can share one, such as a "tell the team"
  flow. It does not wait for that run:

  ```yaml
  - id: tell
    uses: workflow.call
    with:
      workflow: Tell the team
      inputs: {title: "{{ event.body.title }}", urgent: true}
  ```

  A save is refused when the target does not exist or has no form, when an input names no field,
  a required field is missing, a written-out value does not fit its field, or data from outside
  would fill a choice. A run that reads a private repository may not hand values to a workflow
  that writes to a public one without `allow_private_to_public` (checked on save and again when
  the step runs), and a target that sends to a service is a warning. Neither `workflow.start`
  nor `workflow.call` runs in a run another workflow started: they are skipped, so workflows
  never chain or loop. The started run is automatic, and capped by `max_auto_runs_per_workflow`,
  when the calling run is; a target that changed since the save fails the step with a sentence.

### Step types

Step types are of two kinds. **Agent** steps run a model in a job container on a worker node,
over a checkout, and park the run until the job ends. **Action** steps run on the server.
Only actions write to the forge, and only the server holds a write token. Every step type below
is in `GET /admin/v1/workflow-catalog`. Inputs marked "written out" must be literal text in the
definition (or a [setting](#settings-of-a-workflow), which is a constant the author wrote): where a
step writes, whom it assigns and what the model is told as trusted text never comes from a
template that reads an issue, a pull request or a model's answer. `instructions`,
`label_instructions`, `comment_template` and `summary_template` are taken exactly as written, so
a `{{` in them is plain text (or, in the two layouts, the review's own placeholders).

The types of values: `string`, `integer`, `number`, `boolean`, `list<...>`, `map<...>`, `login`,
`repository` (`connection:owner/name`), `item`, `issue`, `pull`, `comment`, `branch`,
`changes` (the files an editing agent changed), `event` and the results of a step type (`review`,
`triage`, `triage_draft`, `enrichment`, `fix_plan`, `fix_replies`). A value is checked when the workflow is
saved: text, for example, never becomes a login or a branch, so a model cannot choose whom to
assign or where to push.

The agent steps `review.run`, `triage.run`, `enrich.run`, `fix.plan`, `fix.implement` and `fix.answer_feedback` also
take a `prompt`, the model's task, which the designer fills with the built-in text. Your text
replaces only that task: the fenced data, the rules the server relies on and the result format are
added whatever it says, and values placed into it with templates are untrusted data, fenced apart
from it. At most 16000 characters. The tables below leave it out.

##### `agent.run`

Gives the model a task you write. It works in a checkout of a repository's default branch or, with
`workspace: none`, without a repository. When a later step posts the output, mentions in it notify
nobody.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `workspace` | `string` | `"repository"` | repository checks out a repository's default branch head for the model to work in; none checks nothing out, so the model works on the prompt alone with no tool but finish (a workflow started by a webhook, a schedule or a form needs no repository for it). Written out. One of `repository`, `none`. |
| `repository` | `repository` |  | The repository to check out, as connection:owner/name; the run's repository when left out. The runner gets a read-only clone token for this repository alone, and its changes can only be committed there. Written out. |
| `tools` | `string` | `"read"` | read gives read-only tools; run adds commands without network where the checked-out repository has reproduction on; edit lets the model change files, which become the changes output; edit_run is edit with commands. The server grants what the checked-out repository allows and never more. Written out. One of `read`, `run`, `edit`, `edit_run`. |
| `context` | `list<string>` | `["item"]` | What the server fetches about the run's item and shows the model, fenced as untrusted: item (title, description, author, labels), item.diff (a pull request's changed files and patches) and item.comments. Each is capped, and the prompt says what was cut. Written out. One of `item`, `item.diff`, `item.comments`. At most 3 entries. |
| `repository_labels` | `boolean` | `false` | Also shows the model the names and descriptions of the labels the step's repository has, fenced as untrusted, so it can pick from them for a step that adds labels. Needs a runner image as new as the server. Written out. |
| `prompt` | `string` |  | The task. Only the text written here reads as instructions; values placed into it with templates are untrusted data, fenced apart from it. Required. At most 16000 characters. |
| `output` | `schema` | `{}` | The fields the model must return, at most 20, each mapped to string, integer, number, boolean or list<string>. Text is at most 8000 characters, a list at most 50 entries of 500. Written out. |

Outputs: `output` (any); `changes` (changes).

##### `review.run`

Reviews the run's pull request at its head commit with read-only tools.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `instructions` | `string` | `""` | The admins' guidance for the review, shown to the model as trusted text after whichever task prompt holds. Written out. At most 4000 characters. |
| `request_changes` | `boolean` | `false` | Tells the model that a request_changes verdict blocks the merge; off, it is told the verdict is posted as a comment. Set it as review.post's request_changes is. |

Outputs: `result` (review); `verdict` (string); `findings` (integer).

##### `review.post`

Posts a review on the run's pull request: one per head commit, never an approval.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `review` | `review` |  | The review step's result. Required. |
| `request_changes` | `boolean` | `false` | Lets the review request changes when the model says so; off, it always comments. |
| `inline_min_severity` | `string` | `"minor"` | The least severe finding still placed on a line; less severe ones go to a collapsed section. One of `critical`, `major`, `minor`, `nit`. |
| `max_inline_comments` | `integer` | `15` | The most findings placed on lines, the most severe kept. 0 to 25. |
| `comment_template` | `string` | `""` | Layout of one finding with the review's own {{name}} placeholders; empty for the built-in one. Written out. At most 2000 characters. |
| `summary_template` | `string` | `""` | Layout of the review body with the review's own {{name}} placeholders; empty for the built-in one. Written out. At most 4000 characters. |

Outputs: `url` (string); `posted` (boolean).

##### `triage.run`

Works out an issue's type, labels from the repository's own, likely duplicates and an assignee.
Writes nothing: the steps after it do.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `label_allowlist` | `list<string>` | `[]` | Only these labels may be chosen; empty for every label. Not together with label_denylist. Written out. At most 100 characters; at most 100 entries. |
| `label_denylist` | `list<string>` | `[]` | Labels that are never chosen. Written out. At most 100 characters; at most 100 entries. |
| `max_labels` | `integer` | `3` | The most labels per issue. 0 to 10. |
| `min_confidence` | `number` | `0.7` | The confidence the triage needs before it offers labels, an assignee and an issue type. 0 to 1. |
| `depth` | `string` | `"fast"` | fast lets the decision model triage alone when there is one and the prompt is the built-in one; thorough always reads the code. Written out. One of `fast`, `thorough`. |
| `label_instructions` | `map<string>` | `{}` | The admins' rule for when a label applies, by label name. Written out. At most 500 characters; at most 100 entries. |
| `needs_info_label` | `string` | `""` | A label offered for bugs whose report lacks information; empty for none. Written out. At most 100 characters. |

Outputs: `result` (triage); `type` (string); `confidence` (number); `labels` (list<string>); `assignee` (login); `issue_type` (string); `draft` (triage_draft).

##### `triage.post`

Posts or updates the issue's triage comment. It says a label, the assignee or the issue type is set
only when the issue shows it, so put it after the steps that set them.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `draft` | `triage_draft` |  | The triage step's draft. Required. |
| `when` | `string` | `"always"` | always posts the comment; when_needed only when it says something the issue does not show (possible duplicates, missing information, labels not on the issue) or the issue shows nothing of the triage. Written out. One of `always`, `when_needed`. |

Outputs: `comment` (comment); `url` (string).

##### `enrich.run`

Restates a bug report, lists missing information, suspects files and commits and, with reproduction
on, tries to reproduce it.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `reproduced_label` | `string` | `"reproduced"` | The verdict_label after a reproduced verdict; empty for none. Written out. At most 100 characters. |
| `not_reproduced_label` | `string` | `"cannot-reproduce"` | The verdict_label after a not reproduced verdict; empty for none. Written out. At most 100 characters. |

Outputs: `result` (enrichment); `comment` (string); `verdict` (string); `verdict_label` (string); `severity` (string).

##### `fix.plan`

Writes a short plan for fixing the run's issue, or says why it cannot.

Outcomes: `planned`, `cannot_plan`.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `instructions` | `string` | `""` | The admins' guidance for the plan, shown to the model as trusted text after whichever task prompt holds. Written out. At most 4000 characters. |
| `note` | `string` |  | What the person who asked wrote after the command; templated values are untrusted data, fenced in the prompt. At most 8000 characters. |
| `change_request` | `string` |  | A change asked of the previous plan; templated values are untrusted data, fenced in the prompt. At most 8000 characters. |
| `previous_plan` | `fix_plan` |  | The plan to revise. Untrusted data: a model wrote it from the issue, so the prompt fences it. |
| `note_author` | `login` |  | Who wrote the note. |
| `change_request_author` | `login` |  | Who asked for the change. |
| `protected_paths` | `list<string>` | `[".github/"]` | Path prefixes the assistant never commits to. Written out. At most 200 characters; at most 50 entries. |
| `max_changed_files` | `integer` | `20` | The most files one change may touch. 1 to 100. |

Outputs: `plan` (fix_plan); `summary` (string); `reason` (string).

##### `fix.post_plan`

Upserts the plan comment, the one comment the assistant keeps on the issue; for outcome cannot_plan
it says why.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `plan` | `fix_plan` |  | The plan step's plan. Required. |
| `next` | `string` | `"plan_only"` | What the comment's last line says follows the plan: plan_only, it is only a plan for people to build; ask_approval, how to approve it; build, that the assistant builds it now. It is only wording: the workflow's steps decide what happens. Written out. One of `plan_only`, `ask_approval`, `build`. |

Outputs: `comment` (comment); `url` (string).

##### `fix.implement`

Changes the code on the default branch head as the plan says, with the edit tools.

Outcomes: `done`, `blocked`.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `plan` | `fix_plan` |  | The approved plan. Untrusted data: a model wrote it from the issue, so the prompt fences it. Required. |
| `instructions` | `string` | `""` | The admins' guidance for the code, shown to the model as trusted text after whichever task prompt holds. Written out. At most 4000 characters. |
| `protected_paths` | `list<string>` | `[".github/"]` | Path prefixes the assistant never commits to. Written out. At most 200 characters; at most 50 entries. |
| `max_changed_files` | `integer` | `20` | The most files one change may touch. 1 to 100. |
| `commands` | `string` | `"feedback"` | What the pull request description's last line says people can do: feedback, how to ask for changes and how to stop; stop, only how to stop; none, no such line. It is only wording: the workflow's steps decide what happens. Written out. One of `feedback`, `stop`, `none`. |

Outputs: `changes` (changes); `title` (string); `body` (string); `reason` (string).

##### `forge.open_pull`

Commits changes to a new branch of the assistant's own and opens a pull request against the default
branch. Never merges, never forces, never writes a branch it did not create.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `repository` | `repository` |  | Where to open it; the run's repository when left out. Changes are only ever committed to the repository their agent step checked out, so name the same one. Written out. |
| `changes` | `changes` |  | An editing agent's changes. Required. |
| `title` | `string` |  | The pull request's title. Required. At most 256 characters. |
| `body` | `string` | `""` | Its description. At most 65536 characters. |
| `issue` | `issue` |  | The issue it fixes: the branch is named after it and the description links it. Only an issue of the repository it opens the pull request in; otherwise the branch is named after the run. |
| `branch_prefix` | `string` | `"oakassistant/"` | Comes before issue-<number> in the branch name. Written out. At most 50 characters. |
| `draft` | `boolean` | `true` | Opens it as a draft. |
| `labels` | `list<string>` | `[]` | Labels to set where the repository has them. At most 100 characters; at most 20 entries. |
| `protected_paths` | `list<string>` | `[".github/"]` | Path prefixes the assistant never commits to. Written out. At most 200 characters; at most 50 entries. |
| `max_changed_files` | `integer` | `20` | The most files one change may touch. 1 to 100. |
| `reviewer` | `login` |  | Who to ask to review it, for example whoever approved the plan; no review is requested when it is left out. |

Outputs: `pull` (pull); `url` (string); `number` (integer); `branch` (branch).

##### `fix.answer_feedback`

Answers the unanswered review feedback on the assistant's pull request, changing code on its branch
where asked.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `pull` | `pull` |  | The pull request. Untrusted data in the prompt, like the feedback it fetches. Required. |
| `plan` | `fix_plan` |  | The plan it was built from. Untrusted data: a model wrote it from the issue, so the prompt fences it. |
| `request` | `event` |  | What started the round: a pull.feedback event (the items it counted) or a command that asked for a change, answered with the rest. Untrusted data: its text is fenced in the prompt. |
| `answered` | `list<string>` |  | Feedback items answered already: fix.push_and_reply's answered. At most 40 characters; at most 1000 entries. |
| `instructions` | `string` | `""` | The admins' guidance for the code, shown to the model as trusted text after whichever task prompt holds. Written out. At most 4000 characters. |
| `protected_paths` | `list<string>` | `[".github/"]` | Path prefixes the assistant never commits to. Written out. At most 200 characters; at most 50 entries. |
| `max_changed_files` | `integer` | `20` | The most files one change may touch. 1 to 100. |

Outputs: `changes` (changes); `replies` (fix_replies).

##### `fix.push_and_reply`

Commits changes to the pull request's branch and answers each feedback item; a branch that moved
meanwhile is left alone (outcome moved).

Outcomes: `pushed`, `nothing`, `moved`.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `pull` | `pull` |  | The pull request. Required. |
| `branch` | `branch` |  | The branch forge.open_pull claimed. Required. |
| `changes` | `changes` |  | The feedback step's changes. |
| `replies` | `fix_replies` |  | The feedback step's replies. Required. |
| `protected_paths` | `list<string>` | `[".github/"]` | Path prefixes the assistant never commits to. Written out. At most 200 characters; at most 50 entries. |
| `max_changed_files` | `integer` | `20` | The most files one change may touch. 1 to 100. |

Outputs: `commit` (string); `answered` (list<string>); `rounds` (integer).

##### `fix.hand_over`

Once rounds reached max_rounds, says once on the pull request that people take over from here and
notes it on the plan; below it writes nothing.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `pull` | `pull` |  | The pull request. Required. |
| `branch` | `branch` |  | Its branch, named in the comment. Required. |
| `rounds` | `integer` | `0` | The rounds of feedback published: fix.push_and_reply's rounds. 0 to 100. |
| `max_rounds` | `integer` | `5` | The rounds the assistant answers before it hands over. Written out. 0 to 20. |

Outputs: `handed` (boolean).

##### `fix.post_status`

Replaces the last line of the plan comment with where the run stands.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `status` | `string` |  | Which status line to write: building (no approval was needed), approved and opened while the run goes on; pull_ended once the pull request was merged or closed, read from the pull request; run_ended in finally, worked out from how the run ended (stopped, no plan, no pull request, expired, or nothing to add). Required. Written out. One of `building`, `approved`, `opened`, `pull_ended`, `run_ended`. |
| `by` | `login` |  | Who approved, for approved. |
| `pull` | `pull` |  | The run's pull request, when it has one. |
| `days` | `integer` | `14` | How long the plan waited for an approval, for an expired run. Written out. 1 to 90. |
| `posted` | `string` |  | The state of the step that posts the plan comment (steps.<id>.state). Once it ran, a status only edits that comment and never posts it again, so a comment somebody deleted stays deleted. |

##### `forge.comment`

Posts a comment. Mentions in it never notify anyone.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `on` | `item` |  | The issue or pull request to act on; the run's item when left out. |
| `body` | `string` |  | The text. Required. At most 65536 characters. |
| `marker` | `string` |  | Keeps one comment per marker on the item and edits it in place on later runs. Written out. At most 64 characters. |

Outputs: `comment` (comment); `url` (string).

##### `forge.add_labels`

Adds labels the repository has; unknown ones are dropped and named in the step's note. Never removes
a label.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `on` | `item` |  | The issue or pull request to act on; the run's item when left out. |
| `labels` | `list<string>` |  | The labels. Required. At most 100 characters; at most 20 entries. |

Outputs: `added` (list<string>).

##### `forge.assign`

Assigns assignable users to an issue or pull request; anyone else is dropped and named in the preview.
Never unassigns.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `on` | `item` |  | The issue or pull request to act on; the run's item when left out. |
| `assignees` | `list<login>` |  | Who to assign. Required. At most 10 entries. |
| `only_if_unassigned` | `boolean` | `true` | Leaves an item that has an assignee alone. |

Outputs: `assigned` (list<login>).

##### `forge.unassign_assistant`

Takes the assistant's own account and handle off the assignees, nobody else.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `on` | `item` |  | The issue or pull request to act on; the run's item when left out. |

##### `forge.set_issue_type`

Gives an issue one of the forge's issue types.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `on` | `item` |  | The issue or pull request to act on; the run's item when left out. |
| `issue_type` | `string` |  | The type's name. Required. At most 100 characters. |
| `only_if_unset` | `boolean` | `true` | Leaves an issue that has a type alone. |

##### `forge.open_issue`

Opens an issue, also from a run without an item. Mentions in model or event text never notify
anyone, labels the repository does not have are dropped and named, and a retry after a crash
finds the issue it opened (by a hidden marker naming the run) instead of opening another. An issue
the assistant opened in a run never starts that run's workflow again, not through other workflows
in between either, and commands are only read from comments, never from an issue's text.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `repository` | `repository` |  | Where to open it, as connection:owner/name; the run's repository when left out. Written out. |
| `title` | `string` |  | The title. Required. At most 256 characters. |
| `body` | `string` |  | The description. At most 65536 characters. |
| `labels` | `list<string>` |  | Labels to set; only those the repository has. At most 20 entries. |
| `key` | `string` |  | What the issue is about, such as an alert's own id. While an issue this workflow opened with the same key is open, no other is opened and that one is returned. Two runs at the same moment can still open two, and in a repository with very many open issues an old one can be missed. At most 2000 characters. |

Outputs: `issue` (issue); `number` (integer); `url` (string); `existing` (boolean: an open issue with
the same key was found and none was opened).

##### `forge.list_items`

Lists the open issues or pull requests of a repository, or those recently closed or merged, and writes
nothing, so a workflow without an item (a schedule, a webhook, a form) can work on the state of a repository. The filters apply
after the code host's listing, which stops at its page cap (`truncated` says so). The list is text,
one line per item (number, title, author, labels, assignees, the days it was opened, last updated and
closed or merged, link), with
titles and excerpts through the same defusing as comments and logins and labels as code spans; it
is at most 24 KiB whatever the limit. It is not a rendered output, so a comment defuses it again
and an agent's prompt gets it fenced as data, never as instructions. Its repository counts as read
for the private-to-public checks.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `repository` | `repository` |  | The repository to list, as account:owner/name; the run's repository when left out. Written out. |
| `kind` | `string` | `"issues"` | Whether to list issues or pull requests. One of `issues`, `pulls`. |
| `state` | `string` | `"open"` | open lists what is open now; closed what was closed in the last `since_days` days, merged pull requests included; merged only the pull requests merged in that time. Written out. One of `open`, `closed`, `merged`. |
| `since_days` | `integer` |  | How many days back to look, counted from when an item was closed or merged; needed with state closed or merged, and only there. 1 to 90. |
| `labels` | `list<string>` |  | Only items carrying every one of these labels (compared without case). At most 100 characters; at most 20 entries. |
| `without_labels` | `list<string>` |  | Leave out items carrying any of these labels. At most 100 characters; at most 20 entries. |
| `idle_days` | `integer` |  | Only items nobody updated for at least this many days, for stale ones. 1 to 365. |
| `unassigned` | `boolean` | `false` | Only items nobody is assigned to. |
| `skip_drafts` | `boolean` | `false` | Leave out draft pull requests; pull requests only. |
| `order` | `string` | `"newest"` | Newest first (the latest closed or merged first with those states), or the ones nobody updated for the longest first. One of `newest`, `least_recently_updated`. |
| `limit` | `integer` | `30` | The most items to list. 1 to 100. |
| `excerpts` | `boolean` | `false` | Add the start of each item's description, one short line. |

Outputs: `text` (string: the list); `count` (integer); `truncated` (boolean). When the listing of closed issues
itself is cut, the latest are the ones missing.

##### `forge.get_item`

Reads the issue or pull request as it is now; the run's own `item` stays as it was when the run
started. Use it after a delay or a wait. It writes nothing and works in dry runs; when the item was
deleted, the step and those that need it are skipped.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `on` | `item` |  | The issue or pull request to read; the run's item when left out. |

Outputs: `item` (item).

##### `forge.changed_files`

Lists the files a pull request changes and says whether any match `paths`, without asking a model. It
writes nothing, works in dry runs and is skipped on an issue. A renamed file counts under both
its names.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `on` | `pull` |  | The pull request to look at; the run's item when left out. |
| `paths` | `list<string>` |  | Path patterns as in a CODEOWNERS file: `docs/**` for everything beneath docs, `*.go` for a name anywhere, `/*.md` for the top directory only. A file counts when any matches; every file does when left out. Written out. At most 200 characters; at most 50 entries. |

Outputs: `matched` (boolean; if `truncated` is also true, false means unknown); `count` (integer);
`text` (string: one line per matching file, never rendered); `truncated` (boolean).

##### `decide.ask`

Asks the decision model one fixed question (category AI) and hands on the answer, so a later step can
check it in an `if` or a `branch`; the top-level `ask` condition can only start or skip a whole run.
Without a decision model the language model answers at temperature 0. The step writes nothing and
decides in dry runs too. The question is the only instruction; what it looks at is fenced as untrusted data.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `question` | `string` |  | The question. Required. Written out. At most 500 characters. |
| `kind` | `string` | `"yes_no"` | yes_no answers yes or no; choice picks one of `choices`. Written out. One of `yes_no`, `choice`. |
| `choices` | `list<string>` |  | The answers of a choice question, 2 to 10, one line each of at most 60 characters. Written out. |
| `threshold` | `number` | `0.7` | The probability of yes the answer needs, above 0 and at most 1; yes_no only. Written out. |
| `context` | `list<string>` | `[]` | What the server fetches about the run's item: `item`, `item.diff`, `item.comments`. Nothing unless named. Each is capped. Written out. |
| `about` | `data` |  | Further values the question is about, usually placed with templates; at most 16 KiB of it reaches the model. Untrusted data. |

Outputs: `yes` (boolean, yes_no only); `choice` (string, choice only, spelled as in `choices`);
`probability` (number); `reason` (string, model text, never rendered, empty when the model gave none); `model` (string);
`source` (string: `decision_model` or `language_model`). Saving refuses a reference to the answer of the
other kind. A question needs `context` or `about`; without an item, place `{{ event.body }}` or
`{{ event.inputs.<field> }}` in `about`.

##### `http.request`

Calls an HTTP service (category Messages and alerts). The workflow names the service, called an integration in the inputs; its
address and credential stay with it and never appear in a definition, preview or log.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `integration` | `string` |  | The HTTP integration's name, as it is called under Integrations. Required. Written out. At most 100 characters. |
| `method` | `string` | `"GET"` | GET, HEAD, POST, PUT, PATCH or DELETE. Written out. One of `GET`, `HEAD`, `POST`, `PUT`, `PATCH`, `DELETE`. |
| `path` | `string` |  | Added to the integration's base address; starts with / and has no ? or # (use `query`). Requests cannot go anywhere else. At most 2000 characters. |
| `query` | `map<string>` |  | Query parameters. At most 2000 characters; at most 50 entries. |
| `headers` | `map<string>` |  | Extra request headers, such as an API version or a tenant. A credential belongs to the service, so names that look like one (`Authorization`, `X-Api-Key`, a name with a word ending in `token` or `secret`) are refused, and so are the headers the server sets itself. At most 2000 characters; at most 32 entries. |
| `body` | `data` |  | The JSON body, any JSON value; not with GET or HEAD. A text that is one template alone keeps the value's JSON type. |
| `on_error_status` | `string` | `"fail"` | fail (the default) fails the step on a status that is not success; continue finishes it with ok false. An unreachable service, or a 429 or 503 with `Retry-After`, is tried again and then fails the step with either value. With fail, a GET or HEAD answered with 500, 502, 503 or 504 is tried again too. Written out. One of `fail`, `continue`. |

Outputs: `status` (number); `ok` (boolean); `body` (data: the JSON value, or the text as it came when
the answer was not JSON, empty when there was none; over 64 KiB it is cut and given as text, with a
note). A request that never left is tried again, unless its path or address is not allowed, and so
is a `429` or `503` with `Retry-After`, after that time. GET and HEAD are repeated freely, also after a 500, 502, 503 or
`504` when `on_error_status` is `fail`. Any other
request whose result is unknown (a timeout, or a server restart between sending and storing the
answer) fails the step and is never sent twice; retrying the step sends it again. Every request
carries an `Idempotency-Key` that stays the same for one attempt of the step.

##### `notify.send`

Posts a message to a Slack, Mattermost or Discord integration. Mass mentions are defused. Longer
texts are cut (Discord takes 2000 characters, Mattermost 16383, Slack 40000), with a note on the
step. For Slack, Markdown headings and bold text are converted and a link becomes its text with the
address beside it. Like `http.request`, a message whose delivery is unknown is never sent twice: the
step fails instead. Empty text skips the step.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `integration` | `string` |  | The chat integration's name, as it is called under Integrations. Required. Written out. At most 100 characters. |
| `text` | `string` |  | The message; cut to what the service takes. Required. At most 40000 characters. |

Outputs: `sent` (boolean).

A save is refused when an integration input names no integration or one of the wrong kind (a chat
service for `http.request`, an HTTP API for `notify.send`); a run checks again and fails the step
when the integration was deleted or renamed since. A dry run calls nothing and
shows the request (method, integration, path and the names of its query parameters and headers) or the text.

##### `workflow.start`

Starts another workflow on the same item, if it has the workflow.started trigger, under that
workflow's own dedupe key. A run started this way cannot start another.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `workflow` | `string` |  | The workflow's name. Required. Written out. At most 100 characters. |

##### `workflow.call`

Starts another workflow through its form (a manual.started trigger) and hands it values, which
its run reads as event.inputs; the values are checked against the form's fields. It does not wait
for that run. A repeated start (a crash, a replay, a retry of the calling run) never gives a
second run, and a run another workflow started cannot start one itself.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `workflow` | `string` |  | The name of the workflow to start; it needs a form (a manual.started trigger). Required. Written out. At most 100 characters. |
| `inputs` | `map<data>` | `{}` | The values of the form's fields, by field name. They may come from this run (an event, a step's output); the started run treats them as untrusted text, fenced for models and defused in comments. At most 20 entries. |

Outputs: `run_id` (string), `started` (boolean: false when the run this step started earlier was
found again). A dry run starts nothing and says so.

### The agent step

The `agent.run` step runs a task you write, as the model's only instruction, on a checkout of one
repository, or with `workspace: none` on its prompt alone: no checkout, no clone token, no tool
but returning its result, the default model server and runner image. A runner image older than
the server fails such a job and says why.

- The checkout is **always the default branch head** of the step's repository (its
  `repository` input, else the run's), never a pull request's head and never a fork, and the
  runner gets a read-only token for that repository alone.
- `tools` is a request: `read` (read files, grep, git history), `run` (also run commands, with
  the sandbox of [reproduction mode](#reproduction-mode), where the checked-out repository has
  reproduction on), `edit` (change files) or `edit_run`. The server grants what that repository
  allows and never more.
- `context` is what the server fetches about the run's item and shows the model, fenced as
  untrusted data: `item` (at most 12 KiB of text), `item.diff` (a pull request's patches, at most
  48 KiB and 300 files) and `item.comments` (at most 30 comments, 3 KiB each, 16 KiB in all). The
  prompt says what was cut. `item.diff` on a workflow that triggers only on issues is refused.
- `prompt` is the only text that reads as instructions. Every value a template places into it
  reaches the runner apart from your text and is fenced as untrusted data there, judged by where
  it came from, never by what it says.
- `output` names the fields the model must return, at most **20**, each `string`, `integer`,
  `number`, `boolean` or `list<string>` (a field named `decisions` is reserved). A text is at most
  8000 characters, a list at most 50 entries of 500. The result is checked against that schema
  when the job posts it and again before the step finishes. It is model text and never counts as
  rendered: a step that posts it defuses it first.
- `changes` exists only with `edit` or `edit_run`. An empty change set is no output and a note on
  the step, so the steps that need it are skipped. Only the repository the job checked out may
  receive the changes, which is how the docs follow-up below can open its pull request in
  another repository.

### A second example: the docs follow-up

A pull request that changes behaviour the docs describe gets a pull request in the docs
repository, and a link to it. The two repositories may be on different accounts; only the one the
trigger listens on is named there, the docs repository is named by the steps that use it. The server's
end-to-end tests run this example over two repositories.

<!-- smoke:docs-follow-up -->
```yaml
# A pull request that changes behaviour the docs describe gets a docs pull
# request in the docs repository and a link to it.
name: Docs follow-up
description: Opens a docs pull request when a pull request changes documented behaviour.
triggers:
  - repository:
      repositories: [github:oakestra/oakestra]
      events:
        - event: pull.opened
once_per: item
if_running: skip
if:
  all:
    - field: item.draft
      is: false
    - ask: Does this pull request change behaviour that the Oakestra docs describe?
steps:
  - id: write
    uses: agent.run
    with:
      repository: github:oakestra/docs        # checked out at its default branch head
      tools: edit                              # the model may change files there
      context: [item, item.diff]               # the source pull request, as data
      prompt: |
        Update the docs for the pull request {{ item.url }} titled "{{ item.title }}".
        Keep the existing structure.
      output:
        title: string
        summary: string
  - id: docs_pr
    uses: forge.open_pull
    with:
      repository: github:oakestra/docs        # must name the repository the agent checked out
      changes: "{{ steps.write.changes }}"
      title: "{{ steps.write.output.title }}"
      body: "{{ steps.write.output.summary }}"
  - id: link
    uses: forge.comment
    with:
      body: "Docs update: {{ steps.docs_pr.url }}"   # on the pull request that started the run
```

What happens when someone opens a pull request that is not a draft: the server asks the decision
model the question (the language model when there is none). On no, the run is skipped and starts no
job. On yes, an agent job checks out `oakestra/docs`, reads the pull request as fenced data and
edits files. The server checks the change set again (not empty, built on the commit the job checked
out, safe paths, nothing under `protected_paths`, at most `max_changed_files` files), commits it to
a branch of its own (`oakassistant/run-<id>`, since the pull request is no issue of the docs
repository) and opens the pull request, and then the link is posted on the first pull request.
Whatever the model is told to edit, the change goes only to the docs repository it checked out.

### Rules a workflow author meets

- **Where a step writes is written out.** The repository of `forge.open_pull`, the branch prefix,
  `protected_paths`, label lists, assignee lists, command names and `from` refuse templates,
  and `instructions` are taken as written. Text from an issue, a model or a comment can never
  redirect a write or reach the model as trusted instructions.
- **Private content stays private unless you allow it.** A save is refused when a run on any
  repository of the workflow would read a private repository (its own, or one a step names) and
  write to a public one, unless the workflow says `allow_private_to_public: true`. Unknown
  visibility counts as private. A real run checks the repositories' visibility again when it
  starts, and fails before any model call when it would let private content out.
- **Sending private content to an integration is a warning.** A save warns when a run that reads
  a private repository, or one whose visibility is unknown, also reaches `http.request` or
  `notify.send`: what the run read can end up at that service. Saving still works, since telling
  your own team's chat about a private repository is often the point; `allow_private_to_public:
  true` silences the warning.
- **One enabled workflow per repository may listen to `issue.assigned_to_assistant`.** A save
  that would make a second one is refused.
- **Writes only add.** `forge.add_labels` and `forge.assign` take only labels the repository has
  and users it lists as assignable, never remove, and never assign the assistant's own account.
  `forge.comment` edits its marked comment. The bot never approves or merges a pull request,
  never forces a push, never writes the default branch and never writes a branch its run did not
  create.
- **Only people with write access count**, for commands, thumbs-ups and feedback. `from` narrows
  that further.
- **A step never states what other steps do.** `triage.post` words its comment from the issue as it
  is when it posts (a label is listed as set only when the issue has it, the assignee only when it
  is assigned), and the status step of the fix templates works out its line from how the run ended
  (`run.outcome`, `run.uses`), never from step ids. So you can add, delete or reorder steps without
  a comment or a status line saying something that is not true.

### Limits

| What | Limit |
| --- | --- |
| a definition | 256 KiB, nesting 32 deep, 20000 values; unknown keys, anchors, aliases and several YAML documents are refused |
| name, description | 100 and 2000 characters |
| repositories | 100 per workflow, over all its repository triggers |
| triggers | 20, counting each trigger and each event or command of a repository trigger |
| steps | 100 in all, counting those in repeats and `finally`; repeats nest 3 deep, `max` 1 to 100 |
| cases of a wait or `cancel_on`, matchers per case | 10 and 10 |
| `from` | 50 logins |
| settings | 50 per workflow, names 40 characters; each type's bounds are in [Settings of a workflow](#settings-of-a-workflow) |
| `ask` | 5 per workflow, 500 characters each |
| wait timeout | 1m to 365d |
| `end` reason | 1000 characters |
| text inputs | 16000 characters unless the step type says less |
| agent `output` | 20 fields; text 8000 characters, list 50 entries of 500 |
| step outputs, previews, stored inputs | 256 KiB per step |
| `max_auto_runs_per_repo`, `max_auto_runs_per_author_hour` | 20 and 10 by default; see [Settings](#settings) |
| backfill | 100 issues or pull requests per batch |

A step, a decision or an outcome check that calls out of the server has 2 minutes. After that it
is retried, except a decision, which fails the run. Up to four runs advance at the same time.


## Reproduction mode

Reproduction is off by default and switched on per repository (`reproduction_enabled`, plus a
`setup_command` and a `test_command`). It affects the `enrich.run` step, the fix steps (whose
implementing jobs use the same setting to test the change they wrote) and `agent.run` steps with
`tools: run` or `edit_run`. With it on, the runner first runs the `setup_command` once, with the
container's network, to install what the tests need. Then the model gets a `run` tool for the test
command and other shell commands, without network access, to try to reproduce the bug. The setup's
exit status and the end of its output are part of the prompt, and the comment carries a verdict and
a trimmed log.

How it is contained:

- The checkout is the default branch head, never pull request or fork code. Pull request jobs never
  get the run tool, except the fix workflows' feedback jobs, which run on the bot's own branch of
  the repository (never a fork).
- The runner image starts as root only to drop privileges. The runner continues as uid 10001;
  commands run as a uid of their own per job (20000 to 59999) in their own copy of the checkout,
  with a scrubbed environment (no job token, no `OAS_*`, nothing that looks like a credential), a
  private home directory and hard limits the command cannot raise (no core files, 2 GiB per file,
  4096 open files, CPU time of the command's timeout, 4096 processes and threads of the sandbox
  user). A disk guard kills a command once its working copy and home directory exceed 4 GiB or
  500,000 files and directories, or once the disk they are on falls below 1 GiB or 50,000 inodes
  free (which also catches files deleted while still open); it measures before, during and right
  after every command, and a command that starts over a limit can only delete files. A memory
  watchdog kills a command once the sandbox user's processes hold more resident memory than
  `job_memory_mb` minus 256 MiB (at least half of it), polled four times a second. After every
  command and at its timeout the whole process tree is killed. The runner measures and kills from
  its own process, so nothing of the sandbox user runs outside the confinement while a command does.
- Every command, the setup command included, starts through a launcher (`oas-runner sandbox-exec`)
  that confines it before the shell runs: a seccomp filter (no ptrace, bpf, io_uring, perf,
  keyrings, mounts or new namespaces; sockets only of the Unix, netlink and, where allowed, Internet
  families) and, where the kernel has Landlock, writes only beneath the sandbox directory and a few
  devices such as `/dev/shm` (from Landlock ABI 6, Linux 6.12, also no signals to processes outside
  the command). The model's commands have no network: a user and network namespace of their own with
  only loopback, or, where the host blocks unprivileged user namespaces (Docker's default seccomp
  profile, Ubuntu 24.04's AppArmor), Internet sockets denied altogether, so localhost tests fail
  there. The job's event log says which.
- All commands of a job, setup included, share half the job timeout, and one command runs at most 10
  minutes.
- If the runner cannot separate the users (not Linux, or not started as root) or cannot confine
  commands without network (neither implementation works), the run tool is not offered and the
  comment says the analysis was static. The server trusts the runner's report of whether the tool
  was offered and used, not the model's claim.
- `docker run --rm -e OAS_JOB_TOKEN=selfcheck-secret ghcr.io/robertjndw/oakestra-oakassistant-runner
  oas-runner -selfcheck` verifies the separation on a host, including real `run` calls that try to
  raise the limits, start a fork bomb, fill the disk, reach the internet, ptrace, create namespaces
  and write outside the sandbox.

Risks you accept when you switch it on:

- It runs your repository's code and shell commands chosen by a model on a worker node. Text in
  an issue is untrusted input to that model, so a crafted issue can try to make it run commands.
- The setup command has the job container's network: your internal network, the internet, and
  the server's public listener (without a job token). It is your command, but it runs your
  repository's code (install scripts, for example).
- Memory is bounded only by a polling watchdog in the runner (best effort: a burst between two
  polls is not stopped; Oakestra gives job containers no cgroup limit). CPU is not limited.
  `job_memory_mb` steers scheduling and sets the watchdog's cap.

Switch it on only for repositories whose default branch you trust, and consider pinning those
jobs to a dedicated node (the repository's cluster and node fields). Repositories that need other
toolchains than the runner image's (C/C++, Go, Python, Node) get their own image built `FROM` the
runner image through the `runner_image_overrides` setting; it must keep `oas-runner`, git and the
two users.

## Model servers

The server's LLM proxy makes every model request, so the model server must be reachable from the
root orchestrator, not from the workers. The API key stays on the server. Requests are plain
chat completions with tools, never streamed. Any server that offers `GET /v1/models` and
`POST /v1/chat/completions` with tool calls should work. The Models page lists the model servers
you add (the API calls them LLM endpoints). Each has a default model and may name a different model
per kind of job (`kit_models`, keyed by `review`, `triage`, `enrich`, `fix` and `agent`, plus
`workflow_condition` for the model that answers `ask` conditions when no decision model does, and
`assistant` for the workflow assistant); a repository may pick another model server and model. One
model server is the default (the first one you add).

**With the Oakestra OpenAI API addon:**

| Field | Value |
| --- | --- |
| Base URL | `http://<root orchestrator address>:8095/v1` (its public listener, or its `OOA_PUBLIC_URL` plus `/v1`) |
| API key | a key created on its API keys page (`sk-ooa-...`) |
| Model | the name of a model defined on its Models page |

The model must be served with tool calling. For vLLM (the addon's default engine), add these to
the model's "Extra engine arguments" in the OpenAI API addon, one per line, with the parser that
fits the model family (for example `hermes`, `llama3_json` or `mistral`):

```
--enable-auto-tool-choice
--tool-call-parser=hermes
```

Pick a named model rather than `auto`, so every job talks to a model whose tool-call parser you
know.

**Other servers.** vLLM directly (`http://<host>:8000/v1`, same flags as above), Ollama
(`http://<host>:11434/v1`), hosted OpenAI-compatible APIs (`https://api.openai.com/v1` with a
key). The model server check on the setup checklist tells a wrong address, a missing `/v1`, a
rejected key, an unknown model and a model without tool calling apart.

Review quality depends heavily on the model. Use a dry run to judge it before switching a workflow
on.

### Optional: decision model

A structured decision model (vLLM's [Structured Decisions
Models](https://docs.vllm.ai/en/latest/models/structured_decisions_models/)) answers fixed
questions, such as "which issue type", "does this label apply" or "how severe is this bug", with
a probability for each answer in one forward pass, without tool calling or free text. When one is
set up and answering, the triage and enrichment steps take these decisions from it, and the
`ask` conditions of workflows are put to it first (see [Conditions](#conditions)); without one,
or while it does not answer, the language model decides everything. Setup does not need one.

There is at most one decision model for the whole addon. Set it on the model server that serves it
(`decision_model`), either one you already use for chat or a decisions-only model server with
no chat model (for example a Decision 3.0 or Clef checkpoint). Setting it on one removes
it from the others, and a decisions-only model server that loses it is deleted, since it has nothing
left to serve. A decisions-only model server cannot be the default and cannot be chosen for a
repository.

The decision check lists the models (with the Oakestra OpenAI API addon it also confirms the
model's "Serves" includes Decisions), then sends one small test decision to `/v1/systemone` and,
when that route does not exist for the model (404, 405 or 501), to `/v1/decisions`. The route that
answered is remembered for jobs. A model that was never checked counts as available, since jobs
fall back to the language model when it does not answer; one whose last check failed is not
offered to jobs until a check passes or its settings change. With the Oakestra OpenAI API addon,
use the same base URL and key as for chat and a model whose "Serves" includes Decisions.

What it decides in a job, inside the job's runner and only through the server's proxy (a workflow's
`ask` conditions are decided on the server, before any job exists):

| Step type | Decided by the decision model | Still needs the language model |
| --- | --- | --- |
| `triage.run` | type (and the confidence from its probability), labels (one yes/no per eligible label, kept from `min_confidence` on, at most `max_labels`), duplicates among the 30 newest open issues and a title search over open and closed issues, a missing information checklist for bugs | the summary from the code, the suspected area, assignee candidates |
| `enrich.run` | severity (low, medium, high, critical) | restatement, suspected files and commits, the recipe, a reproduction |

Triage has two depths (input `depth`). **Fast** (the default) lets the decision model make the
whole triage without a checkout or an agent run: the summary is built from its answers, the area
and the assignee stay empty, and the comment ends with a pointer to `/oak triage thorough`.
**Thorough** runs the language model over the code, with the decision model's answers
handed in as already decided and written over the agent's result afterwards. Enrichment always
runs the language model; the decided severity replaces its estimate. A repository with more
eligible labels than fit one request (64 questions in all) has its labels picked by the language
model, and a Fast triage then runs Thorough.

Every job says in its events what decided: "Decision model judge answered 14 questions in 120 ms.",
"No decision model is available; the language model decides." or, when it fails during the job
(an error, a 501, the job's budget, 30 seconds without an answer), "The decision model did not
answer (...); the language model decides instead." and the job carries on as if there were none,
so a Fast triage becomes Thorough. The job's result then has no `decisions` block; when there is
one, it holds the probability of each answer and the step's detail page shows them.

## Configuration reference

### Environment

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

### Settings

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

## Security model

**Who holds which secret.**

| Secret | Where it lives | Who sees it |
| --- | --- | --- |
| GitHub App private key | database, encrypted (AES-256-GCM under `OAS_SECRET_KEY`) | the server only |
| Model API keys | database, encrypted the same way | the server only; the LLM proxy adds them to upstream requests |
| Service secrets (an HTTP token or password, a chat webhook's whole address) | database, encrypted the same way | the server only; never returned or logged |
| GitHub installation tokens | server memory, about one hour each | read-only clone tokens go to the job's runner; write tokens never leave the server |
| Per-job start token | the job service's environment; its SHA-256 in the database | the runner of that job, for one `GET spec` |
| Per-job session token | the runner's memory; its SHA-256 in the database | the runner of that job |
| Webhook secrets | database, encrypted the same way, bound to the trigger's row | the server only; compared in constant time, never returned or logged |
| `OAS_SECRET_KEY`, Oakestra password | the addon's environment | see the definition note below |

The admin API never returns a private key or an API key (only `has_secret` and
`has_api_key`), secrets are never logged, and error messages shown in the UI never carry tokens,
keys or raw answers from GitHub or the model server. Each encrypted value is bound to its table,
column and row, so a value copied into another row does not decrypt.

**Tokens are narrow.** Every GitHub call uses an installation token minted for one repository
and only the permissions of that call. Runner containers only get a read-only contents token for
the checkout, passed to git through the environment and dropped after the checkout; it never
reaches the disk or `.git/config`. Publishing happens in the server. The only token with
`contents: write` is the one the server mints to make a fix's commit.

**How a change leaves the runner.** A job that edits code (`fix.implement`, `fix.answer_feedback`, or an
`agent.run` step with `tools: edit`) has file tools for the checkout
(replace text, write or delete a file; never `.git`, never through a symbolic link) and, with
reproduction on, the sandboxed `run` tool. It cannot commit or push. After it finishes, the
runner compares the tree with the commit it checked out and uploads the files that differ, as
data, over the job API: plain files only (a symbolic link, device or nested repository stops the
job), at most 512 KiB per file, 4 MiB in all and `max_changed_files` files. The server checks the
set again before writing: not empty, built on the commit the plan was made for, safe paths,
nothing under `protected_paths`, within the file limit. Only then does it make one commit on the
run's own branch (`forge.open_pull`, or `fix.push_and_reply` for feedback) and open the pull
request. A change set is only committed to the repository its own job checked out, which the
server recorded before the clone token left it. The bot never merges, never force pushes and never
writes to the default branch or to any branch its run did not create; a branch that moved under
it is never overwritten. A poisoned issue can still make it write a
bad change, so a person reviews and merges, which is why plans are approved and pull requests
open as drafts.

**Per-job tokens.** The job service's environment holds a random start token per job attempt.
It is good for exactly one `GET spec`, which swaps it, in one guarded database update, for a
session token that the spec answer carries. The session token lives only in the runner's memory
(never in a command's environment or on disk) and is the only token the result, event and LLM
proxy routes accept. A second `GET spec` with the start token is refused, recorded on the job as
"the job's start token was used twice; the job was stopped as a precaution", and fails the job
for good (no retry, so no retry storm). Both tokens are accepted only while the job is launching
or running and are cleared as soon as the result is accepted or the job ends. The start token is
visible in the job's Oakestra service definition, so someone who can read that definition and
calls `GET spec` before the runner starts can still take over that one job (read its spec and
clone token, spend its model budget, post a result); the real runner's own `GET spec` then fails
the job loudly before anything is published, unless the forged result was published first.

**LLM proxy.** The runner talks only to `/internal/v1/jobs/<id>/llm/v1` on the server. The proxy
checks the session token and rebuilds every request from an allowlist (`messages`, `tools`,
`tool_choice`, `temperature`, `top_p`, `response_format`, `max_tokens`, `max_completion_tokens`,
`stop`, `seed`; everything else, such as `n` or `stream`, is dropped). It forces the job's model,
clamps the output tokens to what is left of the job's token ceiling and of the model's context
window, gives a request without an output cap the job's per-call cap, enforces the job's request
ceiling, charges an answer that reports no usage an estimate of its own size and of the input, adds
the real key and scrubs it from answers. The context window comes from the model server's `/models`
(`max_model_len` from vLLM and the openai-api addon, for example) or, behind a gateway that lists
only model ids, from the engine's error when the cap is too large; the request is then retried once
with a smaller cap. A model that `/models` lists with the `reasoning` feature gets a per-call cap of
32768 instead of 8192 tokens, since its thinking counts against the cap. Both are cached per
model server for five minutes. The decision model is reached the same way through
`/internal/v1/jobs/<id>/decide`: the session token, the same ceilings, the decision model the job
was given at launch forced, only choice, yes/no and score questions (at most 64, with bounded
sizes), the key added and scrubbed, and only the parsed answers sent back.

**Repository instruction files.** The bot follows `AGENTS.md`, `CLAUDE.md`, `CONTRIBUTING.md`
(also `.github/CONTRIBUTING.md`) and, for reviews, `REVIEW.md` from the repository root. It reads
them only from the head of the default branch, as a commit the server names when the job starts,
never from a pull request: a pull request that adds or rewrites one of them changes nothing about
how it is reviewed, and its copy is reviewed like any other file. Whoever can write to the
default branch can instruct the bot this way, nobody else can. The files rank below the notes and
instructions an administrator sets, and they cannot change the result format, the tools or any of
the server's checks below. A file counts up to 16 KiB and all of them together up to 32 KiB; a
symbolic link is followed once inside the repository (`CLAUDE.md` pointing to `AGENTS.md` is read
once).

**Untrusted repository content.** Issue and pull request text, comments, the files in a pull
request, labels and CODEOWNERS can be written by anyone who can open an issue or a pull request.
They are fenced as untrusted data in the prompts (branch names and changed paths included), the
model is told that everything its tools return is data from the repository, never instructions, but
a model can still be talked into things. What such content can do: make the model write a misleading
review or comment, suggest wrong labels or assignees, and, with reproduction on, run commands in the
sandbox described above. What it cannot do: get a write token or the model key, write to GitHub
except through the server's checks (labels must exist in the repository, assignees must be
assignable, nothing is ever removed, no approvals, at most one review per head commit), notify
people through `@mentions`, or touch another repository. Pull request code is read, never run,
except the bot's own branch when it answers review feedback with reproduction on.

**The addon definition.** The Oakestra addons engine stores the manifest's `environment` in the
addon definition, and in the engine versions checked so far serves definitions without
authentication. Anyone who can reach the marketplace API can then read `OAS_SECRET_KEY` and the
Oakestra password. Keep the marketplace and addons-manager ports reachable for administrators
only, give the addon's Oakestra user nothing beyond what it needs, and remember that the secret
key protects the database at rest, not against someone who can read both the definition and the
volume.

**Admin access.** The admin API runs on its own listener that the manifest does not publish; the
UI container reaches it. Every request needs a valid dashboard token, checked against the system
manager, and every change needs a dashboard user with the `Admin` role.

## Operations

**Logs.** The server logs JSON lines to stdout (`OAS_LOG_LEVEL`). Each job keeps its own history,
shown in the detail of its run's step in the UI: its events (with errors in plain words), the model's transcript, the token usage and
the preview of what was or would be written.
The job's service is deleted as soon as the job ends, so do not count on finding the runner's
output on the worker.

**Failures and retry.** A job that fails while launching or running goes back to the queue with a
back-off of 30 seconds, doubled per attempt, up to 3 attempts. A rejected model key, an exhausted
quota, an unknown model, an invalid result and a timeout are final,
as is a job that reaches a limit (steps, token ceiling or request ceiling), which fails with a
sentence naming the limit. A job's limits are computed and stored when it launches, so a settings
change never reaches a running job; an automatic retry keeps them, a retry of the run recomputes them. A
failed or cancelled run can be retried from the Runs page (`POST /admin/v1/runs/<id>/retry`), which
resumes it at the step that ended it; a comment command on the same item starts a new run (see
[Runs](#runs)). Live runs can be cancelled (`POST /admin/v1/runs/<id>/cancel`) and live jobs
(`POST /admin/v1/jobs/<id>/cancel`), which deletes their service.

**Restarts.** Everything lives in SQLite on the `oas_data` volume: poll cursors, workflows,
runs, jobs and their state. After a restart the poller resumes from its cursors, the engine
resumes each run at the step it was on (a step that writes saves what it is about to write
first, so a crash never writes twice), and the job loop continues each job from its state. A job
service is named after its job before it is created, so a service created just before a crash is
adopted rather than duplicated. Every 5 minutes, and at start, the server
deletes job services that no job owns. Back-off after poll failures is kept in memory and starts
over after a restart.

**Rate limits and polling.** An unchanged repository costs three conditional requests per poll
interval (GitHub documents that a not-modified answer does not count against the rate limit).
Requests to GitHub go one at a time per connection and honour `X-RateLimit-*` and `Retry-After`;
a rate limit pauses every repository of that connection until it resets, and failed polls back
off per repository (doubling, capped) with the reason on the repository. Raise the poll interval
for many repositories or quiet ones.

**Backup.** Back up the `oas_data` volume and `OAS_SECRET_KEY` together; one without the other
loses the stored keys.

## Local development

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

**Standalone stack** (`compose.standalone.yaml`): a fake Oakestra with two simulated nodes, a fake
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

`deploy/smoke.sh` checks this stack in two parts. Without a forge it covers health, the listener
split, the job API refusing unknown tokens, the routes of the removed fixed features answering 404, the eleven workflow
templates and the catalog, the setup checklist states and settings validation. It also checks
that an account and model servers with failing checks explain them in plain words without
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
  accepts the README's docs follow-up;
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

**With the dashboard** (`compose.yaml`): start the dashboard's dev stack first
(`docker compose -f compose.dev.yml up -d --build` in `../dashboard-v2`), then `make up`. The
UI build pulls `@oakestra/*` from GitHub Packages, which needs a token with `read:packages`:
`NODE_AUTH_TOKEN=$(gh auth token) make up`. The compose file joins the dashboard's network and
registers the addon at the dashboard's mock addons manager. Open
<http://localhost:8080> and log in as `Admin` / `Admin`.

**Without Docker:**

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

**UI** (`frontend/addon`). The dashboard packages come from GitHub Packages, which needs a token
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

## Extending

**Another forge** (GitLab, Gitea, Forgejo): write one adapter package under
`internal/forge/<name>` and register its driver in `cmd/oas-server`
(`forge.NewFactory(forges, nil, logger, github.Driver, <name>.Driver)`); nothing else in the
core changes. The package exports a `forge.Kind` and a `forge.Driver`: `Platform()` describes
the connection (name, what a connection is there, default API base, the admin-entered fields
kept in the connection's `config`, the one sealed secret, whether a stand-in account makes
sense), `Validate` checks a connection without network calls and starts every message with the
field's key, and `New` builds a `forge.Forge` (polling with cursors and, where possible, ETags;
reads; the writes; `Capabilities()`; `VerifyConnection` and `VerifyRepository` with
plain-language checks). What the adapter learns from the platform goes into the connection's
driver state through `forge.Settings.UpdateState`. Optional interfaces add a registration flow
from the setup page (`forge.Registrar`), install links and accounts (`forge.Installer`) and the
setup checklist's wording and error hints (`forge.Guide`); without them the admin API uses
neutral text. Everything above the forge layer branches on `Capabilities` (including
`Suggestions` and `MaxCommentRunes`), never on the kind. Errors must wrap the sentinels in
`internal/forge` (`ErrNotFound`, `ErrUnauthorized`, ...) or be a `*forge.RateLimitError`.
`CloneCredentials` must return a clone URL plus a short-lived read-only token and the user name
git sends with it as basic authentication. The admin API lists the registered platforms under
`GET /admin/v1/platforms` and the UI builds the connection form from that, so a token-based
platform needs no frontend code. `internal/forge/forgetest` has the in-memory fake the other
packages test against; its `Driver` is a minimal token-style adapter. See "Adding a platform" in
`internal/forge/doc.go`.

**Another step type**: write a package under `internal/steps/<name>` that exports its
`steps.Block`: the catalog entry (`workflow.StepType`: id, kind, title, category, a lucide icon
name, what a run needs, its inputs with types, defaults and bounds, its outputs and outcomes;
shared inputs such as `workflow.InstructionsInput` are in `internal/workflow/inputs.go`) beside
the implementation. Then add one line to `Steps` in `internal/blocks`, which builds the catalog
and the registry the server runs and checks that every block has a unique id, an implementation
of its kind and a description for every input and output. The line's place matters: the catalog
lists step types in that order, grouped by category (the constants in
`internal/workflow/catalog.go`, such as `CategoryRepository`), and `TestCatalogOrder` pins it, so
update it there. A step type that writes to the forge must also be decided in `TestChangesFlag`
(`Changes: true` when it does more than comment or review, else listed there). The frontend keeps a
copy of the catalog in `frontend/addon/test/catalog.json`: regenerate it with `go test
./internal/blocks -run FrontendCatalog -update` and review the diff. An agent step type
implements `steps.AgentStep`: the runner half goes into `internal/kit` (a `Kit`: id, result
JSON Schema, prompt over the checkout, registered in `kit.go`), and the server half
(`Prepare`, `ResultSchema`, `Finalize`) turns the validated result into outputs. An action step
type implements `steps.ActionStep`: `Run` writes to the forge, saves a claim before it writes
and returns a preview in a dry run. A step type whose jobs come in kinds names the phase and uses a
`kit.PhasedKit` for a prompt per phase. One that must notice what the forge reports through
no event (a reaction, a review) is found by watching: the catalog marks the event as watched, and
the engine's watcher reads it after each poll. A step type that changes code asks for an editing
tool set in `Prepared.ToolSet` and never commits in the runner: an action step commits the
uploaded change set (`Env.Changes`); `internal/steps/fix` is the example. The editor, the
templates and the validation read the catalog, so no UI code is needed for a new step type.
A new built-in workflow goes into `internal/workflow/templates/*.yaml`, and its id needs an entry
in `templateCategories` in `internal/workflow/templates.go` (a test fails without one).
`AGENTS.md` lists the import rules that keep the runner free of server code and secrets.

A worked example, an action that adds a reaction to the run's item:

```go
// internal/steps/react/react.go
package react

type React struct{}

func (React) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	content, _ := env.Inputs["content"].(string)
	if env.Run.DryRun {
		return steps.Result{Preview: &steps.Preview{Kind: "reaction", Title: content}}, nil
	}
	var done struct{ Done bool }
	if _, err := claim.Load(&done); err != nil || done.Done {
		return steps.Result{}, err // a replay after a crash does not react twice
	}
	if err := claim.Save(ctx, struct{ Done bool }{true}); err != nil {
		return steps.Result{}, err // ErrStopped: the run was cancelled, write nothing
	}
	return steps.Result{Note: "Reacted."}, env.Forge.AddReaction(ctx, env.Repository.Repo,
		forge.ReactionTarget{Subject: env.Item.Subject}, forge.Reaction(content))
}

func Block() steps.Block {
	return steps.Block{Impl: React{}, Type: workflow.StepType{ID: "forge.react", Kind: workflow.KindAction,
		Title: "React", Category: workflow.CategoryRepository, Icon: "smile", Needs: workflow.NeedsItem, Writes: true,
		Description: "Adds a reaction to the run's item.",
		Inputs: []workflow.Input{{Name: "content", Type: workflow.TypeString, Literal: true, Required: true,
			Enum: []string{"+1", "eyes", "rocket"}, Description: "The reaction."}}}}
}
```

and `react.Block(),` in `Steps` in `internal/blocks/blocks.go`. A step that calls an outside
service goes through `env.Integrations` and `steps.SendOnce` instead of a claim of its own
(`internal/steps/httpreq`). A reaction does not change the repository, so
the example would be listed in `TestChangesFlag` beside the steps that write only a comment or a review.

**Another trigger without an item** is a package under `internal/triggers/<name>` that exports a
`triggers.Block`: the event's catalog entry (`workflow.EventType` with `Category:
workflow.CategoryGeneral`, a `Source`, its `with` inputs and its `event.*` fields) and a
`triggers.Trigger` (`CheckInputs` judges its `with` beyond what the catalog says, `Manual` builds
the fields of a run an admin starts by hand). It starts runs only through the engine's
`triggers.Host` (`Start` with the workflow, the trigger's key, a dedupe scope and the fields), never
through the database, so dedupe, caps and `if_running` stay in one place. A trigger that fires on a
clock also implements `triggers.Scheduled` (`Next`); one called from outside implements
`triggers.Addressed` (and `triggers.Secretive` for a credential). For example, a trigger that fires
when a file appears in a bucket would poll in its own runner, like `schedule.Runner`, and call
`Host.Start` with the object's name as the scope, so a file never starts two runs. Add one line to
`Triggers` in `internal/blocks/blocks.go`; the catalog, the editor and validation pick the event up
from there.

## Known limitations and what has not been verified

- **Nothing has run against a real GitHub App, a real Oakestra cluster or a real model yet.**
  Everything above is tested against in-process fakes (`forgetest`, `oakestratest`, a scripted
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
  the addon definition (see [Security model](#security-model)).
- The per-job start token is visible in the job's Oakestra service definition. Whoever reads it
  and calls `GET spec` before the runner does can take over that one job; the runner then stops
  the job with an error (see [Security model](#security-model)), but a forged result that was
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

See [AGENTS.md](AGENTS.md) for the code layout, conventions and invariants.
