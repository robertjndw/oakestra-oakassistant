package httpreq

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Step is the id of the step type.
const Step = "http.request"

// MaxBodyOutput bounds the body output: a larger answer, or one that is
// not JSON, leaves the output out and says so in the note.
const MaxBodyOutput = 64 << 10

// On error status values.
const (
	OnErrorFail     = "fail"
	OnErrorContinue = "continue"
)

var methods = []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// Request is the action step type http.request.
type Request struct{}

var _ steps.ActionStep = Request{}

// result is what a call came to, kept in the claim so a crash after the
// answer never sends again.
type result struct {
	Status int    `json:"status"`
	OK     bool   `json:"ok"`
	Body   any    `json:"body,omitempty"`
	Note   string `json:"note,omitempty"`
}

// Run implements steps.ActionStep.
func (Request) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	name, _ := env.Inputs["integration"].(string)
	method, _ := env.Inputs["method"].(string)
	if method == "" {
		method = http.MethodGet
	}
	path, _ := env.Inputs["path"].(string)
	onError, _ := env.Inputs["on_error_status"].(string)
	query, err := queryOf(env.Inputs["query"])
	if err != nil {
		return steps.Result{}, err
	}
	body, hasBody := env.Inputs["body"]
	if method == http.MethodGet || method == http.MethodHead {
		if hasBody && body != nil {
			return steps.Result{}, steps.Fail(fmt.Sprintf("A %s request has no body; leave body out or use another method.", method), nil)
		}
		body = nil
	}
	info, err := env.Integrations.Lookup(ctx, name)
	switch {
	case errors.Is(err, steps.ErrNoIntegration):
		return steps.Result{}, steps.Fail(fmt.Sprintf("No integration is called %q; add it under Integrations or name another one.", name), nil)
	case err != nil:
		return steps.Result{}, err
	case info.Chat:
		return steps.Result{}, steps.Fail(fmt.Sprintf("The integration %q is a %s integration, which takes messages; http.request needs an HTTP integration (notify.send posts messages).", name, info.Kind), nil)
	}
	pv := steps.Preview{Kind: "request", Title: fmt.Sprintf("%s %s %s", method, name, displayPath(path, query))}
	if env.Run.DryRun {
		pv.Notes = []string{"Dry run: the request was not sent."}
		return steps.Result{Preview: &pv, Note: "Dry run: the request is only shown, nothing was sent."}, nil
	}
	what := fmt.Sprintf("The %s request to %s", method, name)
	repeatable := method == http.MethodGet || method == http.MethodHead
	res, err := steps.SendOnce(ctx, env, claim, repeatable, what, func(ctx context.Context) (result, error) {
		resp, err := env.Integrations.Request(ctx, name, steps.HTTPRequest{Method: method, Path: path, Query: query, JSON: body,
			IdempotencyKey: idempotencyKey(env)})
		ie, answered := errors.AsType[*steps.IntegrationError](err)
		if err != nil && (!answered || ie.Outcome != steps.Answered || onError != OnErrorContinue || retryLater(ie)) {
			return result{}, err
		}
		r := result{Status: resp.Status, OK: err == nil}
		r.Body, r.Note = bodyOutput(resp)
		return r, nil
	})
	if err != nil {
		return steps.Result{}, err
	}
	pv.Posted = !repeatable
	pv.Body = fmt.Sprintf("The service answered %d.", res.Status)
	out := map[string]any{"status": res.Status, "ok": res.OK}
	if res.Body != nil {
		out["body"] = res.Body
	}
	note := fmt.Sprintf("%s was answered with %d.", what, res.Status)
	if res.Note != "" {
		note += " " + res.Note
		pv.Notes = append(pv.Notes, res.Note)
	}
	return steps.Result{Outputs: out, Preview: &pv, Note: note}, nil
}

// retryLater is an answer the service asked to repeat later; it is never
// an output, whatever on_error_status says.
func retryLater(ie *steps.IntegrationError) bool {
	return ie.RetryAfter > 0 && (ie.Status == http.StatusTooManyRequests || ie.Status == http.StatusServiceUnavailable)
}

// bodyOutput is the body output: JSON of at most MaxBodyOutput, or nothing
// with a sentence why.
func bodyOutput(resp steps.HTTPResponse) (body any, note string) {
	switch {
	case len(resp.Body) == 0:
		return nil, ""
	case resp.JSON == nil:
		return nil, "The answer was not JSON, so the body output is missing."
	case len(resp.Body) > MaxBodyOutput:
		return nil, fmt.Sprintf("The answer was larger than %d KiB, so the body output is missing.", MaxBodyOutput>>10)
	}
	return resp.JSON, ""
}

// idempotencyKey is the same for every try of one attempt of the step, so
// a service that honours the header carries out a repeated call once.
func idempotencyKey(env steps.Env) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s|%s|%d|%d", env.Run.ID, env.Step.Path, env.Step.Iteration, env.Step.Attempt))
	return "oas-" + hex.EncodeToString(sum[:16])
}

func queryOf(v any) (map[string][]string, error) {
	m, _ := v.(map[string]any)
	if len(m) == 0 {
		return nil, nil
	}
	out := map[string][]string{}
	for k, x := range m {
		switch t := x.(type) {
		case string:
			out[k] = []string{t}
		case nil:
		default:
			raw, err := json.Marshal(t)
			if err != nil {
				return nil, steps.Fail(fmt.Sprintf("The query parameter %s has no text value.", k), err)
			}
			out[k] = []string{string(raw)}
		}
	}
	return out, nil
}

// displayPath is the path with the query's names, never its values: they
// may carry anything a template placed.
func displayPath(path string, q map[string][]string) string {
	if path == "" {
		path = "/"
	}
	if len(q) == 0 {
		return path
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return path + "?" + strings.Join(keys, "=...&") + "=..."
}

// Block is the catalog entry and implementation of http.request.
func Block() steps.Block {
	return steps.Block{Impl: Request{}, Type: workflow.StepType{ID: Step, Kind: workflow.KindAction,
		Title: "HTTP request", Category: workflow.CategoryIntegrations, Icon: "globe",
		Description: "Sends a request to an HTTP integration an admin set up under Integrations. The address and credential stay " +
			"with the integration; the workflow only names it. A request other than GET or HEAD whose result is unknown after a " +
			"crash is never sent twice.",
		Inputs: []workflow.Input{
			{Name: "integration", Type: workflow.TypeString, Required: true, Literal: true, Format: workflow.FormatIntegration,
				MaxLength: workflow.MaxIntegrationName, Description: "The HTTP integration's name, as it is called under Integrations."},
			{Name: "method", Type: workflow.TypeString, Literal: true, Default: http.MethodGet, Enum: methods,
				Description: "GET, HEAD, POST, PUT, PATCH or DELETE."},
			{Name: "path", Type: workflow.TypeString, MaxLength: 2000,
				Description: "Added to the integration's base address; starts with /. Requests cannot go anywhere else."},
			{Name: "query", Type: "map<string>", MaxItems: 50, MaxLength: 2000, Description: "Query parameters."},
			{Name: "body", Type: workflow.TypeData,
				Description: "The JSON body, any JSON value. A text that is one template alone keeps the value's JSON type."},
			{Name: "on_error_status", Type: workflow.TypeString, Literal: true, Default: OnErrorFail, Enum: []string{OnErrorFail, OnErrorContinue},
				Description: "fail (the default) fails the step on a status that is not success; continue finishes it with ok false."},
		},
		Outputs: []workflow.Output{
			{Name: "status", Type: workflow.TypeNumber, Description: "The HTTP status of the answer."},
			{Name: "ok", Type: workflow.TypeBoolean, Description: "Whether the status was a success (2xx)."},
			{Name: "body", Type: workflow.TypeData, Description: "The answer's JSON body, missing when it was not JSON or larger than 64 KiB."},
		}}}
}
