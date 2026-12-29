package api

import (
	"context"
	"net/http"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

type backfillItemJSON struct {
	Number    int      `json:"number"`
	Title     string   `json:"title"`
	URL       string   `json:"url"`
	Author    string   `json:"author"`
	Labels    []string `json:"labels"`
	CreatedAt int64    `json:"created_at"`
	Draft     bool     `json:"draft,omitempty"`
	// Status is new, failed, active or done (engine.Backfill*); run_id the
	// newest real run behind it.
	Status string `json:"status"`
	RunID  string `json:"run_id,omitempty"`
}

type backfillPlanJSON struct {
	WorkflowID   string             `json:"workflow_id"`
	RepositoryID string             `json:"repository_id"`
	Kind         string             `json:"kind"`
	Truncated    bool               `json:"truncated"`
	MaxBatch     int                `json:"max_batch"`
	Items        []backfillItemJSON `json:"items"`
}

type backfillBody struct {
	RepositoryID string `json:"repository_id"`
	// Kind is issue (also when left out) or pull.
	Kind    string `json:"kind"`
	Numbers []int  `json:"numbers"`
	DryRun  bool   `json:"dry_run"`
}

type backfillSkipJSON struct {
	Number int    `json:"number"`
	Reason string `json:"reason"`
}

type backfillResultJSON struct {
	Started []runJSON          `json:"started"`
	Skipped []backfillSkipJSON `json:"skipped"`
}

// backfillKind parses kind; empty means issue, as before pull requests were
// supported.
func backfillKind(kind string) (name string, pulls bool, err error) {
	switch kind {
	case "", "issue":
		return "issue", false, nil
	case "pull":
		return "pull", true, nil
	}
	return "", false, fieldError("kind", "must be issue or pull")
}

func (a *API) backfillPlan(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	repoID := r.URL.Query().Get("repository_id")
	if repoID == "" {
		httpx.WriteError(w, r, fieldError("repository_id", "is required"))
		return
	}
	kind, pulls, err := backfillKind(r.URL.Query().Get("kind"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	p, err := en.PlanBackfill(ctx, r.PathValue("id"), repoID, pulls)
	if err != nil {
		httpx.WriteError(w, r, workflowError(err))
		return
	}
	out := backfillPlanJSON{WorkflowID: r.PathValue("id"), RepositoryID: repoID, Kind: kind, Truncated: p.Truncated,
		MaxBatch: engine.MaxBackfill, Items: make([]backfillItemJSON, 0, len(p.Candidates))}
	for _, c := range p.Candidates {
		labels := c.Labels
		if labels == nil {
			labels = []string{}
		}
		out.Items = append(out.Items, backfillItemJSON{Number: c.Number, Title: c.Title, URL: c.URL, Author: c.Author,
			Labels: labels, CreatedAt: store.Millis(c.CreatedAt), Draft: c.Draft, Status: c.Status, RunID: c.RunID})
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) backfill(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	var b backfillBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	_, pulls, err := backfillKind(b.Kind)
	switch {
	case err != nil:
		httpx.WriteError(w, r, err)
		return
	case b.RepositoryID == "":
		httpx.WriteError(w, r, fieldError("repository_id", "is required"))
		return
	case len(b.Numbers) == 0:
		httpx.WriteError(w, r, fieldError("numbers", "choose at least one"))
		return
	case len(b.Numbers) > engine.MaxBackfill:
		httpx.WriteError(w, r, fieldError("numbers", "at most %d at a time; start the rest in another batch", engine.MaxBackfill))
		return
	}
	for _, n := range b.Numbers {
		if n <= 0 {
			httpx.WriteError(w, r, fieldError("numbers", "must all be numbers of issues or pull requests"))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	res, err := en.Backfill(ctx, engine.BackfillRequest{WorkflowID: r.PathValue("id"), RepositoryID: b.RepositoryID,
		Pulls: pulls, Numbers: b.Numbers, DryRun: b.DryRun, By: userName(r)})
	if err != nil {
		httpx.WriteError(w, r, workflowError(err))
		return
	}
	names := &runNames{en: en, defs: map[string]*workflow.Definition{}}
	out := backfillResultJSON{Started: make([]runJSON, 0, len(res.Started)), Skipped: make([]backfillSkipJSON, 0, len(res.Skipped))}
	for _, run := range res.Started {
		out.Started = append(out.Started, runView(run, names.def(r.Context(), run.WorkflowID, run.Version)))
	}
	for _, s := range res.Skipped {
		out.Skipped = append(out.Skipped, backfillSkipJSON{Number: s.Number, Reason: s.Reason})
	}
	status := http.StatusOK
	if len(out.Started) > 0 {
		status = http.StatusCreated
	}
	httpx.WriteJSON(w, status, out)
}
