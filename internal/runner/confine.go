package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// SandboxExecCommand is the first argument that turns oas-runner into the
// launcher every run command goes through (see SandboxExec):
//
//	oas-runner sandbox-exec -net host|none -isolation namespace|seccomp -write DIR [-cleanup] [-report] -- PROGRAM ARGS...
const SandboxExecCommand = "sandbox-exec"

// Network is the network a confined command gets.
type Network string

const (
	// NetworkHost leaves the container's network as it is. Only the
	// operator's setup command runs with it.
	NetworkHost Network = "host"
	// NetworkNone cuts the command off from every other host; with
	// IsolationNamespace it keeps a loopback interface of its own.
	NetworkNone Network = "none"
)

// Isolation is how NetworkNone is implemented.
type Isolation string

const (
	// IsolationNamespace runs the command in a user and network namespace
	// of its own whose only interface is loopback.
	IsolationNamespace Isolation = "namespace"
	// IsolationSeccomp denies AF_INET and AF_INET6 sockets, for hosts that
	// block unprivileged user namespaces; loopback does not work then.
	IsolationSeccomp Isolation = "seccomp"
)

// Confinement is what ProbeConfinement found the launcher can do on this
// host. Every run command is started through Argv.
type Confinement struct {
	// Exe is the launcher binary (this executable).
	Exe string
	// Isolation implements NetworkNone.
	Isolation Isolation
	// Landlock is the Landlock ABI version the launcher applies, 0 when
	// the kernel has none and writes outside the sandbox are not confined.
	Landlock int
	// Scoped is true when Landlock also scopes signals and abstract Unix
	// sockets to the command's own domain (ABI landlockScopeABI and
	// later), so a command cannot signal the launcher's first stage or
	// any other process outside it.
	Scoped bool
	// WriteRoot is the directory commands may write beneath.
	WriteRoot string
}

// Argv is the prefix the run tool puts in front of its shell, so the
// command is confined with the given network before the shell starts.
func (c *Confinement) Argv(net Network) []string {
	return []string{c.Exe, SandboxExecCommand, "-net", string(net), "-isolation", string(c.Isolation), "-write", c.WriteRoot, "--"}
}

// CleanupArgv is the prefix for a command in the disk guard's cleanup
// mode: no network, and beneath the write root only deleting is allowed,
// so not even an empty file or directory can be created. Without Landlock
// it is Argv(NetworkNone) and only the zero file size limit applies.
func (c *Confinement) CleanupArgv() []string {
	argv := c.Argv(NetworkNone)
	return append(argv[:len(argv)-1:len(argv)-1], "-cleanup", "--")
}

// Loopback reports whether NetworkNone keeps a working loopback.
func (c *Confinement) Loopback() bool { return c.Isolation == IsolationNamespace }

// Describe is one sentence for the job's event log.
func (c *Confinement) Describe() string {
	net := "no network except a loopback of their own (user and network namespace)"
	if !c.Loopback() {
		net = "no network at all, not even loopback (Internet sockets denied by seccomp; this host blocks user namespaces)"
	}
	fs := fmt.Sprintf("writes outside the sandbox are denied by Landlock ABI %d", c.Landlock)
	if c.Scoped {
		fs += ", which also keeps their signals and abstract Unix sockets inside the sandbox"
	}
	if c.Landlock == 0 {
		fs = "the kernel has no Landlock, so writes outside the sandbox are only limited by file permissions"
	}
	return "Run commands are confined by a seccomp filter, have " + net + ", and " + fs + "."
}

// ProbeConfinement finds out how this host can confine run commands, by
// starting the launcher as the sandbox user the way the run tool will:
// first with the namespace implementation of NetworkNone, then with the
// seccomp one. It fails when neither works; the run tool must not be
// offered then, because commands would get the container's network.
func ProbeConfinement(ctx context.Context, sb *Sandbox) (*Confinement, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find the launcher: %w", err)
	}
	var errs []error
	for _, iso := range []Isolation{IsolationNamespace, IsolationSeccomp} {
		c := &Confinement{Exe: exe, Isolation: iso, WriteRoot: sb.Dir}
		argv := c.Argv(NetworkNone)
		argv = append(argv[:2:2], append([]string{"-report"}, argv[2:]...)...)
		cmd := exec.CommandContext(ctx, argv[0], append(argv[1:], "/bin/sh", "-c", "exit 0")...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		cmd.Dir = sb.Dir
		cmd.SysProcAttr = sandboxAttr(sb)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w: %s", iso, err, firstLine(strings.TrimSpace(stderr.String()))))
			continue
		}
		abi, scoped, err := parseReport(stdout.String(), iso)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", iso, err))
			continue
		}
		c.Landlock, c.Scoped = abi, scoped
		return c, nil
	}
	return nil, errors.Join(errs...)
}

// reportPrefix starts the line the launcher prints with -report once the
// confinement is in place.
const reportPrefix = "oas-sandbox-exec:"

// landlockScopeABI is the first Landlock ABI with scoped signals and
// abstract Unix sockets (Linux 6.12).
const landlockScopeABI = 6

// reportScopes is what -report prints for the scopes; without them it
// names the ABI they need.
const reportScopes = "signal,abstract-unix-socket"

func formatReport(iso Isolation, landlock int, scoped bool) string {
	scopes := reportScopes
	if !scoped {
		scopes = fmt.Sprintf("none (needs Landlock ABI %d)", landlockScopeABI)
	}
	return fmt.Sprintf("%s isolation=%s landlock=%d scopes=%s", reportPrefix, iso, landlock, scopes)
}

func parseReport(out string, want Isolation) (abi int, scoped bool, err error) {
	for line := range strings.Lines(out) {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), reportPrefix)
		if !ok {
			continue
		}
		var iso string
		landlock := -1
		for f := range strings.FieldsSeq(rest) {
			k, v, _ := strings.Cut(f, "=")
			switch k {
			case "isolation":
				iso = v
			case "landlock":
				landlock, _ = strconv.Atoi(v)
			case "scopes":
				scoped = v == reportScopes
			}
		}
		if iso != string(want) || landlock < 0 {
			return 0, false, fmt.Errorf("unexpected launcher report %q", strings.TrimSpace(line))
		}
		return landlock, scoped, nil
	}
	return 0, false, errors.New("the launcher did not report its confinement")
}
