//go:build linux && (amd64 || arm64)

package runner

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestSeccompFilterAssembles(t *testing.T) {
	for _, deny := range []bool{false, true} {
		prog, err := seccompFilter(deny)
		if err != nil {
			t.Fatal(err)
		}
		last := prog[len(prog)-1]
		if last.Code != unix.BPF_RET|unix.BPF_K || last.K != unix.SECCOMP_RET_KILL_PROCESS {
			t.Errorf("the filter does not end with the kill return: %+v", last)
		}
	}
}

func TestParseSandboxExec(t *testing.T) {
	tests := []struct {
		name string
		args []string
		ok   bool
	}{
		{"none", []string{"-net", "none", "-isolation", "namespace", "-write", "/s", "--", "/bin/sh"}, true},
		{"host", []string{"-net", "host", "-isolation", "seccomp", "-write", "/s", "--", "/bin/sh", "-c", "x"}, true},
		{"bad net", []string{"-net", "all", "-isolation", "seccomp", "-write", "/s", "--", "/bin/sh"}, false},
		{"no write", []string{"-net", "none", "-isolation", "seccomp", "--", "/bin/sh"}, false},
		{"no command", []string{"-net", "none", "-isolation", "seccomp", "-write", "/s", "--"}, false},
		{"stage2 for host", []string{"-stage2", "-net", "host", "-isolation", "namespace", "-write", "/s", "--", "/bin/sh"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := parseSandboxExec(tt.args); (err == nil) != tt.ok {
				t.Errorf("parseSandboxExec err = %v", err)
			}
		})
	}
}

func TestLandlockHandled(t *testing.T) {
	if landlockHandled(1)&unix.LANDLOCK_ACCESS_FS_REFER != 0 || landlockHandled(2)&unix.LANDLOCK_ACCESS_FS_REFER == 0 ||
		landlockHandled(2)&unix.LANDLOCK_ACCESS_FS_TRUNCATE != 0 || landlockHandled(3)&unix.LANDLOCK_ACCESS_FS_TRUNCATE == 0 {
		t.Error("rights do not follow the ABI")
	}
	if landlockHandled(6)&(unix.LANDLOCK_ACCESS_FS_READ_FILE|unix.LANDLOCK_ACCESS_FS_EXECUTE) != 0 {
		t.Error("reads are handled")
	}
}
