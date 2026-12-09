//go:build linux

package runner

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// prctl options and capability numbers from linux/prctl.h and
// linux/capability.h; the syscall package does not export them.
const (
	prSetDumpable        = 4
	prGetDumpable        = 3
	prSetKeepCaps        = 8
	prCapBSetDrop        = 24
	prSetNoNewPrivs      = 38
	prCapAmbient         = 47
	prCapAmbientClearAll = 4

	capDACOverride   = 1
	capDACReadSearch = 2
	capKill          = 5
	capSetGID        = 6
	capSetUID        = 7
	// lastCap bounds the bounding-set loop; dropping a number the kernel
	// does not know fails with EINVAL, which ends the loop.
	lastCap = 63

	linuxCapabilityVersion3 = 0x20080522
)

type capHeader struct {
	version uint32
	pid     int32
}

type capData struct {
	effective, permitted, inheritable uint32
}

// keptCaps spells keptCapsMask with the capability names; the array
// below does not compile if the two differ.
const keptCaps = 1<<capSetUID | 1<<capSetGID | 1<<capKill

var _ = [1]struct{}{}[keptCaps^keptCapsMask]

// Harden drops the privileges of a runner started as root: it prepares
// the work and sandbox directories, shrinks the capability bounding set,
// switches every thread to the runner user keeping only keptCaps
// effective and, permitted but not effective, the first capability of
// readCapNames the container grants (none of them means no Sandbox), and
// sets no_new_privs and PR_SET_DUMPABLE 0, so a process of another user
// can neither read this process's memory or environment through /proc nor
// ptrace it. Started as non-root it only sets the latter two and reports
// that run commands cannot be separated.
func Harden(c HardenConfig) (*Sandbox, Hardening, error) {
	var h Hardening
	if os.Geteuid() != 0 {
		h.Reason = "the runner was not started as root, so it cannot run commands as a separate user"
		h.NotDumpable = setDumpable() == nil
		return nil, h, nil
	}
	if err := prepareDir(c.WorkDir, c.RunnerUID, 0o755); err != nil {
		return nil, h, err
	}
	if err := prepareDir(c.SandboxDir, c.SandboxUID, 0o700); err != nil {
		return nil, h, err
	}
	// The runner's scratch space lives in its work directory: /tmp is
	// sandbox-controlled below, and nothing the runner reads back or hands
	// to git may sit in a path the sandbox user can write.
	runnerTmp := filepath.Join(c.WorkDir, "tmp")
	if err := prepareDir(runnerTmp, c.RunnerUID, 0o700); err != nil {
		return nil, h, err
	}
	if err := os.Setenv("TMPDIR", runnerTmp); err != nil {
		return nil, h, err
	}
	sandboxTmp := filepath.Join(c.SandboxDir, "tmp")
	closeErr := prepareDir(sandboxTmp, c.SandboxUID, 0o700)
	if closeErr == nil {
		closeErr = closeWorldWritable(sandboxTmp)
	}
	if closeErr != nil {
		h.Reason = "a world-writable directory could not be closed, so commands cannot be confined to the sandbox: " + closeErr.Error()
	} else {
		renameSandboxUser(c.SandboxUID)
	}
	readCap, err := pickReadCap()
	if err != nil {
		return nil, h, err
	}
	keep := uint32(keptCaps)
	if readCap >= 0 {
		keep |= 1 << readCap
	}
	for cp := uintptr(0); cp <= lastCap; cp++ {
		if keep&(1<<cp) != 0 {
			continue
		}
		if _, _, errno := syscall.AllThreadsSyscall(syscall.SYS_PRCTL, prCapBSetDrop, cp, 0); errno != 0 {
			// EINVAL: past the kernel's last capability. EPERM: the
			// container runtime withheld CAP_SETPCAP; the bounding set is
			// defense in depth only, since run commands get no
			// capabilities at exec anyway.
			if errno == syscall.EINVAL || errno == syscall.EPERM {
				break
			}
			return nil, h, fmt.Errorf("drop capability %d from the bounding set: %w", cp, errno)
		}
	}
	if _, _, errno := syscall.AllThreadsSyscall(syscall.SYS_PRCTL, prSetKeepCaps, 1, 0); errno != 0 {
		return nil, h, fmt.Errorf("keep capabilities: %w", errno)
	}
	if err := syscall.Setgroups(nil); err != nil {
		return nil, h, fmt.Errorf("setgroups: %w", err)
	}
	if err := syscall.Setgid(c.RunnerUID); err != nil {
		return nil, h, fmt.Errorf("setgid: %w", err)
	}
	if err := syscall.Setuid(c.RunnerUID); err != nil {
		return nil, h, fmt.Errorf("setuid: %w", err)
	}
	hdr := capHeader{version: linuxCapabilityVersion3}
	data := [2]capData{{effective: keptCaps, permitted: keep}}
	if _, _, errno := syscall.AllThreadsSyscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&data[0])), 0); errno != 0 {
		return nil, h, fmt.Errorf("capset: %w", errno)
	}
	if _, _, errno := syscall.AllThreadsSyscall(syscall.SYS_PRCTL, prCapAmbient, prCapAmbientClearAll, 0); errno != 0 && errno != syscall.EINVAL {
		return nil, h, fmt.Errorf("clear ambient capabilities: %w", errno)
	}
	if _, _, errno := syscall.AllThreadsSyscall(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0); errno != 0 {
		return nil, h, fmt.Errorf("no_new_privs: %w", errno)
	}
	// A uid change already resets dumpable to the fs.suid_dumpable
	// default, which an operator may have changed; set it explicitly.
	if err := setDumpable(); err != nil {
		return nil, h, err
	}
	if os.Getuid() != c.RunnerUID || os.Geteuid() != c.RunnerUID {
		return nil, h, errors.New("the uid did not change")
	}
	h.NotDumpable = true
	if closeErr != nil {
		return nil, h, nil
	}
	if readCap < 0 {
		h.Reason = "the container grants neither CAP_DAC_READ_SEARCH nor CAP_DAC_OVERRIDE, so the disk guard cannot measure the sandbox"
		return nil, h, nil
	}
	sandboxReadCap, h.ReadCap = readCap, readCapNames[readCap]
	h.Separated = true
	return &Sandbox{
		Credential: &syscall.Credential{Uid: uint32(c.SandboxUID), Gid: uint32(c.SandboxUID), Groups: []uint32{}},
		Dir:        c.SandboxDir,
	}, h, nil
}

// readCapNames are the capabilities the disk guard's walk can read the
// sandbox with, by number, in order of preference. CAP_DAC_READ_SEARCH
// only bypasses read and search checks, but Docker's and containerd's
// default sets lack it; CAP_DAC_OVERRIDE is in both. Keeping the broader
// one in the permitted set costs nothing extra: whoever runs code in the
// runner already holds CAP_SETUID and can become root.
var readCapNames = map[int]string{capDACReadSearch: "CAP_DAC_READ_SEARCH", capDACOverride: "CAP_DAC_OVERRIDE"}

// pickReadCap returns the first of readCapNames' capabilities in this
// process's permitted set, which is the container's grant while it still
// runs as root, or -1.
func pickReadCap() (int, error) {
	hdr := capHeader{version: linuxCapabilityVersion3}
	var data [2]capData
	if _, _, errno := syscall.RawSyscall(syscall.SYS_CAPGET, uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&data[0])), 0); errno != 0 {
		return -1, fmt.Errorf("capget: %w", errno)
	}
	for _, c := range []int{capDACReadSearch, capDACOverride} {
		if data[0].permitted&(1<<c) != 0 {
			return c, nil
		}
	}
	return -1, nil
}

// withSandboxRead runs fn with the read capability effective on one OS
// thread and nowhere else. Capabilities are per thread, so fn runs on a
// goroutine locked to its thread, which raises the capability, runs fn
// and lowers it again. Threads the runtime starts meanwhile are cloned
// from its template thread, not from a locked one, so they do not inherit
// it. Should lowering fail, the goroutine ends still locked and the
// runtime ends the thread with it. fn must not start processes.
func withSandboxRead(fn func() error) error {
	if sandboxReadCap < 0 {
		return fn()
	}
	errc := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if err := setThreadCaps(keptCaps | 1<<sandboxReadCap); err != nil {
			runtime.UnlockOSThread()
			errc <- err
			return
		}
		err := fn()
		if lerr := setThreadCaps(keptCaps); lerr != nil {
			errc <- errors.Join(err, lerr)
			return
		}
		runtime.UnlockOSThread()
		errc <- err
	}()
	return <-errc
}

// setThreadCaps sets the calling thread's effective set; the permitted set
// stays what Harden left.
func setThreadCaps(effective uint32) error {
	hdr := capHeader{version: linuxCapabilityVersion3}
	data := [2]capData{{effective: effective, permitted: keptCaps | 1<<sandboxReadCap}}
	if _, _, errno := syscall.RawSyscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&data[0])), 0); errno != 0 {
		return fmt.Errorf("capset: %w", errno)
	}
	return nil
}

func syncFilesystems() { syscall.Sync() }

func setDumpable() error {
	if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, prSetDumpable, 0, 0); errno != 0 {
		return fmt.Errorf("PR_SET_DUMPABLE: %w", errno)
	}
	return nil
}

// dumpable reports the process's dumpable flag, for the self-check.
func dumpable() (int, error) {
	r, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, prGetDumpable, 0, 0)
	if errno != 0 {
		return 0, errno
	}
	return int(r), nil
}

func prepareDir(dir string, uid int, mode os.FileMode) error {
	if err := os.MkdirAll(dir, mode); err != nil {
		return err
	}
	if err := os.Chown(dir, uid, uid); err != nil {
		return err
	}
	return os.Chmod(dir, mode)
}

// closeWorldWritable stops the sandbox user from writing outside the
// directory the disk guard measures. /tmp and /var/tmp become symlinks to
// target so software that hardcodes them keeps working; where that is
// impossible (a mount point, a populated directory) they are made
// non-writable for others instead. /dev/shm and /dev/mqueue are mounts of
// their own and are left alone.
func closeWorldWritable(target string) error {
	for _, dir := range []string{"/tmp", "/var/tmp"} {
		if err := redirectDir(dir, target); err != nil {
			if err := restrictDir(dir); err != nil {
				return fmt.Errorf("%s: %w", dir, err)
			}
		}
	}
	for _, dir := range []string{"/run/lock", "/var/lock"} {
		if err := restrictDir(dir); err != nil {
			return fmt.Errorf("%s: %w", dir, err)
		}
	}
	return nil
}

// redirectDir replaces dir with a symlink to target. It uses os.Remove,
// never RemoveAll, so a mount point or a populated directory fails
// instead of being emptied.
func redirectDir(dir, target string) error {
	fi, err := os.Lstat(dir)
	switch {
	case err == nil:
		if fi.Mode()&os.ModeSymlink != 0 {
			if dest, err := os.Readlink(dir); err == nil && dest == target {
				return nil
			}
		}
		if err := os.Remove(dir); err != nil {
			return err
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	return os.Symlink(target, dir)
}

// restrictDir removes world write and the sticky bit from a real
// directory. A missing directory or a symlink (/var/lock is one on
// Debian) needs nothing: a link's target is covered by its own entry.
func restrictDir(dir string) error {
	fi, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode().Perm()&0o002 == 0 {
		return nil
	}
	return os.Chmod(dir, 0o755)
}

// renameSandboxUser points the image's sandbox user at uid. Failures are
// ignored on purpose: a job runs fine with an unresolvable uid, only some
// tools (git, python, ssh) complain about it.
func renameSandboxUser(uid int) {
	if uid == SandboxUID {
		return
	}
	id := strconv.Itoa(uid)
	rewriteSandboxEntry("/etc/passwd", func(f []string) bool {
		if len(f) < 4 {
			return false
		}
		f[2], f[3] = id, id
		return true
	})
	rewriteSandboxEntry("/etc/group", func(f []string) bool {
		if len(f) < 3 {
			return false
		}
		f[2] = id
		return true
	})
}

// rewriteSandboxEntry edits the "sandbox" entry of a passwd-style file in
// place; a rename would fail on a bind-mounted file.
func rewriteSandboxEntry(path string, edit func(fields []string) bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	lines := strings.Split(string(raw), "\n")
	changed := false
	for i, l := range lines {
		f := strings.Split(l, ":")
		if f[0] == "sandbox" && edit(f) {
			lines[i] = strings.Join(f, ":")
			changed = true
		}
	}
	if changed {
		_ = os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644)
	}
}
