package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra"
)

// stepRunning watches a running job: a delivered result moves it on, a
// container that ended without one fails the attempt, and the wall-clock
// timeout ends it.
func (m *Manager) stepRunning(ctx context.Context, j Job, rt runtime) {
	if j.Outcome != "" {
		m.afterResult(ctx, j)
		return
	}
	if m.now().Sub(j.StateSince) > rt.jobTimeout {
		m.failure(ctx, j, fmt.Sprintf("The job did not finish within the job timeout of %s.", rt.jobTimeout), false)
		return
	}
	if j.ServiceID == "" {
		return
	}
	svc, err := m.o.Oakestra.GetService(ctx, j.ServiceID)
	gone := errors.Is(err, oakestra.ErrNotFound)
	if err != nil && !gone {
		m.log.Warn("jobs: cannot read job service; will try again", "job", j.ID, "err", err)
		return
	}
	status, detail := "", ""
	if !gone {
		status, detail = svc.CurrentStatus()
		if !oakestra.Terminal(status) {
			return
		}
	}
	// The runner posts its result before it exits; read the row again so a
	// result that arrived during this step is not mistaken for none.
	cur, err := getJob(ctx, m.o.DB, j.ID)
	if err != nil || cur.State != StateRunning {
		return
	}
	if cur.Outcome != "" {
		m.afterResult(ctx, cur)
		return
	}
	switch {
	case gone:
		m.failure(ctx, cur, "The job service disappeared from Oakestra before the job delivered a result.", true)
	case status == oakestra.StatusCompleted:
		m.failure(ctx, cur, "The job container exited without delivering a result.", true)
	default:
		m.failure(ctx, cur, fmt.Sprintf("The job container stopped without delivering a result (%s%s).", status, detailSuffix(detail)), true)
	}
}

// afterResult routes a delivered result: a completed one moves the job
// to done, and its owner acts on the result; an incomplete one fails or
// retries by its error kind. The container has
// done its work either way, so its service goes now.
func (m *Manager) afterResult(ctx context.Context, j Job) {
	if j.Outcome == jobapi.StatusCompleted || len(j.Result) > 0 {
		if _, ok := m.owner(j.Owner); !ok {
			if m.setState(ctx, j, StateFailed, `error = ?`, ownerMissing(j)) {
				m.deleteService(ctx, j)
			}
			return
		}
		if m.setState(ctx, j, StateDone, `next_attempt_at = NULL, error = ''`) {
			m.deleteService(ctx, j)
		}
		return
	}
	what, setting := m.stepsWording(j)
	reason, retry := incompleteReason(j, what, setting)
	m.failure(ctx, j, reason, retry)
}

// incompleteReason explains a run that ended without a result. Only
// transient endpoint trouble and a failed checkout are worth another
// attempt; a bad key, an empty quota, a limit of the job, a refused
// request or a model that cannot produce the result would fail the same
// way again. A limit is named with its value and what to change; what and
// setting name the job's work and its steps setting (Wording).
func incompleteReason(j Job, what, setting string) (string, bool) {
	steps := runnerSteps(j.Transcript)
	switch j.ErrorKind {
	case jobapi.ErrorAuth:
		return "The LLM endpoint rejected the API key. Check the key under LLM endpoints, then retry the job.", false
	case jobapi.ErrorQuota:
		return "The LLM endpoint has no quota left. Add quota or pick another endpoint, then retry the job.", false
	case jobapi.ErrorSteps:
		n := j.Limits.MaxSteps
		if n <= 0 {
			n = steps
		}
		return fmt.Sprintf("The %s was not finished after %d steps. Raise the steps for %s under Settings, then retry.", what, n, setting), false
	case jobapi.ErrorBudget:
		if j.Limits.RequestCeiling > 0 && j.LLMRequests >= j.Limits.RequestCeiling {
			return fmt.Sprintf("The job reached its safety ceiling of %d LLM requests%s. "+
				"This usually means requests kept failing or the model went in circles.", j.Limits.RequestCeiling, afterSteps(steps)), false
		}
		ceiling := "its safety ceiling"
		if j.Limits.TokenCeiling > 0 {
			ceiling += " of " + humanTokens(j.Limits.TokenCeiling) + " tokens"
		}
		return fmt.Sprintf("The job reached %s%s. This usually means the model went in circles; "+
			"if the task really needs more, raise the token ceiling under Settings, then retry.", ceiling, afterSteps(steps)), false
	case jobapi.ErrorRequest:
		return "The LLM endpoint rejected a request as invalid. The job's events have the details.", false
	case jobapi.ErrorModel:
		return fmt.Sprintf("The LLM endpoint does not serve the model %q. Pick another model for the endpoint or the repository.", j.Model), false
	case jobapi.ErrorContext:
		return "The prompt did not fit the model's context window, even after dropping old tool output.", false
	case jobapi.ErrorTransient:
		return "The LLM endpoint kept failing (network trouble or overload).", true
	case jobapi.ErrorWorkspace:
		return "The job container could not prepare the repository checkout.", true
	case jobapi.ErrorInvalidResult:
		return "The model did not produce a result that matches the feature's schema.", false
	default:
		return fmt.Sprintf("The model did not finish the task (%s).", strings.ReplaceAll(j.Outcome, "_", " ")), false
	}
}

// runnerSteps reads the steps the agent made from the runner's
// transcript, 0 when there is none.
func runnerSteps(raw json.RawMessage) int {
	var t jobapi.Transcript
	if len(raw) == 0 || json.Unmarshal(raw, &t) != nil {
		return 0
	}
	return t.Steps
}

func afterSteps(steps int) string {
	if steps <= 0 {
		return ""
	}
	return fmt.Sprintf(" after %d steps", steps)
}

// humanTokens renders a token count the way the jobs page does: 5.8M,
// 706.8K, 950.
func humanTokens(n int64) string {
	switch {
	case n >= 999_950:
		// From here on the K form would round up to 1000K.
		return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1e6), ".0") + "M"
	case n >= 1_000:
		return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1e3), ".0") + "K"
	default:
		return fmt.Sprint(n)
	}
}

// stepPublishing ends a job left in publishing, a state only the fixed
// features' jobs had: the import of the features cancels them before the
// job loop starts, so this only meets a row written by an older server
// afterwards.
func (m *Manager) stepPublishing(ctx context.Context, j Job) {
	m.setState(ctx, j, StateCancelled, `error = ?`, "The result was waiting to be published by a feature this server no longer has.")
}

// ValidateResult checks result against schema the way a posted result is
// checked, for owners that read a job's result after it was accepted.
func (m *Manager) ValidateResult(schema, result json.RawMessage) error {
	return m.validateResult(schema, result)
}

// validateResult checks a result against a schema. Schemas are compiled
// once and kept on the Manager by their content, since the jobs of one
// kit share theirs and an owner may hand out schemas of its own.
func (m *Manager) validateResult(schema, result json.RawMessage) error {
	if len(result) == 0 {
		return errors.New("there is no result")
	}
	sum := sha256.Sum256(schema)
	key := string(sum[:])
	c, _ := m.schemas.Load(key)
	s, ok := c.(*agent.Schema)
	if !ok {
		var err error
		if s, err = agent.CompileSchema(schema); err != nil {
			return err
		}
		m.schemas.Store(key, s)
	}
	if err := s.Validate(result); err != nil {
		if ve, ok := errors.AsType[*agent.ValidationError](err); ok {
			p := ve.Problems
			if len(p) > 5 {
				p = append(p[:5:5], fmt.Sprintf("and %d more", len(ve.Problems)-5))
			}
			return errors.New(strings.Join(p, "; "))
		}
		return err
	}
	return nil
}
