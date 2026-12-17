package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// integrationUse is one step input that names an integration.
type integrationUse struct {
	path string
	name string
	chat bool
}

// integrationUses lists the integrations d's live steps name, in document
// order. Inputs with an integration format are literal, so the names are
// as written in the expanded definition.
func (e *Engine) integrationUses(d *workflow.Definition) []integrationUse {
	var out []integrationUse
	eachLiveStep(d, func(s *workflow.Step, path string) {
		st, ok := e.catalog.Step(s.Uses)
		if !ok {
			return
		}
		for _, in := range st.Inputs {
			if in.Format != workflow.FormatIntegration && in.Format != workflow.FormatChat {
				continue
			}
			if name, ok := s.With[in.Name].(string); ok && name != "" {
				out = append(out, integrationUse{path: path + ".with." + in.Name, name: name, chat: in.Format == workflow.FormatChat})
			}
		}
	})
	return out
}

// checkIntegrations refuses names of integrations that do not exist and
// integrations of the wrong kind (a chat service for an HTTP request, an
// HTTP API for a message). A run checks again, since an integration can
// be deleted or renamed after the save.
func (e *Engine) checkIntegrations(ctx context.Context, d *workflow.Definition) (workflow.Problems, error) {
	var ps workflow.Problems
	for _, u := range e.integrationUses(d) {
		info, err := e.o.Integrations.Lookup(ctx, u.name)
		switch {
		case errors.Is(err, steps.ErrNoIntegration):
			ps = append(ps, workflow.Problem{Path: u.path, Message: fmt.Sprintf(
				"No integration is called %q. Add it under Integrations first, or name one that exists.", u.name)})
		case err != nil:
			return nil, err
		case u.chat && !info.Chat:
			ps = append(ps, workflow.Problem{Path: u.path, Message: fmt.Sprintf(
				"The integration %q is an HTTP integration; this step sends messages and needs a Slack, Mattermost or Discord one.", u.name)})
		case !u.chat && info.Chat:
			ps = append(ps, workflow.Problem{Path: u.path, Message: fmt.Sprintf(
				"The integration %q is a %s integration, which takes messages; this step needs an HTTP integration.", u.name, info.Kind)})
		}
	}
	return ps, nil
}

// IntegrationUsers names the workflows whose current version (expanded,
// deleted workflows left out) names the integration called name, without
// regard to case: renaming or deleting it would break them.
func (e *Engine) IntegrationUsers(ctx context.Context, name string) ([]string, error) {
	ws, err := e.Workflows(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, w := range ws {
		if w.run == nil {
			continue
		}
		for _, u := range e.integrationUses(w.run) {
			if strings.EqualFold(u.name, name) && !slices.Contains(out, w.Name) {
				out = append(out, w.Name)
			}
		}
	}
	return out, nil
}

// integrationWarnings warns when a run reads a private repository, or one
// whose visibility is unknown, and also sends to an integration: whatever
// the run read can reach the outside service. It does not refuse the save,
// since sending a private repository's news to the team's own chat is the
// point of many workflows; allow_private_to_public silences it.
func (e *Engine) integrationWarnings(ctx context.Context, x *workflow.Definition) ([]string, error) {
	uses := e.integrationUses(x)
	if len(uses) == 0 || x.AllowPrivateToPublic {
		return nil, nil
	}
	repos, _, _, err := e.resolveRepositories(ctx, x, true)
	if err != nil {
		return nil, err
	}
	vis := e.visibility(ctx, repos)
	var names []string
	for _, u := range uses {
		if !slices.Contains(names, u.name) {
			names = append(names, u.name)
		}
	}
	var out []string
	said := map[string]bool{}
	for _, f := range workflow.Repositories(x, e.catalog) {
		for _, r := range f.Reads {
			priv, known := vis.private(r)
			if known && !priv {
				continue
			}
			key := strings.ToLower(r)
			if said[key] {
				continue
			}
			said[key] = true
			what := "private"
			if !known {
				what = "of unknown visibility"
			}
			out = append(out, fmt.Sprintf("allow_private_to_public: a run reads %s, which is %s, and sends to the integration %s; "+
				"what it read can reach that service. Set allow_private_to_public if that is meant.", r, what, strings.Join(names, ", ")))
		}
	}
	return out, nil
}

// visibilityCache answers whether a repository is private from its
// connection's discovery, asking each connection at most once.
type visibilityCache struct {
	e     *Engine
	ctx   context.Context
	repos map[string]forge.Repository
	disc  map[string]*forge.Discovery
	err   error
}

func (e *Engine) visibility(ctx context.Context, repos map[string]forge.Repository) *visibilityCache {
	return &visibilityCache{e: e, ctx: ctx, repos: repos, disc: map[string]*forge.Discovery{}}
}

// private reports whether ref is private, and whether that is known: a
// repository missing from repos or from its discovery is not.
func (v *visibilityCache) private(ref string) (priv, known bool) {
	repo, ok := v.repos[strings.ToLower(ref)]
	if !ok {
		return false, false
	}
	dd, seen := v.disc[repo.ConnectionID]
	if !seen {
		got, derr := v.e.discover(v.ctx, repo.ConnectionID)
		if derr == nil {
			dd = &got
		} else if v.err == nil {
			v.err = derr
		}
		v.disc[repo.ConnectionID] = dd
	}
	if dd == nil {
		return false, false
	}
	for _, dr := range dd.Repositories {
		if strings.EqualFold(dr.Repo.FullName(), repo.Repo.FullName()) {
			return dr.Private, true
		}
	}
	return false, false
}

// checkStartTargets refuses a start_workflow step whose target exists and
// has no item (a webhook, schedule or form workflow): start_workflow hands
// on the run's item, which such a workflow cannot take. A source without
// an item is refused by Validate (start_workflow needs the item).
func (e *Engine) checkStartTargets(ctx context.Context, d *workflow.Definition) (workflow.Problems, error) {
	var ps workflow.Problems
	var err error
	eachLiveStep(d, func(s *workflow.Step, path string) {
		if s.Uses != startWorkflowStep || err != nil {
			return
		}
		name, _ := s.With["workflow"].(string)
		var t *Workflow
		if t, err = e.workflowByName(ctx, name); err != nil || t == nil || t.run == nil {
			return
		}
		if workflow.IsItemLess(t.run, e.catalog) {
			ps = append(ps, workflow.Problem{Path: path + ".with.workflow", Message: fmt.Sprintf(
				"The workflow %q has no item (its triggers are a webhook, a schedule or a form), so start_workflow cannot start it: it hands on this run's item.", name)})
		}
	})
	return ps, err
}
