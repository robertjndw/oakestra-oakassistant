package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
)

const resultSchema = `{"type":"object","required":["summary","severity"],"additionalProperties":false,
 "properties":{"summary":{"type":"string","maxLength":100},"severity":{"type":"string","enum":["low","high"]}}}`

const validResult = `{"summary":"all good","severity":"low"}`

type stubTool struct {
	name string
	fn   func(args json.RawMessage) (string, error)
}

func (s stubTool) Name() string            { return s.name }
func (s stubTool) Description() string     { return "stub " + s.name }
func (s stubTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (s stubTool) Call(_ context.Context, a json.RawMessage) (string, error) {
	return s.fn(a)
}

func echoTool() Tool {
	return stubTool{name: "echo", fn: func(a json.RawMessage) (string, error) { return "echo:" + string(a), nil }}
}

func newLoop(srv *agenttest.Server, tools ...Tool) *Loop {
	return &Loop{
		Client:       llm.New(llm.Config{BaseURL: srv.BaseURL(), Model: "m", MaxRetries: -1, Timeout: 10 * time.Second}),
		System:       "system prompt",
		User:         "user prompt",
		Tools:        tools,
		ResultSchema: json.RawMessage(resultSchema),
	}
}

func mustRun(t *testing.T, l *Loop) *Outcome {
	t.Helper()
	out, err := l.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestLoopFinishesOnValidFinish(t *testing.T) {
	srv := agenttest.New(t,
		agenttest.ToolTurn("echo", `{"x":1}`),
		agenttest.FinishTurn(` {"summary": "all good", "severity": "low"} `),
	)
	out := mustRun(t, newLoop(srv, echoTool()))
	if out.Stop != StopFinished || string(out.Result) != validResult {
		t.Fatalf("stop = %s (%s), result = %s", out.Stop, out.Detail, out.Result)
	}
	tr := out.Transcript
	if tr.Steps != 2 || tr.ToolCalls != 1 || tr.PromptTokens == 0 || tr.CompletionTokens != 20 || len(tr.Calls) != 1 || tr.Calls[0].Tool != "echo" {
		t.Fatalf("transcript = %+v", tr)
	}
	reqs := srv.Requests()
	if got := strings.Join(reqs[0].ToolNames(), ","); got != "echo,finish" {
		t.Fatalf("tools offered = %s", got)
	}
	msgs := reqs[1].Decoded()
	if msgs[0].Role != "system" || !strings.Contains(msgs[0].Content, "system prompt") || !strings.Contains(msgs[0].Content, "finish") {
		t.Fatalf("system message = %+v", msgs[0])
	}
	// Tool output is unfenced and, in a review, written by the author.
	if !strings.Contains(msgs[0].Content, ToolDataNotice) {
		t.Errorf("system message lacks the tool data notice: %q", msgs[0].Content)
	}
	if got := reqs[1].LastToolContent(); got != `echo:{"x":1}` {
		t.Fatalf("tool result shown to the model = %q", got)
	}
	if reqs[0].Model != "m" {
		t.Fatalf("model = %q", reqs[0].Model)
	}
}

func TestLoopToleratesSloppyFinishArguments(t *testing.T) {
	tests := []struct {
		name string
		turn agenttest.Turn
	}{
		{"markdown fence", agenttest.FinishTurn("```json\n" + validResult + "\n```")},
		{"string wrapped", agenttest.FinishTurn(`"{\"summary\":\"all good\",\"severity\":\"low\"}"`)},
		{"arguments as object", agenttest.Turn{ToolCalls: []agenttest.Call{{Name: "finish", Args: validResult}}, ArgsAsObject: true}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := mustRun(t, newLoop(agenttest.New(t, tc.turn)))
			if out.Stop != StopFinished || string(out.Result) != validResult {
				t.Fatalf("stop = %s (%s), result = %s", out.Stop, out.Detail, out.Result)
			}
		})
	}
}

func TestLoopSchemaInvalidFinishIsRetried(t *testing.T) {
	srv := agenttest.New(t,
		agenttest.FinishTurn(`{"summary":"x","severity":"critical"}`),
		agenttest.FinishTurn(`not json`),
		agenttest.FinishTurn(validResult),
	)
	out := mustRun(t, newLoop(srv))
	if out.Stop != StopFinished {
		t.Fatalf("stop = %s (%s)", out.Stop, out.Detail)
	}
	reqs := srv.Requests()
	if len(reqs) != 3 {
		t.Fatalf("requests = %d", len(reqs))
	}
	if fb := reqs[1].LastToolContent(); !strings.Contains(fb, "$.severity: must be one of") || !strings.Contains(fb, "Call finish again") {
		t.Fatalf("feedback after schema failure = %q", fb)
	}
	if fb := reqs[2].LastToolContent(); !strings.Contains(fb, "not a valid JSON object") {
		t.Fatalf("feedback after syntax failure = %q", fb)
	}
}

func TestLoopSchemaInvalidFinishFailsAfterRetries(t *testing.T) {
	srv := agenttest.New(t)
	srv.Fallback = agenttest.FinishTurn(`{"summary":"x"}`)
	l := newLoop(srv)
	l.Limits.MaxFinishRetries = 2
	out := mustRun(t, l)
	if out.Stop != StopInvalidResult || out.Result != nil {
		t.Fatalf("stop = %s, result = %s", out.Stop, out.Result)
	}
	// One initial attempt plus two retries.
	if got := len(srv.Requests()); got != 3 {
		t.Fatalf("requests = %d, want 3", got)
	}
	if !strings.Contains(out.Detail, "severity") {
		t.Fatalf("detail = %q", out.Detail)
	}
}

func TestLoopRepeatedCallsGuard(t *testing.T) {
	srv := agenttest.New(t)
	srv.Fallback = agenttest.ToolTurn("echo", `{"same":true}`)
	var calls int
	tool := stubTool{name: "echo", fn: func(json.RawMessage) (string, error) { calls++; return "same result", nil }}
	out := mustRun(t, newLoop(srv, tool))
	if out.Stop != StopRepeatedCalls {
		t.Fatalf("stop = %s (%s)", out.Stop, out.Detail)
	}
	// Calls 1 and 2 are plain, 3 and 4 carry the warning, the 5th is not executed.
	if calls != 4 {
		t.Fatalf("tool ran %d times, want 4", calls)
	}
	reqs := srv.Requests()
	if got := reqs[2].LastToolContent(); strings.Contains(got, "warning") {
		t.Fatalf("warned too early: %q", got)
	}
	if got := reqs[3].LastToolContent(); !strings.Contains(got, "call 3 with identical arguments") {
		t.Fatalf("no warning on the third call: %q", got)
	}
}

func TestLoopDifferentArgumentsAreNotRepeats(t *testing.T) {
	srv := agenttest.New(t)
	srv.Respond = func(_ agenttest.Request, i int) agenttest.Turn {
		if i < 8 {
			return agenttest.ToolTurn("echo", fmt.Sprintf(`{"n":%d}`, i))
		}
		return agenttest.FinishTurn(validResult)
	}
	if out := mustRun(t, newLoop(srv, echoTool())); out.Stop != StopFinished {
		t.Fatalf("stop = %s (%s)", out.Stop, out.Detail)
	}
}

func TestLoopNudgesWhenNoToolCall(t *testing.T) {
	srv := agenttest.New(t, agenttest.TextTurn("I think it is fine."), agenttest.FinishTurn(validResult))
	out := mustRun(t, newLoop(srv))
	if out.Stop != StopFinished {
		t.Fatalf("stop = %s (%s)", out.Stop, out.Detail)
	}
	msgs := srv.Requests()[1].Decoded()
	last := msgs[len(msgs)-1]
	prev := msgs[len(msgs)-2]
	if last.Role != "user" || !strings.Contains(last.Content, "without calling a tool") || prev.Role != "assistant" || prev.Content != "I think it is fine." {
		t.Fatalf("tail of the conversation = %+v / %+v", prev, last)
	}
}

func TestLoopNoToolCallGivesUpAfterNudges(t *testing.T) {
	srv := agenttest.New(t)
	srv.Fallback = agenttest.TextTurn("")
	l := newLoop(srv)
	l.Limits.MaxNudges = 2
	out := mustRun(t, l)
	if out.Stop != StopNoToolCall || len(srv.Requests()) != 3 {
		t.Fatalf("stop = %s, requests = %d", out.Stop, len(srv.Requests()))
	}
}

func TestLoopStepCap(t *testing.T) {
	srv := agenttest.New(t)
	srv.Respond = func(_ agenttest.Request, i int) agenttest.Turn {
		return agenttest.ToolTurn("echo", fmt.Sprintf(`{"n":%d}`, i))
	}
	l := newLoop(srv, echoTool())
	l.Limits.MaxSteps = 5
	out := mustRun(t, l)
	if out.Stop != StopMaxSteps || out.Transcript.Steps != 5 || len(srv.Requests()) != 5 {
		t.Fatalf("stop = %s, steps = %d, requests = %d", out.Stop, out.Transcript.Steps, len(srv.Requests()))
	}
	warned := false
	for _, m := range srv.Requests()[4].Decoded() {
		warned = warned || strings.Contains(m.Content, "Only 3 steps remain")
	}
	if !warned {
		t.Fatal("the model was not warned before the last steps")
	}
}

func TestLoopStepReminders(t *testing.T) {
	tests := []struct {
		steps int
		// at maps a reminder to the request (0-based) that first carries
		// it; -1 means it never comes.
		third, last int
	}{
		{steps: 5, third: -1, last: 2},
		{steps: 30, third: 20, last: 27},
		{steps: 80, third: 54, last: 72},
	}
	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.steps), func(t *testing.T) {
			srv := agenttest.New(t)
			srv.Respond = func(_ agenttest.Request, i int) agenttest.Turn {
				return agenttest.ToolTurn("echo", fmt.Sprintf(`{"n":%d}`, i))
			}
			l := newLoop(srv, echoTool())
			l.Limits.MaxSteps = tt.steps
			if out := mustRun(t, l); out.Stop != StopMaxSteps {
				t.Fatalf("stop = %s", out.Stop)
			}
			reqs := srv.Requests()
			if sys := reqs[0].Decoded()[0].Content; !strings.Contains(sys, fmt.Sprintf("at most %d steps", tt.steps)) {
				t.Errorf("the system prompt does not state the steps: %q", sys)
			}
			first := func(text string) int {
				for i, r := range reqs {
					for _, m := range r.Decoded() {
						if m.Role == "user" && strings.Contains(m.Content, text) {
							return i
						}
					}
				}
				return -1
			}
			if got := first("Start writing your result"); got != tt.third {
				t.Errorf("third-left reminder first in request %d, want %d", got, tt.third)
			}
			if got := first("steps remain. Call the finish tool now"); got != tt.last {
				t.Errorf("last reminder first in request %d, want %d", got, tt.last)
			}
		})
	}
}

func TestLoopToolOutputCapFollowsContext(t *testing.T) {
	big := stubTool{name: "big", fn: func(json.RawMessage) (string, error) { return strings.Repeat("x", 100<<10), nil }}
	tests := []struct {
		context int
		kib     int
	}{
		{0, 16},
		{8000, 4},
		{32000, 16},
		{64000, 32},
		{200000, 48},
	}
	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.context), func(t *testing.T) {
			srv := agenttest.New(t, agenttest.ToolTurn("big", `{}`), agenttest.FinishTurn(validResult))
			l := newLoop(srv, big)
			l.Limits.ContextTokens = tt.context
			if out := mustRun(t, l); out.Stop != StopFinished {
				t.Fatalf("stop = %s (%s)", out.Stop, out.Detail)
			}
			reqs := srv.Requests()
			if got := len(reqs[1].LastToolContent()); got < tt.kib<<10 || got > tt.kib<<10+100 {
				t.Errorf("tool result shown = %d bytes, want about %d KiB", got, tt.kib)
			}
			desc := reqs[0].Tools[0].Function.Description
			if !strings.Contains(desc, fmt.Sprintf("at most %d KiB", tt.kib)) {
				t.Errorf("description does not state the cap: %q", desc)
			}
		})
	}
}

func TestLoopSendsOutputCap(t *testing.T) {
	srv := agenttest.New(t, agenttest.FinishTurn(validResult))
	l := newLoop(srv)
	l.Limits.MaxCompletionTokens = 4096
	mustRun(t, l)
	if got := srv.Requests()[0].MaxTokens; got != 4096 {
		t.Errorf("max_tokens = %d, want 4096", got)
	}
}

func TestLoopToolErrorIsReportedNotFatal(t *testing.T) {
	boom := stubTool{name: "boom", fn: func(json.RawMessage) (string, error) { return "", errors.New("disk on fire") }}
	panicky := stubTool{name: "panicky", fn: func(json.RawMessage) (string, error) { panic("oh no") }}
	srv := agenttest.New(t,
		agenttest.ToolTurn("boom", `{}`),
		agenttest.ToolTurn("panicky", `{}`),
		agenttest.FinishTurn(validResult),
	)
	out := mustRun(t, newLoop(srv, boom, panicky))
	if out.Stop != StopFinished {
		t.Fatalf("stop = %s (%s)", out.Stop, out.Detail)
	}
	reqs := srv.Requests()
	if got := reqs[1].LastToolContent(); got != "error: disk on fire" {
		t.Fatalf("tool error shown as %q", got)
	}
	if got := reqs[2].LastToolContent(); !strings.Contains(got, "crashed") {
		t.Fatalf("panic shown as %q", got)
	}
	if !out.Transcript.Calls[0].Error || !out.Transcript.Calls[1].Error {
		t.Fatalf("calls = %+v", out.Transcript.Calls)
	}
}

func TestLoopRealToolErrorReachesModel(t *testing.T) {
	dir := gitRepo(t)
	tools, err := ReadOnlyTools(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := agenttest.New(t,
		agenttest.ToolTurn("read_file", `{"path":"../../etc/passwd"}`),
		agenttest.ToolTurn("read_file", `{"path":"a.txt","start_line":"2","end_line":2}`),
		agenttest.FinishTurn(validResult),
	)
	out := mustRun(t, newLoop(srv, tools...))
	if out.Stop != StopFinished {
		t.Fatalf("stop = %s (%s)", out.Stop, out.Detail)
	}
	reqs := srv.Requests()
	if got := reqs[1].LastToolContent(); !strings.Contains(got, "outside the repository") {
		t.Fatalf("escape feedback = %q", got)
	}
	if got := reqs[2].LastToolContent(); !strings.Contains(got, "2\tTWO") {
		t.Fatalf("read feedback = %q", got)
	}
}

func TestLoopMalformedCalls(t *testing.T) {
	t.Run("recovers", func(t *testing.T) {
		srv := agenttest.New(t,
			agenttest.ToolTurn("echo", `{"path":`),
			agenttest.ToolTurn("nope", `{}`),
			agenttest.ToolTurn("echo", ``),
			agenttest.FinishTurn(validResult),
		)
		out := mustRun(t, newLoop(srv, echoTool()))
		if out.Stop != StopFinished {
			t.Fatalf("stop = %s (%s)", out.Stop, out.Detail)
		}
		reqs := srv.Requests()
		if got := reqs[1].LastToolContent(); !strings.Contains(got, "not a valid JSON object") || !strings.Contains(got, "Expected arguments") {
			t.Fatalf("bad JSON feedback = %q", got)
		}
		if got := reqs[2].LastToolContent(); !strings.Contains(got, `unknown tool "nope"`) || !strings.Contains(got, "echo, finish") {
			t.Fatalf("unknown tool feedback = %q", got)
		}
		if got := reqs[3].LastToolContent(); got != "echo:{}" {
			t.Fatalf("empty arguments = %q", got)
		}
		// The broken JSON must not be echoed back to the endpoint.
		for _, m := range reqs[1].Decoded() {
			for _, tc := range m.ToolCalls {
				if !json.Valid([]byte(tc.Function.Arguments)) {
					t.Fatalf("invalid arguments replayed: %q", tc.Function.Arguments)
				}
			}
		}
	})
	t.Run("gives up", func(t *testing.T) {
		srv := agenttest.New(t)
		srv.Fallback = agenttest.ToolTurn("nope", `{}`)
		l := newLoop(srv, echoTool())
		l.Limits.MaxInvalidCalls = 3
		out := mustRun(t, l)
		if out.Stop != StopInvalidCalls || len(srv.Requests()) != 3 {
			t.Fatalf("stop = %s, requests = %d", out.Stop, len(srv.Requests()))
		}
	})
	t.Run("a good call resets the count", func(t *testing.T) {
		srv := agenttest.New(t,
			agenttest.ToolTurn("nope", `{}`), agenttest.ToolTurn("nope", `{}`),
			agenttest.ToolTurn("echo", `{}`),
			agenttest.ToolTurn("nope", `{}`), agenttest.ToolTurn("nope", `{}`),
			agenttest.FinishTurn(validResult),
		)
		l := newLoop(srv, echoTool())
		l.Limits.MaxInvalidCalls = 3
		if out := mustRun(t, l); out.Stop != StopFinished {
			t.Fatalf("stop = %s (%s)", out.Stop, out.Detail)
		}
	})
}

func TestTruncationHint(t *testing.T) {
	if got := truncationHint("length"); !strings.Contains(got, "cut off") {
		t.Fatal(got)
	}
	if truncationHint("stop") != "" {
		t.Fatal("hint without truncation")
	}
}

func TestLoopMultipleCallsInOneReply(t *testing.T) {
	srv := agenttest.New(t,
		agenttest.Turn{ToolCalls: []agenttest.Call{{Name: "echo", Args: `{"a":1}`}, {Name: "echo", Args: `{"a":2}`}}},
		agenttest.Turn{ToolCalls: []agenttest.Call{{Name: "echo", Args: `{"a":3}`}, {Name: "finish", Args: validResult}}},
	)
	out := mustRun(t, newLoop(srv, echoTool()))
	if out.Stop != StopFinished || out.Transcript.ToolCalls != 3 {
		t.Fatalf("stop = %s, tool calls = %d", out.Stop, out.Transcript.ToolCalls)
	}
	msgs := srv.Requests()[1].Decoded()
	var toolMsgs int
	for _, m := range msgs {
		if m.Role == "tool" {
			toolMsgs++
		}
	}
	if toolMsgs != 2 {
		t.Fatalf("tool messages = %d, want one per call", toolMsgs)
	}
}

func TestLoopEndpointErrors(t *testing.T) {
	tests := []struct {
		name string
		turn agenttest.Turn
		want error
		stop StopReason
	}{
		{"auth", agenttest.Turn{Status: 401, ErrCode: "invalid_api_key"}, llm.ErrAuth, StopLLMError},
		{"quota", agenttest.Turn{Status: 429, ErrCode: "insufficient_quota"}, llm.ErrQuota, StopLLMError},
		{"model", agenttest.Turn{Status: 404, ErrCode: "model_not_found"}, llm.ErrModelNotFound, StopLLMError},
		{"server", agenttest.Turn{Status: 500}, llm.ErrTransient, StopLLMError},
		{"context", agenttest.Turn{Status: 400, ErrMessage: "maximum context length is 10 tokens"}, llm.ErrContextLength, StopContextOverflow},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := agenttest.New(t)
			srv.Fallback = tc.turn
			out := mustRun(t, newLoop(srv))
			if out.Stop != tc.stop || !errors.Is(out.Err, tc.want) {
				t.Fatalf("stop = %s, err = %v", out.Stop, out.Err)
			}
		})
	}
}

func TestLoopWallClockAndCancel(t *testing.T) {
	t.Run("wall clock", func(t *testing.T) {
		srv := agenttest.New(t, agenttest.Turn{Block: true})
		l := newLoop(srv)
		l.Limits.WallClock = 150 * time.Millisecond
		out := mustRun(t, l)
		if out.Stop != StopTimeout {
			t.Fatalf("stop = %s (%s)", out.Stop, out.Detail)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		srv := agenttest.New(t, agenttest.Turn{Block: true})
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(100*time.Millisecond, cancel)
		out, err := newLoop(srv).Run(ctx)
		if err != nil || out.Stop != StopCancelled {
			t.Fatalf("out = %+v, err = %v", out, err)
		}
	})
}

func TestLoopTokenBudget(t *testing.T) {
	srv := agenttest.New(t)
	srv.Respond = func(_ agenttest.Request, i int) agenttest.Turn {
		return agenttest.Turn{PromptTokens: 1000, ToolCalls: []agenttest.Call{{Name: "echo", Args: fmt.Sprintf(`{"n":%d}`, i)}}}
	}
	l := newLoop(srv, echoTool())
	l.Limits.MaxTotalTokens = 2500
	out := mustRun(t, l)
	if out.Stop != StopTokenBudget || out.Transcript.Steps != 3 {
		t.Fatalf("stop = %s, steps = %d", out.Stop, out.Transcript.Steps)
	}
}

func TestLoopCompactsOldToolOutput(t *testing.T) {
	big := stubTool{name: "big", fn: func(a json.RawMessage) (string, error) {
		return "HEAD" + string(a) + strings.Repeat("filler ", 1500), nil
	}}
	srv := agenttest.New(t)
	srv.Respond = func(_ agenttest.Request, i int) agenttest.Turn {
		if i < 8 {
			return agenttest.ToolTurn("big", fmt.Sprintf(`{"n":%d}`, i))
		}
		return agenttest.FinishTurn(validResult)
	}
	l := newLoop(srv, big)
	l.Limits.ContextTokens = 6000
	// The context-sized default would cut each result before compaction
	// gets to it.
	l.Limits.MaxToolOutputBytes = 16 << 10
	out := mustRun(t, l)
	if out.Stop != StopFinished {
		t.Fatalf("stop = %s (%s)", out.Stop, out.Detail)
	}
	reqs := srv.Requests()
	first := reqs[0].Decoded()
	if first[len(first)-1].Content == "" {
		t.Fatal("no user prompt")
	}
	final := reqs[len(reqs)-1].Decoded()
	var tools []string
	for _, m := range final {
		if m.Role == "tool" {
			tools = append(tools, m.Content)
		}
	}
	if len(tools) != 8 {
		t.Fatalf("tool messages = %d", len(tools))
	}
	if !strings.Contains(tools[0], "older tool output cut") || len(tools[0]) > 600 {
		t.Fatalf("oldest tool output was not compacted (%d bytes)", len(tools[0]))
	}
	if strings.Contains(tools[len(tools)-1], "older tool output cut") || len(tools[len(tools)-1]) < 5000 {
		t.Fatalf("newest tool output must stay intact (%d bytes)", len(tools[len(tools)-1]))
	}
	// Compaction keeps tool calls and their answers paired.
	calls := 0
	for _, m := range final {
		calls += len(m.ToolCalls)
	}
	if calls != len(tools) {
		t.Fatalf("%d tool calls but %d tool messages", calls, len(tools))
	}
}

func TestLoopContextOverflowWhenPromptCannotFit(t *testing.T) {
	srv := agenttest.New(t)
	l := newLoop(srv)
	l.User = strings.Repeat("a long prompt ", 2000)
	l.Limits.ContextTokens = 500
	out := mustRun(t, l)
	if out.Stop != StopContextOverflow || len(srv.Requests()) != 0 {
		t.Fatalf("stop = %s, requests = %d", out.Stop, len(srv.Requests()))
	}
}

func TestLoopCapsToolOutput(t *testing.T) {
	huge := stubTool{name: "huge", fn: func(json.RawMessage) (string, error) { return strings.Repeat("0123456789", 5000), nil }}
	srv := agenttest.New(t, agenttest.ToolTurn("huge", `{}`), agenttest.FinishTurn(validResult))
	l := newLoop(srv, huge)
	l.Limits.MaxToolOutputBytes = 1000
	mustRun(t, l)
	got := srv.Requests()[1].LastToolContent()
	if len(got) > 1100 || !strings.Contains(got, "bytes omitted") {
		t.Fatalf("tool output was %d bytes", len(got))
	}
}

func TestLoopMisconfiguration(t *testing.T) {
	srv := agenttest.New(t)
	tests := []struct {
		name string
		mut  func(l *Loop)
	}{
		{"no client", func(l *Loop) { l.Client = nil }},
		{"bad schema", func(l *Loop) { l.ResultSchema = json.RawMessage(`{"oneOf":[]}`) }},
		{"non-object schema", func(l *Loop) { l.ResultSchema = json.RawMessage(`{"type":"string"}`) }},
		{"reserved tool name", func(l *Loop) { l.Tools = []Tool{stubTool{name: "finish"}} }},
		{"duplicate tool", func(l *Loop) { l.Tools = []Tool{echoTool(), echoTool()} }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			l := newLoop(srv)
			tc.mut(l)
			if _, err := l.Run(t.Context()); err == nil {
				t.Fatal("misconfigured loop ran")
			}
		})
	}
}

func TestLoopDoesNotSendAuthorizationWithoutKey(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-must-not-leak")
	srv := agenttest.New(t, agenttest.FinishTurn(validResult))
	mustRun(t, newLoop(srv))
	if h := srv.Requests()[0].Header.Get("Authorization"); h != "" {
		t.Fatalf("Authorization = %q", h)
	}
}
