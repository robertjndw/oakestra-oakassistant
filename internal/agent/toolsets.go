package agent

import (
	"errors"
	"path/filepath"
)

// ReadOnlyTools returns the tools that cannot change anything: read_file,
// list_dir, grep, git_diff, git_log and git_blame, all confined to root.
func ReadOnlyTools(root string) ([]Tool, error) {
	r, err := NewRoot(root)
	if err != nil {
		return nil, err
	}
	return fileTools(r, lookupRipgrep(), false), nil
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
	return append(fileTools(r, lookupRipgrep(), false), newRunTool(r, limits)), nil
}

// EditTools returns ReadOnlyTools plus edit_file, write_file and
// delete_file, which change the files below root in this process. git_diff
// can then show the working tree's changes.
func EditTools(root string) ([]Tool, error) {
	r, err := NewRoot(root)
	if err != nil {
		return nil, err
	}
	return fileTools(r, lookupRipgrep(), true), nil
}

// WithEditRun returns EditTools plus the run tool, all on one working
// tree, so a command tests what the edit tools wrote.
//
// With limits.ToolHelper the tree is limits.Dir and no file tool touches
// it from this process: each call starts the helper there the way a
// command is started (launcher, other user, limits, guards, reaping) and
// takes its answer as text. That is required with limits.Credential,
// since this process must not open, let alone follow, what that user can
// write. Without a helper the tree is root and the tools work in-process,
// which needs commands that run there as this user.
func WithEditRun(root string, limits RunLimits) ([]Tool, error) {
	r, err := NewRoot(root)
	if err != nil {
		return nil, err
	}
	if limits.Credential != nil && (limits.Home == "" || limits.Dir == "") {
		return nil, errors.New("agent: run as another user needs a Dir and a Home that user owns")
	}
	if len(limits.ToolHelper) > 0 {
		if limits.Dir == "" {
			return nil, errors.New("agent: a tool helper needs the Dir it works in")
		}
		run := newRunTool(r, limits)
		run.shared = true
		// Only the names, descriptions and schemas are used here; the
		// helper builds its own tools on the real tree.
		defs := fileTools(Root{}, "", true)
		tools := make([]Tool, 0, len(defs)+1)
		for _, d := range defs {
			tools = append(tools, &helperTool{def: d, run: run})
		}
		return append(tools, run), nil
	}
	if limits.Credential != nil {
		return nil, errors.New("agent: editing a working tree another user owns needs a ToolHelper")
	}
	if limits.Dir != "" && filepath.Clean(limits.Dir) != r.Dir() {
		return nil, errors.New("agent: without a ToolHelper the commands must run in the tree the edit tools change")
	}
	run := newRunTool(r, limits)
	run.shared = true
	return append(fileTools(r, lookupRipgrep(), true), run), nil
}

// fileTools are the tools that work on files and history; edit adds the
// three that change files and git_diff's working tree mode.
func fileTools(r Root, rg string, edit bool) []Tool {
	tools := []Tool{
		readFileTool(r), listDirTool(r), grepTool(r, rg),
		gitDiffTool(r, edit), gitLogTool(r), gitBlameTool(r),
	}
	if edit {
		tools = append(tools, editFileTool(r), writeFileTool(r), deleteFileTool(r))
	}
	return tools
}
