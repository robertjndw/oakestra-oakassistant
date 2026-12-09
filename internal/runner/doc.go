// Package runner is the job container's logic: fetch the spec with the
// per-job start token (which the server swaps for a session token that
// only the job API client holds), check the repository out at the pinned commit, run the
// feature's agent loop against the server's LLM proxy and deliver the
// result. It imports jobapi, featurekit, agent and llm only, never the
// store, the forge clients or the Oakestra client.
//
// # Checkout
//
// Checkout runs git init, adds the credential-free clone URL and fetches
// the head SHA, the base branch and base SHA shallowly (depth 100),
// deepening by 500 and finally unshallowing until the merge base of head
// and base is present, so a merge-base diff always works; blame and log
// see the fetched history only. The read-only clone token is passed to
// the fetch processes as an Authorization header through git's
// GIT_CONFIG_COUNT environment, never in the URL or .git/config (Checkout
// verifies the latter), and Run drops it right after the checkout. User
// and system git configuration and hooks are disabled for every git call.
//
// # Privilege separation
//
// Harden (Linux) runs first in a container started as root: it creates
// the work directory for the runner user (RunnerUID) and the sandbox
// directory for the sandbox user (SandboxUID, mode 0700), shrinks the
// capability bounding set, switches every thread to RunnerUID keeping only
// CAP_SETUID, CAP_SETGID and CAP_KILL (needed to start run commands as
// SandboxUID and to kill their process group), and sets no_new_privs and
// PR_SET_DUMPABLE 0. Run commands get no capabilities at exec, run as
// another uid, and therefore can neither read /proc/<runner>/environ or
// /mem nor ptrace or signal the runner. Neither job token is ever put in a
// child's environment, and the agent's run tool scrubs the environment it
// passes on. The run tool works in a copy of the checkout owned by the
// sandbox user, with HOME in the sandbox directory.
//
// Started as non-root, or on another OS (macOS during development),
// Harden only sets what it can and reports that separation is off; the
// run tool is then not offered and a run-tool spec continues read-only.
// SelfCheck probes the separation from the sandbox user's side (oas-runner
// -selfcheck in the image), then drives the agent's real run tool the way
// a job does (a checkout copied by prepareSandbox, limits from RunLimits):
// it must run as SandboxUID in the copy, fail to read /proc/1/environ, to
// write the work dir or the checkout, and a timeout must kill the command's
// process group and children that left it with setsid. It then proves the
// hard limits are the configured ones and that neither the shell nor a
// python3 child can raise them, that a fork bomb fails at the process limit
// and leaves no process of the sandbox user, and that a disk filler is
// killed by the disk guard while a cleanup command may still run (the last
// two with small caps so the check stays cheap). The run tool reaps the
// orphans the runner inherits as PID 1; the check still counts a zombie as
// dead.
//
// The disk guard measures the sandbox with du as the sandbox user every
// second (SandboxMaxDiskBytes); a size-capped tmpfs would need
// CAP_SYS_ADMIN, which job containers do not have.
//
// The transcript records whether the run tool was offered (RunTool); the
// server trusts that and the count of run calls, not the model's claims.
//
// # Result
//
// Run returns nil once a result was delivered, also an "incomplete" one
// (checkout failed, the model gave up, the endpoint refused), with an
// error kind that tells the server whether a retry can help. It returns an
// error only when nothing could be delivered.
package runner
