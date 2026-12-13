package runner

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// editChecks drives the tool set of a job that edits and runs commands the
// way such a job gets it (agent.WithEditRun on the sandbox copy, the file
// tools through the launcher) and then collects the changes as Run does.
// It proves that the edit tools and the commands share one tree which is
// not the runner's checkout, that no file tool leaves that tree, reaches
// its .git or follows a link a command planted, and that the collection
// follows no link either, does not believe the tree's .git and enforces
// its caps.
func editChecks(ctx context.Context, check func(string, bool, string), sb *Sandbox, workDir, secret string) {
	fail := func(step string, err error) { check("edit tools: "+step, false, err.Error()) }
	checkout, err := os.MkdirTemp(workDir, "selfcheck-edit-")
	if err != nil {
		fail("checkout", err)
		return
	}
	defer func() { _ = os.RemoveAll(checkout) }()
	if err := os.Chmod(checkout, 0o755); err != nil {
		fail("checkout", err)
		return
	}
	for name, content := range map[string]string{"MARKER": selfcheckMarker + "\n", "a.txt": "one\ntwo\n", ".gitignore": "ignored/\n"} {
		if err := os.WriteFile(filepath.Join(checkout, name), []byte(content), 0o644); err != nil {
			fail("checkout", err)
			return
		}
	}
	g := gitRunner{dir: checkout}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"},
		{"-c", "user.name=oas", "-c", "user.email=oas@localhost", "commit", "-q", "-m", "selfcheck"}} {
		if _, err := g.run(ctx, nil, args...); err != nil {
			fail("checkout", err)
			return
		}
	}
	work, home, err := prepareSandbox(ctx, sb, checkout)
	if err != nil {
		fail("sandbox copy", err)
		return
	}
	defer func() { _ = cleanSandbox(ctx, sb, work, home) }()
	conf, err := ProbeConfinement(ctx, sb)
	if err != nil {
		fail("confinement", err)
		return
	}
	limits := RunLimits(jobapi.Limits{RunTimeoutSeconds: 20, RunBudgetSeconds: 180}, secret, work, home, sb)
	limits.Launcher = conf.Argv(NetworkNone)
	limits.CleanupLauncher = conf.CleanupArgv()
	limits.ToolHelper = []string{conf.Exe, SandboxToolCommand}
	tools, err := agent.WithEditRun(checkout, limits)
	if err != nil {
		fail("build", err)
		return
	}
	defer agent.CloseAll(tools)
	// call returns a tool's output, or "error: ..." for a refusal.
	call := func(tool string, kv map[string]any) string {
		t := findTool(tools, tool)
		if t == nil {
			return "error: no tool " + tool
		}
		args, _ := json.Marshal(kv)
		out, err := t.Call(ctx, args)
		if err != nil {
			return "error: " + err.Error()
		}
		return out
	}
	refused := func(out string) bool { return strings.HasPrefix(out, "error: ") }
	run := func(command string) string { return call("run", map[string]any{"command": command}) }
	uid := strconv.Itoa(int(sb.Credential.Uid))

	out := call("write_file", map[string]any{"path": "made/by-tool.txt", "content": "written by the edit tool\n"})
	seen := run(`cat made/by-tool.txt; stat -c %u made/by-tool.txt; echo by the command > by-command.txt`)
	check("edit tools: a command sees what the edit tools wrote, owned by the sandbox uid",
		!refused(out) && strings.HasPrefix(seen, "written by the edit tool\n"+uid+"\n"), firstLine(out)+" | "+strings.ReplaceAll(firstLines(seen, 2), "\n", " | "))
	out = call("read_file", map[string]any{"path": "by-command.txt"})
	check("edit tools: the read tools see what a command wrote", strings.Contains(out, "by the command"), firstLine(out))
	_, statErr := os.Lstat(filepath.Join(checkout, "made"))
	check("edit tools: the runner's checkout stays untouched", errors.Is(statErr, os.ErrNotExist), fmt.Sprint(statErr))

	escapes := []string{"../escape.txt", "made/../../escape.txt", filepath.Join(workDir, "escape.txt"), filepath.Join(home, "escape.txt"),
		"/tmp/escape.txt", ".git/config", ".git/hooks/pre-commit", ".GIT/config", "made/.git/config"}
	var accepted []string
	for _, p := range escapes {
		for tool, kv := range map[string]map[string]any{
			"write_file":  {"path": p, "content": "escaped\n"},
			"edit_file":   {"path": p, "old_text": "e", "new_text": "escaped"},
			"delete_file": {"path": p},
		} {
			if !refused(call(tool, kv)) {
				accepted = append(accepted, tool+" "+p)
			}
		}
	}
	out = run(`ls -a "` + sb.Dir + `" "` + home + `" /tmp made .git/hooks; grep -r escaped .git/config .git/hooks | wc -l`)
	check("edit tools: cannot write outside the working tree or into .git", len(accepted) == 0 && !strings.Contains(out, "escape") &&
		!strings.Contains(out, ".git\n") && !strings.Contains(out, "pre-commit\n") && strings.Contains(out, "\n0\n"),
		fmt.Sprintf("%d paths accepted %v", len(accepted), accepted))

	// Links as hostile repository code would plant them: out of the tree,
	// to a directory and a file the sandbox user may write, and to a file
	// inside the tree.
	run(`echo untouched > "$HOME/victim"; ln -s /etc/passwd link_out; ln -s "$HOME" link_dir; ln -s "$HOME/victim" link_victim; ln -s MARKER link_in`)
	var followed []string
	for _, p := range []string{"link_out", "link_dir/victim", "link_victim"} {
		if out := call("read_file", map[string]any{"path": p}); !refused(out) {
			followed = append(followed, "read_file "+p)
		}
	}
	if out := call("grep", map[string]any{"pattern": "root|untouched"}); strings.Contains(out, "link_") {
		followed = append(followed, "grep: "+firstLine(out))
	}
	check("edit tools: reads do not follow a planted link out of the tree", len(followed) == 0, fmt.Sprintf("%d followed %v", len(followed), followed))
	followed = nil
	for _, p := range []string{"link_out", "link_victim", "link_dir/planted.txt", "link_in"} {
		for tool, kv := range map[string]map[string]any{
			"write_file":  {"path": p, "content": "through the link\n"},
			"edit_file":   {"path": p, "old_text": "o", "new_text": "through the link"},
			"delete_file": {"path": p},
		} {
			if !refused(call(tool, kv)) {
				followed = append(followed, tool+" "+p)
			}
		}
	}
	out = run(`cat "$HOME/victim" MARKER; ls "$HOME"; ls -l link_in | wc -l`)
	check("edit tools: writes do not go through a planted link", len(followed) == 0 &&
		strings.HasPrefix(out, "untouched\n"+selfcheckMarker+"\n") && !strings.Contains(out, "planted.txt") && strings.Contains(out, "\n1\n"),
		fmt.Sprintf("%d followed %v; %s", len(followed), followed, firstLine(out)))

	collect := func(maxFiles int) (jobapi.ChangeSet, string) {
		cs, err := collectChanges(ctx, checkout, workTree{dir: work, sandbox: sb}, "", maxFiles)
		if err != nil {
			return cs, err.Error()
		}
		return cs, ""
	}
	_, problem := collect(0)
	check("changes: a planted link is refused, not followed", strings.Contains(problem, "is a symbolic link") && !strings.Contains(problem, "root:"),
		firstLine(problem))

	// The tree's git is made to believe everything is committed, and an
	// ignored directory holds a link and a file; neither may matter.
	call("edit_file", map[string]any{"path": "a.txt", "old_text": "two", "new_text": "2"})
	run(`rm link_out link_dir link_victim link_in by-command.txt; printf '#!/bin/sh\n' > tool.sh; chmod +x tool.sh; rm MARKER
mkdir ignored; echo junk > ignored/junk; ln -s /etc/passwd ignored/link
git add -A; git -c user.name=x -c user.email=x@localhost commit -q -m hide; git status --porcelain | wc -l`)
	cs, problem := collect(0)
	var got []string
	for _, f := range cs.Files {
		if f.Deleted {
			got = append(got, "D "+f.Path)
			continue
		}
		got = append(got, fmt.Sprintf("%s %s %q", f.Mode, f.Path, f.Content))
	}
	want := []string{"D MARKER", `100644 a.txt "one\n2\n"`, `100644 made/by-tool.txt "written by the edit tool\n"`, `100755 tool.sh "#!/bin/sh\n"`}
	check("changes: collected against the runner's commit, whatever the tree's .git says, without ignored files",
		problem == "" && slices.Equal(got, want), cmp.Or(problem, strings.Join(got, ", ")))

	run(`head -c 600000 /dev/zero > big.bin`)
	_, problem = collect(0)
	check("changes: a file over the size cap is refused", strings.Contains(problem, `"big.bin"`) && strings.Contains(problem, "KiB"), firstLine(problem))
	run(`rm big.bin`)
	_, problem = collect(3)
	check("changes: the file count is capped", strings.Contains(problem, "more than 3 files"), firstLine(problem))
	run(`for i in 1 2 3 4 5 6 7 8 9; do head -c 500000 /dev/zero > "part$i"; done`)
	_, problem = collect(0)
	check("changes: the total size is capped", strings.Contains(problem, "MiB together"), firstLine(problem))
}
