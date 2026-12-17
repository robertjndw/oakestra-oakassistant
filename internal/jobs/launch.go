package jobs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// ServiceName is the deterministic Oakestra name of a job's service for
// one attempt. Each attempt gets its own name, so the service of a failed
// attempt that is still being deleted never collides with the next one.
func ServiceName(jobID string, attempt int) string {
	return oakestra.HashedName(ServicePrefix, jobID+"#"+strconv.Itoa(attempt), 16)
}

// newToken returns a fresh job token and its stored hash.
func newToken() (token, hash string) {
	var b [32]byte
	_, _ = rand.Read(b[:])
	token = "oasjob_" + base64.RawURLEncoding.EncodeToString(b[:])
	return token, hashToken(token)
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// stepQueued claims a queued job: it deletes the previous attempt's
// service if one is left, resolves the LLM endpoint and moves the job to
// launching with the next attempt's service name. A job without limits
// (its first launch, or after a manual retry) gets them now; an automatic
// retry keeps the ones it had. It reports whether the job now counts
// against the concurrency caps.
func (m *Manager) stepQueued(ctx context.Context, j Job, rt runtime) bool {
	if !j.NextAttemptAt.IsZero() && m.now().Before(j.NextAttemptAt) {
		return false
	}
	if j.ServiceName != "" && !j.ServiceDeleted && !m.deleteService(ctx, j) {
		return false
	}
	if strings.TrimSpace(m.o.PublicURL) == "" {
		m.setState(ctx, j, StateFailed, `error = ?`,
			"OAS_PUBLIC_URL is not set, so a job container could not reach the server. Set it to the address worker nodes use for the public listener, restart the server and retry the job.")
		return false
	}
	repo, err := m.jobRepository(ctx, j)
	if err != nil {
		m.log.Warn("jobs: repository of queued job unreadable", "job", j.ID, "err", err)
		return false
	}
	res, err := m.o.LLM.Resolve(ctx, repo.LLMEndpointID, repo.Model, j.Feature)
	if err != nil {
		if errors.Is(err, llm.ErrNoEndpoint) {
			m.setState(ctx, j, StateFailed, `error = ?`, noEndpoint(j))
			return false
		}
		m.log.Warn("jobs: cannot resolve LLM endpoint; will try again", "job", j.ID, "err", err)
		return false
	}
	decisionModel, decisionEndpoint := m.resolveDecision(ctx, j)
	limits := j.Limits
	if !limits.Set() {
		cfg := res.Config
		cfg.Model = res.Model
		facts := m.modelFacts(ctx, cfg)
		limits = jobLimits(j.Feature, j.Phase, rt.limits, facts.tokens, facts.reasoning)
	}
	// The files of an earlier attempt must never be published as this
	// one's, and nothing can upload while the job is queued, so they go
	// before the launch or the launch waits.
	if _, err := m.o.DB.ExecContext(ctx, `DELETE FROM job_changes WHERE job_id = ?`, j.ID); err != nil {
		m.log.Warn("jobs: cannot delete the last attempt's changes; will try again", "job", j.ID, "err", err)
		return false
	}
	attempt := j.Attempt + 1
	name := ServiceName(j.ID, attempt)
	now := store.Millis(m.now())
	return m.setState(ctx, j, StateLaunching, `attempt = ?, service_name = ?, service_id = '', service_deleted = 0,
		deployed_at = NULL, token_hash = '', bootstrap_hash = '', next_attempt_at = NULL, llm_endpoint_id = ?, model = ?,
		decision_model = ?, decision_endpoint_id = ?, limits = ?, started_at = COALESCE(started_at, ?), error = ''`,
		attempt, name, res.EndpointID, res.Model, decisionModel, decisionEndpoint, encodeLimits(limits), now)
}

// noDecisionModel is the job event when a feature that can use a decision
// model gets none.
const noDecisionModel = "No decision model is available; the language model decides."

// resolveDecision picks the decision model of a job whose feature can use
// one. Not having one is never a reason to hold a job back: the language
// model decides instead, and the event says so.
func (m *Manager) resolveDecision(ctx context.Context, j Job) (model, endpointID string) {
	kit, ok := featurekit.Lookup(j.Feature)
	if !ok {
		return "", ""
	}
	if _, ok := kit.(featurekit.Decider); !ok {
		return "", ""
	}
	dr, ok := m.o.LLM.(DecisionResolver)
	if !ok {
		return "", ""
	}
	target, err := dr.ResolveDecision(ctx)
	if err != nil {
		m.log.Warn("jobs: cannot resolve the decision model; the language model decides", "job", j.ID, "err", err)
	}
	if err != nil || target == nil {
		// Said once per job, and again only when a retry loses the model an
		// earlier attempt had.
		if j.Attempt == 0 || j.DecisionModel != "" {
			m.note(ctx, j.ID, noDecisionModel)
		}
		return "", ""
	}
	return target.Model, target.EndpointID
}

// stepLaunching creates (or adopts) the service, deploys its instance and
// watches it until the runner shows up or Oakestra reports it running.
func (m *Manager) stepLaunching(ctx context.Context, j Job, rt runtime) {
	if m.now().Sub(j.StateSince) > rt.launchTimeout {
		m.failure(ctx, j, fmt.Sprintf("Oakestra did not start the job container within %s.", rt.launchTimeout), true)
		return
	}
	if j.ServiceID == "" {
		id, err := m.createOrAdopt(ctx, j, rt)
		if err != nil {
			m.launchError(ctx, j, err)
			return
		}
		j.ServiceID = id
	}
	svc, err := m.o.Oakestra.GetService(ctx, j.ServiceID)
	if errors.Is(err, oakestra.ErrNotFound) {
		m.failure(ctx, j, "The job service disappeared from Oakestra before it started.", true)
		return
	}
	if err != nil {
		m.log.Warn("jobs: cannot read job service; will try again", "job", j.ID, "err", err)
		return
	}
	if j.DeployedAt.IsZero() {
		if len(svc.InstanceList) == 0 {
			if err := m.o.Oakestra.DeployInstance(ctx, j.ServiceID); err != nil {
				m.launchError(ctx, j, err)
				return
			}
		}
		_, err := m.o.DB.ExecContext(ctx, `UPDATE jobs SET deployed_at = ?, updated_at = ? WHERE id = ? AND state = 'launching'`,
			store.Millis(m.now()), store.Millis(m.now()), j.ID)
		if err != nil {
			m.log.Warn("jobs: cannot record deployment", "job", j.ID, "err", err)
		}
		if svc, err = m.o.Oakestra.GetService(ctx, j.ServiceID); err != nil {
			return
		}
	}
	status, detail := svc.CurrentStatus()
	switch {
	case oakestra.Terminal(status):
		// The container ended before the next tick saw it running; the
		// running step decides what that means.
		if m.setState(ctx, j, StateRunning, "") {
			j.State = StateRunning
			j.StateSince = m.now()
			m.stepRunning(ctx, j, rt)
		}
	case status == oakestra.StatusRunning:
		m.setState(ctx, j, StateRunning, "")
	case schedulingFailed(status):
		m.failure(ctx, j, fmt.Sprintf("Oakestra could not place the job container (%s%s).", status, detailSuffix(detail)), true)
	}
}

// createOrAdopt returns the id of the service named j.ServiceName: one a
// server that crashed after creating it left behind, or a new one. A new
// service gets a new token whose hash is stored before the service exists,
// so a crash right after CreateService leaves a service whose token works.
func (m *Manager) createOrAdopt(ctx context.Context, j Job, rt runtime) (string, error) {
	svc, found, err := m.findService(ctx, j.ServiceName)
	if err != nil {
		return "", err
	}
	if found {
		m.log.Info("adopted job service", "job", j.ID, "service", j.ServiceName, "id", svc.ID)
		m.note(ctx, j.ID, "Adopted the job service created before a server restart.")
		return svc.ID, m.recordServiceID(ctx, j, svc.ID)
	}
	repo, err := m.jobRepository(ctx, j)
	if err != nil {
		return "", err
	}
	token, hash := newToken()
	res, err := m.o.DB.ExecContext(ctx, `UPDATE jobs SET token_hash = ?, bootstrap_hash = '', updated_at = ?
		WHERE id = ? AND state = 'launching' AND service_id = ''`,
		hash, store.Millis(m.now()), j.ID)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", errors.New("job changed while launching")
	}
	image := rt.runnerImage
	if o := rt.imageOverrides[repo.Repo.FullName()]; o != "" && repo.ID != "" {
		image = o
	}
	ms, err := oakestra.BuildJobService(oakestra.JobSpec{
		Name: j.ServiceName, Namespace: m.o.AppNS, Image: image, Command: m.o.RunnerCommand,
		Env: map[string]string{
			jobapi.EnvPublicURL: m.o.PublicURL,
			jobapi.EnvJobID:     j.ID,
			jobapi.EnvJobToken:  token,
		},
		MemoryMB: rt.memoryMB, Cluster: repo.PlacementCluster, Node: repo.PlacementNode,
	})
	if err != nil {
		return "", &permanent{msg: "The job service definition is invalid: check the runner image and placement settings of the repository."}
	}
	appID, err := m.appID(ctx)
	if err != nil {
		return "", err
	}
	id, err := m.o.Oakestra.CreateService(ctx, appID, ms)
	if errors.Is(err, oakestra.ErrNotFound) {
		// The application was deleted behind our back; look it up again.
		_ = store.DeleteSetting(ctx, m.o.DB, store.SettingOakestraAppID)
	}
	if err != nil {
		return "", err
	}
	m.log.Info("job service created", "job", j.ID, "service", j.ServiceName, "id", id)
	return id, m.recordServiceID(ctx, j, id)
}

func (m *Manager) recordServiceID(ctx context.Context, j Job, id string) error {
	_, err := m.o.DB.ExecContext(ctx, `UPDATE jobs SET service_id = ?, updated_at = ? WHERE id = ? AND service_name = ?`,
		id, store.Millis(m.now()), j.ID, j.ServiceName)
	return err
}

func (m *Manager) findService(ctx context.Context, name string) (oakestra.Service, bool, error) {
	appID, err := m.appID(ctx)
	if err != nil {
		return oakestra.Service{}, false, err
	}
	svcs, err := m.o.Oakestra.ListServices(ctx, appID)
	if err != nil {
		return oakestra.Service{}, false, err
	}
	for _, s := range svcs {
		if s.MicroserviceName == name {
			return s, true, nil
		}
	}
	return oakestra.Service{}, false, nil
}

// appID returns the application's id, cached in the settings table.
func (m *Manager) appID(ctx context.Context) (string, error) {
	if id, ok, err := store.GetSettingAs[string](ctx, m.o.DB, store.SettingOakestraAppID); err == nil && ok && id != "" {
		return id, nil
	}
	app, err := oakestra.NewApplication(m.o.AppName, m.o.AppNS, "OakAssistant job services")
	if err != nil {
		return "", err
	}
	info, err := oakestra.EnsureApplication(ctx, m.o.Oakestra, app)
	if err != nil {
		return "", err
	}
	if err := store.PutSetting(ctx, m.o.DB, store.SettingOakestraAppID, info.ApplicationID); err != nil {
		return "", err
	}
	return info.ApplicationID, nil
}

type permanent struct{ msg string }

func (e *permanent) Error() string { return e.msg }

// launchError decides what a failed Oakestra call while launching means.
// Network trouble and a busy system manager just wait for the next tick;
// a refusal fails the attempt.
func (m *Manager) launchError(ctx context.Context, j Job, err error) {
	if p, ok := errors.AsType[*permanent](err); ok {
		m.failure(ctx, j, p.msg, false)
		return
	}
	m.log.Warn("jobs: launching failed", "job", j.ID, "err", err)
	switch {
	case errors.Is(err, oakestra.ErrUnauthorized), errors.Is(err, oakestra.ErrForbidden):
		m.failure(ctx, j, "Oakestra rejected the addon's account (OAS_OAKESTRA_USER). Check the credentials and retry the job.", false)
	case errors.Is(err, oakestra.ErrInvalid), errors.Is(err, oakestra.ErrConflict):
		m.failure(ctx, j, "Oakestra refused to create the job service. Check the runner image and the repository's placement settings.", true)
	default:
		// Unreachable or answering 5xx: stay in launching; the launch
		// timeout bounds how long that can go on.
	}
}

func schedulingFailed(status string) bool {
	switch status {
	case oakestra.StatusNoWorkerCapacity, oakestra.StatusNoQualifiedWorkerFound, oakestra.StatusNoNodeFound,
		oakestra.StatusTargetClusterNotFound, oakestra.StatusTargetClusterNotActive, oakestra.StatusTargetClusterNoCap,
		oakestra.StatusNoActiveClusterWithCap:
		return true
	default:
		return false
	}
}

func detailSuffix(d string) string {
	d = strings.TrimSpace(d)
	if d == "" {
		return ""
	}
	return ": " + truncate(d, 200)
}

// jobRepository is the repository a job belongs to, the zero repository
// for a job of a run without one: such a job takes the default LLM
// endpoint and model, the default runner image and no placement.
func (m *Manager) jobRepository(ctx context.Context, j Job) (forge.Repository, error) {
	if j.RepositoryID == "" {
		return forge.Repository{}, nil
	}
	return m.o.Repos.GetRepository(ctx, j.RepositoryID)
}

func noEndpoint(j Job) string {
	if j.RepositoryID == "" {
		return "No default LLM endpoint is configured. Add one under LLM endpoints and retry the job."
	}
	return "No LLM endpoint is configured for this repository. Add one under LLM endpoints (or pick one on the repository) and retry the job."
}
