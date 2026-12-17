package forgeact

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// Step type ids of the catalog.
const (
	CommentStep      = "forge.comment"
	AddLabelsStep    = "forge.add_labels"
	AssignStep       = "forge.assign"
	SetIssueTypeStep = "forge.set_issue_type"
	OpenPullStep     = "forge.open_pull"
	UnassignStep     = "forge.unassign_assistant"
)

// Register adds the six step types to r.
func Register(r *steps.Registry) error {
	for id, impl := range map[string]any{
		CommentStep:      NewComment(),
		AddLabelsStep:    NewAddLabels(),
		AssignStep:       NewAssign(),
		SetIssueTypeStep: NewSetIssueType(),
		OpenPullStep:     NewOpenPull(),
		UnassignStep:     NewUnassignAssistant(),
	} {
		if err := r.Register(id, impl); err != nil {
			return err
		}
	}
	return nil
}

// target is the issue or pull request an action writes to: the on input, or
// the run's item when it is left out. An item of another repository is
// refused, whatever a template brought: the run's forge credentials are
// minted for the run's repository.
func target(env steps.Env) (forge.Subject, error) {
	raw, ok := env.Inputs["on"]
	if !ok || raw == nil {
		return env.Item.Subject, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return forge.Subject{}, steps.Fail("The item to act on could not be read.", fmt.Errorf("the on input is %T", raw))
	}
	if repo, _ := m["repository"].(string); repo != "" && repo != env.RepositoryRef {
		return forge.Subject{}, steps.Fail("The step can only act on an item of the repository the run is about.",
			fmt.Errorf("on names %q, the run is on %q", repo, env.RepositoryRef))
	}
	n, ok := intOf(m["number"])
	if !ok || n < 1 {
		return forge.Subject{}, steps.Fail("The item to act on has no number.", nil)
	}
	switch m["kind"] {
	case "issue":
		return forge.IssueSubject(n), nil
	case "pull":
		return forge.PullSubject(n), nil
	}
	return forge.Subject{}, steps.Fail("The item to act on is neither an issue nor a pull request.", nil)
}

func intOf(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	}
	return 0, false
}

// stringList reads a list of strings input, dropping blanks and repeats
// (case-insensitively, first spelling wins).
func stringList(v any) []string {
	var raw []any
	switch t := v.(type) {
	case []any:
		raw = t
	case []string:
		for _, s := range t {
			raw = append(raw, s)
		}
	}
	var out []string
	for _, e := range raw {
		s, ok := e.(string)
		s = strings.TrimSpace(s)
		if !ok || s == "" || slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, s) }) {
			continue
		}
		out = append(out, s)
	}
	return out
}

func boolInput(in map[string]any, name string, def bool) bool {
	if b, ok := in[name].(bool); ok {
		return b
	}
	return def
}
