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
// A connection's name may hold spaces and colons (ConnectionNameProblem says
// what it may not: leading or trailing space, control characters, "{{", more
// than 100 characters); ParseRepository splits a reference at its last colon.
//
// Errors are Problems: every problem found, each with a path such as
// steps[2].with.title and a sentence for the admin.
//
//	name: Docs follow-up
//	triggers:
//	  - repository:
//	      repositories: [github:oakestra/oakestra] # connection:owner/name
//	      events: [{event: pull.opened}]           # or {command: fix, on: issue}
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
// A trigger is a repository trigger or an event trigger. A repository
// trigger (repository: {repositories, events}) names the repositories it
// listens to and its matchers, events with an item and comment commands; it
// may have an id of its own. A workflow may have
// several, on other repositories or with other events, and each starts runs
// only on the repositories it names. No repositories is no problem here (a
// template or a draft has none); the engine refuses it on an enabled
// workflow. Any other trigger names an event without an item (webhook,
// schedule, manual) and keeps the matcher's shape (id, event, with).
// Definition.Listeners is the flat view of the repository triggers'
// matchers with their trigger index and path, ListenedRepositories the
// union of their repositories.
//
// The older form, repositories at the top and matchers with an item
// directly among the triggers, is still read, since stored versions never
// change and runs pin them: Decode lifts it into one repository trigger at
// index 0, with the triggers without an item after it. It is never written.
//
// A matcher names an event from the catalog or a comment command. Among a
// repository trigger's events, on narrows a command or comment to issues or
// pull requests and once_per overrides the workflow's dedupe scope for that
// matcher (a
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
// itself (the enrichment comment, a fix's pull request text): a step that posts it may take
// it as written, while any other text is defused first. Whether an input is
// that text is decided by where the value comes from, never by its content.
//
// A step is exactly one of uses (a step type from the catalog, with its
// inputs under with), wait, repeat, end, branch or parallel; wait, repeat
// and end are control steps the engine handles and need an id. Every step
// may have an if; a step whose if is false is skipped. A step type step may
// set on_failure: continue, so its failure only marks it failed instead of
// failing the run.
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
//   - branch: cases (1 to MaxBranchCases, each a name in the id pattern,
//     an if and steps) and else. The first case whose if holds is taken,
//     else the else steps, else nothing; the arm's name ("else" is
//     reserved, "" when nothing matched) is steps.<id>.outcome. Arms may be
//     empty and may hold waits, repeats and ends; an arm may not read the
//     steps of a sibling arm, and steps after the branch read only what the
//     arm taken produced. Paths are steps[i].branch.cases[j].steps[k] and
//     steps[i].branch.else[k].
//   - parallel: lanes (MinLanes to MaxLanes, each a unique name and at
//     least one step) that advance side by side, each in order. A lane may
//     not hold a wait, an end or another parallel at any depth (a repeat
//     is fine), may not read another lane's steps, and the same literal
//     value of an Exclusive input (forge.comment's marker) may not appear
//     in two lanes, since both would write one comment. Steps after the
//     parallel read every lane. Paths are steps[i].parallel.lanes[j].steps[k].
//   - end: ends the run early, as done, failed or cancelled, with an
//     outcome (run.outcome) and a reason (run.reason). This is how a step's
//     verdict stops a workflow: the step type declares outcomes (fix.plan:
//     planned or cannot_plan) and an end step with an if acts on it.
//
// The run ends as done after its last step. finally runs after done,
// failed and cancelled (not after a skipped run), only with step types,
// branches and parallels; a
// failing finally step does not change the run's state. In finally run
// holds state, outcome (done, failed, cancelled for a step that cancelled
// itself, timeout, a cancel_on case name or an end step's outcome),
// reason, step (the id of the step that ended the run or was running), uses
// (that step's type, missing for a wait, an end or a repeat) and event
// (what cancelled it).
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
// wait's timeout ("{{ settings.days }}d") and in a condition's is, in and
// contains. A condition on field
// settings.<name> is a problem at its field, and so is an if on a trigger
// or a matcher (a cancel_on or wait case entry); both say to delete the
// step or the event instead (SettingConditionProblem). Decode refuses them,
// and Expand refuses a condition on a setting built in code. So the
// expanded definition holds every step, trigger and matcher the written one
// does, in the same places, and the indexes of the repository triggers the
// engine stores per repository mean the same in both. A value holding "{{" is refused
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
// # Workflows without an item
//
// A trigger on an event whose source has no item (webhook, schedule,
// manual; EventType.HasItem false) makes runs without a repository and
// without an item. IsItemLess tells such a definition; Decode then defaults
// once_per to event and if_running to allow (runs go side by side; skip
// and replace stay available). Validate refuses mixing them with repository
// triggers, cancel_on (also in repeats), once_per item or
// head, item.* references, waits without of, step types that need the
// item (unless their on input names an item an earlier step produced) and
// step types that need a repository without their repository input naming
// one (an agent with workspace: none needs none, and then takes neither a
// repository nor tools). event.* is the name plus the fields of the
// triggers' events (EventType.Fields); a manual trigger's form fields
// (ParseFields, FillForm, TypeFields and TypeForm) are typed as declared.
// A webhook trigger needs an id (EventType.NeedsID); TriggerKey names every
// trigger (its id, or event#index).
//
// TypeData is data from outside, a webhook's body: assignable only to
// text, number and boolean inputs and prompt values, never to a login,
// label, branch, repository, issue, pull, command or an input with an enum
// or a format, not even inside templated text. Where a value's shape is
// only known at run time, ResolveInputs refuses a list or object for text
// and anything but a number or boolean for those inputs with a
// MismatchError, which fails the step with its sentence. Agents get such
// values fenced like every templated value, comments run them through
// SafeText, and an ask condition reads the event fenced and capped.
//
// # Catalog and templates
//
// A Catalog lists the events (each with its source, the forge event kind
// it comes from and the inputs a trigger on it may set under with), step
// types with typed inputs (required, default, literal, verbatim, enum,
// bounds, format) and outputs, and the object types templates can look
// into; events and step types also carry a title, category and lucide icon
// for a builder, and a step type what a run needs for it (Needs). Its
// triggers are the trigger nodes a builder offers: the repository trigger
// first (its events are every event with an item a run can start from; it
// requires a connection), then one per trigger without an item, named after
// its source. Step categories go from general to coding (StepCategories) and
// the step types come in that order; the catalog's groups (StepGroups) are the
// picker's tabs over those categories (AI, Flow control, Code and
// repositories, Messages and HTTP), and a step type may carry presets
// (StepPreset): complete, editable settings of its inputs. It is
// plain JSON-serialisable data. This package defines the events
// (Events), object types (ObjectTypes) and the inputs several step types
// share (InstructionsInput, OnInput, ProtectedPathsInput, ...), but no step
// type: each lives with its implementation in internal/steps, and
// internal/blocks hands them to NewCatalog. Tests of this package that need
// the full catalog are in package workflow_test for that reason.
//
// A trigger may have an id, unique among the triggers, and an event trigger
// may set its event's inputs under with, checked like a step's with
// (settings expand in it); an event without inputs takes no with, the
// events of a repository trigger take neither, and neither key exists
// outside triggers.
//
// Walk, WalkList and Step.Children are the one traversal of a step tree:
// every caller that visits nested steps (validation, expansion, the
// repositories a definition touches, the engine and the admin API) goes
// through them, so a new kind of container is added to Children alone.
// StepAt finds a step by the path the engine stores for it.
//
// Templates returns the built-in definitions (templates/*.yaml): review,
// triage, enrichment, the three fix templates and the general ones. What a
// template does is set by its steps and events, not by a setting: the triage and
// enrichment templates have no settings, and their YAML comments show the
// writing steps an author adds (the issue type, labels and assignee before
// the triage comment, the verdict label after the enrichment comment), as
// the review template's shows the events that review without being asked.
// Fixing an issue is three templates, each holding only what can run in
// it: plan-fix posts a plan and revises it, fix-issue waits for an approval
// before it builds, fix-now builds right away. A setting holds a value
// several places share or the author must fill in: review's
// request_changes, the fix templates' approvers, instructions,
// protected_paths, max_changed_files and plan_expiry_days; everything else
// is a step input, left out where it equals the default.
package workflow
