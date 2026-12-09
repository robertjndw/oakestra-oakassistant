package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra/oakestratest"
)

// executor runs each instance's cmd as a local subprocess with the
// service's environment, the way a node engine would start its container,
// and reports the exit code through Fake.ExitInstance. It lets the server
// and a locally built oas-runner run whole jobs without containers.
type executor struct {
	ctx     context.Context
	fake    *oakestratest.Fake
	log     *slog.Logger
	path    string
	workDir string

	mu    sync.Mutex
	procs map[string]*exec.Cmd
}

func newExecutor(ctx context.Context, log *slog.Logger, binDir string) (*executor, error) {
	work, err := os.MkdirTemp("", "oas-fakeoak-exec-")
	if err != nil {
		return nil, err
	}
	path := os.Getenv("PATH")
	if binDir != "" {
		abs, err := filepath.Abs(binDir)
		if err != nil {
			return nil, err
		}
		path = abs + string(os.PathListSeparator) + path
	}
	return &executor{ctx: ctx, log: log, path: path, workDir: work, procs: map[string]*exec.Cmd{}}, nil
}

func (e *executor) setFake(f *oakestratest.Fake) {
	e.mu.Lock()
	e.fake = f
	e.mu.Unlock()
}

func procKey(d oakestratest.Deployment) string {
	return d.ServiceID + "#" + strconv.Itoa(d.InstanceNumber)
}

// start is the fake's OnDeploy hook. An error marks the instance FAILED.
func (e *executor) start(_ context.Context, d oakestratest.Deployment) error {
	if len(d.Cmd) == 0 {
		return errors.New("exec mode needs a service cmd; the image entrypoint cannot be run locally")
	}
	bin, err := lookPath(d.Cmd[0], e.path)
	if err != nil {
		return err
	}
	dir := filepath.Join(e.workDir, d.ServiceName+"-"+strconv.Itoa(d.InstanceNumber))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	argv := append(append([]string{}, d.Cmd[1:]...), d.Args...)
	// The process outlives the deploy request, so it hangs off the
	// executor's context, not the request's. Running the service's cmd is
	// the point of exec mode.
	cmd := exec.CommandContext(e.ctx, bin, argv...) //nolint:gosec,contextcheck // see above
	cmd.Dir = dir
	cmd.Env = append([]string{
		"PATH=" + e.path,
		"HOME=" + dir,
		"OAS_RUNNER_WORKDIR=" + filepath.Join(dir, "work"),
		"OAS_RUNNER_SANDBOX_DIR=" + filepath.Join(dir, "sandbox"),
	}, d.Environment...)
	out := &prefixWriter{log: e.log, service: d.ServiceName}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", d.Cmd[0], err)
	}
	e.mu.Lock()
	e.procs[procKey(d)] = cmd
	e.mu.Unlock()
	e.log.Info("exec: started instance", "service", d.FullName, "cmd", d.Cmd[0], "pid", cmd.Process.Pid)
	go e.wait(d, cmd, dir)
	return nil
}

func (e *executor) wait(d oakestratest.Deployment, cmd *exec.Cmd, dir string) {
	err := cmd.Wait()
	code := 0
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		code = ee.ExitCode()
	} else if err != nil {
		code = 1
	}
	e.mu.Lock()
	_, live := e.procs[procKey(d)]
	delete(e.procs, procKey(d))
	fake := e.fake
	e.mu.Unlock()
	_ = os.RemoveAll(dir)
	if !live {
		// Killed by stop: the service is gone, nothing to report.
		return
	}
	if err := fake.ExitInstance(d.ServiceID, code); err != nil {
		e.log.Debug("exec: exit not recorded", "service", d.FullName, "err", err)
		return
	}
	e.log.Info("exec: instance exited", "service", d.FullName, "code", code)
}

// stop is the fake's OnUndeploy hook: a deleted service's process is
// killed, as a node engine stops the container.
func (e *executor) stop(d oakestratest.Deployment) {
	e.mu.Lock()
	cmd, ok := e.procs[procKey(d)]
	delete(e.procs, procKey(d))
	e.mu.Unlock()
	if ok && cmd.Process != nil {
		_ = cmd.Process.Kill()
		e.log.Info("exec: killed instance of deleted service", "service", d.FullName)
	}
}

func (e *executor) close() { _ = os.RemoveAll(e.workDir) }

// lookPath resolves name against path rather than the fake's own PATH,
// so -exec-bin-dir wins.
func lookPath(name, path string) (string, error) {
	if strings.Contains(name, "/") {
		return name, nil
	}
	for _, dir := range filepath.SplitList(path) {
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s not found in -exec-bin-dir or PATH", name)
}

// prefixWriter logs a subprocess's output line by line.
type prefixWriter struct {
	log     *slog.Logger
	service string
	mu      sync.Mutex
	buf     []byte
}

func (w *prefixWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := strings.IndexByte(string(w.buf), '\n')
		if i < 0 {
			break
		}
		w.log.Info("exec output", "service", w.service, "line", string(w.buf[:i]))
		w.buf = w.buf[i+1:]
	}
	return len(p), nil
}
