package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Both routes are admin only: the plan reads the forge with the App's
// credentials, and a backfill can queue a hundred model runs at once.
func (a *API) backfillRoutes(write func(string, http.HandlerFunc)) {
	write("GET "+Prefix+"/repositories/{id}/backfill/{feature}", a.backfillPlan)
	write("POST "+Prefix+"/repositories/{id}/backfill/{feature}", a.backfill)
}

type backfillItemJSON struct {
	Number    int      `json:"number"`
	Title     string   `json:"title"`
	URL       string   `json:"url"`
	Author    string   `json:"author"`
	Labels    []string `json:"labels"`
	CreatedAt int64    `json:"created_at"`
	// Status is new, failed, active or done (jobs.BackfillStatus).
	Status jobs.BackfillStatus `json:"status"`
	JobID  string              `json:"job_id,omitempty"`
}

type backfillPlanJSON struct {
	Feature   string             `json:"feature"`
	Mode      features.Mode      `json:"mode"`
	Truncated bool               `json:"truncated"`
	MaxBatch  int                `json:"max_batch"`
	Items     []backfillItemJSON `json:"items"`
}

type backfillBody struct {
	Numbers []int `json:"numbers"`
	DryRun  bool  `json:"dry_run"`
}

type backfillSkipJSON struct {
	Number int    `json:"number"`
	Reason string `json:"reason"`
}

type backfillResultJSON struct {
	Queued  []jobJSON          `json:"queued"`
	Skipped []backfillSkipJSON `json:"skipped"`
}

func (a *API) backfillPlan(w http.ResponseWriter, r *http.Request) {
	js, ok := a.jobs(w, r)
	if !ok {
		return
	}
	feature := r.PathValue("feature")
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	p, err := js.PlanBackfill(ctx, r.PathValue("id"), feature)
	if err != nil {
		httpx.WriteError(w, r, backfillError(err))
		return
	}
	out := backfillPlanJSON{Feature: feature, Mode: p.Mode, Truncated: p.Truncated, MaxBatch: jobs.MaxBackfill,
		Items: make([]backfillItemJSON, 0, len(p.Items))}
	for _, it := range p.Items {
		labels := it.Labels
		if labels == nil {
			labels = []string{}
		}
		out.Items = append(out.Items, backfillItemJSON{Number: it.Trigger.Subject.Number, Title: it.Trigger.Title,
			URL: it.Trigger.URL, Author: it.Author, Labels: labels, CreatedAt: store.Millis(it.CreatedAt),
			Status: it.Status, JobID: it.JobID})
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) backfill(w http.ResponseWriter, r *http.Request) {
	js, ok := a.jobs(w, r)
	if !ok {
		return
	}
	var b backfillBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	switch {
	case len(b.Numbers) == 0:
		httpx.WriteError(w, r, fieldError("numbers", "choose at least one issue"))
		return
	case len(b.Numbers) > jobs.MaxBackfill:
		httpx.WriteError(w, r, fieldError("numbers", "at most %d at a time; queue the rest in another batch", jobs.MaxBackfill))
		return
	}
	for _, n := range b.Numbers {
		if n <= 0 {
			httpx.WriteError(w, r, fieldError("numbers", "must all be issue numbers"))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	res, err := js.Backfill(ctx, jobs.BackfillRequest{RepositoryID: r.PathValue("id"), Feature: r.PathValue("feature"),
		Numbers: b.Numbers, DryRun: b.DryRun})
	if err != nil {
		httpx.WriteError(w, r, backfillError(err))
		return
	}
	out := backfillResultJSON{Queued: make([]jobJSON, 0, len(res.Queued)), Skipped: make([]backfillSkipJSON, 0, len(res.Skipped))}
	for _, j := range res.Queued {
		out.Queued = append(out.Queued, jobView(j))
	}
	for _, s := range res.Skipped {
		out.Skipped = append(out.Skipped, backfillSkipJSON(s))
	}
	status := http.StatusOK
	if len(out.Queued) > 0 {
		status = http.StatusCreated
	}
	httpx.WriteJSON(w, status, out)
}

func backfillError(err error) error {
	switch {
	case errors.Is(err, jobs.ErrNoBackfill):
		return fieldError("feature", "cannot run on existing issues or pull requests")
	case errors.Is(err, context.DeadlineExceeded):
		return forgeError(err)
	}
	return jobError(err)
}
