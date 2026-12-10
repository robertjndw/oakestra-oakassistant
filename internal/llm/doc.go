// Package llm is a small client for OpenAI-compatible chat completion
// endpoints (vLLM, the oakestra-openai-api addon, OpenAI itself).
//
// It is written on plain net/http instead of openai-go. The runner image
// only needs three things from the API (chat with tools, model listing,
// error classification), the SDK would add a large dependency tree to every
// job container, and its automatic retries and $OPENAI_API_KEY fallback are
// behaviours we would have to switch off again. With net/http the
// Authorization header exists only when Config.APIKey is set, so an
// operator's environment can never leak into a request to a self-hosted
// model.
//
// Failures are returned as *Error with a Kind, so callers can tell a bad key
// (ErrAuth), an exhausted quota (ErrQuota), an unknown model
// (ErrModelNotFound) and an overlong prompt (ErrContextLength) from
// transient trouble (ErrTransient: network errors, timeouts, 5xx, plain rate
// limits). Only transient failures are retried, with exponential backoff
// that honours Retry-After.
//
// Local models often answer with malformed tool calls. The client therefore
// returns tool call arguments as the raw text the model produced and never
// validates them; that is the agent loop's job. Server error bodies are
// scrubbed of the API key before they enter an error message.
//
// EndpointStore owns the llm_endpoints table: endpoints with a sealed API key
// (store.SecretBox, aad "llm_endpoints.api_key:<id>"), at most one default
// (the first endpoint created becomes it, setting another clears the old one
// in the same transaction, deleting the default promotes the oldest
// remaining one) and per-feature model overrides. A repository that names an
// endpoint blocks its deletion (ErrEndpointInUse). Resolve turns "endpoint
// id or default, model override, feature" into the Config a job runs with;
// the opened key travels only inside Resolved.
//
// Verify and VerifyConfig are the endpoint's self-checks for the setup
// checklist: the address answers /models with the key (unreachable host,
// wrong path such as a missing /v1 and rejected key are told apart), the
// chosen models are listed, a short chat works, and a request offering a
// tool gets a tool call back (with the vLLM flags to switch it on when not).
// Their messages are written for people new to model servers and never
// contain the key or the endpoint's raw error text. Verify stores its result
// in llm_endpoints.last_verification with a fingerprint of the address, key
// and models it checked (not when its context was cancelled);
// LastVerification returns it and says whether it still matches the
// endpoint, so the setup checklist shows it without calling the model. Check has the JSON shape
// of forge.Check but is defined here: the runner image links this package and
// should not pull in the forge layer.
package llm
