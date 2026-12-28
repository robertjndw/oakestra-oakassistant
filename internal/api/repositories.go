package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/poller"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

const (
	minPollSeconds = 15
	maxPollSeconds = 86400
	maxCommandLen  = 4096
	maxNotesLen    = 8192
	maxModelLen    = 200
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
	// CapSkips is the last poll in which a cap on automatic runs skipped
	// triggers, null when there was none. Later polls do not clear it.
	CapSkips  *poller.CapSkips `json:"cap_skips"`
	CreatedAt int64            `json:"created_at"`
	UpdatedAt int64            `json:"updated_at"`
}

func repositoryView(r forge.Repository, wfs []repoWorkflowJSON, skips map[string]poller.CapSkips) repositoryJSON {
	if wfs == nil {
		wfs = []repoWorkflowJSON{}
	}
	var interval *int64
	if r.PollInterval > 0 {
		s := int64(r.PollInterval / time.Second)
		interval = &s
	}
	var capSkips *poller.CapSkips
	if s, ok := skips[r.ID]; ok {
		capSkips = &s
	}
	return repositoryJSON{
		ID: r.ID, ConnectionID: r.ConnectionID, FullName: r.Repo.FullName(), Owner: r.Repo.Owner, Name: r.Repo.Name,
		Enabled: r.Enabled, Workflows: wfs, PollIntervalSeconds: interval, ReproductionEnabled: r.Reproduce,
		SetupCommand: r.SetupCommand, TestCommand: r.TestCommand, AgentNotes: r.AgentNotes,
		PlacementCluster: r.PlacementCluster, PlacementNode: r.PlacementNode, LLMEndpointID: r.LLMEndpointID,
		Model: r.Model, LastPolledAt: optMillis(r.LastPolledAt), LastError: r.LastError, CapSkips: capSkips,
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
	list, err := a.opts.Engine.ListeningWorkflows(ctx)
	if err != nil {
		return nil, err
	}
	for _, wf := range list {
		out[wf.RepositoryID] = append(out[wf.RepositoryID], repoWorkflowJSON{ID: wf.ID, Name: wf.Name, Enabled: wf.Enabled})
	}
	return out, nil
}

func (a *API) repositoryJSON(ctx context.Context, r forge.Repository) (repositoryJSON, error) {
	all, err := a.repoWorkflows(ctx)
	if err != nil {
		return repositoryJSON{}, err
	}
	skips, err := poller.ListCapSkips(ctx, a.opts.DB)
	if err != nil {
		return repositoryJSON{}, err
	}
	return repositoryView(r, all[r.ID], skips), nil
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
	skips, err := poller.ListCapSkips(r.Context(), a.opts.DB)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out := make([]repositoryJSON, 0, len(repos))
	for _, repo := range repos {
		out = append(out, repositoryView(repo, all[repo.ID], skips))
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

	created, err := a.addRepository(r.Context(), in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	a.writeRepository(w, r, http.StatusCreated, created)
}

// addRepository stores a new repository after the checks every way of
// adding one shares: the create route and a workflow save that names a
// repository its connection can see (repositoryAdder).
func (a *API) addRepository(ctx context.Context, in forge.Repository) (forge.Repository, error) {
	// Forges treat owner and name case-insensitively but the UNIQUE index
	// does not, and two rows for one repository would poll and act twice.
	same, err := a.opts.Forges.ListRepositories(ctx, forge.RepositoryFilter{ConnectionID: in.ConnectionID})
	if err != nil {
		return forge.Repository{}, err
	}
	for _, s := range same {
		if strings.EqualFold(s.Repo.FullName(), in.Repo.FullName()) {
			return forge.Repository{}, httpx.Conflict("%s is already added on this account", s.Repo.FullName())
		}
	}
	created, err := a.opts.Forges.CreateRepository(ctx, in)
	switch {
	case errors.Is(err, forge.ErrConnectionNotFound):
		return forge.Repository{}, fieldError("connection_id", "names no account")
	case errors.Is(err, forge.ErrDuplicate):
		return forge.Repository{}, httpx.Conflict("%s is already added on this account", in.Repo.FullName())
	case err != nil:
		return forge.Repository{}, storeError(err)
	}
	return created, nil
}

// repositoryAdder lets a workflow save add the repositories its triggers
// and steps name that their connection can see, with the defaults of the
// create route, and take them back when the save fails after all.
type repositoryAdder struct{ a *API }

func (r repositoryAdder) AddRepository(ctx context.Context, connectionID string, repo forge.Repo) (forge.Repository, error) {
	return r.a.addRepository(ctx, forge.Repository{ConnectionID: connectionID, Repo: repo, Enabled: true})
}

func (r repositoryAdder) RemoveRepository(ctx context.Context, id string) error {
	_, err := r.a.opts.Forges.DeleteRepositoryIfUnused(ctx, id)
	return err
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
		return fieldError("llm_endpoint_id", "names a model server that only serves decisions; choose one with a language model")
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
		ref, err := a.repositoryRef(r.Context(), repo)
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
		defer cancel()
		err = a.opts.Engine.DetachRepository(ctx, repo.ID, ref, userName(r), func(ctx context.Context, tx *sql.Tx) error {
			return a.opts.Forges.DeleteRepositoryTx(ctx, tx, repo.ID)
		})
		if err != nil {
			a.log.WarnContext(ctx, "cannot take a repository out of its workflows", "repository", repo.ID, "err", err)
			httpx.WriteError(w, r, detachError(err))
			return
		}
		httpx.NoContent(w)
		return
	}
	if err := a.opts.Forges.DeleteRepository(r.Context(), repo.ID); err != nil {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	httpx.NoContent(w)
}

// detachError says which workflow refused to be saved without a repository
// that is being deleted, and why; anything but a refused save keeps its own
// mapping. Nothing was changed: the workflows and the delete commit
// together.
func detachError(err error) error {
	if errors.Is(err, forge.ErrRepositoryNotFound) {
		return storeError(err)
	}
	de, ok := errors.AsType[*engine.DetachError](err)
	if !ok {
		return workflowError(err)
	}
	if ps, ok := errors.AsType[workflow.Problems](de.Err); ok && len(ps) > 0 {
		return httpx.InvalidState("The workflow %q cannot be saved without the repository: %s", de.Workflow, ps[0].Message)
	}
	if se, ok := errors.AsType[*engine.StateError](de.Err); ok {
		return httpx.InvalidState("The workflow %q cannot be saved without the repository: %s", de.Workflow, se.Msg)
	}
	if _, ok := errors.AsType[*engine.ConflictError](de.Err); ok {
		return httpx.InvalidState("The workflow %q was saved while the repository was being deleted; try again.", de.Workflow)
	}
	return workflowError(de.Err)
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
