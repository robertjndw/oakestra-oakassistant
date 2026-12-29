# Workflows

A **workflow** says when OakAssistant acts, whether it should, and what it does. It is stored in
the addon's database, not in your repositories, and it is global. A workflow has:

- **triggers**, each a node of one kind. A **Repository** trigger holds the repositories to
  listen on, written as `connection:owner/name` (the account's name, then the repository), and
  the events and comment commands it reacts to (an issue was opened, a pull request got a new head
  commit, the assistant was assigned, `/oak review`). A **Webhook**, a **Schedule** and a **Form**
  trigger start a workflow without a repository, see [Triggers without an item](writing-workflows.md#triggers-without-an-item-webhook-schedule-form);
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
[Writing a workflow](writing-workflows.md).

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

## The designer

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
Steps with an edited prompt don't use the [decision model](models.md#optional-decision-model), and they need a
runner image as new as the server.

To make a workflow do more, add steps or events; to make it do less, delete them. The workflow
panel, which shows when nothing is selected, holds the [settings](writing-workflows.md#settings-of-a-workflow).

## The sidebar and Integrations

The sidebar has **Workflows**, **Runs**, **Integrations**, **Models**, **Setup** and **Settings**
(admins).

**Integrations** has two lists. **Accounts** are GitHub Apps and their installations (see
[the setup checklist](setup.md)). The Repository trigger needs at least
one; without it the trigger is disabled and links here. An account's
page (`integrations/accounts/<id>`) shows its state and check, lets an admin edit or delete it
and lists the repositories in use. A repository's own settings (pause, poll interval, model, notes,
reproduction, placement) are at `integrations/repositories/<id>`, reached from there or from a
workflow; the page also lists the workflows that name it. **Services** are what steps send to: an
HTTP API or a chat webhook (see [`http.request`](step-types.md#httprequest) and
[`notify.send`](step-types.md#notifysend)). Accounts and services are separate in the API (`/connections` and
`/integrations`) because their credentials and drivers differ. **Models** lists the model servers
(`/llm-endpoints` in the API), see [Model servers](models.md).

Old addresses still work: `connections` and `repositories` lead to Integrations, `repositories/<id>`
to the repository's page, `llm-endpoints` to Models and `jobs` to Runs.

## Managing workflows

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

## Admin API

Everything on this page is also in the admin API: `GET/POST /admin/v1/workflows`,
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

## Triggers and comment commands

The poller checks each repository on its interval (see [How it works](architecture.md)) and hands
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

With an assistant account (see step 3 of the [setup checklist](setup.md)), a mention of it at the start of a line works in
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

### Caps

A run that a person started (a command from someone with write access, a manual run,
a backfill) is manual and never capped. Every other run is automatic, and automatic runs are
capped before any model call: `max_auto_runs_per_repo` running automatic runs per repository
(waiting runs do not count, runs in a delay do) and `max_auto_runs_per_author_hour` per author and hour (see
[Settings](configuration.md#settings)). A trigger over a cap is skipped for good; the repository's page and the Runs
page say which. Review requests and assignments are automatic, since the forge does not say who made
them. `max_concurrent_jobs` and `max_concurrent_jobs_per_repo` limit how many job containers run at
once.
