package workflow

// Bound returns a pointer to v, for Input.Min and Input.Max.
func Bound(v float64) *float64 { return new(v) }

// The agent step's tools and context, as its inputs take them.
const (
	AgentToolsRead    = "read"
	AgentToolsRun     = "run"
	AgentToolsEdit    = "edit"
	AgentToolsEditRun = "edit_run"

	ContextItem     = "item"
	ContextDiff     = "item.diff"
	ContextComments = "item.comments"
)

var (
	// AgentTools are the values of the agent step's tools input.
	AgentTools = []string{AgentToolsRead, AgentToolsRun, AgentToolsEdit, AgentToolsEditRun}
	// AgentContext are the values of the agent step's context input.
	AgentContext = []string{ContextItem, ContextDiff, ContextComments}
)

// AgentEdits reports whether an agent step's tools value lets the model
// change files, so the step has a changes output.
func AgentEdits(tools string) bool { return tools == AgentToolsEdit || tools == AgentToolsEditRun }

// Bounds shared by several step types.
const (
	MaxInstructions   = 4000
	MaxLabelLength    = 100
	MaxBranchPrefix   = 50
	MaxProtectedPaths = 50
	MaxLabels         = 20
	MaxChangedFiles   = 100
	MaxListedLabels   = 100
	MaxCommentLength  = 65536
)

// InstructionsInput is the admins' guidance for what: it is taken as
// written, because guidance may talk about template languages, so {{ in it
// is ordinary text, and nothing a run reads can become text the model
// trusts.
func InstructionsInput(what string) Input {
	return Input{Name: "instructions", Type: TypeString, Literal: true, Verbatim: true, Default: "", MaxLength: MaxInstructions,
		Description: "The admins' guidance for " + what + ", shown to the model as trusted text after whichever task prompt holds."}
}

// OnInput is the optional item an action writes to.
func OnInput() Input {
	return Input{Name: "on", Type: "item", Description: "The issue or pull request to act on; the run's item when left out."}
}

// ProtectedPathsInput is the path prefixes a step never commits to.
func ProtectedPathsInput() Input {
	return Input{Name: "protected_paths", Type: "list<string>", Literal: true, Default: []any{".github/"}, MaxItems: MaxProtectedPaths,
		MaxLength: 200, Format: FormatPathPrefix,
		Description: "Path prefixes the assistant never commits to."}
}

// MaxChangedFilesInput bounds the files one change may touch.
func MaxChangedFilesInput() Input {
	return Input{Name: "max_changed_files", Type: TypeInteger, Default: int64(20), Min: Bound(1), Max: Bound(MaxChangedFiles),
		Description: "The most files one change may touch."}
}
