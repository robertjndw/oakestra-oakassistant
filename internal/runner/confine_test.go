package runner

import (
	"slices"
	"strings"
	"testing"
)

func TestConfinementArgv(t *testing.T) {
	c := &Confinement{Exe: "/usr/local/bin/oas-runner", Isolation: IsolationSeccomp, WriteRoot: "/sandbox"}
	want := []string{"/usr/local/bin/oas-runner", "sandbox-exec", "-net", "none", "-isolation", "seccomp", "-write", "/sandbox", "--"}
	if got := c.Argv(NetworkNone); !slices.Equal(got, want) {
		t.Errorf("Argv = %q", got)
	}
	wantCleanup := slices.Concat(want[:len(want)-1], []string{"-cleanup", "--"})
	if got := c.CleanupArgv(); !slices.Equal(got, wantCleanup) {
		t.Errorf("CleanupArgv = %q", got)
	}
	if c.Loopback() {
		t.Error("the seccomp fallback claims loopback")
	}
}

func TestParseReport(t *testing.T) {
	tests := []struct {
		name, out string
		want      Isolation
		abi       int
		scoped    bool
		ok        bool
	}{
		{"namespace", formatReport(IsolationNamespace, 6, true) + "\n", IsolationNamespace, 6, true, true},
		{"no scopes", formatReport(IsolationNamespace, 5, false), IsolationNamespace, 5, false, true},
		{"no landlock", "noise\n" + formatReport(IsolationSeccomp, 0, false), IsolationSeccomp, 0, false, true},
		{"older launcher", reportPrefix + " isolation=seccomp landlock=3", IsolationSeccomp, 3, false, true},
		{"other isolation", formatReport(IsolationSeccomp, 3, false), IsolationNamespace, 0, false, false},
		{"missing", "", IsolationNamespace, 0, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			abi, scoped, err := parseReport(tt.out, tt.want)
			if (err == nil) != tt.ok || abi != tt.abi || scoped != tt.scoped {
				t.Errorf("parseReport = %d, %v, %v", abi, scoped, err)
			}
		})
	}
	if !strings.Contains(formatReport(IsolationSeccomp, 5, false), "needs Landlock ABI 6") {
		t.Error("the report does not name the ABI the scopes need")
	}
}
