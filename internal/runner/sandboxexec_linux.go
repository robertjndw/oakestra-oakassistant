//go:build linux && (amd64 || arm64)

package runner

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// launchFailed is the exit code when the command could not be confined
// and therefore did not run, the shell's code for "cannot execute".
const launchFailed = 126

// SandboxExec is the launcher (oas-runner sandbox-exec, see
// SandboxExecCommand). The run tool starts it as the sandbox user, so
// nothing here is privileged. It confines itself and then execs the
// command, so the command inherits everything:
//
//   - no_new_privs, then Landlock: the write rights are handled and only
//     granted beneath -write (with -cleanup only the right to delete) and
//     on a few device nodes; reads stay open. From ABI 6 signals and
//     abstract Unix sockets are scoped to the command's own domain.
//   - a seccomp filter (seccompFilter), installed for all threads.
//   - with -net none and -isolation namespace, a second stage first: a
//     user namespace that maps only the sandbox uid and gid and a network
//     namespace whose loopback the second stage brings up with an ambient
//     CAP_NET_ADMIN, which it drops before confining itself as above.
//     A multithreaded Go process cannot unshare a user namespace, hence
//     the clone; the first stage waits and passes the exit status on.
//
// The launcher makes no session or process group of its own, so the run
// tool's group kill still reaches every process. Anything that cannot be
// applied stops the command (exit 126), except a kernel without Landlock,
// which -report shows.
func SandboxExec(args []string) int {
	// Landlock and the capability drop act on the calling thread only, and
	// execve keeps the calling thread's state: everything up to the exec
	// has to run on this one thread.
	runtime.LockOSThread()
	o, err := parseSandboxExec(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "oas-sandbox-exec:", err)
		return launchFailed
	}
	code, err := o.launch()
	if err != nil {
		fmt.Fprintln(os.Stderr, "oas-sandbox-exec: the command was not run because it could not be confined:", err)
		return launchFailed
	}
	return code
}

type sandboxExecOptions struct {
	net       Network
	isolation Isolation
	writes    []string
	cleanup   bool
	report    bool
	stage2    bool
	argv      []string
	raw       []string
}

func parseSandboxExec(args []string) (*sandboxExecOptions, error) {
	o := &sandboxExecOptions{raw: args}
	fs := flag.NewFlagSet(SandboxExecCommand, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	net := fs.String("net", "", "host or none")
	iso := fs.String("isolation", "", "namespace or seccomp")
	fs.Func("write", "a directory commands may write beneath (repeatable)", func(s string) error {
		o.writes = append(o.writes, s)
		return nil
	})
	fs.BoolVar(&o.cleanup, "cleanup", false, "only allow deleting beneath -write (the disk guard's cleanup mode)")
	fs.BoolVar(&o.report, "report", false, "print the confinement before running the command")
	fs.BoolVar(&o.stage2, "stage2", false, "internal: the stage inside the new namespaces")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	o.net, o.isolation, o.argv = Network(*net), Isolation(*iso), fs.Args()
	switch {
	case o.net != NetworkHost && o.net != NetworkNone:
		return nil, fmt.Errorf("-net must be %s or %s", NetworkHost, NetworkNone)
	case o.isolation != IsolationNamespace && o.isolation != IsolationSeccomp:
		return nil, fmt.Errorf("-isolation must be %s or %s", IsolationNamespace, IsolationSeccomp)
	case len(o.writes) == 0:
		return nil, errors.New("-write is required")
	case len(o.argv) == 0:
		return nil, errors.New("no command after --")
	case o.stage2 && (o.net != NetworkNone || o.isolation != IsolationNamespace):
		return nil, errors.New("-stage2 is only for -net none -isolation namespace")
	}
	return o, nil
}

func (o *sandboxExecOptions) launch() (int, error) {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return 0, fmt.Errorf("no_new_privs: %w", err)
	}
	namespaced := o.net == NetworkNone && o.isolation == IsolationNamespace
	if namespaced && !o.stage2 {
		return o.startStage2()
	}
	if o.stage2 {
		if err := loopbackUp(); err != nil {
			return 0, err
		}
		if err := dropCapabilities(); err != nil {
			return 0, err
		}
	}
	abi, scoped, err := applyLandlock(o.writes, o.cleanup)
	if err != nil {
		return 0, err
	}
	denyInet := o.net == NetworkNone && o.isolation == IsolationSeccomp
	if err := installSeccomp(denyInet); err != nil {
		return 0, err
	}
	path, err := exec.LookPath(o.argv[0])
	if err != nil {
		return 0, err
	}
	if o.report {
		fmt.Println(formatReport(o.isolation, abi, scoped))
	}
	return 0, syscall.Exec(path, o.argv, os.Environ())
}

// startStage2 runs the launcher again in a new user and network namespace
// and waits for it. It stays in the command's process group (no Setpgid,
// no Setsid), so a group kill takes both stages.
func (o *sandboxExecOptions) startStage2() (int, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	uid, gid := os.Getuid(), os.Getgid()
	cmd := exec.Command(exe, append([]string{SandboxExecCommand, "-stage2"}, o.raw...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = os.Environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
		// An unprivileged writer may only map its own ids, and only after
		// denying setgroups.
		UidMappings:                []syscall.SysProcIDMap{{ContainerID: uid, HostID: uid, Size: 1}},
		GidMappings:                []syscall.SysProcIDMap{{ContainerID: gid, HostID: gid, Size: 1}},
		GidMappingsEnableSetgroups: false,
		// A non-root uid loses every capability at exec unless it is
		// ambient; the second stage needs CAP_NET_ADMIN (in its own user
		// namespace only) to bring loopback up, then drops it.
		AmbientCaps: []uintptr{unix.CAP_NET_ADMIN},
	}
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("network namespace: %w", err)
	}
	// From here on the confined command runs as this same uid. Not
	// dumpable, this stage's memory cannot be opened through
	// /proc/<pid>/mem by it (ptrace and process_vm_writev are already
	// denied by its filter). It cannot be set before Start: the child
	// would inherit it, and its uid_map would then belong to root.
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return 0, fmt.Errorf("PR_SET_DUMPABLE: %w", err)
	}
	_ = cmd.Wait()
	ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ok {
		return launchFailed, nil
	}
	if ws.Signaled() {
		dieFromSignal(ws.Signal())
		return 128 + int(ws.Signal()), nil
	}
	return ws.ExitStatus(), nil
}

// kernelSigaction is struct sigaction as rt_sigaction takes it on amd64
// and arm64 (both have sa_restorer).
type kernelSigaction struct {
	handler  uintptr
	flags    uint64
	restorer uintptr
	mask     uint64
}

// dieFromSignal ends this process with sig, so the run tool sees the same
// death as without the second stage. The Go runtime handles most signals
// itself (and prints a goroutine dump for some), so the default action is
// restored with a raw rt_sigaction first. No core file: the working copy
// is the current directory.
func dieFromSignal(sig syscall.Signal) {
	_ = unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{})
	sa := kernelSigaction{} // SIG_DFL
	_, _, _ = unix.RawSyscall6(unix.SYS_RT_SIGACTION, uintptr(sig), uintptr(unsafe.Pointer(&sa)), 0, 8, 0, 0)
	set := uint64(1) << (uint(sig) - 1)
	_, _, _ = unix.RawSyscall6(unix.SYS_RT_SIGPROCMASK, unix.SIG_UNBLOCK, uintptr(unsafe.Pointer(&set)), 0, 8, 0, 0)
	_ = unix.Tgkill(unix.Getpid(), unix.Gettid(), sig)
}

// loopbackUp brings lo up in the new network namespace; a fresh namespace
// has it down, and tests that listen on localhost need it.
func loopbackUp() error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("loopback: %w", err)
	}
	defer func() { _ = unix.Close(fd) }()
	ifr, err := unix.NewIfreq("lo")
	if err != nil {
		return fmt.Errorf("loopback: %w", err)
	}
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFFLAGS, ifr); err != nil {
		return fmt.Errorf("loopback: %w", err)
	}
	ifr.SetUint16(ifr.Uint16() | unix.IFF_UP)
	if err := unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, ifr); err != nil {
		return fmt.Errorf("bring loopback up: %w", err)
	}
	return nil
}

// dropCapabilities clears every capability set of this thread, ambient
// included, and checks that nothing is left. Only this thread matters:
// it is the one that execs.
func dropCapabilities() error {
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capset(&hdr, &data[0]); err != nil {
		return fmt.Errorf("drop capabilities: %w", err)
	}
	if err := unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0); err != nil {
		return fmt.Errorf("clear ambient capabilities: %w", err)
	}
	if err := unix.Capget(&hdr, &data[0]); err != nil {
		return fmt.Errorf("read capabilities: %w", err)
	}
	for _, d := range data {
		if d.Effective|d.Permitted|d.Inheritable != 0 {
			return errors.New("capabilities are left after dropping them")
		}
	}
	return nil
}
