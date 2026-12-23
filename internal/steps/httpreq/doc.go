// Package httpreq is the action step type http.request: one call to an
// HTTP integration an admin set up (package integrations, reached through
// steps.Env.Integrations, which cmd builds). The workflow names the
// integration, a method, a path beneath its base address, query
// parameters, extra headers and a JSON body; the address and the credential never appear
// in a definition, a preview or a log.
//
// The call is made through steps.SendOnce: the claim says a call may be on
// its way before it is made and keeps the answer after, so a crash or a
// replay returns the kept answer. A call that never left (Outcome NotSent)
// is retried; a 429 or 503 with Retry-After is retried after that time,
// and only because the service answered; GET and HEAD are retried whatever
// happened, also on a 500, 502, 503 or 504 (unless on_error_status is
// continue, where the status is the output). Any other request whose outcome is unknown, or whose claim
// says it may have gone out without an answer, fails the step with a
// sentence and is never sent again; a person's retry is a new attempt and
// sends it afresh. A request the client refuses (a path with a query in it,
// a blocked address) fails at once; CheckInputs catches a wrong literal path
// or a GET with a body on save, and a header that
// is the client's own or looks like a credential. Every request carries an Idempotency-Key
// derived from the run, the step's place and the attempt.
//
// Outputs: status, ok and body, all set once an answer came. body is the
// JSON value, else the text ("" for none), cut at MaxBodyOutput with a note;
// it is data from outside and not Rendered. on_error_status continue turns a
// status that is not success into ok false instead of a failed step; a
// service that gives no answer still fails it once the tries are used up. A
// dry run
// sends nothing and previews the method, the integration's name and the
// path with the names, never the values, of its query and headers.
package httpreq
