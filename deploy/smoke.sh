#!/usr/bin/env bash
# End-to-end check of the standalone demo stack (compose.standalone.yaml):
#
#   docker compose -f compose.standalone.yaml up -d --build --wait
#   deploy/smoke.sh
#
# First the parts that need no forge or model: health and readiness, the listener split (no
# admin API on the public port, the job API refuses unknown tokens), the feature list, the setup
# checklist states, runtime settings (validation is all-or-nothing), a GitHub connection and LLM
# endpoints whose self-checks fail and must say why in plain words without echoing a secret (they
# point at the fake Oakestra, which answers like a server that is neither GitHub nor a model), a
# repository with feature modes and options, the job routes and the delete rules.
#
# Then a full run against oas-fakeforge (a fake GitHub with git over HTTP and a scripted model
# server), with every job run by a real oas-runner process that the fake Oakestra starts: the
# connection and the LLM endpoint pass all their checks, the setup checklist is walked to the
# test run, a dry-run review renders a preview and posts nothing, a pull request gets exactly one
# review per head with an inline comment, a "/oak review" from a user without write access starts
# nothing, an issue gets a Fast triage by the decision model (no agent run) and the bug enrichment
# follow-up, and triage in apply mode sets the label and one assignee through the language model
# after the fake decision model was switched off (the fallback). Fix issue then runs in apply mode: assigning
# the connection's handle gets a plan, a thumbs-up by a user without write access does nothing and one by a
# writer gets a pull request from a real commit on oakassistant/issue-N, an inline comment and a review get a
# feedback commit, a thumbs-up and a reply, and "/oak stop" ends the run; a second run by "/oak fix" and "/oak
# approve" ends when its pull request is merged. At the end no job service may be left on the fake
# Oakestra, and neither the App's private key, the model key, a job token nor an installation
# token may appear in the server's log or in the job processes' output (the fake Oakestra's log).
#
# Leftovers of an interrupted run (names starting with "smoke-", and the fake's repository) are
# removed first, and everything this run creates on the server is removed at the end; the fake
# forge keeps its issues and pull requests, which a later run's baseline treats as history.
#
# Needs bash, curl, jq, openssl and docker (for the logs; the compose project is taken from
# COMPOSE_PROJECT_NAME like docker compose does). Ports follow compose.standalone.yaml
# (OAS_PORT, OAS_ADMIN_PORT, OAS_FAKEOAK_PORT, OAS_FAKEFORGE_PORT). The stack must run with
# OAS_ADMIN_AUTH=none, as that file sets it. SMOKE_TIMEOUT bounds every wait (seconds).
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)

admin="http://127.0.0.1:${OAS_ADMIN_PORT:-8099}/admin/v1"
public="http://127.0.0.1:${OAS_PORT:-8098}"
fake="http://127.0.0.1:${OAS_FAKEOAK_PORT:-10030}"
forge="http://127.0.0.1:${OAS_FAKEFORGE_PORT:-10031}"
# How the server and the runners reach the fake forge inside the compose network.
forge_internal="${SMOKE_FORGE_URL:-http://oas-fakeforge:10040}"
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

acall GET /features
expect 200 "GET /features"
[ "$(jq -c '[.[].id]' <<<"$body")" = '["pr_review","issue_triage","bug_enrichment","fix_issue"]' ] ||
  fail "unexpected feature list: $body"
jq -e 'all(.[]; .modes == ["off","suggest","apply"] and (.default_options | type == "object"))' <<<"$body" >/dev/null ||
  fail "features lack modes or default options: $body"
step "features: pr_review, issue_triage, bug_enrichment, fix_issue with off/suggest/apply"

acall GET /settings
expect 200 "GET /settings"
settings_before=$body
for key in max_concurrent_jobs max_concurrent_jobs_per_repo default_poll_interval runner_image \
  runner_image_overrides job_timeout job_launch_timeout job_token_budget job_max_steps job_memory_mb \
  max_auto_jobs_per_repo max_auto_jobs_per_author_hour; do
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
[ "$(jq -c '[.steps[].id]' <<<"$body")" = '["oakestra","public_url","forge_connection","forge_access","llm_endpoint","decision_model","repository","test_run"]' ] ||
  fail "unexpected setup steps: $body"
[ "$(jq -r '.steps[0].status' <<<"$body")" = "done" ] || fail "oakestra step is not done: $(jq -c '.steps[0]' <<<"$body")"
[ "$(jq -r '.steps[1].status' <<<"$body")" = "done" ] || fail "public_url step is not done: $(jq -c '.steps[1]' <<<"$body")"
step "setup: Oakestra login and workers ok ($(jq -r '.steps[0].message' <<<"$body"))"
step "setup: public URL ok ($(jq -r '.steps[1].message' <<<"$body"))"
acall GET /connections
if [ "$(jq 'length' <<<"$body")" = 0 ]; then
  acall GET /setup
  [ "$(jq -c '[.steps[] | select(.optional | not) | .status]' <<<"$body")" = '["done","done","todo","blocked","blocked","blocked","blocked"]' ] ||
    fail "fresh setup should wait on the GitHub App: $(jq -c '[.steps[] | {id, status}]' <<<"$body")"
  # The optional decision model step is never required and never blocks the steps after it.
  jq -e '.steps[] | select(.id == "decision_model") | .optional and (.status | IN("todo", "blocked"))' <<<"$body" >/dev/null ||
    fail "the decision model step should be optional and open: $(jq -c '.steps[] | select(.id == "decision_model")' <<<"$body")"
  [ "$(jq -r '.complete' <<<"$body")" = false ] || fail "setup claims to be complete: $body"
  step "setup: GitHub App step is todo, later steps are blocked"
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
acall POST /connections "$(jq -nc --rawfile k "$tmp/app.pem" \
  '{kind: "github", name: "smoke-gh", config: {app_id: "12345"}, base_url: "http://oas-fakeoak:10000/api/v3", secret: $k}')"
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
acall POST /llm-endpoints "$(jq -nc --arg k "$llm_key" \
  '{name: "smoke-notopenai", base_url: "http://oas-fakeoak:10000/v1", api_key: $k, default_model: "smoke-model"}')"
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

acall POST /repositories "$(jq -nc --arg c "$connection" '{connection_id: $c, full_name: "smoke-org/app"}')"
expect 201 "POST /repositories"
repo=$(jq -r '.id' <<<"$body")
jq -e '.features | keys == ["bug_enrichment","fix_issue","issue_triage","pr_review"] and all(.[]; .mode == "suggest")' <<<"$body" >/dev/null ||
  fail "a new repository should list every feature in suggest mode: $body"
acall PATCH "/repositories/$repo" '{"features":{"issue_triage":{"mode":"apply","options":{"max_labels":99}}}}'
expect 422 "repository with out-of-range triage options"
jq -e '.error.message | startswith("features.issue_triage.options")' <<<"$body" >/dev/null || fail "422 does not name the options: $body"
acall PATCH "/repositories/$repo" '{"features":{"issue_triage":{"mode":"apply","options":{"max_labels":2}},"pr_review":{"mode":"off"}}}'
expect 200 "PATCH /repositories"
jq -e '.features.issue_triage == {"mode":"apply","options":{"max_labels":2}} and .features.pr_review.mode == "off"' <<<"$body" >/dev/null ||
  fail "feature modes not stored: $body"
step "repository: modes and options stored, bad options refused"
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
acall POST /jobs "$(jq -nc --arg r "$repo" '{repository_id: $r, feature: "no_such_feature", number: 1, dry_run: true}')"
expect 422 "a job for an unknown feature"
acall POST /jobs "$(jq -nc --arg r "$repo" '{repository_id: $r, feature: "issue_triage", number: 1, dry_run: true}')"
[ "${status:0:1}" = 4 ] || [ "${status:0:1}" = 5 ] || fail "a dry run against a forge that is not GitHub was accepted: HTTP $status $body"
[ -n "$(jq -r '.error.message // empty' <<<"$body")" ] || fail "refused dry run has no message: $body"
step "dry run refused while the forge cannot be read: $(jq -r '.error.message' <<<"$body")"

acall DELETE "/connections/$connection"
expect 409 "deleting a connection that still has a repository"
acall DELETE "/repositories/$repo"
expect 204 "DELETE /repositories/$repo"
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
acall PATCH "/repositories/$frepo" '{"features":{"pr_review":{"mode":"suggest","options":{"auto_review":true}},"issue_triage":{"mode":"suggest"},"bug_enrichment":{"mode":"suggest"},"fix_issue":{"mode":"suggest"}}}'
expect 200 "setting every feature to suggest"
jq -e '.features | all(.[]; .mode == "suggest")' <<<"$body" >/dev/null || fail "features are not all in suggest: $body"

for s in forge_connection forge_access llm_endpoint repository; do
  acall POST "/setup/$s/verify"
  expect 200 "verifying setup step $s"
  [ "$(jq -r .status <<<"$body")" = done ] || fail "setup step $s is not done: $(jq -c '{status, message, hint}' <<<"$body")"
  no_secrets "setup step $s"
done
acall POST /setup/test_run/verify
expect 200 "verifying setup step test_run"
[ "$(jq -r .status <<<"$body")" = todo ] || fail "test_run should wait for a test run: $(jq -c '{status, message}' <<<"$body")"
step "setup: every step up to the test run is done"

# wait_job ID: waits until the job is terminal and the last body is its detail.
job_terminal() {
  acall GET "/jobs/$1"
  [ "$status" = 200 ] && jq -e '.state | IN("done", "failed", "cancelled")' <<<"$body" >/dev/null
}
wait_job() { wait_for "job $1 to finish" job_terminal "$1"; }

acall POST /jobs "$(jq -nc --arg r "$frepo" --argjson n "$pr_dry" '{repository_id: $r, feature: "pr_review", number: $n, dry_run: true}')"
expect 201 "starting the dry-run review"
dry_job=$(jq -r .id <<<"$body")
wait_job "$dry_job"
[ "$(jq -r .state <<<"$body")" = done ] || fail "dry run ended $(jq -c '{state, error, events: [.events[].message]}' <<<"$body")"
jq -e '.dry_run and .preview.posted == false and (.preview.body | length > 0) and (.preview.comments | length >= 1)' <<<"$body" >/dev/null ||
  fail "dry-run preview is empty or claims to be posted: $(jq -c .preview <<<"$body")"
dry_comments=$(jq '.preview.comments | length' <<<"$body")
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
# settled: every job of the repository is terminal.
settled() {
  acall GET "/jobs?repository_id=$frepo"
  [ "$status" = 200 ] && jq -e 'all(.[]; .state | IN("done", "failed", "cancelled"))' <<<"$body" >/dev/null
}
two_polls
wait_for "the jobs of $full_name to finish" settled
fcall GET "/pulls/$pr"
jq -e --arg a "$head1" --arg b "$head2" '(.reviews | length) == 2 and ([.reviews[].commit_id] == [$a, $b])
  and all(.reviews[]; (.comments | length) >= 1)' <<<"$body" >/dev/null ||
  fail "pull request #$pr should have one review per head: $(jq -c '[.reviews[] | {commit_id, comments: (.comments | length)}]' <<<"$body")"
acall GET "/jobs?repository_id=$frepo"
[ "$(jq --argjson n "$pr" '[.[] | select(.feature == "pr_review" and .subject.number == $n)] | length' <<<"$body")" = 2 ] ||
  fail "expected two review jobs for #$pr: $body"
step "pull request #$pr: a second review for the new head, none duplicated"

fcall POST /comments "$(jq -nc --argjson n "$pr_dry" '{number: $n, user: "mallory", permission: "read", body: "/oak review"}')"
expect 201 "commenting as a reader"
two_polls
wait_for "the jobs of $full_name to finish" settled
[ "$(jq --argjson n "$pr_dry" '[.[] | select(.subject.number == $n and (.dry_run | not))] | length' <<<"$body")" = 0 ] ||
  fail "a /oak review from a user without write access started a job: $body"
fcall GET "/pulls/$pr_dry"
jq -e '(.reviews | length) == 0 and (.reactions | length) == 0' <<<"$body" >/dev/null ||
  fail "the reader's /oak review got an answer: $body"
step "\"/oak review\" from a user without write access: no job, no reaction"

# marked N MARKER: issue N has a comment carrying the marker.
marked() {
  fcall GET "/issues/$1"
  [ "$status" = 200 ] && jq -e --arg m "<!-- oakassistant:$2" 'any(.comments[]; .body | contains($m))' <<<"$body" >/dev/null
}
fcall POST /issues '{"title":"Add gives wrong results","body":"Add(2, 2) returns 5 on my machine.","user":"erin"}'
expect 201 "opening an issue on the fake"
issue=$(jq -r .number <<<"$body")
wait_for "the triage comment on issue #$issue" marked "$issue" issue_triage
jq -e '.comments[] | select(.body | contains("<!-- oakassistant:issue_triage")) | .body | contains("/oak triage thorough")' <<<"$body" >/dev/null ||
  fail "the triage comment of a Fast triage does not offer a thorough one: $body"
# triage_job N: the last body is the detail of issue N's triage job.
triage_job() {
  acall GET "/jobs?repository_id=$frepo"
  local id
  id=$(jq -r --argjson n "$1" '[.[] | select(.feature == "issue_triage" and .subject.number == $n)][0].id // empty' <<<"$body")
  [ -n "$id" ] || fail "no triage job for issue #$1"
  wait_job "$id"
}
triage_job "$issue"
jq -e --arg m "$judge" '.decision_model == $m and .result.decisions.depth == "fast" and .result.decisions.model == $m
  and any(.events[]; .message | test("Decision model .* answered [0-9]+ questions"))
  and (any(.events[]; .message | startswith("runner: Agent started")) | not)' <<<"$body" >/dev/null ||
  fail "issue #$issue was not triaged Fast by the decision model: $(jq -c '{decision_model, decisions: .result.decisions, events: [.events[].message]}' <<<"$body")"
step "issue #$issue: Fast triage by $judge, comment posted without an agent run"
wait_for "the bug enrichment comment on issue #$issue" marked "$issue" bug_enrichment
jq -e '(.labels | length) == 0 and (.assignees | length) == 0 and .type == null' <<<"$body" >/dev/null ||
  fail "suggest mode changed labels, assignees or the issue type: $body"
step "issue #$issue: bug enrichment follow-up posted, labels and assignees untouched in suggest mode"

acall PATCH "/repositories/$frepo" '{"features":{"issue_triage":{"mode":"apply"}}}'
expect 200 "switching triage to apply"
# labelled N: issue N has a label and its triage comment.
labelled() {
  marked "$1" issue_triage && jq -e '(.labels | length) > 0' <<<"$body" >/dev/null
}
# The decision model stops answering (501, like a vLLM without decision support): the next
# triage falls back to the language model and still finishes.
fcall POST /decisions '{"enabled":false}'
expect 200 "switching the fake decision model off"
fcall POST /issues '{"title":"Sub panics","body":"Calling Sub(1, 2) panics.","user":"erin"}'
expect 201 "opening a second issue on the fake"
issue2=$(jq -r .number <<<"$body")
wait_for "labels on issue #$issue2" labelled "$issue2"
wait_for "the jobs of $full_name to finish" settled
fcall GET "/issues/$issue2"
jq -e '(.labels | index("bug")) != null and (.assignees | length) <= 1 and .type == "Bug"' <<<"$body" >/dev/null ||
  fail "apply mode: unexpected labels, assignees or issue type: $(jq -c '{labels, assignees, type}' <<<"$body")"
step "issue #$issue2 in apply mode: labels $(jq -c .labels <<<"$body"), assignees $(jq -c .assignees <<<"$body"), type $(jq -c .type <<<"$body")"
triage_job "$issue2"
jq -e '(.result.decisions == null) and any(.events[]; .message | contains("The decision model did not answer"))
  and any(.events[]; .message | startswith("runner: Agent started"))' <<<"$body" >/dev/null ||
  fail "issue #$issue2 did not fall back to the language model: $(jq -c '{decisions: .result.decisions, events: [.events[].message]}' <<<"$body")"
fcall POST /decisions '{"enabled":true}'
expect 200 "switching the fake decision model back on"
step "issue #$issue2: the decision model did not answer, the language model triaged instead"

# ---- Fix issue: plan, approval, pull request, review feedback, stop; a merge ends a second run ----

handle=$(jq -r .handle <<<"$app")
acall PATCH "/connections/$fconn" "$(jq -nc --arg h "$handle" '{handle: $h}')"
expect 200 "setting the connection's handle"
[ "$(jq -r .handle <<<"$body")" = "$handle" ] || fail "the handle was not stored: $body"
# Triage and enrichment stay out of the way of the issues below.
acall PATCH "/repositories/$frepo" '{"features":{"fix_issue":{"mode":"apply"},"issue_triage":{"mode":"off"},"bug_enrichment":{"mode":"off"}}}'
expect 200 "switching fix issue to apply"
step "fix issue: apply mode, handle $handle"

# plan_body N: the last body is issue N and plan is its fix issue comment ("" without one).
plan_body() {
  fcall GET "/issues/$1"
  plan=$(jq -r '[.comments[] | select(.body | contains("<!-- oakassistant:fix_issue"))][0] // {} | .body // ""' <<<"$body")
  plan_id=$(jq -r '[.comments[] | select(.body | contains("<!-- oakassistant:fix_issue"))][0] // {} | .id // ""' <<<"$body")
  [ "$status" = 200 ]
}
# plan_says N TEXT: issue N's plan comment contains TEXT.
plan_says() { plan_body "$1" && grep -qF -- "$2" <<<"$plan"; }
# fix_jobs PHASE: the number of fix issue jobs of that phase.
fix_jobs() {
  acall GET "/jobs?repository_id=$frepo"
  jq --arg p "$1" '[.[] | select(.feature == "fix_issue" and .phase == $p)] | length' <<<"$body"
}

fcall POST /issues '{"title":"Add ignores overflow","body":"Add(math.MaxInt, 1) wraps around silently.","user":"erin"}'
expect 201 "opening the issue to fix"
fissue=$(jq -r .number <<<"$body")
fcall POST "/issues/$fissue/assignees" "$(jq -nc --arg h "$handle" '{logins: [$h]}')"
expect 200 "assigning the handle to issue #$fissue"
wait_for "the plan on issue #$fissue" plan_says "$fissue" "OakAssistant plan"
grep -qF '`calc.go`' <<<"$plan" && grep -qF "to start" <<<"$plan" || fail "unexpected plan on #$fissue: $plan"
step "issue #$fissue: assigning $handle got a plan"

fcall POST "/comments/$plan_id/reactions" '{"user":"carol","content":"+1"}'
expect 201 "a thumbs-up by carol (triage)"
two_polls
wait_for "the jobs of $full_name to finish" settled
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
step "issue #$fissue: \"/oak stop\" ended the run, #$fpr stays open, $handle is unassigned"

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
step "issue #$fissue2: \"/oak fix\" and \"/oak approve\" got #$fpr2, and its merge ended the run"
wait_for "the jobs of $full_name to finish" settled
[ "$(fix_jobs plan) $(fix_jobs implement) $(fix_jobs feedback)" = "2 2 1" ] ||
  fail "expected 2 plan, 2 implement and 1 feedback jobs: $(jq -c '[.[] | select(.feature == "fix_issue") | {phase, state, number: .subject.number}]' <<<"$body")"

acall GET "/jobs?repository_id=$frepo"
jq -e 'all(.[]; .state == "done")' <<<"$body" >/dev/null ||
  fail "a job of the full run did not finish well: $(jq -c '[.[] | select(.state != "done") | {feature, number: .subject.number, state, error}]' <<<"$body")"
step "full run: $(jq length <<<"$body") jobs, all done"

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
  for secret in "$model_key" "$key_line"; do
    if grep -qF -- "$secret" "$tmp/$f.log"; then fail "a secret appears in the $f log"; fi
  done
  if grep -qE 'PRIVATE KEY|oasjob_[A-Za-z0-9_-]{20,}|ghs_fake[0-9]+' "$tmp/$f.log"; then
    fail "a key or token appears in the $f log (kinds: $(grep -oE 'PRIVATE KEY|oasjob_|ghs_fake' "$tmp/$f.log" | sort -u | tr '\n' ' '))"
  fi
done
step "no App key, model key, job token or installation token in the server log or the job output"

acall DELETE "/repositories/$frepo"
expect 204 "DELETE /repositories/$frepo"
acall DELETE "/connections/$fconn"
expect 204 "DELETE /connections/$fconn"
acall DELETE "/llm-endpoints/$fendpoint"
expect 204 "DELETE /llm-endpoints/$fendpoint"
step "full run: repository, connection and endpoint removed"

echo "smoke: ok"
