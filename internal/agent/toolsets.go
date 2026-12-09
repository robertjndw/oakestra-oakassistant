package agent

import "errors"

// ReadOnlyTools returns the tools that cannot change anything: read_file,
// list_dir, grep, git_diff, git_log and git_blame, all confined to root.
func ReadOnlyTools(root string) ([]Tool, error) {
	r, err := NewRoot(root)
	if err != nil {
		return nil, err
	}
	return readOnly(r, lookupRipgrep()), nil
}

// WithRun returns ReadOnlyTools plus the run tool. Only reproduction jobs
// ask for it; callers should defer CloseAll on the result.
func WithRun(root string, limits RunLimits) ([]Tool, error) {
	r, err := NewRoot(root)
	if err != nil {
		return nil, err
	}
	if limits.Credential != nil && (limits.Home == "" || limits.Dir == "") {
		return nil, errors.New("agent: run as another user needs a Dir and a Home that user owns")
	}
	return append(readOnly(r, lookupRipgrep()), newRunTool(r, limits)), nil
}

func readOnly(r Root, rg string) []Tool {
	return []Tool{
		readFileTool(r), listDirTool(r), grepTool(r, rg),
		gitDiffTool(r), gitLogTool(r), gitBlameTool(r),
	}
}
