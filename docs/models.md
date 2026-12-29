# Model servers

The server's LLM proxy makes every model request, so the model server must be reachable from the
root orchestrator, not from the workers. The API key stays on the server. Requests are plain
chat completions with tools, never streamed. Any server that offers `GET /v1/models` and
`POST /v1/chat/completions` with tool calls should work. The Models page lists the model servers
you add (the API calls them LLM endpoints). Each has a default model and may name a different model
per kind of job (`kit_models`, keyed by `review`, `triage`, `enrich`, `fix` and `agent`, plus
`workflow_condition` for the model that answers `ask` conditions when no decision model does, and
`assistant` for the workflow assistant); a repository may pick another model server and model. One
model server is the default (the first one you add).

## With the Oakestra OpenAI API addon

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

## Other servers

vLLM directly (`http://<host>:8000/v1`, same flags as above), Ollama
(`http://<host>:11434/v1`), hosted OpenAI-compatible APIs (`https://api.openai.com/v1` with a
key). The model server check on the setup checklist tells a wrong address, a missing `/v1`, a
rejected key, an unknown model and a model without tool calling apart.

Review quality depends heavily on the model. Use a dry run to judge it before switching a workflow
on.

## Optional: decision model

A structured decision model (vLLM's [Structured Decisions
Models](https://docs.vllm.ai/en/latest/models/structured_decisions_models/)) answers fixed
questions, such as "which issue type", "does this label apply" or "how severe is this bug", with
a probability for each answer in one forward pass, without tool calling or free text. When one is
set up and answering, the triage and enrichment steps take these decisions from it, and the
`ask` conditions of workflows are put to it first (see [Conditions](writing-workflows.md#conditions)); without one,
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
