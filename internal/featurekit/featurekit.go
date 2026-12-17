package featurekit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// Workspace is the checkout a prompt is built over.
type Workspace struct {
	// Dir is the repository root at the spec's head (or default ref).
	Dir string
	// Git runs a read-only git command in Dir and returns its stdout. The
	// runner supplies it with the same hardening as the agent's git tools.
	// The repository's instruction files are read through it, from the
	// commit the spec names (Repo.DefaultSHA), not from Dir.
	Git agent.GitFunc
	// RunTool is true when the agent has the run tool: the spec asked for
	// it and the runner can run commands as its sandbox user, confined
	// without network access.
	RunTool bool
	// RunNetwork is the network the run tool's commands have,
	// RunNetworkLoopback or RunNetworkNone; empty without the run tool.
	RunNetwork string
	// Setup is the result of the repository's setup command, which the
	// runner ran once with network access before the agent started; nil
	// when there is none or no run tool.
	Setup *SetupRun
}

// Networks of the run tool's commands. Neither reaches another host.
const (
	// RunNetworkLoopback: a loopback interface of the commands' own, so
	// servers on localhost work.
	RunNetworkLoopback = "loopback"
	// RunNetworkNone: Internet sockets are refused, loopback included;
	// Unix sockets work.
	RunNetworkNone = "none"
)

// SetupRun is what the setup command did.
type SetupRun struct {
	// Output is the run tool's answer: the capped output and a final
	// status line with the exit code. It is written by repository code.
	Output string
	// Seconds is how long it took, out of the run budget.
	Seconds int
}

// Prompt is what the agent loop starts from.
type Prompt struct {
	System string
	User   string
}

// Kit is the runner-side behaviour of one feature.
type Kit interface {
	// ID is the kit id, stored in jobs.feature.
	ID() string
	// Schema is the JSON Schema of the result.
	Schema() json.RawMessage
	// Prompt builds the prompts from the spec and the checkout. Untrusted
	// text (subject, comments, commits, repository files) is fenced.
	Prompt(ctx context.Context, spec jobapi.Spec, ws Workspace) (Prompt, error)
	// DefaultMaxSteps is how many model requests one job of the feature
	// may make unless the job_max_steps setting says otherwise. The server
	// derives a job's other limits from the steps.
	DefaultMaxSteps() int
}

// PhasedKit is a Kit whose jobs come in phases that need different room
// (planning reads, implementing edits and runs tests).
type PhasedKit interface {
	Kit
	// PhaseMaxSteps is DefaultMaxSteps for one phase; an unknown phase
	// gets DefaultMaxSteps.
	PhaseMaxSteps(phase string) int
}

// StepsFor is the default steps of a job of feature id in phase, false
// when the feature has no kit.
func StepsFor(id, phase string) (int, bool) {
	k, ok := kits[id]
	if !ok {
		return 0, false
	}
	if p, ok := k.(PhasedKit); ok && phase != "" {
		return p.PhaseMaxSteps(phase), true
	}
	return k.DefaultMaxSteps(), true
}

var kits = map[string]Kit{}

func register(k Kit) {
	if _, dup := kits[k.ID()]; dup {
		panic("featurekit: duplicate kit " + k.ID())
	}
	kits[k.ID()] = k
}

func init() {
	register(prReviewKit{})
	register(issueTriageKit{})
	register(bugEnrichmentKit{})
	register(fixIssueKit{})
	register(agentKit{})
}

// Lookup returns the kit of a feature.
func Lookup(id string) (Kit, bool) {
	k, ok := kits[id]
	return k, ok
}

// decodeInputs is strict about unknown fields: server and runner are built
// from the same commit, so an unknown field means a version skew worth
// failing on loudly.
func decodeInputs(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("featurekit: decode inputs: %w", err)
	}
	return nil
}
