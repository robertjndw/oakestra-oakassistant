package jobapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Environment of a job service. Nothing else is put there.
const (
	EnvPublicURL = "OAS_PUBLIC_URL"
	EnvJobID     = "OAS_JOB_ID"
	EnvJobToken  = "OAS_JOB_TOKEN"
)

// PathPrefix is where the job API is mounted on the public listener.
const PathPrefix = "/internal/v1/jobs/"

// Routes below PathPrefix + "{id}".
const (
	RouteSpec   = "/spec"
	RouteResult = "/result"
	RouteEvents = "/events"
	// RouteLLM is the base of the OpenAI-compatible proxy; the runner's
	// llm.Client uses PathPrefix + id + RouteLLM as its base URL.
	RouteLLM = "/llm/v1"
	// RouteChanges takes the files an editing job changed (POST, session
	// token), at most once per job attempt and before the result.
	RouteChanges = "/changes"
)

// HeaderCapabilities is the request header a runner names what it can do
// in, comma separated, on every call. A runner image older than a
// capability sends nothing, so the server can refuse a job it would run
// wrongly instead of letting it guess.
const HeaderCapabilities = "X-OAS-Runner-Capabilities"

// Capabilities a runner announces.
const (
	// CapabilityWorkspaceNone: the runner honours Spec.Workspace none and
	// runs the agent without a checkout.
	CapabilityWorkspaceNone = "workspace_none"
	// CapabilityCustomPrompt: the runner builds a built-in kit's prompt
	// from the task its inputs carry (the kit's prompt field) instead of
	// the kit's own text. An older runner refuses those inputs as unknown.
	CapabilityCustomPrompt = "custom_prompt"
)

// Capabilities is what this package's runner announces.
var Capabilities = []string{CapabilityWorkspaceNone, CapabilityCustomPrompt}

// HasCapability reports whether the header value lists c.
func HasCapability(header, c string) bool {
	for x := range strings.SplitSeq(header, ",") {
		if strings.TrimSpace(x) == c {
			return true
		}
	}
	return false
}

// Workspaces of a spec.
const (
	// WorkspaceRepository, the default (""), checks out Repo.
	WorkspaceRepository = ""
	// WorkspaceNone checks nothing out: Repo is empty, there is no clone
	// token, and the agent has no tool but finish.
	WorkspaceNone = "none"
)

// Size caps the server enforces.
const (
	MaxResultBytes = 1 << 20
	MaxEventBytes  = 1 << 10
	MaxEvents      = 200
	// MaxChangesBytes bounds the body of POST changes. The runner collects
	// at most 4 MiB of file content, which base64 makes a third larger.
	MaxChangesBytes = 6 << 20
)

// JobURL is the base URL of one job's routes.
func JobURL(publicURL, jobID string) string {
	return strings.TrimRight(publicURL, "/") + PathPrefix + url.PathEscape(jobID)
}

// Tool sets a spec can ask for. The runner maps them onto agent tools.
const (
	// ToolSetReadOnly: read_file, list_dir, grep, git_diff, git_log,
	// git_blame.
	ToolSetReadOnly = "read_only"
	// ToolSetRun adds the run tool, for reproduction jobs. The runner only
	// offers it when it can run commands as a separate user.
	ToolSetRun = "read_only_run"
	// ToolSetEdit adds edit_file, write_file and delete_file to the
	// read-only tools. The runner posts what changed through RouteChanges
	// before a completed result.
	ToolSetEdit = "edit"
	// ToolSetEditRun is ToolSetEdit plus the run tool, on one working tree.
	// A runner that cannot separate commands offers the edit tools alone.
	ToolSetEditRun = "edit_run"
)

// Subject kinds.
const (
	SubjectPull  = "pull"
	SubjectIssue = "issue"
)

// Spec is everything a runner needs for one job. CloneToken is a
// short-lived read-only token minted when the spec was requested.
// SessionToken replaces the start token from the environment for every
// later call; the server answers GET spec only once per start token.
type Spec struct {
	JobID        string `json:"job_id"`
	SessionToken string `json:"session_token,omitempty"`
	Feature      string `json:"feature"`
	// Mode is off, suggest or apply; prompts may mention what will happen
	// with the result.
	Mode   string `json:"mode"`
	DryRun bool   `json:"dry_run,omitempty"`
	// Phase is the step of a feature that runs as several jobs (for
	// example plan, implement, feedback); the feature defines the values.
	Phase string `json:"phase,omitempty"`
	// Model is the resolved model; the proxy enforces it whatever the
	// runner sends.
	Model string `json:"model"`
	// Workspace is WorkspaceRepository or WorkspaceNone.
	Workspace string    `json:"workspace,omitempty"`
	Repo      Repo      `json:"repo"`
	Subject   Subject   `json:"subject"`
	Comments  []Comment `json:"comments,omitempty"`
	// Inputs are feature specific prompt inputs prepared by the server
	// (featurekit decodes them).
	Inputs       json.RawMessage `json:"inputs,omitempty"`
	ToolSet      string          `json:"tool_set"`
	ResultSchema json.RawMessage `json:"result_schema"`
	Limits       Limits          `json:"limits"`
	// AgentNotes are the repository's notes from the admin, trusted.
	AgentNotes   string        `json:"agent_notes,omitempty"`
	Reproduction *Reproduction `json:"reproduction,omitempty"`
	// Decisions is set when the job may ask the decision model through
	// RouteDecide; nil means the language model decides everything.
	Decisions *DecisionSpec `json:"decisions,omitempty"`
}

// Repo says what to clone and which commits matter.
type Repo struct {
	FullName string `json:"full_name"`
	// CloneURL is an HTTPS URL without credentials.
	CloneURL      string `json:"clone_url"`
	CloneUsername string `json:"clone_username,omitempty"`
	CloneToken    string `json:"clone_token,omitempty"`
	// HeadSHA is checked out. BaseRef (a branch name) and BaseSHA are
	// fetched as well so a merge-base diff works.
	HeadSHA string `json:"head_sha,omitempty"`
	HeadRef string `json:"head_ref,omitempty"`
	BaseSHA string `json:"base_sha,omitempty"`
	BaseRef string `json:"base_ref,omitempty"`
	// DefaultRef is fetched when there is no head (issues).
	DefaultRef string `json:"default_ref,omitempty"`
	// DefaultSHA is the default branch's head as the server saw it. The
	// repository's instruction files (AGENTS.md and the like) are read
	// from this commit only, whatever is checked out, because a pull
	// request's author controls its head but not the default branch.
	// Empty means no instruction files.
	DefaultSHA string `json:"default_sha,omitempty"`
}

// String hides the clone token, so a logged spec does not leak it.
func (r Repo) String() string {
	tok := ""
	if r.CloneToken != "" {
		tok = "[redacted]"
	}
	return fmt.Sprintf("{%s %s head=%s base=%s token=%s}", r.FullName, r.CloneURL, r.HeadSHA, r.BaseRef, tok)
}

// Subject is the issue or pull request the job is about. Title, Body and
// every other text field are untrusted.
type Subject struct {
	Kind   string   `json:"kind"`
	Number int      `json:"number"`
	Title  string   `json:"title"`
	Body   string   `json:"body,omitempty"`
	Author string   `json:"author,omitempty"`
	URL    string   `json:"url,omitempty"`
	Draft  bool     `json:"draft,omitempty"`
	Fork   bool     `json:"fork,omitempty"`
	Labels []string `json:"labels,omitempty"`
}

// Comment is a conversation comment on the subject, untrusted.
type Comment struct {
	Author    string    `json:"author"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// Limits bound the agent run. Zero values take the agent defaults. The
// server fixes MaxSteps, ContextTokens and MaxCompletionTokens when it
// launches a job; MaxTotalTokens is the job's token ceiling minus what
// earlier attempts used.
type Limits struct {
	MaxSteps            int   `json:"max_steps,omitempty"`
	ContextTokens       int   `json:"context_tokens,omitempty"`
	MaxCompletionTokens int   `json:"max_completion_tokens,omitempty"`
	MaxTotalTokens      int64 `json:"max_total_tokens,omitempty"`
	WallClockSeconds    int   `json:"wall_clock_seconds,omitempty"`
	// RunTimeoutSeconds bounds one run command, RunBudgetSeconds all run
	// commands of the job together. RunMemoryMB is the resident memory all
	// processes of the run tool may use at once before the runner's
	// watchdog kills the command; zero (an older server) takes the
	// runner's default.
	RunTimeoutSeconds int `json:"run_timeout_seconds,omitempty"`
	RunBudgetSeconds  int `json:"run_budget_seconds,omitempty"`
	RunMemoryMB       int `json:"run_memory_mb,omitempty"`
	// MaxChangedFiles caps the files an editing job may change, add or
	// delete; zero takes the runner's default of DefaultMaxChangedFiles.
	MaxChangedFiles int `json:"max_changed_files,omitempty"`
}

// DefaultMaxChangedFiles applies when Limits.MaxChangedFiles is zero.
const DefaultMaxChangedFiles = 20

// Reproduction is set when the repository enabled reproduction.
type Reproduction struct {
	SetupCommand string `json:"setup_command,omitempty"`
	TestCommand  string `json:"test_command,omitempty"`
}

// Result statuses.
const (
	// StatusCompleted: Result holds the feature's result.
	StatusCompleted = "completed"
	// StatusIncomplete: the run ended without a result (Stop, Detail and
	// ErrorKind say why). It is still a delivered result.
	StatusIncomplete = "incomplete"
)

// Error kinds of an incomplete result. The server retries only
// ErrorTransient and ErrorWorkspace. ErrorQuota is the endpoint's own
// quota; the job's limits are ErrorSteps (out of steps) and ErrorBudget
// (its token or request ceiling).
const (
	ErrorAuth          = "auth"
	ErrorQuota         = "quota"
	ErrorSteps         = "steps"
	ErrorBudget        = "budget"
	ErrorRequest       = "bad_request"
	ErrorModel         = "model_not_found"
	ErrorContext       = "context_length"
	ErrorTransient     = "transient"
	ErrorWorkspace     = "workspace"
	ErrorInvalidResult = "invalid_result"
	ErrorAgent         = "agent"
	// ErrorChanges: the agent finished, but what it changed cannot be
	// handed over (too many or too large files, a symbolic link, a path
	// that cannot be committed). Detail names the file and the limit.
	ErrorChanges = "changes"
)

// ResultEnvelope is the body of POST result.
type ResultEnvelope struct {
	Status string          `json:"status"`
	Result json.RawMessage `json:"result,omitempty"`
	// Stop is the agent's stop reason.
	Stop       string     `json:"stop,omitempty"`
	Detail     string     `json:"detail,omitempty"`
	ErrorKind  string     `json:"error_kind,omitempty"`
	Transcript Transcript `json:"transcript"`
}

// Transcript summarises the agent run without message bodies.
type Transcript struct {
	Steps            int    `json:"steps"`
	ToolCalls        int    `json:"tool_calls"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	DurationMillis   int64  `json:"duration_ms"`
	Calls            []Call `json:"calls,omitempty"`
	// RunTool is set by the runner, not the model: the run tool was
	// offered because the spec asked for it and the runner's privilege
	// separation was active.
	RunTool bool `json:"run_tool,omitempty"`
	// ChangedFiles is set by the runner, not the model: the number of
	// files in the change set it posted before this result.
	ChangedFiles int `json:"changed_files,omitempty"`
}

// Call is one tool call of the transcript.
type Call struct {
	Step  int    `json:"step"`
	Tool  string `json:"tool"`
	Args  string `json:"args,omitempty"`
	Error bool   `json:"error,omitempty"`
}

// Git file modes a FileChange can carry.
const (
	ModeFile       = "100644"
	ModeExecutable = "100755"
)

// FileChange is one file of a ChangeSet: its whole new content and mode,
// or Deleted. Path is relative to the repository root with forward
// slashes (see CheckChangePath).
type FileChange struct {
	Path string `json:"path"`
	// Mode is ModeFile or ModeExecutable; empty for a deleted file.
	Mode    string `json:"mode,omitempty"`
	Content []byte `json:"content,omitempty"`
	Deleted bool   `json:"deleted,omitempty"`
}

// ChangeSet is the body of POST changes: every file that differs from the
// commit BaseSHA (the one the runner checked out) in the job's working
// tree, ignored files left out. An empty Files is a valid change set; the
// server decides what a job that changed nothing means.
type ChangeSet struct {
	BaseSHA string       `json:"base_sha"`
	Files   []FileChange `json:"files"`
}

// maxChangePathBytes is PATH_MAX, the longest path git itself handles.
const maxChangePathBytes = 4096

// CheckChangePath reports why p cannot be the path of a FileChange: it
// must be a clean relative path with forward slashes, valid UTF-8 without
// control characters or backslashes, and no segment may be .git in any
// letter case (case-insensitive filesystems would open the repository's
// own .git through it). Runner and server apply the same rule, the server
// because it trusts nothing a runner sends.
func CheckChangePath(p string) error {
	switch {
	case p == "":
		return errors.New("the path is empty")
	case len(p) > maxChangePathBytes:
		return fmt.Errorf("the path is longer than %d bytes", maxChangePathBytes)
	case !utf8.ValidString(p):
		return errors.New("the path is not valid UTF-8")
	case strings.HasPrefix(p, "/"):
		return errors.New("the path is absolute")
	}
	for _, r := range p {
		if r == '\\' || r < 0x20 || r == 0x7f {
			return errors.New("the path contains a backslash or a control character")
		}
	}
	for seg := range strings.SplitSeq(p, "/") {
		switch {
		case seg == "" || seg == "." || seg == "..":
			return errors.New("the path is not a clean relative path")
		case strings.EqualFold(seg, ".git"):
			return errors.New("the path goes through a .git directory")
		}
	}
	return nil
}

// Event is the body of POST events.
type Event struct {
	Message string `json:"message"`
}
