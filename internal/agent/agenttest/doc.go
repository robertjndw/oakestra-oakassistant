// Package agenttest provides a scripted OpenAI-compatible server for tests
// of the llm client, the agent loop and the step types that run on top of
// it, and for the fake model of cmd/oas-fakeforge. It speaks just enough
// of the protocol (chat completions with tool calls, /models, error
// bodies, Retry-After) to exercise the real client over real HTTP, and it
// records every request so tests can assert on what the model was shown.
//
// The script is a list of Turns, one consumed per chat request. A test that
// needs to react to the conversation sets Server.Respond instead.
//
// New starts an httptest server that ends with the test; NewServer builds
// one without a listener or a testing.TB for a process that mounts
// Handler itself (set MaxRecorded there, so the request log stays
// bounded). Demo is a Respond func that makes every step type finish
// deterministically: the endpoint self-check's plain answer and tool
// call, then per agent run one real tool call and a schema-valid finish
// for the step type it recognises from the finish tool's required fields (a
// review with one finding on the first added line of the diff and one on
// a file outside it, a bug triage with one label and one assignee, a
// static bug enrichment). The fix kit is told apart by its "phase" field and
// its phase by the prompt's "Phase: ..." line: the plan names DemoOptions'
// AreaFile and a new test next to it, the implement phase reads, edits
// (DemoFixLine), writes DemoFixTestFile and calls git_diff before it
// finishes, and the feedback phase edits once more (DemoFeedbackLine) and
// answers each item of the prompt by its id: the first inline one fixed,
// the others with DemoAnswer. Any other finish tool, the generic agent
// step's whose fields the workflow author chose, is finished at once with
// a fixed value per required property (true, 1, the first enum value, an
// empty list, or "Scripted answer for <name>"). A request whose system
// prompt opens with AssistMarker (the workflow assistant's) gets
// DemoAssistAnswer: a small valid workflow in a code fence with one
// question.
//
// With Server.Decide set it also serves a decision model on /v1/systemone
// and /v1/decisions, recording each request (DecideRequests) in a shape
// that covers both routes; SetDecideStatus makes them fail (501 for a
// server without decision support). DemoDecide answers so that a Fast
// triage completes: type bug, yes to the one label it is given and to the
// missing version, a medium severity. DecisionModels are listed with the
// capability "decisions".
package agenttest
