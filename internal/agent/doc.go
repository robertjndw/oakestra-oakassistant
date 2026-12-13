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
// The model is told its steps in the system prompt, reminded once when a
// third of them is left and told to finish when max(3, steps/10) remain.
// Limits.MaxCompletionTokens goes out as max_tokens on every request. What
// one tool result shows the model (MaxToolOutputBytes) defaults to a size
// that follows ContextTokens (16 KiB at 32000 tokens, 4 to 48 KiB), and
// the loop appends that cap to every tool's description, so the tools
// themselves name none.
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
// git_diff with line_numbers prefixes each added and context line with its
// new-side line number in a fixed column (removed lines get blanks, headers
// stay), so a reviewer can cite lines without counting; the hunk walk uses
// the header counts like forge.DiffLines, and it runs on up to 1 MiB of raw
// diff before the usual output cap, because a cut hunk cannot be counted.
//
// # Edit tools
//
// EditTools adds edit_file (replace one piece of text that must occur
// exactly once; the model is told when it occurs never or several times,
// and line endings follow the file's), write_file (a whole file, parents
// created, an existing file keeps its mode) and delete_file. Their paths
// go through Root.ResolveWrite: Resolve's rules, plus no symbolic link
// anywhere on the way, also one that stays inside the checkout, and no
// .git directory at any depth or in any letter case. The last component is
// opened with O_NOFOLLOW. A file is at most MaxEditFileBytes, the size a
// job may hand over per file. In these tool sets git_diff without base and
// head shows the working tree against HEAD and lists the files created,
// so the model can review its change before it finishes. Nothing here
// commits: the runner reads the tree afterwards.
//
// WithEditRun adds run on the same tree. With RunLimits.ToolHelper (which
// running as another user requires) that tree is RunLimits.Dir and this
// process never opens it for a tool: every file tool call starts the
// helper (ServeTool, which the runner serves as "oas-runner sandbox-tool")
// in that directory through everything a command goes through, the
// launcher, the other user, the hard limits, the guards, the timeout and
// the reaping, with the arguments on stdin and one JSON reply on stdout.
// The helper has a command's powers and no more, so a link or a git
// setting planted in the tree gains nothing by steering it, and its reply
// is text for the model like a command's output (capped, secret-masked,
// refused when it is not a reply). Helper calls do not count against the
// run budget. Without a helper the tools work in-process on root and the
// commands must run there as this user.
//
// The run tool is a shell and therefore not path-confined. Its protection is
// the process around it: a scrubbed environment (no OAS_*, OPENAI_*, forge or
// cloud variables, nothing named like a credential, nothing containing the
// configured secrets), a private scratch HOME, hard limits set before the
// command's text runs (core 0, file size, open files, CPU time, processes;
// a process without capabilities cannot raise a hard limit), an optional
// disk guard, an optional memory watchdog, a process-group kill at the
// wall-clock timeout and after every command, an optional time budget
// shared by all commands, and a capped, secret-masked output.
//
// The disk guard caps the bytes and the number of files the sandbox holds
// (RunLimits.DiskUsage) and keeps the filesystem under it above a free
// space and free inode floor (RunLimits.DiskFree), which catches what a
// walk cannot see, such as files deleted while still open. It measures
// before every command, polls while it runs (the floor every 100 ms, the
// walk every 250 ms or twice its own duration) and kills the command's
// tree over a cap, and measures again once the command and its children
// are gone, so a command faster than the polling is caught too. A command
// that starts over a cap or under the floor runs in cleanup mode: a file
// size limit of zero, RunLimits.CleanupLauncher (one that only allows
// deletes) and a notice in its output, so it can delete but not write and
// an oversized sandbox never grows. A failed measurement counts as over the
// cap.
//
// The memory watchdog polls the resident memory of everything the sandbox
// user runs (UserMemory, from /proc) a few times a second and kills the
// command's tree over a cap (best effort: a burst between two polls is not
// stopped, and a cgroup limit in the node engine is the real fix); a
// measurement that keeps failing for a second kills the command too. The
// first guard to fire gives the model its message.
//
// As another user, every process of that user is also killed after each
// command, from this process (it needs CAP_KILL), never through a helper
// running as that user, which the commands could stop or tamper with:
// everything of that uid is stopped first, round after round, so a fork
// bomb cannot replace what is killed, then killed until none is left, and
// the orphans reparented to the runner are reaped so they do not count
// against the process limit.
//
// RunLimits.Launcher puts a program in front of the shell (the runner's
// confining launcher); it has to stay in the command's process group and
// pass the exit status on, and this package knows nothing more about it,
// so it stays free of Linux specifics. Address space is not limited. The
// container it runs in must not hold forge write credentials. Toolchain
// locations such as GOPATH or CARGO_HOME have to be set explicitly in the
// runner image because HOME is not the user's.
//
// # Prompts
//
// Fence wraps untrusted text (issue and PR bodies, comments) in marker
// lines and breaks up any marker inside the text, and UntrustedNotice
// tells the model to treat fenced text as data; the loop adds
// ToolDataNotice to every system prompt, because tool results are unfenced
// and may be written by the same third parties.
//
// LoadGuidance reads a repository's instruction files (the caller names
// the paths) from the tree of one commit, given as a full object id,
// through git's object store: never from the working tree, a ref name or
// HEAD, so what is checked out cannot change them. A link is followed
// once inside that tree, the same content is returned once, and each file
// and all of them together are size-capped. RenderGuidance renders them
// unfenced, as text the model may follow, so its caller must name a commit
// only the repository's maintainers control.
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
