package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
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

// afterResult routes a delivered result: a completed one goes to
// publishing, an incomplete one fails or retries by its error kind. The
// container has done its work either way, so its service goes now.
func (m *Manager) afterResult(ctx context.Context, j Job) {
	if j.Outcome == jobapi.StatusCompleted || len(j.Result) > 0 {
		if m.setState(ctx, j, StatePublishing, `next_attempt_at = NULL`) {
			m.deleteService(ctx, j)
		}
		return
	}
	reason, retry := incompleteReason(j)
	m.failure(ctx, j, reason, retry)
}

// incompleteReason explains a run that ended without a result. Only
// transient endpoint trouble and a failed checkout are worth another
// attempt; a bad key, an empty quota, a limit of the job, a refused
// request or a model that cannot produce the result would fail the same
// way again. A limit is named with its value and what to change.
func incompleteReason(j Job) (string, bool) {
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
		what, where := featureWords(j.Feature)
		return fmt.Sprintf("The %s was not finished after %d steps. Raise the steps for %s under Settings, then retry.", what, n, where), false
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

// featureWords names a feature's job and the Settings entry of its steps
// for the steps sentence.
func featureWords(feature string) (job, settings string) {
	switch feature {
	case features.PRReview:
		return "review", "pull request reviews"
	case features.IssueTriage:
		return "triage", "issue triage"
	case features.BugEnrichment:
		return "bug enrichment", "bug enrichment"
	default:
		return "job", feature
	}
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

// stepPublishing validates the result once more and hands it to the
// feature's Publish. Forge trouble backs off and retries a few times; a
// result that does not validate, or a refusal, fails the job.
func (m *Manager) stepPublishing(ctx context.Context, j Job) {
	if !j.NextAttemptAt.IsZero() && m.now().Before(j.NextAttemptAt) {
		return
	}
	// The tick read j before this step; a cancel since then must win over
	// a publish nobody has started yet.
	if !m.stillPublishing(ctx, j) {
		return
	}
	f, ok := m.o.Features.Lookup(j.Feature)
	if !ok {
		m.setState(ctx, j, StateFailed, `error = ?`, fmt.Sprintf("The feature %q is not available on this server.", j.Feature))
		return
	}
	if err := m.validateResult(j.Feature, f.ResultSchema(), j.Result); err != nil {
		m.setState(ctx, j, StateFailed, `error = ?`, "The result does not match the feature's schema: "+err.Error())
		return
	}
	repo, err := m.o.Repos.GetRepository(ctx, j.RepositoryID)
	if err != nil {
		m.log.Warn("jobs: repository of publishing job unreadable", "job", j.ID, "err", err)
		return
	}
	mode, opts, err := m.o.Features.Setting(ctx, m.o.DB, repo.ID, j.Feature)
	if err != nil {
		return
	}
	if j.DryRun {
		mode = j.Mode
	} else if mode == features.ModeOff {
		m.setState(ctx, j, StateCancelled, `error = ?`, "The feature was turned off for this repository before the result was published; nothing was posted.")
		return
	}
	fg, err := m.o.Forges.ForConnection(ctx, repo.ConnectionID)
	if err != nil {
		m.publishRetry(ctx, j, "The forge connection could not be used.", err)
		return
	}
	fj, err := m.featureJob(ctx, j, mode, opts)
	if err != nil {
		return
	}
	if fj.Changes, err = jobChanges(ctx, m.o.DB, j.ID); err != nil {
		m.log.Warn("jobs: cannot read the job's changes; will try again", "job", j.ID, "err", err)
		return
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	preview, err := f.Publish(pctx, fg, repo, fj, j.Result, j.DryRun)
	m.o.Forges.Observe(repo.ConnectionID, err)
	if err != nil {
		var skip *features.SkipError
		var perm *features.PermanentError
		switch {
		case errors.As(err, &skip):
			m.setState(ctx, j, StateCancelled, `error = ?`, skip.Reason)
		case errors.As(err, &perm), forgePermanent(err):
			m.log.Warn("jobs: publishing refused", "job", j.ID, "err", err)
			m.setState(ctx, j, StateFailed, `error = ?`, publishMessage(err))
		default:
			m.publishRetry(ctx, j, publishMessage(err), err)
		}
		return
	}
	raw, err := json.Marshal(preview)
	if err != nil {
		return
	}
	// Follow-ups are queued before the job is marked done: if queueing
	// fails, the publish is retried, and both Publish (upserts) and
	// Enqueue (dedupe key) are safe to repeat.
	if !j.DryRun {
		// A cancel that came while Publish ran cannot take back what was
		// posted, but it does stop the follow-ups.
		if !m.stillPublishing(ctx, j) {
			m.note(ctx, j.ID, "The job was cancelled while its result was being published; no follow-up jobs were queued.")
			return
		}
		if err := m.queueFollowUps(ctx, j, fg, repo, preview.FollowUps); err != nil {
			m.publishRetry(ctx, j, "The follow-up jobs could not be queued.", err)
			return
		}
	}
	published := ""
	if !j.DryRun && preview.Posted {
		published = string(mode)
	}
	if m.setState(ctx, j, StateDone, `preview = ?, error = '', published_mode = ?`, string(raw), published) {
		what := "Published."
		switch {
		case j.DryRun:
			what = "Dry run: rendered the preview, nothing was posted."
		case preview.AlreadyPosted:
			what = "The forge already had this result; nothing new was posted."
		case !preview.Posted:
			// A triage told not to comment that had no change to make.
			what = "Done; nothing needed changing on the forge."
		}
		m.note(ctx, j.ID, what)
	}
}

// stillPublishing claims the job for a publish step in a guarded update
// and reports whether it is still in publishing.
func (m *Manager) stillPublishing(ctx context.Context, j Job) bool {
	res, err := m.o.DB.ExecContext(ctx, `UPDATE jobs SET updated_at = ? WHERE id = ? AND state = 'publishing'`,
		store.Millis(m.now()), j.ID)
	if err != nil {
		m.log.Warn("jobs: cannot claim the job for publishing", "job", j.ID, "err", err)
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

func (m *Manager) publishRetry(ctx context.Context, j Job, reason string, cause error) {
	m.log.Warn("jobs: publishing failed", "job", j.ID, "err", cause)
	tries := j.PublishAttempts + 1
	if tries >= DefaultMaxPublishTries {
		m.setState(ctx, j, StateFailed, `error = ?, publish_attempts = ?`, reason+" Gave up after several attempts.", tries)
		return
	}
	wait := m.o.RetryBackoff << (tries - 1)
	if rl, ok := forge.AsRateLimit(cause); ok && rl.RetryAt.After(m.now()) {
		wait = max(wait, rl.RetryAt.Sub(m.now()))
	}
	_, err := m.o.DB.ExecContext(ctx, `UPDATE jobs SET publish_attempts = ?, next_attempt_at = ?, error = ?, updated_at = ?
		WHERE id = ? AND state = 'publishing'`, tries, store.Millis(m.now().Add(wait)), reason+" Retrying.", store.Millis(m.now()), j.ID)
	if err != nil {
		m.log.Warn("jobs: cannot record publish retry", "job", j.ID, "err", err)
	}
}

// featureJob builds the feature's view of a job.
func (m *Manager) featureJob(ctx context.Context, j Job, mode features.Mode, opts json.RawMessage) (features.Job, error) {
	fj := features.Job{ID: j.ID, Feature: j.Feature, Mode: mode, Options: opts, Subject: j.Subject(),
		HeadSHA: j.HeadSHA, DryRun: j.DryRun, ParentJobID: j.ParentJobID, Phase: j.Phase}
	if len(j.Event) > 2 {
		_ = json.Unmarshal(j.Event, &fj.Event)
	}
	fj.Runner = runnerReport(j.Transcript)
	prev, err := previousRun(ctx, m.o.DB, j.RepositoryID, j.Feature, j.Number, j.ID)
	if err != nil {
		return fj, err
	}
	fj.Previous = prev
	return fj, nil
}

// runnerReport reads what the runner reported in its transcript. A
// transcript that does not parse reports nothing, which publishers treat
// as "no command ran".
func runnerReport(raw json.RawMessage) features.RunnerReport {
	var t jobapi.Transcript
	if len(raw) == 0 || json.Unmarshal(raw, &t) != nil {
		return features.RunnerReport{}
	}
	r := features.RunnerReport{RunTool: t.RunTool, ChangedFiles: t.ChangedFiles}
	for _, c := range t.Calls {
		if c.Tool == "run" {
			r.RunCalls++
		}
	}
	return r
}

// validateResult checks a result against the feature's schema. A
// feature's schema is fixed for the life of the registry, so it is
// compiled once per feature id and kept on the Manager.
func (m *Manager) validateResult(feature string, schema, result json.RawMessage) error {
	if len(result) == 0 {
		return errors.New("there is no result")
	}
	c, _ := m.schemas.Load(feature)
	s, ok := c.(*agent.Schema)
	if !ok {
		var err error
		if s, err = agent.CompileSchema(schema); err != nil {
			return err
		}
		m.schemas.Store(feature, s)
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

// forgePermanent reports forge answers a retry cannot change.
func forgePermanent(err error) bool {
	return errors.Is(err, forge.ErrNotFound) || errors.Is(err, forge.ErrForbidden) ||
		errors.Is(err, forge.ErrUnauthorized) || errors.Is(err, forge.ErrInvalid) || errors.Is(err, forge.ErrNotInstalled)
}

// publishMessage turns a publish failure into plain language. The forge
// error itself is only logged: it can quote request URLs.
func publishMessage(err error) string {
	var perm *features.PermanentError
	_, limited := forge.AsRateLimit(err)
	switch {
	case limited:
		return "The forge asked to slow down while publishing."
	case errors.Is(err, forge.ErrNotFound):
		return "The issue or pull request could not be found on the forge any more."
	case errors.Is(err, forge.ErrForbidden), errors.Is(err, forge.ErrUnauthorized), errors.Is(err, forge.ErrNotInstalled):
		return "The forge refused the write: the connection lacks a permission or is not installed on the repository."
	case errors.Is(err, forge.ErrInvalid):
		return "The forge refused the result as invalid."
	case errors.As(err, &perm):
		return "Publishing failed: " + perm.Error()
	default:
		return "The forge could not be reached while publishing."
	}
}

// queueFollowUps enqueues the follow-ups a published result asked for.
// They go through Enqueue like any automatic trigger, so the dedupe key
// collapses them with the target feature's own trigger for the same
// situation. Three rules keep chains finite: a job that is itself a
// follow-up queues nothing, a feature cannot follow up on itself, and a
// target that is off, unknown or not built is skipped.
func (m *Manager) queueFollowUps(ctx context.Context, j Job, fg forge.Forge, repo forge.Repository, fus []features.FollowUp) error {
	if len(fus) == 0 {
		return nil
	}
	if j.ParentJobID != "" {
		m.note(ctx, j.ID, "This job is a follow-up itself, so its follow-ups were not queued.")
		return nil
	}
	for _, fu := range fus {
		if fu.Feature == j.Feature || !m.o.Features.Implemented(fu.Feature) || strings.TrimSpace(fu.Key) == "" {
			continue
		}
		mode, _, err := m.o.Features.Setting(ctx, m.o.DB, repo.ID, fu.Feature)
		if err != nil {
			return err
		}
		if mode == features.ModeOff {
			continue
		}
		t := features.Trigger{Subject: j.Subject(), Key: fu.Key, Title: j.SubjectTitle, URL: j.SubjectURL}
		child, created, err := m.Enqueue(ctx, Enqueue{Repo: repo, Kind: fg.Kind(), Feature: fu.Feature, Trigger: t,
			Mode: mode, ParentJobID: j.ID})
		if err != nil {
			return err
		}
		if created {
			m.log.InfoContext(ctx, "follow-up job queued", "job", child.ID, "parent", j.ID, "feature", fu.Feature)
			m.note(ctx, j.ID, fmt.Sprintf("Queued a %s job (%s): %s", fu.Feature, child.ID, fu.Reason))
		}
	}
	return nil
}
