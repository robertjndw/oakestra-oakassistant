// Package workflow defines, parses, validates and renders workflow
// definitions: when a workflow starts, whether it should, and which steps
// it runs. It is pure: no database, no network, no engine. It imports only
// the standard library and go.yaml.in/yaml/v3, so the engine, the admin
// API and tests can all share it.
//
// # Format
//
// The canonical form is JSON (Definition.Encode): struct order, mapping
// keys sorted, every default filled in (once_per, if_running, a wait's
// on_timeout, an end's outcome, an ask's threshold), whole numbers as
// integers and durations in their largest whole unit. Decode accepts JSON
// (DecodeJSON) or YAML (DecodeYAML) into the same structure; EncodeYAML
// exports it again, and a decode of the export gives the same canonical
// JSON. Decoding is strict: unknown keys (letter case counts), wrong
// shapes, duplicate keys, documents over MaxDocumentBytes, nesting deeper
// than 32 or more than 20000 values are errors. YAML anchors and aliases,
// merge keys, tags beyond the core ones, keys that are not text and
// several documents in one are refused, which rules out alias bombs.
// Errors are Problems: every problem found, each with a path such as
// steps[2].with.title and a sentence for the admin.
//
//	name: Docs follow-up
//	repositories: [github:oakestra/oakestra]   # connection:owner/name
//	triggers: [{event: pull.opened}]           # or {command: fix, on: issue}
//	once_per: item                             # item, head or event
//	if_running: skip                           # skip or replace
//	cancel_on: {stopped: [{command: stop}]}    # case name: matchers
//	if: {field: item.draft, is: false}
//	steps:
//	  - id: write
//	    uses: agent
//	    with: {prompt: "Update the docs for {{ item.url }}", tools: edit}
//	finally:
//	  - {uses: forge.comment, if: {field: run.state, is: failed}, with: {body: "{{ run.reason }}"}}
//
// A matcher names an event from the catalog or a comment command. In
// triggers, on narrows a command or comment to issues or pull requests and
// once_per overrides the workflow's dedupe scope for that trigger (a
// command usually runs once per event, an automatic trigger once per
// item). In cancel_on and wait cases a matcher is about the run's item, or
// with of about the comment or pull request an earlier step posted or
// opened; from narrows who may cause it to listed logins, on top of the
// write access that commands, reactions and feedback always need. early
// (commands in wait cases only) also takes a command that arrived while
// the run was busy before the wait opened: the engine keeps it for the run
// and offers such commands, oldest first, when the wait opens, each once;
// without early a command that finds no open wait is refused. It never
// belongs on an approval, which would approve something nobody saw. Watched
// events (comment.thumbs_up, pull.feedback) arrive through no forge event:
// the engine looks for them after each poll, so they only work in a wait,
// always with of. workflow.started is the trigger that lets another
// workflow's start_workflow step start this one.
//
// # Steps
//
// The agent step type runs a task the author writes: repository (checked
// out at its default branch head; the run's when left out), tools (read,
// run, edit, edit_run; what the job gets is the server's decision for that
// repository), context (item, item.diff, item.comments: what the server
// fetches about the run's item, fenced and capped), prompt (fenced) and
// output, a literal mapping of at most 20 field names to string, integer,
// number, boolean or list<string> (decisions is reserved). Its output
// output has those fields and is model text, never rendered; changes
// exists only with tools edit or edit_run. item.diff on a workflow that
// only triggers on issues is a problem.
//
// Problems name their place and say what to do: an unknown step type,
// input or step id suggests the closest one and lists the others, a field
// that does not exist lists the fields there are (for an agent's output,
// the declared ones), a templated repository says to write
// connection:owner/name, an ask without a question shows one.
//
// An output marked Rendered in the catalog is text a step type composed
// itself (the triage and enrichment comments): a step that posts it may take
// it as written, while any other text is defused first. Whether an input is
// that text is decided by where the value comes from, never by its content.
//
// A step is exactly one of uses (a step type from the catalog, with its
// inputs under with), wait, repeat or end; the last three are control
// steps the engine handles and need an id. Every step may have an if; a
// step whose if is false is skipped. A step type step may set on_failure:
// continue, so its failure only marks it failed instead of failing the run.
//
//   - wait: parks the run until one of its cases (for) matches; the case's
//     name becomes steps.<id>.outcome and the event steps.<id>.event. The
//     timeout is required, 1m to 365d. When it passes, on_timeout end (the
//     default) ends the run as cancelled with run.outcome timeout and
//     run.step the wait's id; continue goes on with outcome timeout.
//   - repeat: runs its steps at most max (1 to 100) times, until its until
//     condition holds after an iteration. Its outcome is until or max.
//     cancel_on on a repeat cancels the run only while it is inside it
//     (fix issue: closing the issue while planning).
//   - end: ends the run early, as done, failed or cancelled, with an
//     outcome (run.outcome) and a reason (run.reason). This is how a step's
//     verdict stops a workflow: the step type declares outcomes (fix.plan:
//     planned or cannot_plan) and an end step with an if acts on it.
//
// The run ends as done after its last step. finally runs after done,
// failed and cancelled (not after a skipped run), only with step types; a
// failing finally step does not change the run's state. In finally run
// holds state, outcome (done, failed, cancelled for a step that cancelled
// itself, timeout, a cancel_on case name or an end step's outcome),
// reason, step (the id of the step that ended the run or was running) and
// event (what cancelled it).
//
// # Settings
//
// settings holds the workflow's fixed values, in the order written (at most
// MaxSettings, names of lower-case letters, digits and _). A setting is its
// value alone (short form: true or false is boolean, a number number, text
// text or longtext when it has a line break, a list of text list) or a
// mapping with value and type plus label, help, group, min and max
// (numbers), max_length, max_items and options (choice, each a value and a
// label). The types are SettingTypes: boolean, number, integer, text,
// longtext, choice, label, labels, list, logins and map; each bounds its
// value's length and count, and the value must fit its type and bounds.
// The canonical form writes a setting short when nothing but its value is
// set and its type is the one the value implies.
//
// Settings are constants: Expand replaces every "{{ settings.<name> }}"
// before anything else looks at the definition, once, without reading a
// value as a template. An exact reference takes the typed value, one inside
// text its text (scalars only), and a list setting placed as an element of
// a list is spliced into it. References work in any step input (a literal
// one too: the expansion is the literal), in from (logins or text), in a
// wait's timeout ("{{ settings.days }}d"), in a condition's is, in and
// contains, and a condition may test field: settings.<name>. A condition
// that only looks at settings is decided by the expansion (Condition.Const):
// a step it switches off stays in the definition, marked (Step.SwitchedOff),
// and the engine records it as skipped with its own sentence. A matcher (a
// trigger, a cancel_on or wait case entry) may have an if that only looks at
// settings; when it is false the matcher is not there at all, so a switched
// off trigger never starts or stores a run. A value holding "{{" is refused
// where it would become a template; only a verbatim input (review.post's
// layouts) takes it as written.
//
// Storage, export and the API keep the definition as written, settings and
// references included. Validate expands first and runs every rule on the
// result, so a setting cannot carry what an input would refuse; a problem
// the expansion causes points at the setting's value and names where it is
// used. UnusedSettings lists settings nothing refers to (a warning for the
// engine, not a problem).
//
// # References and templates
//
// "{{ path }}" is a lookup only: no expressions, filters or functions. A
// value that is exactly one template takes the value with its type (an
// object, a list, a number); templates inside text become text, and only
// scalar types may be placed there. Text that holds "{{" must be a valid
// template; verbatim inputs (the review layouts, which have placeholders
// of their own) are used as written. Fenced inputs (text that reaches a
// model's prompt: the agent's prompt, fix.plan's note and change_request)
// resolve to a list of Part instead of one string: the author's text, and
// each templated value whole with its path, so the runner kit fences every
// value as untrusted and a title can never read as instructions. Object
// inputs that reach a prompt (plans, pull requests, events) are values
// anyway and say in their descriptions that they are untrusted data.
// Paths start with:
//
//   - event and item: what started the run. item is typed issue or pull
//     when every trigger agrees, item (pull request fields missing on
//     issues) otherwise.
//   - steps.<id>: a step's record: state (done, skipped, failed), outcome
//     where the step has one, and its outputs. A step can only read steps
//     before it in document order that are not repeats still running
//     around it. After a repeat, its steps read as their last iteration.
//     finally may read every step.
//   - loop.index (from 0) and loop.previous.<id>, a step of the innermost
//     repeat's previous iteration, which is how a plan sees the previous
//     plan and the change asked of it.
//   - run: only in finally.
//
// At run time a missing value is a *MissingError, which says whether its
// step was skipped. A required input whose value is missing skips its step
// (and so on down the chain); an optional one falls back to its default or
// stays unset (ResolveInputs).
//
// # Conditions
//
// A condition is all, any, not, a field check (field plus exactly one of
// is, in, contains, exists, gt, gte, lt, lte) or ask. Text compares
// without regard to case, as labels and logins do on the forges. A missing
// value only satisfies exists: false. Field checks are free and always
// settle first; ask questions go to the decision model (threshold 0.7 by
// default) only when the free checks cannot decide, in order and stopping
// as soon as the result is known (Evaluate with the caller's AskFunc).
// ask is only allowed in the workflow's if, at most 5 per workflow, with
// its question written out: the engine asks once per run and keeps the
// answer.
//
// # Validation
//
// Validate checks a decoded definition against a Catalog and returns all
// problems, on its expansion (see Settings). Besides shapes, names, bounds and the reference rules above,
// it enforces that where a step writes is configuration and what it
// writes may be data: literal inputs (repository, branch prefix, protected
// paths, command names, approvers, label lists, the admins' instructions,
// the workflow to start) refuse templates, so untrusted text can never
// redirect a write or reach the model as trusted text. Types do the rest:
// a login or branch is text, but text (a model's output) never becomes a
// login or branch, so a model cannot choose whom to assign or where to
// push. Checks that need outside data are the caller's: Repositories lists
// what a definition reads and writes (private to public flows, existing
// repositories) and ListensTo tells who listens to
// issue.assigned_to_assistant; both take the expanded definition.
//
// # Catalog and templates
//
// Builtin is the catalog of events (each with the forge event kind it comes
// from), step types with typed inputs (required, default, literal, verbatim,
// enum, bounds, format) and outputs, and the object types templates can look
// into. It is plain JSON-serialisable data; the step implementations are
// registered by id elsewhere. Templates returns the built-in definitions
// (templates/*.yaml): review, triage, enrichment and fix-issue. Their options
// are settings with a label and help. With the defaults they only comment; one
// setting lets each do more (review: request_changes, triage and enrichment:
// apply_changes, fix issue: after_plan stop, ask or build).
package workflow
