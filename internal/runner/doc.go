// Package runner is the job container's logic: fetch the spec with the
// per-job start token (which the server swaps for a session token that only
// the job API client holds), ask the decision model when the job has one,
// check the repository out at the pinned commit, run the feature's agent
// loop against the server's LLM proxy and deliver the result, for a job
// that edits preceded by the files it changed. It imports
// jobapi, featurekit, agent and llm only, never the store, the forge
// clients or the Oakestra client.
//
// # Decision model
//
// When the spec carries Decisions and the kit is a featurekit.Decider, the
// runner asks the kit's questions through the job's decide route before
// the checkout, once, with DecideTimeout (30 s) and no retry. Decision
// calls happen only here, only through the server's proxy, which holds the
// key. When the answers make the whole result (a Fast triage), the result
// is checked against the full schema and delivered without a checkout or
// an agent run. Otherwise (Thorough, enrichment, or answers that leave the
// type open) the decided fields go into the prompt as already decided and
// are written over the agent's result afterwards, so the decision model
// wins deterministically. The agent's finish tool never offers the
// decisions property (featurekit.AgentSchema) and any decisions block in
// its result is stripped; only the runner writes one. Any failure (an
// error, 501, the budget, the timeout, a result that does not validate)
// is an event, "The decision model did not answer (...); the language
// model decides instead.", and the job runs as without a decision model:
// a Fast triage becomes Thorough. A spec whose inputs carry the author's
// own task asks nothing (the kit's plan is only a note): the decision model
// would answer without the author's words, so the agent decides
// everything.
//
// # Checkout
//
// A spec with Workspace none (jobapi.WorkspaceNone) checks nothing out: no
// clone, no git, no tools but the agent's finish, no change collection;
// the kit's prompt says there is no repository. The runner announces that
// it can do this on every job API call (jobapi.HeaderCapabilities), so the
// server can refuse such a job to an older image.
//
// Checkout runs git init, adds the credential-free clone URL and fetches
// the head SHA, the base branch and base SHA, and the default branch's
// head SHA (Repo.DefaultSHA, the one commit prompts read the repository's
// instruction files from) shallowly (depth 100),
// deepening by 500 and finally unshallowing until the merge base of head
// and base is present, so a merge-base diff always works; blame and log
// see the fetched history only. The read-only clone token is passed to
// the fetch processes as a Basic Authorization header (the spec's clone
// user name, which the forge's adapter chose, and the token) through git's
// GIT_CONFIG_COUNT environment, never in the URL or .git/config (Checkout
// verifies the latter), and Run drops it right after the checkout. User
// and system git configuration and hooks are disabled for every git call.
//
// # Privilege separation
//
// Harden (Linux) runs first in a container started as root: it creates the
// work directory for the runner user (RunnerUID) and the sandbox directory
// for the sandbox user (mode 0700), shrinks the capability bounding set,
// switches every thread to RunnerUID keeping CAP_SETUID, CAP_SETGID and
// CAP_KILL effective (to start run commands as the sandbox user and to kill
// that user's processes) plus one capability to read the sandbox,
// CAP_DAC_READ_SEARCH or, where the container lacks it as Docker and
// containerd do by default, CAP_DAC_OVERRIDE, kept permitted only and made
// effective on one locked thread for each walk of the disk guard
// (withSandboxRead); a container with neither gets no Sandbox. It sets
// no_new_privs and PR_SET_DUMPABLE 0. SandboxUIDFor gives each job its own
// sandbox uid, because RLIMIT_NPROC is counted per uid across all
// containers of a node; Harden rewrites the image's sandbox user to it, and
// everything that needs the uid takes it from Sandbox.Credential. Harden
// also closes the world-writable directories: /tmp and /var/tmp become
// symlinks to <sandbox>/tmp, so whatever the sandbox user writes there
// counts against the disk guard, and /run/lock is made non-writable. A
// directory that cannot be replaced (a mount point) is made non-writable
// instead; if that fails too, Harden drops privileges but returns no
// Sandbox and a Reason, like the non-root path. The runner's own TMPDIR is
// <work>/tmp.
//
// Run commands get no capabilities at exec, run as another uid, and
// therefore can neither read /proc/<runner>/environ or /mem nor ptrace or
// signal the runner, and none of the runner's capabilities reaches a child
// it execs (git, rg). Neither job token is ever put in a child's
// environment, and the agent's run tool scrubs the environment it passes
// on. The run tool works in a copy of the checkout owned by the sandbox
// user, with HOME in the sandbox directory.
//
// Started as non-root, or on another OS (macOS during development),
// Harden only sets what it can and reports that separation is off; the
// run tool is then not offered and a run-tool spec continues read-only.
//
// # Confinement
//
// Every run command starts through the launcher, a re-exec of this binary
// (SandboxExec, "oas-runner sandbox-exec -net host|none -isolation
// namespace|seccomp -write DIR -- bash -c ..."), already as the sandbox
// user, which confines itself and then execs the shell. Nothing in it is
// privileged. It sets no_new_privs, applies Landlock (best effort by ABI
// version: the write rights are handled and granted only beneath the
// sandbox directory and on /dev/null, /dev/zero, /dev/full, /dev/tty,
// /dev/ptmx, /dev/pts, the random devices and /dev/shm, with -cleanup only
// the right to delete beneath the sandbox; from ABI 6 signals and abstract
// Unix sockets are scoped to the command's domain, so it cannot signal the
// first stage or any other process of its uid outside it, while its own
// children and the runner's kills are unaffected; reads stay open; a
// kernel without Landlock is reported, not fatal, and -report prints the
// ABI and the scopes or the ABI they need) and installs a seccomp
// filter for all threads (deny list with EPERM: ptrace and its relatives,
// bpf, perf_event_open, userfaultfd, io_uring, keyrings, the mount family,
// unshare, setns, clone with any CLONE_NEW* flag, kexec, modules, reboot,
// swap, acct, clock and host name setting, file handles, quotactl, syslog,
// ioctl TIOCSTI and TIOCLINUX, prlimit64 on another pid, iopl and ioperm
// on amd64; clone3 answers
// ENOSYS so libc falls back to clone; socket allows only AF_UNIX,
// AF_NETLINK and, unless denied, AF_INET and AF_INET6; another
// architecture's calling convention kills the process). Anything else that
// fails stops the command with exit code 126. The launcher makes no
// session or process group, so the run tool's group kill and reaping reach
// everything, and exit codes and death by signal pass through.
//
// While a command can be alive, no process of the sandbox uid runs
// outside the launcher: a helper of that uid would be exposed to the
// commands (stopped, prlimited, or, without Landlock and with Yama's
// ptrace_scope 0, written through /proc/<pid>/mem). The disk guard's walk
// and the reaping run in the runner itself. prepareSandbox's cp and
// ProbeConfinement run as the sandbox uid unconfined, but before any
// command exists.
//
// The repository's setup command runs once before the agent starts, with
// -net host, through the same run tool (limits, guard, reaping, run
// budget); its result goes into the prompt (featurekit.Workspace.Setup).
// The model's commands always get -net none. ProbeConfinement picks how
// once per job and the event log says which: IsolationNamespace starts a
// second stage in a new user namespace (mapping only the sandbox uid and
// gid, setgroups denied) and network namespace, with an ambient
// CAP_NET_ADMIN to bring loopback up that it drops before Landlock and
// seccomp, so localhost works and nothing else is reachable; the first
// stage, made non-dumpable, waits and passes the status on.
// IsolationSeccomp, for hosts that block unprivileged user namespaces,
// denies AF_INET and AF_INET6 instead, which takes loopback away too. If
// neither works the run tool is not offered; commands never fall back to
// an open network.
//
// # Self-check
//
// SelfCheck probes the separation from the sandbox user's side (oas-runner
// -selfcheck in the image; without OAS_JOB_ID it takes the uid of
// SelfCheckJobID, so the per-job uid and the passwd rewrite are exercised),
// checks that the bounding set holds only the kept capabilities and that
// the runner's children get none, then drives the agent's real run tool
// the way a job does (a checkout copied by prepareSandbox, limits from
// RunLimits, the launcher with -net none): it must run as the sandbox uid
// in the copy, fail to read /proc/1/environ, to write the work dir or the
// checkout, and a timeout must kill the command's process group and
// children that left it with setsid. It then proves the hard limits are
// the configured ones and that neither the shell nor a python3 child can
// raise them, that a fork bomb fails at the process limit and leaves no
// process of the sandbox user, that a disk filler is killed by the disk
// guard while a cleanup command may still run, and that a bounded memory
// hog is killed by the memory watchdog. The disk checks prove that no
// process of the sandbox uid runs outside the command's launcher while a
// command does, that a fast overshoot is caught when the command exits and
// the next command can delete but not write (with Landlock not even a
// directory), that empty files count against the file cap, and that a
// writer to a deleted file is killed by the free-space floor (all with
// small caps so the check stays cheap). Finally it proves the
// confinement: the chosen network mode, no TCP connection to a public
// address, loopback (or its absence in the seccomp fallback), refused
// AF_ALG, AF_PACKET and AF_VSOCK sockets, denied ptrace, no new user
// namespace by unshare or clone, a writable /dev/shm, /tmp writes landing
// in the sandbox directory, (with Landlock) a refused write to a directory
// outside the sandbox that the sandbox user could otherwise write, no
// prlimit of a same-uid process outside the command, (with Landlock ABI 6)
// no signal to it or to the launcher's first stage while the command can
// still signal its own children. For editing jobs it builds the tool set
// they get and proves that a command sees what the edit tools wrote and
// the other way round while the runner's checkout stays untouched, that
// no edit tool writes outside the tree or into .git, that neither reads
// nor writes follow a link a command planted, and that the collection
// refuses such a link, reports the real changes although the tree's git
// was told everything is committed, leaves ignored files out and enforces
// its size and count caps. Last, that no runner thread holds the read
// capability once the walks are done. A property the kernel lacks is
// printed as "skip", not failed. The run tool reaps the orphans the runner
// inherits as PID 1; the check still counts a zombie as dead.
//
// # Disk guard
//
// The disk guard walks the sandbox directory in the runner (sandboxUsage):
// allocated blocks, not apparent sizes, and files plus directories, hard
// links once, never following a symlink or leaving the filesystem, opening
// each directory relative to its parent, and stopping as soon as the file
// cap is passed, so a hostile tree costs little. The caps are
// SandboxMaxDiskBytes and SandboxMaxDiskFiles. sandboxFree (statfs) gives
// the low-water mark SandboxMinFreeBytes and SandboxMinFreeFiles of the
// filesystem the sandbox is on, which catches files deleted while still
// open. On filesystems that update their free count per commit (btrfs)
// that mark reacts up to a commit interval late. A size-capped tmpfs would
// need CAP_SYS_ADMIN, which job containers do not have.
//
// The memory watchdog sums RssAnon plus RssShmem (VmRSS where absent) of
// every process whose real uid is the sandbox uid, from the world readable
// /proc/<pid>/status, four times a second, and kills the command's tree
// over Limits.RunMemoryMB (SandboxDefaultMemoryMB when an older server sent
// none). It is a best-effort bound, because Oakestra gives job
// containers no memory limit: an allocation burst between two polls is
// not stopped, shared file pages are not counted, and a cgroup limit in the
// node engine is the real fix.
//
// The transcript records whether the run tool was offered (RunTool); the
// server trusts that and the count of run calls, not the model's claims.
//
// # Editing jobs
//
// The runner never holds a forge write token. A job with
// jobapi.ToolSetEdit or ToolSetEditRun gets the agent's edit tools, and
// what it changed leaves the container as a jobapi.ChangeSet the server
// commits.
//
// Where the edits happen depends on the run tool. Without it (ToolSetEdit,
// or no Sandbox, or no confinement: the run tool is then not offered, as
// for reproduction) the edit tools work in the runner's process on its
// checkout; they cannot reach .git, leave the tree or pass a link. With it
// there has to be one tree that the edits and the commands share, and it
// is the sandbox copy, which the sandbox user owns and repository code
// can rewrite at will. The runner therefore never touches it for a tool:
// every file tool call, reads included, is a process started through the
// launcher as the sandbox user, like a command (agent.WithEditRun with
// "oas-runner sandbox-tool" as helper), under the same limits, guards and
// reaping and without a network. That helper can do what a command can
// and nothing else, so a planted link or a git setting in that tree leads
// it nowhere a command could not go, and its answer is text for the
// model. The alternative, file tools in the runner using its read
// capability, would have had the runner write files the sandbox user does
// not own and run git and ripgrep, which cannot hold a thread's
// capability, against content that user controls.
//
// After a completed finish the runner collects the changes itself
// (collectChanges), once, and here it does read the tree, as data:
//   - What the commit holds comes from the runner's own clone (git
//     ls-tree of HEAD, which must be the spec's HeadSHA), never from the
//     tree's .git, which the commands may have rewritten. The change list
//     is every path where the tree differs from that, so it cannot leave
//     out a file by lying to git, and the ChangeSet's BaseSHA is the
//     clone's.
//   - The tree is walked like the disk guard walks it: in this process,
//     under withSandboxRead for the sandbox copy, each directory and file
//     opened relative to its parent with O_NOFOLLOW, never leaving the
//     filesystem, after every process of the sandbox uid was killed. No
//     program runs against it, git included.
//   - Only regular files are read, each through a size cap, and in the
//     sandbox only files that user owns, so a hard link to someone else's
//     file is not read with the capability. A symbolic link, a device, a
//     pipe or a nested repository that is new or changed ends the job
//     with a sentence naming it. Submodules are left alone.
//   - Ignored files are left out by the tree's .gitignore files, which
//     the runner parses itself (parseIgnore, compared with git in the
//     tests); committed files are never ignored. Files a build left
//     behind that nothing ignores count, as they do for git status.
//   - Paths must pass jobapi.CheckChangePath. The mode is 100755 with any
//     execute bit, else 100644. A file whose line endings the checkout
//     converted is not a change, and an edited one goes back with the
//     commit's line endings.
//   - The caps: MaxChangeFileBytes per file, MaxChangeTotalBytes together,
//     Limits.MaxChangedFiles files (jobapi.DefaultMaxChangedFiles when
//     zero), and a bound on the entries walked. Over any of them nothing
//     is uploaded and the job ends as incomplete with jobapi.ErrorChanges
//     and a plain sentence.
//
// The change set is posted before the result (also an empty one; the
// server decides what a job that changed nothing means), and the result's
// transcript carries the count (ChangedFiles). A change set the server
// refuses makes the result incomplete too. Jobs without edit tools and
// agents that did not finish post none. The model's commands keep the
// confinement described above; the helper adds no path around it.
//
// # Result
//
// Run returns nil once a result was delivered (by the agent or, for a Fast
// triage, by the decision model alone), also an "incomplete" one
// (checkout failed, the model gave up, the endpoint refused), with an
// error kind that tells the server whether a retry can help and which
// limit, if any, ended the run: running out of steps is ErrorSteps, the
// job's token or request ceiling (the agent's own count, or the proxy's
// llm.CodeJobLimit) is ErrorBudget, the endpoint's quota is ErrorQuota and
// a request the endpoint refused as invalid is ErrorRequest, which is not
// retried. The agent's limits (steps, context size, output cap per
// request, tokens left) come from the spec as the server fixed them at
// launch. It returns an error only when nothing could be delivered.
package runner
