# oakestra-oakassistant

Oakestra's Developer Assistant for automatic repository maintenance.

OakAssistant is an [Oakestra](https://oakestra.io) root addon that looks after a list of GitHub
repositories with the help of a language model you choose:

- **Pull request review**: reviews each new head commit of a pull request, with inline comments
  on changed lines. It comments or requests changes; it never approves.
- **Issue triage**: suggests a type, labels from the repository's own labels, likely duplicates
  and an assignee for new issues, and can apply the labels and the assignee. It shows the model
  how people labeled recent issues and which labels they removed after OakAssistant set them,
  searches open and closed issues for duplicates, and can add a needs-info label to bugs.
- **Bug enrichment**: answers bug reports with what is missing, the files and commits it
  suspects and a reproduction recipe, and, if you allow it, tries to reproduce the bug.
- **Fix issue**: turns an issue into a small pull request. It posts a short plan first, waits for
  a maintainer's thumbs-up, then writes the change, opens the pull request and answers its review
  comments.

It is built for private networks: it asks GitHub for changes instead of receiving webhooks, so it
needs no public URL and no inbound connection from the internet. Every job runs as its own
short-lived container on one of your Oakestra worker nodes, and the model is any server with an
OpenAI-compatible API, for example the
[Oakestra OpenAI API addon](https://github.com/robertjndw/oakestra-openai-api).

What it does **not** do: it never approves or merges pull requests, never pushes code except the
one branch of a fix you approved, never removes labels, never creates labels or invents users, never acts on repositories you did not add,
and never processes the backlog that existed before you added a repository. Only GitHub is
supported today (github.com and GitHub Enterprise Server through a GitHub App).

![The OakAssistant jobs page in the Oakestra dashboard, listing pull request reviews, issue triage and bug enrichment runs with their state, duration and model usage](docs/images/jobs.png)

<sub>The screenshots in this README come from the demo stack (`make up`, see
[Local development](#local-development)), so the repository is `demo-org/app` and the answers are
scripted by the fake model.</sub>

Contents:

- [How it works](#how-it-works)
- [Requirements](#requirements)
- [Install](#install)
- [First start: the setup checklist](#first-start-the-setup-checklist)
- [Features](#features)
- [Reproduction mode](#reproduction-mode)
- [Model endpoints](#model-endpoints)
- [Configuration reference](#configuration-reference)
- [Security model](#security-model)
- [Operations](#operations)
- [Local development](#local-development)
- [Extending](#extending)
- [Known limitations and what has not been verified](#known-limitations-and-what-has-not-been-verified)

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

Worker nodes never talk to the model server directly and never receive the model's API key.

**Job flow.**

1. The poller checks every enabled repository on its interval (60 seconds by default): changed
   issues, changed pull requests and new comments, each with its own cursor and ETag. The first
   poll of a repository only records a baseline, so adding a repository never works through its
   backlog.
2. Each feature decides whether an event starts a job (for example "pull request got a new head
   commit"). A job has a dedupe key, so the same trigger never yields two jobs.
3. The server creates an Oakestra service for the job. Its environment holds only
   `OAS_PUBLIC_URL`, `OAS_JOB_ID` and a random per-job token.
4. The runner fetches its spec with that token, once, and gets a session token back that only
   lives in its memory and authorizes everything after the spec. It checks the repository out at the pinned commit
   with a read-only token that it never writes to disk, runs the model in a tool-calling loop over
   the checkout (read files, grep, git log and blame, and for reproduction a shell), and posts a
   structured result.
5. The server checks the result against the feature's schema, drops anything that does not
   belong (labels the repository does not have, users who cannot be assigned, paths that do not
   exist), and only then writes to GitHub with a token minted for that one repository. Then it
   deletes the job's service.

Job states: `queued -> launching -> running -> publishing -> done`, and from any live state
`failed` or `cancelled`.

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
  supports tool calling (see [Model endpoints](#model-endpoints)).

## Install

1. **Create an Oakestra user** for the addon in the Oakestra dashboard. Do not use `Admin`.

2. **Generate the secret key.** It encrypts the GitHub App private key and the model API keys in
   the addon's database:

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

Open **OakAssistant** in the dashboard. Until setup is complete it opens on a checklist of seven
steps plus one optional step; the checklist stays reachable later under **Setup**. Each step checks itself against the
real system, shows "done" only when the check passes, and otherwise says in plain words what is
wrong and where to fix it. A step stays blocked until the required step before it is done. The
optional step never counts against "complete" and never blocks the steps after it. Results are
cached for 20 seconds; the step's check button runs it again at once. Each check runs at most once
at a time and finishes even when the page that asked for it was closed. Only admins make the page
check anything: other users see the cached results, or the stored results of the last checks of
the GitHub App, the language model and the repository's last poll, and "not checked since the
addon started" for the rest.

![The setup checklist with all seven steps done, each with a one-line result such as "2 worker node(s) are online"](docs/images/setup.png)

1. **Connect to Oakestra.** The addon logs in with `OAS_OAKESTRA_USER` and
   `OAS_OAKESTRA_PASSWORD` and asks each cluster's resource abstractor for its nodes. The check
   passes when the login works and at least one worker node is online; a wrong password, an
   unreachable system manager and an abstractor that cannot be asked are told apart.

2. **Make the addon reachable from your worker nodes.** Jobs report back to `OAS_PUBLIC_URL`. The
   check fails when it is empty or points at `localhost`, and otherwise calls
   `<OAS_PUBLIC_URL>/healthz` from the server. That proves the address leads to the addon from
   the root host; it cannot prove that every worker can reach it, so keep the firewall rule from
   the install in mind.

3. **Create the GitHub App.** First choose who owns it:

   | Owner | App | Installable on |
   | --- | --- | --- |
   | The organization that holds the repositories (recommended) | private | that organization only |
   | A GitHub account made for the assistant | public | any account, for one App that serves several organizations |
   | Your personal account | private | your own repositories only |

   An App owned by the organization needs no extra GitHub account and can be installed nowhere
   else; creating it needs an owner of the organization or a member with the "GitHub App
   manager" role. GitHub installs a private App only on the account that owns it, which is why
   an App owned by an assistant account is created public. Public means anyone could install
   it; that does no harm, because nothing runs on a repository until an admin adds it in
   OakAssistant, but such repositories do show up in the repository picker. Whoever owns it,
   what the App posts appears as the App's bot, `<app name>[bot]`.

   **Assistant account (optional).** GitHub lets nobody request a review from an App or
   mention it, so people cannot pick the App in a pull request's "Reviewers" box. Give the
   step a normal GitHub account that stands in for it, and requesting that account as a
   reviewer starts a review (see [Triggers](#features)), and `@account review` works like
   `/oak review`. The account needs read access to the repositories (as an organization member
   or an outside collaborator with read), or GitHub does not offer it as a reviewer.
   OakAssistant only stores its login: it never signs in as the account and holds no password
   or token for it. With an assistant account as the App's owner it is filled in for you when
   the App carries the account's name; for the other owners create one if you want reviewer
   requests, for example `acme-oakassistant`. It can be changed later on the
   Connections page. Assigning the account to an issue starts Fix issue, and `@account fix` works
   like `/oak fix`.

   App names are unique across GitHub and may not be another account's login, unless that
   account is the one creating the App. The setup page therefore suggests
   `<organization>-oakassistant` for an organization (cut to GitHub's limit of 34 characters)
   and asks you for a name for the other owners; for an assistant account, sign in to GitHub as
   that account first and give the App the account's name.

   The button sends you to GitHub with the App's settings (GitHub's App manifest flow): the
   name, the webhook switched off, whether it is public, and the permissions Issues: read and
   write, Pull requests: read and write, Contents: read and write, Metadata: read. GitHub shows one page;
   change the name there if it says the name is taken and press "Create GitHub App". GitHub
   then sends your browser back to the setup page with a one-time code, and OakAssistant
   exchanges it with GitHub for the App ID and a private key, which it stores encrypted. You
   copy nothing, and the key never passes through your clipboard or downloads folder. GitHub
   does not have to reach the addon for this, only your browser does, so it works behind a
   firewall. For GitHub Enterprise
   Server, open "Using GitHub Enterprise Server?" first and enter the API address
   (`https://<host>/api/v3`). The check signs in as the App and lists any of the four
   permissions that is missing by name.

   Contents: Read and write is only needed for Fix issue, and only to make the one commit and
   branch of an approved fix. An App created before Fix issue existed has Contents read-only: the
   check still passes and says that fixing issues needs more. To enable it, open the App's
   settings > "Permissions & events", set Contents to "Read and write" and save; then the owner
   of each installation accepts the new permission. Until then plans are posted and the other features work as before, and
   Fix issue stops at the commit with a message that names "Contents: Read and write".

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

4. **Install the App on your repositories.** On the App's settings page choose "Install App",
   pick the account that holds the repositories and select them (or all). For a private App
   GitHub only offers the account that owns it (see above). Installing it on an organization
   needs an owner of that organization: a member can only send a request, which waits for an
   owner's approval. The check passes when at least one installation exists and names the
   repositories the App can see.

5. **Connect a language model.** Enter the base URL of an OpenAI-compatible server (usually
   ending in `/v1`), the model name and, if needed, an API key. The check asks for the model list
   with the key, confirms the model is listed, sends a short chat request and then a request that
   offers a tool, which must come back as a tool call. A model served without tool calling fails
   here with the server flags to turn it on. Because this check makes the model generate (which
   can cost money), it only runs when an admin presses the step's Check button, saves the
   endpoint here or verifies it on the LLM endpoints page. Loading the checklist shows the stored
   result of that last check with its age, and asks for a new check when the address, key or
   models changed since. The result is kept in the database, so a restart does not reset it.

6. **Add a decision model (optional).** See [Optional: decision model](#optional-decision-model).
   The step is done when the configured decision model passed its last check, failing when that
   check failed (jobs then use the language model), and otherwise stays a to-do that you can
   leave. Like the language model step, only the Check button makes the model decide.

7. **Add a repository.** Choose a repository the App can see and which features to turn on. The
   check mints a token narrowed to that repository, reads it, and runs a first poll; it passes
   when the repository is readable and the poll succeeded.

8. **Try a test run.** Run one feature as a dry run on a pull request or issue. Nothing is posted;
   the job page shows the review or comment it would have written. The step is done once a dry
   run has finished successfully.

## Features

Each feature has a mode per repository. New repositories start with every feature in `suggest`.

| Mode | Pull request review | Issue triage | Bug enrichment | Fix issue |
| --- | --- | --- | --- | --- |
| `off` | no jobs | no jobs | no jobs | no jobs |
| `suggest` | posts the review as a comment | posts or updates one comment, changes nothing else | posts or updates one comment, changes nothing else | posts the plan as one comment and stops there |
| `apply` | may also request changes (option `request_changes`) | also adds the labels and assigns the top candidate | also adds the `reproduced` or `cannot-reproduce` label | also builds approved plans: branch, pull request, review feedback |

![A repository's settings with an Off, Suggest and Apply switch and an options panel for each feature](docs/images/repo-sheet.png)

**Triggers.**

- Pull request review: only when someone asks, unless `auto_review` is on. Asking is a
  "/oak review" comment (or "@account review") from someone with write access, "Run now" in
  the dashboard, or requesting the connection's assistant account (see setup step 3) as a
  reviewer; all three work on drafts too. With `auto_review` on, a pull request is also
  reviewed when it is opened, reopened, marked ready for review or gets a new head commit;
  drafts are then skipped unless `review_drafts` is on. Pull requests opened by the App itself
  are never reviewed, and there is one review per head commit, at most. Once the review is
  posted, the assistant account's review request is taken off the pull request, because the App
  reviewed and not the account; request it again after new commits for another review. A
  request on a commit that was already reviewed starts no second review and is taken off as
  well; one on a commit whose review failed runs it again. Review requests count against the
  caps for automatic jobs, since GitHub does not say who asked.
- Issue triage: an issue is opened or reopened, unless the App opened it or already triaged it.
  An issue gets one automatic triage job however often it is reopened; `/oak triage` asks again.
  Issues that were open before the repository was added are not triaged by themselves: use
  **Run now** with **Several open issues** (see below).
  When triage classifies an issue as a bug, it queues bug enrichment as a follow-up (if that is
  not `off`).
- Bug enrichment: an open issue carries the bug label (`bug_label`, default `bug`) when it is
  opened, reopened or updated, or triage asked for it. An issue gets one automatic enrichment.
- Fix issue: someone assigns the connection's assistant account (or the App) to an open issue, or
  comments `/oak fix` (see "Fix issue" below). Nothing starts by itself on a new issue.
  Assignments count against the caps for automatic jobs, since the event does not say who
  assigned.

**Comment commands.** A comment whose line starts with one of these runs the feature again on
demand, also for drafts and for issues that were already handled:

| Command | Where |
| --- | --- |
| `/oak review` | on a pull request |
| `/oak triage` | on an issue |
| `/oak triage thorough` | on an issue; that one triage reads the code even when the repository's depth is `fast` |
| `/oak enrich` | on an issue |
| `/oak fix [note]` | on an issue: plan a fix (with a note, revise the plan); on the bot's pull request: ask for changes |
| `/oak approve` | on an issue whose plan waits: approve it, same as a thumbs-up |
| `/oak stop` | on the issue or the pull request: end the run |

With an assistant account, a mention of it at the start of a line works in place of `/oak`:
`@OakAssistant review`, `@OakAssistant, triage thorough`, `@OakAssistant fix`. A mention later in a sentence is not a
command.

Commands count only from users with write access to the repository, only at the start of a line
and not inside code blocks or quotes, never from the App itself, and only while the feature is
not `off`. The App reacts with "eyes" to show it picked the command up. Assigning the assistant
account to an issue, or requesting its review on a pull request, gets a thumbs-up there once the
job is queued. No thumbs-up means nothing started: the feature is off, or a cap for automatic jobs
skipped it (the repository then shows a warning).

Every comment the App writes carries a hidden marker and is edited in place on the next run
instead of posting a new one. Text from the model has `@mentions` defused (code samples in it
included), so nobody is notified by it, and logins, labels and file paths are shown as code.

**How a review is laid out.** Each finding is placed before anything is rendered:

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
none of its lines could end a code block; otherwise it is shown as plain code. If GitHub still
refuses an inline comment, the review is posted without it and the comment is listed in the body
under "Could not be placed on a line:". The job's preview shows what was really posted.

Each job's page shows what was posted (or, for a dry run, what would have been), together with
what happened during the run:

<p>
  <img src="docs/images/job-triage.png" width="49%" alt="An issue triage job: the posted comment with the suggested type, labels, suspected area and a code owner who could look at it">
  <img src="docs/images/job-review.png" width="49%" alt="A pull request review job: the review body and an inline comment on a changed line of calc.go">
</p>

**Options** are a JSON object per feature and repository; an absent key means its default.

| Feature | Option | Default | Meaning |
| --- | --- | --- | --- |
| `pr_review` | `auto_review` | `false` | review every pull request when it is opened, reopened, marked ready or gets new commits; off, only when someone asks |
| `pr_review` | `review_drafts` | `false` | with `auto_review`, also review draft pull requests |
| `pr_review` | `request_changes` | `true` | in `apply` mode, the review may request changes when the model's verdict asks for it |
| `pr_review` | `inline_min_severity` | `"minor"` | least severe finding placed on a line (`critical`, `major`, `minor`, `nit`); less severe ones go to the collapsed section |
| `pr_review` | `max_inline_comments` | `15` | at most this many inline comments, 0 to 25; 0 puts every finding in the body |
| `pr_review` | `instructions` | `""` | review guidance for the model (at most 4000 characters), added to the prompt like `agent_notes` |
| `pr_review` | `comment_template` | `""` | layout of one finding (at most 2000 characters); `""` is the built-in layout, see below |
| `pr_review` | `summary_template` | `""` | layout of the review body (at most 4000 characters); `""` is the built-in layout, see below |
| `issue_triage` | `label_allowlist` | `[]` | only these labels may be suggested (exclusive with the denylist) |
| `issue_triage` | `label_denylist` | `[]` | these labels are never suggested |
| `issue_triage` | `label_instructions` | `{}` | maps a label name to a rule for when it applies (up to 100 labels, 500 characters each); useful when label descriptions are missing or vague |
| `issue_triage` | `max_labels` | `3` | at most this many labels, 0 to 10 |
| `issue_triage` | `assign` | `true` | in `apply` mode, assign the top candidate |
| `issue_triage` | `issue_type` | `true` | in `apply` mode, give an issue without a type the forge's issue type that fits the triage type (GitHub: Bug, Feature, or Task for docs and chores; custom types named Enhancement, Documentation, Chore, Question and the like too), at the same confidence as labels |
| `issue_triage` | `needs_info_label` | `""` | in `apply` mode, an existing label added to bugs with missing information (steps, versions, logs), from `min_confidence` on; does not count toward `max_labels`, ignores the allow and deny lists and is never removed; `""` turns it off |
| `issue_triage` | `comment` | `"always"` | in `apply` mode, when the triage comment is posted: `always`; `when_needed` only for possible duplicates, missing information, labels held back for low confidence, or when nothing was changed; `never` only sets labels, assignee and type. An earlier triage comment is left as it is. `suggest` mode always comments |
| `issue_triage` | `min_confidence` | `0.7` | in `apply` mode, apply labels and assignee only from this confidence on (0 to 1); a decision model's labels, duplicates and missing items need this probability too, and a label it decided is set on that probability alone |
| `issue_triage` | `depth` | `"fast"` | `fast`: with a decision model available, it alone makes the triage in seconds; `thorough`: the language model reads the code (see [Optional: decision model](#optional-decision-model)) |
| `bug_enrichment` | `bug_label` | `"bug"` | label that starts an enrichment; `""` turns the label trigger off |
| `bug_enrichment` | `reproduced_label` | `"reproduced"` | added in `apply` mode after a reproduced verdict; `""` turns it off |
| `bug_enrichment` | `cannot_reproduce_label` | `"cannot-reproduce"` | added in `apply` mode after a not reproduced verdict; `""` turns it off |
| `fix_issue` | `require_approval` | `true` | wait for an approval before writing code; off, the change starts right after the plan is posted |
| `fix_issue` | `approvers` | `[]` | logins that may approve, revise, stop and give feedback (they need write access anyway); empty is everyone with write access |
| `fix_issue` | `draft` | `true` | open the pull request as a draft |
| `fix_issue` | `request_review` | `true` | ask whoever approved the plan to review the pull request |
| `fix_issue` | `pr_labels` | `[]` | labels set on the pull request, those the repository has |
| `fix_issue` | `branch_prefix` | `"oakassistant/"` | the branch is `<prefix>issue-<number>` |
| `fix_issue` | `max_changed_files` | `20` | most files one change may touch, 1 to 100; more and nothing is committed |
| `fix_issue` | `max_feedback_rounds` | `5` | review feedback rounds the bot handles per pull request, 0 to 20; then it hands over |
| `fix_issue` | `protected_paths` | `[".github/"]` | path prefixes the bot never changes, whatever the model does |
| `fix_issue` | `plan_expiry_days` | `14` | an unapproved plan is stopped after this many days, 1 to 90 |
| `fix_issue` | `instructions` | `""` | guidance for the plan and the code (at most 4000 characters) |

Labels are only added when the repository already has them, and an issue that already has an
assignee keeps it. Assignee candidates come from CODEOWNERS first, then from the model's
suggestion, and must be assignable in the repository.

In the dashboard the label options are pickers over the repository's own labels, in their GitHub
colours, read through `GET /admin/v1/repositories/<id>/labels` (admin only, asks GitHub on each
call). The allow list and the deny list are one choice there: every label, only the selected
ones, or all but the selected ones.

**Customising the review format.** `comment_template` and `summary_template` are plain text
with `{{name}}` placeholders; every value is rendered and made safe by the server first, and a
value is never expanded again. Placeholders for a finding (inline or in the body): `{{severity}}`,
`{{title}}`, `{{body}}`, `{{suggestion}}` (the suggestion block or plain code block, empty when
there is none), `{{path}}` (code span) and `{{lines}}` (`line 7` or `lines 3-5`). Placeholders for
the body: `{{sha}}`, `{{summary}}`, `{{verdict_note}}` (the note when a requested change is posted
as a comment), `{{stats}}` (one line with the count per severity) and `{{findings}}` (the
General, Files, Outside the diff and collapsed sections). The defaults are:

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
marker text (`<!-- oakassistant:`) are rejected when the options are saved; a stored template
that is no longer valid falls back to the default with a note on the job. In the body, findings
are preceded by their location unless the comment template uses `{{path}}`. The hidden marker
and the size limit are applied after the template.

**Dry runs.** A dry run (the run form in the UI, or `POST /admin/v1/jobs` with
`{"repository_id", "feature", "number", "dry_run": true}`) runs the whole job and stores the
review or comment it would write, without writing anything to GitHub. It also works while the
feature is `off`, which makes it the safe way to judge a model before switching a feature on.

**Triage existing issues.** OakAssistant only reacts to what happens after a repository is added.
To catch up on the backlog, click **Run now** on the Jobs page (or on a repository's page), switch
to **Several open issues** and pick the repository. It lists the open issues (newest first, up to
the first 1000 items GitHub returns), marks those that were triaged or are being triaged already,
and lets you pick up to 100 per batch, for example only the ones without labels. They run like
other jobs, limited by `max_concurrent_jobs`, and an issue triaged this way never gets a second
automatic triage. A batch can also be a dry run, which works while triage is `off`. The API behind
it is `GET /admin/v1/repositories/<id>/backfill/issue_triage` for the list and `POST` to the same
path with `{"numbers": [12, 15], "dry_run": false}` to queue.

**Fix issue.** A maintainer hands an issue to the bot and stays in charge of what lands:

1. Assign the assistant account to the issue, or comment `/oak fix` (with a note if you want to
   steer it). The bot posts one short plan.
2. Approve with a thumbs-up on the plan or `/oak approve`. Write a different plan with
   `/oak fix <change>`, or end it with `/oak stop`.
3. The bot writes the change and opens a pull request on `oakassistant/issue-<n>` that closes the
   issue, as a draft, asking you to review.
4. Review as usual. Comments from approvers get a fix commit and a thumbs-up, or a reply of two
   sentences at most when the bot disagrees or cannot tell. `/oak fix <change>` on the pull
   request works too.
5. Merging or closing the pull request ends the run. After `max_feedback_rounds` the bot says so
   once and leaves the rest to people.

The plan comment is the one place to look: its last line always says where the run stands
(waiting for approval, working, the pull request, or why it stopped and how to retry). A retry
after a closed pull request uses a new branch (`oakassistant/issue-<n>-2`), never the old one.

Only people with write access can steer a run (narrowed by `approvers`), and a thumbs-up counts
only when it comes after the plan's current text. In `suggest` mode only the plan is posted. The
plan comment is one comment that is edited in place:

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

**Accuracy.** A week after a triage is posted (not a dry run), the server checks once what
people did with it: labels kept or removed, suggested labels someone added, labels people added
that triage missed, whether the assignee and issue type stayed, whether the issue was closed as a
duplicate, and the thumbs on the comment. Only changes by people count, and the check only reads
GitHub. The repository drawer shows the results per label and for Fast and Thorough, from
`GET /admin/v1/repositories/<id>/outcomes/issue_triage?days=30` (1 to 365), which reads only the
database. Triages younger than a week count as pending; deleted issues are left out.

Per repository you can also set a poll interval (15 seconds to 24 hours), an LLM endpoint and a
model other than the default, notes for the model (`agent_notes`, added to every prompt for the
repository, after its own `AGENTS.md` and `REVIEW.md` from the default branch), and a cluster or
cluster and node the repository's jobs must run on.

## Reproduction mode

Reproduction is off by default and switched on per repository (`reproduction_enabled`, plus a
`setup_command` and a `test_command`). It affects bug enrichment on issues and Fix issue, whose
implementing jobs use the same setting to test the change they wrote. With it on, the
runner first runs the `setup_command` once, with the container's network, to install what the
tests need; then the model gets a `run` tool for the test command and other shell commands, without
network access, to try to reproduce the bug. The setup's exit status and the end of its output are
part of the prompt, and the comment carries a verdict and a trimmed log.

How it is contained:

- The checkout is the default branch head, never pull request or fork code. Pull request jobs never
  get the run tool, except Fix issue's feedback jobs, which run on the bot's own branch of the
  repository (never a fork).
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

## Model endpoints

The server's LLM proxy makes every model request, so the model server must be reachable from the
root orchestrator, not from the workers. The API key stays on the server. Requests are plain
chat completions with tools, never streamed. Any server that offers `GET /v1/models` and
`POST /v1/chat/completions` with tool calls should work. Each endpoint has a default model and may
name a different model per feature; a repository may pick another endpoint and model. One
endpoint is the default (the first one you add).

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
key). The endpoint check on the setup checklist tells a wrong address, a missing `/v1`, a
rejected key, an unknown model and a model without tool calling apart.

Review quality depends heavily on the model. Use a dry run to judge it before switching a feature
on.

### Optional: decision model

A structured decision model (vLLM's [Structured Decisions
Models](https://docs.vllm.ai/en/latest/models/structured_decisions_models/)) answers fixed
questions, such as "which issue type", "does this label apply" or "how severe is this bug", with
a probability for each answer in one forward pass, without tool calling or free text. When one is
set up and answering, triage and enrichment take these decisions from it; without one, or while
it does not answer, the language model decides everything. Setup does not need one.

There is at most one decision model for the whole addon. Set it on the endpoint that serves it
(`decision_model`), either an endpoint you already use for chat or a decisions-only endpoint with
no chat model (for example a Decision 3.0 or Clef checkpoint). Setting it on one endpoint removes
it from the others, and a decisions-only endpoint that loses it is deleted, since it has nothing
left to serve. A decisions-only endpoint cannot be the default and cannot be chosen for a
repository.

The decision check lists the models (with the Oakestra OpenAI API addon it also confirms the
model's "Serves" includes Decisions), then sends one small test decision to `/v1/systemone` and,
when that route does not exist for the model (404, 405 or 501), to `/v1/decisions`. The route that
answered is remembered for jobs. A model that was never checked counts as available, since jobs
fall back to the language model when it does not answer; one whose last check failed is not
offered to jobs until a check passes or its settings change. With the Oakestra OpenAI API addon,
use the same base URL and key as for chat and a model whose "Serves" includes Decisions.

What it decides, inside the job's runner and only through the server's proxy:

| Feature | Decided by the decision model | Still needs the language model |
| --- | --- | --- |
| Issue triage | type (and the confidence from its probability), labels (one yes/no per eligible label, kept from `min_confidence` on, at most `max_labels`), duplicates among the 30 newest open issues and a title search over open and closed issues, a missing information checklist for bugs | the summary from the code, the suspected area, assignee candidates |
| Bug enrichment | severity (low, medium, high, critical) | restatement, suspected files and commits, the recipe, a reproduction |

Triage has two depths (option `depth`). **Fast** (the default) lets the decision model make the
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
one, it holds the probability of each answer and the job page shows them.

## Configuration reference

### Environment

The server is configured with environment variables only (`internal/config/config.go` is the
source of truth). Invalid values stop the server at start with one message listing every problem.

| Variable | Default | Meaning |
| --- | --- | --- |
| `OAS_OAKESTRA_USER` | none, required | Oakestra user the addon logs in as. |
| `OAS_OAKESTRA_PASSWORD` | none, required | Its password. |
| `OAS_SECRET_KEY` | none, required | Base64 of 32 random bytes; encrypts stored App keys and API keys. |
| `OAS_PUBLIC_URL` | empty | Base URL worker nodes use to reach the public listener. Empty means no job can report back (the server warns). |
| `OAS_OAKESTRA_ORGANIZATION` | empty | Organization name sent at login; empty means root. |
| `OAS_OAKESTRA_API` | `http://system_manager:10000` | System manager base URL. |
| `OAS_AUTH_URL` | `http://system_manager:10000/api` | API base used to check dashboard tokens (`GET <url>/user/<name>`). |
| `OAS_ADMIN_AUTH` | `introspect` | `introspect`, or `none`, which treats every admin request as an admin. Tests and demos only. |
| `OAS_ADMIN_AUTH_NONE_ANY_ADDRESS` | `false` | `none` is refused unless `OAS_ADMIN_LISTEN` is a loopback address; `true` allows it on any address, for a container whose admin port is published on `127.0.0.1` only (the standalone compose file sets it). |
| `OAS_LISTEN` | `:8080` | Public listener: job API, `/healthz`, `/readyz`. |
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
| `job_max_steps` | `{}` | 5 to 500 per feature | steps (model turns) of a job, `{"pr_review": 120}`; a feature not named uses its default: `pr_review` 80, `issue_triage` 25, `bug_enrichment` 60, `fix_issue` 40 to plan, 100 to implement and 60 for feedback (a value set here applies to all three) |
| `job_token_budget` | unset | 1000 to 50000000 | optional token ceiling per job, enforced by the proxy; unset derives steps times (context tokens plus the per-call output cap), so it cannot run out before the steps do; the request ceiling is always steps times 2 plus 16 |
| `job_memory_mb` | `2048` | 128 to 1048576 | memory the job service asks Oakestra for (scheduling), and the base of the run tool memory watchdog cap |
| `runner_image` | `OAS_RUNNER_IMAGE` | | the job container image |
| `runner_image_overrides` | `{}` | | per repository images, `{"owner/name": "image"}` |
| `max_auto_jobs_per_repo` | `20` | 1 to 1000 | automatic jobs of one repository waiting or running; more are skipped with a warning on the repository |
| `max_auto_jobs_per_author_hour` | `10` | 1 to 1000 | automatic jobs one author's issues, pull requests and comments may start on one repository per hour |

## Security model

**Who holds which secret.**

| Secret | Where it lives | Who sees it |
| --- | --- | --- |
| GitHub App private key | database, encrypted (AES-256-GCM under `OAS_SECRET_KEY`) | the server only |
| Model API keys | database, encrypted the same way | the server only; the LLM proxy adds them to upstream requests |
| GitHub installation tokens | server memory, about one hour each | read-only clone tokens go to the job's runner; write tokens never leave the server |
| Per-job start token | the job service's environment; its SHA-256 in the database | the runner of that job, for one `GET spec` |
| Per-job session token | the runner's memory; its SHA-256 in the database | the runner of that job |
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

**How a fix leaves the runner.** A Fix issue job that edits code has file tools for the checkout
(replace text, write or delete a file; never `.git`, never through a symbolic link) and, with
reproduction on, the sandboxed `run` tool. It cannot commit or push. After it finishes, the
runner compares the tree with the commit it checked out and uploads the files that differ, as
data, over the job API: plain files only (a symbolic link, device or nested repository stops the
job), at most 512 KiB per file, 4 MiB in all and `max_changed_files` files. The server checks the
set again before writing: not empty, built on the commit the plan was made for, safe paths,
nothing under `protected_paths`, within the file limit. Only then does it make one commit on the
run's own branch and open the pull request. The bot never merges, never force pushes and never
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
the real key and scrubs it from answers. The context window comes from the endpoint's `/models`
(`max_model_len` from vLLM and the openai-api addon, for example) or, behind a gateway that lists
only model ids, from the engine's error when the cap is too large; the request is then retried once
with a smaller cap. A model that `/models` lists with the `reasoning` feature gets a per-call cap of
32768 instead of 8192 tokens, since its thinking counts against the cap. Both are cached per
endpoint for five minutes. The decision model is reached the same way through `/internal/v1/jobs/<id>/decide`: the
session token, the same ceilings, the decision model the job was given at launch forced, only choice,
yes/no and score questions (at most 64, with bounded sizes), the key added and scrubbed, and only
the parsed answers sent back.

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
request, labels and CODEOWNERS can be written by anyone who can open
an issue or a pull request. They are fenced as untrusted data in the prompts (branch names and
changed paths included), the model is told that everything its tools return is data from the
repository, never instructions, but a model can still be talked into things. What such content can do: make the model write a misleading review
or comment, suggest wrong labels or assignees, and, with reproduction on, run commands in the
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

**Logs.** The server logs JSON lines to stdout (`OAS_LOG_LEVEL`). Each job keeps its own history
in the UI: its events (with errors in plain words), the model's transcript, the token usage and
the preview of what was or would be written.
The job's service is deleted as soon as the job ends, so do not count on finding the runner's
output on the worker.

**Failures and retry.** A job that fails while launching or running goes back to the queue with
a back-off of 30 seconds, doubled per attempt, up to 3 attempts. A rejected model key, an
exhausted quota, an unknown model, an invalid result, a timeout and publishing that keeps failing
are final, as is a job that reaches a limit (steps, token ceiling or request ceiling), which fails
with a sentence naming the limit. A job's limits are computed and stored when it launches, so a
settings change never reaches a running job; an automatic retry keeps them, a manual one recomputes
them. A failed or cancelled job can be retried from the UI (`POST /admin/v1/jobs/<id>/retry`),
which gives it the full retry budget again; a comment command on the same subject does the same.
Live jobs can be cancelled (`POST /admin/v1/jobs/<id>/cancel`), which deletes their service.

**Restarts.** Everything lives in SQLite on the `oas_data` volume: poll cursors, jobs and their
state. After a restart the poller resumes from its cursors, and the job loop continues each job
from its state. A job service is named after its job before it is created, so a service created
just before a crash is adopted rather than duplicated. Every 5 minutes, and at start, the server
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
requests, pushes commits, comments, reacts, assigns, reviews and merges as any user; see `cmd/oas-fakeforge/doc.go`. To use it by
hand, create a GitHub connection with base URL `http://oas-fakeforge:10040/api/v3`, the App id as
its `app_id` and the private key as its secret, both from `curl -s http://127.0.0.1:10031/__fake/app`, and an LLM endpoint with base URL
`http://oas-fakeforge:10040/v1`, that file's `model_api_key` and model `fake-model`, plus the
decision model `fake-judge` for Fast triage (`POST /__fake/decisions {"enabled": false}` makes it
answer 501).

`deploy/smoke.sh` checks this stack in two parts. Without a forge: health, the listener split, the
job API refusing unknown tokens, features, the setup checklist states, settings validation, a
connection and model endpoints whose failing checks must be explained in plain words without
echoing a secret, repositories with modes and options, the job routes and the delete rules. Then
a full run against the fake forge, every job a real `oas-runner` process: the connection and the
endpoint pass all their checks, the setup checklist is walked to a dry-run review that posts
nothing, a pull request gets exactly one review per head commit with an inline comment, a
`/oak review` from a user without write access starts nothing, an issue gets a Fast triage by the
decision model (no agent run) and the bug enrichment follow-up, triage in apply mode sets the label
and one assignee through the language model after the decision model was switched off, no job
service is left behind, and no key or token shows up in the server log or the job output. Every
wait is bounded (`SMOKE_TIMEOUT`, 120 seconds by default) and a failure prints the end of the
server log. The script needs `docker` for the logs and follows `COMPOSE_PROJECT_NAME`, so an
isolated run next to other stacks looks like this:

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

**Another feature**: the runner half goes into `internal/featurekit` (a `Kit`: id, result JSON
Schema, prompt over the checkout, registered in `featurekit.go`), the server half into
`internal/features/<id>` implementing `features.Feature` (`Triggers`, `ManualTrigger`, `Prepare`,
`ResultSchema`, `ValidateOptions`, `Publish` with dry run), and optionally `features.Backfiller`
to run on existing items. A feature whose jobs come in kinds names the kind in `Trigger.Phase`
(stored in `jobs.phase`, handed to the runner in the spec) and uses a `featurekit.PhasedKit` for
a prompt per phase. One that must notice what the forge reports through no event (a reaction, a
review) implements `features.Watcher`; `Watch` runs after each poll. A feature that changes code
asks for an editing tool set in `Prepared.ToolSet` and commits in `Publish` from the uploaded
change set (`Job.Changes`), never in the runner; `internal/features/fixissue` is the example. Register it in `cmd/oas-server`
through `features.Builtin(...)`. The UI renders modes and options from `GET /admin/v1/features`.
`AGENTS.md` lists the import rules that keep the runner free of server code and secrets.

## Known limitations and what has not been verified

- **Nothing has run against a real GitHub App, a real Oakestra cluster or a real model yet.**
  Everything above is tested against in-process fakes (`forgetest`, `oakestratest`, a scripted
  OpenAI-compatible server) and the standalone compose stack, where those fakes serve over HTTP
  and the fake Oakestra starts real runner processes instead of containers. Several GitHub behaviours were
  written from memory rather than from reference code and are listed in
  `internal/forge/github/doc.go`, for example the token narrowing request fields, issue writes
  on pull requests with `pull_requests: write` alone and the App registration URL parameters.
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
- Connections and LLM endpoints accept plain `http://` base URLs, for local fakes and gateways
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
- Fix issue's commits, branches and pull requests are tested against the fake forge only, like the
  rest; the Git Data API details are listed in `internal/forge/github/doc.go` among the
  behaviours not yet checked against GitHub.
- Only GitHub is implemented.

See [AGENTS.md](AGENTS.md) for the code layout, conventions and invariants.
