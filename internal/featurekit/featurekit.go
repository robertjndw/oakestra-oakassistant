package featurekit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// Workspace is the checkout a prompt is built over.
type Workspace struct {
	// Dir is the repository root at the spec's head (or default ref).
	Dir string
	// Git runs a read-only git command in Dir and returns its stdout. The
	// runner supplies it with the same hardening as the agent's git tools.
	Git func(ctx context.Context, args ...string) (string, error)
	// RunTool is true when the agent has the run tool: the spec asked for
	// it and the runner can run commands as its sandbox user.
	RunTool bool
}

// Prompt is what the agent loop starts from.
type Prompt struct {
	System string
	User   string
}

// Kit is the runner-side behaviour of one feature.
type Kit interface {
	// ID is the feature id, as in repo_features.
	ID() string
	// Schema is the JSON Schema of the result.
	Schema() json.RawMessage
	// Prompt builds the prompts from the spec and the checkout. Untrusted
	// text (subject, comments, commits, repository files) is fenced.
	Prompt(ctx context.Context, spec jobapi.Spec, ws Workspace) (Prompt, error)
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
