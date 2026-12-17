// Command oas-server is the OakAssistant backend: the job API for runner
// containers on the public listener, the admin API for the addon UI on a
// second listener, the forge poller and the job loop that launches one
// Oakestra one_shot service per job.
//
// It only wires the pieces: configuration, the database with its
// migrations, the secret box, the Oakestra client, the forge factory with
// the GitHub driver, the LLM endpoint store, the job manager (whose
// Handler serves /internal/v1/jobs/ on the public listener), the step
// registry with every step type, the decider and the workflow engine
// (whose Sink receives the poller's events), and the two listeners. The
// admin API under /admin/v1 is mounted on the admin listener only.
//
// Before anything that acts on a repository starts, legacyimport.Run
// carries the fixed features of an older installation over to workflows
// (once; later starts find it done). Then the listeners, the poller, the
// job loop and the engine run on one context: whichever stops first stops
// the others, and each finishes its bounded shutdown before the database
// closes.
package main
