// Package agent runs one tool-calling conversation with a language model over
// a cloned repository and ends with a single schema-checked JSON result. The
// runner container uses it for every feature.
//
// # Loop
//
// Loop sends the system and user prompt plus the tools to an OpenAI-compatible
// endpoint (package llm) and executes the tool calls it gets back. The model
// ends the run by calling the built-in finish tool whose arguments are the
// result; they are validated against the feature's JSON Schema and, if
// invalid, sent back with the list of problems for a bounded number of
// retries. The server validates the result again before publishing anything:
// the loop's validation is there to give the model a chance to correct itself,
// not a security boundary.
//
// Models are often small and self-hosted, so the loop assumes sloppy calls:
//   - Arguments that are empty, fenced in markdown, string-wrapped or not
//     JSON are repaired or reported back; unknown tools get the list of
//     real ones. A run of malformed calls ends it (StopInvalidCalls).
//   - A tool error is a message to the model, never a failure of the run.
//   - The n-th identical call is answered with a warning (default 3) and the
//     m-th ends the run (default 5).
//   - A reply without a tool call is nudged; after MaxNudges it ends the run.
//   - Old tool output is cut to fit the context window (compaction at 70% of
//     Limits.ContextTokens), calibrated against the token counts the endpoint
//     reports. Step, token and wall-clock caps bound the rest.
//
// Every end is a typed StopReason in the Outcome; only a misconfigured Loop
// returns an error from Run. An endpoint failure is StopLLMError with the
// llm error attached, so the caller can distinguish a bad key from a quota.
//
// # Tools
//
// ReadOnlyTools gives read_file, list_dir, grep, git_diff, git_log and
// git_blame; WithRun adds run for reproduction jobs. All file paths go
// through Root.Resolve, which refuses "..", absolute paths elsewhere and
// symlinks that leave the checkout, and also refuses .git because its config
// can hold clone credentials. Git tools run with user and system
// configuration disabled and with refs that cannot become options.
//
// The run tool is a shell and therefore not path-confined. Its protection is
// the process around it: a scrubbed environment (no OAS_*, OPENAI_*, forge or
// cloud variables, nothing named like a credential, nothing containing the
// configured secrets), a private scratch HOME, hard limits set before the
// command's text runs (core 0, file size, open files, CPU time, processes;
// a process without capabilities cannot raise a hard limit), an optional
// disk guard that kills the command once the working copy grows past a
// cap, a process-group kill at the wall-clock timeout and after every
// command (as another user also kill(-1) as that user, which catches setsid
// escapes, repeated until nothing of that user runs, reaping the orphans
// reparented to the runner so they do not count against the process
// limit), an optional
// time budget shared by all commands, and a capped, secret-masked output. The
// container it runs in must not hold forge write credentials. Toolchain
// locations such as GOPATH or CARGO_HOME have to be set explicitly in the
// runner image because HOME is not the user's.
//
// # Prompts
//
// Fence wraps untrusted text (issue and PR bodies, comments, repository
// guidance) in marker lines and breaks up any marker inside the text, and
// UntrustedNotice tells the model to treat fenced text as data; the loop
// adds ToolDataNotice to every system prompt, because tool results are
// unfenced and may be written by the same third parties. LoadGuidance
// reads size-capped AGENTS.md, CLAUDE.md and CONTRIBUTING.md from the
// checkout.
//
// # Schema subset
//
// CompileSchema supports type, enum, required, properties,
// additionalProperties, items, minItems, maxItems, minLength, maxLength,
// pattern, minimum and maximum, and rejects any other constraint keyword
// instead of silently ignoring it.
//
// Package agenttest holds the scripted fake endpoint used by the tests here
// and by the feature tests of later phases.
package agent
