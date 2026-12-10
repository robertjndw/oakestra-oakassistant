package llm

import (
	"context"
	"errors"
	"fmt"
)

// ErrNoEndpoint means there is no endpoint to use: none is the default, or
// the named one does not exist. Callers show it as "configure an LLM
// endpoint first".
var ErrNoEndpoint = errors.New("llm: no endpoint configured")

// Resolved is the endpoint and model a job runs with. Config carries the
// opened API key, so it must go only to the job's LLM proxy on the server,
// never into the runner's job spec, logs or the admin API.
type Resolved struct {
	Config     Config
	Model      string
	EndpointID string
}

// Resolve picks the endpoint and model for a job. endpointID "" means the
// default endpoint. A decisions-only endpoint never resolves (ErrNoEndpoint).
// The model is modelOverride when set, else the endpoint's
// feature_models[feature], else its default model. Config.Model equals
// Model.
func (s *EndpointStore) Resolve(ctx context.Context, endpointID, modelOverride, feature string) (Resolved, error) {
	var (
		e      Endpoint
		sealed string
		err    error
	)
	if endpointID == "" {
		e, sealed, err = s.defaultSealed(ctx)
	} else {
		e, sealed, err = s.getSealed(ctx, s.db, endpointID)
		if errors.Is(err, ErrEndpointNotFound) {
			return Resolved{}, fmt.Errorf("%w: endpoint %s does not exist", ErrNoEndpoint, endpointID)
		}
	}
	if err != nil {
		return Resolved{}, err
	}
	// The API refuses to point a repository at a decisions-only endpoint,
	// but a repository saved before the endpoint lost its chat model, or a
	// change racing that check, must still never send an agent there.
	if !e.ServesChat() {
		return Resolved{}, fmt.Errorf("%w: endpoint %s serves only a decision model", ErrNoEndpoint, e.ID)
	}
	model := modelOverride
	if model == "" {
		model = e.FeatureModels[feature]
	}
	if model == "" {
		model = e.DefaultModel
	}
	cfg, err := s.config(e, sealed, model)
	if err != nil {
		return Resolved{}, err
	}
	return Resolved{Config: cfg, Model: model, EndpointID: e.ID}, nil
}
