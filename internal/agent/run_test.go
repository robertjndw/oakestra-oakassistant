package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

func TestRunDiskGuard(t *testing.T) {
	var broken bool
	limits := RunLimits{Timeout: 20 * time.Second, MaxDiskBytes: 1 << 20}
	var root string
	limits.DiskUsage = func(context.Context) (int64, error) {
		if broken {
			return 0, errors.New("du: cannot read directory")
		}
		if _, err := os.Stat(filepath.Join(root, "filler")); err == nil {
			return 2 << 20, nil
		}
		return 0, nil
	}
	tl, r := runTool1(t, limits)
	root = r.Dir()
	start := time.Now()
	out, err := tl.Call(t.Context(), []byte(`{"command":"touch filler; sleep 30"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "[killed after") || !strings.Contains(out, "more than the limit of 1 MiB") || time.Since(start) > 10*time.Second {
		t.Fatalf("out = %q after %s", out, time.Since(start))
	}
	// Over the cap, a command may still run to clean up.
	if out, err := tl.Call(t.Context(), []byte(`{"command":"rm filler; echo gone"}`)); err != nil || !strings.Contains(out, "gone") {
		t.Fatalf("cleanup refused: out = %q, err = %v", out, err)
	}
	broken = true
	if out, err := tl.Call(t.Context(), []byte(`{"command":"sleep 30"}`)); err != nil || !strings.Contains(out, "could not be measured") {
		t.Fatalf("unmeasurable usage not killed: out = %q, err = %v", out, err)
	}
}
