package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
)

// Bounds of the outcome window in days.
const (
	defaultOutcomeDays = 30
	maxOutcomeDays     = 365
)

// outcomesJSON is the answer of GET /repositories/{id}/outcomes/{feature}.
// Summary is the feature's own SummarizeOutcomes answer, null when no
// outcome in the window counts.
type outcomesJSON struct {
	Feature   string          `json:"feature"`
	Days      int             `json:"days"`
	DelayDays int             `json:"delay_days"`
	Pending   int             `json:"pending"`
	Summary   json.RawMessage `json:"summary"`
}

// repositoryOutcomes summarizes what became of a feature's published
// results on one repository. It reads only the database: the outcomes were
// checked by the jobs package when they were due.
func (a *API) repositoryOutcomes(w http.ResponseWriter, r *http.Request) {
	repo, err := a.opts.Forges.GetRepository(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	id := r.PathValue("feature")
	f, ok := a.reg.Lookup(id)
	oc, checks := f.(features.OutcomeChecker)
	if !ok || !checks {
		httpx.WriteError(w, r, httpx.BadRequest("the feature %q has no outcomes", id))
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
	js, ok := a.jobs(w, r)
	if !ok {
		return
	}
	now := time.Now
	if a.opts.Now != nil {
		now = a.opts.Now
	}
	win, err := js.Outcomes(r.Context(), repo.ID, id, now().Add(-time.Duration(days)*24*time.Hour))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out := outcomesJSON{Feature: id, Days: days, DelayDays: int(win.Delay / (24 * time.Hour)), Pending: win.Pending,
		Summary: json.RawMessage("null")}
	if len(win.Outcomes) > 0 {
		s, err := oc.SummarizeOutcomes(win.Outcomes)
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		if len(s) > 0 {
			out.Summary = s
		}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
