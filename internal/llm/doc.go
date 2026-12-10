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
// (ErrModelNotFound), an overlong prompt (ErrContextLength), any other
// rejected request (ErrBadRequest) and a job that reached its own limit at
// the server's job proxy (ErrJobLimit, code CodeJobLimit) from transient
// trouble (ErrTransient: network errors, timeouts, 5xx, plain rate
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
// Where the server reports capabilities, a chosen model that does not serve
// chat, such as an embedding model, fails the model check by name.
// Their messages are written for people new to model servers and never
// contain the key or the endpoint's raw error text. Verify stores its result
// in llm_endpoints.last_verification with a fingerprint of the address, key
// and models it checked (not when its context was cancelled);
// LastVerification returns it and says whether it still matches the
// endpoint, so the setup checklist shows it without calling the model. Check has the JSON shape
// of forge.Check but is defined here: the runner image links this package and
// should not pull in the forge layer.
//
// Decision models. An endpoint may also serve the addon's one structured
// decision model (decision_model; a partial unique index allows one row):
// setting it on an endpoint takes it from the others in the same
// transaction, and a decisions-only endpoint (no default_model) that loses
// it is deleted. A decisions-only endpoint is never the default, is skipped
// when a deleted default is replaced, cannot be named by a repository
// (ErrDecisionsOnlyInUse), and Resolve refuses it; Verify gives it only the
// endpoint and model checks. Client.Decide asks the questions (choice,
// yes/no, score) on POST /systemone (state plus questions keyed by id,
// yes/no as "noul") or POST /decisions (input plus an array of named
// questions, yes/no as "predicate"), with the instructions inside each
// question because Decision 3.0 and Clef refuse a top-level one, and
// normalises the answers defensively: an object or an array, values
// derived from the probabilities when missing, score probabilities keyed by
// level name. A 501 is not retried. VerifyDecision lists the models
// (ListModelInfo; a model reported without the decisions capability
// fails), then tries a tiny test decision on /systemone and, when that
// route is missing for the model (404, 405, 501), on /decisions; the route
// that answered is stored as decision_api, the checks in
// decision_verification with a fingerprint of address, key and decision
// model (not stored when that changed meanwhile). A new address, key or
// decision model clears decision_api. ResolveDecision gives jobs the
// decision model with its opened key and route (systemone when none is
// known), or nil when none is set or its current last check failed;
// DecisionTargetFor re-resolves a launched job's endpoint with the model it
// was given, and EncodeDecideRequest and ParseDecideResponse let the job
// proxy send a decide request through its own transport, as it does chat.
package llm
