package steps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Integrations is how a step reaches the outside services admins set up
// (package integrations). A workflow names an integration, never an
// address or a credential; the implementation reads both afresh for every
// call. The engine hands it to steps in Env.Integrations; cmd builds it,
// so step packages never import the integrations package.
type Integrations interface {
	// Lookup returns the integration called name, ErrNoIntegration when
	// there is none.
	Lookup(ctx context.Context, name string) (IntegrationInfo, error)
	// Request sends req to the HTTP integration called name. A status that
	// is not success comes back with the response and an
	// *IntegrationError whose Outcome is Answered.
	Request(ctx context.Context, name string, req HTTPRequest) (HTTPResponse, error)
	// Send posts text to the chat integration called name.
	Send(ctx context.Context, name, text string) error
}

// IntegrationInfo is what a step may know about an integration: never its
// address or credential.
type IntegrationInfo struct {
	Name string
	// Kind is http, slack, mattermost or discord.
	Kind string
	// Chat is true for the kinds that take messages.
	Chat bool
	// MessageCut is the length Send cuts text to for the chat service, 0
	// when all of it fits; nil when unknown. It calls no service, so dry
	// runs can use it.
	MessageCut func(text string) int
}

// ErrNoIntegration is Lookup's answer for a name nobody set up.
var ErrNoIntegration = errors.New("steps: no such integration")

// HTTPRequest is one call to an HTTP integration.
type HTTPRequest struct {
	Method string
	Path   string
	Query  map[string][]string
	// Headers are extra request headers. The implementation refuses those
	// that carry a credential or belong to the client.
	Headers map[string]string
	// JSON, when not nil, is the body.
	JSON           any
	IdempotencyKey string
}

// HTTPResponse is a service's answer.
type HTTPResponse struct {
	Status      int
	ContentType string
	Body        []byte
	// JSON is the decoded body when it was JSON, else nil.
	JSON any
}

// SendOutcome says what a failed call means for the service.
type SendOutcome int

// The outcomes of a failed call, as the integrations client has them.
const (
	// NotSent: nothing reached the service; sending again is safe.
	NotSent SendOutcome = iota + 1
	// Unknown: the request may have been carried out.
	Unknown
	// Answered: the service answered with a status that is not success.
	Answered
)

// IntegrationError is a failed call. Msg is a sentence for people that
// names the integration and never an address or a credential.
type IntegrationError struct {
	Outcome    SendOutcome
	Status     int
	RetryAfter time.Duration
	Msg        string
	// Permanent marks a NotSent call that a retry cannot fix: the request
	// or the service's settings are wrong.
	Permanent bool
}

func (e *IntegrationError) Error() string { return e.Msg }

// OutcomeOf is the outcome of an error from Integrations; anything else
// counts as Unknown, the outcome that never invites a second send.
func OutcomeOf(err error) SendOutcome {
	if e, ok := errors.AsType[*IntegrationError](err); ok {
		return e.Outcome
	}
	return Unknown
}

// noIntegrations answers every call with ErrNoIntegration: a server built
// without the integrations store.
type noIntegrations struct{}

func (noIntegrations) Lookup(context.Context, string) (IntegrationInfo, error) {
	return IntegrationInfo{}, ErrNoIntegration
}

func (noIntegrations) Request(context.Context, string, HTTPRequest) (HTTPResponse, error) {
	return HTTPResponse{}, ErrNoIntegration
}

func (noIntegrations) Send(context.Context, string, string) error { return ErrNoIntegration }

// NoIntegrations is an Integrations without any.
var NoIntegrations Integrations = noIntegrations{}

// ReadOnlyIntegrations wraps in for a dry run: Lookup works, Request and
// Send refuse without reaching the service.
func ReadOnlyIntegrations(in Integrations) Integrations { return readOnly{in} }

type readOnly struct{ Integrations }

// ErrDryRun is what a read-only Integrations answers for a call that would
// reach the service.
var ErrDryRun = errors.New("steps: a dry run sends nothing")

func (readOnly) Request(context.Context, string, HTTPRequest) (HTTPResponse, error) {
	return HTTPResponse{}, ErrDryRun
}

func (readOnly) Send(context.Context, string, string) error { return ErrDryRun }

// CreatedMarkerPrefix starts the marker of every issue forge.open_issue
// opens: "oakassistant:created/<run>/<step>", step being a hash of the
// step's path and iteration (a path can be longer than a marker may be).
// The engine reads
// it back to keep an issue a run created from starting that run's
// workflow again, which would loop.
const CreatedMarkerPrefix = "oakassistant:created/"

// CreatedMarker is the marker of the issue a step of a run creates. It
// depends only on the run, the step's place and the iteration
// (Info.IterationPath), so a retry finds the issue an earlier try opened.
func CreatedMarker(runID, path, iteration string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s|%s", path, iteration))
	return CreatedMarkerPrefix + MarkerSafe(runID) + "/" + hex.EncodeToString(sum[:8])
}

var createdRe = regexp.MustCompile(`<!-- ` + regexp.QuoteMeta(CreatedMarkerPrefix) + `([A-Za-z0-9_.]+)/`)

// CreatedByRun returns the run whose step created the issue with body, ""
// when the body carries no such marker.
func CreatedByRun(body string) string {
	m := createdRe.FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return m[1]
}

// MarkerSafe keeps what a marker may hold and turns the rest (the brackets
// of a step path) into underscores, so two hyphens never come out.
func MarkerSafe(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}
