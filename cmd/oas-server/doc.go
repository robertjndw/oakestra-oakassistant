// Command oas-server is the OakAssistant backend: the job API for runner
// containers on the public listener, the admin API for the addon UI on a
// second listener, the forge poller and the job loop that launches one
// Oakestra one_shot service per job.
//
// It only wires the pieces: configuration, the database with its
// migrations, the secret box, the Oakestra client, the forge factory with
// the GitHub driver, the LLM endpoint store, the feature registry
// (features.Builtin with prreview, triage, enrich and fixissue, which is
// given the database for its own run table), the job manager (whose Sink receives
// the poller's events and whose Handler serves /internal/v1/jobs/ on the
// public listener) and the two listeners. The admin API under /admin/v1
// is mounted on the admin listener only. Whichever of the listeners, the
// poller and the job loop stops first stops the others.
package main
