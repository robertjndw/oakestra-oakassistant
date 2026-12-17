// Package webhook is the trigger webhook.received: POST /hooks/{id} on the
// public listener (never the admin one) starts a run of the workflow whose
// trigger has that public id.
//
// The id is 160 random bits and says nothing about the workflow. Before
// anything reads the database a call passes a token bucket per address and,
// for addresses that have not accepted a call yet, one they all share, so
// calls to made-up addresses cannot shut out webhooks in use (in memory,
// bounded: idle addresses are forgotten, and past maxTracked the newcomers
// share one bucket), and the body cap of 256 KiB;
// then the trigger is looked up and the credential checked in constant
// time, against a random dummy secret when there is no trigger, so an
// unknown address costs what a known one does. The credential is the
// secret as Authorization: Bearer, or X-Hub-Signature-256 (HMAC-SHA256 of
// the raw body), which wins when both are sent. Unknown, disabled, deleted
// and secret-less addresses answer the same 404; a wrong credential 401;
// over the flood cap 429 with Retry-After. Started, repeated and skipped
// calls all answer 202.
//
// The body must be JSON nested at most 32 deep; it becomes event.body,
// typed data (workflow.TypeData): usable as text, a number or a boolean,
// never as a login, label, branch or repository. A delivery id
// (X-GitHub-Delivery, Idempotency-Key or X-Delivery-ID, cut to 200 bytes)
// is hashed into the dedupe scope, so a repeated delivery starts no second
// run; without one every call is its own. No credential and no header is
// stored or logged; the delivery id is kept as event.delivery.
package webhook
