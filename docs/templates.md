# Built-in workflows

Six templates cover a repository: review, triage, enrichment and three for fixing issues. As
shipped each only comments, except the two fix templates, which also write code to a branch of
their own. To make a template do more, add steps or events (see [Making a template do
more](#making-a-template-do-more)); to make it do less, delete them.

| Template | Starts on | What it does |
| --- | --- | --- |
| `review` (Pull request review) | a review request for the assistant's account, `/oak review` on a pull request | One review per head commit, posted as a comment with inline comments on changed lines. It never approves; with `request_changes` off (the default setting) it never requests changes either. Afterwards it takes the assistant account's review request off the pull request. |
| `triage` (Issue triage) | an issue is opened or reopened, `/oak triage` (`/oak triage thorough`) | One triage comment, edited in place on later runs: type, labels from the repository's own, likely duplicates, a suggested assignee. It words the comment from the issue as it is when it posts. A bug starts the Bug enrichment workflow on the same issue (delete the `enrich` step to start none). No settings. |
| `enrichment` (Bug enrichment) | an issue with the `bug` label is opened, reopened or updated, triage found a bug, `/oak enrich` | One comment, edited in place: what is missing, suspected files and commits, a reproduction recipe and, with [reproduction](reproduction.md) on, a verdict. No settings. |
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

## Making a template do more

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

## How a review is laid out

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

## Fix issue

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

Tests run only where the repository has [reproduction](reproduction.md) switched on with a
test command; otherwise the description says "Not run: no test command configured". The line
follows what the runner really did, not what the model claims. The title is a Conventional
Commit subject and the commit message refers to the issue.
