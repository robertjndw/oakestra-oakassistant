package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
)

const (
	// helperTimeout bounds one file tool call through the helper; the
	// slowest of them, a git call, gives up after gitTimeout.
	helperTimeout = gitTimeout + 30*time.Second
	// maxHelperArgs and maxHelperReply bound what crosses the pipe in
	// either direction. A reply is at most a tool output (64 KiB of git,
	// 48 KiB of a file) plus JSON escaping.
	maxHelperArgs  = 4 << 20
	maxHelperReply = 1 << 20
)

// helperReply is what ServeTool writes for one call.
type helperReply struct {
	// Done tells an answer from output that merely parses as JSON.
	Done   bool   `json:"done"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
	// ArgError marks an error as the tool's complaint about its arguments.
	ArgError bool `json:"arg_error,omitempty"`
}

// ServeTool is the helper's side of RunLimits.ToolHelper: it runs the
// file tool name of the edit tool set on the tree at root, with the JSON
// arguments read from in, and writes one JSON reply to out. It returns an
// error only when it could not answer at all; a tool's own failure is
// part of the reply.
func ServeTool(ctx context.Context, root, name string, in io.Reader, out io.Writer) error {
	r, err := NewRoot(root)
	if err != nil {
		return err
	}
	var tool Tool
	for _, t := range fileTools(r, lookupRipgrep(), true) {
		if t.Name() == name {
			tool = t
		}
	}
	if tool == nil {
		return fmt.Errorf("agent: no file tool named %q", name)
	}
	args, err := io.ReadAll(io.LimitReader(in, maxHelperArgs+1))
	if err != nil {
		return err
	}
	if len(args) > maxHelperArgs {
		return errors.New("agent: the tool arguments are too large")
	}
	reply := helperReply{Done: true}
	reply.Output, err = safeCall(ctx, tool, args)
	if err != nil {
		reply.Output, reply.Error = "", err.Error()
		_, reply.ArgError = errors.AsType[*ArgError](err)
	}
	return json.NewEncoder(out).Encode(reply)
}

// helperTool is a file tool whose calls run in a helper process on the
// working tree the run tool's commands use. Everything that comes back is
// text for the model, exactly like a command's output: the helper runs as
// the commands' user in a tree they can write, so its reply proves
// nothing.
type helperTool struct {
	def Tool
	run *runTool
}

func (t *helperTool) Name() string            { return t.def.Name() }
func (t *helperTool) Description() string     { return t.def.Description() }
func (t *helperTool) Schema() json.RawMessage { return t.def.Schema() }

func (t *helperTool) Call(ctx context.Context, args json.RawMessage) (string, error) {
	if len(args) > maxHelperArgs {
		return "", argErrorf("the arguments are larger than %d MiB", maxHelperArgs>>20)
	}
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	home, err := t.run.scratchHome()
	if err != nil {
		return "", fmt.Errorf("%s: scratch home: %w", t.Name(), err)
	}
	stdout := &cappedBuffer{max: maxHelperReply}
	stderr := newHeadTail(300, 300)
	// exec keeps the shell's limits and puts the helper in its place; $0
	// is a name for error messages only.
	argv := append(append([]string{t.Name()}, t.run.limits.ToolHelper...), t.Name())
	res, err := t.run.start(ctx, home, execSpec{script: `exec "$@"`, args: argv, stdin: args,
		stdout: stdout, stderr: stderr, timeout: helperTimeout})
	if err != nil {
		return "", err
	}
	notes := ""
	if res.cleanup != "" {
		notes += "\n[" + cleanupNotice(res.cleanup) + "]"
	}
	if res.note != "" {
		notes += "\n[" + res.note + "]"
	}
	switch {
	case res.guardMsg != "":
		return "", fmt.Errorf("%s was stopped after %s: %s%s", t.Name(), res.took, res.guardMsg, notes)
	case res.timedOut:
		return "", fmt.Errorf("%s timed out after %s%s", t.Name(), helperTimeout, notes)
	}
	var reply helperReply
	if stdout.over || json.Unmarshal(stdout.buf, &reply) != nil || !reply.Done {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" && res.err != nil {
			detail = res.err.Error()
		}
		return "", fmt.Errorf("%s could not run in the working tree: %s%s", t.Name(),
			llm.Redact(preview(detail, 300), t.run.limits.Secrets...), notes)
	}
	if reply.Error != "" {
		msg := llm.Redact(reply.Error, t.run.limits.Secrets...) + notes
		if reply.ArgError {
			return "", &ArgError{Msg: msg}
		}
		return "", errors.New(msg)
	}
	return llm.Redact(reply.Output, t.run.limits.Secrets...) + notes, nil
}

// cappedBuffer keeps the first max bytes written to it and remembers
// whether there were more, so a reply that is too long is refused instead
// of parsed half.
type cappedBuffer struct {
	max  int
	buf  []byte
	over bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	room := b.max - len(b.buf)
	if len(p) > room {
		b.over = true
		b.buf = append(b.buf, p[:max(room, 0)]...)
		return len(p), nil
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}
