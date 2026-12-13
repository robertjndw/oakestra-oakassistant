package runner

import (
	"context"
	"fmt"
	"os"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
)

// SandboxToolCommand is the first argument that turns oas-runner into the
// helper behind the file tools of a job that edits and runs commands on
// one working tree (see SandboxTool):
//
//	oas-runner sandbox-tool TOOL
const SandboxToolCommand = "sandbox-tool"

// SandboxTool serves one call of a file tool on the working tree in the
// current directory: JSON arguments on stdin, one JSON reply on stdout
// (agent.ServeTool). The runner starts it through the launcher as the
// sandbox user, exactly like a run command, so it holds no privilege and
// no secret: whatever a link or a git setting in that tree makes it do,
// a command could do as well. It returns the exit code.
func SandboxTool(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: oas-runner "+SandboxToolCommand+" TOOL")
		return 2
	}
	if err := agent.ServeTool(context.Background(), ".", args[0], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "oas-sandbox-tool:", err)
		return 1
	}
	return 0
}
