# Step types

Step types are of two kinds. **Agent** steps run a model in a job container on a worker node,
over a checkout, and park the run until the job ends. **Action** steps run on the server.
Only actions write to the forge, and only the server holds a write token. Every step type below
is in `GET /admin/v1/workflow-catalog`. Inputs marked "written out" must be literal text in the
definition (or a [setting](writing-workflows.md#settings-of-a-workflow), which is a constant the author wrote): where a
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

| Group | Step types |
| --- | --- |
| `agent` | [`agent.run`](#agentrun) |
| `review` | [`review.run`](#reviewrun), [`review.post`](#reviewpost) |
| `triage` | [`triage.run`](#triagerun), [`triage.post`](#triagepost) |
| `enrich` | [`enrich.run`](#enrichrun) |
| `fix` | [`fix.plan`](#fixplan), [`fix.post_plan`](#fixpost_plan), [`fix.implement`](#fiximplement), [`fix.answer_feedback`](#fixanswer_feedback), [`fix.push_and_reply`](#fixpush_and_reply), [`fix.hand_over`](#fixhand_over), [`fix.post_status`](#fixpost_status) |
| `forge` | [`forge.open_pull`](#forgeopen_pull), [`forge.comment`](#forgecomment), [`forge.add_labels`](#forgeadd_labels), [`forge.assign`](#forgeassign), [`forge.unassign_assistant`](#forgeunassign_assistant), [`forge.set_issue_type`](#forgeset_issue_type), [`forge.open_issue`](#forgeopen_issue), [`forge.list_items`](#forgelist_items), [`forge.get_item`](#forgeget_item), [`forge.changed_files`](#forgechanged_files) |
| `decide` | [`decide.ask`](#decideask) |
| `http` | [`http.request`](#httprequest) |
| `notify` | [`notify.send`](#notifysend) |
| `workflow` | [`workflow.start`](#workflowstart), [`workflow.call`](#workflowcall) |

## `agent.run`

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

## `review.run`

Reviews the run's pull request at its head commit with read-only tools.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `instructions` | `string` | `""` | The admins' guidance for the review, shown to the model as trusted text after whichever task prompt holds. Written out. At most 4000 characters. |
| `request_changes` | `boolean` | `false` | Tells the model that a request_changes verdict blocks the merge; off, it is told the verdict is posted as a comment. Set it as review.post's request_changes is. |

Outputs: `result` (review); `verdict` (string); `findings` (integer).

## `review.post`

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

## `triage.run`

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

## `triage.post`

Posts or updates the issue's triage comment. It says a label, the assignee or the issue type is set
only when the issue shows it, so put it after the steps that set them.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `draft` | `triage_draft` |  | The triage step's draft. Required. |
| `when` | `string` | `"always"` | always posts the comment; when_needed only when it says something the issue does not show (possible duplicates, missing information, labels not on the issue) or the issue shows nothing of the triage. Written out. One of `always`, `when_needed`. |

Outputs: `comment` (comment); `url` (string).

## `enrich.run`

Restates a bug report, lists missing information, suspects files and commits and, with reproduction
on, tries to reproduce it.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `reproduced_label` | `string` | `"reproduced"` | The verdict_label after a reproduced verdict; empty for none. Written out. At most 100 characters. |
| `not_reproduced_label` | `string` | `"cannot-reproduce"` | The verdict_label after a not reproduced verdict; empty for none. Written out. At most 100 characters. |

Outputs: `result` (enrichment); `comment` (string); `verdict` (string); `verdict_label` (string); `severity` (string).

## `fix.plan`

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

## `fix.post_plan`

Upserts the plan comment, the one comment the assistant keeps on the issue; for outcome cannot_plan
it says why.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `plan` | `fix_plan` |  | The plan step's plan. Required. |
| `next` | `string` | `"plan_only"` | What the comment's last line says follows the plan: plan_only, it is only a plan for people to build; ask_approval, how to approve it; build, that the assistant builds it now. It is only wording: the workflow's steps decide what happens. Written out. One of `plan_only`, `ask_approval`, `build`. |

Outputs: `comment` (comment); `url` (string).

## `fix.implement`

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

## `forge.open_pull`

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

## `fix.answer_feedback`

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

## `fix.push_and_reply`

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

## `fix.hand_over`

Once rounds reached max_rounds, says once on the pull request that people take over from here and
notes it on the plan; below it writes nothing.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `pull` | `pull` |  | The pull request. Required. |
| `branch` | `branch` |  | Its branch, named in the comment. Required. |
| `rounds` | `integer` | `0` | The rounds of feedback published: fix.push_and_reply's rounds. 0 to 100. |
| `max_rounds` | `integer` | `5` | The rounds the assistant answers before it hands over. Written out. 0 to 20. |

Outputs: `handed` (boolean).

## `fix.post_status`

Replaces the last line of the plan comment with where the run stands.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `status` | `string` |  | Which status line to write: building (no approval was needed), approved and opened while the run goes on; pull_ended once the pull request was merged or closed, read from the pull request; run_ended in finally, worked out from how the run ended (stopped, no plan, no pull request, expired, or nothing to add). Required. Written out. One of `building`, `approved`, `opened`, `pull_ended`, `run_ended`. |
| `by` | `login` |  | Who approved, for approved. |
| `pull` | `pull` |  | The run's pull request, when it has one. |
| `days` | `integer` | `14` | How long the plan waited for an approval, for an expired run. Written out. 1 to 90. |
| `posted` | `string` |  | The state of the step that posts the plan comment (steps.<id>.state). Once it ran, a status only edits that comment and never posts it again, so a comment somebody deleted stays deleted. |

## `forge.comment`

Posts a comment. Mentions in it never notify anyone.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `on` | `item` |  | The issue or pull request to act on; the run's item when left out. |
| `body` | `string` |  | The text. Required. At most 65536 characters. |
| `marker` | `string` |  | Keeps one comment per marker on the item and edits it in place on later runs. Written out. At most 64 characters. |

Outputs: `comment` (comment); `url` (string).

## `forge.add_labels`

Adds labels the repository has; unknown ones are dropped and named in the step's note. Never removes
a label.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `on` | `item` |  | The issue or pull request to act on; the run's item when left out. |
| `labels` | `list<string>` |  | The labels. Required. At most 100 characters; at most 20 entries. |

Outputs: `added` (list<string>).

## `forge.assign`

Assigns assignable users to an issue or pull request; anyone else is dropped and named in the preview.
Never unassigns.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `on` | `item` |  | The issue or pull request to act on; the run's item when left out. |
| `assignees` | `list<login>` |  | Who to assign. Required. At most 10 entries. |
| `only_if_unassigned` | `boolean` | `true` | Leaves an item that has an assignee alone. |

Outputs: `assigned` (list<login>).

## `forge.unassign_assistant`

Takes the assistant's own account and handle off the assignees, nobody else.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `on` | `item` |  | The issue or pull request to act on; the run's item when left out. |

## `forge.set_issue_type`

Gives an issue one of the forge's issue types.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `on` | `item` |  | The issue or pull request to act on; the run's item when left out. |
| `issue_type` | `string` |  | The type's name. Required. At most 100 characters. |
| `only_if_unset` | `boolean` | `true` | Leaves an issue that has a type alone. |

## `forge.open_issue`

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

## `forge.list_items`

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

## `forge.get_item`

Reads the issue or pull request as it is now; the run's own `item` stays as it was when the run
started. Use it after a delay or a wait. It writes nothing and works in dry runs; when the item was
deleted, the step and those that need it are skipped.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `on` | `item` |  | The issue or pull request to read; the run's item when left out. |

Outputs: `item` (item).

## `forge.changed_files`

Lists the files a pull request changes and says whether any match `paths`, without asking a model. It
writes nothing, works in dry runs and is skipped on an issue. A renamed file counts under both
its names.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `on` | `pull` |  | The pull request to look at; the run's item when left out. |
| `paths` | `list<string>` |  | Path patterns as in a CODEOWNERS file: `docs/**` for everything beneath docs, `*.go` for a name anywhere, `/*.md` for the top directory only. A file counts when any matches; every file does when left out. Written out. At most 200 characters; at most 50 entries. |

Outputs: `matched` (boolean; if `truncated` is also true, false means unknown); `count` (integer);
`text` (string: one line per matching file, never rendered); `truncated` (boolean).

## `decide.ask`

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

## `http.request`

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

## `notify.send`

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

## `workflow.start`

Starts another workflow on the same item, if it has the workflow.started trigger, under that
workflow's own dedupe key. A run started this way cannot start another.

| Input | Type | Default | Meaning |
| --- | --- | --- | --- |
| `workflow` | `string` |  | The workflow's name. Required. Written out. At most 100 characters. |

## `workflow.call`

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
