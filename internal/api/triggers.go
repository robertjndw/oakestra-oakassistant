package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
)

// TriggerEngine is the part of the engine behind the routes of triggers
// without an item; *engine.Engine implements it. An Engine without it
// shows no triggers and refuses runs without an item.
type TriggerEngine interface {
	TriggerInfos(ctx context.Context, workflowID string) ([]engine.TriggerInfo, error)
	SetTriggerSecret(ctx context.Context, workflowID, key, secret string) error
	StartItemLess(ctx context.Context, req engine.ManualTriggerStart) (engine.Run, error)
}

var _ TriggerEngine = (*engine.Engine)(nil)

// triggerJSON is a trigger without an item as the workflow page shows it.
// url is the address a webhook is called at (OAS_WEBHOOK_URL, else
// OAS_PUBLIC_URL, plus its path), "" for other triggers or when neither is
// set. The secret itself is never returned.
type triggerJSON struct {
	Key         string `json:"key"`
	Event       string `json:"event"`
	URL         string `json:"url,omitempty"`
	HasSecret   bool   `json:"has_secret"`
	NeedsSecret bool   `json:"needs_secret"`
	MinSecret   int    `json:"min_secret,omitempty"`
	NextDueAt   *int64 `json:"next_due_at,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	LastFiredAt *int64 `json:"last_fired_at,omitempty"`
}

func (a *API) triggerEngine() (TriggerEngine, bool) {
	te, ok := a.opts.Engine.(TriggerEngine)
	return te, ok && a.opts.Engine != nil
}

// triggerViews lists a workflow's triggers without an item, empty for a
// workflow whose triggers have an item.
func (a *API) triggerViews(ctx context.Context, workflowID string) ([]triggerJSON, error) {
	out := []triggerJSON{}
	te, ok := a.triggerEngine()
	if !ok {
		return out, nil
	}
	infos, err := te.TriggerInfos(ctx, workflowID)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(a.opts.WebhookURL, "/")
	if base == "" {
		base = strings.TrimRight(a.opts.PublicURL, "/")
	}
	for _, t := range infos {
		v := triggerJSON{Key: t.Key, Event: t.Event, HasSecret: t.HasSecret, NeedsSecret: t.NeedsSecret, MinSecret: t.MinSecret,
			NextDueAt: optMillis(t.NextDueAt), LastError: t.LastError, LastFiredAt: optMillis(t.LastFiredAt)}
		if t.Path != "" && base != "" {
			v.URL = base + t.Path
		}
		out = append(out, v)
	}
	return out, nil
}

// secretBody sets a trigger's secret.
type secretBody struct {
	Secret string `json:"secret"`
}

func (a *API) setTriggerSecret(w http.ResponseWriter, r *http.Request) {
	te, ok := a.triggerEngine()
	if !ok {
		httpx.WriteError(w, r, httpx.Unavailable("the workflow engine is not running"))
		return
	}
	var b secretBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	err := te.SetTriggerSecret(r.Context(), r.PathValue("id"), r.PathValue("trigger"), b.Secret)
	if sp, ok := errors.AsType[*engine.SecretProblem](err); ok {
		httpx.WriteError(w, r, fieldError("secret", "%s", sp.Msg))
		return
	}
	if errors.Is(err, engine.ErrNotFound) {
		httpx.WriteError(w, r, httpx.NotFound("no such workflow or trigger"))
		return
	}
	if err != nil {
		httpx.WriteError(w, r, workflowError(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// startItemLess starts a run of a workflow without an item from one of its
// triggers: a form's inputs, or a sample body for a webhook or schedule.
func (a *API) startItemLess(w http.ResponseWriter, r *http.Request, en Engine, b startRunBody) {
	te, ok := a.triggerEngine()
	if !ok {
		httpx.WriteError(w, r, httpx.Unavailable("the workflow engine is not running"))
		return
	}
	run, err := te.StartItemLess(r.Context(), engine.ManualTriggerStart{WorkflowID: r.PathValue("id"), Trigger: b.Trigger,
		Inputs: b.Inputs, Body: b.Body, DryRun: b.DryRun, By: userName(r)})
	if fp, ok := errors.AsType[engine.FieldProblems](err); ok {
		e := httpx.Unprocessable("%s: %s", fp[0].Field, fp[0].Message)
		e.Details = fieldProblemsJSON{Problems: fp}
		httpx.WriteError(w, r, e)
		return
	}
	if err != nil {
		httpx.WriteError(w, r, workflowError(err))
		return
	}
	a.writeRun(w, r, en, http.StatusCreated, run)
}

// fieldProblemsJSON is the details member of a 422 that refuses a manual
// run's inputs: each problem with the request field it is about
// (inputs.<name>, body, trigger).
type fieldProblemsJSON struct {
	Problems engine.FieldProblems `json:"problems"`
}
