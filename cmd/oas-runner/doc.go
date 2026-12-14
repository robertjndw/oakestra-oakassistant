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
// oas-runner sandbox-exec [flags] -- PROGRAM ARGS... is the launcher the
// run tool puts in front of every command (runner.SandboxExec): started as
// the sandbox user, it applies Landlock, a seccomp filter and the network
// mode to itself and then execs PROGRAM. It is dispatched before anything
// else, so it neither reads the job environment nor drops privileges.
//
// oas-runner sandbox-tool TOOL is the helper behind the file tools of a
// job that edits and runs commands on one working tree
// (runner.SandboxTool): started through that launcher, in the sandbox
// copy, it serves one tool call from stdin to stdout. It is dispatched
// the same way and holds no privilege and no secret.
//
// The sandbox uid is per job (runner.SandboxUIDFor of OAS_JOB_ID); the
// self-check without OAS_JOB_ID uses runner.SelfCheckJobID, so it runs
// with a per-job uid too.
//
// oas-runner -selfcheck verifies the privilege separation and the
// confinement from the sandbox user's side, then the edit tools and the
// collection of changes, and prints one line per check
// ("skip" for a property the kernel lacks), for example
//
//	docker run --rm -e OAS_JOB_TOKEN=probe-secret oas-runner -selfcheck
package main
