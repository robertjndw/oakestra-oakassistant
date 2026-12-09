// Command oas-runner is the job container: one process per job, started by
// Oakestra as a one_shot service. It reads OAS_PUBLIC_URL, OAS_JOB_ID and
// OAS_JOB_TOKEN (and the optional OAS_RUNNER_WORKDIR, default /work,
// OAS_RUNNER_SANDBOX_DIR, default /sandbox, and OAS_RUNNER_LOG_LEVEL),
// removes them from its environment, drops privileges (internal/runner
// Harden) and runs the job (runner.Run).
//
// Exit code 0 means a result was delivered, also a "could not complete"
// one, so Oakestra reports the one_shot service COMPLETED; 1 means nothing
// could be delivered (the server was unreachable), 2 that privileges could
// not be dropped.
//
// oas-runner -selfcheck verifies the privilege separation from the
// sandbox user's side and prints one line per check, for example
//
//	docker run --rm -e OAS_JOB_TOKEN=probe-secret oas-runner -selfcheck
package main
