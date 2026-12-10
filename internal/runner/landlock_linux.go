//go:build linux && (amd64 || arm64)

package runner

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/unix"
)

// landlockWriteV1 are the write-type rights of Landlock ABI 1. Read and
// execute rights are not handled, so reads stay unrestricted.
const landlockWriteV1 = unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR |
	unix.LANDLOCK_ACCESS_FS_REMOVE_FILE | unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
	unix.LANDLOCK_ACCESS_FS_MAKE_REG | unix.LANDLOCK_ACCESS_FS_MAKE_SOCK | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
	unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK | unix.LANDLOCK_ACCESS_FS_MAKE_SYM

// landlockFileRights are the handled rights that apply to a file rather
// than a directory; a rule on a file may only carry these.
const landlockFileRights = unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE

// landlockDevices are written by ordinary builds and tests: the null and
// zero devices, the terminal, pseudo terminals for tests that need one,
// the random devices (writing mixes in entropy, which is harmless) and
// /dev/shm, the tmpfs POSIX semaphores and shared memory live in.
// Missing ones are skipped. /dev/stdout and /dev/fd/N resolve to the
// command's own pipes or files, which Landlock does not restrict.
var landlockDevices = []string{
	"/dev/null", "/dev/zero", "/dev/full", "/dev/tty", "/dev/ptmx", "/dev/pts",
	"/dev/random", "/dev/urandom", "/dev/shm",
}

// landlockHandled are the write rights a kernel with the given ABI knows:
// REFER from ABI 2 (with ABI 1, moving a file to another directory is
// always refused once a ruleset is in force) and TRUNCATE from ABI 3.
func landlockHandled(abi int) uint64 {
	h := uint64(landlockWriteV1)
	if abi >= 2 {
		h |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		h |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	return h
}

// landlockABI is the kernel's Landlock ABI version, 0 without Landlock.
func landlockABI() (int, error) {
	v, _, errno := unix.RawSyscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	switch errno {
	case 0:
		return int(v), nil
	case unix.ENOSYS, unix.EOPNOTSUPP:
		return 0, nil
	default:
		return 0, fmt.Errorf("landlock: %w", errno)
	}
}

// landlockScopes are the scopes of ABI 6: a command may only signal
// processes in its own Landlock domain or one nested in it, and may only
// connect to abstract Unix sockets created there. Without them a command
// could stop, kill or (through F_SETOWN) signal the launcher's first stage
// and any other process of its uid outside the confinement. Its own
// children share its domain, and the runner, which kills commands, is in
// none, so neither is affected.
const landlockScopes = unix.LANDLOCK_SCOPE_SIGNAL | unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET

// landlockCleanupRights are what cleanup mode grants beneath the writable
// directories: deleting, nothing that creates or writes.
const landlockCleanupRights = unix.LANDLOCK_ACCESS_FS_REMOVE_FILE | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR

// applyLandlock restricts this thread so that writes are only allowed
// beneath the given directories and on landlockDevices (in cleanup mode
// only deletes beneath the directories), scopes signals and abstract Unix
// sockets where the ABI has scopes, and returns the ABI version it used
// and whether the scopes apply. A kernel without Landlock yields 0 and no
// error; any other failure is an error, so the command does not run.
func applyLandlock(writable []string, cleanup bool) (abi int, scoped bool, err error) {
	abi, err = landlockABI()
	if err != nil || abi == 0 {
		return 0, false, err
	}
	handled := landlockHandled(abi)
	// The kernel takes the struct as long as the caller's ABI knows it:
	// the first field alone before ABI 4, handled_access_net from 4 and
	// scoped from 6. golang.org/x/sys's LandlockRulesetAttr has grown
	// fields of later ABIs that older kernels refuse unless zero, so the
	// struct is spelled out here and cut to what this kernel needs.
	attr := struct{ handledAccessFS, handledAccessNet, scoped uint64 }{handledAccessFS: handled}
	size := unsafe.Sizeof(attr.handledAccessFS)
	if abi >= landlockScopeABI {
		attr.scoped, scoped = landlockScopes, true
		size = unsafe.Sizeof(attr)
	}
	rfd, _, errno := unix.RawSyscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), size, 0)
	if errno != 0 {
		return 0, false, fmt.Errorf("landlock ruleset: %w", errno)
	}
	ruleset := int(rfd)
	defer func() { _ = unix.Close(ruleset) }()
	dirRights := handled
	if cleanup {
		dirRights = handled & landlockCleanupRights
	}
	for _, dir := range writable {
		if err := landlockAllow(ruleset, dir, dirRights, true); err != nil {
			return 0, false, err
		}
	}
	for _, dev := range landlockDevices {
		if err := landlockAllow(ruleset, dev, handled, false); err != nil {
			return 0, false, err
		}
	}
	if _, _, errno := unix.RawSyscall(unix.SYS_LANDLOCK_RESTRICT_SELF, uintptr(ruleset), 0, 0); errno != 0 {
		return 0, false, fmt.Errorf("landlock restrict: %w", errno)
	}
	return abi, scoped, nil
}

// landlockAllow grants the handled rights beneath path (only the file
// rights when it is not a directory). A missing path is an error when
// required and skipped otherwise.
func landlockAllow(ruleset int, path string, handled uint64, required bool) error {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		if !required && errors.Is(err, unix.ENOENT) {
			return nil
		}
		return fmt.Errorf("landlock: open %s: %w", path, err)
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("landlock: stat %s: %w", path, err)
	}
	access := handled
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		access &= landlockFileRights
	}
	rule := unix.LandlockPathBeneathAttr{Allowed_access: access, Parent_fd: int32(fd)}
	if _, _, errno := unix.RawSyscall6(unix.SYS_LANDLOCK_ADD_RULE, uintptr(ruleset), unix.LANDLOCK_RULE_PATH_BENEATH,
		uintptr(unsafe.Pointer(&rule)), 0, 0, 0); errno != 0 {
		return fmt.Errorf("landlock rule for %s: %w", path, errno)
	}
	return nil
}
