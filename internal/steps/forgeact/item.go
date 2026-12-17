package forgeact

import (
	"context"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// labelsOf reads the labels an item has now.
func labelsOf(ctx context.Context, env steps.Env, s forge.Subject) ([]string, error) {
	if s.Pull {
		p, err := env.Forge.GetPull(ctx, env.Repository.Repo, s.Number)
		return p.Labels, err
	}
	is, err := env.Forge.GetIssue(ctx, env.Repository.Repo, s.Number)
	return is.Labels, err
}
