package runner

import "syscall"

// Fixed ids of the runner image's two users (see the Dockerfile's runner
// target). The runner runs as RunnerUID; commands of the run tool run as
// SandboxUID, which owns only the sandbox working copy.
const (
	RunnerUID  = 10001
	SandboxUID = 10002
)

// keptCapsMask are the capabilities the runner keeps after dropping root:
// CAP_KILL (5), CAP_SETGID (6) and CAP_SETUID (7). They let it start run
// commands as the sandbox user and kill their process group at a timeout.
const keptCapsMask = 1<<5 | 1<<6 | 1<<7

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
}
