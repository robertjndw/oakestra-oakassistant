package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/auth"
	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Engine is what the workflow and run routes need; *engine.Engine
// implements it.
type Engine interface {
	Workflows(ctx context.Context) ([]engine.Workflow, error)
	Workflow(ctx context.Context, id string) (engine.Workflow, error)
	Save(ctx context.Context, req engine.SaveRequest) (engine.Saved, error)
	Validate(ctx context.Context, d *workflow.Definition) (workflow.Problems, []string, error)
	SetEnabled(ctx context.Context, id string, enabled bool) error
	Delete(ctx context.Context, id, by string) error
	Versions(ctx context.Context, id string) ([]engine.Version, error)
	Version(ctx context.Context, id string, n int) (engine.Version, error)
	RepositoryIDs(ctx context.Context, workflowID string) ([]string, error)
	WorkflowIDsForRepository(ctx context.Context, repoID string) ([]string, error)
	Catalog() *workflow.Catalog

	Start(ctx context.Context, req engine.StartRequest) (engine.Run, error)
	PlanBackfill(ctx context.Context, workflowID, repoID string) (engine.BackfillPlan, error)
	Backfill(ctx context.Context, req engine.BackfillRequest) (engine.BackfillResult, error)
	OutcomeWindows(ctx context.Context, workflowID, repoID string, since time.Time) ([]engine.OutcomeWindow, error)
	SummarizeOutcomes(uses string, outcomes []json.RawMessage) (json.RawMessage, bool, error)

	ListRuns(ctx context.Context, f engine.RunFilter) ([]engine.Run, error)
	GetRun(ctx context.Context, id string) (engine.Run, error)
	RunSteps(ctx context.Context, id string) ([]engine.RunStep, error)
	RunsOfJobs(ctx context.Context, jobIDs []string) (map[string]string, error)
	Retry(ctx context.Context, runID string) (engine.Run, error)
	Cancel(ctx context.Context, runID, by string) (engine.Run, error)
	SuccessfulDryRun(ctx context.Context) (bool, error)
}

var _ Engine = (*engine.Engine)(nil)

func (a *API) workflowRoutes(mux *http.ServeMux, write func(string, http.HandlerFunc)) {
	mux.HandleFunc("GET "+Prefix+"/workflow-templates", a.listTemplates)
	mux.HandleFunc("GET "+Prefix+"/workflow-catalog", a.workflowCatalog)
	mux.HandleFunc("GET "+Prefix+"/workflows", a.listWorkflows)
	write("POST "+Prefix+"/workflows", a.createWorkflow)
	// Admin only although it stores nothing: it reads the forge's
	// visibility of the repositories the definition names.
	write("POST "+Prefix+"/workflows/validate", a.validateWorkflow)
	mux.HandleFunc("GET "+Prefix+"/workflows/{id}", a.getWorkflow)
	write("PUT "+Prefix+"/workflows/{id}", a.updateWorkflow)
	write("DELETE "+Prefix+"/workflows/{id}", a.deleteWorkflow)
	write("POST "+Prefix+"/workflows/{id}/enable", a.enableWorkflow(true))
	write("POST "+Prefix+"/workflows/{id}/disable", a.enableWorkflow(false))
	mux.HandleFunc("GET "+Prefix+"/workflows/{id}/versions", a.listVersions)
	mux.HandleFunc("GET "+Prefix+"/workflows/{id}/versions/{n}", a.getVersion)
	mux.HandleFunc("GET "+Prefix+"/workflows/{id}/export", a.exportWorkflow)
	write("POST "+Prefix+"/workflows/{id}/repositories/{repository_id}", a.attachRepository)
	write("DELETE "+Prefix+"/workflows/{id}/repositories/{repository_id}", a.detachRepository)
	write("POST "+Prefix+"/workflows/{id}/runs", a.startRun)
	write("PUT "+Prefix+"/workflows/{id}/triggers/{trigger}/secret", a.setTriggerSecret)
	// Both backfill routes are admin only: the plan reads the forge with
	// the connection's credentials, and a backfill can start a hundred
	// model runs at once.
	write("GET "+Prefix+"/workflows/{id}/backfill", a.backfillPlan)
	write("POST "+Prefix+"/workflows/{id}/backfill", a.backfill)
	mux.HandleFunc("GET "+Prefix+"/workflows/{id}/outcomes", a.workflowOutcomes)
}

func (a *API) engine(w http.ResponseWriter, r *http.Request) (Engine, bool) {
	if a.opts.Engine == nil {
		httpx.WriteError(w, r, httpx.Unavailable("the workflow engine is not running"))
		return nil, false
	}
	return a.opts.Engine, true
}

// workflowJSON is a workflow with its current version. definition is the
// canonical JSON (workflow.Definition.Encode); repositories are the
// connection:owner/name references it names, repository_ids what they
// resolved to when it was saved.
type workflowJSON struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Description   string          `json:"description"`
	Enabled       bool            `json:"enabled"`
	Version       int             `json:"version"`
	Definition    json.RawMessage `json:"definition"`
	Repositories  []string        `json:"repositories"`
	RepositoryIDs []string        `json:"repository_ids"`
	// Triggers are the triggers without an item (webhook, schedule,
	// manual) of the current version; only the workflow's own route fills
	// them, lists leave them out.
	Triggers  []triggerJSON `json:"triggers,omitempty"`
	CreatedAt int64         `json:"created_at"`
	UpdatedAt int64         `json:"updated_at"`
}

// savedJSON is a workflow after a save, with the warnings that did not
// stop it.
type savedJSON struct {
	workflowJSON
	Warnings []string `json:"warnings"`
}

type versionJSON struct {
	Version    int             `json:"version"`
	Definition json.RawMessage `json:"definition"`
	CreatedBy  string          `json:"created_by"`
	CreatedAt  int64           `json:"created_at"`
}

func encodeDefinition(d *workflow.Definition) (json.RawMessage, error) {
	if d == nil {
		return json.RawMessage("null"), nil
	}
	raw, err := d.Encode()
	return json.RawMessage(raw), err
}

func (a *API) workflowView(ctx context.Context, en Engine, wf engine.Workflow) (workflowJSON, error) {
	def, err := encodeDefinition(wf.Definition)
	if err != nil {
		return workflowJSON{}, err
	}
	ids, err := en.RepositoryIDs(ctx, wf.ID)
	if err != nil {
		return workflowJSON{}, err
	}
	refs := []string{}
	desc := ""
	if wf.Definition != nil {
		refs = append(refs, wf.Definition.Repositories...)
		desc = wf.Definition.Description
	}
	return workflowJSON{ID: wf.ID, Name: wf.Name, Description: desc, Enabled: wf.Enabled, Version: wf.Version,
		Definition: def, Repositories: refs, RepositoryIDs: ids,
		CreatedAt: store.Millis(wf.CreatedAt), UpdatedAt: store.Millis(wf.UpdatedAt)}, nil
}

func (a *API) listWorkflows(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	list, err := en.Workflows(r.Context())
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	repoID := r.URL.Query().Get("repository_id")
	out := make([]workflowJSON, 0, len(list))
	for _, wf := range list {
		v, err := a.workflowView(r.Context(), en, wf)
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		if repoID != "" && !slices.Contains(v.RepositoryIDs, repoID) {
			continue
		}
		out = append(out, v)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) getWorkflow(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	wf, err := en.Workflow(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, workflowError(err))
		return
	}
	v, err := a.workflowView(r.Context(), en, wf)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if v.Triggers, err = a.triggerViews(r.Context(), wf.ID); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, v)
}

// workflowBody is the body of create, update and validate: the definition
// either as a JSON object or as YAML text, never both. enabled applies to
// create and update (left out: enabled for a new workflow, unchanged for
// an existing one); base_version is required on update and is the version
// the change was made on.
type workflowBody struct {
	Definition  json.RawMessage `json:"definition"`
	YAML        *string         `json:"yaml"`
	Enabled     *bool           `json:"enabled"`
	BaseVersion int             `json:"base_version"`
}

func (b workflowBody) decode() (*workflow.Definition, error) {
	hasDef := len(b.Definition) > 0 && string(b.Definition) != "null"
	switch {
	case hasDef && b.YAML != nil:
		return nil, fieldError("definition", "send either definition or yaml, not both")
	case hasDef:
		d, err := workflow.DecodeJSON(b.Definition)
		if err != nil {
			return nil, problemsError(err, "definition")
		}
		return d, nil
	case b.YAML != nil:
		d, err := workflow.DecodeYAML([]byte(*b.YAML))
		if err != nil {
			return nil, problemsError(err, "yaml")
		}
		return d, nil
	}
	return nil, fieldError("definition", "is required (or yaml)")
}

// problemsJSON is the details member of a 422 that refuses a definition:
// every problem with its path in the definition.
type problemsJSON struct {
	Problems workflow.Problems `json:"problems"`
}

// problemsError turns workflow.Problems into a 422 whose message names the
// first problem and whose details list all of them; field prefixes the
// message when a problem has no path of its own.
func problemsError(err error, field string) error {
	ps, ok := errors.AsType[workflow.Problems](err)
	if !ok || len(ps) == 0 {
		return err
	}
	first := ps[0]
	path := first.Path
	if path == "" {
		path = field
	}
	msg := first.Message
	if path != "" {
		msg = path + ": " + msg
	}
	switch n := len(ps) - 1; {
	case n == 1:
		msg += " (and 1 more problem)"
	case n > 1:
		msg += fmt.Sprintf(" (and %d more problems)", n)
	}
	e := httpx.Unprocessable("%s", msg)
	e.Details = problemsJSON{Problems: ps}
	return e
}

// workflowError maps engine errors to HTTP errors; anything else is a 500
// whose cause is logged.
func workflowError(err error) error {
	if _, ok := errors.AsType[workflow.Problems](err); ok {
		return problemsError(err, "")
	}
	if ce, ok := errors.AsType[*engine.ConflictError](err); ok {
		return httpx.Conflict("%s", ce.Error())
	}
	if se, ok := errors.AsType[*engine.StateError](err); ok {
		return httpx.InvalidState("%s", se.Msg)
	}
	switch {
	case errors.Is(err, engine.ErrNotFound):
		return httpx.NotFound("workflow not found")
	case errors.Is(err, forge.ErrRepositoryNotFound):
		return httpx.NotFound("repository not found")
	case errors.Is(err, forge.ErrConnectionNotFound):
		return httpx.NotFound("the repository's connection does not exist")
	case errors.Is(err, forge.ErrNotFound):
		return httpx.NotFound("no such issue or pull request on the forge")
	case errors.Is(err, context.DeadlineExceeded):
		return forgeError(err)
	}
	if _, ok := forge.AsRateLimit(err); ok {
		return forgeError(err)
	}
	for _, s := range []error{forge.ErrUnauthorized, forge.ErrForbidden, forge.ErrNotInstalled, forge.ErrInvalid} {
		if errors.Is(err, s) {
			return forgeError(err)
		}
	}
	return err
}

func userName(r *http.Request) string {
	if u, ok := auth.UserFrom(r.Context()); ok {
		return u.Name
	}
	return ""
}

func (a *API) writeSaved(w http.ResponseWriter, r *http.Request, en Engine, status int, s engine.Saved) {
	v, err := a.workflowView(r.Context(), en, s.Workflow)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	warnings := s.Warnings
	if warnings == nil {
		warnings = []string{}
	}
	httpx.WriteJSON(w, status, savedJSON{workflowJSON: v, Warnings: warnings})
}

func (a *API) createWorkflow(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	var b workflowBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if b.BaseVersion != 0 {
		httpx.WriteError(w, r, fieldError("base_version", "only applies to an update"))
		return
	}
	d, err := b.decode()
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	s, err := en.Save(ctx, engine.SaveRequest{Definition: d, Enabled: b.Enabled, By: userName(r)})
	if err != nil {
		httpx.WriteError(w, r, workflowError(err))
		return
	}
	a.writeSaved(w, r, en, http.StatusCreated, s)
}

func (a *API) updateWorkflow(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	var b workflowBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if b.BaseVersion <= 0 {
		httpx.WriteError(w, r, fieldError("base_version", "is required: the version your change was made on"))
		return
	}
	d, err := b.decode()
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	s, err := en.Save(ctx, engine.SaveRequest{ID: r.PathValue("id"), Definition: d, Enabled: b.Enabled, By: userName(r),
		BaseVersion: b.BaseVersion})
	if err != nil {
		httpx.WriteError(w, r, workflowError(err))
		return
	}
	a.writeSaved(w, r, en, http.StatusOK, s)
}

type validateJSON struct {
	Problems workflow.Problems `json:"problems"`
	Warnings []string          `json:"warnings"`
	// Definition and YAML are the input in both encodings, present
	// whenever it decoded, problems or not, and absent when it did not.
	// They are the definition as written (settings references stay), so
	// the editor can switch between its views without a round trip of its
	// own.
	Definition json.RawMessage `json:"definition,omitempty"`
	YAML       string          `json:"yaml,omitempty"`
}

// validateWorkflow answers 200 with the problems a save would refuse, so
// the editor can show them per path; only a body that is not a workflow
// body at all is an error.
func (a *API) validateWorkflow(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	var b workflowBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out := validateJSON{Problems: workflow.Problems{}, Warnings: []string{}}
	d, err := b.decode()
	if err != nil {
		if he, ok := errors.AsType[*httpx.Error](err); ok {
			if pj, ok := he.Details.(problemsJSON); ok {
				out.Problems = pj.Problems
				httpx.WriteJSON(w, http.StatusOK, out)
				return
			}
		}
		httpx.WriteError(w, r, err)
		return
	}
	// Encoded before Validate, which judges the settings' expansion.
	if out.Definition, err = encodeDefinition(d); err == nil {
		var y []byte
		y, err = d.EncodeYAML()
		out.YAML = string(y)
	}
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	ps, warnings, err := en.Validate(ctx, d)
	if err != nil {
		httpx.WriteError(w, r, workflowError(err))
		return
	}
	if ps != nil {
		out.Problems = ps
	}
	if warnings != nil {
		out.Warnings = warnings
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) enableWorkflow(on bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		en, ok := a.engine(w, r)
		if !ok {
			return
		}
		if err := en.SetEnabled(r.Context(), r.PathValue("id"), on); err != nil {
			httpx.WriteError(w, r, workflowError(err))
			return
		}
		a.getWorkflow(w, r)
	}
}

func (a *API) deleteWorkflow(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	if err := en.Delete(r.Context(), r.PathValue("id"), userName(r)); err != nil {
		httpx.WriteError(w, r, workflowError(err))
		return
	}
	httpx.NoContent(w)
}

func versionView(v engine.Version) (versionJSON, error) {
	def, err := encodeDefinition(v.Definition)
	if err != nil {
		return versionJSON{}, err
	}
	return versionJSON{Version: v.Version, Definition: def, CreatedBy: v.CreatedBy, CreatedAt: store.Millis(v.CreatedAt)}, nil
}

func (a *API) listVersions(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if _, err := en.Workflow(r.Context(), id); err != nil {
		httpx.WriteError(w, r, workflowError(err))
		return
	}
	list, err := en.Versions(r.Context(), id)
	if err != nil {
		httpx.WriteError(w, r, workflowError(err))
		return
	}
	out := make([]versionJSON, 0, len(list))
	for _, v := range list {
		vj, err := versionView(v)
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		out = append(out, vj)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// getVersion also serves versions of a deleted workflow, so a run of it
// can still show what it ran.
func (a *API) getVersion(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 {
		httpx.WriteError(w, r, httpx.NotFound("version not found"))
		return
	}
	v, err := en.Version(r.Context(), r.PathValue("id"), n)
	if errors.Is(err, engine.ErrNotFound) {
		httpx.WriteError(w, r, httpx.NotFound("version not found"))
		return
	}
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	vj, err := versionView(v)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, vj)
}

// exportWorkflow answers the current version (or ?version=n) as YAML, in
// the canonical form: decoding it gives the same definition again.
func (a *API) exportWorkflow(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	var d *workflow.Definition
	if q := r.URL.Query().Get("version"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n < 1 {
			httpx.WriteError(w, r, fieldError("version", "must be a version number"))
			return
		}
		v, err := en.Version(r.Context(), id, n)
		if errors.Is(err, engine.ErrNotFound) {
			httpx.WriteError(w, r, httpx.NotFound("version not found"))
			return
		}
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		d = v.Definition
	} else {
		wf, err := en.Workflow(r.Context(), id)
		if err != nil {
			httpx.WriteError(w, r, workflowError(err))
			return
		}
		d = wf.Definition
	}
	y, err := d.EncodeYAML()
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(y)
}

type templateJSON struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	YAML        string          `json:"yaml"`
	Definition  json.RawMessage `json:"definition"`
}

func (a *API) listTemplates(w http.ResponseWriter, r *http.Request) {
	ts := workflow.Templates()
	out := make([]templateJSON, 0, len(ts))
	for _, t := range ts {
		d, err := t.Definition()
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		def, err := encodeDefinition(d)
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		out = append(out, templateJSON{ID: t.ID, Name: d.Name, Description: d.Description, YAML: string(t.YAML), Definition: def})
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// workflowCatalog serves the catalog definitions are validated against:
// what the builder may offer. The engine has it from the step registry it
// was built with, so the API names no step type itself.
func (a *API) workflowCatalog(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	httpx.WriteJSON(w, http.StatusOK, en.Catalog())
}

// repositoryRef is how workflows name a repository: connection:owner/name.
func (a *API) repositoryRef(ctx context.Context, repo forge.Repository) (string, error) {
	c, err := a.opts.Forges.GetConnection(ctx, repo.ConnectionID)
	if err != nil {
		return "", err
	}
	return c.Name + ":" + repo.Repo.FullName(), nil
}

// withRepository returns refs with ref added (add) or every
// reference to the same repository removed, comparing without case as the
// engine resolves them; changed is false when nothing would change.
func withRepository(refs []string, ref string, add bool) (out []string, changed bool) {
	out = []string{}
	found := false
	for _, r := range refs {
		if strings.EqualFold(r, ref) {
			found = true
			if !add {
				changed = true
				continue
			}
		}
		out = append(out, r)
	}
	if add && !found {
		out = append(out, ref)
		changed = true
	}
	return out, changed
}

// setRepository saves a new version of workflow id with repo attached or
// detached; base 0 saves over whatever version is current. It returns the
// saved workflow, or the current one when nothing had to change.
func (a *API) setRepository(ctx context.Context, en Engine, id string, repo forge.Repository, add bool, base int, by string) (engine.Saved, error) {
	wf, err := en.Workflow(ctx, id)
	if err != nil {
		return engine.Saved{}, err
	}
	if base > 0 && base != wf.Version {
		return engine.Saved{}, &engine.ConflictError{Current: wf.Version}
	}
	ref, err := a.repositoryRef(ctx, repo)
	if err != nil {
		return engine.Saved{}, err
	}
	refs, changed := withRepository(wf.Definition.Repositories, ref, add)
	if !changed {
		return engine.Saved{Workflow: wf}, nil
	}
	// The engine may share the definition it returned, so the change goes
	// into a deep copy, made through the canonical encoding.
	raw, err := wf.Definition.Encode()
	if err != nil {
		return engine.Saved{}, err
	}
	d, err := workflow.DecodeJSON(raw)
	if err != nil {
		return engine.Saved{}, err
	}
	d.Repositories = refs
	return en.Save(ctx, engine.SaveRequest{ID: wf.ID, Definition: d, By: by, BaseVersion: wf.Version})
}

func (a *API) attachRepository(w http.ResponseWriter, r *http.Request) {
	a.changeRepository(w, r, true)
}

func (a *API) detachRepository(w http.ResponseWriter, r *http.Request) {
	a.changeRepository(w, r, false)
}

// changeRepository attaches or detaches a repository as an ordinary new
// version of the workflow. ?base_version= guards against a lost update
// like PUT does; left out, it applies to the current version.
func (a *API) changeRepository(w http.ResponseWriter, r *http.Request, add bool) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	base := 0
	if q := r.URL.Query().Get("base_version"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n < 1 {
			httpx.WriteError(w, r, fieldError("base_version", "must be a version number"))
			return
		}
		base = n
	}
	repo, err := a.opts.Forges.GetRepository(r.Context(), r.PathValue("repository_id"))
	if err != nil {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	s, err := a.setRepository(ctx, en, r.PathValue("id"), repo, add, base, userName(r))
	if err != nil {
		httpx.WriteError(w, r, workflowError(err))
		return
	}
	a.writeSaved(w, r, en, http.StatusOK, s)
}
