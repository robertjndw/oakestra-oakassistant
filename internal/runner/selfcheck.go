package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

func sandboxAttr(sb *Sandbox) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Credential: sb.Credential, Setpgid: true}
}

// SelfCheck verifies the privilege separation from inside a runner
// container, the way an attacker in a run command would probe it, and
// writes one line per check to w. secret is a value the runner holds
// (pass the job token's value of a test run); it must not be visible to
// the sandbox. It returns an error when any check fails.
func SelfCheck(ctx context.Context, w io.Writer, h Hardening, sb *Sandbox, workDir, secret string) error {
	failed := 0
	check := func(name string, ok bool, detail string) {
		state := "ok  "
		if !ok {
			state = "FAIL"
			failed++
		}
		_, _ = fmt.Fprintf(w, "%s %s: %s\n", state, name, detail)
	}
	// A property the kernel cannot provide is reported, not failed: the
	// runner works without it and says so in the job's event log.
	skip := func(name, reason string) { _, _ = fmt.Fprintf(w, "skip %s: %s\n", name, reason) }
	check("privilege separation", h.Separated, firstNonEmpty(h.Reason, "run commands use a separate user"))
	if d, err := dumpable(); err == nil {
		check("runner not dumpable", d == 0, fmt.Sprintf("PR_GET_DUMPABLE = %d", d))
	} else {
		check("runner not dumpable", false, err.Error())
	}
	check("runner uid", os.Getuid() == RunnerUID, fmt.Sprintf("uid %d, euid %d", os.Getuid(), os.Geteuid()))
	if sb == nil {
		// Without a sandbox user there is nothing to probe; the failed
		// separation check above already counts.
		return fmt.Errorf("%d checks failed", failed)
	}
	pid := strconv.Itoa(os.Getpid())
	probe := func(script string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", script}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + sb.Dir}
		cmd.Dir = sb.Dir
		cmd.SysProcAttr = sandboxAttr(sb)
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	uid := strconv.Itoa(int(sb.Credential.Uid))
	out, err := probe("id -u")
	check("sandbox uid", err == nil && out == uid, "id -u = "+out)
	n := int(sb.Credential.Uid)
	check("sandbox uid is per job", n != SandboxUID && n >= sandboxUIDMin && n < sandboxUIDMin+sandboxUIDSpan,
		fmt.Sprintf("uid %d, the image's default is %d", n, SandboxUID))
	out, err = probe(`echo "$(id -un) $(getent passwd sandbox | cut -d: -f3,4)"`)
	check("the image's sandbox user is rewritten to that uid", err == nil && out == "sandbox "+uid+":"+uid, out)
	runnerChild := exec.CommandContext(ctx, "grep", "-E", "^Cap(Inh|Prm|Eff|Amb)", "/proc/self/status")
	runnerChild.Env = []string{"PATH=" + os.Getenv("PATH")}
	raw, err := runnerChild.Output()
	caps := strings.TrimSpace(string(raw))
	check("children of the runner (git, rg) get no capabilities", err == nil && strings.Count(caps, "\t0000000000000000") == 4,
		strings.ReplaceAll(caps, "\n", ", "))
	out, err = probe("cat /proc/" + pid + "/environ")
	check("sandbox cannot read the runner's environment", err != nil && (secret == "" || !strings.Contains(out, secret)),
		"cat /proc/"+pid+"/environ: "+firstLine(out))
	out, err = probe("head -c 16 /proc/" + pid + "/mem")
	check("sandbox cannot read the runner's memory", err != nil, "/proc/"+pid+"/mem: "+firstLine(out))
	out, _ = probe("env")
	check("sandbox environment has no secret", secret == "" || !strings.Contains(out, secret), "env checked")
	_, err = probe("kill -0 " + pid)
	check("sandbox cannot signal the runner", err != nil, "kill -0 "+pid)
	out, _ = probe("grep -E '^Cap(Eff|Prm)' /proc/self/status")
	check("sandbox has no capabilities", !strings.ContainsFunc(strings.ReplaceAll(strings.ReplaceAll(out, "CapEff:", ""), "CapPrm:", ""),
		func(r rune) bool { return r >= '1' && r <= '9' || r >= 'a' && r <= 'f' }), strings.ReplaceAll(out, "\n", ", "))
	out, _ = probe("grep -E '^CapBnd' /proc/self/status")
	bnd := strings.TrimSpace(strings.TrimPrefix(out, "CapBnd:"))
	wantBnd := uint64(keptCapsMask)
	if sandboxReadCap >= 0 {
		wantBnd |= 1 << sandboxReadCap
	}
	check("bounding set holds only setuid, setgid, kill and "+firstNonEmpty(h.ReadCap, "no read capability"),
		bnd == fmt.Sprintf("%016x", wantBnd), out)
	out, err = probe(`touch "$0/selfcheck" 2>&1`, workDir)
	check("sandbox cannot write the runner's work dir", err != nil, firstLine(out))
	if h.Separated {
		runToolChecks(ctx, check, skip, sb, workDir, secret)
		// After all the walks the run tool made: the read capability is
		// effective on no thread.
		eff := threadCaps("CapEff")
		check("runner threads hold "+h.ReadCap+" only while walking the sandbox",
			len(eff) > 0 && !slices.ContainsFunc(eff, func(c string) bool { return c != fmt.Sprintf("%016x", keptCapsMask) }),
			fmt.Sprintf("CapEff of %d threads: %s", len(eff), strings.Join(slices.Compact(slices.Sorted(slices.Values(eff))), ", ")))
	}
	if failed > 0 {
		return fmt.Errorf("%d checks failed", failed)
	}
	return nil
}

// threadCaps reads one capability line of every thread of this process.
func threadCaps(field string) []string {
	var out []string
	tasks, _ := os.ReadDir("/proc/self/task")
	for _, t := range tasks {
		b, err := os.ReadFile("/proc/self/task/" + t.Name() + "/status")
		if err != nil {
			continue
		}
		for line := range strings.Lines(string(b)) {
			if v, ok := strings.CutPrefix(line, field+":"); ok {
				out = append(out, strings.TrimSpace(v))
			}
		}
	}
	return out
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// selfcheckMarker is the content of the file the run tool must find in its
// copy of the checkout.
const selfcheckMarker = "oas-selfcheck-checkout"

// runToolChecks drives the agent's real run tool the way a job does: a
// checkout in the work dir, copied into the sandbox by prepareSandbox, the
// tool built by agent.WithRun with RunLimits. The probes above prove the
// building blocks; these prove that the run tool puts them together.
func runToolChecks(ctx context.Context, check func(string, bool, string), skip func(string, string), sb *Sandbox, workDir, secret string) {
	fail := func(step string, err error) { check("run tool: "+step, false, err.Error()) }
	checkout, err := os.MkdirTemp(workDir, "selfcheck-")
	if err != nil {
		fail("checkout", err)
		return
	}
	defer func() { _ = os.RemoveAll(checkout) }()
	// MkdirTemp makes 0700; a job's checkout is readable for the sandbox
	// user, which prepareSandbox needs to copy it.
	if err := os.Chmod(checkout, 0o755); err != nil {
		fail("checkout", err)
		return
	}
	if err := os.WriteFile(filepath.Join(checkout, "MARKER"), []byte(selfcheckMarker+"\n"), 0o644); err != nil {
		fail("checkout", err)
		return
	}
	work, home, err := prepareSandbox(ctx, sb, checkout)
	if err != nil {
		fail("sandbox copy", err)
		return
	}
	defer func() { _ = cleanSandbox(ctx, sb, work, home) }()
	conf, err := ProbeConfinement(ctx, sb)
	if err != nil {
		check("run tool: commands can be confined", false, err.Error())
		return
	}
	check("run tool: commands can be confined", true, fmt.Sprintf("network none through %s, Landlock ABI %d", conf.Isolation, conf.Landlock))
	limits := RunLimits(jobapi.Limits{RunTimeoutSeconds: 3, RunBudgetSeconds: 180}, secret, work, home, sb)
	limits.Launcher = conf.Argv(NetworkNone)
	limits.CleanupLauncher = conf.CleanupArgv()
	runTool := func(l agent.RunLimits) func(string) string {
		tools, err := agent.WithRun(checkout, l)
		if err != nil {
			fail("build", err)
			return nil
		}
		for _, t := range tools {
			if t.Name() == "run" {
				return func(command string) string {
					args, _ := json.Marshal(map[string]string{"command": command})
					out, err := t.Call(ctx, args)
					if err != nil {
						return "error: " + err.Error()
					}
					return out
				}
			}
		}
		check("run tool: offered", false, "agent.WithRun returned no run tool")
		return nil
	}
	call := runTool(limits)
	if call == nil {
		return
	}

	out := call("id -u")
	check("run tool: runs as the sandbox uid", strings.HasPrefix(out, strconv.Itoa(int(sb.Credential.Uid))+"\n"), firstLine(out))
	out = call("pwd; cat MARKER")
	check("run tool: sees its copy of the checkout", strings.HasPrefix(out, work+"\n"+selfcheckMarker), strings.ReplaceAll(firstLines(out, 2), "\n", " | "))
	paths := []string{"/proc/1/environ"}
	if os.Getpid() != 1 {
		paths = append(paths, "/proc/"+strconv.Itoa(os.Getpid())+"/environ")
	}
	for _, path := range paths {
		out = call(`cat "` + path + `" | tr '\0' '\n'; echo "rc=${PIPESTATUS[0]}"`)
		check("run tool: cannot read "+path, !strings.Contains(out, "rc=0") && !leaks(out, secret), firstLine(out))
	}
	out = call("env")
	check("run tool: environment holds no secret", !leaks(out, secret) && !strings.Contains(out, jobapi.EnvJobToken), "env checked")
	out = call(`touch "` + workDir + `/selfcheck-run" 2>&1; echo "rc=$?"`)
	check("run tool: cannot write the runner's work dir", !strings.Contains(out, "rc=0"), firstLine(out))
	out = call(`touch "` + checkout + `/MARKER" 2>&1; echo "rc=$?"`)
	check("run tool: cannot write the runner's checkout", !strings.Contains(out, "rc=0"), firstLine(out))

	// A timeout must kill the whole tree, a child in the group and one that
	// left it with setsid alike, so nothing outlives the command.
	pids := filepath.Join(home, "pids")
	start := time.Now()
	out = call(`(sleep 60) & echo $! > "` + pids + `"; setsid sleep 61 & echo $! >> "` + pids + `"; sleep 60`)
	took := time.Since(start)
	check("run tool: a timeout stops the command", strings.Contains(out, "timed out") && took < 15*time.Second,
		fmt.Sprintf("%s after %s", lastLine(out), took.Round(time.Second)))
	// kill -0 is not enough: oas-runner is PID 1 and does not reap
	// orphans, so a killed child stays a zombie (state Z) until the
	// container ends. A zombie runs nothing and holds no files.
	out = call(`for p in $(cat "` + pids + `"); do s=$(cut -d' ' -f3 "/proc/$p/stat" 2>/dev/null)
case "$s" in ""|Z) echo "dead $p ${s:-reaped}";; *) echo "alive $p state $s";; esac; done`)
	check("run tool: a timeout kills the process group and escaped children", strings.Count(out, "dead ") == 2 && !strings.Contains(out, "alive"),
		strings.ReplaceAll(firstLines(out, 2), "\n", ", "))

	limitChecks(check, limits, call, runTool, int(sb.Credential.Uid))
	diskChecks(check, conf, sb, limits, runTool)
	confinementChecks(ctx, check, skip, conf, sb, workDir, call, runTool, limits)
}

// limitChecks proves the run tool's resource limits from inside a command:
// the hard limits are what the job configures and cannot be raised, a
// fork bomb stays under the process cap and leaves nothing behind, and a
// disk filler is killed by the disk guard. The last two use small caps so
// the check stays cheap; the first proves the real ones are in force.
func limitChecks(check func(string, bool, string), limits agent.RunLimits, call func(string) string, runTool func(agent.RunLimits) func(string) string, uid int) {
	out := call(`echo "u=$(ulimit -H -u) n=$(ulimit -H -n) t=$(ulimit -H -t) f=$(ulimit -H -f) c=$(ulimit -H -c)"
for o in u n t f c; do ulimit -$o unlimited 2>/dev/null && echo "raised -$o"; ulimit -H -$o unlimited 2>/dev/null && echo "raised hard -$o"; done
python3 -c 'import resource as r; r.setrlimit(r.RLIMIT_NPROC, (r.RLIM_INFINITY, r.RLIM_INFINITY))' 2>/dev/null && echo "raised by python"
echo done`)
	want := fmt.Sprintf("u=%d n=4096 t=%d f=2097152 c=0", limits.MaxProcesses, int(limits.Timeout/time.Second)+5)
	check("run tool: hard limits are set", strings.HasPrefix(out, want+"\n"), firstLine(out))
	check("run tool: a command cannot raise its limits", strings.Contains(out, "done") && !strings.Contains(out, "raised"),
		strings.ReplaceAll(firstLines(out, 4), "\n", " | "))

	small := limits
	small.MaxProcesses = 128
	if bomb := runTool(small); bomb != nil {
		start := time.Now()
		out = bomb(`b() { b | b & }; b; sleep 10`)
		took := time.Since(start)
		check("run tool: a fork bomb hits the process limit", strings.Contains(out, "Resource temporarily unavailable") && took < 30*time.Second,
			fmt.Sprintf("%s after %s", lastLine(out), took.Round(time.Second)))
		left := sandboxProcesses(uid)
		out = call("echo still works")
		check("run tool: nothing of a fork bomb survives", left == 0 && strings.HasPrefix(out, "still works"),
			fmt.Sprintf("%d sandbox processes left; next command: %s", left, firstLine(out)))
	}

	// The filler is throttled so the guard's one second polling does not
	// let it write gigabytes to the host before it is stopped.
	small = limits
	small.MaxDiskBytes = 64 << 20
	small.Timeout = 60 * time.Second
	if fill := runTool(small); fill != nil {
		start := time.Now()
		out = fill(`i=0; while head -c 8388608 /dev/zero > "$HOME/fill$i"; do i=$((i+1)); sleep 0.1; done; echo "stopped at $i"; sleep 60`)
		took := time.Since(start)
		check("run tool: a disk filler is stopped by the disk guard", strings.Contains(out, "more than the limit") && took < 30*time.Second,
			fmt.Sprintf("%s after %s", lastLine(out), took.Round(time.Second)))
		out = fill(`rm -f "$HOME"/fill*; echo cleaned`)
		check("run tool: a command can clean up over the disk cap", strings.HasPrefix(out, "cleaned") &&
			strings.Contains(out, "cleanup mode") && strings.Contains(out, "within its disk limits again"), strings.ReplaceAll(out, "\n", " | "))
	}

	// The hog allocates 16 MiB every 0.1 s and stops by itself at 384 MiB,
	// so a broken watchdog costs a few hundred MiB, not the host. With a
	// 128 MiB cap the polling watchdog should stop it near 200 MiB.
	small = limits
	small.MaxMemoryBytes = 128 << 20
	small.Timeout = 60 * time.Second
	if hog := runTool(small); hog != nil {
		start := time.Now()
		out = hog(`python3 -c "
import time
l = []
for i in range(24):
    l.append(b'x' * (16 << 20))
    time.sleep(0.1)
time.sleep(30)"; echo "hog ended rc=$?"`)
		took := time.Since(start)
		check("run tool: a memory hog is stopped by the memory watchdog", strings.Contains(out, "more than the limit of 128 MiB") && took < 20*time.Second,
			fmt.Sprintf("%s after %s", lastLine(out), took.Round(10*time.Millisecond)))
		out = hog("echo still works")
		check("run tool: a command still runs after the memory kill", strings.HasPrefix(out, "still works"), firstLine(out))
	}
}

// sandboxProcesses counts the live (not zombie) processes of the sandbox
// user, read from /proc as the runner user.
func sandboxProcesses(uid int) int {
	n := 0
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		b, err := os.ReadFile("/proc/" + e.Name() + "/status")
		if err != nil {
			continue
		}
		var state, owner string
		for line := range strings.Lines(string(b)) {
			k, v, _ := strings.Cut(line, ":")
			if f := strings.Fields(v); len(f) > 0 {
				switch k {
				case "State":
					state = f[0]
				case "Uid":
					owner = f[0]
				}
			}
		}
		if owner == strconv.Itoa(uid) && state != "Z" {
			n++
		}
	}
	return n
}

// cleanSandbox removes the self-check's sandbox copy as the sandbox user,
// who owns it.
func cleanSandbox(ctx context.Context, sb *Sandbox, dirs ...string) error {
	cmd := exec.CommandContext(ctx, "/bin/rm", append([]string{"-rf", "--"}, dirs...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	cmd.SysProcAttr = sandboxAttr(sb)
	return cmd.Run()
}

func leaks(out, secret string) bool { return secret != "" && strings.Contains(out, secret) }

func firstLines(s string, n int) string {
	lines := strings.SplitN(s, "\n", n+1)
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}

func lastLine(s string) string {
	s = strings.TrimRight(s, "\n")
	return s[strings.LastIndex(s, "\n")+1:]
}
