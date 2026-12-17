package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/legacyimport"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Bounds of the outcome window in days.
const (
	defaultOutcomeDays = 30
	maxOutcomeDays     = 365
)

// FeatureOutcomeSource reads the outcomes the fixed features stored on
// their jobs; *jobs.Manager implements it.
type FeatureOutcomeSource interface {
	FeatureOutcomes(ctx context.Context, repoID, feature string, since time.Time) ([]json.RawMessage, error)
}

// legacyTriage is the feature whose outcomes the triage step type keeps:
// both record triageplan's outcome, so they summarize together.
const (
	legacyTriage = "issue_triage"
	triageStep   = "triage"
)

// outcomeWindowJSON is what became of one writing step's work. summary is
// the step type's aggregate, null when no outcome in the window counts;
// checked counts the outcomes behind it, of which before_workflows came
// from jobs of the feature the workflow replaced.
type outcomeWindowJSON struct {
	StepID          string          `json:"step_id"`
	Uses            string          `json:"uses"`
	Checked         int             `json:"checked"`
	BeforeWorkflows int             `json:"before_workflows"`
	Pending         int             `json:"pending"`
	Summary         json.RawMessage `json:"summary"`
}

type outcomesJSON struct {
	WorkflowID   string              `json:"workflow_id"`
	RepositoryID string              `json:"repository_id"`
	Days         int                 `json:"days"`
	DelayDays    int                 `json:"delay_days"`
	Windows      []outcomeWindowJSON `json:"windows"`
}

// workflowOutcomes summarizes what became of a workflow's writes on one
// repository. It reads only the database: the engine checked the outcomes
// when they were due. Where the workflow took over issue triage from the
// fixed feature, the outcomes that feature collected on the repository are
// added to the triage step's window, so the numbers do not start at zero.
func (a *API) workflowOutcomes(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	repoID := r.URL.Query().Get("repository_id")
	if repoID == "" {
		httpx.WriteError(w, r, fieldError("repository_id", "is required"))
		return
	}
	if _, err := a.opts.Forges.GetRepository(r.Context(), repoID); err != nil {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	wf, err := en.Workflow(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, workflowError(err))
		return
	}
	days := defaultOutcomeDays
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxOutcomeDays {
			httpx.WriteError(w, r, fieldError("days", "must be a whole number from 1 to %d", maxOutcomeDays))
			return
		}
		days = n
	}
	now := time.Now
	if a.opts.Now != nil {
		now = a.opts.Now
	}
	since := now().Add(-time.Duration(days) * 24 * time.Hour)
	wins, err := en.OutcomeWindows(r.Context(), wf.ID, repoID, since)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	legacy, err := a.legacyOutcomes(r.Context(), wf, repoID, since)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if len(legacy) > 0 && !hasUses(wins, triageStep) {
		if id := stepIDOf(wf.Definition, triageStep); id != "" {
			wins = append(wins, engine.OutcomeWindow{StepID: id, Uses: triageStep, Outcomes: []json.RawMessage{}, Delay: engine.OutcomeDelay})
		}
	}
	out := outcomesJSON{WorkflowID: wf.ID, RepositoryID: repoID, Days: days,
		DelayDays: int(engine.OutcomeDelay / (24 * time.Hour)), Windows: make([]outcomeWindowJSON, 0, len(wins))}
	for _, win := range wins {
		all := win.Outcomes
		before := 0
		if win.Uses == triageStep && len(legacy) > 0 {
			// Oldest first, as the windows are: the features' outcomes all
			// predate the workflow's.
			all = append(append([]json.RawMessage{}, legacy...), win.Outcomes...)
			before = len(legacy)
			legacy = nil
		}
		wj := outcomeWindowJSON{StepID: win.StepID, Uses: win.Uses, Checked: len(all), BeforeWorkflows: before,
			Pending: win.Pending, Summary: json.RawMessage("null")}
		if len(all) > 0 {
			s, ok, err := en.SummarizeOutcomes(win.Uses, all)
			if err != nil {
				httpx.WriteError(w, r, err)
				return
			}
			if ok && len(s) > 0 {
				wj.Summary = s
			}
		}
		out.Windows = append(out.Windows, wj)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// legacyOutcomes are the triage outcomes the fixed feature collected on
// the repository, when the import made wf take its place there.
func (a *API) legacyOutcomes(ctx context.Context, wf engine.Workflow, repoID string, since time.Time) ([]json.RawMessage, error) {
	if a.opts.FeatureOutcomes == nil || a.opts.DB == nil {
		return nil, nil
	}
	rep, ok, err := legacyimport.Load(ctx, a.opts.DB)
	if err != nil || !ok || rep.FeatureOf(wf.ID, repoID) != legacyTriage {
		return nil, err
	}
	return a.opts.FeatureOutcomes.FeatureOutcomes(ctx, repoID, legacyTriage, since)
}

func hasUses(wins []engine.OutcomeWindow, uses string) bool {
	for _, w := range wins {
		if w.Uses == uses {
			return true
		}
	}
	return false
}

// stepIDOf is the id of the first step of type uses, at any depth.
func stepIDOf(d *workflow.Definition, uses string) string {
	if d == nil {
		return ""
	}
	var find func([]workflow.Step) string
	find = func(list []workflow.Step) string {
		for _, s := range list {
			if s.Uses == uses && s.ID != "" {
				return s.ID
			}
			if s.Repeat != nil {
				if id := find(s.Repeat.Steps); id != "" {
					return id
				}
			}
		}
		return ""
	}
	return find(d.Steps)
}
