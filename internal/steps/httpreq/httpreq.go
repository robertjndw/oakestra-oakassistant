package httpreq

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Step is the id of the step type.
const Step = "http.request"

// MaxBodyOutput bounds the body output; a larger answer is cut and given as
// text.
const MaxBodyOutput = 64 << 10

// MaxHeaders is the most headers a step may add, as many as the integrations
// client takes.
const MaxHeaders = 32

// On error status values.
const (
	OnErrorFail     = "fail"
	OnErrorContinue = "continue"
)

var methods = []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// Request is the action step type http.request.
type Request struct{}

var (
	_ steps.ActionStep   = Request{}
	_ steps.InputChecker = Request{}
)

// CheckInputs implements steps.InputChecker: it catches a path or body the
// client would refuse. A path with a template is only known in the run.
func (Request) CheckInputs(with map[string]any) []steps.InputProblem {
	var ps []steps.InputProblem
	if path := steps.StringInput(with, "path"); path != "" && !workflow.HasTemplate(path) {
		switch {
		case !strings.HasPrefix(path, "/"):
			ps = append(ps, steps.InputProblem{Input: "path", Message: "The path must start with /; it is added to the service's base address."})
		case strings.ContainsAny(path, "?#\\ "):
			ps = append(ps, steps.InputProblem{Input: "path", Message: "The path cannot have a space, backslash, ? or #; put query parameters under query."})
		}
	}
	if m, ok := with["headers"].(map[string]any); ok {
		for _, msg := range headerProblems(m) {
			ps = append(ps, steps.InputProblem{Input: "headers", Message: msg})
		}
	}
	method := cmp.Or(steps.StringInput(with, "method"), http.MethodGet)
	if with["body"] != nil && (method == http.MethodGet || method == http.MethodHead) {
		ps = append(ps, steps.InputProblem{Input: "body", Message: fmt.Sprintf("A %s request has no body; leave body out or use another method.", method)})
	}
	return ps
}

// result is what a call came to, kept in the claim so a crash after the
// answer never sends again.
type result struct {
	Status int    `json:"status"`
	OK     bool   `json:"ok"`
	Body   any    `json:"body"`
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
	headers, err := headersOf(env.Inputs["headers"])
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
		return steps.Result{}, steps.Fail(fmt.Sprintf("No service is called %q; add it under Integrations or name another one.", name), nil)
	case err != nil:
		return steps.Result{}, err
	case info.Chat:
		return steps.Result{}, steps.Fail(fmt.Sprintf("The service %q is a %s service, which takes messages; http.request needs an HTTP service (notify.send posts messages).", name, info.Kind), nil)
	}
	pv := steps.Preview{Kind: "request", Title: fmt.Sprintf("%s %s %s", method, name, displayPath(path, query))}
	if len(headers) > 0 {
		pv.Notes = append(pv.Notes, "Extra headers: "+strings.Join(slices.Sorted(maps.Keys(headers)), ", ")+".")
	}
	if env.Run.DryRun {
		return steps.Result{Preview: &pv, Note: "Dry run: the request is only shown, nothing was sent."}, nil
	}
	what := fmt.Sprintf("The %s request to %s", method, name)
	repeatable := method == http.MethodGet || method == http.MethodHead
	res, err := steps.SendOnce(ctx, env, claim, repeatable, what, func(ctx context.Context) (result, error) {
		resp, err := env.Integrations.Request(ctx, name, steps.HTTPRequest{Method: method, Path: path, Query: query,
			Headers: headers, JSON: body, IdempotencyKey: idempotencyKey(env)})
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
	out := map[string]any{"status": res.Status, "ok": res.OK, "body": res.Body}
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

// bodyOutput is the JSON value, else the text, cut at MaxBodyOutput. It is
// never nil, because a missing body would skip the steps that read it.
func bodyOutput(resp steps.HTTPResponse) (body any, note string) {
	switch {
	case !utf8.Valid(resp.Body):
		return "", "The answer was not text, so the body output is empty."
	case len(resp.Body) > MaxBodyOutput:
		// The cut may split a character.
		return strings.ToValidUTF8(string(resp.Body[:MaxBodyOutput]), ""),
			fmt.Sprintf("The answer was larger than %d KiB, so the body output is only its start, as text.", MaxBodyOutput>>10)
	case resp.JSON == nil:
		return string(resp.Body), ""
	}
	return resp.JSON, ""
}

// idempotencyKey is the same for every try of one attempt of the step, so
// a service that honours the header carries out a repeated call once.
func idempotencyKey(env steps.Env) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s|%s|%s|%d", env.Run.ID, env.Step.Path, env.Step.IterationPath, env.Step.Attempt))
	return "oas-" + hex.EncodeToString(sum[:16])
}

func queryOf(v any) (map[string][]string, error) {
	texts, err := textsOf(v, "query parameter")
	if len(texts) == 0 {
		return nil, err
	}
	out := make(map[string][]string, len(texts))
	for k, s := range texts {
		out[k] = []string{s}
	}
	return out, nil
}

// headersOf checks the names again: a saved version may be older than the
// rules CheckInputs applies now.
func headersOf(v any) (map[string]string, error) {
	m, _ := v.(map[string]any)
	if ps := headerProblems(m); len(ps) > 0 {
		return nil, steps.Fail(ps[0], nil)
	}
	return textsOf(v, "header")
}

var (
	headerNameRe = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")
	// credentialRe finds the words that make a header a credential, also at
	// the end of a longer one (X-AuthToken); X-Tokenizer is none.
	credentialRe = regexp.MustCompile(`(?i)((^|[-_])auth|authorization|cookie|token|secret|password|passwd|credentials?|(api|access|private|subscription|auth)[-_]?key)([-_]|$)`)
	// clientHeaders are set by the integrations client, which refuses them
	// too; a test in package blocks keeps the lists together.
	clientHeaders = []string{"Host", "Content-Length", "Content-Type", "Transfer-Encoding", "Connection", "Keep-Alive",
		"Proxy-Connection", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Upgrade",
		"Expect", "Idempotency-Key", "Accept-Encoding"}
)

// HeaderProblem says why a workflow may not set the header name, "" when it
// may. A credential belongs to the service: in a definition it would show in
// every version and export.
func HeaderProblem(name string) string {
	switch {
	case !headerNameRe.MatchString(name):
		return fmt.Sprintf("%q is not a valid header name; use letters, digits and hyphens, such as X-Api-Version.", name)
	case slices.Contains(clientHeaders, http.CanonicalHeaderKey(name)):
		return fmt.Sprintf("The header %s is set by the server; leave it out.", name)
	case credentialRe.MatchString(name):
		return fmt.Sprintf("The header %s looks like a credential, which must not be in a workflow; set it as the service's authentication under Integrations.", name)
	}
	return ""
}

func headerProblems(m map[string]any) []string {
	var ps []string
	seen := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(m)) {
		key := http.CanonicalHeaderKey(name)
		if p := HeaderProblem(name); p != "" {
			ps = append(ps, p)
		} else if seen[key] {
			ps = append(ps, fmt.Sprintf("The header %s is given twice; upper and lower case are the same.", name))
		}
		seen[key] = true
	}
	return ps
}

// textsOf is a map input as text; what is in sentences.
func textsOf(v any, what string) (map[string]string, error) {
	m, _ := v.(map[string]any)
	if len(m) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(m))
	for k, x := range m {
		switch t := x.(type) {
		case string:
			out[k] = t
		case nil:
		default:
			raw, err := json.Marshal(t)
			if err != nil {
				return nil, steps.Fail(fmt.Sprintf("The %s %s has no text value.", what, k), err)
			}
			out[k] = string(raw)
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
		Title: "HTTP request", Category: workflow.CategoryMessages, Icon: "globe",
		Description: "Sends a request to an HTTP service an admin set up under Integrations. The address and credential stay " +
			"with the service; the workflow only names it. A request other than GET or HEAD whose result is unknown after a " +
			"crash is never sent twice.",
		Inputs: []workflow.Input{
			{Name: "integration", Type: workflow.TypeString, Required: true, Literal: true, Format: workflow.FormatIntegration,
				MaxLength: workflow.MaxIntegrationName, Description: "The HTTP service's name, as it is called under Integrations."},
			{Name: "method", Type: workflow.TypeString, Literal: true, Default: http.MethodGet, Enum: methods,
				Description: "GET, HEAD, POST, PUT, PATCH or DELETE."},
			{Name: "path", Type: workflow.TypeString, MaxLength: 2000,
				Description: "Added to the service's base address; starts with / and has no ? or # (use query)."},
			{Name: "query", Type: "map<string>", MaxItems: 50, MaxLength: 2000, Description: "Query parameters."},
			{Name: "headers", Type: "map<string>", MaxItems: MaxHeaders, MaxLength: 2000,
				Description: "Extra request headers, such as an API version or a tenant. Never a credential: that belongs to the service under Integrations."},
			{Name: "body", Type: workflow.TypeData,
				Description: "The JSON body, any JSON value. A text that is one template alone keeps the value's JSON type."},
			{Name: "on_error_status", Type: workflow.TypeString, Literal: true, Default: OnErrorFail, Enum: []string{OnErrorFail, OnErrorContinue},
				Description: "fail (the default) fails the step on a status that is not success; continue finishes it with ok false. Either way, a service that cannot be reached, or answers 429 or 503 with Retry-After, is tried again and then fails the step. With fail, a GET or HEAD answered with 500, 502, 503 or 504 is tried again too."},
		},
		Outputs: []workflow.Output{
			{Name: "status", Type: workflow.TypeNumber, Description: "The HTTP status of the answer."},
			{Name: "ok", Type: workflow.TypeBoolean, Description: "Whether the status was a success (2xx)."},
			{Name: "body", Type: workflow.TypeData, Description: "The answer's body as a JSON value, or as text when it was not JSON. An answer over 64 KiB is cut and given as text."},
		}}}
}
