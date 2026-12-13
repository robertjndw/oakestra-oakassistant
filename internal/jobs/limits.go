package jobs

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Limits are what one job may use, fixed when it is launched and stored
// on its row, so a settings change never moves them under a running job.
// Steps are the limit people tune; the token and request ceilings are a
// safety net derived from them.
type Limits struct {
	// MaxSteps is the model requests the agent may make.
	MaxSteps int `json:"max_steps"`
	// TokenCeiling caps prompt plus completion tokens over all attempts
	// since the last manual retry.
	TokenCeiling int64 `json:"token_ceiling"`
	// RequestCeiling caps the proxied requests (chat and decide) over the
	// same span.
	RequestCeiling int `json:"request_ceiling"`
	// ContextTokens is the prompt size the agent compacts against.
	ContextTokens int `json:"context_tokens"`
	// MaxCompletionTokens is the output cap of one request.
	MaxCompletionTokens int `json:"max_completion_tokens"`
}

// Set reports whether l was stored at launch; jobs launched before limits
// were stored have none.
func (l Limits) Set() bool { return l.MaxSteps > 0 }

// Constants of the derivation in jobLimits.
const (
	// fallbackMaxSteps is for a feature without a kit, which cannot run
	// anyway; it only keeps the arithmetic sane.
	fallbackMaxSteps = 40
	// maxCompletionTokens is enough for the largest result a feature writes
	// in one finish call.
	maxCompletionTokens = 8192
	// reasoningCompletionTokens is the cap for a model that thinks first:
	// the engine counts those tokens against max_tokens, so the plain cap
	// could be spent before the result is written.
	reasoningCompletionTokens = 32768
	// maxContextTokens bounds the prompt even in a huge window: every step
	// resends the whole history, so a longer one costs more per step than
	// it gains.
	maxContextTokens = 64000
	// unknownContextTokens is assumed when the endpoint does not report the
	// window; it fits any model a review can be run on.
	unknownContextTokens = 32000
)

// limitSettings are the settings jobLimits reads.
type limitSettings struct {
	// maxSteps maps a feature id to its steps (job_max_steps).
	maxSteps map[string]int
	// tokenBudget is job_token_budget, 0 when unset (automatic).
	tokenBudget int64
}

// jobLimits derives a job's limits from the feature and phase, the settings, the
// model's context window in tokens (0 when unknown) and whether the
// endpoint lists it as a reasoning model. Compaction keeps each
// prompt under ContextTokens, so a step costs at most ContextTokens plus
// MaxCompletionTokens and the derived token ceiling cannot be reached
// before the steps run out; only a model that keeps failing or an endpoint
// that counts differently hits it.
func jobLimits(feature, phase string, s limitSettings, window int64, reasoning bool) Limits {
	// job_max_steps is per feature, not per phase: a person who raises it
	// wants every job of the feature to get the room.
	steps := s.maxSteps[feature]
	if steps <= 0 {
		steps = fallbackMaxSteps
		if n, ok := featurekit.StepsFor(feature, phase); ok {
			steps = n
		}
	}
	output := int64(maxCompletionTokens)
	if reasoning {
		output = reasoningCompletionTokens
	}
	l := Limits{MaxSteps: steps, MaxCompletionTokens: int(output), ContextTokens: unknownContextTokens}
	if window > 0 {
		// A small model's answer must leave room for its prompt.
		l.MaxCompletionTokens = int(max(1, min(output, window/4)))
		l.ContextTokens = int(max(1, min(window-int64(l.MaxCompletionTokens), maxContextTokens)))
	}
	l.TokenCeiling = s.tokenBudget
	if l.TokenCeiling <= 0 {
		l.TokenCeiling = int64(steps) * int64(l.ContextTokens+l.MaxCompletionTokens)
	}
	// Client retries of a failed request and decide calls count as
	// requests too, hence the headroom over one per step.
	l.RequestCeiling = steps*2 + 16
	return l
}

func encodeLimits(l Limits) string {
	raw, _ := json.Marshal(l)
	return string(raw)
}

func decodeLimits(raw string) (Limits, error) {
	var l Limits
	if raw == "" {
		return l, nil
	}
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		return Limits{}, fmt.Errorf("jobs: decode limits: %w", err)
	}
	return l, nil
}

// limitsOf returns the limits j was launched with. A job launched before
// limits were stored gets them computed now from the current settings and
// stored, so they do not drift for the rest of its run.
func (m *Manager) limitsOf(ctx context.Context, j Job) Limits {
	if j.Limits.Set() {
		return j.Limits
	}
	var facts windowEntry
	if res, err := m.o.LLM.Resolve(ctx, j.LLMEndpointID, j.Model, j.Feature); err == nil {
		cfg := res.Config
		cfg.Model = res.Model
		facts = m.modelFacts(ctx, cfg)
	}
	l := jobLimits(j.Feature, j.Phase, m.runtime(ctx).limits, facts.tokens, facts.reasoning)
	if _, err := m.o.DB.ExecContext(ctx, `UPDATE jobs SET limits = ?, updated_at = ? WHERE id = ? AND limits = ''`,
		encodeLimits(l), store.Millis(m.now()), j.ID); err != nil {
		m.log.Warn("jobs: cannot store the job's limits", "job", j.ID, "err", err)
		return l
	}
	// Another request may have stored them first; theirs win.
	if cur, err := getJob(ctx, m.o.DB, j.ID); err == nil && cur.Limits.Set() {
		return cur.Limits
	}
	return l
}
