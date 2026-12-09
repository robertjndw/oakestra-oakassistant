//go:build !linux

package runner

import "errors"

// Harden is a no-op outside Linux (development on macOS): there are no
// capabilities to drop and no /proc to protect, and the run tool is not
// offered because commands cannot be separated from the runner.
func Harden(HardenConfig) (*Sandbox, Hardening, error) {
	return nil, Hardening{Reason: "privilege separation is only implemented on Linux"}, nil
}

func dumpable() (int, error) { return 0, errors.New("not on Linux") }

func syncFilesystems() {}

// withSandboxRead runs fn; there is no capability to raise outside Linux.
func withSandboxRead(fn func() error) error { return fn() }
