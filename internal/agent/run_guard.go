package agent

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// diskBase is the disk guard's measurement before a command.
type diskBase struct {
	// cleanup says why the command runs in cleanup mode; "" means it
	// runs normally.
	cleanup string
	// bytes and files are the sandbox's usage at the start, -1 when it
	// could not be measured. A command in cleanup mode must not grow
	// past them.
	bytes, files int64
}

func (t *runTool) walks() bool {
	return t.limits.DiskUsage != nil && (t.limits.MaxDiskBytes > 0 || t.limits.MaxDiskFiles > 0)
}

func (t *runTool) floors() bool {
	return t.limits.DiskFree != nil && (t.limits.MinFreeBytes > 0 || t.limits.MinFreeFiles > 0)
}

func capOr(n int64) int64 {
	if n <= 0 {
		return math.MaxInt64
	}
	return n
}

// cleanupCeiling is how far a walk counts files in cleanup mode. It is
// above the cap, so a sandbox somewhat over it is counted exactly and a
// cleanup command that makes it grow can be told from one that does not;
// a tree beyond it saturates at the ceiling, which is still comparable.
func (t *runTool) cleanupCeiling() int64 {
	c := capOr(t.limits.MaxDiskFiles)
	if c > math.MaxInt64/2 {
		return c
	}
	return 2 * c
}

// overDisk walks the sandbox (DiskUsage counting files up to ceiling+1)
// and returns why it is over maxBytes or maxFiles, or "" if it is not.
// Files are checked first: once they pass the ceiling the walk stopped
// early and its byte count is partial.
func (t *runTool) overDisk(ctx context.Context, maxBytes, maxFiles, ceiling int64) (reason string, bytes, files int64, err error) {
	bytes, files, err = t.limits.DiskUsage(ctx, ceiling)
	switch {
	case err != nil:
		return "the size of the working copy and HOME could not be measured", -1, -1, err
	case files > maxFiles:
		return fmt.Sprintf("the working copy and HOME hold more than %d files and directories, the limit", maxFiles), bytes, files, nil
	case files <= ceiling && bytes > maxBytes:
		// Rounded up, so a sandbox just over the cap does not read as equal.
		return fmt.Sprintf("the working copy and HOME use %d MiB, more than the limit of %d MiB", (bytes+1<<20-1)>>20, maxBytes>>20), bytes, files, nil
	}
	return "", bytes, files, nil
}

// lowSpace returns why the filesystem holding the sandbox is below its
// low-water mark, or "" if it is not or DiskFree cannot tell.
func (t *runTool) lowSpace() string {
	if !t.floors() {
		return ""
	}
	b, f, err := t.limits.DiskFree()
	switch {
	case err != nil:
		return ""
	case t.limits.MinFreeBytes > 0 && b >= 0 && b < t.limits.MinFreeBytes:
		return fmt.Sprintf("the disk the sandbox is on has only %d MiB free, less than the %d MiB that must stay free for the host",
			b>>20, t.limits.MinFreeBytes>>20)
	case t.limits.MinFreeFiles > 0 && f >= 0 && f < t.limits.MinFreeFiles:
		return fmt.Sprintf("the disk the sandbox is on has only %d free inodes, fewer than the %d that must stay free for the host",
			f, t.limits.MinFreeFiles)
	}
	return ""
}

// diskBefore measures the sandbox before a command and decides whether
// the command runs in cleanup mode. It counts up to the cleanup ceiling,
// so the baseline compares with what guardDisk measures in that mode.
func (t *runTool) diskBefore(ctx context.Context) diskBase {
	base := diskBase{bytes: -1, files: -1}
	if t.walks() {
		reason, b, f, _ := t.overDisk(ctx, capOr(t.limits.MaxDiskBytes), capOr(t.limits.MaxDiskFiles), t.cleanupCeiling())
		base.bytes, base.files = b, f
		if reason != "" && ctx.Err() == nil {
			base.cleanup = reason
			return base
		}
	}
	base.cleanup = t.lowSpace()
	return base
}

// diskAfter measures the sandbox once the command and everything it
// started are gone, which catches a command that finished before the
// first poll, and returns a note for the model, or "".
func (t *runTool) diskAfter(ctx context.Context, base diskBase, killed bool) string {
	if (!t.walks() && !t.floors()) || ctx.Err() != nil {
		return ""
	}
	var reason string
	if t.walks() {
		reason, _, _, _ = t.overDisk(ctx, capOr(t.limits.MaxDiskBytes), capOr(t.limits.MaxDiskFiles), capOr(t.limits.MaxDiskFiles))
	}
	if reason == "" {
		reason = t.lowSpace()
	}
	switch {
	case reason == "" && base.cleanup != "":
		return "the sandbox is within its disk limits again; the next command can write"
	case reason == "":
		return ""
	case killed:
		return "even after the kill " + reason + ", so the next command can only delete files"
	}
	return "after this command " + reason + ", so the next command can only delete files until it is below the limit again"
}

func cleanupNotice(reason string) string {
	return "this command ran in cleanup mode and could not write files, because " + reason +
		"; delete files you no longer need (rm -rf build output, caches, node_modules) and the next command can write again"
}

// guardDisk polls the disk guard while cmd runs and kills its process tree
// once the sandbox passes a cap or the filesystem falls below its
// low-water mark. The file size limit only bounds single files; this
// bounds what many files add up to, so a command cannot fill the node's
// disk. In cleanup mode the caps are the start usage where that is higher,
// and the low-water mark is not checked: such a command cannot write, and
// killing it for other containers' writes would only stop the cleanup.
// The returned func stops the watchdog and reports why it killed the
// command, or "" if it did not; call it once cmd has exited.
func (t *runTool) guardDisk(ctx context.Context, cmd *exec.Cmd, fired *atomic.Bool, base diskBase) func() string {
	if !t.walks() && !t.floors() {
		return func() string { return "" }
	}
	maxBytes, maxFiles := capOr(t.limits.MaxDiskBytes), capOr(t.limits.MaxDiskFiles)
	ceiling := maxFiles
	cleanup := base.cleanup != ""
	if cleanup {
		ceiling = t.cleanupCeiling()
		maxBytes, maxFiles = max(maxBytes, base.bytes), max(maxFiles, base.files)
		if base.files > ceiling {
			// The baseline walk stopped early, so its bytes are partial
			// and cannot be compared.
			maxBytes = math.MaxInt64
		}
	}
	var last time.Time
	var took time.Duration
	return t.watch(ctx, cmd, fired, diskPollInterval, func(ctx context.Context) (bool, string) {
		if !cleanup {
			if reason := t.lowSpace(); reason != "" {
				return true, reason + "; delete files you no longer need"
			}
		}
		if !t.walks() || time.Since(last) < max(diskWalkInterval, 2*took) {
			return false, ""
		}
		start := time.Now()
		reason, _, _, err := t.overDisk(ctx, maxBytes, maxFiles, ceiling)
		last, took = time.Now(), time.Since(start)
		switch {
		case ctx.Err() != nil || reason == "":
			return false, ""
		case cleanup && err == nil:
			return true, "the sandbox is over its disk limit and this command made it grow; only delete files until it is below the limit"
		}
		return true, reason + "; delete build output or caches you no longer need"
	})
}

// guardMemory polls the memory watchdog while cmd runs and kills its
// process tree once the resident memory of the sandbox passes the cap. See
// RunLimits.MaxMemoryBytes for what that does and does not guarantee. It
// has no baseline like the disk guard's: nothing of the sandbox user
// outlives a command (reap), so every command starts from zero.
func (t *runTool) guardMemory(ctx context.Context, cmd *exec.Cmd, fired *atomic.Bool) func() string {
	if t.limits.MemoryUsage == nil || t.limits.MaxMemoryBytes <= 0 {
		return func() string { return "" }
	}
	var blind time.Time
	return t.watch(ctx, cmd, fired, memoryPollInterval, func(ctx context.Context) (bool, string) {
		n, err := t.limits.MemoryUsage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return false, ""
			}
			if blind.IsZero() {
				blind = time.Now()
			}
			return time.Since(blind) >= memoryBlindAfter, "the memory use of the command's processes could not be measured"
		}
		blind = time.Time{}
		if n <= t.limits.MaxMemoryBytes {
			return false, ""
		}
		return true, fmt.Sprintf("the command's processes use %d MiB of memory, more than the limit of %d MiB; "+
			"process less data at a time or run fewer things in parallel", n>>20, t.limits.MaxMemoryBytes>>20)
	})
}

// watch calls check every interval while cmd runs and, the first time it
// reports over, remembers its message and kills what cmd left running. The
// returned func stops the watchdog and returns that message, or "" if it
// never fired; call it once cmd has exited. fired is shared by the
// watchdogs of one command: the first to fire wins and the others drop
// their verdict, so the model hears the cause, not what the kill did to
// the other measurement.
func (t *runTool) watch(ctx context.Context, cmd *exec.Cmd, fired *atomic.Bool, interval time.Duration, check func(context.Context) (bool, string)) func() string {
	done, quit := make(chan struct{}), make(chan struct{})
	var msg string
	go func() {
		defer close(done)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-quit:
				return
			case <-tick.C:
			}
			if over, m := check(ctx); over {
				if !fired.CompareAndSwap(false, true) {
					return
				}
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

// UserMemory sums the resident memory of every process whose real uid is
// uid, read from /proc. It prefers RssAnon plus RssShmem over VmRSS: file
// backed pages (shared libraries, the binary itself) are mapped by many
// processes and would be counted once per process, while anonymous and
// shared-memory pages are what a command actually consumes. VmRSS is the
// fallback for kernels without those fields. The uid is as seen from the
// runner's user namespace, so processes a launcher put into a namespace of
// their own are still counted. Without a readable /proc it fails; a
// process that ends while it is read is skipped.
func UserMemory(uid int) (int64, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, err
	}
	var total int64
	for _, e := range entries {
		if pid, err := strconv.Atoi(e.Name()); err == nil {
			if b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status"); err == nil {
				total += statusMemory(string(b), uid)
			}
		}
	}
	return total, nil
}

// statusMemory is the resident bytes of one /proc/<pid>/status text if its
// real uid is uid, else zero.
func statusMemory(status string, uid int) int64 {
	var owner = -1
	var anon, shmem, rss int64
	var split bool
	for line := range strings.Lines(status) {
		k, v, _ := strings.Cut(line, ":")
		f := strings.Fields(v)
		if len(f) == 0 {
			continue
		}
		n, _ := strconv.ParseInt(f[0], 10, 64)
		switch k {
		case "Uid":
			owner = int(n)
		case "RssAnon":
			anon, split = n, true
		case "RssShmem":
			shmem, split = n, true
		case "VmRSS":
			rss = n
		}
	}
	if owner != uid {
		return 0
	}
	if split {
		rss = anon + shmem
	}
	return rss << 10
}

// How long reap keeps stopping and then killing the sandbox user's
// processes. Both loops normally end within milliseconds; the bounds only
// matter for a process stuck in uninterruptible sleep.
const (
	reapStopFor = time.Second
	reapKillFor = 5 * time.Second
)

// reap kills what a command left behind. Every call is meant to be self
// contained, and a server or test binary left running would hold the
// sandbox's memory and could tamper with the next command's files. The
// process group covers ordinary background jobs; as another user, every
// process of that user is killed too, which catches processes that left
// the group with setsid, since everything running as the sandbox user is
// the agent's.
func (t *runTool) reap(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if t.limits.Credential == nil {
		return
	}
	killUser(int(t.limits.Credential.Uid), cmd.Process.Pid)
}

// killUser signals every process whose real uid is uid from this process,
// which needs CAP_KILL for another uid. It must not delegate to a helper
// running as uid (a kill(-1) shell, say): such a helper sits outside the
// launcher's confinement while the commands it is meant to kill are
// alive, and they could stop it, prlimit it or, without Landlock, write
// its memory through /proc/<pid>/mem.
//
// A fork bomb could outrun a kill loop, since every process killed frees a
// slot under RLIMIT_NPROC for a new one. So everything is stopped first,
// round after round until no process of uid is left running (a stopped
// process cannot fork), and only then killed, again until none is left.
// The zombies reparented to this process (the runner is PID 1) are reaped
// on the way, except waiter, whose exit status an exec.Cmd still waits
// for.
//
// Processes are signalled by pid after a scan of /proc, so a pid could be
// reused in between; the uid is checked in that scan, and inside the job
// container the only processes are the runner, its children, which do not
// run while the run tool does, and the sandbox user's.
func killUser(uid, waiter int) {
	stopUntil := time.Now().Add(reapStopFor)
	for time.Now().Before(stopUntil) {
		running := 0
		for _, p := range userProcs(uid) {
			if !p.stopped() && !p.gone() {
				_ = syscall.Kill(p.pid, syscall.SIGSTOP)
				running++
			}
		}
		if running == 0 {
			break
		}
		// SIGSTOP takes effect when the target next runs; give it a moment
		// before the next scan reads its state.
		time.Sleep(time.Millisecond)
	}
	me := os.Getpid()
	killUntil := time.Now().Add(reapKillFor)
	for {
		alive := 0
		for _, p := range userProcs(uid) {
			if p.gone() {
				if p.state == 'Z' && p.ppid == me && p.pid != waiter {
					var ws syscall.WaitStatus
					_, _ = syscall.Wait4(p.pid, &ws, syscall.WNOHANG, nil)
				}
				continue
			}
			alive++
			_ = syscall.Kill(p.pid, syscall.SIGKILL)
		}
		if alive == 0 || time.Now().After(killUntil) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// KillUser kills every process of uid, as the run tool does after each
// command, for a caller that needs to be sure none is left before it
// reads what they wrote. It needs CAP_KILL for another uid.
func KillUser(uid int) { killUser(uid, 0) }

type procEntry struct {
	pid, ppid int
	state     byte
}

func (p procEntry) stopped() bool { return p.state == 'T' || p.state == 't' }
func (p procEntry) gone() bool    { return p.state == 'Z' || p.state == 'X' }

// userProcs lists the processes whose real uid is uid. Without /proc (not
// Linux) there are none.
func userProcs(uid int) []procEntry {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []procEntry
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if state, ppid, puid, ok := procInfo(pid); ok && puid == uid {
			out = append(out, procEntry{pid: pid, ppid: ppid, state: state})
		}
	}
	return out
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
