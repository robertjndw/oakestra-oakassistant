package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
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
	// MaxDiskBytes and DiskUsage form the disk guard: while a command runs,
	// DiskUsage is polled and the command's process tree is killed once it
	// reports more than MaxDiskBytes, or more than at the command's start
	// if that was already above the cap, so a command can always clean up
	// but never grow an oversized sandbox further. An error from DiskUsage
	// counts as over the cap, since a command can hide files from the
	// measurement (a directory without read permission) but not the error.
	// Both must be set for the guard to run.
	MaxDiskBytes int64
	DiskUsage    func(context.Context) (int64, error)
}

const (
	defaultRunTimeout   = 5 * time.Minute
	defaultRunOutput    = 16 << 10
	defaultMaxProcesses = 4096
	diskPollInterval    = time.Second
)

// limitPrelude sets each limit as both soft and hard in the command's shell
// before the command's own text runs. Only a process with
// CAP_SYS_RESOURCE can raise a hard limit again, and the sandbox user has
// no capabilities, so nothing the command starts can lift them. A ulimit
// that fails leaves a lower hard limit the host already set, which is
// fine. RLIMIT_NPROC is -u in bash and busybox but -p in dash, hence the
// fallback. Address space is deliberately not limited: Go and JVM
// toolchains reserve huge virtual ranges and would fail for no reason; the
// container's memory limit covers memory.
const limitPrelude = `ulimit -c 0 2>/dev/null
ulimit -f 2097152 2>/dev/null
ulimit -n 4096 2>/dev/null
ulimit -t %[1]d 2>/dev/null
ulimit -u %[2]d 2>/dev/null || ulimit -p %[2]d 2>/dev/null
`

// LimitPrelude is the shell text that sets a command's hard limits for a
// given CPU time in seconds and process count; exported for the runner's
// self-check, which proves the limits cannot be raised.
func LimitPrelude(cpuSeconds, maxProcesses int) string {
	return fmt.Sprintf(limitPrelude, cpuSeconds, maxProcesses)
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
	prelude := LimitPrelude(int(timeout/time.Second)+5, t.limits.MaxProcesses)
	cmd := exec.CommandContext(ctx, t.shell, "-c", prelude+command)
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
	stopGuard := t.guardDisk(ctx, cmd)
	err := cmd.Wait()
	diskMsg := stopGuard()
	took := time.Since(start).Round(10 * time.Millisecond)
	t.reap(cmd)
	text := strings.TrimRight(redactSecrets(out.String(), t.limits.Secrets), "\n")

	var status string
	var ee *exec.ExitError
	switch {
	case parent.Err() != nil:
		return "", parent.Err()
	case diskMsg != "":
		status = fmt.Sprintf("[killed after %s: %s]", took, diskMsg)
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
	if text == "" {
		return status + " (no output)", nil
	}
	return text + "\n" + status, nil
}

// overDisk reports whether the disk guard's usage is above limit, with a
// sentence for the model, and the usage it measured (-1 if it could not).
func (t *runTool) overDisk(ctx context.Context, limit int64) (over bool, msg string, used int64) {
	n, err := t.limits.DiskUsage(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return false, "", -1
		}
		return true, "the size of the working copy could not be measured (is there a directory without read permission?)", -1
	}
	if n > limit {
		return true, fmt.Sprintf("the working copy and HOME use %d MiB, more than the limit of %d MiB; delete build output or caches you no longer need", n>>20, t.limits.MaxDiskBytes>>20), n
	}
	return false, "", n
}

// guardDisk polls the disk guard while cmd runs and kills its process tree
// once the usage passes the cap. The file size limit only bounds single
// files; this bounds what many files add up to, so a command cannot fill
// the node's disk. The returned func stops the watchdog and reports why it
// killed the command, or "" if it did not; call it once cmd has exited.
func (t *runTool) guardDisk(ctx context.Context, cmd *exec.Cmd) func() string {
	if t.limits.DiskUsage == nil || t.limits.MaxDiskBytes <= 0 {
		return func() string { return "" }
	}
	limit := t.limits.MaxDiskBytes
	if _, _, used := t.overDisk(ctx, limit); used > limit {
		limit = used
	}
	done, quit := make(chan struct{}), make(chan struct{})
	var msg string
	go func() {
		defer close(done)
		tick := time.NewTicker(diskPollInterval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-quit:
				return
			case <-tick.C:
			}
			if over, m, _ := t.overDisk(ctx, limit); over {
				msg = m
				t.reap(cmd)
				return
			}
		}
	}()
	var once sync.Once
	return func() string {
		once.Do(func() { close(quit); <-done })
		return msg
	}
}

// reap kills what a command left behind. Every call is meant to be self
// contained, and a server or test binary left running would hold the
// sandbox's memory and could tamper with the next command's files. The
// process group covers ordinary background jobs; as another user, a final
// kill(-1) as that user also catches processes that left the group with
// setsid, since everything running as the sandbox user is the agent's.
func (t *runTool) reap(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if t.limits.Credential == nil {
		return
	}
	// A fork bomb can still be forking while kill(-1) walks the process
	// list, so kill and look again until nothing of the sandbox user runs.
	uid := int(t.limits.Credential.Uid)
	for range 20 {
		// kill(-1) spares the calling process, so the shell survives its
		// own builtin long enough to exit.
		k := exec.Command(t.shell, "-c", "kill -9 -1 2>/dev/null; exit 0")
		k.Env = []string{"PATH=/usr/bin:/bin"}
		k.Dir = "/"
		k.SysProcAttr = &syscall.SysProcAttr{Credential: t.limits.Credential}
		_ = k.Run()
		if !reapOrphans(uid) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// reapOrphans waits for the zombies of uid that were reparented to this
// process and reports whether any process of uid is still around. The
// runner is PID 1 in its container, so killed orphans become its
// children; unreaped they would keep counting against the sandbox user's
// process limit and a fork bomb would leave the run tool unable to start
// anything. Only zombies of the sandbox uid are waited for, by pid, after
// the command's own shell was waited for, so this never takes the exit
// status of a child an exec.Cmd still waits on. Without /proc (not Linux)
// there is nothing to do.
func reapOrphans(uid int) (left bool) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	me := os.Getpid()
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		state, ppid, puid, ok := procInfo(pid)
		if !ok || puid != uid {
			continue
		}
		if state == 'Z' && ppid == me {
			var ws syscall.WaitStatus
			if p, _ := syscall.Wait4(pid, &ws, syscall.WNOHANG, nil); p == pid {
				continue
			}
		}
		left = true
	}
	return left
}

// procInfo reads a process's state, parent and real uid from /proc.
func procInfo(pid int) (state byte, ppid, uid int, ok bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0, 0, 0, false
	}
	uid = -1
	for line := range strings.Lines(string(b)) {
		k, v, _ := strings.Cut(line, ":")
		f := strings.Fields(v)
		if len(f) == 0 {
			continue
		}
		switch k {
		case "State":
			state = f[0][0]
		case "PPid":
			ppid, _ = strconv.Atoi(f[0])
		case "Uid":
			uid, _ = strconv.Atoi(f[0])
		}
	}
	return state, ppid, uid, state != 0 && uid >= 0
}
