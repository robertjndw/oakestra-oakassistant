# Reproduction mode

Reproduction is off by default and switched on per repository (`reproduction_enabled`, plus a
`setup_command` and a `test_command`). It affects the `enrich.run` step, the fix steps (whose
implementing jobs use the same setting to test the change they wrote) and `agent.run` steps with
`tools: run` or `edit_run`. With it on, the runner first runs the `setup_command` once, with the
container's network, to install what the tests need. Then the model gets a `run` tool for the test
command and other shell commands, without network access, to try to reproduce the bug. The setup's
exit status and the end of its output are part of the prompt, and the comment carries a verdict and
a trimmed log.

How it is contained:

- The checkout is the default branch head, never pull request or fork code. Pull request jobs never
  get the run tool, except the fix workflows' feedback jobs, which run on the bot's own branch of
  the repository (never a fork).
- The runner image starts as root only to drop privileges. The runner continues as uid 10001;
  commands run as a uid of their own per job (20000 to 59999) in their own copy of the checkout,
  with a scrubbed environment (no job token, no `OAS_*`, nothing that looks like a credential), a
  private home directory and hard limits the command cannot raise (no core files, 2 GiB per file,
  4096 open files, CPU time of the command's timeout, 4096 processes and threads of the sandbox
  user). A disk guard kills a command once its working copy and home directory exceed 4 GiB or
  500,000 files and directories, or once the disk they are on falls below 1 GiB or 50,000 inodes
  free (which also catches files deleted while still open); it measures before, during and right
  after every command, and a command that starts over a limit can only delete files. A memory
  watchdog kills a command once the sandbox user's processes hold more resident memory than
  `job_memory_mb` minus 256 MiB (at least half of it), polled four times a second. After every
  command and at its timeout the whole process tree is killed. The runner measures and kills from
  its own process, so nothing of the sandbox user runs outside the confinement while a command does.
- Every command, the setup command included, starts through a launcher (`oas-runner sandbox-exec`)
  that confines it before the shell runs: a seccomp filter (no ptrace, bpf, io_uring, perf,
  keyrings, mounts or new namespaces; sockets only of the Unix, netlink and, where allowed, Internet
  families) and, where the kernel has Landlock, writes only beneath the sandbox directory and a few
  devices such as `/dev/shm` (from Landlock ABI 6, Linux 6.12, also no signals to processes outside
  the command). The model's commands have no network: a user and network namespace of their own with
  only loopback, or, where the host blocks unprivileged user namespaces (Docker's default seccomp
  profile, Ubuntu 24.04's AppArmor), Internet sockets denied altogether, so localhost tests fail
  there. The job's event log says which.
- All commands of a job, setup included, share half the job timeout, and one command runs at most 10
  minutes.
- If the runner cannot separate the users (not Linux, or not started as root) or cannot confine
  commands without network (neither implementation works), the run tool is not offered and the
  comment says the analysis was static. The server trusts the runner's report of whether the tool
  was offered and used, not the model's claim.
- `docker run --rm -e OAS_JOB_TOKEN=selfcheck-secret ghcr.io/robertjndw/oakestra-oakassistant-runner
  oas-runner -selfcheck` verifies the separation on a host, including real `run` calls that try to
  raise the limits, start a fork bomb, fill the disk, reach the internet, ptrace, create namespaces
  and write outside the sandbox.

Risks you accept when you switch it on:

- It runs your repository's code and shell commands chosen by a model on a worker node. Text in
  an issue is untrusted input to that model, so a crafted issue can try to make it run commands.
- The setup command has the job container's network: your internal network, the internet, and
  the server's public listener (without a job token). It is your command, but it runs your
  repository's code (install scripts, for example).
- Memory is bounded only by a polling watchdog in the runner (best effort: a burst between two
  polls is not stopped; Oakestra gives job containers no cgroup limit). CPU is not limited.
  `job_memory_mb` steers scheduling and sets the watchdog's cap.

Switch it on only for repositories whose default branch you trust, and consider pinning those
jobs to a dedicated node (the repository's cluster and node fields). Repositories that need other
toolchains than the runner image's (C/C++, Go, Python, Node) get their own image built `FROM` the
runner image through the `runner_image_overrides` setting; it must keep `oas-runner`, git and the
two users.
