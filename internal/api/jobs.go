package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/auth"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// JobService is what the job routes need; *jobs.Manager implements it.
type JobService interface {
	List(ctx context.Context, f jobs.Filter) ([]jobs.Job, error)
	Get(ctx context.Context, id string) (jobs.Job, error)
	Events(ctx context.Context, id string) ([]jobs.Event, error)
	Trigger(ctx context.Context, req jobs.ManualRequest) (jobs.Job, bool, error)
	Retry(ctx context.Context, id string) (jobs.Job, error)
	Cancel(ctx context.Context, id, reason string) (jobs.Job, error)
	// Outcomes reads the checked outcomes of a repository's feature jobs
	// published since a time; it never calls the forge.
	Outcomes(ctx context.Context, repoID, feature string, since time.Time) (jobs.OutcomeWindow, error)
	// PlanBackfill and Backfill run a feature on a repository's existing
	// items; the plan reads the forge, Backfill queues jobs.
	PlanBackfill(ctx context.Context, repositoryID, feature string) (jobs.BackfillPlan, error)
	Backfill(ctx context.Context, req jobs.BackfillRequest) (jobs.BackfillResult, error)
}

func (a *API) jobRoutes(mux *http.ServeMux, write func(string, http.HandlerFunc)) {
	mux.HandleFunc("GET "+Prefix+"/jobs", a.listJobs)
	mux.HandleFunc("GET "+Prefix+"/jobs/{id}", a.getJob)
	write("POST "+Prefix+"/jobs", a.triggerJob)
	write("POST "+Prefix+"/jobs/{id}/retry", a.retryJob)
	write("POST "+Prefix+"/jobs/{id}/cancel", a.cancelJob)
}

type jobSubjectJSON struct {
	Kind   string `json:"kind"`
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"url"`
}

type llmUsageJSON struct {
	Requests         int   `json:"requests"`
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	// Steps is what the agent's transcript reports, 0 until the runner
	// delivered its result.
	Steps int `json:"steps"`
}

// jobJSON follows the frontend's Job type; the fields after finished_at
// are extras the type does not declare yet.
type jobJSON struct {
	ID           string `json:"id"`
	RepositoryID string `json:"repository_id"`
	Feature      string `json:"feature"`
	// Phase names the kind of job of a feature whose jobs come in several
	// (fix_issue: plan, implement, feedback), so the UI can label it.
	Phase      string         `json:"phase,omitempty"`
	Subject    jobSubjectJSON `json:"subject"`
	State      jobs.State     `json:"state"`
	Error      string         `json:"error,omitempty"`
	CreatedAt  int64          `json:"created_at"`
	StartedAt  *int64         `json:"started_at,omitempty"`
	FinishedAt *int64         `json:"finished_at,omitempty"`

	DryRun  bool          `json:"dry_run"`
	Mode    features.Mode `json:"mode,omitempty"`
	HeadSHA string        `json:"head_sha,omitempty"`
	Attempt int           `json:"attempt"`
	Model   string        `json:"model,omitempty"`
	// DecisionModel is the decision model the job was given at launch; it
	// may still have fallen back to the language model (see the events).
	DecisionModel string       `json:"decision_model,omitempty"`
	LLMUsage      llmUsageJSON `json:"llm_usage"`
	// ErrorKind is the runner's classification of an incomplete run
	// (jobapi.Error*), so the UI can tell a limit from an endpoint problem.
	ErrorKind string `json:"error_kind,omitempty"`
	// Limits are the limits the job was launched with; absent before its
	// first launch and after a manual retry until the next one.
	Limits *jobs.Limits `json:"limits,omitempty"`
}

type jobEventJSON struct {
	Seq     int    `json:"seq"`
	At      int64  `json:"at"`
	Message string `json:"message"`
}

// jobDetailJSON adds what only the detail view shows. result, preview and
// transcript are stored JSON documents passed through as they are.
type jobDetailJSON struct {
	jobJSON
	Outcome    string          `json:"outcome,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	Preview    json.RawMessage `json:"preview,omitempty"`
	Transcript json.RawMessage `json:"transcript,omitempty"`
	Events     []jobEventJSON  `json:"events"`
}

func jobView(j jobs.Job) jobJSON {
	var lim *jobs.Limits
	if j.Limits.Set() {
		lim = &j.Limits
	}
	return jobJSON{
		ID: j.ID, RepositoryID: j.RepositoryID, Feature: j.Feature, Phase: j.Phase,
		Subject: jobSubjectJSON{Kind: j.SubjectKind, Number: j.Number, Title: j.SubjectTitle, URL: j.SubjectURL},
		State:   j.State, Error: j.Error, CreatedAt: store.Millis(j.CreatedAt),
		StartedAt: optMillis(j.StartedAt), FinishedAt: optMillis(j.FinishedAt),
		DryRun: j.DryRun, Mode: j.Mode, HeadSHA: j.HeadSHA, Attempt: j.Attempt, Model: j.Model,
		DecisionModel: j.DecisionModel,
		LLMUsage: llmUsageJSON{Requests: j.LLMRequests, PromptTokens: j.LLMPromptTokens, CompletionTokens: j.LLMCompletionTokens,
			Steps: j.Steps()},
		ErrorKind: j.ErrorKind, Limits: lim,
	}
}

func (a *API) jobs(w http.ResponseWriter, r *http.Request) (JobService, bool) {
	if a.opts.Jobs == nil {
		httpx.WriteError(w, r, httpx.Unavailable("the job system is not running"))
		return nil, false
	}
	return a.opts.Jobs, true
}

func (a *API) listJobs(w http.ResponseWriter, r *http.Request) {
	js, ok := a.jobs(w, r)
	if !ok {
		return
	}
	f := jobs.Filter{RepositoryID: r.URL.Query().Get("repository_id"), State: jobs.State(r.URL.Query().Get("state"))}
	if f.State != "" && !f.State.Valid() {
		httpx.WriteError(w, r, fieldError("state", "must be one of queued, launching, running, publishing, done, failed, cancelled"))
		return
	}
	list, err := js.List(r.Context(), f)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out := make([]jobJSON, 0, len(list))
	for _, j := range list {
		out = append(out, jobView(j))
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) getJob(w http.ResponseWriter, r *http.Request) {
	js, ok := a.jobs(w, r)
	if !ok {
		return
	}
	j, err := js.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, jobError(err))
		return
	}
	evs, err := js.Events(r.Context(), j.ID)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	d := jobDetailJSON{jobJSON: jobView(j), Outcome: j.Outcome, Result: j.Result, Preview: j.Preview,
		Transcript: j.Transcript, Events: make([]jobEventJSON, 0, len(evs))}
	for _, e := range evs {
		d.Events = append(d.Events, jobEventJSON{Seq: e.Seq, At: store.Millis(e.At), Message: e.Message})
	}
	httpx.WriteJSON(w, http.StatusOK, d)
}

type triggerJobBody struct {
	RepositoryID string `json:"repository_id"`
	Feature      string `json:"feature"`
	Number       int    `json:"number"`
	DryRun       bool   `json:"dry_run"`
}

func (a *API) triggerJob(w http.ResponseWriter, r *http.Request) {
	js, ok := a.jobs(w, r)
	if !ok {
		return
	}
	var b triggerJobBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	switch {
	case b.RepositoryID == "":
		httpx.WriteError(w, r, fieldError("repository_id", "is required"))
		return
	case b.Feature == "":
		httpx.WriteError(w, r, fieldError("feature", "is required"))
		return
	case b.Number <= 0:
		httpx.WriteError(w, r, fieldError("number", "must be the number of an issue or pull request"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	j, created, err := js.Trigger(ctx, jobs.ManualRequest{RepositoryID: b.RepositoryID, Feature: b.Feature, Number: b.Number, DryRun: b.DryRun})
	if err != nil {
		httpx.WriteError(w, r, jobError(err))
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	httpx.WriteJSON(w, status, jobView(j))
}

func (a *API) retryJob(w http.ResponseWriter, r *http.Request) {
	js, ok := a.jobs(w, r)
	if !ok {
		return
	}
	j, err := js.Retry(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, jobError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, jobView(j))
}

func (a *API) cancelJob(w http.ResponseWriter, r *http.Request) {
	js, ok := a.jobs(w, r)
	if !ok {
		return
	}
	reason := "Cancelled from the dashboard."
	if u, ok := auth.UserFrom(r.Context()); ok && u.Name != "" {
		reason = "Cancelled from the dashboard by " + u.Name + "."
	}
	j, err := js.Cancel(r.Context(), r.PathValue("id"), reason)
	if err != nil {
		httpx.WriteError(w, r, jobError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, jobView(j))
}

// jobError maps job and trigger errors to HTTP errors; forge failures get
// the same plain messages as the connection routes.
func jobError(err error) error {
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		return httpx.NotFound("job not found")
	case errors.Is(err, jobs.ErrState):
		msg := err.Error()
		if se, ok := errors.AsType[*jobs.StateError](err); ok {
			msg = se.Msg
		}
		return httpx.InvalidState("%s", msg)
	case errors.Is(err, jobs.ErrUnknownFeature), errors.Is(err, features.ErrNotImplemented):
		return fieldError("feature", "names no feature that can run jobs yet")
	case errors.Is(err, jobs.ErrFeatureOff):
		return httpx.InvalidState("the feature is off for this repository; turn it on or ask for a dry run")
	case errors.Is(err, forge.ErrRepositoryNotFound):
		return httpx.NotFound("repository not found")
	case errors.Is(err, forge.ErrNotFound):
		return httpx.NotFound("no such issue or pull request for this feature on the forge")
	case errors.Is(err, forge.ErrConnectionNotFound):
		return httpx.NotFound("the repository's connection does not exist")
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
