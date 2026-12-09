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
)

const maxAPIKeyLen = 4096

// errKeyForOtherHost refuses to reuse a stored API key for another server:
// the key must only ever reach the host it was entered for, or an admin
// session could hand it to a server of someone else's choosing.
var errKeyForOtherHost = fieldError("api_key", "is required when base_url points to another host, port or scheme: "+
	"the stored key is only ever sent to the server it was entered for, so enter the API key again")

// featureIDRe is the shape of a feature id. Whether the feature exists is
// the feature registry's business: the registry is still changing, and an
// override for a feature that does not exist is never read.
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
	CreatedAt     int64             `json:"created_at"`
	UpdatedAt     int64             `json:"updated_at"`
}

func endpointView(e llm.Endpoint) llmEndpointJSON {
	fm := e.FeatureModels
	if fm == nil {
		fm = map[string]string{}
	}
	return llmEndpointJSON{
		ID: e.ID, Name: e.Name, BaseURL: e.BaseURL, DefaultModel: e.DefaultModel, FeatureModels: fm,
		IsDefault: e.IsDefault, HasAPIKey: e.HasAPIKey, CreatedAt: millis(e.CreatedAt), UpdatedAt: millis(e.UpdatedAt),
	}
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
	}
	return err
}

func (a *API) llmRoutes(mux *http.ServeMux, write func(string, http.HandlerFunc)) {
	mux.HandleFunc("GET "+Prefix+"/llm-endpoints", a.listLLMEndpoints)
	write("POST "+Prefix+"/llm-endpoints", a.createLLMEndpoint)
	mux.HandleFunc("GET "+Prefix+"/llm-endpoints/{id}", a.getLLMEndpoint)
	write("PATCH "+Prefix+"/llm-endpoints/{id}", a.updateLLMEndpoint)
	write("DELETE "+Prefix+"/llm-endpoints/{id}", a.deleteLLMEndpoint)
	// verify and models make the server call the endpoint with its key.
	write("POST "+Prefix+"/llm-endpoints/{id}/verify", a.verifyLLMEndpoint)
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
		out = append(out, endpointView(e))
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) getLLMEndpoint(w http.ResponseWriter, r *http.Request) {
	e, err := a.opts.LLM.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, llmError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, endpointView(e))
}

type createLLMEndpointBody struct {
	Name          string            `json:"name"`
	BaseURL       string            `json:"base_url"`
	APIKey        string            `json:"api_key"`
	DefaultModel  string            `json:"default_model"`
	FeatureModels map[string]string `json:"feature_models"`
	IsDefault     bool              `json:"is_default"`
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
		MakeDefault: b.IsDefault,
	}
	var err error
	if in.FeatureModels, err = cleanFeatureModels(b.FeatureModels); err == nil {
		err = validateEndpoint(in.Name, in.BaseURL, in.DefaultModel, in.APIKey)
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
	httpx.WriteJSON(w, http.StatusCreated, endpointView(e))
}

type updateLLMEndpointBody struct {
	Name          *string           `json:"name"`
	BaseURL       *string           `json:"base_url"`
	APIKey        *string           `json:"api_key"`
	DefaultModel  *string           `json:"default_model"`
	FeatureModels map[string]string `json:"feature_models"`
	IsDefault     *bool             `json:"is_default"`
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
	name, base, model := cur.Name, cur.BaseURL, cur.DefaultModel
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
	if err := validateEndpoint(name, base, model, key); err != nil {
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
	httpx.WriteJSON(w, http.StatusOK, endpointView(e))
}

func (a *API) deleteLLMEndpoint(w http.ResponseWriter, r *http.Request) {
	if err := a.opts.LLM.Delete(r.Context(), r.PathValue("id")); err != nil {
		httpx.WriteError(w, r, llmError(err))
		return
	}
	httpx.NoContent(w)
}

func validateEndpoint(name, baseURL, model, key string) error {
	switch {
	case name == "" || utf8.RuneCountInString(name) > maxNameLen:
		return fieldError("name", "must be 1 to %d characters", maxNameLen)
	case !isHTTPURL(baseURL):
		return fieldError("base_url", "must be an http(s) URL such as http://10.0.0.5:8000/v1")
	case model == "" || utf8.RuneCountInString(model) > maxModelLen:
		return fieldError("default_model", "is required (at most %d characters); the model name as the server lists it", maxModelLen)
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
	httpx.WriteJSON(w, http.StatusOK, verifyChecksJSON{Checks: fromLLMChecks(checks)})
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
		httpx.WriteError(w, r, httpx.Unprocessable("the stored API key cannot be decrypted (was OAS_SECRET_KEY changed?); enter the API key again"))
		return
	}
	cfg.MaxRetries = -1
	models, err := llm.New(cfg).ListModels(ctx)
	if err != nil {
		c := llm.ExplainListError(e.BaseURL, err)
		httpx.WriteError(w, r, httpx.Errorf(http.StatusBadGateway, httpx.CodeUnavailable, "%s %s", c.Message, c.Hint).Wrap(err))
		return
	}
	if models == nil {
		models = []string{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string][]string{"models": models})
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
			httpx.WriteError(w, r, httpx.Unprocessable("the stored API key cannot be decrypted (was OAS_SECRET_KEY changed?); enter the API key again"))
			return
		}
		key = cfg.APIKey
	}
	models, err := llm.New(llm.Config{BaseURL: base, APIKey: key, MaxRetries: -1}).ListModels(ctx)
	if err != nil {
		c := llm.ExplainListError(base, err)
		httpx.WriteError(w, r, httpx.Errorf(http.StatusBadGateway, httpx.CodeUnavailable, "%s %s", c.Message, c.Hint).Wrap(err))
		return
	}
	if models == nil {
		models = []string{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string][]string{"models": models})
}

func fromLLMChecks(cs []llm.Check) []checkJSON {
	out := make([]checkJSON, len(cs))
	for i, c := range cs {
		out[i] = checkJSON(c)
	}
	return out
}
