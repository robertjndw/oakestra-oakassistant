package api

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/auth"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
)

// Step statuses.
const (
	stepDone    = "done"
	stepTodo    = "todo"
	stepFailing = "failing"
	stepBlocked = "blocked"
)

// DefaultSetupCacheTTL is how long a step's verification is reused, so
// loading the checklist is not a dozen network calls. The verify route
// bypasses it. The LLM step never calls the model on a page load; it shows
// the stored result of the last explicit check.
const DefaultSetupCacheTTL = 20 * time.Second

// stepTimeout bounds one step's checks. The LLM step runs a model, which is
// the slow part.
const stepTimeout = llmVerifyTimeout

// TestRunSource tells the test_run step whether a dry run finished:
// a workflow's dry run (*engine.Engine), or on an installation that did
// its test run before workflows, a dry-run job (*jobs.Manager).
type TestRunSource interface {
	// SuccessfulDryRun reports whether any dry run finished successfully.
	SuccessfulDryRun(ctx context.Context) (bool, error)
}

// RepositoryPoller polls one repository now; *poller.Poller implements it.
type RepositoryPoller interface {
	PollRepository(ctx context.Context, id string) error
}

type checkJSON struct {
	ID      string `json:"id"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

// verifyChecksJSON is the body of the verify routes of the LLM endpoints.
type verifyChecksJSON struct {
	Checks []checkJSON `json:"checks"`
}

// actionJSON tells the UI what button to offer. Kind is the stable part;
// the other fields depend on it.
type actionJSON struct {
	Kind string `json:"kind"`
	// Platform is the kind of the platform the action is on.
	Platform string `json:"platform,omitempty"`
	Label    string `json:"label,omitempty"`
	Method   string `json:"method,omitempty"`
	Route    string `json:"route,omitempty"`
	URL      string `json:"url,omitempty"`
}

type stepJSON struct {
	ID          string      `json:"id"`
	Title       string      `json:"title"`
	Description string      `json:"description"`
	Status      string      `json:"status"`
	Message     string      `json:"message"`
	Hint        string      `json:"hint"`
	Checks      []checkJSON `json:"checks"`
	Action      *actionJSON `json:"action,omitempty"`
	// Platform is the kind whose text the step shows, absent when unknown.
	Platform forge.Kind `json:"platform,omitempty"`
	// Optional steps never count against complete and never block the
	// steps after them.
	Optional bool `json:"optional"`
	// CheckedAt is when the result was found (unix ms); absent for blocked
	// steps and steps nobody checked yet.
	CheckedAt *int64 `json:"checked_at,omitempty"`
}

type setupJSON struct {
	Complete bool       `json:"complete"`
	Steps    []stepJSON `json:"steps"`
}

// stepResult is what a step's check reports; the static parts (title,
// description, action) come from the step.
type stepResult struct {
	Status  string
	Message string
	Hint    string
	Checks  []checkJSON
	// Action replaces the step's static action when set, for buttons that
	// depend on what the check learned.
	Action *actionJSON
	// CheckedAt is when the result was found: set by steps that report a
	// stored result, else the time of the evaluation for outbound steps.
	CheckedAt time.Time
}

type setupStep struct {
	id          string
	title       string
	description string
	// platform is the kind whose words title and description are in.
	platform forge.Kind
	action   *actionJSON
	// run verifies the step. force is true for the verify route, where the
	// steps that have a side effect or a cost worth asking for (polling, a
	// model call) perform it.
	run func(ctx context.Context, force bool) stepResult
	// local steps call nothing outside the addon unless forced, so anyone
	// may have them evaluated.
	local bool
	// optional steps are offered but not needed: they are left out of
	// complete and of the blocking of later steps.
	optional bool
	// stored, when set, rebuilds the step from stored results for readers
	// who may not trigger outbound checks; ok false means nothing is stored.
	stored func(ctx context.Context) (res stepResult, ok bool)
}

type cachedResult struct {
	res stepResult
	at  time.Time
}

// flight is one running evaluation of a step that every caller asking for
// the same step at the same time waits on.
type flight struct {
	done chan struct{}
	res  stepResult
}

// setupState is the verification cache. Every step is evaluated at most
// once at a time (single flight) and outside the request that asked for
// it, so a caller that hangs up neither aborts the check nor keeps its
// result out of the cache; otherwise reloading a page in a loop would start
// a new round of calls each time.
type setupState struct {
	mu      sync.Mutex
	gen     int
	cache   map[string]cachedResult
	flights map[string]*flight
}

// invalidate drops every cached result, after a change that can alter them.
// The generation makes an evaluation that started earlier discard its
// results instead of caching what the change made stale.
func (s *setupState) invalidate() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.gen++
	s.cache = nil
	s.mu.Unlock()
}

func (s *setupState) get(id string, now time.Time, ttl time.Duration) (stepResult, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.cache[id]
	if !ok || now.Sub(c.at) >= ttl {
		return stepResult{}, false
	}
	return c.res, true
}

func (s *setupState) put(id string, res stepResult, at time.Time, gen int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if gen != s.gen {
		return
	}
	if s.cache == nil {
		s.cache = map[string]cachedResult{}
	}
	s.cache[id] = cachedResult{res: res, at: at}
}

func (a *API) now() time.Time {
	if a.opts.Now != nil {
		return a.opts.Now()
	}
	return time.Now()
}

func (a *API) setupRoutes(mux *http.ServeMux, admin func(http.HandlerFunc) http.Handler) {
	mux.HandleFunc("GET "+Prefix+"/setup", a.getSetup)
	// Registered without the invalidating wrapper of other admin writes: a
	// verify must keep the result it just stored.
	mux.Handle("POST "+Prefix+"/setup/{step}/verify", admin(a.verifySetupStep))
}

// runStep returns step st's result: from the cache unless force, else from
// an evaluation, joining one that is already running. The evaluation runs
// detached from ctx and is cached whatever happens to the caller.
func (a *API) runStep(ctx context.Context, st setupStep, force bool, ttl time.Duration) stepResult {
	s := a.setup
	if !force {
		if res, ok := s.get(st.id, a.now(), ttl); ok {
			return res
		}
	}
	key := st.id
	if force {
		key += "!force"
	}
	s.mu.Lock()
	f, running := s.flights[key]
	if !running {
		f = &flight{done: make(chan struct{})}
		if s.flights == nil {
			s.flights = map[string]*flight{}
		}
		s.flights[key] = f
		gen := s.gen
		go func() {
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stepTimeout)
			res := st.run(sctx, force)
			cancel()
			at := a.now()
			// A local step reads stored state and dates it itself, if at all.
			if res.CheckedAt.IsZero() && !st.local {
				res.CheckedAt = at
			}
			s.put(st.id, res, at, gen)
			f.res = res
			s.mu.Lock()
			delete(s.flights, key)
			s.mu.Unlock()
			close(f.done)
		}()
	}
	s.mu.Unlock()
	select {
	case <-f.done:
		return f.res
	case <-ctx.Done():
		// Nobody reads this answer; the evaluation goes on for the next one.
		return stepResult{Status: stepTodo, Message: "The check is still running."}
	}
}

// evaluate runs the steps in order up to and including upTo ("" means all)
// and returns their JSON. A step whose predecessor is not done is blocked
// without running. forceID names the one step whose cache is bypassed.
// Without admin, steps that would call out to Oakestra, the forge or the
// public URL report only cached or stored results, so a reader of the
// checklist cannot make the server send requests.
func (a *API) evaluate(ctx context.Context, upTo, forceID string, admin bool) []stepJSON {
	steps := a.setupSteps(ctx)
	ttl := a.opts.SetupCacheTTL
	if ttl <= 0 {
		ttl = DefaultSetupCacheTTL
	}

	var out []stepJSON
	// required is the index of the last required step before the current
	// one: it alone decides whether the current step is blocked, so an
	// optional step left undone holds nothing up.
	required := -1
	for i, st := range steps {
		sj := stepJSON{ID: st.id, Title: st.title, Description: st.description, Action: st.action, Platform: st.platform,
			Checks: []checkJSON{}, Optional: st.optional}
		var res stepResult
		switch {
		case required >= 0 && out[required].Status != stepDone:
			res = stepResult{Status: stepBlocked, Message: "Finish the step \"" + steps[required].title + "\" first."}
		case admin || st.local:
			res = a.runStep(ctx, st, st.id == forceID, ttl)
		default:
			var ok bool
			if res, ok = a.setup.get(st.id, a.now(), ttl); !ok {
				res = a.storedStep(ctx, st)
			}
		}
		if res.Status == stepDone && res.Message == "" {
			var parts []string
			for _, c := range res.Checks {
				parts = append(parts, c.Message)
			}
			res.Message = strings.Join(parts, " ")
		}
		sj.Status, sj.Message, sj.Hint = res.Status, res.Message, res.Hint
		sj.CheckedAt = optMillis(res.CheckedAt)
		if res.Action != nil {
			sj.Action = res.Action
		}
		if res.Checks != nil {
			sj.Checks = res.Checks
		}
		out = append(out, sj)
		if !st.optional {
			required = i
		}
		if st.id == upTo {
			break
		}
	}
	return out
}

// storedStep is what a non-admin sees of a step that is not cached: the
// stored result where the step has one, else a note that nobody checked it
// since the start.
func (a *API) storedStep(ctx context.Context, st setupStep) stepResult {
	if st.stored != nil {
		if res, ok := st.stored(ctx); ok {
			return res
		}
	}
	return stepResult{Status: stepTodo, Message: "This step has not been checked since the addon started.",
		Hint: "It is checked when an administrator opens this page or presses Check."}
}

func (a *API) getSetup(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	steps := a.evaluate(r.Context(), "", "", u.Admin)
	complete := true
	for _, s := range steps {
		complete = complete && (s.Optional || s.Status == stepDone)
	}
	httpx.WriteJSON(w, http.StatusOK, setupJSON{Complete: complete, Steps: steps})
}

func (a *API) verifySetupStep(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("step")
	found := false
	for _, st := range a.setupSteps(r.Context()) {
		found = found || st.id == id
	}
	if !found {
		httpx.WriteError(w, r, httpx.NotFound("there is no setup step %q", id))
		return
	}
	steps := a.evaluate(r.Context(), id, id, true)
	httpx.WriteJSON(w, http.StatusOK, steps[len(steps)-1])
}
