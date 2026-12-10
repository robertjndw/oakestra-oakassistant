//go:build linux && (amd64 || arm64)

package runner

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Offsets into struct seccomp_data. Both supported architectures are
// little endian, so an argument's low 32 bits are at its offset.
const (
	seccompNr   = 0
	seccompArch = 4
	seccompArg0 = 16
	seccompArg1 = 24
)

// cloneNamespaceFlags are every CLONE_NEW* flag clone(2) accepts. The
// kernel reads only the low 32 bits of clone's flags, so checking those is
// enough.
const cloneNamespaceFlags = unix.CLONE_NEWNS | unix.CLONE_NEWCGROUP | unix.CLONE_NEWUTS | unix.CLONE_NEWIPC |
	unix.CLONE_NEWUSER | unix.CLONE_NEWPID | unix.CLONE_NEWNET | unix.CLONE_NEWTIME

// deniedSyscalls answer EPERM: debugging other processes, kernel attack
// surface an unprivileged build never needs (bpf, perf, io_uring,
// userfaultfd, keyrings), namespaces and mounts, and administration that
// fails without privileges anyway but has a history of bugs.
var deniedSyscalls = append([]uintptr{
	unix.SYS_PTRACE, unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV, unix.SYS_KCMP,
	unix.SYS_PIDFD_GETFD, unix.SYS_PROCESS_MADVISE,
	unix.SYS_BPF, unix.SYS_PERF_EVENT_OPEN, unix.SYS_USERFAULTFD,
	unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER,
	unix.SYS_KEYCTL, unix.SYS_ADD_KEY, unix.SYS_REQUEST_KEY,
	unix.SYS_MOUNT, unix.SYS_UMOUNT2, unix.SYS_PIVOT_ROOT, unix.SYS_CHROOT,
	unix.SYS_OPEN_TREE, unix.SYS_MOVE_MOUNT, unix.SYS_FSOPEN, unix.SYS_FSCONFIG, unix.SYS_FSMOUNT,
	unix.SYS_FSPICK, unix.SYS_MOUNT_SETATTR,
	unix.SYS_UNSHARE, unix.SYS_SETNS,
	unix.SYS_KEXEC_LOAD, unix.SYS_KEXEC_FILE_LOAD,
	unix.SYS_INIT_MODULE, unix.SYS_FINIT_MODULE, unix.SYS_DELETE_MODULE,
	unix.SYS_REBOOT, unix.SYS_SWAPON, unix.SYS_SWAPOFF, unix.SYS_ACCT,
	unix.SYS_SETTIMEOFDAY, unix.SYS_CLOCK_SETTIME, unix.SYS_CLOCK_ADJTIME, unix.SYS_ADJTIMEX,
	unix.SYS_SETHOSTNAME, unix.SYS_SETDOMAINNAME,
	unix.SYS_OPEN_BY_HANDLE_AT, unix.SYS_NAME_TO_HANDLE_AT,
	unix.SYS_QUOTACTL, unix.SYS_QUOTACTL_FD, unix.SYS_SYSLOG,
	unix.SYS_LOOKUP_DCOOKIE, unix.SYS_VHANGUP, unix.SYS_NFSSERVCTL,
}, archDeniedSyscalls...)

// deniedIoctls let a process type into its terminal's input (TIOCSTI) or
// drive the console (TIOCLINUX).
var deniedIoctls = []uint32{unix.TIOCSTI, unix.TIOCLINUX}

// seccompFilter builds the classic BPF program of the launcher. It allows
// by default and denies a list, since arbitrary builds and test suites
// must keep working:
//
//   - another architecture's calling convention (32-bit compat, and x32
//     on amd64) is refused, so the numbers below cannot be bypassed;
//   - deniedSyscalls answer EPERM;
//   - clone with any CLONE_NEW* flag answers EPERM, and clone3, whose
//     flags sit in memory a filter cannot read, answers ENOSYS so libc
//     falls back to clone (Docker's default profile does the same);
//   - socket and socketpair allow only AF_UNIX, AF_NETLINK and, unless
//     denyInet, AF_INET and AF_INET6;
//   - ioctl TIOCSTI and TIOCLINUX answer EPERM;
//   - prlimit64 on another process (pid not 0) answers EPERM: the shell's
//     ulimit and libc's setrlimit pass 0, while a pid would let a command
//     change the limits of a same-uid process outside its confinement,
//     which Landlock's scopes do not cover. pid_t is 32 bits, so the low
//     half of the argument is all the kernel reads.
func seccompFilter(denyInet bool) ([]unix.SockFilter, error) {
	var a bpfAsm
	a.load(seccompArch)
	a.jump(unix.BPF_JEQ, auditArch, "", "kill")
	a.load(seccompNr)
	if x32Bit != 0 {
		a.jump(unix.BPF_JSET, x32Bit, "enosys", "")
	}
	a.jump(unix.BPF_JEQ, unix.SYS_CLONE3, "enosys", "")
	a.jump(unix.BPF_JEQ, unix.SYS_CLONE, "clone", "")
	a.jump(unix.BPF_JEQ, unix.SYS_SOCKET, "socket", "")
	a.jump(unix.BPF_JEQ, unix.SYS_SOCKETPAIR, "socket", "")
	a.jump(unix.BPF_JEQ, unix.SYS_IOCTL, "ioctl", "")
	a.jump(unix.BPF_JEQ, unix.SYS_PRLIMIT64, "prlimit", "")
	for _, nr := range deniedSyscalls {
		a.jump(unix.BPF_JEQ, uint32(nr), "eperm", "")
	}
	a.ret(unix.SECCOMP_RET_ALLOW)

	a.label("clone")
	a.load(seccompArg0)
	a.jump(unix.BPF_JSET, cloneNamespaceFlags, "eperm", "allow")

	a.label("socket")
	a.load(seccompArg0)
	families := []uint32{unix.AF_UNIX, unix.AF_NETLINK}
	if !denyInet {
		families = append(families, unix.AF_INET, unix.AF_INET6)
	}
	for _, f := range families {
		a.jump(unix.BPF_JEQ, f, "allow", "")
	}
	a.ret(unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM))

	a.label("ioctl")
	a.load(seccompArg1)
	for _, req := range deniedIoctls {
		a.jump(unix.BPF_JEQ, req, "eperm", "")
	}
	a.ret(unix.SECCOMP_RET_ALLOW)

	a.label("prlimit")
	a.load(seccompArg0)
	a.jump(unix.BPF_JEQ, 0, "allow", "eperm")

	a.label("allow")
	a.ret(unix.SECCOMP_RET_ALLOW)
	a.label("eperm")
	a.ret(unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM))
	a.label("enosys")
	a.ret(unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSYS))
	a.label("kill")
	a.ret(unix.SECCOMP_RET_KILL_PROCESS)
	return a.assemble()
}

// installSeccomp loads the filter for every thread of the process (TSYNC),
// so whichever thread execs carries it. no_new_privs must already be set.
func installSeccomp(denyInet bool) error {
	prog, err := seccompFilter(denyInet)
	if err != nil {
		return err
	}
	fprog := unix.SockFprog{Len: uint16(len(prog)), Filter: &prog[0]}
	r, _, errno := unix.RawSyscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC,
		uintptr(unsafe.Pointer(&fprog)))
	runtime.KeepAlive(prog)
	if errno != 0 {
		return fmt.Errorf("seccomp: %w", errno)
	}
	if r != 0 {
		// TSYNC reports the thread it could not synchronise.
		return fmt.Errorf("seccomp: thread %d could not take the filter", r)
	}
	return nil
}

// bpfAsm is a tiny assembler for the filter: conditional jumps name labels
// ("" is the next instruction), resolved by assemble.
type bpfAsm struct {
	ins    []unix.SockFilter
	labels map[string]int
	refs   []bpfRef
}

type bpfRef struct {
	at     int
	jt, jf string
}

func (a *bpfAsm) load(offset uint32) {
	a.ins = append(a.ins, unix.SockFilter{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: offset})
}

func (a *bpfAsm) jump(op uint16, k uint32, jt, jf string) {
	a.refs = append(a.refs, bpfRef{at: len(a.ins), jt: jt, jf: jf})
	a.ins = append(a.ins, unix.SockFilter{Code: unix.BPF_JMP | op | unix.BPF_K, K: k})
}

func (a *bpfAsm) ret(k uint32) {
	a.ins = append(a.ins, unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: k})
}

func (a *bpfAsm) label(name string) {
	if a.labels == nil {
		a.labels = map[string]int{}
	}
	a.labels[name] = len(a.ins)
}

func (a *bpfAsm) assemble() ([]unix.SockFilter, error) {
	off := func(at int, name string) (uint8, error) {
		if name == "" {
			return 0, nil
		}
		target, ok := a.labels[name]
		if !ok {
			return 0, fmt.Errorf("seccomp filter: no label %q", name)
		}
		d := target - at - 1
		if d < 0 || d > 255 {
			return 0, fmt.Errorf("seccomp filter: jump to %q out of range", name)
		}
		return uint8(d), nil
	}
	for _, r := range a.refs {
		jt, err := off(r.at, r.jt)
		if err != nil {
			return nil, err
		}
		jf, err := off(r.at, r.jf)
		if err != nil {
			return nil, err
		}
		a.ins[r.at].Jt, a.ins[r.at].Jf = jt, jf
	}
	if len(a.ins) == 0 || len(a.ins) > unix.BPF_MAXINSNS {
		return nil, errors.New("seccomp filter: bad length")
	}
	return a.ins, nil
}
