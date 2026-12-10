//go:build !linux || !(amd64 || arm64)

package runner

import (
	"fmt"
	"os"
)

// SandboxExec is only implemented on Linux for amd64 and arm64. Elsewhere
// it refuses, ProbeConfinement therefore fails, and the run tool is not
// offered.
func SandboxExec([]string) int {
	fmt.Fprintln(os.Stderr, "oas-sandbox-exec: confinement is only implemented on Linux (amd64, arm64)")
	return 126
}
