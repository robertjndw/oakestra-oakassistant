package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
)

// confinementChecks prove the launcher's confinement from inside run
// commands: the network, the filesystem write rules and the seccomp
// filter. call runs with NetworkNone, the way the model's commands do.
func confinementChecks(ctx context.Context, check func(string, bool, string), skip func(string, string), conf *Confinement,
	sb *Sandbox, workDir string, call func(string) string, runTool func(agent.RunLimits) func(string) string, limits agent.RunLimits) {
	check("confinement: network mode", true, conf.Describe())

	// A numeric address, so a missing resolver cannot make this pass.
	connect := `timeout 10 bash -c 'exec 3<>/dev/tcp/1.1.1.1/443' 2>&1; echo "rc=$?"`
	out := call(connect)
	check("confinement: no connection to a public address", strings.Contains(out, "rc=") && !strings.Contains(out, "rc=0"), firstLine(out))
	host := limits
	host.Launcher = conf.Argv(NetworkHost)
	if hostCall := runTool(host); hostCall != nil {
		out = hostCall(connect)
		// Informational: the setup step's network is the container's,
		// which may itself have no route out.
		skip("confinement: the setup step's network (host)", "the same connect gives "+strings.ReplaceAll(firstLines(out, 2), "\n", " "))
	}

	loopback := `python3 -c '
import socket, threading
s = socket.socket(); s.bind(("127.0.0.1", 0)); s.listen(1)
threading.Thread(target=lambda: s.accept()[0].sendall(b"pong")).start()
c = socket.create_connection(s.getsockname(), timeout=5); print("got", c.recv(4).decode())' 2>&1 | tail -n 1`
	out = call(loopback)
	if conf.Loopback() {
		check("confinement: loopback works", strings.HasPrefix(out, "got pong"), firstLine(out))
	} else {
		check("confinement: loopback is refused too in the seccomp fallback", !strings.HasPrefix(out, "got pong"), firstLine(out))
		skip("confinement: loopback works", "this host blocks user namespaces, so network none denies Internet sockets instead")
	}

	out = call(`python3 -c '
import socket
for name in ("AF_ALG", "AF_PACKET", "AF_VSOCK"):
    try:
        socket.socket(getattr(socket, name), socket.SOCK_SEQPACKET if name == "AF_ALG" else socket.SOCK_DGRAM).close()
        print(name, "allowed")
    except OSError as e:
        print(name, "refused:", e.strerror)' 2>&1`)
	check("confinement: AF_ALG, AF_PACKET and AF_VSOCK sockets are refused",
		strings.Count(out, "refused: Operation not permitted") == 3, strings.ReplaceAll(firstLines(out, 3), "\n", ", "))

	out = call(`python3 -c '
import ctypes, os
libc = ctypes.CDLL(None, use_errno=True)
r = libc.ptrace(0, 0, 0, 0)
print("ptrace(TRACEME)", r, os.strerror(ctypes.get_errno()))' 2>&1`)
	check("confinement: ptrace is denied", strings.Contains(out, "-1 Operation not permitted"), firstLine(out))

	out = call(`python3 -c '
import ctypes, os, platform
libc = ctypes.CDLL(None, use_errno=True)
try:
    os.unshare(os.CLONE_NEWUSER); print("unshare allowed")
except OSError as e:
    print("unshare refused:", e.strerror)
nr = {"x86_64": 56, "aarch64": 220}[platform.machine()]
r = libc.syscall(nr, 0x10000000 | 17, 0, 0, 0, 0)
if r == 0:
    os._exit(0)
print("clone(CLONE_NEWUSER)", "allowed" if r > 0 else "refused: " + os.strerror(ctypes.get_errno()))' 2>&1; unshare -Ur true 2>&1; echo "unshare(1) rc=$?"`)
	check("confinement: a command cannot create a user namespace",
		strings.Count(out, "refused: Operation not permitted") == 2 && !strings.Contains(out, "rc=0"),
		strings.ReplaceAll(firstLines(out, 3), "\n", ", "))

	out = call(`f=/dev/shm/oas-selfcheck-$$; echo x > "$f" && rm -f "$f"; echo "rc=$?"`)
	check("confinement: /dev/shm is writable", strings.Contains(out, "rc=0"), firstLine(out))

	out = call(`f=/tmp/oas-selfcheck-$$; if echo x > "$f" 2>/dev/null; then readlink -f "$f"; rm -f "$f"; else echo refused; fi`)
	sandboxDir, _ := filepath.EvalSymlinks(sb.Dir)
	check("confinement: /tmp writes land in the sandbox directory or are refused",
		strings.HasPrefix(out, sandboxDir+"/") || strings.HasPrefix(out, "refused"), firstLine(out))

	landlockChecks(ctx, check, skip, conf, sb, workDir, call)
	scopeChecks(ctx, check, skip, conf, sb, call)
}

// scopeChecks prove that a command cannot reach processes of its own uid
// outside its confinement: a stand-in for a helper the runner might start
// as the sandbox user, and the launcher's first stage (namespace mode).
// prlimit on another pid is refused by seccomp everywhere; signals only by
// Landlock's scopes, from ABI 6. A command must still be able to signal
// its own children. The stand-in is reaped with the rest after the
// command, which also proves the reaping covers processes the command did
// not start.
func scopeChecks(ctx context.Context, check func(string, bool, string), skip func(string, string), conf *Confinement,
	sb *Sandbox, call func(string) string) {
	victim := exec.CommandContext(ctx, "sleep", "30")
	victim.Env = []string{"PATH=" + os.Getenv("PATH")}
	victim.Dir = sb.Dir
	victim.SysProcAttr = sandboxAttr(sb)
	if err := victim.Start(); err != nil {
		check("confinement: start a same-uid process outside the sandbox", false, err.Error())
		return
	}
	// The run tool's reap may already have collected it; the error says so.
	defer func() { _ = victim.Process.Kill(); _ = victim.Wait() }()
	pid := strconv.Itoa(victim.Process.Pid)
	out := call(`V=` + pid + `
kill -0 $V 2>/dev/null && echo "outsider: signal allowed" || echo "outsider: signal refused"
L=$$; me=$(id -u)
while :; do P=$(awk '/^PPid:/{print $2}' /proc/$L/status); [ "$(awk '/^Uid:/{print $2}' /proc/$P/status 2>/dev/null)" = "$me" ] || break; L=$P; done
if [ "$L" = "$$" ]; then echo "first stage: none"; else kill -0 $L 2>/dev/null && echo "first stage: signal allowed" || echo "first stage: signal refused"; fi
python3 -c '
import resource
try:
    resource.prlimit(` + pid + `, resource.RLIMIT_NOFILE, (1, 1)); print("outsider: prlimit allowed")
except OSError as e:
    print("outsider: prlimit refused:", e.strerror)'
sleep 30 & C=$!; kill $C; wait $C; echo "own child: rc=$?"`)
	check("confinement: a command cannot prlimit a same-uid process outside it", strings.Contains(out, "outsider: prlimit refused"),
		lineWith(out, "prlimit"))
	check("confinement: a command can still signal its own children", strings.Contains(out, "own child: rc=143"), lineWith(out, "own child"))
	const name = "confinement: a command cannot signal same-uid processes outside its Landlock domain"
	if !conf.Scoped {
		skip(name, fmt.Sprintf("Landlock ABI %d has no signal scoping (needs ABI %d); the run tool starts no such process while a command runs", conf.Landlock, landlockScopeABI))
		return
	}
	check(name, strings.Contains(out, "outsider: signal refused") && !strings.Contains(out, "first stage: signal allowed"),
		lineWith(out, "outsider: signal")+", "+lineWith(out, "first stage"))
}

func lineWith(s, sub string) string {
	for line := range strings.Lines(s) {
		if strings.Contains(line, sub) {
			return strings.TrimSpace(line)
		}
	}
	return "no line with " + strconv.Quote(sub)
}

// landlockChecks prove that Landlock, not file permissions, stops a write
// outside the sandbox: the check makes a directory the sandbox user may
// write by its permissions, shows that an unconfined process of that user
// can write there, and that a run command cannot.
func landlockChecks(ctx context.Context, check func(string, bool, string), skip func(string, string), conf *Confinement,
	sb *Sandbox, workDir string, call func(string) string) {
	const name = "confinement: a world-writable directory outside the sandbox is not writable"
	if conf.Landlock == 0 {
		skip(name, "the kernel has no Landlock; only file permissions limit writes outside the sandbox")
		return
	}
	dir, err := os.MkdirTemp(workDir, "landlock-")
	if err != nil {
		check(name, false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := os.Chmod(dir, 0o777); err != nil {
		check(name, false, err.Error())
		return
	}
	target := filepath.Join(dir, "unconfined")
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `echo x > "$0"`, target)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	cmd.SysProcAttr = sandboxAttr(sb)
	if err := cmd.Run(); err != nil {
		check(name, false, fmt.Sprintf("the sandbox user cannot write %s even unconfined (%v), so this proves nothing", dir, err))
		return
	}
	out := call(`echo x > "` + filepath.Join(dir, "confined") + `" 2>&1; echo "rc=$?"`)
	check(name, !strings.Contains(out, "rc=0"), fmt.Sprintf("Landlock ABI %d: %s", conf.Landlock, firstLine(out)))
}
