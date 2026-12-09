package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func runTool1(t *testing.T, limits RunLimits) (*runTool, Root) {
	t.Helper()
	dir := t.TempDir()
	r, err := NewRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	tl := newRunTool(r, limits)
	t.Cleanup(func() { _ = tl.Close() })
	return tl, r
}

func TestRunBasics(t *testing.T) {
	tl, r := runTool1(t, RunLimits{})
	tests := []struct {
		name, args string
		want       string
	}{
		{"output and exit code", `{"command":"echo hello; echo oops >&2; exit 3"}`, "[exit code 3"},
		{"stdout and stderr combined", `{"command":"echo hello; echo oops >&2"}`, "oops"},
		{"working dir is the root", `{"command":"pwd -P"}`, r.Dir()},
		{"no output", `{"command":"true"}`, "(no output)"},
		{"timeout as string", `{"command":"echo ok","timeout_sec":"5"}`, "ok"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := tl.Call(t.Context(), []byte(tc.args))
			if err != nil || !strings.Contains(out, tc.want) {
				t.Fatalf("out = %q, err = %v, want %q", out, err, tc.want)
			}
		})
	}
	if _, err := tl.Call(t.Context(), []byte(`{}`)); err == nil {
		t.Fatal("missing command accepted")
	}
}

func TestRunTimeoutKillsProcessTree(t *testing.T) {
	tl, r := runTool1(t, RunLimits{Timeout: 10 * time.Second})
	marker := filepath.Join(r.Dir(), "survivor")
	start := time.Now()
	// The child is a background grandchild; killing only the shell would leave it.
	out, err := tl.Call(t.Context(), []byte(`{"command":"(sleep 3; touch survivor) & sleep 30","timeout_sec":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "timed out after 1s") {
		t.Fatalf("out = %q", out)
	}
	if took := time.Since(start); took > 8*time.Second {
		t.Fatalf("took %s", took)
	}
	time.Sleep(3500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("background process survived the timeout")
	}
}

func TestRunTimeoutIsCappedByLimit(t *testing.T) {
	tl, _ := runTool1(t, RunLimits{Timeout: time.Second})
	out, err := tl.Call(t.Context(), []byte(`{"command":"sleep 20","timeout_sec":600}`))
	if err != nil || !strings.Contains(out, "timed out after 1s") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

func TestRunCancelledByCaller(t *testing.T) {
	tl, _ := runTool1(t, RunLimits{})
	ctx, cancel := contextWithCancel(t)
	cancel()
	if _, err := tl.Call(ctx, []byte(`{"command":"sleep 5"}`)); err == nil {
		t.Fatal("cancelled context did not fail the call")
	}
}

func TestRunOutputCap(t *testing.T) {
	tl, _ := runTool1(t, RunLimits{MaxOutputBytes: 1000})
	out, err := tl.Call(t.Context(), []byte(`{"command":"echo START; seq 1 100000; echo END"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > 1300 {
		t.Fatalf("output is %d bytes", len(out))
	}
	for _, w := range []string{"START", "END", "bytes omitted", "[exit code 0"} {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
}

func TestRunEnvironmentIsScrubbed(t *testing.T) {
	t.Setenv("OAS_JOB_TOKEN", "jobtok-1234567")
	t.Setenv("OPENAI_API_KEY", "sk-env-key-1234")
	t.Setenv("GITHUB_TOKEN", "ghs_abcdef123456")
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAEXAMPLE1234")
	t.Setenv("MY_DATABASE_PASSWORD", "hunter2hunter2")
	t.Setenv("INNOCENT_NAME", "has-the-llm-secret-inside")
	t.Setenv("HARMLESS", "visible-value")
	t.Setenv("HOME", "/definitely/the/real/home")
	tl, _ := runTool1(t, RunLimits{Secrets: []string{"the-llm-secret"}})
	out, err := tl.Call(t.Context(), []byte(`{"command":"env"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"jobtok-1234567", "sk-env-key-1234", "ghs_abcdef123456", "AKIAEXAMPLE1234", "hunter2hunter2", "the-llm-secret", "INNOCENT_NAME", "/definitely/the/real/home"} {
		if strings.Contains(out, leaked) {
			t.Errorf("environment leaks %q", leaked)
		}
	}
	for _, kept := range []string{"HARMLESS=visible-value", "PATH=", "HOME=", "CI=1"} {
		if !strings.Contains(out, kept) {
			t.Errorf("environment lacks %q", kept)
		}
	}
}

func TestRunMasksSecretsInOutput(t *testing.T) {
	tl, _ := runTool1(t, RunLimits{Secrets: []string{"s3cr3t-value"}})
	out, err := tl.Call(t.Context(), []byte(`{"command":"printf 'key=%s\n' s3cr3t-value"}`))
	if err != nil || strings.Contains(out, "s3cr3t-value") || !strings.Contains(out, "key=***") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

func TestRunHomeIsPrivateAndRemoved(t *testing.T) {
	dir := t.TempDir()
	r, _ := NewRoot(dir)
	tl := newRunTool(r, RunLimits{})
	out, err := tl.Call(t.Context(), []byte(`{"command":"echo $HOME"}`))
	if err != nil {
		t.Fatal(err)
	}
	home, _, _ := strings.Cut(out, "\n")
	if _, err := os.Stat(home); err != nil || home == dir {
		t.Fatalf("home %q: %v", home, err)
	}
	_ = tl.Close()
	if _, err := os.Stat(home); err == nil {
		t.Fatal("scratch home not removed")
	}
}

func TestScrubEnvTable(t *testing.T) {
	in := []string{"PATH=/bin", "OAS_X=1", "TERM=xterm", "GIT_ASKPASS=/x", "DB_PASSWORD=p", "LANG=C", "SSH_AUTH_SOCK=/s", "N=contains-sekret-here"}
	got := strings.Join(ScrubEnv(in, []string{"sekret"}), "\n")
	for _, bad := range []string{"OAS_X", "xterm", "ASKPASS", "DB_PASSWORD", "SSH_AUTH_SOCK", "N="} {
		if strings.Contains(got, bad) {
			t.Errorf("kept %q in %q", bad, got)
		}
	}
	for _, good := range []string{"PATH=/bin", "LANG=C", "TERM=dumb", "GIT_TERMINAL_PROMPT=0"} {
		if !strings.Contains(got, good) {
			t.Errorf("lost %q in %q", good, got)
		}
	}
}

func TestRunInSeparateWorkingCopy(t *testing.T) {
	work, home := t.TempDir(), t.TempDir()
	tl, _ := runTool1(t, RunLimits{Dir: work, Home: home})
	out, err := tl.Call(t.Context(), []byte(`{"command":"pwd -P; echo home=$HOME"}`))
	if err != nil {
		t.Fatal(err)
	}
	realWork, _ := filepath.EvalSymlinks(work)
	if !strings.Contains(out, realWork) || !strings.Contains(out, "home="+home) {
		t.Errorf("out = %q, want the working copy %s and home %s", out, realWork, home)
	}
	if !strings.Contains(tl.Description(), "separate working copy") {
		t.Error("the description must tell the model the run tool works elsewhere")
	}
}

func TestWithRunCredentialNeedsOwnDirs(t *testing.T) {
	if _, err := WithRun(t.TempDir(), RunLimits{Credential: &syscall.Credential{Uid: 1, Gid: 1}}); err == nil {
		t.Error("a credential without Dir and Home was accepted")
	}
}

func TestRunBudgetIsSharedByCommands(t *testing.T) {
	tl, _ := runTool1(t, RunLimits{Timeout: 10 * time.Second, Budget: 2 * time.Second})
	out, err := tl.Call(t.Context(), []byte(`{"command":"sleep 20"}`))
	if err != nil || !strings.Contains(out, "timed out after 2s") {
		t.Fatalf("first command: out = %q, err = %v", out, err)
	}
	if _, err := tl.Call(t.Context(), []byte(`{"command":"echo again"}`)); err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("second command after the budget ran out: %v", err)
	}
}

// The limits must be hard: a command that lowers or raises them on its own
// must not get back above what the tool set, or a build script could undo
// them before starting a fork bomb or a runaway process.
func TestRunLimitsCannotBeRaised(t *testing.T) {
	tl, _ := runTool1(t, RunLimits{Timeout: 10 * time.Second})
	out, err := tl.Call(t.Context(), []byte(`{"command":"echo n=$(ulimit -H -n) t=$(ulimit -H -t) c=$(ulimit -H -c); ulimit -n 5000; echo raise_n=$?; ulimit -t unlimited; echo raise_t=$?; ulimit -u unlimited; echo raise_u=$?"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"n=4096 ", "t=15 ", "c=0\n", "raise_n=1", "raise_t=1", "raise_u=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
}

// treeUsage is a DiskUsage over dir for the tests: apparent sizes and
// entries, counted the way the runner's walk does (files up to
// maxFiles+1).
func treeUsage(dir *string) func(context.Context, int64) (int64, int64, error) {
	return func(_ context.Context, maxFiles int64) (bytes, files int64, err error) {
		err = filepath.WalkDir(*dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || p == *dir {
				return err
			}
			files++
			if files > maxFiles {
				return filepath.SkipAll
			}
			if info, err := d.Info(); err == nil {
				bytes += info.Size()
			}
			return nil
		})
		return bytes, files, err
	}
}

func TestRunDiskGuard(t *testing.T) {
	var root string
	var broken bool
	measure := treeUsage(&root)
	limits := RunLimits{Timeout: 20 * time.Second, MaxDiskBytes: 1 << 20, MaxDiskFiles: 50,
		DiskUsage: func(ctx context.Context, maxFiles int64) (int64, int64, error) {
			if broken {
				return 0, 0, errors.New("walk: permission denied")
			}
			return measure(ctx, maxFiles)
		}}
	tl, r := runTool1(t, limits)
	root = r.Dir()
	steps := []struct {
		name, command string
		want, not     []string
		quick         bool
	}{
		{"a slow filler is killed while it runs", "i=0; while :; do head -c 262144 /dev/zero > f$i; i=$((i+1)); sleep 0.05; done",
			[]string{"[killed after", "more than the limit of 1 MiB", "can only delete"}, nil, true},
		{"over the cap the next command cannot write", "echo x > more && echo wrote; ls more 2>/dev/null; echo end",
			[]string{"cleanup mode", "more than the limit of 1 MiB", "end"}, []string{"wrote"}, true},
		{"but it can delete", "rm -f f* more; echo removed", []string{"removed", "within its disk limits again"}, []string{"killed"}, true},
		{"a fast overshoot is caught after it exits", "head -c 3000000 /dev/zero > big; echo done",
			[]string{"done", "[exit code 0", "after this command", "can only delete"}, nil, true},
		{"cleanup mode applies to it too", "rm big; echo removed", []string{"cleanup mode", "removed", "within its disk limits again"}, nil, true},
		{"the file cap", "mkdir many && cd many && for i in $(seq 1 80); do : > $i; done; echo made",
			[]string{"more than 50 files and directories", "can only delete"}, nil, true},
		{"the file cap is cleanup mode too", "rm -rf many; echo removed", []string{"cleanup mode", "removed", "within its disk limits again"}, nil, true},
		{"under the caps nothing is said", "echo small > s; echo ok", []string{"ok\n[exit code 0"}, []string{"cleanup", "limit"}, true},
	}
	for _, s := range steps {
		start := time.Now()
		out, err := tl.Call(t.Context(), []byte(fmt.Sprintf(`{"command":%q}`, s.command)))
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		for _, w := range s.want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: output lacks %q:\n%s", s.name, w, out)
			}
		}
		for _, n := range s.not {
			if strings.Contains(out, n) {
				t.Errorf("%s: output has %q:\n%s", s.name, n, out)
			}
		}
		if s.quick && time.Since(start) > 10*time.Second {
			t.Errorf("%s: took %s", s.name, time.Since(start))
		}
	}
	broken = true
	if out, err := tl.Call(t.Context(), []byte(`{"command":"sleep 30"}`)); err != nil || !strings.Contains(out, "could not be measured") {
		t.Fatalf("unmeasurable usage not refused: out = %q, err = %v", out, err)
	}
}

func TestRunDiskFloor(t *testing.T) {
	var free int64 = 10 << 30
	var mu sync.Mutex
	limits := RunLimits{Timeout: 20 * time.Second, MinFreeBytes: 1 << 30, MinFreeFiles: 1000,
		DiskFree: func() (int64, int64, error) {
			mu.Lock()
			defer mu.Unlock()
			return free, -1, nil
		}}
	tl, r := runTool1(t, limits)
	// The fake filesystem runs low while the marker exists, like a file a
	// command deleted but keeps open, which no walk would see.
	go func() {
		for t.Context().Err() == nil {
			_, err := os.Stat(filepath.Join(r.Dir(), "hidden"))
			mu.Lock()
			if err == nil {
				free = 512 << 20
			} else {
				free = 10 << 30
			}
			mu.Unlock()
			time.Sleep(20 * time.Millisecond)
		}
	}()
	start := time.Now()
	out, err := tl.Call(t.Context(), []byte(`{"command":"touch hidden; sleep 30"}`))
	if err != nil || !strings.Contains(out, "[killed after") || !strings.Contains(out, "only 512 MiB free, less than the 1024 MiB") || time.Since(start) > 10*time.Second {
		t.Fatalf("out = %q, err = %v after %s", out, err, time.Since(start))
	}
	// Still low at the start: cleanup mode, which the floor does not kill.
	out, err = tl.Call(t.Context(), []byte(`{"command":"sleep 0.5; rm hidden; echo removed"}`))
	if err != nil || !strings.Contains(out, "cleanup mode") || !strings.Contains(out, "removed") || strings.Contains(out, "killed") {
		t.Fatalf("cleanup on a low disk: out = %q, err = %v", out, err)
	}
	time.Sleep(100 * time.Millisecond)
	if out, err := tl.Call(t.Context(), []byte(`{"command":"echo fine"}`)); err != nil || !strings.HasPrefix(out, "fine\n[exit code 0") {
		t.Fatalf("after the cleanup: out = %q, err = %v", out, err)
	}
}

func TestCleanupPreludeForbidsWrites(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("/bin/sh", "-c", cleanupPrelude(10, 4096)+`echo x > f; echo "write rc=$?"; rm f && echo removed`)
	cmd.Dir = dir
	out, _ := cmd.CombinedOutput()
	if !strings.Contains(string(out), "removed") || strings.Contains(string(out), "write rc=0") {
		t.Fatalf("out = %q", out)
	}
}

func TestRunMemoryGuard(t *testing.T) {
	var failures atomic.Int64
	limits := RunLimits{Timeout: 20 * time.Second, MaxMemoryBytes: 64 << 20}
	var root string
	limits.MemoryUsage = func(context.Context) (int64, error) {
		if failures.Add(-1) >= 0 {
			return 0, errors.New("no /proc")
		}
		if _, err := os.Stat(filepath.Join(root, "hog")); err == nil {
			return 65 << 20, nil
		}
		return 1 << 20, nil
	}
	tl, r := runTool1(t, limits)
	root = r.Dir()
	start := time.Now()
	out, err := tl.Call(t.Context(), []byte(`{"command":"touch hog; sleep 30"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "[killed after") || !strings.Contains(out, "use 65 MiB of memory, more than the limit of 64 MiB") || time.Since(start) > 5*time.Second {
		t.Fatalf("out = %q after %s", out, time.Since(start))
	}
	if out, err := tl.Call(t.Context(), []byte(`{"command":"rm hog; echo fine"}`)); err != nil || !strings.Contains(out, "fine") || strings.Contains(out, "killed") {
		t.Fatalf("command under the cap refused: out = %q, err = %v", out, err)
	}
	// A measurement that fails once must not kill honest commands; one
	// that keeps failing must.
	failures.Store(2)
	if out, err := tl.Call(t.Context(), []byte(`{"command":"sleep 1; echo alive"}`)); err != nil || !strings.Contains(out, "alive") || strings.Contains(out, "killed") {
		t.Fatalf("a brief measurement error killed the command: out = %q, err = %v", out, err)
	}
	failures.Store(1 << 30)
	if out, err := tl.Call(t.Context(), []byte(`{"command":"sleep 30"}`)); err != nil || !strings.Contains(out, "memory use of the command's processes could not be measured") {
		t.Fatalf("unmeasurable memory not refused: out = %q, err = %v", out, err)
	}
}

func TestStatusMemory(t *testing.T) {
	const head = "Name:\tx\nUid:\t%d\t%d\t%d\t%d\n"
	tests := []struct {
		name, status string
		uid          int
		want         int64
	}{
		{"anon plus shmem, not file pages", fmt.Sprintf(head, 10002, 10002, 10002, 10002) + "VmRSS:\t900 kB\nRssAnon:\t100 kB\nRssFile:\t700 kB\nRssShmem:\t100 kB\n", 10002, 200 << 10},
		{"falls back to VmRSS", fmt.Sprintf(head, 10002, 10002, 10002, 10002) + "VmRSS:\t300 kB\n", 10002, 300 << 10},
		{"other uid", fmt.Sprintf(head, 10001, 10001, 10001, 10001) + "RssAnon:\t100 kB\n", 10002, 0},
		{"real uid counts, not effective", fmt.Sprintf(head, 10002, 10001, 10001, 10001) + "RssAnon:\t4 kB\n", 10002, 4 << 10},
		{"kernel thread has no memory fields", fmt.Sprintf(head, 10002, 10002, 10002, 10002), 10002, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := statusMemory(tc.status, tc.uid); got != tc.want {
				t.Errorf("statusMemory = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestUserMemoryCountsOwnProcess(t *testing.T) {
	if _, err := os.Stat("/proc/self/status"); err != nil {
		t.Skip("no /proc")
	}
	n, err := UserMemory(os.Getuid())
	if err != nil || n <= 0 {
		t.Fatalf("UserMemory = %d, %v; want this test process counted", n, err)
	}
}

func TestRunThroughLauncher(t *testing.T) {
	// The launcher marks the environment and execs the rest of its
	// arguments, as a confining launcher does.
	launcher := []string{"/bin/sh", "-c", `export LAUNCHED_BY=prefix; exec "$@"`, "launcher"}
	tl, _ := runTool1(t, RunLimits{Launcher: launcher, Timeout: 10 * time.Second})
	tests := []struct {
		name, args, want string
	}{
		{"command runs behind the launcher", `{"command":"echo $LAUNCHED_BY"}`, "prefix\n[exit code 0"},
		{"exit code passes through", `{"command":"exit 7"}`, "[exit code 7"},
		{"signal death passes through", `{"command":"kill -9 $$"}`, "[exit code -1"},
		{"timeout kills the chain", `{"command":"sleep 30","timeout_sec":1}`, "timed out after 1s"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := tl.Call(t.Context(), []byte(tc.args))
			if err != nil || !strings.Contains(out, tc.want) {
				t.Fatalf("out = %q, err = %v, want %q", out, err, tc.want)
			}
		})
	}
}
