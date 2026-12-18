// Command oas-fakeforge serves internal/fakeforge on one listener: a fake
// GitHub REST API under /api/v3, git smart HTTP for its seeded repository
// at /<owner>/<repo>.git, a scripted OpenAI-compatible model server under
// /v1 and an unauthenticated control API under /__fake. Together with
// oas-fakeoak in exec mode it lets the server run the review, triage, enrichment,
// plan-fix, fix-with-approval and fix-now templates end to end through real runner
// processes, without GitHub or a model; deploy/smoke.sh does exactly that. The assistant's commits through the Git Data API become real
// commits and branches of the served repository, so a feedback step's
// runner fetches the assistant's own pull request.
//
// Wiring the server to it (service name oas-fakeforge, port 10040):
//
//	account      kind github, base_url http://oas-fakeforge:10040/api/v3,
//	             config {"app_id": app_id} and secret private_key from
//	             GET /__fake/app
//	model server base_url http://oas-fakeforge:10040/v1, api_key
//	             model_api_key and default_model model from GET /__fake/app;
//	             decision_model from there as its decision model
//	repository   <owner>/<repo>, demo-org/app by default
//	handle       optional: PATCH the account with {"handle": handle}
//	             from GET /__fake/app (oakhelper, a seeded collaborator);
//	             assigning it to an issue (POST /__fake/issues/{n}/assignees)
//	             starts a workflow that listens to issue.assigned_to_assistant, such as fix-issue
//
// The App key and the model key are generated at every start and are only
// handed out by GET /__fake/app, so publish the port on loopback only.
//
// Flags, each also settable as OAS_FAKEFORGE_<FLAG> with dashes turned into
// underscores (flags win): -listen (":10040"), -owner ("demo-org"), -repo
// ("app"), -model ("fake-model"), -decision-model ("fake-judge", answered
// on /v1/systemone and /v1/decisions; empty serves none, and POST
// /__fake/decisions {"enabled": false} makes both answer 501) and -data-dir (where a fresh scratch directory
// for the git repositories is made and removed at exit; the system's
// temporary directory when empty). All state is in memory or in that
// scratch directory, so a restart starts over with new keys. It needs git
// with http-backend on PATH.
package main
