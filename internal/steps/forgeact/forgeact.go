package forgeact

import (
	"fmt"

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
	OpenIssueStep    = "forge.open_issue"
	ListItemsStep    = "forge.list_items"
	GetItemStep      = "forge.get_item"
	ChangedFilesStep = "forge.changed_files"
)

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
	n, ok := steps.Int(m["number"])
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
