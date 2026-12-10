package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
)

// RunLimits bounds the run tool.
type RunLimits struct {
	// Timeout is the default and the maximum wall-clock time of one command.
	// Zero means five minutes.
	Timeout time.Duration
	// MaxOutputBytes caps the output returned to the model; the beginning
	// and end are kept. Zero means 16 KiB.
	MaxOutputBytes int
	// Secrets are values that must never reach a command's environment or
	// come back in its output (the LLM key, the job token).
	Secrets []string
	// Dir runs commands in this directory instead of the checkout the
	// read-only tools see: with Credential it is a working copy owned by
	// that user, because the runner's own checkout is not writable for it.
	Dir string
	// Home is the commands' HOME and TMPDIR. Empty means a private
	// temporary directory; with Credential it must be set to a directory
	// that user can write.
	Home string
	// Credential runs commands as another user, so a command started by
	// untrusted repository code cannot read the runner's environment or
	// memory. The runner needs CAP_SETUID, CAP_SETGID and CAP_KILL for it.
	Credential *syscall.Credential
	// Budget caps the wall-clock time of all commands together; each
	// command's timeout shrinks to what is left, and once it is used up
	// the tool refuses. Zero means no budget beyond Timeout per command.
	Budget time.Duration
	// MaxProcesses is the hard RLIMIT_NPROC of a command. The kernel counts
	// every process and thread of the command's real uid, so with
	// Credential it bounds everything the sandbox user runs at once. Zero
	// means 4096.
	MaxProcesses int
	// MaxDiskBytes, MaxDiskFiles and DiskUsage form the disk guard over
	// what the sandbox holds: allocated bytes and the number of files and
	// directories (zero means no cap on that one). DiskUsage counts files
	// up to maxFiles+1 and may stop there, its bytes then covering only
	// what it saw. The guard measures before every command, polls while
	// it runs (killing its process tree once a cap is passed) and
	// measures again right after it exits, so a command too fast for the
	// polling is still caught. A command that starts over a cap runs in
	// cleanup mode (see CleanupLauncher). An error from DiskUsage counts
	// as over the cap: what cannot be measured cannot be vouched for.
	MaxDiskBytes int64
	MaxDiskFiles int64
	DiskUsage    func(ctx context.Context, maxFiles int64) (bytes, files int64, err error)
	// MinFreeBytes, MinFreeFiles and DiskFree are a low-water mark on the
	// filesystem that holds the sandbox: a command is killed once the free
	// space or free inodes DiskFree reports fall below them, and a command
	// that starts below them runs in cleanup mode. It catches what a walk
	// of the sandbox cannot see, such as files deleted while still open,
	// which killing their processes frees. The mark is absolute, not a
	// delta since the command started, because the disk is shared with
	// other containers whose writes must not be blamed on the command. An
	// error from DiskFree is ignored; the walk still guards.
	MinFreeBytes int64
	MinFreeFiles int64
	DiskFree     func() (bytes, files int64, err error)
	// MaxMemoryBytes and MemoryUsage form the memory watchdog: while a
	// command runs, MemoryUsage is polled a few times per second and the
	// command's process tree is killed once it reports more than
	// MaxMemoryBytes. It is a best-effort bound for hosts that
	// give job containers no memory limit of their own: a burst that
	// allocates between two polls is not stopped, and what a command
	// allocates faster than the poll interval can overshoot the cap by
	// that much. A cgroup limit in the node engine is the real fix. A
	// single failed measurement is ignored, but one that keeps failing
	// for memoryBlindAfter kills the command like an unmeasurable disk.
	// Both must be set for the watchdog to run.
	MaxMemoryBytes int64
	MemoryUsage    func(context.Context) (int64, error)
	// Launcher is an argv prefix the shell is started through, for
	// example a program that confines the command and then execs the
	// rest of its arguments. It must exec the shell in the same process
	// group (or wait for it there) and pass its exit status on, so the
	// timeout kill, the reaping and the exit code work as without it.
	Launcher []string
	// CleanupLauncher replaces Launcher in cleanup mode, for a launcher
	// that can forbid creating files while still allowing deletes. A
	// command in cleanup mode also gets a file size limit of zero, so it
	// can delete but not write data, and its output says why. Empty means
	// Launcher.
	CleanupLauncher []string
}

const (
	defaultRunTimeout   = 5 * time.Minute
	defaultRunOutput    = 16 << 10
	defaultMaxProcesses = 4096
	memoryPollInterval  = 250 * time.Millisecond
	// The free-space check is a statfs, so it runs often; the walk of the
	// sandbox runs every diskWalkInterval or, for a big tree, after twice
	// its own duration, so the guard costs at most a third of a core.
	diskPollInterval = 100 * time.Millisecond
	diskWalkInterval = 250 * time.Millisecond
	memoryBlindAfter = time.Second
	// fileSizeBlocks is the normal RLIMIT_FSIZE in 1 KiB blocks (2 GiB).
	fileSizeBlocks = 2 << 20
)

// limitPrelude sets each limit as both soft and hard in the command's shell
// before the command's own text runs. Only a process with
// CAP_SYS_RESOURCE can raise a hard limit again, and the sandbox user has
// no capabilities, so nothing the command starts can lift them. A ulimit
// that fails leaves a lower hard limit the host already set, which is
// fine. RLIMIT_NPROC is -u in bash and busybox but -p in dash, hence the
// fallback. Address space is deliberately not limited: Go and JVM
// toolchains reserve huge virtual ranges and would fail for no reason.
// Resident memory is bounded by the polling watchdog (guardMemory)
// instead; the container has no limit of its own, since Oakestra starts
// job containers without one.
// In cleanup mode the file size limit is zero: a write fails while unlink,
// which writes no file data, still works. SIGXFSZ is ignored there (and an
// ignored signal stays ignored across exec), so a write fails with EFBIG
// and an error message instead of killing the shell that tried it.
const limitPrelude = `%[4]sulimit -c 0 2>/dev/null
ulimit -f %[3]d 2>/dev/null
ulimit -n 4096 2>/dev/null
ulimit -t %[1]d 2>/dev/null
ulimit -u %[2]d 2>/dev/null || ulimit -p %[2]d 2>/dev/null
`

// LimitPrelude is the shell text that sets a command's hard limits for a
// given CPU time in seconds and process count; exported for the runner's
// self-check, which proves the limits cannot be raised.
func LimitPrelude(cpuSeconds, maxProcesses int) string {
	return fmt.Sprintf(limitPrelude, cpuSeconds, maxProcesses, fileSizeBlocks, "")
}

func cleanupPrelude(cpuSeconds, maxProcesses int) string {
	return fmt.Sprintf(limitPrelude, cpuSeconds, maxProcesses, 0, "trap '' XFSZ\n")
}

type runTool struct {
	root   Root
	limits RunLimits
	shell  string

	once sync.Once
	home string
	herr error

	mu   sync.Mutex
	used time.Duration
}

type runArgs struct {
	Command    string  `json:"command"`
	TimeoutSec flexInt `json:"timeout_sec"`
}

func newRunTool(root Root, limits RunLimits) *runTool {
	if limits.Timeout <= 0 {
		limits.Timeout = defaultRunTimeout
	}
	if limits.MaxOutputBytes <= 0 {
		limits.MaxOutputBytes = defaultRunOutput
	}
	if limits.MaxProcesses <= 0 {
		limits.MaxProcesses = defaultMaxProcesses
	}
	shell := "/bin/sh"
	if p, err := exec.LookPath("bash"); err == nil {
		shell = p
	}
	return &runTool{root: root, limits: limits, shell: shell}
}

func (t *runTool) Name() string { return "run" }

func (t *runTool) Description() string {
	where := "in the repository root"
	if t.limits.Dir != "" {
		where = "in a separate working copy of the repository (files it writes are not visible to read_file, grep or the git tools)"
	}
	return fmt.Sprintf("Run a shell command (bash -c) %s and return its combined output and exit code. "+
		"Use it to build and run tests. There is no interactive input and no credentials in the environment; long output keeps "+
		"its beginning and end. Default and maximum timeout: %d seconds.", where, int(t.limits.Timeout/time.Second))
}

func (t *runTool) Schema() json.RawMessage {
	return fmt.Appendf(nil, `{"type":"object","properties":{
		"command":{"type":"string","description":"The command line, for example \"go test ./...\"."},
		"timeout_sec":{"type":"integer","minimum":1,"maximum":%d,"description":"Kill the command after this many seconds."}},
	"required":["command"]}`, int(t.limits.Timeout/time.Second))
}

// Close removes the scratch home directory.
func (t *runTool) Close() error {
	if t.home != "" {
		return os.RemoveAll(t.home)
	}
	return nil
}

// scratchHome is a private HOME so commands cannot read the operator's
// dotfiles (.netrc, .config/gh, .ssh) and caches stay out of the checkout.
func (t *runTool) scratchHome() (string, error) {
	if t.limits.Home != "" {
		return t.limits.Home, nil
	}
	t.once.Do(func() { t.home, t.herr = os.MkdirTemp("", "oas-run-home-") })
	return t.home, t.herr
}

func (t *runTool) Call(ctx context.Context, raw json.RawMessage) (string, error) {
	var a runArgs
	if err := decodeArgs(raw, &a); err != nil {
		return "", err
	}
	if err := requireString("command", a.Command); err != nil {
		return "", err
	}
	timeout := t.limits.Timeout
	if s := time.Duration(a.TimeoutSec) * time.Second; s > 0 && s < timeout {
		timeout = s
	}
	if t.limits.Budget > 0 {
		t.mu.Lock()
		left := t.limits.Budget - t.used
		t.mu.Unlock()
		if left < time.Second {
			return "", fmt.Errorf("run: the job's command time budget of %s is used up; finish with what you have", t.limits.Budget)
		}
		timeout = min(timeout, left.Truncate(time.Second))
	}
	home, err := t.scratchHome()
	if err != nil {
		return "", fmt.Errorf("run: scratch home: %w", err)
	}
	start := time.Now()
	out, err := t.exec(ctx, home, a.Command, timeout)
	t.mu.Lock()
	t.used += time.Since(start)
	t.mu.Unlock()
	return out, err
}

func (t *runTool) exec(ctx context.Context, home, command string, timeout time.Duration) (string, error) {
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	base := t.diskBefore(ctx)
	prelude := LimitPrelude(int(timeout/time.Second)+5, t.limits.MaxProcesses)
	launcher := t.limits.Launcher
	if base.cleanup != "" {
		prelude = cleanupPrelude(int(timeout/time.Second)+5, t.limits.MaxProcesses)
		if len(t.limits.CleanupLauncher) > 0 {
			launcher = t.limits.CleanupLauncher
		}
	}
	argv := append(append([]string(nil), launcher...), t.shell, "-c", prelude+command)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = t.root.Dir()
	if t.limits.Dir != "" {
		cmd.Dir = t.limits.Dir
	}
	cmd.Env = append(ScrubEnv(os.Environ(), t.limits.Secrets), "HOME="+home, "TMPDIR="+home)
	// Own process group, so a timeout kills the whole tree (test binaries,
	// servers the command started) and not just the shell.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Credential: t.limits.Credential}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	// A grandchild that keeps the output pipe open must not hang the tool.
	cmd.WaitDelay = 2 * time.Second
	capBytes := t.limits.MaxOutputBytes
	out := newHeadTail(capBytes/3, capBytes*2/3)
	cmd.Stdout, cmd.Stderr = out, out

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("run: %w", err)
	}
	var fired atomic.Bool
	stopDisk := t.guardDisk(ctx, cmd, &fired, base)
	stopMemory := t.guardMemory(ctx, cmd, &fired)
	err := cmd.Wait()
	// Both guards are stopped before either message is read.
	diskMsg, memMsg := stopDisk(), stopMemory()
	guardMsg := diskMsg
	if guardMsg == "" {
		guardMsg = memMsg
	}
	took := time.Since(start).Round(10 * time.Millisecond)
	t.reap(cmd)
	// After the reap, so files the command deleted but kept open are gone.
	note := t.diskAfter(parent, base, diskMsg != "")
	text := strings.TrimRight(llm.Redact(out.String(), t.limits.Secrets...), "\n")
	if base.cleanup != "" {
		text = strings.TrimLeft(text+"\n["+cleanupNotice(base.cleanup)+"]", "\n")
	}

	var status string
	var ee *exec.ExitError
	switch {
	case parent.Err() != nil:
		return "", parent.Err()
	case guardMsg != "":
		status = fmt.Sprintf("[killed after %s: %s]", took, guardMsg)
	case ctx.Err() != nil:
		status = fmt.Sprintf("[timed out after %s and was killed]", timeout)
	case err == nil:
		status = fmt.Sprintf("[exit code 0, %s]", took)
	case errors.As(err, &ee):
		status = fmt.Sprintf("[exit code %d, %s]", ee.ExitCode(), took)
	case errors.Is(err, exec.ErrWaitDelay):
		status = fmt.Sprintf("[exit code 0, %s; background processes kept the output open and were killed]", took)
	default:
		return "", fmt.Errorf("run: %w", err)
	}
	if note != "" {
		status += "\n[" + note + "]"
	}
	if text == "" {
		return status + " (no output)", nil
	}
	return text + "\n" + status, nil
}
