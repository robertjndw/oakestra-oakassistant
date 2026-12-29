# Writing a workflow

A definition is YAML (or the same structure as JSON). The server checks it when you save it, or
earlier with `POST /admin/v1/workflows/validate`, and answers every problem with a path such as
`steps[2].with.title` and a sentence that says what to do. An unknown step type, input or step id
names the closest one. The canonical form is JSON with every default filled in; the YAML export
decodes to the same definition.

## A first example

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

## Settings of a workflow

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

## Triggers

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

### Triggers without an item: webhook, schedule, form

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

## Conditions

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
[`forge.get_item`](step-types.md#forgeget_item), or end the run on closing with `cancel_on`.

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

## Templates and references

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

## Steps, wait, delay, repeat, end and finally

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
    end:                                # stops the run early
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

## The agent step

The `agent.run` step runs a task you write, as the model's only instruction, on a checkout of one
repository, or with `workspace: none` on its prompt alone: no checkout, no clone token, no tool
but returning its result, the default model server and runner image. A runner image older than
the server fails such a job and says why.

- The checkout is **always the default branch head** of the step's repository (its
  `repository` input, else the run's), never a pull request's head and never a fork, and the
  runner gets a read-only token for that repository alone.
- `tools` is a request: `read` (read files, grep, git history), `run` (also run commands, with
  the sandbox of [reproduction mode](reproduction.md), where the checked-out repository has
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

## A second example: the docs follow-up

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

## Rules a workflow author meets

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

## Limits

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
| `max_auto_runs_per_repo`, `max_auto_runs_per_author_hour` | 20 and 10 by default; see [Settings](configuration.md#settings) |
| backfill | 100 issues or pull requests per batch |

A step, a decision or an outcome check that calls out of the server has 2 minutes. After that it
is retried, except a decision, which fails the run. Up to four runs advance at the same time.
