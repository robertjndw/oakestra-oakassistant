package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

const (
	minPollSeconds = 15
	maxPollSeconds = 86400
	maxCommandLen  = 4096
	maxNotesLen    = 8192
	maxModelLen    = 200
	// maxAttach bounds the workflows one create may attach the repository
	// to; each is a save with its own checks.
	maxAttach = 50
)

// placementRe matches Oakestra cluster and node names as the direct
// constraint compares them.
var placementRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,63}$`)

// repoWorkflowJSON is a workflow that applies to a repository: its
// current version listens there.
type repoWorkflowJSON struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

type repositoryJSON struct {
	ID                  string             `json:"id"`
	ConnectionID        string             `json:"connection_id"`
	FullName            string             `json:"full_name"`
	Owner               string             `json:"owner"`
	Name                string             `json:"name"`
	Enabled             bool               `json:"enabled"`
	Workflows           []repoWorkflowJSON `json:"workflows"`
	PollIntervalSeconds *int64             `json:"poll_interval_seconds,omitempty"`
	ReproductionEnabled bool               `json:"reproduction_enabled"`
	SetupCommand        string             `json:"setup_command"`
	TestCommand         string             `json:"test_command"`
	AgentNotes          string             `json:"agent_notes"`
	PlacementCluster    string             `json:"placement_cluster"`
	PlacementNode       string             `json:"placement_node"`
	LLMEndpointID       string             `json:"llm_endpoint_id,omitempty"`
	Model               string             `json:"model"`
	LastPolledAt        *int64             `json:"last_polled_at,omitempty"`
	LastError           string             `json:"last_error,omitempty"`
	CreatedAt           int64              `json:"created_at"`
	UpdatedAt           int64              `json:"updated_at"`
}

func repositoryView(r forge.Repository, wfs []repoWorkflowJSON) repositoryJSON {
	if wfs == nil {
		wfs = []repoWorkflowJSON{}
	}
	var interval *int64
	if r.PollInterval > 0 {
		s := int64(r.PollInterval / time.Second)
		interval = &s
	}
	return repositoryJSON{
		ID: r.ID, ConnectionID: r.ConnectionID, FullName: r.Repo.FullName(), Owner: r.Repo.Owner, Name: r.Repo.Name,
		Enabled: r.Enabled, Workflows: wfs, PollIntervalSeconds: interval, ReproductionEnabled: r.Reproduce,
		SetupCommand: r.SetupCommand, TestCommand: r.TestCommand, AgentNotes: r.AgentNotes,
		PlacementCluster: r.PlacementCluster, PlacementNode: r.PlacementNode, LLMEndpointID: r.LLMEndpointID,
		Model: r.Model, LastPolledAt: optMillis(r.LastPolledAt), LastError: r.LastError,
		CreatedAt: store.Millis(r.CreatedAt), UpdatedAt: store.Millis(r.UpdatedAt),
	}
}

// repoWorkflows maps repository ids to the workflows that apply to them.
// Without an engine nothing applies.
func (a *API) repoWorkflows(ctx context.Context) (map[string][]repoWorkflowJSON, error) {
	out := map[string][]repoWorkflowJSON{}
	if a.opts.Engine == nil {
		return out, nil
	}
	list, err := a.opts.Engine.Workflows(ctx)
	if err != nil {
		return nil, err
	}
	for _, wf := range list {
		ids, err := a.opts.Engine.RepositoryIDs(ctx, wf.ID)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			out[id] = append(out[id], repoWorkflowJSON{ID: wf.ID, Name: wf.Name, Enabled: wf.Enabled})
		}
	}
	return out, nil
}

func (a *API) repositoryJSON(ctx context.Context, r forge.Repository) (repositoryJSON, error) {
	all, err := a.repoWorkflows(ctx)
	if err != nil {
		return repositoryJSON{}, err
	}
	return repositoryView(r, all[r.ID]), nil
}

func (a *API) listRepositories(w http.ResponseWriter, r *http.Request) {
	repos, err := a.opts.Forges.ListRepositories(r.Context(), forge.RepositoryFilter{})
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	all, err := a.repoWorkflows(r.Context())
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out := make([]repositoryJSON, 0, len(repos))
	for _, repo := range repos {
		out = append(out, repositoryView(repo, all[repo.ID]))
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) getRepository(w http.ResponseWriter, r *http.Request) {
	repo, err := a.opts.Forges.GetRepository(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	a.writeRepository(w, r, http.StatusOK, repo)
}

func (a *API) writeRepository(w http.ResponseWriter, r *http.Request, status int, repo forge.Repository) {
	out, err := a.repositoryJSON(r.Context(), repo)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, status, out)
}

// repositoryFields are the settings shared by create and update.
type repositoryFields struct {
	Enabled             *bool   `json:"enabled"`
	ReproductionEnabled *bool   `json:"reproduction_enabled"`
	SetupCommand        *string `json:"setup_command"`
	TestCommand         *string `json:"test_command"`
	AgentNotes          *string `json:"agent_notes"`
	PlacementCluster    *string `json:"placement_cluster"`
	PlacementNode       *string `json:"placement_node"`
	Model               *string `json:"model"`
}

type createRepositoryBody struct {
	ConnectionID        string  `json:"connection_id"`
	FullName            string  `json:"full_name"`
	PollIntervalSeconds *int64  `json:"poll_interval_seconds"`
	LLMEndpointID       *string `json:"llm_endpoint_id"`
	// Workflows are workflow ids the new repository is attached to, each
	// as a new version of the workflow, in the same request.
	Workflows []string `json:"workflows"`
	repositoryFields
}

type updateRepositoryBody struct {
	PollIntervalSeconds nullable[int64]  `json:"poll_interval_seconds"`
	LLMEndpointID       nullable[string] `json:"llm_endpoint_id"`
	repositoryFields
}

// patch validates the shared fields against cur (the stored values, or the
// defaults on create) and returns the patch.
func (f repositoryFields) patch(cur forge.Repository) (forge.RepositoryPatch, error) {
	var p forge.RepositoryPatch
	p.Enabled, p.Reproduce = f.Enabled, f.ReproductionEnabled
	for _, s := range []struct {
		field string
		in    *string
		out   **string
		max   int
	}{
		{"setup_command", f.SetupCommand, &p.SetupCommand, maxCommandLen},
		{"test_command", f.TestCommand, &p.TestCommand, maxCommandLen},
		{"agent_notes", f.AgentNotes, &p.AgentNotes, maxNotesLen},
		{"model", f.Model, &p.Model, maxModelLen},
		{"placement_cluster", f.PlacementCluster, &p.PlacementCluster, 63},
		{"placement_node", f.PlacementNode, &p.PlacementNode, 63},
	} {
		if s.in == nil {
			continue
		}
		v := strings.TrimSpace(*s.in)
		if utf8.RuneCountInString(v) > s.max {
			return p, fieldError(s.field, "must be at most %d characters", s.max)
		}
		*s.out = &v
	}

	cluster, node := cur.PlacementCluster, cur.PlacementNode
	if p.PlacementCluster != nil {
		cluster = *p.PlacementCluster
	}
	if p.PlacementNode != nil {
		node = *p.PlacementNode
	}
	if cluster != "" && !placementRe.MatchString(cluster) {
		return p, fieldError("placement_cluster", "must be an Oakestra cluster name (letters, digits, '.', '_', '-')")
	}
	if node != "" && !placementRe.MatchString(node) {
		return p, fieldError("placement_node", "must be an Oakestra node name (letters, digits, '.', '_', '-')")
	}
	// Oakestra's direct constraint names a cluster and optionally a node in
	// it; a node alone cannot be expressed.
	if node != "" && cluster == "" {
		return p, fieldError("placement_node", "needs placement_cluster as well")
	}

	return p, nil
}

func pollInterval(secs int64) (time.Duration, error) {
	if secs < minPollSeconds || secs > maxPollSeconds {
		return 0, fieldError("poll_interval_seconds", "must be between %d and %d", minPollSeconds, maxPollSeconds)
	}
	return time.Duration(secs) * time.Second, nil
}

func (a *API) createRepository(w http.ResponseWriter, r *http.Request) {
	var b createRepositoryBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	repo, err := forge.ParseRepo(b.FullName)
	if err != nil {
		httpx.WriteError(w, r, fieldError("full_name", "must look like owner/name"))
		return
	}
	if strings.TrimSpace(b.ConnectionID) == "" {
		httpx.WriteError(w, r, fieldError("connection_id", "is required"))
		return
	}
	p, err := b.patch(forge.Repository{})
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if err := a.checkAttach(r.Context(), b.Workflows); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	in := forge.Repository{ConnectionID: strings.TrimSpace(b.ConnectionID), Repo: repo, Enabled: true}
	if p.Enabled != nil {
		in.Enabled = *p.Enabled
	}
	if p.Reproduce != nil {
		in.Reproduce = *p.Reproduce
	}
	for _, s := range []struct {
		in  *string
		out *string
	}{
		{p.SetupCommand, &in.SetupCommand}, {p.TestCommand, &in.TestCommand}, {p.AgentNotes, &in.AgentNotes},
		{p.Model, &in.Model}, {p.PlacementCluster, &in.PlacementCluster}, {p.PlacementNode, &in.PlacementNode},
	} {
		if s.in != nil {
			*s.out = *s.in
		}
	}
	if b.PollIntervalSeconds != nil {
		if in.PollInterval, err = pollInterval(*b.PollIntervalSeconds); err != nil {
			httpx.WriteError(w, r, err)
			return
		}
	}
	if b.LLMEndpointID != nil {
		in.LLMEndpointID = strings.TrimSpace(*b.LLMEndpointID)
		if err := a.checkChatEndpoint(r.Context(), in.LLMEndpointID); err != nil {
			httpx.WriteError(w, r, err)
			return
		}
	}

	// Forges treat owner and name case-insensitively but the UNIQUE index
	// does not, and two rows for one repository would poll and act twice.
	same, err := a.opts.Forges.ListRepositories(r.Context(), forge.RepositoryFilter{ConnectionID: in.ConnectionID})
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	for _, s := range same {
		if strings.EqualFold(s.Repo.FullName(), repo.FullName()) {
			httpx.WriteError(w, r, httpx.Conflict("%s is already added on this connection", s.Repo.FullName()))
			return
		}
	}

	created, err := a.opts.Forges.CreateRepository(r.Context(), in)
	switch {
	case errors.Is(err, forge.ErrConnectionNotFound):
		httpx.WriteError(w, r, fieldError("connection_id", "names no connection"))
		return
	case errors.Is(err, forge.ErrDuplicate):
		httpx.WriteError(w, r, httpx.Conflict("%s is already added on this connection", repo.FullName()))
		return
	case err != nil:
		httpx.WriteError(w, r, storeError(err))
		return
	}
	if err := a.attachAll(r, created, b.Workflows); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	a.writeRepository(w, r, http.StatusCreated, created)
}

func (a *API) updateRepository(w http.ResponseWriter, r *http.Request) {
	var b updateRepositoryBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	cur, err := a.opts.Forges.GetRepository(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	p, err := b.patch(cur)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if b.PollIntervalSeconds.Set {
		var d time.Duration
		if !b.PollIntervalSeconds.Null {
			if d, err = pollInterval(b.PollIntervalSeconds.Value); err != nil {
				httpx.WriteError(w, r, err)
				return
			}
		}
		p.PollInterval = &d
	}
	if b.LLMEndpointID.Set {
		id := strings.TrimSpace(b.LLMEndpointID.Value)
		if err := a.checkChatEndpoint(r.Context(), id); err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		p.LLMEndpointID = &id
	}
	updated, err := a.opts.Forges.UpdateRepository(r.Context(), cur.ID, p)
	if err != nil {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	a.writeRepository(w, r, http.StatusOK, updated)
}

// checkChatEndpoint refuses an endpoint without a chat model for a
// repository: its jobs run the agent there, and a decisions-only server
// cannot chat. An unknown id is left to the store, which reports it.
func (a *API) checkChatEndpoint(ctx context.Context, id string) error {
	if id == "" || a.opts.LLM == nil {
		return nil
	}
	e, err := a.opts.LLM.Get(ctx, id)
	switch {
	case errors.Is(err, llm.ErrEndpointNotFound):
		return nil
	case err != nil:
		return err
	case !e.ServesChat():
		return fieldError("llm_endpoint_id", "names an endpoint that only serves decisions; choose one with a chat model")
	}
	return nil
}

// deleteRepository first detaches the repository from every workflow
// (a new version of each without it): a version that names a repository
// that is gone could not be saved again, and the workflow would be stuck
// on it.
func (a *API) deleteRepository(w http.ResponseWriter, r *http.Request) {
	repo, err := a.opts.Forges.GetRepository(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	if a.opts.Engine != nil {
		ids, err := a.opts.Engine.WorkflowIDsForRepository(r.Context(), repo.ID)
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
		defer cancel()
		for _, id := range ids {
			if _, err := a.setRepository(ctx, a.opts.Engine, id, repo, false, 0, userName(r)); err != nil {
				a.log.WarnContext(ctx, "cannot detach a repository from a workflow", "workflow", id, "repository", repo.ID, "err", err)
				httpx.WriteError(w, r, attachError(ctx, a.opts.Engine, id, "", err))
				return
			}
		}
	}
	if err := a.opts.Forges.DeleteRepository(r.Context(), repo.ID); err != nil {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	httpx.NoContent(w)
}

// checkAttach refuses a create body whose workflows do not all exist,
// before anything is written.
func (a *API) checkAttach(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if a.opts.Engine == nil {
		return httpx.Unavailable("the workflow engine is not running")
	}
	if len(ids) > maxAttach {
		return fieldError("workflows", "at most %d at a time", maxAttach)
	}
	for i, id := range ids {
		if _, err := a.opts.Engine.Workflow(ctx, id); err != nil {
			if errors.Is(err, engine.ErrNotFound) {
				return fieldError(fmt.Sprintf("workflows[%d]", i), "names no workflow")
			}
			return err
		}
	}
	return nil
}

// attachAll attaches a repository that was just created to the named
// workflows. It is all or nothing: when one save is refused, the versions
// saved before are taken back by saving them again without the
// repository, the repository is deleted, and the answer names the
// workflow and why, so the admin can fix it and add the repository again.
func (a *API) attachAll(r *http.Request, repo forge.Repository, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	en := a.opts.Engine
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	by := userName(r)
	var done []string
	for i, id := range ids {
		if _, err := a.setRepository(ctx, en, id, repo, true, 0, by); err != nil {
			undo := context.WithoutCancel(ctx)
			for _, d := range done {
				if _, uerr := a.setRepository(undo, en, d, repo, false, 0, by); uerr != nil {
					a.log.WarnContext(undo, "cannot take back a workflow's repository", "workflow", d, "repository", repo.ID, "err", uerr)
				}
			}
			if derr := a.opts.Forges.DeleteRepository(undo, repo.ID); derr != nil {
				a.log.WarnContext(undo, "cannot delete a repository after a failed attach", "repository", repo.ID, "err", derr)
			}
			return attachError(ctx, en, id, fmt.Sprintf("workflows[%d]", i), err)
		}
		done = append(done, id)
	}
	return nil
}

// attachError says which workflow refused the change of its repositories
// and why: a refused save is a 422 naming the field, anything else keeps
// its own mapping.
func attachError(ctx context.Context, en Engine, id, field string, err error) error {
	name := id
	if wf, werr := en.Workflow(ctx, id); werr == nil {
		name = wf.Name
	}
	if ps, ok := errors.AsType[workflow.Problems](err); ok && len(ps) > 0 {
		msg := ps[0].Message
		if field == "" {
			return httpx.InvalidState("The workflow %q cannot be saved without the repository: %s", name, msg)
		}
		return fieldError(field, "the workflow %q cannot be saved with the repository: %s", name, msg)
	}
	return workflowError(err)
}

func (a *API) verifyRepository(w http.ResponseWriter, r *http.Request) {
	repo, err := a.opts.Forges.GetRepository(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	f, err := a.opts.Factory.ForConnection(ctx, repo.ConnectionID)
	var checks []forge.Check
	switch {
	case err != nil && ctx.Err() != nil:
		httpx.WriteError(w, r, forgeError(ctx.Err()))
		return
	case err != nil:
		checks = []forge.Check{a.buildFailure(ctx, repo.ConnectionID, err),
			skipped(forge.CheckRepoInstalled), skipped(forge.CheckRepoReadable)}
	default:
		if checks, err = f.VerifyRepository(ctx, repo.Repo); err != nil {
			httpx.WriteError(w, r, a.connForgeError(ctx, repo.ConnectionID, err))
			return
		}
	}
	httpx.WriteJSON(w, http.StatusOK, checksJSON{Checks: nonNil(checks)})
}

// nullable tells an absent field (Set false) from an explicit null (Null
// true), which PATCH needs to clear a setting back to its default.
type nullable[T any] struct {
	Set   bool
	Null  bool
	Value T
}

// UnmarshalJSON is only called for fields present in the body, null
// included, which is what makes Set meaningful.
func (n *nullable[T]) UnmarshalJSON(b []byte) error {
	n.Set = true
	if string(b) == "null" {
		n.Null = true
		return nil
	}
	return json.Unmarshal(b, &n.Value)
}
