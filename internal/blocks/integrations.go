package blocks

import (
	"context"
	"errors"
	"net/url"

	"github.com/robertjndw/oakestra-oakassistant/internal/integrations"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// Integrations is the steps.Integrations of a server: names are looked up
// in st and calls go through c, whose guard and redaction rules apply to
// every one. Errors become *steps.IntegrationError with the client's
// outcome and sentence, so step packages never see the integrations
// package.
func Integrations(st *integrations.Store, c *integrations.Client) steps.Integrations {
	if st == nil || c == nil {
		return steps.NoIntegrations
	}
	return integrationsAdapter{st: st, c: c}
}

type integrationsAdapter struct {
	st *integrations.Store
	c  *integrations.Client
}

func (a integrationsAdapter) Lookup(ctx context.Context, name string) (steps.IntegrationInfo, error) {
	in, err := a.st.GetByName(ctx, name)
	if errors.Is(err, integrations.ErrNotFound) {
		return steps.IntegrationInfo{}, steps.ErrNoIntegration
	}
	if err != nil {
		return steps.IntegrationInfo{}, err
	}
	return steps.IntegrationInfo{Name: in.Name, Kind: string(in.Kind), Chat: in.Kind.IsChat(),
		MessageCut: func(text string) int { return integrations.MessageCut(in.Kind, text) }}, nil
}

func (a integrationsAdapter) Request(ctx context.Context, name string, req steps.HTTPRequest) (steps.HTTPResponse, error) {
	in, err := a.st.GetByName(ctx, name)
	if errors.Is(err, integrations.ErrNotFound) {
		return steps.HTTPResponse{}, steps.ErrNoIntegration
	}
	if err != nil {
		return steps.HTTPResponse{}, err
	}
	resp, err := a.c.Do(ctx, in, integrations.Request{Method: req.Method, Path: req.Path, Query: url.Values(req.Query),
		Headers: req.Headers, JSON: req.JSON, IdempotencyKey: req.IdempotencyKey})
	out := steps.HTTPResponse{Status: resp.Status, ContentType: resp.ContentType, Body: resp.Body, JSON: resp.JSON}
	return out, stepError(err)
}

func (a integrationsAdapter) Send(ctx context.Context, name, text string) error {
	in, err := a.st.GetByName(ctx, name)
	if errors.Is(err, integrations.ErrNotFound) {
		return steps.ErrNoIntegration
	}
	if err != nil {
		return err
	}
	return stepError(a.c.SendMessage(ctx, in, text))
}

// stepError carries the client's outcome and sentence; the cause stays
// behind, since only the sentence is for people.
func stepError(err error) error {
	if err == nil {
		return nil
	}
	ie, ok := errors.AsType[*integrations.Error](err)
	if !ok {
		return &steps.IntegrationError{Outcome: steps.Unknown, Msg: "The call to the service failed."}
	}
	var o steps.SendOutcome
	switch ie.Outcome {
	case integrations.NotSent:
		o = steps.NotSent
	case integrations.Answered:
		o = steps.Answered
	default:
		o = steps.Unknown
	}
	return &steps.IntegrationError{Outcome: o, Status: ie.Status, RetryAfter: ie.RetryAfter, Msg: ie.Error(),
		Permanent: o == steps.NotSent && (errors.Is(err, integrations.ErrInvalidRequest) || errors.Is(err, integrations.ErrAddressRefused))}
}
