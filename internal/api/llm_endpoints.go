package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

const maxAPIKeyLen = 4096

// errKeyForOtherHost refuses to reuse a stored API key for another server:
// the key must only ever reach the host it was entered for, or an admin
// session could hand it to a server of someone else's choosing.
var errKeyForOtherHost = fieldError("api_key", "is required when base_url points to another host, port or scheme: "+
	"the stored key is only ever sent to the server it was entered for, so enter the API key again")

// featureIDRe is the shape of a model override key: a runner kit id such
// as pr_review, workflow_condition for the language model that decides
// ask conditions, or assistant for the workflow assistant. Whether anything reads the key is not checked: an
// override nobody reads does no harm.
var featureIDRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)

// llmEndpointJSON is an endpoint as the UI sees it. The API key is never
// part of it; has_api_key says whether one is stored.
type llmEndpointJSON struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	BaseURL       string            `json:"base_url"`
	DefaultModel  string            `json:"default_model"`
	FeatureModels map[string]string `json:"feature_models"`
	IsDefault     bool              `json:"is_default"`
	HasAPIKey     bool              `json:"has_api_key"`
	// ServesChat is false for a decisions-only endpoint (no default_model).
	ServesChat    bool   `json:"serves_chat"`
	DecisionModel string `json:"decision_model"`
	DecisionAPI   string `json:"decision_api"`
	// DecisionVerification is the last decision check; null when there is
	// none or the endpoint has no decision model.
	DecisionVerification *verificationJSON `json:"decision_verification"`
	CreatedAt            int64             `json:"created_at"`
	UpdatedAt            int64             `json:"updated_at"`
}

type verificationJSON struct {
	Checks    []checkJSON `json:"checks"`
	CheckedAt int64       `json:"checked_at"`
	Current   bool        `json:"current"`
}

func endpointView(e llm.Endpoint, dv *llm.Verification) llmEndpointJSON {
	fm := e.FeatureModels
	if fm == nil {
		fm = map[string]string{}
	}
	out := llmEndpointJSON{
		ID: e.ID, Name: e.Name, BaseURL: e.BaseURL, DefaultModel: e.DefaultModel, FeatureModels: fm,
		IsDefault: e.IsDefault, HasAPIKey: e.HasAPIKey, ServesChat: e.ServesChat(),
		DecisionModel: e.DecisionModel, DecisionAPI: e.DecisionAPI,
		CreatedAt: store.Millis(e.CreatedAt), UpdatedAt: store.Millis(e.UpdatedAt),
	}
	if dv != nil {
		out.DecisionVerification = &verificationJSON{Checks: toChecks(dv.Checks), CheckedAt: store.Millis(dv.At), Current: dv.Current}
	}
	return out
}

// endpointJSON is endpointView with the stored decision check read in.
func (a *API) endpointJSON(ctx context.Context, e llm.Endpoint) (llmEndpointJSON, error) {
	if e.DecisionModel == "" {
		return endpointView(e, nil), nil
	}
	v, ok, err := a.opts.LLM.LastDecisionVerification(ctx, e.ID)
	if err != nil || !ok {
		return endpointView(e, nil), err
	}
	return endpointView(e, &v), nil
}

func (a *API) writeEndpoint(w http.ResponseWriter, r *http.Request, status int, e llm.Endpoint) {
	out, err := a.endpointJSON(r.Context(), e)
	if err != nil {
		httpx.WriteError(w, r, llmError(err))
		return
	}
	httpx.WriteJSON(w, status, out)
}

// llmError maps llm.EndpointStore errors to HTTP errors; anything else is a
// 500 whose cause is logged, not sent.
func llmError(err error) error {
	switch {
	case errors.Is(err, llm.ErrEndpointNotFound):
		return httpx.NotFound("LLM endpoint not found")
	case errors.Is(err, llm.ErrEndpointExists):
		return httpx.Conflict("an LLM endpoint with this name exists already")
	case errors.Is(err, llm.ErrEndpointInUse):
		return httpx.Conflict("repositories still use this LLM endpoint; point them to another endpoint or the default first")
	case errors.Is(err, llm.ErrDecisionsOnlyDefault):
		return errDecisionsOnlyDefault
	case errors.Is(err, llm.ErrDecisionsOnlyInUse):
		return fieldError("default_model", "is required while repositories use this endpoint; point them to another endpoint first")
	case errors.Is(err, llm.ErrNoModel):
		return errNoModel
	case errors.Is(err, llm.ErrNoDecisionModel):
		return fieldError("decision_model", "this endpoint has no decision model to check; set one first")
	case errors.Is(err, store.ErrUnseal):
		return httpx.Unprocessable("the stored API key cannot be decrypted (was OAS_SECRET_KEY changed?); enter the API key again")
	}
	return err
}

var (
	errDecisionsOnlyDefault = fieldError("is_default", "an endpoint without a chat model (default_model) only serves decisions and cannot be the default")
	errNoModel              = fieldError("default_model", "is required (at most %d characters) unless the endpoint serves a decision model; the model name as the server lists it", maxModelLen)
)

func (a *API) llmRoutes(mux *http.ServeMux, write func(string, http.HandlerFunc)) {
	mux.HandleFunc("GET "+Prefix+"/llm-endpoints", a.listLLMEndpoints)
	write("POST "+Prefix+"/llm-endpoints", a.createLLMEndpoint)
	mux.HandleFunc("GET "+Prefix+"/llm-endpoints/{id}", a.getLLMEndpoint)
	write("PATCH "+Prefix+"/llm-endpoints/{id}", a.updateLLMEndpoint)
	write("DELETE "+Prefix+"/llm-endpoints/{id}", a.deleteLLMEndpoint)
	// verify and models make the server call the endpoint with its key.
	write("POST "+Prefix+"/llm-endpoints/{id}/verify", a.verifyLLMEndpoint)
	write("POST "+Prefix+"/llm-endpoints/{id}/verify-decision", a.verifyLLMDecision)
	write("GET "+Prefix+"/llm-endpoints/{id}/models", a.listLLMModels)
	// probe-models serves the endpoint form before anything is saved. The
	// literal segment wins over {id}.
	write("POST "+Prefix+"/llm-endpoints/probe-models", a.probeLLMModels)
}

func (a *API) listLLMEndpoints(w http.ResponseWriter, r *http.Request) {
	es, err := a.opts.LLM.List(r.Context())
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out := make([]llmEndpointJSON, 0, len(es))
	for _, e := range es {
		v, err := a.endpointJSON(r.Context(), e)
		if err != nil {
			httpx.WriteError(w, r, llmError(err))
			return
		}
		out = append(out, v)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) getLLMEndpoint(w http.ResponseWriter, r *http.Request) {
	e, err := a.opts.LLM.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, llmError(err))
		return
	}
	a.writeEndpoint(w, r, http.StatusOK, e)
}

type createLLMEndpointBody struct {
	Name          string            `json:"name"`
	BaseURL       string            `json:"base_url"`
	APIKey        string            `json:"api_key"`
	DefaultModel  string            `json:"default_model"`
	FeatureModels map[string]string `json:"feature_models"`
	IsDefault     bool              `json:"is_default"`
	DecisionModel string            `json:"decision_model"`
}

func (a *API) createLLMEndpoint(w http.ResponseWriter, r *http.Request) {
	var b createLLMEndpointBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	in := llm.EndpointInput{
		Name: strings.TrimSpace(b.Name), BaseURL: normalizeBaseURL(strings.TrimSpace(b.BaseURL)),
		APIKey: strings.TrimSpace(b.APIKey), DefaultModel: strings.TrimSpace(b.DefaultModel),
		DecisionModel: strings.TrimSpace(b.DecisionModel), MakeDefault: b.IsDefault,
	}
	var err error
	if in.FeatureModels, err = cleanFeatureModels(b.FeatureModels); err == nil {
		err = validateEndpoint(in.Name, in.BaseURL, in.DefaultModel, in.DecisionModel, in.APIKey)
	}
	if err == nil && in.MakeDefault && in.DefaultModel == "" {
		err = errDecisionsOnlyDefault
	}
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	e, err := a.opts.LLM.Create(r.Context(), in)
	if err != nil {
		httpx.WriteError(w, r, llmError(err))
		return
	}
	a.writeEndpoint(w, r, http.StatusCreated, e)
}

type updateLLMEndpointBody struct {
	Name          *string           `json:"name"`
	BaseURL       *string           `json:"base_url"`
	APIKey        *string           `json:"api_key"`
	DefaultModel  *string           `json:"default_model"`
	FeatureModels map[string]string `json:"feature_models"`
	IsDefault     *bool             `json:"is_default"`
	DecisionModel *string           `json:"decision_model"`
}

func (a *API) updateLLMEndpoint(w http.ResponseWriter, r *http.Request) {
	var b updateLLMEndpointBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	cur, err := a.opts.LLM.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, llmError(err))
		return
	}
	var p llm.EndpointPatch
	name, base, model, decision := cur.Name, cur.BaseURL, cur.DefaultModel, cur.DecisionModel
	if b.Name != nil {
		name = strings.TrimSpace(*b.Name)
		p.Name = &name
	}
	if b.BaseURL != nil {
		base = normalizeBaseURL(strings.TrimSpace(*b.BaseURL))
		p.BaseURL = &base
	}
	if b.DefaultModel != nil {
		model = strings.TrimSpace(*b.DefaultModel)
		p.DefaultModel = &model
	}
	if b.DecisionModel != nil {
		decision = strings.TrimSpace(*b.DecisionModel)
		p.DecisionModel = &decision
	}
	var key string
	if b.APIKey != nil {
		key = strings.TrimSpace(*b.APIKey)
		p.APIKey = &key
	}
	if b.FeatureModels != nil {
		if p.FeatureModels, err = cleanFeatureModels(b.FeatureModels); err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		p.SetFeatureModels = true
	}
	if b.IsDefault != nil {
		if !*b.IsDefault {
			httpx.WriteError(w, r, fieldError("is_default", "cannot be switched off; make another endpoint the default instead"))
			return
		}
		p.MakeDefault = true
	}
	switch {
	case model == "" && decision == "" && cur.DefaultModel == "" && b.DecisionModel != nil:
		// Removing the decision model of a decisions-only endpoint would
		// leave it serving nothing.
		err = fieldError("decision_model", "is all this endpoint serves; delete the endpoint instead of removing its decision model")
	case model == "" && decision != "" && (cur.IsDefault || p.MakeDefault):
		err = errDecisionsOnlyDefault
	default:
		err = validateEndpoint(name, base, model, decision, key)
	}
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if b.APIKey == nil && cur.HasAPIKey && !sameOrigin(cur.BaseURL, base) {
		httpx.WriteError(w, r, errKeyForOtherHost)
		return
	}
	e, err := a.opts.LLM.Update(r.Context(), cur.ID, p)
	if err != nil {
		httpx.WriteError(w, r, llmError(err))
		return
	}
	a.writeEndpoint(w, r, http.StatusOK, e)
}

func (a *API) deleteLLMEndpoint(w http.ResponseWriter, r *http.Request) {
	if err := a.opts.LLM.Delete(r.Context(), r.PathValue("id")); err != nil {
		httpx.WriteError(w, r, llmError(err))
		return
	}
	httpx.NoContent(w)
}

// validateEndpoint checks an endpoint's final fields. default_model may be
// empty only when decision_model is set (a decisions-only server).
func validateEndpoint(name, baseURL, model, decision, key string) error {
	switch {
	case name == "" || utf8.RuneCountInString(name) > maxNameLen:
		return fieldError("name", "must be 1 to %d characters", maxNameLen)
	case !isHTTPURL(baseURL):
		return fieldError("base_url", "must be an http(s) URL such as http://10.0.0.5:8000/v1")
	case (model == "" && decision == "") || utf8.RuneCountInString(model) > maxModelLen:
		return errNoModel
	case utf8.RuneCountInString(decision) > maxModelLen:
		return fieldError("decision_model", "must be at most %d characters", maxModelLen)
	case len(key) > maxAPIKeyLen:
		return fieldError("api_key", "is too long to be an API key")
	}
	return nil
}

// cleanFeatureModels validates the override map: known feature ids, real
// model names. Empty values are dropped so a cleared field falls back to
// the default model.
func cleanFeatureModels(in map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(in))
	for id, m := range in {
		if !featureIDRe.MatchString(id) {
			return nil, fieldError("feature_models", "%q is not a feature id such as pr_review", id)
		}
		m = strings.TrimSpace(m)
		if utf8.RuneCountInString(m) > maxModelLen {
			return nil, fieldError("feature_models."+id, "must be at most %d characters", maxModelLen)
		}
		if m != "" {
			out[id] = m
		}
	}
	return out, nil
}

func (a *API) verifyLLMEndpoint(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), llmVerifyTimeout)
	defer cancel()
	checks, err := a.opts.LLM.Verify(ctx, r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, llmError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, verifyChecksJSON{Checks: toChecks(checks)})
}

// decisionVerifyJSON is the body of the verify-decision route.
type decisionVerifyJSON struct {
	Checks    []checkJSON         `json:"checks"`
	API       string              `json:"api"`
	LatencyMS *int64              `json:"latency_ms,omitempty"`
	Sample    *decisionSampleJSON `json:"sample,omitempty"`
}

type decisionSampleJSON struct {
	Question string             `json:"question"`
	Answers  []sampleAnswerJSON `json:"answers"`
}

type sampleAnswerJSON struct {
	Label       string  `json:"label"`
	Probability float64 `json:"probability"`
}

func decisionVerifyView(res llm.DecisionCheck) decisionVerifyJSON {
	out := decisionVerifyJSON{Checks: toChecks(res.Checks), API: res.API}
	if res.Latency > 0 {
		ms := res.Latency.Milliseconds()
		out.LatencyMS = &ms
	}
	if res.Sample != nil {
		s := &decisionSampleJSON{Question: res.Sample.Question, Answers: []sampleAnswerJSON{}}
		for _, a := range res.Sample.Answers {
			s.Answers = append(s.Answers, sampleAnswerJSON(a))
		}
		out.Sample = s
	}
	return out
}

// verifyLLMDecision runs the decision check of an endpoint, which makes the
// model decide, so like verify it is a POST for admins only.
func (a *API) verifyLLMDecision(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), llmVerifyTimeout)
	defer cancel()
	res, err := a.opts.LLM.VerifyDecision(ctx, r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, llmError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, decisionVerifyView(res))
}

// llmVerifyTimeout covers four requests, the last two of which wait for a
// model to generate.
const llmVerifyTimeout = 4 * time.Minute

func (a *API) listLLMModels(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	e, err := a.opts.LLM.Get(ctx, r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, llmError(err))
		return
	}
	cfg, err := a.opts.LLM.Config(ctx, e.ID, "")
	if err != nil {
		a.log.WarnContext(ctx, "cannot open LLM endpoint key", "endpoint", e.ID, "err", err)
		httpx.WriteError(w, r, llmError(err))
		return
	}
	writeModels(ctx, w, r, cfg.BaseURL, cfg.APIKey)
}

// modelsJSON is the answer of the model routes. Capabilities lists what
// each model serves, only for the models the server said it for.
type modelsJSON struct {
	Models       []string            `json:"models"`
	Capabilities map[string][]string `json:"capabilities,omitempty"`
}

// writeModels lists the models of the server at base and answers with them,
// or with a 502 sentence saying why the listing failed.
func writeModels(ctx context.Context, w http.ResponseWriter, r *http.Request, base, key string) {
	infos, err := llm.New(llm.Config{BaseURL: base, APIKey: key, MaxRetries: -1}).ListModelInfo(ctx)
	if err != nil {
		c := llm.ExplainListError(base, err)
		httpx.WriteError(w, r, httpx.Errorf(http.StatusBadGateway, httpx.CodeUnavailable, "%s %s", c.Message, c.Hint).Wrap(err))
		return
	}
	out := modelsJSON{Models: make([]string, 0, len(infos))}
	for _, m := range infos {
		out.Models = append(out.Models, m.ID)
		if m.Capabilities != nil {
			if out.Capabilities == nil {
				out.Capabilities = map[string][]string{}
			}
			// Only the values the UI knows; a server may list others.
			known := []string{}
			for _, c := range m.Capabilities {
				if c == llm.CapabilityChat || c == llm.CapabilityDecisions {
					known = append(known, c)
				}
			}
			out.Capabilities[m.ID] = known
		}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

type probeModelsBody struct {
	BaseURL    string `json:"base_url"`
	APIKey     string `json:"api_key"`
	EndpointID string `json:"endpoint_id"`
}

// probeLLMModels lists the models of the server at base_url with the typed
// key, or with the stored key of endpoint_id when none is typed, so editing
// an endpoint does not mean retyping its key.
func (a *API) probeLLMModels(w http.ResponseWriter, r *http.Request) {
	var b probeModelsBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	base := normalizeBaseURL(strings.TrimSpace(b.BaseURL))
	key := strings.TrimSpace(b.APIKey)
	id := strings.TrimSpace(b.EndpointID)
	switch {
	case !isHTTPURL(base):
		httpx.WriteError(w, r, fieldError("base_url", "must be an http(s) URL such as http://10.0.0.5:8000/v1"))
		return
	case len(key) > maxAPIKeyLen:
		httpx.WriteError(w, r, fieldError("api_key", "is too long to be an API key"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	if key == "" && id != "" {
		cfg, err := a.opts.LLM.Config(ctx, id, "")
		switch {
		case errors.Is(err, llm.ErrEndpointNotFound):
			httpx.WriteError(w, r, llmError(err))
			return
		case err == nil && cfg.APIKey != "" && !sameOrigin(cfg.BaseURL, base):
			httpx.WriteError(w, r, errKeyForOtherHost)
			return
		case err != nil:
			a.log.WarnContext(ctx, "cannot open LLM endpoint key", "endpoint", id, "err", err)
			httpx.WriteError(w, r, llmError(err))
			return
		}
		key = cfg.APIKey
	}
	writeModels(ctx, w, r, base, key)
}
