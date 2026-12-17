package jobs

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Handler serves the job API for runner containers under
// jobapi.PathPrefix. Mount it on the public listener. GET spec takes the
// start token from the service definition, once, and answers with a
// session token; every other route takes only that session token. Both
// are valid only while the job is launching or running and until its
// result was accepted.
func (m *Manager) Handler() http.Handler {
	mux := http.NewServeMux()
	p := jobapi.PathPrefix + "{id}"
	mux.HandleFunc("GET "+p+jobapi.RouteSpec, m.authedStart(m.serveSpec))
	mux.HandleFunc("POST "+p+jobapi.RouteResult, m.authed(m.serveResult))
	mux.HandleFunc("POST "+p+jobapi.RouteEvents, m.authed(m.serveEvent))
	mux.HandleFunc("POST "+p+jobapi.RouteChanges, m.authed(m.serveChanges))
	mux.HandleFunc("POST "+p+jobapi.RouteLLM+"/chat/completions", m.authed(m.proxyChat))
	mux.HandleFunc("GET "+p+jobapi.RouteLLM+"/models", m.authed(m.proxyModels))
	mux.HandleFunc("POST "+p+jobapi.RouteDecide, m.authed(m.proxyDecide))
	mux.HandleFunc(jobapi.PathPrefix, func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteError(w, r, httpx.NotFound("no route %s %s", r.Method, r.URL.Path))
	})
	return mux
}

type jobHandler func(w http.ResponseWriter, r *http.Request, j Job)

// errBadToken is the one answer for every token problem, so a caller
// cannot tell an unknown job from a wrong or expired token.
var errBadToken = httpx.Unauthorized("invalid or expired job token")

// tokenReuseMessage is the job's error and event when the start token is
// presented a second time.
const tokenReuseMessage = "The job's start token was used twice; the job was stopped as a precaution. " +
	"Someone who can read the job's Oakestra service definition may have tried to act as the runner. Retry the job to run it again."

// lookup reads the job of the request and the hash of its bearer token.
// ok is false when it already answered.
func (m *Manager) lookup(w http.ResponseWriter, r *http.Request) (j Job, got string, ok bool) {
	tok, ok := httpx.BearerToken(r)
	if !ok {
		httpx.WriteError(w, r, errBadToken)
		return Job{}, "", false
	}
	got = hashToken(tok)
	j, err := getJob(r.Context(), m.o.DB, r.PathValue("id"))
	if errors.Is(err, ErrNotFound) {
		httpx.WriteError(w, r, errBadToken)
		return Job{}, "", false
	}
	if err != nil {
		httpx.WriteError(w, r, err)
		return Job{}, "", false
	}
	return j, got, true
}

func tokenIs(got, stored string) bool {
	return stored != "" && subtle.ConstantTimeCompare([]byte(got), []byte(stored)) == 1
}

// authed admits the session token handed out by GET spec.
func (m *Manager) authed(h jobHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		j, got, ok := m.lookup(w, r)
		if !ok {
			return
		}
		// Before the exchange token_hash is the start token's, which must
		// not reach anything but GET spec.
		if j.BootstrapHash == "" || !tokenIs(got, j.TokenHash) || (j.State != StateLaunching && j.State != StateRunning) {
			httpx.WriteError(w, r, errBadToken)
			return
		}
		h(w, r, j)
	}
}

// authedStart admits the start token once and swaps it for a session
// token in one guarded update, so of two concurrent callers only one gets
// a session. A second use of the start token stops the job: either the
// runner or whoever else read the service definition holds a session it
// should not, and neither the result nor the runner report can be trusted.
func (m *Manager) authedStart(h func(w http.ResponseWriter, r *http.Request, j Job, session string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		j, got, ok := m.lookup(w, r)
		if !ok {
			return
		}
		live := j.State == StateLaunching || j.State == StateRunning || j.State == StatePublishing
		if live && tokenIs(got, j.BootstrapHash) {
			m.startTokenReused(r.Context(), j)
			httpx.WriteError(w, r, httpx.Conflict("the job's start token was used already; the job was stopped"))
			return
		}
		if j.BootstrapHash != "" || !tokenIs(got, j.TokenHash) || (j.State != StateLaunching && j.State != StateRunning) {
			httpx.WriteError(w, r, errBadToken)
			return
		}
		session, hash := newToken()
		res, err := m.o.DB.ExecContext(r.Context(), `UPDATE jobs SET token_hash = ?, bootstrap_hash = token_hash, updated_at = ?
			WHERE id = ? AND token_hash = ? AND bootstrap_hash = '' AND state IN ('launching', 'running')`,
			hash, store.Millis(m.now()), j.ID, got)
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			// Someone else swapped it between our read and this update.
			m.startTokenReused(r.Context(), j)
			httpx.WriteError(w, r, httpx.Conflict("the job's start token was used already; the job was stopped"))
			return
		}
		j.TokenHash, j.BootstrapHash = hash, got
		h(w, r, j, session)
	}
}

// startTokenReused fails the job for good. It is not retried: a retry
// would launch a new service whose definition the same reader can see.
func (m *Manager) startTokenReused(ctx context.Context, j Job) {
	m.log.WarnContext(ctx, "jobs: start token used twice; stopping the job", "job", j.ID)
	now := store.Millis(m.now())
	n, err := m.execEnding(ctx, j.ID, StateFailed, `UPDATE jobs SET state = 'failed', error = ?, error_kind = ?, token_hash = '',
		finished_at = ?, state_since = ?, updated_at = ?
		WHERE id = ? AND state IN ('launching', 'running', 'publishing')`,
		tokenReuseMessage, jobapi.ErrorAuth, now, now, now, j.ID)
	if err != nil {
		m.log.WarnContext(ctx, "jobs: cannot stop the job", "job", j.ID, "err", err)
		return
	}
	if n == 1 {
		m.note(ctx, j.ID, tokenReuseMessage)
		m.wake()
	}
}

func (m *Manager) serveSpec(w http.ResponseWriter, r *http.Request, j Job, session string) {
	ctx := r.Context()
	spec, checkoutID, err := m.buildSpec(ctx, j, r.Header.Get(jobapi.HeaderCapabilities))
	if old, ok := errors.AsType[*oldRunnerError](err); ok {
		msg := old.sentence()
		m.setState(ctx, j, StateFailed, `error = ?`, msg)
		httpx.WriteError(w, r, httpx.InvalidState("the job failed: %s", msg))
		return
	}
	if err != nil {
		if skip, ok := errors.AsType[*SkipError](err); ok {
			m.setState(ctx, j, StateCancelled, `error = ?`, skip.Reason)
			httpx.WriteError(w, r, httpx.InvalidState("the job was cancelled: %s", skip.Reason))
			return
		}
		m.log.WarnContext(ctx, "jobs: cannot build job spec", "job", j.ID, "err", err)
		m.note(ctx, j.ID, "Preparing the job spec failed; the runner will exit and the job is retried.")
		httpx.WriteError(w, r, httpx.Unavailable("the job spec could not be prepared; try again later"))
		return
	}
	// The repository the clone token is for is recorded before the token
	// leaves the server: a change set can only come after this answer, and
	// whoever commits it goes by this record, never by the runner's word.
	res, err := m.o.DB.ExecContext(ctx, `UPDATE jobs SET checkout_repository_id = ?, updated_at = ?
		WHERE id = ? AND state IN ('launching', 'running')`, checkoutID, store.Millis(m.now()), j.ID)
	if err == nil {
		if n, _ := res.RowsAffected(); n == 0 {
			err = errors.New("the job is no longer launching or running")
		}
	}
	if err != nil {
		m.log.WarnContext(ctx, "jobs: cannot record the checked-out repository", "job", j.ID, "err", err)
		httpx.WriteError(w, r, httpx.Unavailable("the job spec could not be prepared; try again later"))
		return
	}
	if j.State == StateLaunching {
		m.setState(ctx, j, StateRunning, "")
	}
	spec.SessionToken = session
	httpx.WriteJSON(w, http.StatusOK, spec)
}

// runMemoryMB is the memory the run tool's commands may use out of the
// job's memory setting. Oakestra gives the container no cgroup limit, so
// the setting is only a promise to the scheduler; the runner's watchdog
// enforces this share of it. The rest is headroom for what is not the
// command's: the runner process and its agent loop, the git checkout and
// the kernel's page cache of the sandbox's files, so a command that stays
// within the cap leaves the job within its setting. On tiny settings a
// fixed headroom would leave nothing, so at least half is kept.
func runMemoryMB(jobMB int) int {
	const headroomMB = 256
	return max(jobMB/2, jobMB-headroomMB)
}

// maxRunCommand caps one run command of a reproduction job.
const maxRunCommand = 10 * time.Minute

// buildSpec assembles the runner's spec: the owner's prepared inputs, a
// freshly minted read-only clone token for the repository it checks out,
// the resolved model and the limits. checkoutID is the id of that
// repository.
func (m *Manager) buildSpec(ctx context.Context, j Job, capabilities string) (spec jobapi.Spec, checkoutID string, err error) {
	spec, checkout, err := m.buildSpecFor(ctx, j, capabilities)
	return spec, checkout.ID, err
}

// oldRunnerError: the job needs a capability its runner did not announce.
// The job fails rather than run the agent wrongly.
type oldRunnerError struct{ capability string }

func (e *oldRunnerError) Error() string {
	return "jobs: the runner lacks the capability " + e.capability
}

// runnerNeeds names what a runner without each capability cannot run, for
// the job's error.
var runnerNeeds = map[string]string{
	jobapi.CapabilityWorkspaceNone: "an agent without a workspace",
	jobapi.CapabilityCustomPrompt:  "a step whose prompt was changed",
}

// sentence is the job error: the reason the runner image is refused and
// what fixes it.
func (e *oldRunnerError) sentence() string {
	what, ok := runnerNeeds[e.capability]
	if !ok {
		what = "this job"
	}
	return "The runner image is older than this server and cannot run " + what +
		". Update the runner image (setting runner_image) and retry the job."
}

// checkNeeds refuses a runner that lacks a capability the job needs.
func checkNeeds(prep Prepared, capabilities string) error {
	needs := prep.Needs
	if prep.Workspace == jobapi.WorkspaceNone {
		needs = append([]string{jobapi.CapabilityWorkspaceNone}, needs...)
	}
	for _, c := range needs {
		if !jobapi.HasCapability(capabilities, c) {
			return &oldRunnerError{capability: c}
		}
	}
	return nil
}

func (m *Manager) buildSpecFor(ctx context.Context, j Job, capabilities string) (jobapi.Spec, forge.Repository, error) {
	o, ok := m.owner(j.Owner)
	if !ok {
		return jobapi.Spec{}, forge.Repository{}, fmt.Errorf("no owner %q", j.Owner)
	}
	prep, err := o.Prepare(ctx, j)
	if err != nil {
		return jobapi.Spec{}, forge.Repository{}, err
	}
	schema, err := o.ResultSchema(j)
	if err != nil {
		return jobapi.Spec{}, forge.Repository{}, err
	}
	if err := checkNeeds(prep, capabilities); err != nil {
		return jobapi.Spec{}, forge.Repository{}, err
	}
	if prep.Workspace == jobapi.WorkspaceNone {
		return m.bareSpec(ctx, j, prep, schema)
	}
	if j.RepositoryID == "" && prep.Repository == "" {
		return jobapi.Spec{}, forge.Repository{}, errors.New("the job has no repository to check out")
	}
	var repo forge.Repository
	if j.RepositoryID != "" {
		if repo, err = m.o.Repos.GetRepository(ctx, j.RepositoryID); err != nil {
			return jobapi.Spec{}, forge.Repository{}, err
		}
	}
	checkout := repo
	if prep.Repository != "" && prep.Repository != repo.ID {
		if checkout, err = m.o.Repos.GetRepository(ctx, prep.Repository); err != nil {
			return jobapi.Spec{}, forge.Repository{}, err
		}
	}
	fg, err := m.o.Forges.ForConnection(ctx, checkout.ConnectionID)
	if err != nil {
		return jobapi.Spec{}, forge.Repository{}, err
	}
	creds, err := fg.CloneCredentials(ctx, checkout.Repo, true)
	m.o.Forges.Observe(checkout.ConnectionID, err)
	if err != nil {
		return jobapi.Spec{}, forge.Repository{}, err
	}
	rt := m.runtime(ctx)
	spec := m.baseSpec(ctx, j, prep, schema, rt)
	spec.AgentNotes = checkout.AgentNotes
	spec.Repo = prep.Refs
	if spec.Repo.DefaultSHA == "" {
		// Jobs on a pull request check out its head, so the commit that
		// holds the repository's instruction files has to be named here: the
		// runner reads them from the default branch only.
		def, err := fg.DefaultBranch(ctx, checkout.Repo)
		switch {
		case err == nil:
			spec.Repo.DefaultRef, spec.Repo.DefaultSHA = def.Name, def.SHA
		case !errors.Is(err, forge.ErrNotFound):
			m.o.Forges.Observe(checkout.ConnectionID, err)
			return jobapi.Spec{}, forge.Repository{}, err
		}
	}
	spec.Repo.FullName = checkout.Repo.FullName()
	spec.Repo.CloneURL, spec.Repo.CloneUsername, spec.Repo.CloneToken = creds.URL, creds.Username, creds.Token
	spec.ToolSet = grantToolSet(prep.ToolSet, checkout.Reproduce, prep.Checkout)
	if spec.ToolSet == jobapi.ToolSetRun || spec.ToolSet == jobapi.ToolSetEditRun {
		spec.Reproduction = &jobapi.Reproduction{SetupCommand: checkout.SetupCommand, TestCommand: checkout.TestCommand}
		// Commands share half the job's time, so the agent always has time
		// left to read code and write its result after a slow build.
		budget := max(time.Minute, rt.jobTimeout/2)
		spec.Limits.RunBudgetSeconds = int(budget / time.Second)
		spec.Limits.RunTimeoutSeconds = int(min(budget, maxRunCommand) / time.Second)
		spec.Limits.RunMemoryMB = runMemoryMB(rt.memoryMB)
	}
	if _, ok := featurekit.Lookup(j.Feature); !ok {
		return jobapi.Spec{}, forge.Repository{}, fmt.Errorf("feature %q has no runner kit", j.Feature)
	}
	return spec, checkout, nil
}

// baseSpec is what every spec carries whatever it checks out.
func (m *Manager) baseSpec(ctx context.Context, j Job, prep Prepared, schema json.RawMessage, rt runtime) jobapi.Spec {
	lim := m.limitsOf(ctx, j)
	spec := jobapi.Spec{
		JobID: j.ID, Feature: j.Feature, Mode: prep.Mode, DryRun: j.DryRun, Phase: j.Phase, Model: j.Model,
		Subject: prep.Subject, Comments: prep.Comments, Inputs: prep.Inputs, ToolSet: prep.ToolSet,
		ResultSchema: schema,
		Limits: jobapi.Limits{
			MaxSteps: lim.MaxSteps, ContextTokens: lim.ContextTokens, MaxCompletionTokens: lim.MaxCompletionTokens,
			// Earlier attempts since the last manual retry share the ceiling;
			// at least 1, since 0 would mean unlimited to the agent.
			MaxTotalTokens: max(1, lim.TokenCeiling-j.LLMPromptTokens-j.LLMCompletionTokens),
			// The agent stops a minute before the server's timeout, so the
			// runner still has time to deliver an incomplete result.
			WallClockSeconds: int(max(time.Minute, rt.jobTimeout-time.Minute) / time.Second),
			MaxChangedFiles:  max(0, prep.MaxChangedFiles),
		},
	}
	if j.DecisionModel != "" {
		spec.Decisions = &jobapi.DecisionSpec{Model: j.DecisionModel}
	}
	return spec
}

// bareSpec is the spec of a job without a workspace: no repository, no
// clone token, no instruction files, and the read-only tool set, of which
// the runner offers none without a checkout.
func (m *Manager) bareSpec(ctx context.Context, j Job, prep Prepared, schema json.RawMessage) (jobapi.Spec, forge.Repository, error) {
	if _, ok := featurekit.Lookup(j.Feature); !ok {
		return jobapi.Spec{}, forge.Repository{}, fmt.Errorf("feature %q has no runner kit", j.Feature)
	}
	spec := m.baseSpec(ctx, j, prep, schema, m.runtime(ctx))
	spec.Workspace = jobapi.WorkspaceNone
	spec.ToolSet = jobapi.ToolSetReadOnly
	spec.Limits.MaxChangedFiles = 0
	return spec, forge.Repository{}, nil
}

// grantToolSet is the tool set a job gets for the one its owner asked
// for, judged by the repository that is checked out (reproduce is its
// switch) and what its head is, never by what the job is about. Owners
// are server code, so the edit tools are granted as asked: what an editing
// job changes only reaches the forge through the server, which validates
// it. The run tool executes the checked-out code, so it needs that
// repository's reproduction switch and code a maintainer stands behind:
// its default branch head, or for edit_run also a head of a branch of
// the repository itself. Fork code never runs. Anything else, or an
// unknown name, gets the read-only tools.
func grantToolSet(asked string, reproduce bool, ref CheckoutRef) string {
	runnable := reproduce && (ref == CheckoutDefaultHead || ref == CheckoutOwnHead)
	switch asked {
	case jobapi.ToolSetRun:
		// Reproduction jobs predate edit jobs and only ever ran on the
		// default branch; another head's run tool comes with editing or not
		// at all.
		if reproduce && ref == CheckoutDefaultHead {
			return jobapi.ToolSetRun
		}
	case jobapi.ToolSetEdit:
		return jobapi.ToolSetEdit
	case jobapi.ToolSetEditRun:
		if runnable {
			return jobapi.ToolSetEditRun
		}
		return jobapi.ToolSetEdit
	}
	return jobapi.ToolSetReadOnly
}

func (m *Manager) serveResult(w http.ResponseWriter, r *http.Request, j Job) {
	ctx := r.Context()
	var env jobapi.ResultEnvelope
	r.Body = http.MaxBytesReader(w, r.Body, jobapi.MaxResultBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&env); err != nil {
		httpx.WriteError(w, r, httpx.BadRequest("the result is not valid JSON or larger than %d bytes", jobapi.MaxResultBytes))
		return
	}
	if env.Status != jobapi.StatusCompleted && env.Status != jobapi.StatusIncomplete {
		httpx.WriteError(w, r, httpx.Unprocessable("status must be %q or %q", jobapi.StatusCompleted, jobapi.StatusIncomplete))
		return
	}
	transcript, _ := json.Marshal(env.Transcript)
	if env.Status == jobapi.StatusCompleted {
		var schema json.RawMessage
		o, ok := m.owner(j.Owner)
		if ok {
			var err error
			schema, err = o.ResultSchema(j)
			ok = err == nil
		}
		if !ok {
			httpx.WriteError(w, r, httpx.Unprocessable("unknown feature"))
			return
		}
		if err := m.validateResult(schema, env.Result); err != nil {
			msg := "The runner's result does not match the feature's schema: " + truncate(err.Error(), 600)
			m.setState(ctx, j, StateFailed, `error = ?, outcome = ?, error_kind = ?, transcript = ?`,
				msg, jobapi.StatusCompleted, jobapi.ErrorInvalidResult, string(transcript))
			httpx.WriteError(w, r, httpx.Unprocessable("%s", msg))
			return
		}
	} else {
		env.Result = nil
	}
	outcome := env.Status
	if env.Status == jobapi.StatusIncomplete && env.Stop != "" {
		outcome = truncate(env.Stop, 64)
	}
	// Accepted once: the guard on outcome and the cleared token make a
	// second post fail, whoever sends it.
	now := store.Millis(m.now())
	res, err := m.o.DB.ExecContext(ctx, `UPDATE jobs SET outcome = ?, error_kind = ?, result = ?, transcript = ?,
		token_hash = '', updated_at = ? WHERE id = ? AND outcome = '' AND state IN ('launching', 'running')`,
		outcome, truncate(env.ErrorKind, 32), nullJSON(env.Result), string(transcript), now, j.ID)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		httpx.WriteError(w, r, httpx.Conflict("a result was delivered already"))
		return
	}
	if env.Status == jobapi.StatusIncomplete && strings.TrimSpace(env.Detail) != "" {
		_, _ = addEvent(ctx, m.o.DB, j.ID, "runner: "+truncate(env.Detail, jobapi.MaxEventBytes), m.now(), jobapi.MaxEvents+50)
	}
	m.wake()
	httpx.NoContent(w)
}

func (m *Manager) serveEvent(w http.ResponseWriter, r *http.Request, j Job) {
	var ev jobapi.Event
	r.Body = http.MaxBytesReader(w, r.Body, 4*jobapi.MaxEventBytes)
	if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
		httpx.WriteError(w, r, httpx.BadRequest("an event is {\"message\": \"...\"} of at most %d bytes", jobapi.MaxEventBytes))
		return
	}
	msg := strings.TrimSpace(ev.Message)
	if msg == "" {
		httpx.WriteError(w, r, httpx.Unprocessable("message is empty"))
		return
	}
	ok, err := addEvent(r.Context(), m.o.DB, j.ID, "runner: "+truncate(msg, jobapi.MaxEventBytes), m.now(), jobapi.MaxEvents)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if !ok {
		httpx.WriteError(w, r, httpx.Errorf(http.StatusTooManyRequests, httpx.CodeConflict, "the job has %d events already", jobapi.MaxEvents))
		return
	}
	httpx.NoContent(w)
}
