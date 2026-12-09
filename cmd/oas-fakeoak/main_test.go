package main

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra/oakestratest"
)

func noEnv(string) (string, bool) { return "", false }

type stack struct {
	srv    *httptest.Server
	client *oakestra.HTTPClient
}

func newStack(t *testing.T, args ...string) *stack {
	t.Helper()
	// Instances start within the deploy request unless a test asks for
	// the staged walk.
	f, err := parseFlags(append([]string{"-stage-delay=0"}, args...), noEnv)
	if err != nil {
		t.Fatal(err)
	}
	h, _, err := newHandler(t.Context(), f, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := oakestra.New(oakestratest.ClientOptions(srv.URL, "oas", "pw"))
	if err != nil {
		t.Fatal(err)
	}
	return &stack{srv: srv, client: c}
}

// launch creates and deploys a one_shot job service and returns its id.
func (s *stack) launch(t *testing.T, name string) string {
	t.Helper()
	return s.launchCmd(t, name, nil, nil)
}

func (s *stack) launchCmd(t *testing.T, name string, cmd []string, env map[string]string) string {
	t.Helper()
	ctx := t.Context()
	app, err := oakestra.NewApplication(oakestra.ApplicationName, oakestra.ApplicationNamespace, "")
	if err != nil {
		t.Fatal(err)
	}
	info, err := oakestra.EnsureApplication(ctx, s.client, app)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := oakestra.BuildJobService(oakestra.JobSpec{
		Name: name, Namespace: oakestra.ApplicationNamespace, Image: "runner", MemoryMB: 512,
		Command: cmd, Env: env,
	})
	if err != nil {
		t.Fatal(err)
	}
	sid, err := s.client.CreateService(ctx, info.ApplicationID, ms)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.client.DeployInstance(ctx, sid); err != nil {
		t.Fatal(err)
	}
	return sid
}

func (s *stack) status(t *testing.T, sid string) string {
	t.Helper()
	svc, err := s.client.GetService(t.Context(), sid)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := svc.CurrentStatus()
	return st
}

func do(t *testing.T, method, url, body string) (status int, respBody string) {
	t.Helper()
	var rd io.Reader = http.NoBody
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(b)
}

func TestSeedSpreadsNodesOverClusters(t *testing.T) {
	s := newStack(t, "-clusters", "2", "-nodes", "3", "-job-duration=0")
	clusters, err := s.client.ListClusters(t.Context())
	if err != nil || len(clusters) != 2 {
		t.Fatalf("clusters = %+v, %v", clusters, err)
	}
	want := map[string]int{"cluster1": 2, "cluster2": 1}
	for _, c := range clusters {
		nodes, err := s.client.ListNodes(t.Context(), c)
		if err != nil || len(nodes) != want[c.DisplayName()] {
			t.Errorf("%s nodes = %d, %v", c.DisplayName(), len(nodes), err)
		}
	}
}

func TestJobDurationCompletesOneShot(t *testing.T) {
	s := newStack(t, "-job-duration=20ms")
	sid := s.launch(t, "job1")
	deadline := time.Now().Add(5 * time.Second)
	for s.status(t, sid) != oakestra.StatusCompleted {
		if time.Now().After(deadline) {
			t.Fatalf("status = %s, want COMPLETED", s.status(t, sid))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (s *stack) waitStatus(t *testing.T, sid string, want ...string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		st := s.status(t, sid)
		if slices.Contains(want, st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("status = %s, want one of %v", st, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestExecRunsCmdAndReportsExit(t *testing.T) {
	tests := []struct {
		name   string
		script string
		want   string
	}{
		{"exit 0 completes", `test "$OAS_PROBE" = hello`, oakestra.StatusCompleted},
		{"exit 3 is dead", "exit 3", oakestra.StatusDead},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStack(t, "-exec")
			sid := s.launchCmd(t, fmt.Sprintf("exec%d", i), []string{"sh", "-c", tt.script}, map[string]string{"OAS_PROBE": "hello"})
			if got := s.waitStatus(t, sid, oakestra.StatusCompleted, oakestra.StatusDead, oakestra.StatusFailed); got != tt.want {
				t.Errorf("status = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestExecKillsProcessOfDeletedService(t *testing.T) {
	s := newStack(t, "-exec")
	marker := filepath.Join(t.TempDir(), "survived")
	sid := s.launchCmd(t, "execkill", []string{"sh", "-c", "sleep 2; touch " + marker}, nil)
	s.waitStatus(t, sid, oakestra.StatusRunning)
	if err := s.client.DeleteService(t.Context(), sid); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Error("the process of a deleted service kept running")
	}
}

func TestExecWithoutCmdFails(t *testing.T) {
	s := newStack(t, "-exec")
	sid := s.launch(t, "execnocmd")
	s.waitStatus(t, sid, oakestra.StatusFailed)
}

func TestAdminExit(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"empty body is exit 0", "", oakestra.StatusCompleted},
		{"exit 0", `{"code":0}`, oakestra.StatusCompleted},
		{"exit 2", `{"code":2}`, oakestra.StatusDead},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStack(t, "-job-duration=0")
			sid := s.launch(t, "job1")
			if st := s.status(t, sid); st != oakestra.StatusRunning {
				t.Fatalf("before exit: %s", st)
			}
			code, body := do(t, http.MethodPost, s.srv.URL+"/__fake/services/"+sid+"/exit", tt.body)
			if code != http.StatusOK {
				t.Fatalf("exit: %d %s", code, body)
			}
			if st := s.status(t, sid); st != tt.want {
				t.Fatalf("status = %s, want %s", st, tt.want)
			}
		})
	}
	s := newStack(t, "-job-duration=0")
	if code, _ := do(t, http.MethodPost, s.srv.URL+"/__fake/services/missing/exit", ""); code != http.StatusNotFound {
		t.Fatalf("exit of missing service = %d", code)
	}
}

func TestAdminNodes(t *testing.T) {
	s := newStack(t, "-nodes", "2")
	if code, body := do(t, http.MethodPost, s.srv.URL+"/__fake/nodes", ""); code != http.StatusCreated || !strings.Contains(body, `"node3"`) {
		t.Fatalf("add default node: %d %s", code, body)
	}
	code, body := do(t, http.MethodPost, s.srv.URL+"/__fake/nodes", `{"name":"big","vcpus":64,"csi_drivers":[]}`)
	if code != http.StatusCreated || !strings.Contains(body, `"vcpus":64`) {
		t.Fatalf("add big node: %d %s", code, body)
	}
	if code, _ := do(t, http.MethodPost, s.srv.URL+"/__fake/nodes", `{"name":"big"}`); code != http.StatusConflict {
		t.Fatalf("duplicate add = %d", code)
	}
	code, body = do(t, http.MethodPatch, s.srv.URL+"/__fake/nodes/big", `{"active":false}`)
	if code != http.StatusOK || !strings.Contains(body, `"active":false`) {
		t.Fatalf("patch: %d %s", code, body)
	}
	if code, _ := do(t, http.MethodDelete, s.srv.URL+"/__fake/nodes/node1", ""); code != http.StatusNoContent {
		t.Fatalf("delete = %d", code)
	}
	if code, _ := do(t, http.MethodDelete, s.srv.URL+"/__fake/nodes/node1", ""); code != http.StatusNotFound {
		t.Fatalf("second delete = %d", code)
	}
	code, body = do(t, http.MethodGet, s.srv.URL+"/__fake/nodes", "")
	if code != http.StatusOK || strings.Contains(body, `"node1"`) || !strings.Contains(body, `"big"`) {
		t.Fatalf("list: %d %s", code, body)
	}
}

func TestParseFlags(t *testing.T) {
	bad := []struct {
		name string
		args []string
	}{
		{"no clusters", []string{"-clusters", "0"}},
		{"used above total", []string{"-node-used-mb", "200000"}},
		{"user without password", []string{"-user", "oas"}},
		{"empty node ip", []string{"-node-ip", ""}},
		{"negative job duration", []string{"-job-duration", "-1s"}},
	}
	for _, tt := range bad {
		if _, err := parseFlags(tt.args, noEnv); err == nil {
			t.Errorf("%s: %v accepted", tt.name, tt.args)
		}
	}

	env := map[string]string{
		"OAS_FAKEOAK_NODE_IP":      "oas-fakeoak",
		"OAS_FAKEOAK_NODES":        "4",
		"OAS_FAKEOAK_JOB_DURATION": "1m",
		"OAS_FAKEOAK_PUBLIC_URL":   "http://oas-fakeoak:10000/",
	}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	f, err := parseFlags([]string{"-nodes", "5"}, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if f.nodeIP != "oas-fakeoak" || f.nodes != 5 || f.jobDuration != time.Minute {
		t.Fatalf("flags = %+v", f)
	}
	if got := abstractorOverrides(f); got != "cluster1=http://oas-fakeoak:10000/cluster/cluster1" {
		t.Fatalf("overrides = %q", got)
	}

	env["OAS_FAKEOAK_NODES"] = "many"
	if _, err := parseFlags(nil, lookup); err == nil || !strings.Contains(err.Error(), "OAS_FAKEOAK_NODES") {
		t.Fatalf("bad env value: %v", err)
	}
}
