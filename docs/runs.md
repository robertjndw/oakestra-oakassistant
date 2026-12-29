# Runs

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

## Dry runs

A dry run (admin only: `POST /admin/v1/workflows/{id}/runs` with
`{"repository_id", "kind": "issue" or "pull", "number", "dry_run": true}`) runs the whole workflow
on one item and shows what each writing step would have written, without writing anything to the
forge, reactions included. A wait ends a dry run with a
note saying what a real run would wait for; a delay is passed at once with a note. It also works on a disabled workflow, which makes it
the safe way to judge a model and a definition before switching one on. `if_running` ignores dry
runs, and they take no events. **Run now** also starts a schedule once, without moving its next time.
It always runs the saved version, also while the page has unsaved changes.

## Triage existing issues (backfill)

OakAssistant only reacts to what happens after a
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

## Accuracy (outcomes)

A week after a triage workflow wrote to an issue (its comment, labels, assignee or type; not a dry run), the
server checks once what people did with it: labels kept or removed, suggested labels someone
added, labels people added that triage missed, whether the assignee and issue type stayed,
whether the issue was closed as a duplicate, and the thumbs on the comment. Only changes by people
count, and the check only reads the forge. A check that fails is tried at most five times, an
issue that is gone is left out, and nothing older than 60 days is checked. The results per
label and for Fast and Thorough come from `GET
/admin/v1/workflows/{id}/outcomes?repository_id=&days=30` (`days` 1 to 365), which reads only
the database. Triages younger than a week count as pending.

## Repository settings

Per repository you can also set, on its page under **Integrations** (`integrations/repositories/<id>`),
whether it is paused (a paused repository is not polled), a poll interval (15 seconds to 24 hours), a
model server and a model other than the default, notes for the model (`agent_notes`, added to every prompt for the
repository, after its own `AGENTS.md` and `REVIEW.md` from the default branch), and a cluster or
cluster and node the repository's jobs must run on.
