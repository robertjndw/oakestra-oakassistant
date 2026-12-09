package runner

import (
	"hash/fnv"
	"syscall"
)

// Fixed ids of the runner image's two users (see the Dockerfile's runner
// target). The runner runs as RunnerUID; commands of the run tool run as
// SandboxUID, which owns only the sandbox working copy.
const (
	RunnerUID  = 10001
	SandboxUID = 10002
)

// SelfCheckJobID stands in for the job id when oas-runner -selfcheck runs
// without OAS_JOB_ID, so the self-check gets a per-job sandbox uid and the
// passwd rewrite that goes with it, as a job does.
const SelfCheckJobID = "oas-selfcheck"

// Range of per-job sandbox uids. RLIMIT_NPROC is counted per uid across
// every container of a node (there are no user namespaces), so jobs that
// shared one sandbox uid would share one process budget and a fork bomb
// in one would starve the others. The range stays clear of the image's
// users and of typical host users.
const (
	sandboxUIDMin  = 20000
	sandboxUIDSpan = 40000
)

// SandboxUIDFor derives a stable sandbox uid in [20000, 60000) from the
// job id. A hash collision only makes two jobs share a process budget, so
// uniqueness is not needed. The empty id keeps
// the fixed SandboxUID; the self-check passes SelfCheckJobID instead, so
// it exercises a per-job uid like a real job.
func SandboxUIDFor(jobID string) int {
	if jobID == "" {
		return SandboxUID
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(jobID))
	return sandboxUIDMin + int(h.Sum32()%sandboxUIDSpan)
}

// keptCapsMask are the capabilities the runner keeps effective after
// dropping root: CAP_KILL (5), CAP_SETGID (6) and CAP_SETUID (7). They let
// it start run commands as the sandbox user and kill that user's processes
// from its own process. Next to them it keeps one capability to read the
// sandbox, which is closed to everyone else, for the disk guard's walk
// (readCapNames, Linux only): permitted only, made effective on one locked
// thread for the length of a walk (withSandboxRead). Doing both in the
// runner matters because a helper running as the sandbox uid would be
// exposed to the commands it measures or kills. None of them reaches a
// child the runner execs (git, rg): the inheritable and ambient sets are
// empty, so a non-root exec drops them all.
const keptCapsMask = 1<<5 | 1<<6 | 1<<7

// sandboxReadCap is the capability Harden kept for the walk, -1 before
// Harden or without one (tests run the walk on directories they own).
var sandboxReadCap = -1

// HardenConfig says where the runner and its sandbox work.
type HardenConfig struct {
	// WorkDir holds the runner's checkout; owned by the runner user.
	WorkDir string
	// SandboxDir holds the run tool's working copy and HOME; owned by the
	// sandbox user and closed to everyone else.
	SandboxDir string
	RunnerUID  int
	SandboxUID int
}

// Sandbox is how run commands are started as the sandbox user.
type Sandbox struct {
	Credential *syscall.Credential
	// Dir is the sandbox root; the working copy goes to Dir/repo and HOME
	// is Dir/home.
	Dir string
}

// Hardening reports what Harden achieved, for the log and the self-check.
type Hardening struct {
	// Separated is true when run commands execute as the sandbox user.
	Separated bool
	// NotDumpable is true when PR_SET_DUMPABLE 0 is in effect.
	NotDumpable bool
	// Reason explains why separation is off.
	Reason string
	// ReadCap names the capability kept for the disk guard's walk.
	ReadCap string
}
