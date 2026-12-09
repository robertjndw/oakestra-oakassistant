package runner

import (
	"context"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
)

// Limits of the run tool's sandbox. Processes count threads too, and a Go
// or C build runs a compiler per core with dozens of threads each, so the
// cap leaves room for that while still stopping a fork bomb. The disk caps
// cover the working copy, HOME and /tmp, which hold the module and build
// caches of a typical test run.
const (
	SandboxMaxProcesses = 4096
	SandboxMaxDiskBytes = 4 << 30
	// SandboxMaxDiskFiles counts files and directories. A large
	// node_modules holds 100k to 300k entries, a Go module cache plus
	// build cache for a big project another 100k; 500k leaves room for
	// both while bounding the inodes a job can take: at ext4's default of
	// one inode per 16 KiB, 500k inodes stand for about 8 GiB of disk,
	// the same order as the byte cap.
	SandboxMaxDiskFiles = 500_000
	// SandboxMinFreeBytes and SandboxMinFreeFiles are the low-water mark
	// of the filesystem the sandbox is on, absolute because that disk is
	// the node's and shared with other containers: below 1 GiB or 50k
	// free inodes the container runtime, logs and other jobs start to
	// fail, while an edge node with a small disk still leaves a job room
	// to work. A percentage would be too strict on large disks and
	// meaningless on small ones.
	SandboxMinFreeBytes = 1 << 30
	SandboxMinFreeFiles = 50_000
	// SandboxDefaultMemoryMB applies when the server sent no memory limit.
	// It is the server's rule (job memory minus 256 MiB) for the default
	// job_memory_mb of 2048.
	SandboxDefaultMemoryMB = 1792
)

// sandboxMemory is the resident memory of everything the sandbox user
// runs. /proc/<pid>/status is world readable, so the runner user can read
// it for the sandbox uid without any capability.
func sandboxMemory(sb *Sandbox) func(context.Context) (int64, error) {
	uid := int(sb.Credential.Uid)
	return func(context.Context) (int64, error) { return agent.UserMemory(uid) }
}
