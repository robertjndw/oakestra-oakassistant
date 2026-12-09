package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// Limits of the run tool's sandbox. Processes count threads too, and a Go
// or C build runs a compiler per core with dozens of threads each, so the
// cap leaves room for that while still stopping a fork bomb. The disk cap
// covers the working copy plus HOME, which holds the module and build
// caches of a typical test run.
const (
	SandboxMaxProcesses = 4096
	SandboxMaxDiskBytes = 4 << 30
)

// sandboxUsage measures the sandbox with du running as the sandbox user:
// the sandbox root is closed to the runner user, and without
// CAP_DAC_READ_SEARCH only its owner can walk it. A tmpfs with a size cap
// would be simpler but needs CAP_SYS_ADMIN, which job containers lack.
func sandboxUsage(ctx context.Context, sb *Sandbox) (int64, error) {
	cmd := exec.CommandContext(ctx, "du", "-sk", sb.Dir)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	cmd.SysProcAttr = sandboxAttr(sb)
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("du: %w", err)
	}
	f := strings.Fields(string(out))
	if len(f) == 0 {
		return 0, errors.New("du: no output")
	}
	kib, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("du: %w", err)
	}
	return kib << 10, nil
}
