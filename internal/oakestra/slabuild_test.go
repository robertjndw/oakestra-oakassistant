package oakestra

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/config"
)

var update = flag.Bool("update", false, "rewrite golden files in testdata")

func golden(t *testing.T, name string, v any) {
	t.Helper()
	got, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -update to create it)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from golden file\ngot:\n%s\nwant:\n%s", name, got, want)
	}
}

const testJobID = "j_01kbx7m2c3q4r5s6t7v8w9x0yz"

// jobSpec is a runner for one PR review, pinned to a node: the service
// every job renders.
func jobSpec() JobSpec {
	return JobSpec{
		Name:      HashedName("job", testJobID, 12),
		Namespace: ApplicationNamespace,
		Image:     "robertjndw/oakestra-oakassistant-runner:v0.1.0",
		Command:   []string{"oas-runner"},
		Env: map[string]string{
			"OAS_SERVER_URL": "http://203.0.113.10:8080",
			"OAS_JOB_ID":     testJobID,
			"OAS_JOB_TOKEN":  "jt-3f9a1c",
		},
		MemoryMB: 2048,
		VCPUs:    2,
		Cluster:  "cluster1",
		Node:     "worker-1",
	}
}

func TestJobServiceSLAGolden(t *testing.T) {
	ms, err := BuildJobService(jobSpec())
	if err != nil {
		t.Fatal(err)
	}
	app := ApplicationInfo{ApplicationID: "665000000000000000000001", ApplicationName: ApplicationName, ApplicationNamespace: ApplicationNamespace}
	golden(t, "job_service_sla.json", ServiceSLA("oas", app, ms))
}

func TestApplicationSLAGolden(t *testing.T) {
	app, err := NewApplication(ApplicationName, ApplicationNamespace, "OakAssistant repository maintenance jobs")
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "application_sla.json", ApplicationSLA("oas", app))
}

func TestBuildJobServiceShapes(t *testing.T) {
	tests := []struct {
		name  string
		mod   func(*JobSpec)
		check func(*testing.T, Microservice)
	}{
		{"one_shot always", func(*JobSpec) {}, func(t *testing.T, ms Microservice) {
			if !ms.OneShot {
				t.Error("one_shot not set")
			}
		}},
		{"no placement", func(s *JobSpec) { s.Cluster, s.Node = "", "" }, func(t *testing.T, ms Microservice) {
			if len(ms.Constraints) != 0 {
				t.Errorf("constraints = %+v", ms.Constraints)
			}
		}},
		{"cluster only", func(s *JobSpec) { s.Node = "" }, func(t *testing.T, ms Microservice) {
			if len(ms.Constraints) != 1 || !reflect.DeepEqual(ms.Constraints[0], Constraint{Type: ConstraintDirect, Cluster: "cluster1"}) {
				t.Errorf("constraints = %+v", ms.Constraints)
			}
		}},
		{"env sorted", func(*JobSpec) {}, func(t *testing.T, ms Microservice) {
			want := []string{"OAS_JOB_ID=" + testJobID, "OAS_JOB_TOKEN=jt-3f9a1c", "OAS_SERVER_URL=http://203.0.113.10:8080"}
			if !slices.Equal(ms.Environment, want) {
				t.Errorf("environment = %q", ms.Environment)
			}
		}},
		{"value may contain =", func(s *JobSpec) {
			s.Env = map[string]string{"B64": base64.StdEncoding.EncodeToString([]byte("x"))}
		}, func(t *testing.T, ms Microservice) {
			if !slices.Equal(ms.Environment, []string{"B64=eA=="}) {
				t.Errorf("environment = %q", ms.Environment)
			}
		}},
		{"no env", func(s *JobSpec) { s.Env = nil }, func(t *testing.T, ms Microservice) {
			if ms.Environment != nil {
				t.Errorf("environment = %q", ms.Environment)
			}
		}},
		{"image entrypoint kept", func(s *JobSpec) { s.Command = nil }, func(t *testing.T, ms Microservice) {
			if ms.Cmd != nil || ms.Args != nil {
				t.Errorf("cmd = %q args = %q", ms.Cmd, ms.Args)
			}
		}},
		{"image qualified", func(s *JobSpec) { s.Image = "runner" }, func(t *testing.T, ms Microservice) {
			if ms.Code != "docker.io/library/runner" {
				t.Errorf("code = %q", ms.Code)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := jobSpec()
			tt.mod(&spec)
			ms, err := BuildJobService(spec)
			if err != nil {
				t.Fatal(err)
			}
			tt.check(t, ms)
		})
	}
}

func TestBuildJobServiceDoesNotAliasSpec(t *testing.T) {
	spec := jobSpec()
	ms, err := BuildJobService(spec)
	if err != nil {
		t.Fatal(err)
	}
	spec.Command[0] = "changed"
	if ms.Cmd[0] != "oas-runner" {
		t.Fatal("the rendered cmd shares its array with the spec")
	}
}

func TestBuildJobServiceValidates(t *testing.T) {
	tests := []struct {
		name string
		mod  func(*JobSpec)
		want string
	}{
		{"long name", func(s *JobSpec) { s.Name = strings.Repeat("a", 33) }, "name"},
		{"dash in name", func(s *JobSpec) { s.Name = "job-1" }, "name"},
		{"bad namespace", func(s *JobSpec) { s.Namespace = "" }, "namespace"},
		{"no image", func(s *JobSpec) { s.Image = " " }, "image"},
		{"empty executable", func(s *JobSpec) { s.Command = []string{"", "run"} }, "executable"},
		{"no memory", func(s *JobSpec) { s.MemoryMB = 0 }, "memory"},
		{"negative vcpus", func(s *JobSpec) { s.VCPUs = -1 }, "vcpus"},
		{"node without cluster", func(s *JobSpec) { s.Cluster = "" }, "needs a cluster"},
		{"empty env key", func(s *JobSpec) { s.Env[""] = "x" }, "environment key"},
		{"= in env key", func(s *JobSpec) { s.Env["A=B"] = "x" }, "environment key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := jobSpec()
			tt.mod(&spec)
			_, err := BuildJobService(spec)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want mention of %q", err, tt.want)
			}
		})
	}
}

func TestBuildJobServiceReportsAllProblems(t *testing.T) {
	_, err := BuildJobService(JobSpec{})
	if err == nil {
		t.Fatal("empty spec accepted")
	}
	for _, want := range []string{"name", "namespace", "image", "memory"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

func TestApplicationNamesMatchConfigDefaults(t *testing.T) {
	cfg, err := config.LoadFrom(map[string]string{
		"OAS_OAKESTRA_USER":     "oas",
		"OAS_OAKESTRA_PASSWORD": "pw",
		"OAS_SECRET_KEY":        base64.StdEncoding.EncodeToString(make([]byte, config.SecretKeyLen)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AppName != ApplicationName || cfg.AppNS != ApplicationNamespace {
		t.Fatalf("config defaults %s.%s, constants %s.%s", cfg.AppName, cfg.AppNS, ApplicationName, ApplicationNamespace)
	}
	if !ValidName(ApplicationName) || !ValidName(ApplicationNamespace) {
		t.Fatal("constants are not valid SLA names")
	}
}

func TestHashedName(t *testing.T) {
	a := HashedName("job", "k1", 8)
	if a != HashedName("job", "k1", 8) {
		t.Error("not stable")
	}
	if a == HashedName("job", "k2", 8) {
		t.Error("different keys collide")
	}
	if !ValidName(a) || len(a) != len("job")+8 {
		t.Errorf("name %q", a)
	}
	long := HashedName("review-"+strings.Repeat("x", 40), "k", 8)
	if !ValidName(long) || len(long) != MaxNameLen {
		t.Errorf("long name %q (%d)", long, len(long))
	}
	if n := HashedName("j.o-b_", "k", 1); !ValidName(n) || len(n) != len("job")+4 {
		t.Errorf("punctuation and clamped hash: %q", n)
	}
}

func TestQualifyImage(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"robertjndw/runner:v1", "docker.io/robertjndw/runner:v1"},
		{"ubuntu", "docker.io/library/ubuntu"},
		{"ubuntu:24.04", "docker.io/library/ubuntu:24.04"},
		{"docker.io/ubuntu:24.04", "docker.io/library/ubuntu:24.04"},
		{"docker.io/robertjndw/runner:v1", "docker.io/robertjndw/runner:v1"},
		{"ghcr.io/org/runner@sha256:abc", "ghcr.io/org/runner@sha256:abc"},
		{"localhost/runner:dev", "localhost/runner:dev"},
		{"localhost:5000/runner:dev", "localhost:5000/runner:dev"},
		{"registry:5000/runner", "registry:5000/runner"},
		{"  org/runner  ", "docker.io/org/runner"},
		{"", ""},
	} {
		if got := QualifyImage(c.in); got != c.want {
			t.Errorf("QualifyImage(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
