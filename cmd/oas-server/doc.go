// Command oas-server is the OakAssistant backend: the job API for runner
// containers and the workflows' webhook route on the public listener, the
// admin API for the addon UI on a second listener, the poller that reads
// the code hosts, the workflow engine, the schedule runner and the job loop
// that launches one Oakestra one_shot service per job.
//
// It only wires the pieces: configuration, the database with its
// migrations, the secret box, the Oakestra client, the forge factory with
// the GitHub driver, the model server store, the job manager (whose
// Handler serves /internal/v1/jobs/ on the public listener), the step
// registry with every step type, the trigger registry, the decider and the
// workflow engine (whose Sink receives the poller's events and whose
// TriggerHost starts runs from webhooks and schedules), the webhook handler
// (POST /hooks/{id} on the public listener) and the schedule runner, and
// the two listeners. The admin API under /admin/v1 is mounted on the admin
// listener only.
//
// The listeners, the poller, the job loop, the engine and the schedule
// runner run on one context: whichever stops first stops the others, and
// each finishes its bounded shutdown before the database closes.
package main
