#!/usr/bin/env bash
# End-to-end check of the standalone demo stack (compose.standalone.yaml):
#
#   docker compose -f compose.standalone.yaml up -d --build --wait
#   deploy/smoke.sh
#
# First the parts that need no forge or model: health and readiness, the listener split (no
# admin API on the public port, the job API refuses unknown tokens), the removed feature routes,
# the built-in workflow templates and the catalog, the setup checklist states, runtime
# settings (validation is all-or-nothing), a GitHub connection and LLM endpoints whose
# self-checks fail and must say why in plain words without echoing a secret (they point at the
# fake Oakestra, which answers like a server that is neither GitHub nor a model), workflows
# (a bad definition is a 422 with a path, an enabled repository trigger without repositories is
# refused, versions, a lost update is a 409), a repository named by a
# workflow's repository trigger, a run refused while the forge cannot be read, and the delete rules.
#
# Then a full run against oas-fakeforge (a fake GitHub with git over HTTP and a scripted model
# server), with every job run by a real oas-runner process that the fake Oakestra starts. The
# workflows are made from GET /workflow-templates, with the repository chosen in their repository
# trigger. Every template is validated as shipped, as YAML, and in the variants an author makes
# by adding steps or events (triage with the steps that set its type, labels and assignee, review
# with the four automatic pull request events, enrichment with the verdict label), which jq
# helpers build from the shipped definition. The connection and the LLM endpoint pass all their
# checks, the setup checklist is walked to the test run, a dry run of the review workflow renders
# a preview and posts nothing, a pull request gets exactly one review per head with an inline
# comment, a "/oak review" from a user without write access starts no run, an issue gets a Fast
# triage by the decision model (no agent run; its comment claims no label or assignee, since the
# template only comments) and the bug enrichment follow-up (a run that its parent started), and
# the triage workflow, saved again with the writing steps before its comment, sets the type, the
# label and one assignee through the language model after the fake decision model was switched
# off (the fallback), and its comment then lists the label as set. The fix with approval
# workflow (template fix-with-approval) then runs: assigning the connection's handle gets a plan, a
# thumbs-up by a user without write access does nothing and one by a writer gets a pull request
# from a real commit on oakassistant/issue-N, an inline comment and a review get a feedback
# commit, a thumbs-up and a reply, and "/oak stop" ends the run; a second run by "/oak fix" and
# "/oak approve" ends when its pull request is merged. A second enabled workflow on the
# assignment trigger (fix-now, plan-fix) is refused. The docs follow-up example is checked
# by the server (validated and saved disabled): the fake forge serves one repository, so it
# cannot run here.
#
# Before any item workflow exists, the triggers without an item are exercised, with the fake
# forge's recorder standing in for outside services (an HTTP integration and a Mattermost one, on
# the private network): the templates without an item are refused at their placeholder
# settings; a webhook workflow (an agent with workspace none, whose result the scripted model
# fills, a branch on it, forge.open_issue, a parallel of http.request and notify.send, the other
# arm skipped) answers 404 without a secret, 401 for a wrong bearer token or signature, 202 for a
# signed call (HMAC, X-Hub-Signature-256) and 202 again for the same delivery id without a second
# run; the run ends done and started by the webhook, exactly one issue is opened and each
# integration is called once; no webhook or integration secret is in any answer, the server log or
# the job output; an integration in use cannot be deleted (409); the admin API is not on the public
# port and /hooks not on the admin one. A form with a required field is a 422 without it and a run
# with it; a schedule shows next_due_at, refuses a cron under 5 minutes apart and loses its time
# while disabled. A workflow's YAML export is saved again under another name and decodes to the same definition.
# At the end no job service may be left on the fake
# Oakestra, and neither the App's private key, the model key, a job token nor an installation
# token may appear in the server's log, in the job processes' output (the fake Oakestra's log)
# or in any run.
#
# Leftovers of an interrupted run (names starting with "smoke-", workflows that name only such
# repositories, and the fake's repository) are removed first, and everything this run creates on
# the server is removed at the end; the fake forge keeps its issues and pull requests, which a
# later run's baseline treats as history.
#
# Needs bash, curl, jq, openssl and docker (for the logs; the compose project is taken from
# COMPOSE_PROJECT_NAME like docker compose does). Ports follow compose.standalone.yaml
# (OAS_PORT, OAS_ADMIN_PORT, OAS_FAKEOAK_PORT, OAS_FAKEFORGE_PORT). The stack must run with
# OAS_ADMIN_AUTH=none, as that file sets it. SMOKE_TIMEOUT bounds every wait (seconds).
# SMOKE_FORGE_URL and SMOKE_FAKEOAK_URL name the fake forge and the fake Oakestra as the server
# reaches them, for a stack that is not the compose one.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)

admin="http://127.0.0.1:${OAS_ADMIN_PORT:-8099}/admin/v1"
public="http://127.0.0.1:${OAS_PORT:-8098}"
fake="http://127.0.0.1:${OAS_FAKEOAK_PORT:-10030}"
forge="http://127.0.0.1:${OAS_FAKEFORGE_PORT:-10031}"
# How the server and the runners reach the fake forge inside the compose network.
forge_internal="${SMOKE_FORGE_URL:-http://oas-fakeforge:10040}"
# The fake Oakestra as the server sees it; it plays "a server that is neither GitHub nor a model".
fakeoak_internal="${SMOKE_FAKEOAK_URL:-http://oas-fakeoak:10000}"
timeout="${SMOKE_TIMEOUT:-120}"
llm_key="sk-smoke-$RANDOM$RANDOM$RANDOM"

for tool in curl jq openssl docker; do
  command -v "$tool" >/dev/null || { echo "smoke: FAIL: $tool is required" >&2; exit 1; }
done

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

compose() { docker compose -f "$root/compose.standalone.yaml" "$@"; }

fail() {
  echo "smoke: FAIL: $*" >&2
  echo "smoke: last lines of the server log:" >&2
  compose logs --no-color --tail 40 oas-server >&2 2>/dev/null || echo "(no server log available)" >&2
  exit 1
}
step() { echo "smoke: $*"; }

# call METHOD URL [JSON body]: sets status and body. Never fails by itself, so every check
# states the status it expects.
call() {
  local method=$1 url=$2 data=${3:-}
  local args=(-sS -X "$method" -o "$tmp/body" -w '%{http_code}')
  [ -n "$data" ] && args+=(-H 'Content-Type: application/json' --data "$data")
  status=$(curl "${args[@]}" "$url") || status=000
  body=$(cat "$tmp/body" 2>/dev/null || true)
}
acall() { call "$1" "$admin$2" "${3:-}"; }

# expect STATUS WHAT: fails unless the last call answered STATUS.
expect() {
  [ "$status" = "$1" ] || fail "$2: HTTP $status, want $1: $body"
}

# wait_for DESCRIPTION COMMAND...: retries COMMAND until it succeeds or the timeout passes.
wait_for() {
  local what=$1 end=$(( $(date +%s) + timeout ))
  shift
  until "$@"; do
    [ "$(date +%s)" -lt "$end" ] || fail "$what not reached after ${timeout}s (last: HTTP $status $body)"
    sleep 2
  done
}

# no_secrets WHAT: the last body must not contain the LLM key or any part of a PEM key.
no_secrets() {
  if grep -q -e "$llm_key" -e 'PRIVATE KEY' -e 'sealed' <<<"$body"; then
    fail "$1 leaks a secret: $body"
  fi
}

# plain_checks WHAT: every failed check of the last body has a message and a hint, and none
# carries a raw upstream error such as a Go error string or a JSON body.
plain_checks() {
  jq -e '[.checks[] | select(.ok | not)] | length > 0' <<<"$body" >/dev/null ||
    fail "$1: expected at least one failed check: $body"
  jq -e '.checks | all(.message != "")' <<<"$body" >/dev/null || fail "$1: a check has no message: $body"
  jq -e '[.checks[] | select(.ok | not) | select(.message | startswith("Skipped") or startswith("Not checked") | not)]
         | all(.hint != null and .hint != "")' <<<"$body" >/dev/null ||
    fail "$1: a failed check has no hint: $body"
  if jq -e '[.checks[] | .message + " " + (.hint // "")] | any(test("dial tcp|github: |[{]\""))' <<<"$body" >/dev/null; then
    fail "$1: a check shows a raw error: $body"
  fi
  no_secrets "$1"
}

up() { call GET "$1"; [ "$status" = 200 ]; }
wait_for "public listener" up "$public/readyz"
wait_for "admin listener" up "${admin%/admin/v1}/healthz"
step "both listeners are up"

call GET "$public/admin/v1/me"
expect 404 "admin API on the public port"
call GET "$public/internal/v1/jobs/j_smoke/spec"
expect 401 "job API with no token"
step "public port: no admin API, job API refuses requests without a job token"

acall GET /me
expect 200 "GET /me"
[ "$(jq -r '.admin' <<<"$body")" = true ] || fail "/me is not an admin (is OAS_ADMIN_AUTH=none set?): $body"

step "removing leftovers of earlier runs"
# Workflows go first: deleting one cancels its live runs, and a repository or an integration may
# only be deleted once nothing depends on it. Ours are the workflows that name nothing but smoke
# connections and those whose name starts with "smoke-"; other ones without repositories may be
# somebody's draft.
acall GET /workflows
expect 200 "GET /workflows"
for id in $(jq -r '.[] | select((.repositories | length > 0 and all(startswith("smoke-"))) or (.name | startswith("smoke-"))) | .id' <<<"$body"); do
  acall DELETE "/workflows/$id"
  expect 204 "removing stale workflow $id"
done
acall GET /integrations
expect 200 "GET /integrations"
for id in $(jq -r '.[] | select(.name | startswith("smoke-")) | .id' <<<"$body"); do
  acall DELETE "/integrations/$id"
  expect 204 "removing stale integration $id"
done
acall GET /connections
expect 200 "GET /connections"
smoke_conns=$(jq -c '[.[] | select(.name | startswith("smoke-")) | .id]' <<<"$body")
acall GET /repositories
expect 200 "GET /repositories"
for id in $(jq -r --argjson c "$smoke_conns" '.[] | select((.full_name | startswith("smoke-")) or (.connection_id | IN($c[]))) | .id' <<<"$body"); do
  acall DELETE "/repositories/$id"
  expect 204 "removing stale repository $id"
done
acall GET /connections
for id in $(jq -r '.[] | select(.name | startswith("smoke-")) | .id' <<<"$body"); do
  acall DELETE "/connections/$id"
  expect 204 "removing stale connection $id"
done
acall GET /llm-endpoints
for id in $(jq -r '.[] | select(.name | startswith("smoke-")) | .id' <<<"$body"); do
  acall DELETE "/llm-endpoints/$id"
  expect 204 "removing stale LLM endpoint $id"
done

# The fixed features are gone: their routes answer 404, and workflows replace them.
for route in /features /jobs/j_smoke/retry; do
  acall GET "$route"
  expect 404 "removed route $route"
done
acall POST /jobs '{}'
expect 404 "POST /jobs (jobs are started through POST /workflows/{id}/runs)"

acall GET /workflow-templates
expect 200 "GET /workflow-templates"
printf '%s' "$body" >"$tmp/templates.json"
[ "$(jq -c '[.[].id] | sort' "$tmp/templates.json")" = '["alert-to-issue","alert-to-issue-approved","docs-after-merge","enrichment","fix-now","fix-with-approval","issue-assistant","issue-digest","needs-info-reminder","note-to-issue","plan-fix","pull-labeler","pull-summary","question-to-chat","review","scheduled-check","scheduled-report","stale-pulls","task-to-pull","triage","webhook-to-chat","weekly-docs"]' ] ||
  fail "unexpected workflow templates: $(jq -c '[.[].id]' "$tmp/templates.json")"
jq -e 'all(.[]; (.name | length > 0) and (.description | length > 0) and (.yaml | length > 0) and (.definition.steps | length > 0))' "$tmp/templates.json" >/dev/null ||
  fail "a template lacks a name, description, YAML or steps: $body"
acall GET /workflow-catalog
expect 200 "GET /workflow-catalog"
jq -e '([.steps[].id] | index("agent.run") != null and index("review.post") != null and index("forge.open_pull") != null)
  and ([.events[].name] | index("issue.assigned_to_assistant") != null)' <<<"$body" >/dev/null ||
  fail "the catalog lacks the agent step or the assignment event: $(jq -c '{steps: [.steps[].id], events: [.events[].name]}' <<<"$body")"
jq -e '[.triggers[].id] == ["repository", "webhook", "schedule", "manual"]
  and (.triggers[0] | .requires == "connection" and (.events | index("issue.opened") != null and index("webhook.received") == null))' <<<"$body" >/dev/null ||
  fail "the catalog's trigger nodes are not repository, webhook, schedule and manual: $(jq -c .triggers <<<"$body")"
step "templates: each with YAML and a definition; the catalog lists the trigger nodes and step types"

acall GET /settings
expect 200 "GET /settings"
settings_before=$body
for key in max_concurrent_jobs max_concurrent_jobs_per_repo default_poll_interval runner_image \
  runner_image_overrides job_timeout job_launch_timeout job_token_budget job_max_steps job_memory_mb \
  max_auto_runs_per_repo max_auto_runs_per_author_hour; do
  jq -e --arg k "$key" 'has($k)' <<<"$body" >/dev/null || fail "settings lack $key: $body"
done
acall PATCH /settings '{"max_concurrent_jobs":"3","job_timeout":"10s"}'
expect 422 "settings with a job_timeout below the minimum"
jq -e '.error.message | startswith("job_timeout")' <<<"$body" >/dev/null || fail "422 does not name job_timeout: $body"
acall GET /settings
[ "$(jq -r .max_concurrent_jobs <<<"$body")" = "$(jq -r .max_concurrent_jobs <<<"$settings_before")" ] ||
  fail "a rejected settings change was partly applied: $body"
acall PATCH /settings '{"max_concurrent_jobs":"3","runner_image_overrides":{"smoke-org/app":"ghcr.io/example/runner:1"}}'
expect 200 "PATCH /settings"
[ "$(jq -r .max_concurrent_jobs <<<"$body")" = 3 ] || fail "max_concurrent_jobs not stored: $body"
jq -e '.runner_image_overrides | fromjson | .["smoke-org/app"] == "ghcr.io/example/runner:1"' <<<"$body" >/dev/null ||
  fail "runner_image_overrides not stored: $body"
acall PATCH /settings "$(jq -c '{max_concurrent_jobs, runner_image_overrides}' <<<"$settings_before")"
expect 200 "restoring the settings"
step "settings: validation is all-or-nothing, changes are stored and restored"

acall GET /setup
expect 200 "GET /setup"
[ "$(jq -c '[.steps[].id]' <<<"$body")" = '["oakestra","public_url","forge_connection","forge_access","llm_endpoint","decision_model","workflow","test_run"]' ] ||
  fail "unexpected setup steps: $body"
[ "$(jq -r '.steps[0].status' <<<"$body")" = "done" ] || fail "oakestra step is not done: $(jq -c '.steps[0]' <<<"$body")"
[ "$(jq -r '.steps[1].status' <<<"$body")" = "done" ] || fail "public_url step is not done: $(jq -c '.steps[1]' <<<"$body")"
step "setup: Oakestra login and workers ok ($(jq -r '.steps[0].message' <<<"$body"))"
step "setup: public URL ok ($(jq -r '.steps[1].message' <<<"$body"))"
acall GET /connections
if [ "$(jq 'length' <<<"$body")" = 0 ]; then
  acall GET /setup
  # Only repository triggers need an account, so the forge steps are optional like the decision
  # model and never block the steps after them.
  jq -e '[.steps[] | select(.id | IN("forge_connection", "forge_access", "decision_model")) | .optional and (.status | IN("todo", "blocked"))]
    | length == 3 and all' <<<"$body" >/dev/null ||
    fail "the forge and decision model steps should be optional and open: $(jq -c '[.steps[] | {id, optional, status}]' <<<"$body")"
  jq -e '.steps[] | select(.id == "llm_endpoint") | .status != "blocked"' <<<"$body" >/dev/null ||
    fail "an optional step blocks the model step: $(jq -c '[.steps[] | {id, status}]' <<<"$body")"
  [ "$(jq -r '.complete' <<<"$body")" = false ] || fail "setup claims to be complete: $body"
  step "setup: the forge steps are optional and open, nothing is complete yet"
fi
jq -e '.steps[] | select(.id == "forge_connection") | .platform == "github" and .action.kind == "registration"
  and .action.route == "/admin/v1/connections/registration"' <<<"$body" >/dev/null ||
  fail "the connection step does not offer GitHub's registration: $(jq -c '.steps[] | select(.id == "forge_connection")' <<<"$body")"

acall GET /platforms
expect 200 "GET /platforms"
jq -e '[.[].kind] == ["github"] and .[0].registration and .[0].secret.key == "private_key" and .[0].secret.multiline
  and ([.[0].fields[].key] == ["app_id"])' <<<"$body" >/dev/null || fail "unexpected platforms: $body"
step "platforms: GitHub with app_id, a multiline private_key and registration"

acall GET "/connections/registration-url?kind=github&org=smoke-org"
expect 200 "GET /connections/registration-url"
url=$(jq -r '.url' <<<"$body")
for part in "/organizations/smoke-org/settings/apps/new?" webhook_active=false issues=write pull_requests=write contents=write metadata=read; do
  grep -qF "$part" <<<"$url" || fail "App registration URL lacks $part: $url"
done
step "GitHub App registration link is pre-filled (webhook off, four permissions)"

acall POST /connections '{"name":"smoke-badkey","config":{"app_id":"1"},"secret":"not a key"}'
expect 422 "connection with a broken private key"
jq -e '.error.message | startswith("private_key")' <<<"$body" >/dev/null || fail "422 does not name private_key: $body"
openssl genrsa 2048 >"$tmp/app.pem" 2>/dev/null
acall POST /connections "$(jq -nc --rawfile k "$tmp/app.pem" --arg f "$fakeoak_internal" \
  '{kind: "github", name: "smoke-gh", config: {app_id: "12345"}, base_url: ($f + "/api/v3"), secret: $k}')"
expect 201 "POST /connections"
no_secrets "POST /connections"
connection=$(jq -r '.id' <<<"$body")
jq -e '.has_secret and .config.app_id == "12345" and (.accounts | type == "array") and (has("private_key") | not)' <<<"$body" >/dev/null ||
  fail "connection has no key or the wrong shape: $body"
acall POST "/connections/$connection/verify"
expect 200 "verifying the connection"
plain_checks "connection verify"
[ "$(jq -r '.checks[] | select(.id == "credentials") | .ok' <<<"$body")" = false ] ||
  fail "credentials check passed against a server that is not GitHub: $body"
step "connection check fails in plain words: $(jq -r '.checks[0].message' <<<"$body")"
acall POST /setup/forge_connection/verify
expect 200 "verifying the forge_connection step"
[ "$(jq -r '.status' <<<"$body")" = failing ] || fail "forge_connection step should be failing: $body"
[ -n "$(jq -r '.hint // empty' <<<"$body")" ] || fail "failing forge_connection step has no hint: $body"
no_secrets "forge_connection step"
step "setup: GitHub App step is failing with a hint"

acall POST /llm-endpoints '{"name":"smoke-bad-url","base_url":"ftp://example","default_model":"m"}'
expect 422 "LLM endpoint with a non-http URL"
acall POST /llm-endpoints "$(jq -nc --arg k "$llm_key" --arg f "$fakeoak_internal" \
  '{name: "smoke-notopenai", base_url: ($f + "/v1"), api_key: $k, default_model: "smoke-model"}')"
expect 201 "POST /llm-endpoints"
no_secrets "POST /llm-endpoints"
[ "$(jq -r '.has_api_key' <<<"$body")" = true ] || fail "endpoint has no key: $body"
endpoint=$(jq -r '.id' <<<"$body")
acall POST "/llm-endpoints/$endpoint/verify"
expect 200 "verifying the LLM endpoint"
plain_checks "LLM endpoint verify"
jq -e '.checks[] | select(.id == "endpoint") | .message | contains("does not look like an OpenAI-compatible API")' <<<"$body" >/dev/null ||
  fail "endpoint check does not explain the wrong address: $body"
step "LLM endpoint check: $(jq -r '.checks[0].message' <<<"$body")"
acall POST /llm-endpoints '{"name":"smoke-localhost","base_url":"http://localhost:9/v1","default_model":"smoke-model"}'
expect 201 "POST /llm-endpoints (localhost)"
endpoint_local=$(jq -r '.id' <<<"$body")
acall POST "/llm-endpoints/$endpoint_local/verify"
expect 200 "verifying the localhost endpoint"
plain_checks "localhost endpoint verify"
jq -e '.checks[0].hint | contains("localhost")' <<<"$body" >/dev/null || fail "no localhost hint: $body"
step "LLM endpoint check: $(jq -r '.checks[0].message' <<<"$body") (with a localhost hint)"
acall GET /llm-endpoints
no_secrets "GET /llm-endpoints"

# tdef TEMPLATE [REPOSITORY...]: the definition of a built-in template, listening to the given
# repositories (connection:owner/name), as JSON.
tdef() {
  local id=$1
  shift
  jq -c --arg id "$id" --argjson repos "$(jq -nc '$ARGS.positional' --args "$@")" \
    '.[] | select(.id == $id) | .definition | (.triggers[] | select(has("repository")) | .repository.repositories) = $repos' \
    "$tmp/templates.json"
}
# with_setting NAME VALUE: reads a definition on stdin and sets the value of one of its settings
# (VALUE is JSON); the UI saves a changed setting the same way.
with_setting() {
  jq -c --arg k "$1" --argjson v "$2" \
    'if (.settings[$k] | type) == "object" then .settings[$k].value = $v else .settings[$k] = $v end'
}
# The variants an author makes of a template by adding steps or events. They read a definition on
# stdin and write one, so each is tested on the shipped templates by itself.
#
# with_triage_writes adds the three steps that write what the triage offers, before its comment
# step. The comment lists a label as set only when one of them set it.
with_triage_writes() {
  jq -c '(.steps | map(.id) | index("comment")) as $i
    | .steps = .steps[:$i] + [
        {id: "issue_type", uses: "forge.set_issue_type", with: {issue_type: "{{ steps.triage.issue_type }}"}},
        {id: "labels", uses: "forge.add_labels", with: {labels: "{{ steps.triage.labels }}"}},
        {id: "assign", uses: "forge.assign", with: {assignees: ["{{ steps.triage.assignee }}"]}}
      ] + .steps[$i:]'
}
# with_pull_events adds the four events that review every pull request without being asked
# (the template reviews on a review request and "/oak review" only).
with_pull_events() {
  jq -c '(.triggers[] | select(has("repository")) | .repository.events) +=
    [{event: "pull.opened"}, {event: "pull.reopened"}, {event: "pull.ready_for_review"}, {event: "pull.head_changed"}]'
}
# with_verdict_label adds the label for the reproduction verdict after the enrichment's comment.
with_verdict_label() {
  jq -c '.steps += [{id: "verdict", uses: "forge.add_labels", with: {labels: ["{{ steps.enrich.verdict_label }}"]}}]'
}
# save_workflow DEFINITION: creates the workflow; sets workflow and the answer.
save_workflow() {
  acall POST /workflows "$(jq -nc --argjson d "$1" '{definition: $d}')"
  expect 201 "POST /workflows"
  workflow=$(jq -r .id <<<"$body")
}

# A definition the server refuses is a 422 whose message and details name the place.
acall GET /workflows
workflows_before=$(jq length <<<"$body")
bad=$(tdef review | jq -c '.steps[1].uses = "review.publish"')
acall POST /workflows "$(jq -nc --argjson d "$bad" '{definition: $d}')"
expect 422 "a workflow with an unknown step type"
jq -e '(.error.message | startswith("steps[1].uses:")) and (.error.details.problems | any(.path == "steps[1].uses" and (.message | contains("review.post"))))' <<<"$body" >/dev/null ||
  fail "the 422 does not name steps[1].uses: $body"
acall POST /workflows/validate "$(jq -nc --argjson d "$bad" '{definition: $d}')"
expect 200 "validating a bad definition"
jq -e '(.problems | length) == 1 and .problems[0].path == "steps[1].uses"' <<<"$body" >/dev/null || fail "validate does not name steps[1].uses: $body"
acall POST /workflows "$(jq -nc --argjson d "$(tdef review)" '{definition: $d, yaml: "name: x"}')"
expect 422 "a workflow given as JSON and YAML at once"
acall GET /workflows
[ "$(jq length <<<"$body")" = "$workflows_before" ] || fail "a refused workflow was saved: $body"
step "workflows: a bad definition is a 422 with its path and nothing is saved"

# A repository trigger without repositories saves only switched off.
acall POST /workflows "$(jq -nc --argjson d "$(tdef triage)" '{definition: $d}')"
expect 422 "an enabled workflow whose repository trigger names no repository"
jq -e '.error.details.problems | any(.path == "triggers[0].repository.repositories" and (.message | contains("Choose at least one repository")))' <<<"$body" >/dev/null ||
  fail "the 422 does not name the repository trigger's repositories: $body"
acall POST /workflows "$(jq -nc --argjson d "$(tdef triage)" '{definition: $d, enabled: false}')"
expect 201 "POST /workflows switched off without a repository"
triage_wf=$(jq -r .id <<<"$body")
jq -e '.version == 1 and (.enabled | not) and .repositories == [] and (.warnings | any(contains("Bug enrichment")))' <<<"$body" >/dev/null ||
  fail "unexpected new workflow (the workflow.start step should warn that no Bug enrichment exists): $body"
acall POST "/workflows/$triage_wf/enable"
expect 422 "enabling a workflow whose repository trigger names no repository"

# Only the repository trigger says where a workflow listens; no route attaches a repository.
acall POST /repositories "$(jq -nc --arg c "$connection" '{connection_id: $c, full_name: "smoke-org/other", workflows: [$c]}')"
[ "${status:0:1}" = 4 ] || fail "POST /repositories still takes workflows: HTTP $status $body"
acall GET /repositories
jq -e 'all(.[]; .full_name != "smoke-org/other")' <<<"$body" >/dev/null || fail "a refused repository was created: $body"
acall POST /repositories "$(jq -nc --arg c "$connection" '{connection_id: $c, full_name: "smoke-org/app"}')"
expect 201 "POST /repositories"
repo=$(jq -r '.id' <<<"$body")
jq -e '.workflows == [] and (has("features") | not)' <<<"$body" >/dev/null || fail "a new repository should have no workflows and no features: $body"
acall POST "/workflows/$triage_wf/repositories/$repo"
[ "$status" = 404 ] || [ "$status" = 405 ] || fail "the attach route still answers: HTTP $status $body"
acall PUT "/workflows/$triage_wf" "$(jq -nc --argjson d "$(tdef triage smoke-gh:smoke-org/app)" '{base_version: 1, definition: $d, enabled: true}')"
expect 200 "naming the repository in the repository trigger"
jq -e '.version == 2 and .enabled and .repositories == ["smoke-gh:smoke-org/app"] and .repository_ids == ["'"$repo"'"]' <<<"$body" >/dev/null ||
  fail "naming the repository should make version 2 listening there: $body"
acall GET "/repositories/$repo"
jq -e --arg w "$triage_wf" '.workflows == [{id: $w, name: "Issue triage", enabled: true}]' <<<"$body" >/dev/null ||
  fail "the repository should list the workflow naming it: $body"
acall GET "/workflows?repository_id=$repo"
[ "$(jq -r '[.[].id] | join(",")' <<<"$body")" = "$triage_wf" ] || fail "GET /workflows?repository_id lists the wrong workflows: $body"
step "repository: named in a repository trigger, which an enabled workflow needs; no route attaches one"

# Taking the repository out of an enabled workflow is refused; a save on an old version is a
# lost update.
acall PUT "/workflows/$triage_wf" "$(jq -nc --argjson d "$(tdef triage)" '{base_version: 2, definition: $d}')"
expect 422 "an enabled workflow saved without its repository"
acall PUT "/workflows/$triage_wf" "$(jq -nc --argjson d "$(tdef triage)" '{base_version: 2, definition: $d, enabled: false}')"
expect 200 "saving the workflow switched off without its repository"
jq -e '.version == 3 and .repositories == [] and (.enabled | not)' <<<"$body" >/dev/null || fail "the save should make version 3 without a repository: $body"
acall PUT "/workflows/$triage_wf" "$(jq -nc --argjson d "$(tdef triage smoke-gh:smoke-org/app)" '{base_version: 3, definition: $d, enabled: true}')"
expect 200 "naming the repository again"
jq -e '.version == 4 and .repositories == ["smoke-gh:smoke-org/app"]' <<<"$body" >/dev/null || fail "the save should make version 4: $body"
acall GET "/workflows/$triage_wf/versions"
expect 200 "GET versions"
[ "$(jq -c '[.[].version]' <<<"$body")" = "[4,3,2,1]" ] || fail "versions should be newest first: $(jq -c '[.[].version]' <<<"$body")"
acall GET "/workflows/$triage_wf/versions/1"
expect 200 "GET version 1"
acall PUT "/workflows/$triage_wf" "$(jq -nc --argjson d "$(tdef triage smoke-gh:smoke-org/app)" '{base_version: 1, definition: $d}')"
expect 409 "a save on version 1 while version 4 is current"
jq -e '.error.code == "conflict" and (.error.message | contains("version 4"))' <<<"$body" >/dev/null || fail "the conflict does not name the current version: $body"
acall PUT "/workflows/$triage_wf" "$(jq -nc --argjson d "$(tdef triage smoke-gh:smoke-org/app | jq -c '.steps[1].with.no_such_input = 1')" '{base_version: 4, definition: $d}')"
expect 422 "a save with an input the step does not have"
jq -e '.error.message | startswith("steps[1].with")' <<<"$body" >/dev/null || fail "the 422 does not name the input: $body"
acall POST "/workflows/$triage_wf/disable"
expect 200 "disabling the workflow"
jq -e '.enabled == false and .version == 4' <<<"$body" >/dev/null || fail "disabling should not make a version: $body"
acall POST "/workflows/$triage_wf/enable"
expect 200 "enabling the workflow"
step "workflows: saves make versions, a trigger left without repositories saves only switched off, a stale save is a 409, a bad input is a 422, disable and enable keep the version"

# The YAML export decodes to the definition it came from.
acall GET "/workflows/$triage_wf"
original=$(jq -c '.definition | del(.name, .description)' <<<"$body")
curl -sS -o "$tmp/export.yaml" -w '%{http_code}' "$admin/workflows/$triage_wf/export" >"$tmp/status"
[ "$(cat "$tmp/status")" = 200 ] || fail "GET export: HTTP $(cat "$tmp/status")"
grep -q '^name: Issue triage$' "$tmp/export.yaml" || fail "the export is not the workflow's YAML: $(head -3 "$tmp/export.yaml")"
acall POST /workflows "$(jq -nc --rawfile y "$tmp/export.yaml" '{yaml: ($y | sub("(?m)^name: .*$"; "name: smoke-copy")), enabled: false}')"
expect 201 "importing the exported YAML under another name"
copy=$(jq -r .id <<<"$body")
[ "$(jq -c '.definition | del(.name, .description)' <<<"$body")" = "$original" ] || fail "the re-imported workflow differs from its export: $body"
jq -e '.enabled == false' <<<"$body" >/dev/null || fail "the copy should be saved disabled: $body"
acall DELETE "/workflows/$copy"
expect 204 "removing the copy"
step "workflows: the YAML export imports again as the same definition"

acall POST "/repositories/$repo/verify"
expect 200 "verifying the repository"
plain_checks "repository verify"
polled() {
  acall GET "/repositories/$repo"
  [ "$status" = 200 ] && [ -n "$(jq -r '.last_error // empty' <<<"$body")" ]
}
wait_for "a failed first poll" polled
step "repository poll failure is stored in plain words: $(jq -r '.last_error' <<<"$body")"

acall GET /jobs
expect 200 "GET /jobs"
jq -e 'type == "array"' <<<"$body" >/dev/null || fail "GET /jobs is not a list: $body"
acall GET /runs
expect 200 "GET /runs"
jq -e 'type == "array"' <<<"$body" >/dev/null || fail "GET /runs is not a list: $body"
acall POST "/workflows/$triage_wf/runs" "$(jq -nc --arg r "$repo" '{repository_id: $r, kind: "issue", number: 1, dry_run: true}')"
[ "${status:0:1}" = 4 ] || [ "${status:0:1}" = 5 ] || fail "a dry run against a forge that is not GitHub was accepted: HTTP $status $body"
[ -n "$(jq -r '.error.message // empty' <<<"$body")" ] || fail "refused dry run has no message: $body"
step "dry run refused while the forge cannot be read: $(jq -r '.error.message' <<<"$body")"

acall DELETE "/connections/$connection"
expect 409 "deleting a connection that still has a repository"
acall DELETE "/repositories/$repo"
expect 409 "deleting a repository an enabled workflow's only repository trigger names"
acall POST "/workflows/$triage_wf/disable"
expect 200 "disabling the workflow"
acall DELETE "/repositories/$repo"
expect 204 "DELETE /repositories/$repo"
acall GET "/workflows/$triage_wf"
jq -e '.repositories == [] and .version == 5' <<<"$body" >/dev/null ||
  fail "deleting the repository should save version 5 of the workflow without it: $body"
acall DELETE "/workflows/$triage_wf"
expect 204 "DELETE /workflows/$triage_wf"
acall GET "/workflows/$triage_wf"
expect 404 "a deleted workflow"
acall DELETE "/connections/$connection"
expect 204 "DELETE /connections/$connection"
acall DELETE "/llm-endpoints/$endpoint"
expect 204 "DELETE /llm-endpoints/$endpoint"
acall DELETE "/llm-endpoints/$endpoint_local"
expect 204 "DELETE /llm-endpoints/$endpoint_local"
step "delete rules hold and everything created is removed"

# ---- Full run against the fake forge and model, through real runner processes ----

fcall() { call "$1" "$forge/__fake$2" "${3:-}"; }

call GET "$forge/__fake/app"
expect 200 "the fake forge's control API (is oas-fakeforge running?)"
app=$body
full_name=$(jq -r .full_name <<<"$app")
app_key=$(jq -r .private_key <<<"$app")
model_key=$(jq -r .model_api_key <<<"$app")
step "full run: fake forge serves $full_name, App $(jq -r .app_id <<<"$app"), model $(jq -r .model <<<"$app")"

acall GET /repositories
for id in $(jq -r --arg f "$full_name" '.[] | select(.full_name == $f) | .id' <<<"$body"); do
  acall DELETE "/repositories/$id"
  expect 204 "removing stale repository $id"
done

# all_ok WHAT: every check of the last body passed.
all_ok() {
  jq -e '(.checks | length) > 0 and (.checks | all(.ok))' <<<"$body" >/dev/null ||
    fail "$1: not every check passed: $(jq -c '[.checks[] | {id, ok, message}]' <<<"$body")"
  no_secrets "$1"
  if grep -qF "$model_key" <<<"$body"; then fail "$1 leaks the model key"; fi
}

acall POST /connections "$(jq -c --arg b "$forge_internal/api/v3" \
  '{kind: "github", name: "smoke-forge", config: {app_id: (.app_id | tostring)}, base_url: $b, secret: .private_key}' <<<"$app")"
expect 201 "POST /connections (fake forge)"
no_secrets "POST /connections (fake forge)"
fconn=$(jq -r .id <<<"$body")
acall POST "/connections/$fconn/verify"
expect 200 "verifying the fake forge connection"
all_ok "fake forge connection verify"
[ "$(jq '.checks | length' <<<"$body")" = 3 ] || fail "expected three connection checks: $body"
acall POST "/connections/$fconn/sync"
expect 200 "syncing the fake forge connection"
jq -e --arg f "$full_name" '[.repositories[].full_name] | index($f) != null' <<<"$body" >/dev/null ||
  fail "sync does not list $full_name: $body"
acall GET "/connections/$fconn"
expect 200 "GET /connections/$fconn"
jq -e --arg o "${full_name%%/*}" '(.accounts | index($o) != null) and (.install_url | contains("/installations/new"))' <<<"$body" >/dev/null ||
  fail "the connection does not show its accounts and install link after sync: $body"
step "connection: all checks pass, sync lists $full_name, accounts and install link are known"

acall POST /llm-endpoints "$(jq -c --arg b "$forge_internal/v1" \
  '{name: "smoke-fake-model", base_url: $b, api_key: .model_api_key, default_model: .model, is_default: true}' <<<"$app")"
expect 201 "POST /llm-endpoints (fake model)"
fendpoint=$(jq -r .id <<<"$body")
if grep -qF "$model_key" <<<"$body"; then fail "POST /llm-endpoints leaks the model key"; fi
acall POST "/llm-endpoints/$fendpoint/verify"
expect 200 "verifying the fake model endpoint"
all_ok "fake model endpoint verify"
[ "$(jq -c '[.checks[].id]' <<<"$body")" = '["endpoint","model","chat","tool_calling"]' ] ||
  fail "expected the four endpoint checks: $body"
step "LLM endpoint: endpoint, model, chat and tool calling checks pass"

# The decision model lives on the same fake server. An interrupted run may have left its decision
# routes switched off, so they are switched on first.
fcall POST /decisions '{"enabled":true}'
expect 200 "switching the fake decision model on"
judge=$(jq -r .decision_model <<<"$app")
acall PATCH "/llm-endpoints/$fendpoint" "$(jq -nc --arg m "$judge" '{decision_model: $m}')"
expect 200 "PATCH /llm-endpoints (decision model)"
acall POST "/llm-endpoints/$fendpoint/verify-decision"
expect 200 "verifying the fake decision model"
all_ok "fake decision model verify"
[ "$(jq -c '[.checks[].id]' <<<"$body")" = '["endpoint","model","decision"]' ] && [ "$(jq -r .api <<<"$body")" = systemone ] ||
  fail "expected the three decision checks on /v1/systemone: $body"
step "decision model: $judge answers via /v1/systemone"

# Opened before the repository is added, so the baseline treats it as history: only the dry run
# and the commands below may touch it.
fcall POST /pulls '{"title":"Add a function (dry run)","user":"erin"}'
expect 201 "opening the dry-run pull request on the fake"
pr_dry=$(jq -r .number <<<"$body")

acall POST /repositories "$(jq -nc --arg c "$fconn" --arg f "$full_name" --arg e "$fendpoint" \
  '{connection_id: $c, full_name: $f, poll_interval_seconds: 15, llm_endpoint_id: $e}')"
expect 201 "POST /repositories (fake forge)"
frepo=$(jq -r .id <<<"$body")
jq -e '.workflows == []' <<<"$body" >/dev/null || fail "a repository created without workflows should list none: $body"
fref="smoke-forge:$full_name"

# Every template is a definition the server accepts, as its definition and as its YAML, before
# any workflow listens to the repository (two fix workflows on one repository are refused later).
# The ones without an item are checked below, with the placeholders they need.
for id in enrichment fix-with-approval fix-now issue-assistant plan-fix review triage; do
  acall POST /workflows/validate "$(jq -nc --argjson d "$(tdef "$id" "$fref")" '{definition: $d}')"
  expect 200 "validating template $id"
  [ "$(jq -c .problems <<<"$body")" = "[]" ] || fail "template $id has problems: $body"
  acall POST /workflows/validate "$(jq -c --arg id "$id" '.[] | select(.id == $id) | {yaml}' "$tmp/templates.json")"
  expect 200 "validating the YAML of template $id"
  [ "$(jq -c .problems <<<"$body")" = "[]" ] || fail "the YAML of template $id has problems: $body"
done
# What an author adds to a template is accepted too: the steps that write what the triage offers,
# the pull request events that review without being asked, the verdict label, and the one setting
# a template has for a value its steps share.
for variant in triage:with_triage_writes review:with_pull_events enrichment:with_verdict_label; do
  acall POST /workflows/validate "$(jq -nc --argjson d "$(tdef "${variant%%:*}" "$fref" | "${variant##*:}")" '{definition: $d}')"
  expect 200 "validating template ${variant%%:*} with ${variant##*:}"
  [ "$(jq -c .problems <<<"$body")" = "[]" ] || fail "template ${variant%%:*} with ${variant##*:} has problems: $body"
done
acall POST /workflows/validate "$(jq -nc --argjson d "$(tdef review "$fref" | with_setting request_changes true)" '{definition: $d}')"
expect 200 "validating template review with request_changes on"
[ "$(jq -c .problems <<<"$body")" = "[]" ] || fail "template review with request_changes on has problems: $body"
# A condition on a setting is refused.
acall POST /workflows/validate "$(jq -nc --argjson d "$(tdef review "$fref" | jq -c '.steps[1].if = {field: "settings.request_changes", is: true}')" '{definition: $d}')"
expect 200 "validating a condition on a setting"
jq -e '.problems | any(.message | contains("cannot look at a setting"))' <<<"$body" >/dev/null ||
  fail "a condition on a setting should be refused: $body"
step "workflows: every template validates as a definition and as YAML, and so do the variants with added steps and events; a condition on a setting is refused"

# The docs follow-up of docs/writing-workflows.md (two repositories there, one here: the fake forge serves
# one) is a definition the server accepts. The fake model cannot answer the agent step, so the
# workflow is only saved, disabled.
awk '/<!-- smoke:docs-follow-up -->/ { found = 1; next } found && /^```yaml/ { inside = 1; next } inside && /^```/ { exit } inside { print }' \
  "$root/docs/writing-workflows.md" | sed -e "s#github:oakestra/oakestra#$fref#g" -e "s#github:oakestra/docs#$fref#g" >"$tmp/docs-follow-up.yaml"
grep -q '^name: Docs follow-up$' "$tmp/docs-follow-up.yaml" || fail "docs/writing-workflows.md has no docs follow-up example (marker smoke:docs-follow-up)"
acall POST /workflows/validate "$(jq -nc --rawfile y "$tmp/docs-follow-up.yaml" '{yaml: $y}')"
expect 200 "validating the docs follow-up"
[ "$(jq -c .problems <<<"$body")" = "[]" ] || fail "the docs follow-up has problems: $body"
acall POST /workflows "$(jq -nc --rawfile y "$tmp/docs-follow-up.yaml" '{yaml: $y, enabled: false}')"
expect 201 "saving the docs follow-up"
docs_wf=$(jq -r .id <<<"$body")
jq -e '.enabled == false and (.definition.if.all | any(.ask != null)) and .definition.steps[0].uses == "agent.run"' <<<"$body" >/dev/null ||
  fail "unexpected docs follow-up: $body"
acall DELETE "/workflows/$docs_wf"
expect 204 "removing the docs follow-up"
step "workflows: the docs follow-up of docs/writing-workflows.md (an ask condition, an agent step) is accepted"

# wait_run ID: waits until the run ended and the last body is its detail.
run_ended() {
  acall GET "/runs/$1"
  [ "$status" = 200 ] && jq -e '.state | IN("done", "skipped", "failed", "cancelled")' <<<"$body" >/dev/null
}
wait_run() { wait_for "run $1 to end" run_ended "$1"; }
# job_terminal ID: the job ended; wait_job waits for it and leaves its detail in the last body.
job_terminal() {
  acall GET "/jobs/$1"
  [ "$status" = 200 ] && jq -e '.state | IN("done", "failed", "cancelled")' <<<"$body" >/dev/null
}
wait_job() { wait_for "job $1 to finish" job_terminal "$1"; }

# ---- Workflows without an item: webhook, form and schedule triggers, an agent without a
# repository, branch, parallel, integrations and forge.open_issue ----
#
# Nothing listens to the repository yet, and two polls see the issue this section opens before the
# item workflows below exist, so it is history to them.

# polls_after T: the repository was polled after unix millis T; sets polled_at.
polls_after() {
  acall GET "/repositories/$frepo"
  polled_at=$(jq -r '.last_polled_at // 0' <<<"$body")
  [ "$status" = 200 ] && [ "$polled_at" -gt "$1" ]
}
# two_polls: waits for two polls that started after now, so anything the fake holds now was seen.
two_polls() {
  polls_after 0 || true
  local t=$polled_at
  wait_for "a poll of $full_name" polls_after "$t"
  t=$polled_at
  wait_for "another poll of $full_name" polls_after "$t"
}

# The templates without an item name placeholders (a repository, a chat integration) that
# exist nowhere, so a save is refused with a problem that points at the setting.
for id in alert-to-issue alert-to-issue-approved weekly-docs question-to-chat scheduled-report scheduled-check webhook-to-chat task-to-pull note-to-issue issue-digest stale-pulls; do
  acall POST /workflows/validate "$(jq -c --arg id "$id" '.[] | select(.id == $id) | {definition}' "$tmp/templates.json")"
  expect 200 "validating template $id as shipped"
  jq -e '(.problems | length > 0) and (.problems | all(.path | startswith("settings")))' <<<"$body" >/dev/null ||
    fail "template $id should be refused at its placeholder settings: $body"
done

hook_secret="smoke-hook-$(openssl rand -hex 16)"
integ_secret="smoke-api-$(openssl rand -hex 16)"
chat_token="smoke-chat-$(openssl rand -hex 16)"
recorder="$forge_internal/__fake/recorder"
hook_delivery="smoke-delivery-$RANDOM$RANDOM"

fcall DELETE /calls
expect 204 "clearing the fake's recorded calls"
fcall GET /issues
expect 200 "listing the fake's issues"
issues_before=$(jq '.issues | length' <<<"$body")

# The outside services are the fake forge's recorder, which the compose network reaches by a
# private address, so both integrations allow the private network (the guard refuses it otherwise).
acall POST /integrations "$(jq -nc --arg u "$recorder/api" --arg s "$integ_secret" \
  '{name: "smoke-api", kind: "http", base_url: $u, auth: "bearer", secret: $s, allow_private_network: true}')"
expect 201 "POST /integrations (http)"
api_integ=$(jq -r .id <<<"$body")
acall POST /integrations "$(jq -nc --arg u "$recorder/chat/hooks/$chat_token" \
  '{name: "smoke-chat", kind: "mattermost", secret: $u, allow_private_network: true}')"
expect 201 "POST /integrations (mattermost)"
chat_integ=$(jq -r .id <<<"$body")
acall GET /integrations
expect 200 "GET /integrations"
jq -e '[.[] | select(.name | startswith("smoke-"))] | length == 2 and all(.has_secret and .allow_private_network)' <<<"$body" >/dev/null ||
  fail "the integrations should show a stored secret and the private network switch: $body"
for secret in "$integ_secret" "$chat_token"; do
  if grep -qF -- "$secret" <<<"$body"; then fail "GET /integrations returns an integration secret"; fi
done
step "integrations: an HTTP API and a Mattermost webhook, both on the private network, secrets stored and never returned"

# With its placeholders filled in, each of those templates is accepted.
for id in alert-to-issue alert-to-issue-approved weekly-docs question-to-chat scheduled-report scheduled-check webhook-to-chat task-to-pull note-to-issue issue-digest stale-pulls; do
  acall POST /workflows/validate "$(jq -c --arg id "$id" --arg r "$fref" '.[] | select(.id == $id) | .definition
    | (if .settings.repository then .settings.repository.value = $r else . end)
    | (if .settings.chat then .settings.chat.value = "smoke-chat" else . end)
    | (if .settings.service then .settings.service.value = "smoke-api" else . end) | {definition: .}' "$tmp/templates.json")"
  expect 200 "validating template $id with its settings filled"
  [ "$(jq -c .problems <<<"$body")" = "[]" ] || fail "template $id with its settings filled has problems: $body"
done
step "templates: the eleven without an item are refused at their placeholders and accepted once filled"

# Webhook: an alert becomes an issue, then the team's API and chat are told in two lanes.
cat >"$tmp/alert.yaml" <<YAML
name: smoke-alert-to-issue
description: Smoke test of a webhook run without a repository.
triggers:
  - id: alert
    event: webhook.received
steps:
  - id: assess
    uses: agent.run
    with:
      workspace: none
      prompt: |-
        Decide whether a person has to act on this alert: {{ event.body.alert }}
      output:
        actionable: boolean
        title: string
        description: string
  - id: route
    branch:
      cases:
        - name: actionable
          if: {field: steps.assess.output.actionable, is: true}
          steps:
            - id: issue
              uses: forge.open_issue
              with:
                repository: $fref
                title: "{{ steps.assess.output.title }}"
                body: "{{ steps.assess.output.description }}"
            - id: both
              parallel:
                lanes:
                  - name: api
                    steps:
                      - id: report
                        uses: http.request
                        with:
                          integration: smoke-api
                          method: POST
                          path: /alert
                          body: {issue: "{{ steps.issue.number }}", alert: "{{ event.body.alert }}"}
                  - name: chat
                    steps:
                      - id: tell
                        uses: notify.send
                        with:
                          integration: smoke-chat
                          text: "An alert needs someone: {{ steps.issue.url }}"
      else:
        - id: ignore
          uses: http.request
          with: {integration: smoke-api, method: POST, path: /ignored}
YAML
acall POST /workflows "$(jq -nc --rawfile y "$tmp/alert.yaml" '{yaml: $y}')"
expect 201 "saving the alert workflow"
alert_wf=$(jq -r .id <<<"$body")
acall GET "/workflows/$alert_wf"
jq -e '.repositories == [] and (.definition | has("repositories") | not) and (.triggers | length == 1)
  and (.triggers[0] | .key == "alert" and .event == "webhook.received" and .needs_secret and (.has_secret | not) and (.url | test("/hooks/[A-Za-z0-9_-]{20,}$")))' <<<"$body" >/dev/null ||
  fail "the alert workflow should show its webhook without a secret: $body"
hook_url=$(jq -r '.triggers[0].url' <<<"$body")
hook_path="/hooks/${hook_url##*/hooks/}"
hook_url="$public$hook_path"

# hook URL PAYLOAD [CURL ARGS]: a POST of JSON; sets status and body.
hook() {
  local url=$1 payload=$2
  shift 2
  status=$(curl -sS -o "$tmp/body" -w '%{http_code}' -X POST -H 'Content-Type: application/json' --data "$payload" "$@" "$url") || status=000
  body=$(cat "$tmp/body" 2>/dev/null || true)
}
# sign PAYLOAD SECRET: the X-Hub-Signature-256 value for a body.
sign() { printf 'sha256=%s' "$(printf '%s' "$1" | openssl dgst -sha256 -hmac "$2" | sed 's/^.* //')"; }

alert='{"alert":"disk almost full on node-7"}'
hook "$hook_url" "$alert" -H "X-Hub-Signature-256: $(sign "$alert" "$hook_secret")" -H "X-GitHub-Delivery: $hook_delivery"
expect 404 "a webhook call before any secret is set"
acall PUT "/workflows/$alert_wf/triggers/alert/secret" '{"secret":"too-short"}'
expect 422 "a webhook secret that is too short"
acall PUT "/workflows/$alert_wf/triggers/alert/secret" "$(jq -nc --arg s "$hook_secret" '{secret: $s}')"
expect 204 "setting the webhook secret"
acall GET "/workflows/$alert_wf"
jq -e '.triggers[0].has_secret' <<<"$body" >/dev/null || fail "the webhook should show a secret after PUT: $body"
step "webhook: without a secret the address answers 404, a short secret is a 422, then the trigger shows has_secret"

hook "$hook_url" "$alert" -H "Authorization: Bearer wrong-$hook_secret"
expect 401 "a webhook call with a wrong bearer token"
hook "$hook_url" "$alert" -H "X-Hub-Signature-256: $(sign "$alert" "wrong-$hook_secret")" -H "X-GitHub-Delivery: $hook_delivery"
expect 401 "a webhook call with a wrong signature"
hook "$hook_url" "$alert" -H "X-GitHub-Delivery: $hook_delivery"
expect 401 "a webhook call with no credential"
acall GET "/runs?workflow_id=$alert_wf"
[ "$(jq length <<<"$body")" = 0 ] || fail "a refused webhook call started a run: $body"
hook "$hook_url" "$alert" -H "X-Hub-Signature-256: $(sign "$alert" "$hook_secret")" -H "X-GitHub-Delivery: $hook_delivery"
expect 202 "a signed webhook call"
hook "$hook_url" "$alert" -H "X-Hub-Signature-256: $(sign "$alert" "$hook_secret")" -H "X-GitHub-Delivery: $hook_delivery"
expect 202 "the same delivery again"
step "webhook: a wrong or missing credential answers 401, a signed call 202, and the same delivery 202 again"

acall GET "/runs?workflow_id=$alert_wf"
[ "$(jq length <<<"$body")" = 1 ] || fail "two deliveries with one id should be one run: $(jq -c '[.[] | {id, state}]' <<<"$body")"
alert_run=$(jq -r '.[0].id' <<<"$body")
wait_run "$alert_run"
[ "$(jq -r .state <<<"$body")" = done ] ||
  fail "the alert run ended $(jq -c '{state, outcome, reason, problem, steps: [.steps[] | {path, state, error}]}' <<<"$body")"
jq -e '.started_by.kind == "webhook" and .started_by.trigger == "alert" and .automatic and (.repository_id // "") == "" and .item == null' <<<"$body" >/dev/null ||
  fail "the alert run should say a webhook started it, without an item: $(jq -c '{started_by, automatic, repository_id, item}' <<<"$body")"
jq -e '([.steps[] | select(.kind == "branch")] | length == 1 and .[0].outcome == "actionable")
  and ([.steps[] | select(.step_id | IN("assess", "issue", "report", "tell")) | .state] | length == 4 and all(. == "done"))
  and ([.steps[] | select(.step_id == "ignore") | .state] == ["skipped"])
  and ([.steps[] | select(.kind == "parallel")] | length == 1)' <<<"$body" >/dev/null ||
  fail "the alert run's rows are wrong: $(jq -c '[.steps[] | {path, kind, step_id, state, outcome}]' <<<"$body")"
alert_number=$(jq -r '.steps[] | select(.step_id == "issue") | .outputs.number' <<<"$body")
alert_started_by=$(jq -r '.started_by | .kind + " " + .name' <<<"$body")
step "webhook run: the actionable arm ran, the other arm is skipped, both lanes are done, started by \"$alert_started_by\""

# Exactly one issue, one call to the API and one chat message; the repeated delivery changed none.
sleep 3
fcall GET /issues
[ "$(jq '.issues | length' <<<"$body")" = $((issues_before + 1)) ] || fail "expected exactly one new issue: $(jq -c '.issues[-3:]' <<<"$body")"
jq -e --argjson n "$alert_number" '.issues[-1] | .number == $n and .title == "Scripted answer for title" and .pull == false' <<<"$body" >/dev/null ||
  fail "the new issue is not the run's: $(jq -c '.issues[-1]' <<<"$body")"
fcall GET /calls
jq -e --argjson n "$alert_number" '(.calls | length) == 2
  and ([.calls[] | select(.path == "/recorder/api/alert")] | length == 1 and .[0].method == "POST" and .[0].bearer
        and (.[0].body | fromjson | .issue == $n and .alert == "disk almost full on node-7"))
  and ([.calls[] | select(.path | startswith("/recorder/chat/hooks/"))] | length == 1 and .[0].method == "POST"
        and (.[0].body | fromjson | .text | contains("An alert needs someone")))' <<<"$body" >/dev/null ||
  fail "the integrations should have been called once each: $body"
step "webhook run: issue #$alert_number opened once, the API called once with its bearer token, the chat told once"

# The listeners keep to their own routes.
call GET "$public/admin/v1/workflows"
expect 404 "the admin API on the public port"
call POST "${admin%/admin/v1}$hook_path" "$alert"
expect 404 "the webhook route on the admin port"
step "listeners: /admin/v1 is not served on the public port and /hooks not on the admin port"

# An integration a workflow uses cannot be deleted or renamed.
for id in "$api_integ" "$chat_integ"; do
  acall DELETE "/integrations/$id"
  expect 409 "deleting an integration that a workflow uses"
  jq -e '.error.message | contains("smoke-alert-to-issue")' <<<"$body" >/dev/null || fail "the 409 should name the workflow: $body"
done
acall PATCH "/integrations/$api_integ" '{"name":"smoke-api-renamed"}'
expect 409 "renaming an integration that a workflow uses"
step "integrations: one a workflow uses cannot be deleted or renamed (409 naming the workflow)"

# No secret in anything people or logs can read.
compose logs --no-color oas-server >"$tmp/hook-server.log" 2>&1 || fail "cannot read the server log"
compose logs --no-color oas-fakeoak >"$tmp/hook-jobs.log" 2>&1 || fail "cannot read the fake Oakestra log"
: >"$tmp/hook-reads.json"
for path in "/workflows/$alert_wf" "/workflows/$alert_wf/export" "/workflows/$alert_wf/versions" "/runs/$alert_run" \
  "/runs?workflow_id=$alert_wf" /integrations "/integrations/$api_integ" "/integrations/$chat_integ"; do
  acall GET "$path"
  expect 200 "GET $path"
  printf '%s\n' "$body" >>"$tmp/hook-reads.json"
done
for secret in "$hook_secret" "$integ_secret" "$chat_token"; do
  for f in hook-reads.json hook-server.log hook-jobs.log; do
    if grep -qF -- "$secret" "$tmp/$f"; then fail "a webhook or integration secret appears in $f"; fi
  done
done
step "no webhook or integration secret in any answer, the server log or the job output"

# Manual trigger: a form with a required field.
cat >"$tmp/ask.yaml" <<YAML
name: smoke-ask
triggers:
  - id: ask
    event: manual.started
    with:
      fields:
        question:
          type: text
          label: Question
          required: true
          max_length: 200
steps:
  - id: stop
    end:
      state: done
      outcome: answered
      reason: "Asked: {{ event.inputs.question }}"
YAML
acall POST /workflows "$(jq -nc --rawfile y "$tmp/ask.yaml" '{yaml: $y}')"
expect 201 "saving the form workflow"
ask_wf=$(jq -r .id <<<"$body")
acall POST "/workflows/$ask_wf/runs" '{"trigger":"ask","inputs":{}}'
expect 422 "a form run without its required field"
jq -e '.error.message | contains("inputs.question")' <<<"$body" >/dev/null || fail "the 422 should name inputs.question: $body"
acall GET "/runs?workflow_id=$ask_wf"
[ "$(jq length <<<"$body")" = 0 ] || fail "a refused form run started a run: $body"
acall POST "/workflows/$ask_wf/runs" '{"trigger":"ask","inputs":{"question":"why?"}}'
expect 201 "a form run with its field"
ask_run=$(jq -r .id <<<"$body")
wait_run "$ask_run"
jq -e '.state == "done" and .outcome == "answered" and .started_by.kind == "manual" and .reason == "Asked: why?"' <<<"$body" >/dev/null ||
  fail "the form run should end answered: $(jq -c '{state, outcome, reason, started_by}' <<<"$body")"
step "form: a run without the required field is a 422 naming inputs.question, with it the run is done"

# Schedule trigger: a next time on save, nothing under 5 minutes apart, nothing while disabled.
cat >"$tmp/weekly.yaml" <<YAML
name: smoke-weekly
triggers:
  - id: weekly
    event: schedule.due
    with: {cron: "0 6 * * 1", timezone: Europe/Berlin}
steps:
  - id: stop
    end: {state: done, outcome: ticked, reason: The schedule fired.}
YAML
now_ms=$(( $(date +%s) * 1000 ))
acall POST /workflows "$(jq -nc --rawfile y "$tmp/weekly.yaml" '{yaml: $y}')"
expect 201 "saving the schedule workflow"
weekly_wf=$(jq -r .id <<<"$body")
acall GET "/workflows/$weekly_wf"
jq -e --argjson now "$now_ms" '.triggers[0] | .event == "schedule.due" and .next_due_at > $now and (.url // "") == ""' <<<"$body" >/dev/null ||
  fail "a saved schedule should show its next due time: $(jq -c .triggers <<<"$body")"
sed -e 's/0 6 \* \* 1/*\/2 * * * */' -e 's/smoke-weekly/smoke-weekly-fast/' "$tmp/weekly.yaml" >"$tmp/fast.yaml"
acall POST /workflows "$(jq -nc --rawfile y "$tmp/fast.yaml" '{yaml: $y}')"
expect 422 "a schedule firing every two minutes"
acall POST "/workflows/$weekly_wf/disable"
expect 200 "disabling the schedule workflow"
acall GET "/workflows/$weekly_wf"
jq -e '.enabled == false and (.triggers[0].next_due_at // null) == null' <<<"$body" >/dev/null ||
  fail "a disabled schedule should show no next due time: $(jq -c '{enabled, triggers}' <<<"$body")"
acall POST "/workflows/$weekly_wf/enable"
expect 200 "enabling the schedule workflow"
acall GET "/workflows/$weekly_wf"
jq -e --argjson now "$now_ms" '.triggers[0].next_due_at > $now' <<<"$body" >/dev/null ||
  fail "an enabled schedule should show its next due time again: $(jq -c .triggers <<<"$body")"
step "schedule: saving shows next_due_at, a cron under 5 minutes is refused, disabling clears it"

# Everything above is removed again; two polls then make the issue the run opened history before
# any item workflow listens to the repository.
for id in "$alert_wf" "$ask_wf" "$weekly_wf"; do
  acall DELETE "/workflows/$id"
  expect 204 "DELETE /workflows/$id"
done
hook "$hook_url" "$alert" -H "X-Hub-Signature-256: $(sign "$alert" "$hook_secret")" -H "X-GitHub-Delivery: smoke-after-delete-$RANDOM"
expect 404 "a webhook call after the workflow was deleted"
for id in "$api_integ" "$chat_integ"; do
  acall DELETE "/integrations/$id"
  expect 204 "DELETE /integrations/$id"
done
fcall DELETE /calls
expect 204 "clearing the fake's recorded calls"
two_polls
step "webhook, form and schedule workflows and both integrations removed"

# Bug enrichment first: triage's workflow.start step names it, and the warning goes away.
save_workflow "$(tdef enrichment "$fref")"
enrich_wf=$workflow
save_workflow "$(tdef triage "$fref")"
triage_wf=$workflow
[ "$(jq -c .warnings <<<"$body")" = "[]" ] || fail "triage should find the Bug enrichment workflow: $body"
# The review workflow reviews every pull request when it is opened or gets a new head, drafts only
# on a request (the four pull request events added to the review request and the command).
save_workflow "$(tdef review "$fref" | with_pull_events)"
review_wf=$workflow
jq -e --arg r "$fref" '.repositories == [$r]' <<<"$body" >/dev/null || fail "the review workflow does not listen to the repository: $body"
review_version=$(jq -r .version <<<"$body")
acall GET "/repositories/$frepo"
jq -e '[.workflows[].name] == ["Bug enrichment", "Issue triage", "Pull request review"]' <<<"$body" >/dev/null ||
  fail "unexpected workflows on the repository: $body"

for s in forge_connection forge_access llm_endpoint workflow; do
  acall POST "/setup/$s/verify"
  expect 200 "verifying setup step $s"
  [ "$(jq -r .status <<<"$body")" = done ] || fail "setup step $s is not done: $(jq -c '{status, message, hint}' <<<"$body")"
  no_secrets "setup step $s"
done
acall POST /setup/test_run/verify
expect 200 "verifying setup step test_run"
[ "$(jq -r .status <<<"$body")" = todo ] || fail "test_run should wait for a test run: $(jq -c '{status, message}' <<<"$body")"
step "setup: every step up to the test run is done"

acall POST "/workflows/$review_wf/runs" "$(jq -nc --arg r "$frepo" --argjson n "$pr_dry" '{repository_id: $r, kind: "pull", number: $n, dry_run: true}')"
expect 201 "starting the dry-run review"
dry_run=$(jq -r .id <<<"$body")
wait_run "$dry_run"
[ "$(jq -r .state <<<"$body")" = done ] || fail "dry run ended $(jq -c '{state, outcome, reason, problem, steps: [.steps[] | {step_id, state, error}]}' <<<"$body")"
jq -e '.dry_run and ([.steps[].step_id] == ["review", "post"])
  and (.steps[] | select(.step_id == "post") | .preview.posted == false and (.preview.body | length > 0) and (.preview.comments | length >= 1))' <<<"$body" >/dev/null ||
  fail "dry-run preview is empty or claims to be posted: $(jq -c '[.steps[] | {step_id, preview}]' <<<"$body")"
dry_comments=$(jq '.steps[] | select(.step_id == "post") | .preview.comments | length' <<<"$body")
dry_job=$(jq -r '.steps[] | select(.step_id == "review") | .job_id' <<<"$body")
acall GET "/jobs/$dry_job"
jq -e '.dry_run and .state == "done"' <<<"$body" >/dev/null || fail "the dry run's job is not a finished dry run: $(jq -c '{dry_run, state}' <<<"$body")"
fcall GET "/pulls/$pr_dry"
[ "$(jq '(.reviews | length) + (.comments | length)' <<<"$body")" = 0 ] || fail "the dry run wrote to the pull request: $body"
step "dry run: preview with $dry_comments inline comment(s), nothing posted"

acall POST /setup/test_run/verify
[ "$(jq -r .status <<<"$body")" = done ] || fail "test_run is not done after the dry run: $(jq -c '{status, message}' <<<"$body")"
acall GET /setup
[ "$(jq -r .complete <<<"$body")" = true ] || fail "setup is not complete: $(jq -c '[.steps[] | {id, status}]' <<<"$body")"
step "setup: complete"

# reviews_at N COUNT: the pull request has COUNT reviews.
reviews_at() {
  fcall GET "/pulls/$1"
  [ "$status" = 200 ] && [ "$(jq '.reviews | length' <<<"$body")" -ge "$2" ]
}
fcall POST /pulls '{"title":"Add a function","user":"erin"}'
expect 201 "opening a pull request on the fake"
pr=$(jq -r .number <<<"$body")
head1=$(jq -r .head_sha <<<"$body")
wait_for "a review of pull request #$pr" reviews_at "$pr" 1
jq -e --arg h "$head1" '(.reviews | length) == 1 and .reviews[0].commit_id == $h and .reviews[0].event == "COMMENT"
  and (.reviews[0].comments | length) >= 1 and (.reviews[0].body | contains("Outside the diff"))' <<<"$body" >/dev/null ||
  fail "unexpected review on #$pr: $(jq -c .reviews <<<"$body")"
step "pull request #$pr: one review at its head with $(jq '.reviews[0].comments | length' <<<"$body") inline comment(s), the off-diff finding in the body"

fcall POST "/pulls/$pr/commits" '{}'
expect 201 "pushing to pull request #$pr"
head2=$(jq -r .head_sha <<<"$body")
wait_for "a second review of pull request #$pr" reviews_at "$pr" 2

# settled: every job of the repository is terminal and no run is between two steps (a run that
# waits for a person is fine).
settled() {
  acall GET "/jobs?repository_id=$frepo"
  [ "$status" = 200 ] && jq -e 'all(.[]; .state | IN("done", "failed", "cancelled"))' <<<"$body" >/dev/null || return 1
  acall GET "/runs?repository_id=$frepo"
  [ "$status" = 200 ] && jq -e 'all(.[]; .state != "running")' <<<"$body" >/dev/null
}
two_polls
wait_for "the jobs and runs of $full_name to settle" settled
fcall GET "/pulls/$pr"
jq -e --arg a "$head1" --arg b "$head2" '(.reviews | length) == 2 and ([.reviews[].commit_id] == [$a, $b])
  and all(.reviews[]; (.comments | length) >= 1)' <<<"$body" >/dev/null ||
  fail "pull request #$pr should have one review per head: $(jq -c '[.reviews[] | {commit_id, comments: (.comments | length)}]' <<<"$body")"
acall GET "/jobs?repository_id=$frepo"
[ "$(jq --argjson n "$pr" '[.[] | select(.kit == "review" and .subject.number == $n)] | length' <<<"$body")" = 2 ] ||
  fail "expected two review jobs for #$pr: $body"
acall GET "/runs?workflow_id=$review_wf&kind=pull&number=$pr"
expect 200 "GET /runs of the review workflow on #$pr"
jq -e --argjson v "$review_version" 'length == 2 and all(.[]; .state == "done" and .automatic and (.dry_run | not) and .version == $v)' <<<"$body" >/dev/null ||
  fail "expected two finished automatic runs of the review workflow on #$pr: $body"
step "pull request #$pr: a second review for the new head, none duplicated, one run per head"

fcall POST /comments "$(jq -nc --argjson n "$pr_dry" '{number: $n, user: "mallory", permission: "read", body: "/oak review"}')"
expect 201 "commenting as a reader"
two_polls
wait_for "the jobs and runs of $full_name to settle" settled
acall GET "/jobs?repository_id=$frepo"
[ "$(jq --argjson n "$pr_dry" '[.[] | select(.subject.number == $n and (.dry_run | not))] | length' <<<"$body")" = 0 ] ||
  fail "a /oak review from a user without write access started a job: $body"
acall GET "/runs?workflow_id=$review_wf&kind=pull&number=$pr_dry"
[ "$(jq '[.[] | select(.dry_run | not)] | length' <<<"$body")" = 0 ] ||
  fail "a /oak review from a user without write access started a run: $body"
fcall GET "/pulls/$pr_dry"
jq -e '(.reviews | length) == 0 and (.reactions | length) == 0' <<<"$body" >/dev/null ||
  fail "the reader's /oak review got an answer: $body"
step "\"/oak review\" from a user without write access: no run, no job, no reaction"

# marked N MARKER: issue N has a comment carrying the marker.
marked() {
  fcall GET "/issues/$1"
  [ "$status" = 200 ] && jq -e --arg m "<!-- oakassistant:$2" 'any(.comments[]; .body | contains($m))' <<<"$body" >/dev/null
}
fcall POST /issues '{"title":"Add gives wrong results","body":"Add(2, 2) returns 5 on my machine.","user":"erin"}'
expect 201 "opening an issue on the fake"
issue=$(jq -r .number <<<"$body")
wait_for "the triage comment on issue #$issue" marked "$issue" triage
jq -e '.comments[] | select(.body | contains("<!-- oakassistant:triage")) | .body | contains("/oak triage thorough")' <<<"$body" >/dev/null ||
  fail "the triage comment of a Fast triage does not offer a thorough one: $body"
# The template only comments and words the comment from the issue as it is, so it claims no label
# or assignee.
jq -e '.comments[] | select(.body | contains("<!-- oakassistant:triage")) | .body | (contains("**Labels:**") or contains("Assigned ")) | not' <<<"$body" >/dev/null ||
  fail "the comment of the default triage claims a label or an assignee that was never set: $(jq -c '[.comments[].body]' <<<"$body")"
# triage_job N: the last body is the detail of issue N's triage job.
triage_job() {
  acall GET "/jobs?repository_id=$frepo"
  local id
  id=$(jq -r --argjson n "$1" '[.[] | select(.kit == "triage" and .subject.number == $n)][0].id // empty' <<<"$body")
  [ -n "$id" ] || fail "no triage job for issue #$1"
  wait_job "$id"
}
triage_job "$issue"
jq -e --arg m "$judge" '.decision_model == $m and .result.decisions.depth == "fast" and .result.decisions.model == $m
  and any(.events[]; .message | test("Decision model .* answered [0-9]+ questions"))
  and (any(.events[]; .message | startswith("runner: Agent started")) | not)' <<<"$body" >/dev/null ||
  fail "issue #$issue was not triaged Fast by the decision model: $(jq -c '{decision_model, decisions: .result.decisions, events: [.events[].message]}' <<<"$body")"
step "issue #$issue: Fast triage by $judge, comment posted without an agent run"
wait_for "the bug enrichment comment on issue #$issue" marked "$issue" enrich
jq -e '(.labels | length) == 0 and (.assignees | length) == 0 and .type == null' <<<"$body" >/dev/null ||
  fail "a triage workflow with the default settings changed labels, assignees or the issue type: $body"
wait_for "the jobs and runs of $full_name to settle" settled
acall GET "/runs?workflow_id=$triage_wf&kind=issue&number=$issue"
expect 200 "GET /runs of the triage workflow on #$issue"
jq -e 'length == 1 and .[0].state == "done"' <<<"$body" >/dev/null || fail "expected one finished triage run on #$issue: $body"
triage_run=$(jq -r '.[0].id' <<<"$body")
# The template has no step that changes the issue: just triage, its comment and the enrichment start.
acall GET "/runs/$triage_run"
jq -e '([.steps[].step_id] == ["triage", "comment", "enrich"]) and all(.steps[]; .state != "skipped")' <<<"$body" >/dev/null ||
  fail "the default triage run should have a triage, a comment and an enrich step, none skipped: $(jq -c '[.steps[] | {step_id, state, error}]' <<<"$body")"
acall GET "/runs?workflow_id=$enrich_wf&kind=issue&number=$issue"
jq -e --arg p "$triage_run" 'length == 1 and .[0].state == "done" and .[0].parent_run_id == $p' <<<"$body" >/dev/null ||
  fail "the enrichment run should be one finished run started by the triage run: $body"
step "issue #$issue: bug enrichment posted by a run its triage run started, labels and assignees untouched"

# What the triage workflow did is counted (read from the database) and the backlog can be listed.
acall GET "/workflows/$triage_wf/outcomes?repository_id=$frepo"
expect 200 "GET outcomes"
jq -e '.days == 30 and (.windows | type == "array") and (.windows | any(.step_id == "triage" and .uses == "triage.run"))' <<<"$body" >/dev/null ||
  fail "unexpected outcomes: $body"
acall GET "/workflows/$triage_wf/backfill?repository_id=$frepo"
expect 200 "GET backfill"
jq -e --argjson n "$issue" '.max_batch == 100 and (.items | any(.number == $n and .status == "done"))' <<<"$body" >/dev/null ||
  fail "the backfill list should show issue #$issue as done: $body"
step "triage workflow: outcomes and the backfill list answer, issue #$issue is done"

# Adding the writing steps makes a new version; runs started from here on pin it.
acall GET "/workflows/$triage_wf"
triage_version=$(jq -r .version <<<"$body")
acall PUT "/workflows/$triage_wf" "$(jq -nc --argjson v "$triage_version" --argjson d "$(tdef triage "$fref" | with_triage_writes)" '{base_version: $v, definition: $d}')"
expect 200 "saving the triage workflow with its writing steps"
[ "$(jq -r .version <<<"$body")" = $((triage_version + 1)) ] || fail "saving should make a new version: $body"
# labelled N: issue N has a label and its triage comment.
labelled() {
  marked "$1" triage && jq -e '(.labels | length) > 0' <<<"$body" >/dev/null
}
# The decision model stops answering (501, like a vLLM without decision support): the next
# triage falls back to the language model and still finishes.
fcall POST /decisions '{"enabled":false}'
expect 200 "switching the fake decision model off"
fcall POST /issues '{"title":"Sub panics","body":"Calling Sub(1, 2) panics.","user":"erin"}'
expect 201 "opening a second issue on the fake"
issue2=$(jq -r .number <<<"$body")
wait_for "labels on issue #$issue2" labelled "$issue2"
wait_for "the jobs and runs of $full_name to settle" settled
fcall GET "/issues/$issue2"
jq -e '(.labels | index("bug")) != null and (.assignees | length) <= 1 and .type == "Bug"' <<<"$body" >/dev/null ||
  fail "triage with its writing steps: unexpected labels, assignees or issue type: $(jq -c '{labels, assignees, type}' <<<"$body")"
# The comment reads the issue when it posts, so it lists the label as set.
jq -e '.comments[] | select(.body | contains("<!-- oakassistant:triage")) | .body | contains("**Labels:**")' <<<"$body" >/dev/null ||
  fail "the triage comment on #$issue2 does not list the label the workflow set: $(jq -c '[.comments[].body]' <<<"$body")"
step "issue #$issue2 with the writing steps: labels $(jq -c .labels <<<"$body"), assignees $(jq -c .assignees <<<"$body"), type $(jq -c .type <<<"$body")"
triage_job "$issue2"
jq -e '(.result.decisions == null) and any(.events[]; .message | contains("The decision model did not answer"))
  and any(.events[]; .message | startswith("runner: Agent started"))' <<<"$body" >/dev/null ||
  fail "issue #$issue2 did not fall back to the language model: $(jq -c '{decisions: .result.decisions, events: [.events[].message]}' <<<"$body")"
fcall POST /decisions '{"enabled":true}'
expect 200 "switching the fake decision model back on"
acall GET "/runs?workflow_id=$triage_wf&kind=issue&number=$issue2"
jq -e --argjson v "$((triage_version + 1))" 'length == 1 and .[0].state == "done" and .[0].version == $v' <<<"$body" >/dev/null ||
  fail "the run on #$issue2 should be finished and pinned to version $((triage_version + 1)): $body"
acall GET "/runs?workflow_id=$triage_wf&kind=issue&number=$issue"
jq -e 'all(.[]; .version == 1)' <<<"$body" >/dev/null || fail "the first run lost its version: $body"
step "issue #$issue2: the decision model did not answer, the language model triaged instead; its run pinned the new version"

# ---- Fix with approval (fix-with-approval): plan, approval, pull request, review feedback, stop; a merge ends a second run ----

handle=$(jq -r .handle <<<"$app")
acall PATCH "/connections/$fconn" "$(jq -nc --arg h "$handle" '{handle: $h}')"
expect 200 "setting the connection's handle"
[ "$(jq -r .handle <<<"$body")" = "$handle" ] || fail "the handle was not stored: $body"
# Triage and enrichment stay out of the way of the issues below.
for id in "$triage_wf" "$enrich_wf"; do
  acall POST "/workflows/$id/disable"
  expect 200 "disabling workflow $id"
done
save_workflow "$(tdef fix-with-approval "$fref")"
fix_wf=$workflow
# Only one enabled workflow per repository may listen to the assignment of the assistant, whichever
# of the fix templates it is made from.
for other in fix-now plan-fix; do
  acall POST /workflows "$(jq -nc --argjson d "$(tdef "$other" "$fref" | jq -c '.name += " too"')" '{definition: $d}')"
  expect 422 "a second workflow ($other) on issue.assigned_to_assistant"
  jq -e '.error.message | contains("issue.assigned_to_assistant")' <<<"$body" >/dev/null || fail "the 422 for $other does not name the trigger: $body"
done
step "fix with approval: workflow made from fix-with-approval saved for handle $handle, a second one on the assignment (fix-now, plan-fix) is refused"

# plan_body N: the last body is issue N and plan is its fix issue comment ("" without one).
plan_body() {
  fcall GET "/issues/$1"
  plan=$(jq -r '[.comments[] | select(.body | contains("<!-- oakassistant:fix"))][0] // {} | .body // ""' <<<"$body")
  plan_id=$(jq -r '[.comments[] | select(.body | contains("<!-- oakassistant:fix"))][0] // {} | .id // ""' <<<"$body")
  [ "$status" = 200 ]
}
# plan_says N TEXT: issue N's plan comment contains TEXT.
plan_says() { plan_body "$1" && grep -qF -- "$2" <<<"$plan"; }
# fix_jobs PHASE: the number of fix issue jobs of that phase.
fix_jobs() {
  acall GET "/jobs?repository_id=$frepo"
  jq --arg p "$1" '[.[] | select(.kit == "fix" and .phase == $p)] | length' <<<"$body"
}
# fix_run N: the last body is the list of the fix workflow's runs on issue N.
fix_run() { acall GET "/runs?workflow_id=$fix_wf&kind=issue&number=$1"; }

fcall POST /issues '{"title":"Add ignores overflow","body":"Add(math.MaxInt, 1) wraps around silently.","user":"erin"}'
expect 201 "opening the issue to fix"
fissue=$(jq -r .number <<<"$body")
fcall POST "/issues/$fissue/assignees" "$(jq -nc --arg h "$handle" '{logins: [$h]}')"
expect 200 "assigning the handle to issue #$fissue"
wait_for "the plan on issue #$fissue" plan_says "$fissue" "OakAssistant plan"
grep -qF '`calc.go`' <<<"$plan" && grep -qF "to start" <<<"$plan" || fail "unexpected plan on #$fissue: $plan"
fix_run "$fissue"
jq -e 'length == 1 and .[0].state == "waiting"' <<<"$body" >/dev/null || fail "the run should wait for the approval of its plan: $body"
fix_run_1=$(jq -r '.[0].id' <<<"$body")
acall GET "/runs/$fix_run_1"
jq -e '.steps | any(.step_id == "approval" and .state == "waiting" and .waits_for != null and (.deadline != null))' <<<"$body" >/dev/null ||
  fail "the approval wait is not open: $(jq -c '[.steps[] | {step_id, state}]' <<<"$body")"
step "issue #$fissue: assigning $handle got a plan, and the run waits for its approval"

fcall POST "/comments/$plan_id/reactions" '{"user":"carol","content":"+1"}'
expect 201 "a thumbs-up by carol (triage)"
two_polls
wait_for "the jobs and runs of $full_name to settle" settled
[ "$(fix_jobs implement)" = 0 ] || fail "a thumbs-up without write access started the implementation: $body"
step "issue #$fissue: a thumbs-up without write access starts nothing"

fcall POST "/comments/$plan_id/reactions" '{"user":"bob","content":"+1"}'
expect 201 "a thumbs-up by bob (write)"
wait_for "a pull request for issue #$fissue" plan_says "$fissue" "Opened #"
fpr=$(grep -oE 'Opened #[0-9]+' <<<"$plan" | head -1 | tr -dc 0-9)
fbranch="oakassistant/issue-$fissue"
fcall GET "/pulls/$fpr"
expect 200 "GET the bot's pull request #$fpr"
jq -e --arg b "$fbranch" --arg c "Closes #$fissue" '.head_ref == $b and .draft and (.body | startswith($c))
  and (.user | endswith("[bot]")) and .requested_reviewers == ["bob"] and .title == "fix: handle the reported case"' <<<"$body" >/dev/null ||
  fail "unexpected pull request #$fpr: $(jq -c '{head_ref, draft, user, title, body, requested_reviewers}' <<<"$body")"
fhead1=$(jq -r .head_sha <<<"$body")
fcall GET "/files?ref=$fbranch&path=calc.go"
expect 200 "reading calc.go on $fbranch"
jq -e '.content | contains("// Fixed as planned by the fake model.")' <<<"$body" >/dev/null || fail "calc.go was not edited: $body"
fcall GET "/files?ref=$fhead1&path=fakefix_test.go"
expect 200 "reading the new test on $fbranch"
step "issue #$fissue: bob's thumbs-up got pull request #$fpr from $fbranch with the edit and a new test"

fcall POST "/pulls/$fpr/review-comments" '{"user":"bob","path":"calc.go","line":3,"body":"Say in the comment what was fixed."}'
expect 201 "an inline comment by bob"
finline=$(jq -r .id <<<"$body")
fcall POST "/pulls/$fpr/reviews" '{"user":"bob","event":"REQUEST_CHANGES","body":"Is the new test needed?"}'
expect 201 "a review by bob"
# answered: the inline comment has the bot's thumbs-up and the review its reply.
answered() {
  fcall GET "/pulls/$fpr"
  [ "$status" = 200 ] && jq -e --arg r "review-comment-$finline:+1" '(.reactions | index($r)) != null
    and any(.comments[]; .body | contains("The fake model keeps this as planned."))' <<<"$body" >/dev/null
}
wait_for "the answers to bob's review on #$fpr" answered
fhead2=$(jq -r .head_sha <<<"$body")
[ "$fhead2" != "$fhead1" ] || fail "the feedback job committed nothing to #$fpr"
fcall GET "/files?ref=$fhead2&path=calc.go"
jq -e '.content | contains("// Adjusted after review by the fake model.")' <<<"$body" >/dev/null || fail "the feedback commit lacks the edit: $body"
step "pull request #$fpr: review feedback got a commit, a thumbs-up on the inline comment and a reply to the review"

fcall POST /comments "$(jq -nc --argjson n "$fpr" '{number: $n, user: "bob", permission: "write", body: "/oak stop"}')"
expect 201 "/oak stop on #$fpr"
wait_for "the stop on issue #$fissue" plan_says "$fissue" "Stopped by \`bob\`"
jq -e --arg h "$handle" '.assignees | index($h) == null' <<<"$body" >/dev/null || fail "the handle is still assigned to #$fissue: $body"
fcall GET "/pulls/$fpr"
[ "$(jq -r .state <<<"$body")" = open ] || fail "the stop closed #$fpr: $body"
wait_run "$fix_run_1"
jq -e '.state == "cancelled" and .outcome == "stopped" and .finally_state == "done"' <<<"$body" >/dev/null ||
  fail "the stopped run should be cancelled with outcome stopped: $(jq -c '{state, outcome, reason, finally_state}' <<<"$body")"
step "issue #$fissue: \"/oak stop\" ended the run (cancelled, stopped), #$fpr stays open, $handle is unassigned"

fcall POST /issues '{"title":"Sub ignores overflow","body":"Sub(math.MinInt, 1) wraps around silently.","user":"erin"}'
expect 201 "opening a second issue to fix"
fissue2=$(jq -r .number <<<"$body")
fcall POST /comments "$(jq -nc --argjson n "$fissue2" '{number: $n, user: "bob", permission: "write", body: "/oak fix keep it small"}')"
expect 201 "/oak fix on #$fissue2"
wait_for "the plan on issue #$fissue2" plan_says "$fissue2" "OakAssistant plan"
fcall POST /comments "$(jq -nc --argjson n "$fissue2" '{number: $n, user: "bob", permission: "write", body: "/oak approve"}')"
expect 201 "/oak approve on #$fissue2"
wait_for "a pull request for issue #$fissue2" plan_says "$fissue2" "Opened #"
fpr2=$(grep -oE 'Opened #[0-9]+' <<<"$plan" | head -1 | tr -dc 0-9)
fcall POST "/pulls/$fpr2/merge"
expect 200 "merging #$fpr2"
wait_for "the end of the run on issue #$fissue2" plan_says "$fissue2" "Merged in #$fpr2."
fix_run "$fissue2"
fix_run_2=$(jq -r '.[0].id' <<<"$body")
wait_run "$fix_run_2"
[ "$(jq -r .state <<<"$body")" = done ] || fail "the merged fix run did not end done: $(jq -c '{state, outcome, reason}' <<<"$body")"
step "issue #$fissue2: \"/oak fix\" and \"/oak approve\" got #$fpr2, and its merge ended the run"
wait_for "the jobs and runs of $full_name to settle" settled
[ "$(fix_jobs plan) $(fix_jobs implement) $(fix_jobs feedback)" = "2 2 1" ] ||
  fail "expected 2 plan, 2 implement and 1 feedback jobs: $(jq -c '[.[] | select(.kit == "fix") | {phase, state, number: .subject.number}]' <<<"$body")"
acall POST "/runs/$fix_run_2/retry"
expect 409 "retrying a finished run"
jq -e '.error.code == "invalid_state"' <<<"$body" >/dev/null || fail "retrying a done run should be invalid_state: $body"

acall GET "/jobs?repository_id=$frepo"
jq -e 'all(.[]; .state == "done")' <<<"$body" >/dev/null ||
  fail "a job of the full run did not finish well: $(jq -c '[.[] | select(.state != "done") | {kit, number: .subject.number, state, error}]' <<<"$body")"
njobs=$(jq length <<<"$body")
acall GET "/runs?repository_id=$frepo"
jq -e 'all(.[]; .state | IN("done", "cancelled"))' <<<"$body" >/dev/null ||
  fail "a run of the full run did not end well: $(jq -c '[.[] | select(.state | IN("done", "cancelled") | not) | {workflow_name, number: .item.number, state, outcome, reason, problem}]' <<<"$body")"
nruns=$(jq length <<<"$body")
runs=$(jq -r '.[].id' <<<"$body")
step "full run: $njobs jobs, all done, and $nruns runs, none failed"

no_services() {
  call GET "$fake/__fake/services"
  [ "$status" = 200 ] &&
    [ "$(jq '[.services[] | select(.microservice_name // .service_name // "" | startswith("oasjob"))] | length' <<<"$body")" = 0 ]
}
wait_for "no job service left on the fake Oakestra" no_services
step "no job service is left on the fake Oakestra"

# The server's log, and the fake Oakestra's, which carries every job process's output.
compose logs --no-color oas-server >"$tmp/server.log" 2>&1 || fail "cannot read the server log (is COMPOSE_PROJECT_NAME right?)"
compose logs --no-color oas-fakeoak >"$tmp/jobs.log" 2>&1 || fail "cannot read the fake Oakestra log"
grep -q "exec output" "$tmp/jobs.log" || fail "the fake Oakestra log holds no job output; is it in exec mode?"
key_line=$(sed -n 2p <<<"$app_key")
for f in server jobs; do
  for secret in "$model_key" "$key_line" "$hook_secret" "$integ_secret" "$chat_token"; do
    if grep -qF -- "$secret" "$tmp/$f.log"; then fail "a secret appears in the $f log"; fi
  done
  if grep -qE 'PRIVATE KEY|oasjob_[A-Za-z0-9_-]{20,}|ghs_fake[0-9]+' "$tmp/$f.log"; then
    fail "a key or token appears in the $f log (kinds: $(grep -oE 'PRIVATE KEY|oasjob_|ghs_fake' "$tmp/$f.log" | sort -u | tr '\n' ' '))"
  fi
done
step "no App key, model key, job token or installation token in the server log or the job output"

# The runs and the workflows are readable by every user, so they must hold no secret either.
: >"$tmp/runs.json"
for id in $runs; do
  acall GET "/runs/$id"
  expect 200 "GET /runs/$id"
  printf '%s\n' "$body" >>"$tmp/runs.json"
done
for id in "$review_wf" "$triage_wf" "$enrich_wf" "$fix_wf"; do
  acall GET "/workflows/$id"
  expect 200 "GET /workflows/$id"
  printf '%s\n' "$body" >>"$tmp/runs.json"
  curl -sS "$admin/workflows/$id/export" >>"$tmp/runs.json"
done
for secret in "$model_key" "$key_line" "$llm_key"; do
  if grep -qF -- "$secret" "$tmp/runs.json"; then fail "a secret appears in a run or workflow"; fi
done
if grep -qE 'PRIVATE KEY|oasjob_[A-Za-z0-9_-]{20,}|ghs_fake[0-9]+' "$tmp/runs.json"; then fail "a key or token appears in a run or workflow"; fi
step "no key or token in any of the $nruns runs or in the workflows and their exports"

for id in "$fix_wf" "$review_wf" "$triage_wf" "$enrich_wf"; do
  acall DELETE "/workflows/$id"
  expect 204 "DELETE /workflows/$id"
done
acall GET "/repositories/$frepo"
[ "$(jq -c .workflows <<<"$body")" = "[]" ] || fail "the repository still lists a deleted workflow: $body"
acall DELETE "/repositories/$frepo"
expect 204 "DELETE /repositories/$frepo"
acall DELETE "/connections/$fconn"
expect 204 "DELETE /connections/$fconn"
acall DELETE "/llm-endpoints/$fendpoint"
expect 204 "DELETE /llm-endpoints/$fendpoint"
step "full run: workflows, repository, connection and endpoint removed"

echo "smoke: ok"
