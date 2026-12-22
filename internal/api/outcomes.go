package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
)

// Bounds of the outcome window in days.
const (
	defaultOutcomeDays = 30
	maxOutcomeDays     = 365
)

// outcomeWindowJSON is what became of one writing step's work. summary is
// the step type's aggregate, null when no outcome in the window counts;
// checked counts the outcomes behind it.
type outcomeWindowJSON struct {
	StepID  string          `json:"step_id"`
	Uses    string          `json:"uses"`
	Checked int             `json:"checked"`
	Pending int             `json:"pending"`
	Summary json.RawMessage `json:"summary"`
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
// when they were due.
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
	out := outcomesJSON{WorkflowID: wf.ID, RepositoryID: repoID, Days: days,
		DelayDays: int(engine.OutcomeDelay / (24 * time.Hour)), Windows: make([]outcomeWindowJSON, 0, len(wins))}
	for _, win := range wins {
		wj := outcomeWindowJSON{StepID: win.StepID, Uses: win.Uses, Checked: len(win.Outcomes),
			Pending: win.Pending, Summary: json.RawMessage("null")}
		if len(win.Outcomes) > 0 {
			s, ok, err := en.SummarizeOutcomes(win.Uses, win.Outcomes)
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
