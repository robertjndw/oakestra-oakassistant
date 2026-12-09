//go:build linux

package runner

import (
	"errors"
	"fmt"
	"os"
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

	capKill   = 5
	capSetGID = 6
	capSetUID = 7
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
// switches every thread to the runner user keeping only keptCaps, and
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
	for cp := uintptr(0); cp <= lastCap; cp++ {
		if keptCaps&(1<<cp) != 0 {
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
	data := [2]capData{{effective: keptCaps, permitted: keptCaps}}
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
	h.Separated, h.NotDumpable = true, true
	return &Sandbox{
		Credential: &syscall.Credential{Uid: uint32(c.SandboxUID), Gid: uint32(c.SandboxUID), Groups: []uint32{}},
		Dir:        c.SandboxDir,
	}, h, nil
}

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
