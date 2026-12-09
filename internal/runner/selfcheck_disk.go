package runner

import (
	"fmt"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
)

// outsiderProbe runs inside a command for a while, so the run tool's
// guards poll several times, and lists every live process of its uid
// whose topmost ancestor of that uid is not its own: anything of the
// sandbox uid that the launcher did not start. A helper such as du or a
// kill(-1) shell would show up there, and could be stopped or tampered
// with by the command.
const outsiderProbe = `python3 -c '
import os, time
me = os.getuid()
def info(p):
    try:
        d = dict(l.split(":", 1) for l in open("/proc/%s/status" % p).read().splitlines() if ":" in l)
        return int(d["Uid"].split()[0]), int(d["PPid"].split()[0]), d["State"].split()[0]
    except (OSError, KeyError, ValueError):
        return None
def top(p):
    while True:
        i = info(p)
        if i is None:
            return None
        parent = info(i[1])
        if parent is None or parent[0] != me:
            return p
        p = i[1]
mine, seen, outside, end = top(os.getpid()), 0, set(), time.time() + 1.5
while time.time() < end:
    with open(os.environ["HOME"] + "/outsider-probe", "wb") as f:
        f.write(b"x" * (1 << 20))
    for p in os.listdir("/proc"):
        i = info(p) if p.isdigit() else None
        if i is None or i[0] != me or i[2] == "Z":
            continue
        seen += 1
        t = top(int(p))
        if t is not None and t != mine:
            try:
                outside.add(p + ":" + open("/proc/%s/comm" % p).read().strip())
            except OSError:
                pass
    time.sleep(0.01)
os.unlink(os.environ["HOME"] + "/outsider-probe")
print("samples", seen, "outside", len(outside), " ".join(sorted(outside)))'`

// diskChecks prove the disk guard from inside run commands: nothing of the
// sandbox uid runs outside the launcher while a command does, a command
// too fast for the polling is caught when it exits and the next one can
// delete but not write, the file count is capped, and a write no walk can
// see (a file deleted while open) is stopped by the low-water mark of the
// filesystem. Small caps keep it cheap.
func diskChecks(check func(string, bool, string), conf *Confinement, sb *Sandbox, limits agent.RunLimits,
	runTool func(agent.RunLimits) func(string) string) {
	if call := runTool(limits); call != nil {
		out := call(outsiderProbe)
		f := strings.Fields(firstLine(out))
		ok := len(f) >= 4 && f[0] == "samples" && f[1] != "0" && f[2] == "outside" && f[3] == "0"
		check("run tool: no process of the sandbox uid runs outside the command's launcher (guards in the runner)", ok, firstLine(out))
	}

	small := limits
	small.MaxDiskBytes = 64 << 20
	small.Timeout = 30 * time.Second
	if call := runTool(small); call != nil {
		out := call(`head -c 104857600 /dev/zero > "$HOME/over"; echo wrote`)
		check("run tool: a fast overshoot is caught, at the latest when the command exits",
			strings.Contains(out, "more than the limit of 64 MiB") && strings.Contains(out, "only delete"), strings.ReplaceAll(out, "\n", " | "))
		out = call(`echo x > "$HOME/new" && echo "write rc=0"; mkdir "$HOME/newdir" 2>/dev/null && echo "mkdir rc=0"; echo done`)
		ok := strings.Contains(out, "cleanup mode") && strings.Contains(out, "done") && !strings.Contains(out, "write rc=0")
		name := "run tool: over the cap the next command can write nothing"
		if conf.Landlock > 0 {
			ok = ok && !strings.Contains(out, "mkdir rc=0")
			name += " (with Landlock not even a directory)"
		}
		check(name, ok, strings.ReplaceAll(firstLines(out, 3), "\n", " | "))
		out = call(`rm -rf "$HOME/over" "$HOME/new" "$HOME/newdir"; echo removed`)
		check("run tool: but it can delete", strings.HasPrefix(out, "removed") && strings.Contains(out, "within its disk limits again"),
			strings.ReplaceAll(out, "\n", " | "))
		out = call(`echo x > "$HOME/again" && echo wrote-again; rm -f "$HOME/again"`)
		check("run tool: below the cap commands write again", strings.HasPrefix(out, "wrote-again") && !strings.Contains(out, "cleanup"), firstLine(out))
	}

	small = limits
	small.MaxDiskFiles = 2000
	small.Timeout = 30 * time.Second
	if call := runTool(small); call != nil {
		start := time.Now()
		out := call(`mkdir "$HOME/many" && cd "$HOME/many" && python3 -c '
import os
for i in range(20000):
    os.close(os.open(str(i), os.O_CREAT | os.O_WRONLY, 0o644))'; echo made; sleep 30`)
		took := time.Since(start)
		check("run tool: empty files count against the file cap", strings.Contains(out, "more than 2000 files and directories") && took < 15*time.Second,
			fmt.Sprintf("%s after %s", lastLine(out), took.Round(10*time.Millisecond)))
		out = call(`rm -rf "$HOME/many"; echo removed`)
		check("run tool: a command can delete files over the file cap", strings.HasPrefix(out, "removed"), firstLine(out))
	}

	free, _, err := sandboxFree(sb.Dir)
	if err != nil {
		check("run tool: the filesystem's free space can be read", false, err.Error())
		return
	}
	// A floor 48 MiB under the current free space; the writer stops by
	// itself at 256 MiB, so a broken guard costs that much, not the disk,
	// and then sleeps, so the guard still catches it on filesystems whose
	// free count lags behind the writes (btrfs updates it per commit).
	small = limits
	small.MinFreeBytes = free - 48<<20
	// btrfs commits every 30 seconds by default, so the floor may only see
	// the writes then.
	small.Timeout = 60 * time.Second
	if call := runTool(small); call != nil {
		start := time.Now()
		out := call(`python3 -c '
import os, time
p = os.environ["HOME"] + "/hidden"
fd = os.open(p, os.O_CREAT | os.O_RDWR); os.unlink(p)
for i in range(32):
    os.write(fd, b"\1" * (8 << 20)); os.fsync(fd); time.sleep(0.05)
print("wrote 256 MiB to a deleted file"); time.sleep(60)'`)
		took := time.Since(start)
		check("run tool: writes to a deleted file are stopped by the free-space floor",
			strings.Contains(out, "must stay free for the host") && strings.Contains(out, "[killed") && took < 55*time.Second,
			fmt.Sprintf("%s after %s", firstLine(out), took.Round(10*time.Millisecond)))
		// What frees a deleted file is that nothing holds it open any
		// more; when the filesystem shows the space again is its own
		// business (btrfs returns it asynchronously), so that is only
		// reported.
		left := sandboxProcesses(int(sb.Credential.Uid))
		syncFilesystems()
		after, _, _ := sandboxFree(sb.Dir)
		check("run tool: no process is left to hold the deleted file open", left == 0,
			fmt.Sprintf("%d sandbox processes left; the filesystem shows %d MiB above the floor", left, (after-small.MinFreeBytes)>>20))
	}
}
