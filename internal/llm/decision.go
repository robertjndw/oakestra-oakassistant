package llm

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// ErrNoDecisionModel means the endpoint has no decision model to check, or no
// endpoint has one.
var ErrNoDecisionModel = errors.New("llm: no decision model configured")

// CheckDecision is the id of the test decision in VerifyDecision; it
// follows CheckEndpoint and CheckModel.
const CheckDecision = "decision"

// DecisionTarget is the decision model jobs use. Like Resolved, Config
// carries the opened API key and must stay on the server.
type DecisionTarget struct {
	Config Config
	Model  string
	// API is the route to call, DecisionAPISystemOne when no check has
	// found one yet.
	API        string
	EndpointID string
}

// ResolveDecision returns the decision model to give a job, or nil when
// there is none to give: none is configured, or its last check is current
// and failed. A model that was never checked, or whose settings changed
// since, counts as available, because the runner falls back to the
// language model when it does not answer. Only a database failure or a key
// that no longer opens is an error.
func (s *EndpointStore) ResolveDecision(ctx context.Context) (*DecisionTarget, error) {
	e, sealed, err := s.decisionSealed(ctx)
	if errors.Is(err, ErrNoDecisionModel) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v, ok, err := s.LastDecisionVerification(ctx, e.ID)
	if err != nil {
		return nil, err
	}
	if ok && v.Current && !allOK(v.Checks) {
		return nil, nil
	}
	cfg, err := s.config(e, sealed, e.DecisionModel)
	if err != nil {
		return nil, err
	}
	return &DecisionTarget{Config: cfg, Model: e.DecisionModel, API: cmp.Or(e.DecisionAPI, DecisionAPISystemOne), EndpointID: e.ID}, nil
}

// DecisionTargetFor re-resolves the decision model a job was given at
// launch: endpoint endpointID with its current address, key and decision
// route, forced to model. It is ErrNoDecisionModel when the endpoint is
// gone or serves no decision model any more, so a job never reaches an
// endpoint that was taken out of decision duty after its launch.
func (s *EndpointStore) DecisionTargetFor(ctx context.Context, endpointID, model string) (*DecisionTarget, error) {
	e, sealed, err := s.getSealed(ctx, s.db, endpointID)
	if errors.Is(err, ErrEndpointNotFound) {
		return nil, ErrNoDecisionModel
	}
	if err != nil {
		return nil, err
	}
	if e.DecisionModel == "" || model == "" {
		return nil, ErrNoDecisionModel
	}
	cfg, err := s.config(e, sealed, model)
	if err != nil {
		return nil, err
	}
	return &DecisionTarget{Config: cfg, Model: model, API: cmp.Or(e.DecisionAPI, DecisionAPISystemOne), EndpointID: e.ID}, nil
}

// DecisionEndpoint returns the endpoint that serves the decision model, or
// ErrNoDecisionModel.
func (s *EndpointStore) DecisionEndpoint(ctx context.Context) (Endpoint, error) {
	e, _, err := s.decisionSealed(ctx)
	return e, err
}

func (s *EndpointStore) decisionSealed(ctx context.Context) (Endpoint, string, error) {
	e, sealed, err := scanEndpoint(s.db.QueryRowContext(ctx, `SELECT `+endpointColumns+` FROM llm_endpoints WHERE decision_model != ''`))
	if errors.Is(err, sql.ErrNoRows) {
		return Endpoint{}, "", ErrNoDecisionModel
	}
	if err != nil {
		return Endpoint{}, "", fmt.Errorf("llm: get decision endpoint: %w", err)
	}
	return e, sealed, nil
}

func allOK(checks []Check) bool {
	return !slices.ContainsFunc(checks, func(c Check) bool { return !c.OK })
}

// DecisionSample is the test decision's question with the model's answer,
// so an admin sees the model work.
type DecisionSample struct {
	Question string
	// Answers are the options with their probability, most likely first.
	Answers []SampleAnswer
}

// SampleAnswer is one option of DecisionSample.
type SampleAnswer struct {
	Label       string
	Probability float64
}

// DecisionCheck is the outcome of VerifyDecision.
type DecisionCheck struct {
	// Checks are CheckEndpoint, CheckModel and CheckDecision, in order.
	Checks []Check
	// API is the route that answered, "" when none did.
	API string
	// Latency is how long the test decision took; 0 when none answered.
	Latency time.Duration
	// Sample is nil when no test decision was answered.
	Sample *DecisionSample
}

// The test decision. It is tiny on purpose: one choice and one yes/no
// question, the two kinds the step types ask most.
const sampleQuestion = "What kind of issue is this?"

var sampleRequest = DecideRequest{
	Input: "Title: App crashes when saving\n\nClicking Save closes the app with a stack trace since version 2.3.",
	Questions: []DecisionQuestion{
		{ID: "kind", Type: QuestionChoice, Instructions: sampleQuestion, Options: []DecisionOption{
			{Name: "bug", Description: "something that worked is broken"},
			{Name: "feature", Description: "a request for something new"},
			{Name: "question", Description: "a question about how to use it"},
		}},
		{ID: "crash", Type: QuestionYesNo, Instructions: "Does the report mention a crash or an error?"},
	},
}

// VerifyDecision checks endpoint id's decision model: the address answers
// /models with the key, the model is listed (and, when the server reports
// capabilities, serves decisions), and it answers a tiny test decision.
// The test tries /systemone first and /decisions when the first route does
// not exist (404, 405, 501); the route that answered is stored as the
// endpoint's decision API. The result is stored with a fingerprint of
// address, key and decision model unless ctx was cancelled. Only a missing
// endpoint, one without a decision model (ErrNoDecisionModel) or a
// database failure is an error.
func (s *EndpointStore) VerifyDecision(ctx context.Context, id string) (DecisionCheck, error) {
	e, sealed, err := s.getSealed(ctx, s.db, id)
	if err != nil {
		return DecisionCheck{}, err
	}
	if e.DecisionModel == "" {
		return DecisionCheck{}, ErrNoDecisionModel
	}
	var res DecisionCheck
	cfg, err := s.config(e, sealed, e.DecisionModel)
	switch {
	case errors.Is(err, store.ErrUnseal):
		res.Checks = []Check{{ID: CheckEndpoint, Message: "The saved API key cannot be decrypted, most likely because OAS_SECRET_KEY was changed.",
			Hint: "Edit the model server and enter the API key again."},
			skipped(CheckModel), skipped(CheckDecision)}
	case err != nil:
		return DecisionCheck{}, err
	default:
		res = verifyDecisionConfig(ctx, cfg)
	}
	if ctx.Err() == nil {
		if err := s.recordDecisionVerification(ctx, e.ID, decisionFingerprint(e, sealed), res); err != nil {
			return DecisionCheck{}, err
		}
	}
	return res, nil
}

func verifyDecisionConfig(ctx context.Context, cfg Config) DecisionCheck {
	cfg.MaxRetries, cfg.Timeout = -1, verifyTimeout
	c := New(cfg)
	model := cfg.Model

	infos, err := c.ListModelInfo(ctx)
	if err != nil {
		return DecisionCheck{Checks: []Check{ExplainListError(cfg.BaseURL, err), skipped(CheckModel), skipped(CheckDecision)}}
	}
	out := []Check{{ID: CheckEndpoint, OK: true, Message: fmt.Sprintf("The server at %s answered and accepted the API key.", hostOf(cfg.BaseURL))}}

	i := slices.IndexFunc(infos, func(m ModelInfo) bool { return m.ID == model })
	if i < 0 {
		listed := make([]string, len(infos))
		for j, m := range infos {
			listed[j] = m.ID
		}
		return DecisionCheck{Checks: append(out, Check{ID: CheckModel,
			Message: fmt.Sprintf("The model %s is not offered by the server.", quoteModels([]string{model})),
			Hint:    "Change the decision model to one the server offers. " + availableHint(listed)}, skipped(CheckDecision))}
	}
	if caps := infos[i].Capabilities; caps != nil && !slices.Contains(caps, CapabilityDecisions) {
		return DecisionCheck{Checks: append(out, Check{ID: CheckModel,
			Message: fmt.Sprintf("The server offers %s, but says it does not serve decisions.", quoteModels([]string{model})),
			Hint: "In the Oakestra OpenAI API addon, open the model and tick Decisions under Serves, or pick a model that already serves them. " +
				decisionModelsHint(infos)}, skipped(CheckDecision))}
	}
	msg := fmt.Sprintf("The server offers %s and says it serves decisions.", quoteModels([]string{model}))
	if infos[i].Capabilities == nil {
		msg = fmt.Sprintf("The server offers %s.", quoteModels([]string{model}))
	}
	out = append(out, Check{ID: CheckModel, OK: true, Message: msg})

	api := DecisionAPISystemOne
	resp, err := c.Decide(ctx, api, sampleRequest)
	if missingRoute(err) {
		api = DecisionAPIDecisions
		var err2 error
		resp, err2 = c.Decide(ctx, api, sampleRequest)
		if err2 != nil && missingRoute(err2) {
			return DecisionCheck{Checks: append(out, Check{ID: CheckDecision,
				Message: "The server answers neither /v1/systemone nor /v1/decisions for this model.",
				Hint: "Decision models need vLLM 0.32 or newer started with a logprobs mode (--logprobs-mode=raw_logprobs); " +
					"the Oakestra OpenAI API addon adds it for models that serve Decisions. Check that the model is a decision model " +
					"or a generative model such as Qwen3."})}
		}
		err = err2
	}
	if err != nil {
		return DecisionCheck{Checks: append(out, explainDecision(model, err))}
	}
	out = append(out, Check{ID: CheckDecision, OK: true,
		Message: fmt.Sprintf("The model answered a test decision in %d ms via /v1/%s.", resp.Duration.Milliseconds(), api)})
	return DecisionCheck{Checks: out, API: api, Latency: resp.Duration, Sample: sampleOf(resp)}
}

// missingRoute reports whether err says the route is not there for this
// model, as opposed to a failure on a route that exists.
func missingRoute(err error) bool {
	e, ok := errors.AsType[*Error](err)
	return ok && (e.Status == 404 || e.Status == 405 || e.Status == 501)
}

func decisionModelsHint(infos []ModelInfo) string {
	var serving []string
	for _, m := range infos {
		if slices.Contains(m.Capabilities, CapabilityDecisions) {
			serving = append(serving, m.ID)
		}
	}
	if len(serving) == 0 {
		return "The server lists no model that serves decisions."
	}
	return "Models that serve decisions: " + quoteModels(serving) + "."
}

func explainDecision(model string, err error) Check {
	c := explainChat(model, err)
	c.ID = CheckDecision
	e, ok := errors.AsType[*Error](err)
	switch {
	case ok && e.Kind == KindAuth:
		c.Message = "The server accepted the key for the model list but rejected it for decisions."
		c.Hint = "Check that the API key is allowed to use the decision routes and the model " + quoteModels([]string{model}) + "."
	case ok && e.Kind == KindModelNotFound:
		c.Message = "The server does not know the model " + quoteModels([]string{model}) + " when asked for a decision."
		c.Hint = "Choose a model the server offers for decisions."
	case ok && e.Kind == KindOther && e.Status == 0:
		c.Message = "The server answered the test decision in a shape OakAssistant cannot read."
		c.Hint = "Check that the server is vLLM 0.32 or newer, or the Oakestra OpenAI API addon, and that the model is a decision model."
	case ok && e.Status >= 400 && e.Status < 500:
		c.Message = fmt.Sprintf("The server refused the test decision (HTTP %d).", e.Status)
		c.Hint = "Check that " + quoteModels([]string{model}) + " serves decisions. Servers answer this when a model serves only chat."
	case ok && e.Status >= 500:
		c.Message = fmt.Sprintf("The model server reported an internal error while deciding (HTTP %d).", e.Status)
	case !ok:
		c.Message = "The check was interrupted before the model decided."
	}
	return c
}

// sampleOf turns the answer to the choice question into the sample; the
// yes/no answer stands in when the choice could not be read.
func sampleOf(resp *DecideResponse) *DecisionSample {
	q, a, ok := sampleQuestion, resp.Answers["kind"], false
	if _, ok = resp.Answers["kind"]; !ok {
		if a, ok = resp.Answers["crash"]; !ok {
			return nil
		}
		q = sampleRequest.Questions[1].Instructions
	}
	s := &DecisionSample{Question: q}
	for l, p := range a.Probabilities {
		s.Answers = append(s.Answers, SampleAnswer{Label: l, Probability: p})
	}
	slices.SortFunc(s.Answers, func(x, y SampleAnswer) int {
		return cmp.Or(cmp.Compare(y.Probability, x.Probability), cmp.Compare(x.Label, y.Label))
	})
	return s
}

// decisionFingerprint identifies what a decision check checked: address,
// key and decision model, not the chat settings.
func decisionFingerprint(e Endpoint, sealed string) string {
	h := sha256.Sum256([]byte(e.BaseURL + "\x00" + sealed + "\x00" + e.DecisionModel))
	return hex.EncodeToString(h[:])
}

func (s *EndpointStore) recordDecisionVerification(ctx context.Context, id, config string, res DecisionCheck) error {
	raw, err := json.Marshal(storedVerification{Checks: res.Checks, At: store.Millis(time.Now()), Config: config})
	if err != nil {
		return err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		e, sealed, err := s.getSealed(ctx, tx, id)
		if err != nil {
			return err
		}
		// A check that raced a settings change must not store the route it
		// found for settings that are gone; the stale result would only be
		// shown as stale, but decision_api is read as is.
		if decisionFingerprint(e, sealed) != config {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE llm_endpoints SET decision_verification = ?, decision_api = ? WHERE id = ?`,
			string(raw), res.API, id)
		return err
	})
	if err != nil && !errors.Is(err, ErrEndpointNotFound) {
		return fmt.Errorf("llm: save decision verification: %w", err)
	}
	return nil
}

// LastDecisionVerification returns the stored result of the last
// VerifyDecision of endpoint id; ok is false when it was never checked or
// has no decision model any more.
func (s *EndpointStore) LastDecisionVerification(ctx context.Context, id string) (v Verification, ok bool, err error) {
	var raw string
	err = s.db.QueryRowContext(ctx, `SELECT decision_verification FROM llm_endpoints WHERE id = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Verification{}, false, ErrEndpointNotFound
	}
	if err != nil {
		return Verification{}, false, fmt.Errorf("llm: get decision verification: %w", err)
	}
	if raw == "" {
		return Verification{}, false, nil
	}
	var sv storedVerification
	if err := json.Unmarshal([]byte(raw), &sv); err != nil {
		return Verification{}, false, fmt.Errorf("llm: decode decision verification of %s: %w", id, err)
	}
	e, sealed, err := s.getSealed(ctx, s.db, id)
	if err != nil {
		return Verification{}, false, err
	}
	if e.DecisionModel == "" {
		return Verification{}, false, nil
	}
	return Verification{Checks: sv.Checks, At: store.FromMillis(sv.At), Current: sv.Config == decisionFingerprint(e, sealed)}, true, nil
}
