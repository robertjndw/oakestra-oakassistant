# Security

Which secrets exist and who sees them, how a change gets from a job to GitHub, and what untrusted
content can and cannot do.

## Secrets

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

## Token scope

Every GitHub call uses an installation token minted for one repository
and only the permissions of that call. Runner containers only get a read-only contents token for
the checkout, passed to git through the environment and dropped after the checkout; it never
reaches the disk or `.git/config`. Publishing happens in the server. The only token with
`contents: write` is the one the server mints to make a fix's commit.

## How a change leaves the runner

A job that edits code (`fix.implement`, `fix.answer_feedback`, or an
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

## Per-job tokens

The job service's environment holds a random start token per job attempt.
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

## LLM proxy

The runner talks only to `/internal/v1/jobs/<id>/llm/v1` on the server. The proxy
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

## Repository instruction files

The bot follows `AGENTS.md`, `CLAUDE.md`, `CONTRIBUTING.md`
(also `.github/CONTRIBUTING.md`) and, for reviews, `REVIEW.md` from the repository root. It reads
them only from the head of the default branch, as a commit the server names when the job starts,
never from a pull request: a pull request that adds or rewrites one of them changes nothing about
how it is reviewed, and its copy is reviewed like any other file. Whoever can write to the
default branch can instruct the bot this way, nobody else can. The files rank below the notes and
instructions an administrator sets, and they cannot change the result format, the tools or any of
the server's checks below. A file counts up to 16 KiB and all of them together up to 32 KiB; a
symbolic link is followed once inside the repository (`CLAUDE.md` pointing to `AGENTS.md` is read
once).

## Untrusted repository content

Issue and pull request text, comments, the files in a pull
request, labels and CODEOWNERS can be written by anyone who can open an issue or a pull request.
They are fenced as untrusted data in the prompts (branch names and changed paths included), the
model is told that everything its tools return is data from the repository, never instructions, but
a model can still be talked into things. What such content can do: make the model write a misleading
review or comment, suggest wrong labels or assignees, and, with reproduction on, run commands in the
[sandbox](reproduction.md). What it cannot do: get a write token or the model key, write to GitHub
except through the server's checks (labels must exist in the repository, assignees must be
assignable, nothing is ever removed, no approvals, at most one review per head commit), notify
people through `@mentions`, or touch another repository. Pull request code is read, never run,
except the bot's own branch when it answers review feedback with reproduction on.

## The addon definition

The Oakestra addons engine stores the manifest's `environment` in the
addon definition, and in the engine versions checked so far serves definitions without
authentication. Anyone who can reach the marketplace API can then read `OAS_SECRET_KEY` and the
Oakestra password. Keep the marketplace and addons-manager ports reachable for administrators
only, give the addon's Oakestra user nothing beyond what it needs, and remember that the secret
key protects the database at rest, not against someone who can read both the definition and the
volume.

## Admin access

The admin API runs on its own listener that the manifest does not publish; the
UI container reaches it. Every request needs a valid dashboard token, checked against the system
manager, and every change needs a dashboard user with the `Admin` role.
