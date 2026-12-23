package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/auth"
	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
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
	write("POST "+Prefix+"/runs/{id}/answer", a.answerRun)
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
	ID           string `json:"id"`
	WorkflowID   string `json:"workflow_id"`
	WorkflowName string `json:"workflow_name"`
	Version      int    `json:"version"`
	RepositoryID string `json:"repository_id"`
	// Item is null for a run of a workflow whose triggers have no item
	// (a webhook, a schedule, a form); RepositoryID is "" then, and
	// TriggerEvent names the event that started it.
	Item         *runItemJSON `json:"item"`
	TriggerEvent string       `json:"trigger_event,omitempty"`
	// StartedBy says what started the run: {kind, name, trigger?}.
	StartedBy    engine.StartedBy           `json:"started_by"`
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
	ParentRunID  string                     `json:"parent_run_id,omitempty"`
	// Waiting, NothingDone (done with every step skipped,
	// finally included; never a dry run or one with a reason) and StartedWith
	// (a form's first values, for admins) are set in lists only.
	Waiting     *waitingJSON `json:"waiting,omitempty"`
	NothingDone bool         `json:"nothing_done,omitempty"`
	StartedWith string       `json:"started_with,omitempty"`
	CreatedAt   int64        `json:"created_at"`
	UpdatedAt   int64        `json:"updated_at"`
	EndedAt     *int64       `json:"ended_at,omitempty"`
}

// runStepJSON is one step row. waits_for is set on an open wait: its cases
// as the pinned version defines them; deadline is when it times out, or
// when a delay that still pauses passes.
type runStepJSON struct {
	ID        string          `json:"id"`
	Path      string          `json:"path"`
	Iteration string          `json:"iteration,omitempty"`
	StepID    string          `json:"step_id,omitempty"`
	Kind      string          `json:"kind"`
	Uses      string          `json:"uses,omitempty"`
	State     string          `json:"state"`
	Outcome   string          `json:"outcome,omitempty"`
	Outputs   map[string]any  `json:"outputs"`
	Event     map[string]any  `json:"event,omitempty"`
	Preview   json.RawMessage `json:"preview,omitempty"`
	Inputs    json.RawMessage `json:"inputs,omitempty"`
	Error     string          `json:"error,omitempty"`
	Note      string          `json:"note,omitempty"`
	Attempt   int             `json:"attempt"`
	JobID     string          `json:"job_id,omitempty"`
	// Usage sums up the job of an agent step once it has one, so a run's
	// page needs no request per step.
	Usage *stepUsageJSON `json:"usage,omitempty"`
	// Job is where an agent step's job stands while the step runs: it may
	// still wait for a slot or a new attempt.
	Job        *stepJobJSON `json:"job,omitempty"`
	Deadline   *int64       `json:"deadline,omitempty"`
	WaitsFor   *waitJSON    `json:"waits_for,omitempty"`
	StartedAt  int64        `json:"started_at"`
	FinishedAt *int64       `json:"finished_at,omitempty"`
}

// stepUsageJSON is what an agent step's job used against its limits.
// The ceilings are 0 before the job's first launch; duration_ms is 0 until
// the job has started and finished.
type stepUsageJSON struct {
	Model         string `json:"model,omitempty"`
	DecisionModel string `json:"decision_model,omitempty"`
	TokensUsed    int64  `json:"tokens_used"`
	TokenCeiling  int64  `json:"token_ceiling"`
	TurnsUsed     int    `json:"turns_used"`
	MaxTurns      int    `json:"max_turns"`
	DurationMS    int64  `json:"duration_ms"`
}

// stepJobJSON is an agent step's live job. attempt is 0 before its first
// launch; error is why the last attempt has to be repeated.
type stepJobJSON struct {
	State   jobs.State `json:"state"`
	Attempt int        `json:"attempt"`
	Error   string     `json:"error,omitempty"`
}

// stepJobs reads the jobs of a run's agent steps in one query, by id.
func (a *API) stepJobs(ctx context.Context, rows []engine.RunStep) (map[string]jobs.Job, error) {
	ids := []string{}
	for _, s := range rows {
		if s.JobID != "" {
			ids = append(ids, s.JobID)
		}
	}
	out := map[string]jobs.Job{}
	if a.opts.Jobs == nil || len(ids) == 0 {
		return out, nil
	}
	list, err := a.opts.Jobs.List(ctx, jobs.Filter{IDs: ids, Limit: min(len(ids), 1000)})
	if err != nil {
		return nil, err
	}
	for _, j := range list {
		out[j.ID] = j
	}
	return out, nil
}

func stepUsage(j jobs.Job) *stepUsageJSON {
	u := &stepUsageJSON{Model: j.Model, DecisionModel: j.DecisionModel, TokensUsed: j.LLMPromptTokens + j.LLMCompletionTokens,
		TokenCeiling: j.Limits.TokenCeiling, TurnsUsed: j.Steps(), MaxTurns: j.Limits.MaxSteps}
	if !j.StartedAt.IsZero() && !j.FinishedAt.IsZero() {
		u.DurationMS = j.FinishedAt.Sub(j.StartedAt).Milliseconds()
	}
	return u
}

// waitJSON is an open wait. answers are the cases the dashboard answers
// (POST /runs/{id}/answer), message what the run's page shows above them,
// as rendered when the wait opened: plain text that may carry what a model
// or a webhook wrote.
type waitJSON struct {
	Cases     workflow.Cases `json:"cases"`
	Timeout   string         `json:"timeout"`
	OnTimeout string         `json:"on_timeout"`
	Message   string         `json:"message,omitempty"`
	Answers   []string       `json:"answers,omitempty"`
}

type runDetailJSON struct {
	runJSON
	Steps []runStepJSON `json:"steps"`
	// Event is for admins only: it can hold a webhook's body or a form's
	// values.
	Event *runEventJSON `json:"event,omitempty"`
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
	var it *runItemJSON
	trigger := ""
	if r.ItemLess {
		ev, _ := r.Data["event"].(map[string]any)
		trigger = strOf(ev, "name")
	} else {
		it = &runItemJSON{Kind: kind, Number: r.Subject.Number, Title: strOf(item, "title"), URL: strOf(item, "url")}
	}
	return runJSON{
		ID: r.ID, WorkflowID: r.WorkflowID, WorkflowName: name, Version: r.Version, RepositoryID: r.RepositoryID,
		Item: it, TriggerEvent: trigger, StartedBy: engine.StartedByOf(r),
		State: r.State, FinallyState: r.FinallyState, Outcome: r.Outcome, Reason: r.Reason, EndStep: r.EndStep, Note: r.Note,
		Problem: r.Problem, ProblemSince: optMillis(r.ProblemSince), Decisions: dec, Automatic: r.Automatic,
		Author: r.Author, DryRun: r.DryRun, ParentRunID: r.ParentRunID,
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
	if l := q.Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 || n > maxRuns {
			httpx.WriteError(w, r, fieldError("limit", "must be a number from 1 to %d", maxRuns))
			return
		}
		f.Limit = n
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
	if err := a.addRowFacts(r.Context(), names, list, out); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if u, _ := auth.UserFrom(r.Context()); u.Admin {
		if err := a.addFormValues(r.Context(), names, list, out); err != nil {
			httpx.WriteError(w, r, err)
			return
		}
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
	jobOf, err := a.stepJobs(r.Context(), rows)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	names := &runNames{en: en, defs: map[string]*workflow.Definition{}}
	def := names.def(r.Context(), run.WorkflowID, run.Version)
	out := runDetailJSON{runJSON: runView(run, def), Steps: make([]runStepJSON, 0, len(rows))}
	if u, _ := auth.UserFrom(r.Context()); u.Admin {
		out.Event = runEvent(run)
	}
	// The definition as written may still name settings in an open wait;
	// the expansion has the same paths.
	waits := def
	if def != nil && slices.ContainsFunc(rows, func(s engine.RunStep) bool { return s.State == engine.StateWaiting }) {
		if x, err := workflow.Expand(def, en.Catalog()); err == nil {
			waits = x
		}
	}
	for _, s := range rows {
		sj := runStepJSON{ID: s.ID, Path: s.Path, Iteration: s.Iteration, StepID: s.StepID, Kind: s.Kind, Uses: s.Uses,
			State: s.State, Outcome: s.Outcome, Outputs: s.Outputs, Event: s.Event, Preview: s.Preview, Error: s.Error,
			Note: s.Note, Attempt: s.Attempt, JobID: s.JobID, StartedAt: store.Millis(s.StartedAt), FinishedAt: optMillis(s.FinishedAt)}
		if j, ok := jobOf[s.JobID]; ok {
			sj.Usage = stepUsage(j)
			if s.State == engine.StateRunning {
				sj.Job = &stepJobJSON{State: j.State, Attempt: j.Attempt, Error: j.Error}
			}
		}
		if sj.Outputs == nil {
			sj.Outputs = map[string]any{}
		}
		if len(sj.Event) == 0 {
			sj.Event = nil
		}
		if len(s.Inputs) > 0 && string(s.Inputs) != "{}" {
			sj.Inputs = s.Inputs
		}
		if s.State == engine.StateWaiting {
			sj.Deadline = optMillis(s.Deadline)
			if st := waits.StepAt(s.Path); st != nil && st.Wait != nil {
				sj.WaitsFor = &waitJSON{Cases: st.Wait.For, Timeout: st.Wait.Timeout.String(), OnTimeout: st.Wait.OnTimeout,
					Message: s.WaitMessage(), Answers: st.Wait.DashboardCases()}
			}
		}
		out.Steps = append(out.Steps, sj)
	}
	httpx.WriteJSON(w, status, out)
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

// answerBody answers a dashboard case of a run's open wait: step is the
// wait's id, case one of its cases on dashboard.answered, note an optional
// sentence for the steps after it (event.note).
type answerBody struct {
	Step string `json:"step"`
	Case string `json:"case"`
	Note string `json:"note"`
}

func (a *API) answerRun(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	var b answerBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	switch {
	case b.Step == "":
		httpx.WriteError(w, r, fieldError("step", "is required: the id of the wait to answer"))
		return
	case b.Case == "":
		httpx.WriteError(w, r, fieldError("case", "is required: the case of the wait to answer with"))
		return
	case utf8.RuneCountInString(b.Note) > engine.MaxAnswerNote:
		httpx.WriteError(w, r, fieldError("note", "may be at most %d characters", engine.MaxAnswerNote))
		return
	case strings.ContainsFunc(b.Note, func(c rune) bool { return unicode.IsControl(c) && c != '\n' && c != '\t' && c != '\r' }):
		httpx.WriteError(w, r, fieldError("note", "may not hold control characters"))
		return
	}
	run, err := en.Answer(r.Context(), engine.AnswerRequest{RunID: r.PathValue("id"), Step: b.Step, Case: b.Case, Note: b.Note,
		By: userName(r)})
	if ae, ok := errors.AsType[*engine.AnswerError](err); ok {
		httpx.WriteError(w, r, httpx.Unprocessable("%s", ae.Msg))
		return
	}
	if err != nil {
		httpx.WriteError(w, r, runError(err))
		return
	}
	a.writeRun(w, r, en, http.StatusOK, run)
}

// startRunBody runs a workflow by hand on one issue or pull request. kind
// is required: on most forges a pull request is also an issue, so the
// number alone does not say which the admin means.
//
// A workflow whose triggers have no item takes trigger (its key; left out
// for the only trigger or the manual.started one), inputs (a form's values)
// or body (a sample payload for a webhook) instead, and refuses
// repository_id, kind and number.
type startRunBody struct {
	RepositoryID string         `json:"repository_id"`
	Kind         string         `json:"kind"`
	Number       int            `json:"number"`
	DryRun       bool           `json:"dry_run"`
	Trigger      string         `json:"trigger"`
	Inputs       map[string]any `json:"inputs"`
	Body         any            `json:"body"`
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
	itemLess := b.Trigger != "" || b.Inputs != nil || b.Body != nil
	if !itemLess && b.RepositoryID == "" && b.Kind == "" && b.Number == 0 {
		// Nothing names an item: the workflow decides whether it needs one.
		if wf, err := en.Workflow(r.Context(), r.PathValue("id")); err == nil && wf.Definition != nil &&
			workflow.IsItemLess(wf.Definition, en.Catalog()) {
			itemLess = true
		}
	}
	if itemLess {
		switch {
		case b.RepositoryID != "":
			httpx.WriteError(w, r, fieldError("repository_id", "is not taken by a workflow whose triggers have no item"))
			return
		case b.Kind != "" || b.Number != 0:
			httpx.WriteError(w, r, fieldError("number", "is not taken by a workflow whose triggers have no item"))
			return
		}
		a.startItemLess(w, r, en, b)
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
