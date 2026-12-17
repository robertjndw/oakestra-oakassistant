package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// maxRuns caps a run list, as for jobs.
const maxRuns = 200

func (a *API) runRoutes(mux *http.ServeMux, write func(string, http.HandlerFunc)) {
	mux.HandleFunc("GET "+Prefix+"/runs", a.listRuns)
	mux.HandleFunc("GET "+Prefix+"/runs/{id}", a.getRun)
	write("POST "+Prefix+"/runs/{id}/retry", a.retryRun)
	write("POST "+Prefix+"/runs/{id}/cancel", a.cancelRun)
}

type runItemJSON struct {
	Kind   string `json:"kind"`
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"url"`
}

// runJSON is one run. workflow_name is the name in the version the run
// pinned, so it stays readable after a rename or delete. decisions are the
// stored answers of the workflow's ask conditions, keyed by question.
type runJSON struct {
	ID           string                     `json:"id"`
	WorkflowID   string                     `json:"workflow_id"`
	WorkflowName string                     `json:"workflow_name"`
	Version      int                        `json:"version"`
	RepositoryID string                     `json:"repository_id"`
	Item         runItemJSON                `json:"item"`
	State        string                     `json:"state"`
	FinallyState string                     `json:"finally_state,omitempty"`
	Outcome      string                     `json:"outcome,omitempty"`
	Reason       string                     `json:"reason,omitempty"`
	EndStep      string                     `json:"end_step,omitempty"`
	Note         string                     `json:"note,omitempty"`
	Problem      string                     `json:"problem,omitempty"`
	ProblemSince *int64                     `json:"problem_since,omitempty"`
	Decisions    map[string]engine.Decision `json:"decisions"`
	Automatic    bool                       `json:"automatic"`
	Author       string                     `json:"author,omitempty"`
	DryRun       bool                       `json:"dry_run"`
	// Imported marks a run the import of the fixed features wrote; it
	// cannot be retried.
	Imported    bool   `json:"imported"`
	ParentRunID string `json:"parent_run_id,omitempty"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
	EndedAt     *int64 `json:"ended_at,omitempty"`
}

// runStepJSON is one step row. waits_for is set on an open wait: its cases
// as the pinned version defines them; deadline is when it times out.
type runStepJSON struct {
	ID         string          `json:"id"`
	Path       string          `json:"path"`
	Iteration  string          `json:"iteration,omitempty"`
	StepID     string          `json:"step_id,omitempty"`
	Kind       string          `json:"kind"`
	Uses       string          `json:"uses,omitempty"`
	State      string          `json:"state"`
	Outcome    string          `json:"outcome,omitempty"`
	Outputs    map[string]any  `json:"outputs"`
	Event      map[string]any  `json:"event,omitempty"`
	Preview    json.RawMessage `json:"preview,omitempty"`
	Inputs     json.RawMessage `json:"inputs,omitempty"`
	Error      string          `json:"error,omitempty"`
	Note       string          `json:"note,omitempty"`
	Attempt    int             `json:"attempt"`
	JobID      string          `json:"job_id,omitempty"`
	Deadline   *int64          `json:"deadline,omitempty"`
	WaitsFor   *waitJSON       `json:"waits_for,omitempty"`
	StartedAt  int64           `json:"started_at"`
	FinishedAt *int64          `json:"finished_at,omitempty"`
}

type waitJSON struct {
	Cases     workflow.Cases `json:"cases"`
	Timeout   string         `json:"timeout"`
	OnTimeout string         `json:"on_timeout"`
}

type runDetailJSON struct {
	runJSON
	Steps []runStepJSON `json:"steps"`
}

// runNames caches the names of pinned versions while one request renders
// runs, so a list reads each version once.
type runNames struct {
	en   Engine
	defs map[string]*workflow.Definition
}

func (n *runNames) def(ctx context.Context, id string, version int) *workflow.Definition {
	k := id + "@" + strconv.Itoa(version)
	if d, ok := n.defs[k]; ok {
		return d
	}
	var d *workflow.Definition
	if v, err := n.en.Version(ctx, id, version); err == nil {
		d = v.Definition
	}
	n.defs[k] = d
	return d
}

func strOf(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func runView(r engine.Run, def *workflow.Definition) runJSON {
	item, _ := r.Data["item"].(map[string]any)
	kind := "issue"
	if r.Subject.Pull {
		kind = "pull"
	}
	name := ""
	if def != nil {
		name = def.Name
	}
	dec := r.Decisions
	if dec == nil {
		dec = map[string]engine.Decision{}
	}
	return runJSON{
		ID: r.ID, WorkflowID: r.WorkflowID, WorkflowName: name, Version: r.Version, RepositoryID: r.RepositoryID,
		Item:  runItemJSON{Kind: kind, Number: r.Subject.Number, Title: strOf(item, "title"), URL: strOf(item, "url")},
		State: r.State, FinallyState: r.FinallyState, Outcome: r.Outcome, Reason: r.Reason, EndStep: r.EndStep, Note: r.Note,
		Problem: r.Problem, ProblemSince: optMillis(r.ProblemSince), Decisions: dec, Automatic: r.Automatic,
		Author: r.Author, DryRun: r.DryRun, Imported: r.Imported, ParentRunID: r.ParentRunID,
		CreatedAt: store.Millis(r.CreatedAt), UpdatedAt: store.Millis(r.UpdatedAt), EndedAt: optMillis(r.EndedAt),
	}
}

var runStates = map[string]bool{engine.StateRunning: true, engine.StateWaiting: true, engine.StateDone: true,
	engine.StateSkipped: true, engine.StateFailed: true, engine.StateCancelled: true}

func (a *API) listRuns(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	f := engine.RunFilter{WorkflowID: q.Get("workflow_id"), RepositoryID: q.Get("repository_id"), State: q.Get("state"), Limit: maxRuns}
	if f.State != "" && !runStates[f.State] {
		httpx.WriteError(w, r, fieldError("state", "must be one of running, waiting, done, skipped, failed, cancelled"))
		return
	}
	kind, num := q.Get("kind"), q.Get("number")
	switch {
	case kind == "" && num == "":
	case kind != "issue" && kind != "pull":
		httpx.WriteError(w, r, fieldError("kind", "must be issue or pull, together with number"))
		return
	default:
		n, err := strconv.Atoi(num)
		if err != nil || n <= 0 {
			httpx.WriteError(w, r, fieldError("number", "must be the number of an issue or pull request, together with kind"))
			return
		}
		s := forge.IssueSubject(n)
		if kind == "pull" {
			s = forge.PullSubject(n)
		}
		f.Subject = &s
	}
	list, err := en.ListRuns(r.Context(), f)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	names := &runNames{en: en, defs: map[string]*workflow.Definition{}}
	out := make([]runJSON, 0, len(list))
	for _, run := range list {
		out = append(out, runView(run, names.def(r.Context(), run.WorkflowID, run.Version)))
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func runError(err error) error {
	if errors.Is(err, engine.ErrNotFound) {
		return httpx.NotFound("run not found")
	}
	return workflowError(err)
}

func (a *API) getRun(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	run, err := en.GetRun(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, runError(err))
		return
	}
	a.writeRun(w, r, en, http.StatusOK, run)
}

func (a *API) writeRun(w http.ResponseWriter, r *http.Request, en Engine, status int, run engine.Run) {
	rows, err := en.RunSteps(r.Context(), run.ID)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	names := &runNames{en: en, defs: map[string]*workflow.Definition{}}
	def := names.def(r.Context(), run.WorkflowID, run.Version)
	out := runDetailJSON{runJSON: runView(run, def), Steps: make([]runStepJSON, 0, len(rows))}
	for _, s := range rows {
		sj := runStepJSON{ID: s.ID, Path: s.Path, Iteration: s.Iteration, StepID: s.StepID, Kind: s.Kind, Uses: s.Uses,
			State: s.State, Outcome: s.Outcome, Outputs: s.Outputs, Event: s.Event, Preview: s.Preview, Error: s.Error,
			Note: s.Note, Attempt: s.Attempt, JobID: s.JobID, StartedAt: store.Millis(s.StartedAt), FinishedAt: optMillis(s.FinishedAt)}
		if sj.Outputs == nil {
			sj.Outputs = map[string]any{}
		}
		if len(sj.Event) == 0 {
			sj.Event = nil
		}
		if len(s.Inputs) > 0 && string(s.Inputs) != "{}" {
			sj.Inputs = s.Inputs
		}
		if s.Kind == "wait" && s.State == engine.StateWaiting {
			sj.Deadline = optMillis(s.Deadline)
			if st := stepAt(def, s.Path); st != nil && st.Wait != nil {
				sj.WaitsFor = &waitJSON{Cases: st.Wait.For, Timeout: st.Wait.Timeout.String(), OnTimeout: st.Wait.OnTimeout}
			}
		}
		out.Steps = append(out.Steps, sj)
	}
	httpx.WriteJSON(w, status, out)
}

var pathPart = regexp.MustCompile(`^(steps|finally)\[(\d+)\]`)

// stepAt finds the step at a run_steps path such as
// steps[2].repeat.steps[0] or finally[1] in the pinned definition.
func stepAt(d *workflow.Definition, path string) *workflow.Step {
	if d == nil {
		return nil
	}
	list := d.Steps
	var cur *workflow.Step
	for path != "" {
		m := pathPart.FindStringSubmatch(path)
		if m == nil {
			return nil
		}
		if m[1] == "finally" {
			if cur != nil {
				return nil
			}
			list = d.Finally
		}
		i, _ := strconv.Atoi(m[2])
		if i >= len(list) {
			return nil
		}
		cur = &list[i]
		path = path[len(m[0]):]
		if path == "" {
			break
		}
		const rep = ".repeat."
		if len(path) < len(rep) || path[:len(rep)] != rep || cur.Repeat == nil {
			return nil
		}
		path = path[len(rep):]
		list = cur.Repeat.Steps
	}
	return cur
}

func (a *API) retryRun(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	run, err := en.Retry(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, runError(err))
		return
	}
	a.writeRun(w, r, en, http.StatusOK, run)
}

func (a *API) cancelRun(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	run, err := en.Cancel(r.Context(), r.PathValue("id"), userName(r))
	if err != nil {
		httpx.WriteError(w, r, runError(err))
		return
	}
	a.writeRun(w, r, en, http.StatusOK, run)
}

// startRunBody runs a workflow by hand on one issue or pull request. kind
// is required: on most forges a pull request is also an issue, so the
// number alone does not say which the admin means.
type startRunBody struct {
	RepositoryID string `json:"repository_id"`
	Kind         string `json:"kind"`
	Number       int    `json:"number"`
	DryRun       bool   `json:"dry_run"`
}

func (a *API) startRun(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	var b startRunBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	switch {
	case b.RepositoryID == "":
		httpx.WriteError(w, r, fieldError("repository_id", "is required"))
		return
	case b.Kind != "issue" && b.Kind != "pull":
		httpx.WriteError(w, r, fieldError("kind", "must be issue or pull"))
		return
	case b.Number <= 0:
		httpx.WriteError(w, r, fieldError("number", "must be the number of an issue or pull request"))
		return
	}
	s := forge.IssueSubject(b.Number)
	if b.Kind == "pull" {
		s = forge.PullSubject(b.Number)
	}
	if _, err := a.opts.Forges.GetRepository(r.Context(), b.RepositoryID); err != nil {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	run, err := en.Start(ctx, engine.StartRequest{WorkflowID: r.PathValue("id"), RepositoryID: b.RepositoryID, Subject: s,
		DryRun: b.DryRun, By: userName(r)})
	if err != nil {
		httpx.WriteError(w, r, workflowError(err))
		return
	}
	a.writeRun(w, r, en, http.StatusCreated, run)
}
