package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

const (
	minPollSeconds = 15
	maxPollSeconds = 86400
	maxCommandLen  = 4096
	maxNotesLen    = 8192
	maxModelLen    = 200
	// maxOptionsBytes bounds a feature's options object; the largest real
	// one (triage with a 100 label allowlist) is far below it.
	maxOptionsBytes = 16 << 10
)

// placementRe matches Oakestra cluster and node names as the direct
// constraint compares them.
var placementRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,63}$`)

// featureJSON is one feature's setting on a repository as the API shows
// it. Options is the stored options object ({} when nothing is stored);
// GET /features lists every feature's default_options.
type featureJSON struct {
	Mode    features.Mode   `json:"mode"`
	Options json.RawMessage `json:"options"`
}

// featureInputJSON is one feature's change in a create or update body.
// Either field may be left out to keep it; options null resets the
// options to {} (all defaults).
type featureInputJSON struct {
	Mode    features.Mode   `json:"mode"`
	Options json.RawMessage `json:"options"`
}

type repositoryJSON struct {
	ID                  string                 `json:"id"`
	ConnectionID        string                 `json:"connection_id"`
	FullName            string                 `json:"full_name"`
	Owner               string                 `json:"owner"`
	Name                string                 `json:"name"`
	Enabled             bool                   `json:"enabled"`
	Features            map[string]featureJSON `json:"features"`
	PollIntervalSeconds *int64                 `json:"poll_interval_seconds,omitempty"`
	ReproductionEnabled bool                   `json:"reproduction_enabled"`
	SetupCommand        string                 `json:"setup_command"`
	TestCommand         string                 `json:"test_command"`
	AgentNotes          string                 `json:"agent_notes"`
	PlacementCluster    string                 `json:"placement_cluster"`
	PlacementNode       string                 `json:"placement_node"`
	LLMEndpointID       string                 `json:"llm_endpoint_id,omitempty"`
	Model               string                 `json:"model"`
	LastPolledAt        *int64                 `json:"last_polled_at,omitempty"`
	LastError           string                 `json:"last_error,omitempty"`
	CreatedAt           int64                  `json:"created_at"`
	UpdatedAt           int64                  `json:"updated_at"`
}

func repositoryView(r forge.Repository, settings map[string]features.FeatureSetting) repositoryJSON {
	fm := make(map[string]featureJSON, len(settings))
	for id, s := range settings {
		fm[id] = featureJSON{Mode: s.Mode, Options: s.Options}
	}
	var interval *int64
	if r.PollInterval > 0 {
		s := int64(r.PollInterval / time.Second)
		interval = &s
	}
	return repositoryJSON{
		ID: r.ID, ConnectionID: r.ConnectionID, FullName: r.Repo.FullName(), Owner: r.Repo.Owner, Name: r.Repo.Name,
		Enabled: r.Enabled, Features: fm, PollIntervalSeconds: interval, ReproductionEnabled: r.Reproduce,
		SetupCommand: r.SetupCommand, TestCommand: r.TestCommand, AgentNotes: r.AgentNotes,
		PlacementCluster: r.PlacementCluster, PlacementNode: r.PlacementNode, LLMEndpointID: r.LLMEndpointID,
		Model: r.Model, LastPolledAt: optMillis(r.LastPolledAt), LastError: r.LastError,
		CreatedAt: store.Millis(r.CreatedAt), UpdatedAt: store.Millis(r.UpdatedAt),
	}
}

func (a *API) repositoryJSON(ctx context.Context, r forge.Repository) (repositoryJSON, error) {
	settings, err := a.reg.Settings(ctx, a.opts.DB, r.ID)
	if err != nil {
		return repositoryJSON{}, err
	}
	return repositoryView(r, settings), nil
}

func (a *API) listRepositories(w http.ResponseWriter, r *http.Request) {
	repos, err := a.opts.Forges.ListRepositories(r.Context(), forge.RepositoryFilter{})
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	all, err := features.SettingsAll(r.Context(), a.opts.DB)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out := make([]repositoryJSON, 0, len(repos))
	for _, repo := range repos {
		out = append(out, repositoryView(repo, a.reg.SettingsForRepository(all[repo.ID])))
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
	Enabled             *bool                       `json:"enabled"`
	ReproductionEnabled *bool                       `json:"reproduction_enabled"`
	SetupCommand        *string                     `json:"setup_command"`
	TestCommand         *string                     `json:"test_command"`
	AgentNotes          *string                     `json:"agent_notes"`
	PlacementCluster    *string                     `json:"placement_cluster"`
	PlacementNode       *string                     `json:"placement_node"`
	Model               *string                     `json:"model"`
	Features            map[string]featureInputJSON `json:"features"`
}

// featureChanges are the validated feature modes and options of a body.
type featureChanges struct {
	modes   map[string]features.Mode
	options map[string]json.RawMessage
}

// apply stores the changes for a repository. Everything was validated
// before the repository was written, so only the database can fail here.
func (c featureChanges) apply(ctx context.Context, reg *features.Registry, q store.Querier, repositoryID string) error {
	if err := reg.SetModes(ctx, q, repositoryID, c.modes); err != nil {
		return err
	}
	for id, o := range c.options {
		if err := reg.SetOptions(ctx, q, repositoryID, id, o); err != nil {
			return err
		}
	}
	return nil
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
// defaults on create) and returns the patch and the feature changes.
func (f repositoryFields) patch(reg *features.Registry, cur forge.Repository) (forge.RepositoryPatch, featureChanges, error) {
	var none featureChanges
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
			return p, none, fieldError(s.field, "must be at most %d characters", s.max)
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
		return p, none, fieldError("placement_cluster", "must be an Oakestra cluster name (letters, digits, '.', '_', '-')")
	}
	if node != "" && !placementRe.MatchString(node) {
		return p, none, fieldError("placement_node", "must be an Oakestra node name (letters, digits, '.', '_', '-')")
	}
	// Oakestra's direct constraint names a cluster and optionally a node in
	// it; a node alone cannot be expressed.
	if node != "" && cluster == "" {
		return p, none, fieldError("placement_node", "needs placement_cluster as well")
	}

	fc := featureChanges{modes: map[string]features.Mode{}, options: map[string]json.RawMessage{}}
	for id, in := range f.Features {
		if in.Mode == "" && in.Options == nil {
			return p, none, fieldError("features."+id, "needs mode, options or both")
		}
		if in.Mode != "" {
			if err := reg.ValidateMode(id, in.Mode); err != nil {
				return p, none, fieldError("features."+id+".mode", "%v", err)
			}
			fc.modes[id] = in.Mode
		}
		if in.Options != nil {
			opts := in.Options
			if string(opts) == "null" {
				opts = json.RawMessage(`{}`)
			}
			if len(opts) > maxOptionsBytes {
				return p, none, fieldError("features."+id+".options", "must be at most %d bytes", maxOptionsBytes)
			}
			if err := reg.ValidateOptions(id, opts); err != nil {
				return p, none, fieldError("features."+id+".options", "%v", err)
			}
			fc.options[id] = opts
		}
	}
	return p, fc, nil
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
	p, fc, err := b.patch(a.reg, forge.Repository{})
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
	// The features were validated above, so only a database failure can
	// stop this; undo the repository then, rather than leave it half
	// configured.
	if err := fc.apply(r.Context(), a.reg, a.opts.DB, created.ID); err != nil {
		_ = a.opts.Forges.DeleteRepository(context.WithoutCancel(r.Context()), created.ID)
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
	p, fc, err := b.patch(a.reg, cur)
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
	if err := fc.apply(r.Context(), a.reg, a.opts.DB, updated.ID); err != nil {
		httpx.WriteError(w, r, err)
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

func (a *API) deleteRepository(w http.ResponseWriter, r *http.Request) {
	if err := a.opts.Forges.DeleteRepository(r.Context(), r.PathValue("id")); err != nil {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	httpx.NoContent(w)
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
