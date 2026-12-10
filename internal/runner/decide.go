package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// DecideTimeout bounds the one decide request of a job. A decision model
// answers in about a second; one that takes longer is treated as not
// answering, and the language model decides instead.
const DecideTimeout = 30 * time.Second

// decision is what the decision model settled for a job.
type decision struct {
	featurekit.Decided
	block featurekit.Decisions
}

// decide asks the job's decision model when the spec gives it one and the
// kit can use it. It returns nil when nothing was decided; every failure
// becomes an event and the agent runs as if there were no decision model.
func decide(ctx context.Context, api *jobapi.Client, spec jobapi.Spec, kit featurekit.Kit, event func(string)) *decision {
	if spec.Decisions == nil {
		return nil
	}
	dk, ok := kit.(featurekit.Decider)
	if !ok {
		return nil
	}
	fallback := func(why string) *decision {
		event("The decision model did not answer (" + why + "); the language model decides instead.")
		return nil
	}
	plan, err := dk.Questions(spec)
	if err != nil {
		return fallback("its questions could not be built: " + firstLine(err.Error()))
	}
	if plan.Note != "" {
		event(plan.Note)
	}
	if len(plan.Request.Questions) == 0 {
		return nil
	}
	if err := plan.Request.Validate(); err != nil {
		return fallback("its questions are out of bounds: " + firstLine(err.Error()))
	}
	dctx, cancel := context.WithTimeout(ctx, DecideTimeout)
	start := time.Now()
	resp, err := api.Decide(dctx, plan.Request)
	cancel()
	took := time.Since(start)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fallback(decideFailure(err))
	}
	event(fmt.Sprintf("Decision model %s answered %d questions in %s.", spec.Decisions.Model, len(resp.Answers), shortDuration(took)))
	d, err := dk.Apply(spec, plan, resp)
	if err != nil {
		return fallback("its answers could not be used: " + firstLine(err.Error()))
	}
	if plan.Fast && !d.Complete {
		event("The decision model left the issue type open; the language model decides the rest.")
	}
	block := d.Decisions
	block.Model = spec.Decisions.Model
	block.DurationMillis = took.Milliseconds()
	block.Depth = featurekit.DepthThorough
	if d.Complete {
		block.Depth = featurekit.DepthFast
	}
	return &decision{Decided: d, block: block}
}

// decideFailure says in plain words why the decide request failed.
func decideFailure(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Sprintf("no answer within %d s", int(DecideTimeout/time.Second))
	}
	if se, ok := errors.AsType[*jobapi.StatusError](err); ok {
		msg := se.Message
		if len(msg) > 200 {
			msg = msg[:200]
		}
		if msg == "" {
			return fmt.Sprintf("HTTP %d", se.Status)
		}
		return msg
	}
	return "the request to the server failed"
}

// result is the decided result over base (the agent's, or nothing for a
// fast job), checked against the full schema.
func (d *decision) result(base, schema json.RawMessage) (json.RawMessage, error) {
	out, err := featurekit.Overlay(featurekit.StripDecisions(base), d.Fields, d.block)
	if err != nil {
		return nil, err
	}
	s, err := agent.CompileSchema(schema)
	if err != nil {
		return nil, err
	}
	if err := s.Validate(out); err != nil {
		return nil, err
	}
	return out, nil
}

// shortDuration keeps a decision model's answer time readable: it often
// takes milliseconds, which "%.1f s" shows as "0.0 s".
func shortDuration(d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return "under 1 ms"
	case d < time.Second:
		return fmt.Sprintf("%d ms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1f s", d.Seconds())
}
