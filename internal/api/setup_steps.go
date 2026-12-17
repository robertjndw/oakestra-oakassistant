package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra"
)

// Setup step ids, stable for the UI and the verify route.
const (
	StepOakestra      = "oakestra"
	StepPublicURL     = "public_url"
	StepConnection    = "forge_connection"
	StepAccess        = "forge_access"
	StepLLMEndpoint   = "llm_endpoint"
	StepDecisionModel = "decision_model"
	StepRepository    = "repository"
	StepTestRun       = "test_run"
)

// maxListedRepos caps the repositories named in a message.
const maxListedRepos = 5

// maxPolledRepos caps how many repositories one verification looks at when
// the first ones fail.
const maxCheckedRepos = 5

func (a *API) setupSteps(ctx context.Context) []setupStep {
	kind := a.setupKind(ctx)
	text := a.setupText(kind)
	var regAction *actionJSON
	if _, ok := a.opts.Factory.Registrar(kind); ok {
		regAction = &actionJSON{Kind: "registration", Platform: string(kind), Label: text.RegistrationLabel,
			Method: http.MethodPost, Route: Prefix + "/connections/registration"}
	}
	return []setupStep{
		{
			id:    StepOakestra,
			title: "Connect to Oakestra",
			description: "OakAssistant runs every review as a small container on one of your Oakestra worker nodes. " +
				"For that it logs in to Oakestra with a normal user account and needs at least one worker node that is online.",
			run: a.checkOakestra,
		},
		{
			id:    StepPublicURL,
			title: "Make the addon reachable from your worker nodes",
			description: "The review containers run on your worker nodes and report their results back to OakAssistant. " +
				"They need an address that works from those machines, which you give the addon in OAS_PUBLIC_URL.",
			run: a.checkPublicURL,
		},
		{
			id:          StepConnection,
			title:       text.Connection.Title,
			description: text.Connection.Description,
			platform:    kind,
			action:      regAction,
			run:         a.checkConnection,
			stored:      a.storedConnectionStep,
		},
		{
			id:          StepAccess,
			title:       text.Access.Title,
			description: text.Access.Description,
			platform:    kind,
			run:         a.checkAccess,
			stored:      a.storedAccess,
		},
		{
			id:    StepLLMEndpoint,
			title: "Connect a language model",
			description: "The reviews are written by an AI model that you run yourself or rent. OakAssistant talks to any server that offers the " +
				"OpenAI-style API (vLLM, Ollama, the Oakestra OpenAI API addon and others). Enter its address, the name of the model and, " +
				"if the server wants one, an API key. The model must support tool calling.",
			run:   a.checkLLMEndpoint,
			local: true,
		},
		{
			id:    StepDecisionModel,
			title: "Add a decision model",
			description: "A decision model answers fixed questions, such as the issue type, which labels apply, whether an issue is a duplicate " +
				"and how severe a bug is, with a probability for each answer, in seconds and without reading the code. " +
				"Without one, your language model makes these decisions. Serve one with the Oakestra OpenAI API addon " +
				"(a model whose Serves includes Decisions) or any vLLM 0.32 or newer that offers /v1/systemone or /v1/decisions.",
			run:      a.checkDecisionModel,
			local:    true,
			optional: true,
		},
		{
			id:    StepRepository,
			title: "Add a repository",
			description: "Choose a repository the connection can see and which workflows run on it. OakAssistant then checks it regularly " +
				"for new pull requests and issues. This step is done when the repository is readable and has been checked once without problems.",
			run:    a.checkRepository,
			stored: a.storedRepository,
		},
		{
			id:    StepTestRun,
			title: "Try a test run",
			description: "Dry run a workflow on a real pull request or issue without posting anything. You see what OakAssistant " +
				"would write, so you can judge it before it goes live.",
			run:   a.checkTestRun,
			local: true,
		},
	}
}

// setupKind is the platform the connection steps talk about: the first
// connection's, else the only registered platform, else "" (unknown).
func (a *API) setupKind(ctx context.Context) forge.Kind {
	if conns, err := a.opts.Forges.ListConnections(ctx); err == nil && len(conns) > 0 {
		return conns[0].Kind
	}
	if ps := a.opts.Factory.Platforms(); len(ps) == 1 {
		return ps[0].Kind
	}
	return ""
}

// platformName is how the steps name kind's platform.
func (a *API) platformName(kind forge.Kind) string {
	if p, ok := a.opts.Factory.Platform(kind); ok && p.Name != "" {
		return p.Name
	}
	return "the forge"
}

// setupText is kind's prose for the connection steps: the driver's Guide,
// with neutral text for whatever it leaves out.
func (a *API) setupText(kind forge.Kind) forge.SetupText {
	var t forge.SetupText
	if g, ok := a.opts.Factory.Guide(kind); ok {
		t = g.SetupText()
	}
	p, known := a.opts.Factory.Platform(kind)
	name, identity := "your forge", "connection"
	if known {
		name, identity = p.Name, cmp.Or(p.Identity, identity)
	}
	or := func(s *string, def string) { *s = cmp.Or(*s, def) }
	or(&t.Connection.Title, "Connect "+name)
	or(&t.Connection.Description, "OakAssistant works on "+name+" through a "+identity+" of its own, so it never uses your personal account. "+
		"Add a connection with the address of the "+name+" API and the credentials of that "+identity+".")
	or(&t.Connection.Todo, "Add a connection on the Connections page.")
	or(&t.RegistrationLabel, "Register OakAssistant on "+name)
	or(&t.Access.Title, "Give the connection access to your repositories")
	or(&t.Access.Description, "The connection needs access to the repositories OakAssistant should watch. "+
		"Give it access to them on "+name+".")
	or(&t.Access.Todo, "Give the connection access to the repositories OakAssistant should see on "+name+". Then press Check again.")
	or(&t.InstallLabel, "Open "+name)
	or(&t.NoRepositories, "Give the connection access to at least one repository on "+name+".")
	return t
}

func okCheck(id, msg string) checkJSON { return checkJSON{ID: id, OK: true, Message: msg} }

// toChecks converts the forge's or the LLM package's checks, which share
// checkJSON's fields, to the wire form.
func toChecks[C forge.Check | llm.Check](cs []C) []checkJSON {
	out := make([]checkJSON, len(cs))
	for i, c := range cs {
		out[i] = checkJSON(c)
	}
	return out
}

// failing builds the result of a step whose first failed check explains it.
func failing(checks []checkJSON) stepResult {
	for _, c := range checks {
		if !c.OK {
			return stepResult{Status: stepFailing, Message: c.Message, Hint: c.Hint, Checks: checks}
		}
	}
	return stepResult{Status: stepDone, Checks: checks}
}

func (a *API) checkOakestra(ctx context.Context, _ bool) stepResult {
	const hintEnv = "Check OAS_OAKESTRA_API (the address of the Oakestra system manager, for example http://10.0.0.1:10000), " +
		"OAS_OAKESTRA_USER and OAS_OAKESTRA_PASSWORD in the addon's environment, then restart the addon."
	if a.opts.Oakestra == nil {
		return stepResult{Status: stepFailing, Message: "Oakestra is not configured.", Hint: hintEnv}
	}
	// The cluster list is public in Oakestra, so it cannot prove the
	// credentials; listing the account's applications needs a login.
	_, err := a.opts.Oakestra.GetApplications(ctx)
	if err == nil {
		var clusters []oakestra.Cluster
		if clusters, err = a.opts.Oakestra.ListClusters(ctx); err == nil {
			return a.checkWorkers(ctx, clusters)
		}
	}
	switch {
	case errors.Is(err, oakestra.ErrUnauthorized), errors.Is(err, oakestra.ErrForbidden):
		return stepResult{Status: stepFailing, Message: "Oakestra rejected the user name or password.",
			Hint: "Check OAS_OAKESTRA_USER and OAS_OAKESTRA_PASSWORD: they must be an Oakestra user that can log in to the Oakestra dashboard. Then restart the addon."}
	default:
		a.log.WarnContext(ctx, "setup: Oakestra check failed", "err", err)
		return stepResult{Status: stepFailing, Message: "OakAssistant cannot reach Oakestra.", Hint: hintEnv}
	}
}

func (a *API) checkWorkers(ctx context.Context, clusters []oakestra.Cluster) stepResult {
	login := okCheck("login", "OakAssistant can log in to Oakestra.")
	if len(clusters) == 0 {
		return stepResult{Status: stepTodo, Checks: []checkJSON{login},
			Message: "Oakestra answered, but no cluster is registered with it.",
			Hint:    "Start a cluster orchestrator and connect it to the root orchestrator; it then shows up under Clusters in the Oakestra dashboard."}
	}
	var active, listFailures int
	for _, c := range clusters {
		nodes, err := a.opts.Oakestra.ListNodes(ctx, c)
		if err != nil {
			listFailures++
			a.log.WarnContext(ctx, "setup: listing nodes failed", "cluster", c.Name, "err", err)
			continue
		}
		for _, n := range nodes {
			if n.Active {
				active++
			}
		}
	}
	worker := checkJSON{ID: "worker", OK: active > 0}
	switch {
	case active > 0:
		worker.Message = fmt.Sprintf("%d worker node(s) are online.", active)
	case listFailures == len(clusters):
		worker.Message = "OakAssistant could not ask the clusters for their worker nodes."
		worker.Hint = "OakAssistant reads nodes from each cluster's resource abstractor, by default on port 11012 of the cluster's address. " +
			"If yours listens elsewhere, set OAS_CLUSTER_ABSTRACTOR_PORT or OAS_CLUSTER_ABSTRACTOR_OVERRIDES and restart the addon."
	default:
		worker.Message = "A cluster is registered, but none of its worker nodes is online."
		worker.Hint = "Start the Oakestra NodeEngine on at least one machine and wait until it shows as active in the Oakestra dashboard."
	}
	res := failing([]checkJSON{login, worker})
	// Nodes that are simply not started yet are something to do, not a
	// fault; only a cluster that cannot be asked is a failure.
	if res.Status == stepFailing && listFailures < len(clusters) {
		res.Status = stepTodo
	}
	return res
}

func isLocalHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

func (a *API) checkPublicURL(ctx context.Context, _ bool) stepResult {
	const hintValue = "Set OAS_PUBLIC_URL to the address of the machine that runs the Oakestra root orchestrator, as your worker nodes see it, " +
		"plus the port the addon's public listener is published on, for example http://10.0.0.1:8080. Then restart the addon."
	raw := strings.TrimSpace(a.opts.PublicURL)
	if raw == "" {
		return stepResult{Status: stepTodo, Message: "OAS_PUBLIC_URL is not set.", Hint: hintValue,
			Checks: []checkJSON{{ID: "configured", Message: "OAS_PUBLIC_URL is empty.", Hint: hintValue}}}
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return stepResult{Status: stepFailing, Message: "OAS_PUBLIC_URL is not a web address.", Hint: hintValue}
	}
	configured := okCheck("configured", "OAS_PUBLIC_URL is set to "+u.Scheme+"://"+u.Host+".")
	if isLocalHost(u.Hostname()) {
		return stepResult{Status: stepFailing, Checks: []checkJSON{configured},
			Message: "OAS_PUBLIC_URL points to this very machine (localhost), which worker nodes on other machines cannot reach.",
			Hint:    hintValue}
	}
	configured.Message += " It is not a localhost address."

	client := a.opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	probe := strings.TrimRight(raw, "/") + "/healthz"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probe, http.NoBody)
	var resp *http.Response
	if err == nil {
		resp, err = client.Do(req)
	}
	if err != nil || resp.StatusCode != http.StatusOK {
		status := 0
		if resp != nil {
			status = resp.StatusCode
			_ = resp.Body.Close()
		}
		a.log.WarnContext(ctx, "setup: public URL probe failed", "status", status, "err", err)
		return stepResult{Status: stepFailing, Checks: []checkJSON{configured},
			Message: "The addon does not answer on " + u.Scheme + "://" + u.Host + ".",
			Hint: "The address must lead back to this addon's public listener (the one serving /healthz). Check the host name or IP, that the port is published " +
				"by the addon's container (see OAS_LISTEN) and that no firewall blocks it. " + hintValue}
	}
	_ = resp.Body.Close()
	return stepResult{Status: stepDone, Checks: []checkJSON{configured,
		okCheck("reachable", "The addon answered at "+u.Scheme+"://"+u.Host+"/healthz.")}}
}

// connectionChecks builds the Forge of connection c and runs its checks. A
// Forge that cannot be built is a failed credentials check, like the verify
// route reports it.
func (a *API) connectionChecks(ctx context.Context, c forge.Connection) (forge.Forge, []forge.Check) {
	f, err := a.opts.Factory.ForConnection(ctx, c.ID)
	if err != nil {
		return nil, []forge.Check{a.buildFailure(ctx, c.ID, err),
			skipped(forge.CheckPermissions), skipped(forge.CheckInstallations)}
	}
	checks, err := f.VerifyConnection(ctx)
	if err != nil {
		a.log.WarnContext(ctx, "setup: verifying connection failed", "connection", c.ID, "err", err)
		return nil, []forge.Check{{ID: forge.CheckCredentials, Message: a.platformName(c.Kind) + " could not be asked just now.",
			Hint: "Try again in a minute. If it keeps failing, check that this server can reach " + c.BaseURL + "."},
			skipped(forge.CheckPermissions), skipped(forge.CheckInstallations)}
	}
	a.storeConnectionChecks(ctx, c, checks)
	return f, checks
}

// storeConnectionChecks keeps a connection's checks for the readers of the
// checklist who may not have them run again. Only real answers are kept:
// "the forge could not be asked" says nothing about the connection.
func (a *API) storeConnectionChecks(ctx context.Context, c forge.Connection, checks []forge.Check) {
	if err := a.opts.Forges.RecordVerification(ctx, c, checks); err != nil {
		a.log.WarnContext(ctx, "setup: storing connection checks failed", "connection", c.ID, "err", err)
	}
}

// storedConnection is bestConnection over the stored checks: the first
// connection whose stored credential checks pass, else the first with any.
func (a *API) storedConnection(ctx context.Context) (conn forge.Connection, v forge.ConnectionVerification, found bool) {
	conns, err := a.opts.Forges.ListConnections(ctx)
	if err != nil {
		return conn, v, false
	}
	for _, c := range conns {
		cv, ok, err := a.opts.Forges.LastVerification(ctx, c.ID)
		if err != nil || !ok || !cv.Current {
			continue
		}
		if !found || checkOK(cv.Checks, forge.CheckCredentials, forge.CheckPermissions) {
			conn, v, found = c, cv, true
		}
		if checkOK(cv.Checks, forge.CheckCredentials, forge.CheckPermissions) {
			break
		}
	}
	return conn, v, found
}

func checkOK(checks []forge.Check, ids ...string) bool {
	for _, id := range ids {
		i := slices.IndexFunc(checks, func(c forge.Check) bool { return c.ID == id })
		if i < 0 || !checks[i].OK {
			return false
		}
	}
	return true
}

// bestConnection returns the first connection whose credentials and
// permissions pass, else the first connection, with its Forge and checks.
func (a *API) bestConnection(ctx context.Context) (conn forge.Connection, f forge.Forge, checks []forge.Check, found bool, err error) {
	conns, err := a.opts.Forges.ListConnections(ctx)
	if err != nil || len(conns) == 0 {
		return conn, nil, nil, false, err
	}
	for i, c := range conns {
		cf, cc := a.connectionChecks(ctx, c)
		if i == 0 || checkOK(cc, forge.CheckCredentials, forge.CheckPermissions) {
			conn, f, checks = c, cf, cc
		}
		if checkOK(cc, forge.CheckCredentials, forge.CheckPermissions) {
			break
		}
	}
	return conn, f, checks, true, nil
}

func (a *API) internalFailure(ctx context.Context, err error) stepResult {
	a.log.ErrorContext(ctx, "setup: check failed", "err", err)
	return stepResult{Status: stepFailing, Message: "OakAssistant could not read its own settings just now.",
		Hint: "Try again. If it keeps failing, look at the addon's log."}
}

func (a *API) checkConnection(ctx context.Context, _ bool) stepResult {
	conn, _, checks, found, err := a.bestConnection(ctx)
	if err != nil {
		return a.internalFailure(ctx, err)
	}
	if !found {
		kind := a.setupKind(ctx)
		return stepResult{Status: stepTodo, Message: "No connection to " + a.platformName(kind) + " yet.",
			Hint: a.setupText(kind).Connection.Todo}
	}
	return a.connectionResult(conn, checks)
}

// connectionResult is the connection step's result from the credential
// and permission checks of conn.
func (a *API) connectionResult(conn forge.Connection, checks []forge.Check) stepResult {
	var shown []forge.Check
	for _, c := range checks {
		if c.ID == forge.CheckCredentials || c.ID == forge.CheckPermissions {
			shown = append(shown, c)
		}
	}
	res := failing(toChecks(shown))
	if res.Status == stepDone {
		res.Message = a.platformName(conn.Kind) + " accepted the connection \"" + conn.Name + "\" and it has the permissions OakAssistant needs."
	}
	return res
}

func (a *API) storedConnectionStep(ctx context.Context) (stepResult, bool) {
	conn, v, found := a.storedConnection(ctx)
	if !found {
		return stepResult{}, false
	}
	res := a.connectionResult(conn, v.Checks)
	res.CheckedAt = v.At
	return res, true
}

// storedAccess reports the stored installation check; the list of
// repositories the connection sees is only learned live.
func (a *API) storedAccess(ctx context.Context) (stepResult, bool) {
	_, v, found := a.storedConnection(ctx)
	if !found {
		return stepResult{}, false
	}
	var inst []forge.Check
	for _, c := range v.Checks {
		if c.ID == forge.CheckInstallations {
			inst = append(inst, c)
		}
	}
	res := failing(toChecks(inst))
	res.CheckedAt = v.At
	return res, true
}

func (a *API) checkAccess(ctx context.Context, _ bool) stepResult {
	conn, f, checks, found, err := a.bestConnection(ctx)
	if err != nil {
		return a.internalFailure(ctx, err)
	}
	kind := a.setupKind(ctx)
	if found {
		kind = conn.Kind
	}
	text := a.setupText(kind)
	// The install page may be learned while the checks above ran, so read
	// the connection again for it.
	var action *actionJSON
	if found {
		if fresh, err := a.opts.Forges.GetConnection(ctx, conn.ID); err == nil {
			if u := a.opts.Factory.InstallURL(fresh); u != "" {
				action = &actionJSON{Kind: "install", Platform: string(fresh.Kind), Label: text.InstallLabel, URL: u}
			}
		}
	}
	res := a.accessResult(ctx, conn, f, checks, found, text)
	res.Action = action
	return res
}

func (a *API) accessResult(ctx context.Context, conn forge.Connection, f forge.Forge, checks []forge.Check, found bool, text forge.SetupText) stepResult {
	hintInstall := text.Access.Todo
	if !found || f == nil || !checkOK(checks, forge.CheckCredentials, forge.CheckPermissions) {
		return stepResult{Status: stepTodo, Message: "The connection has to work before it can get access to repositories.",
			Hint: "Finish the step \"" + text.Connection.Title + "\" first."}
	}
	var inst []forge.Check
	for _, c := range checks {
		if c.ID == forge.CheckInstallations {
			inst = append(inst, c)
		}
	}
	out := toChecks(inst)
	if !checkOK(checks, forge.CheckInstallations) {
		res := failing(out)
		if res.Status == stepDone || res.Hint == "" {
			res.Hint = hintInstall
		}
		return res
	}
	d, err := f.Discover(ctx)
	if err != nil {
		a.log.WarnContext(ctx, "setup: discover failed", "connection", conn.ID, "err", err)
		out = append(out, checkJSON{ID: "repositories", Message: a.platformName(conn.Kind) + " could not list the repositories the connection can see.",
			Hint: "Try again in a minute. If it keeps failing, check the connection's permissions on " + a.platformName(conn.Kind) + "."})
		return failing(out)
	}
	if len(d.Repositories) == 0 {
		out = append(out, checkJSON{ID: "repositories", Message: "The connection works, but it can see no repository.",
			Hint: text.NoRepositories + " " + hintInstall})
		return failing(out)
	}
	names := make([]string, 0, maxListedRepos)
	for _, r := range d.Repositories {
		if len(names) < maxListedRepos {
			names = append(names, r.Repo.FullName())
		}
	}
	msg := "The connection can see 1 repository: " + names[0]
	if len(d.Repositories) > 1 {
		msg = fmt.Sprintf("The connection can see %d repositories: %s", len(d.Repositories), strings.Join(names, ", "))
	}
	if len(d.Repositories) > len(names) {
		msg += fmt.Sprintf(" and %d more", len(d.Repositories)-len(names))
	}
	out = append(out, okCheck("repositories", msg+"."))
	res := failing(out)
	res.Message = msg + "."
	return res
}

// checkLLMEndpoint reports the stored result of the default endpoint's
// last check. Only force (the verify route) runs a new one, because the
// check makes the model generate, which can cost money; the endpoint's own
// verify route stores its result the same way.
func (a *API) checkLLMEndpoint(ctx context.Context, force bool) stepResult {
	e, err := a.opts.LLM.Default(ctx)
	if errors.Is(err, llm.ErrNoEndpoint) {
		return stepResult{Status: stepTodo, Message: "No language model is connected yet.",
			Hint: "Add an LLM endpoint: the address of an OpenAI-compatible server (it usually ends in /v1, for example http://10.0.0.5:8000/v1), " +
				"the model name, and an API key if the server needs one."}
	}
	if err != nil {
		return a.internalFailure(ctx, err)
	}
	if force {
		if _, err := a.opts.LLM.Verify(ctx, e.ID); err != nil {
			return a.internalFailure(ctx, err)
		}
	}
	v, ok, err := a.opts.LLM.LastVerification(ctx, e.ID)
	if err != nil {
		return a.internalFailure(ctx, err)
	}
	const pressCheck = "Press Check to send the model a short test question and a request to call a tool. " +
		"This uses the model, so it only happens when you ask for it."
	switch {
	case !ok:
		return stepResult{Status: stepTodo, Message: "The model \"" + e.DefaultModel + "\" has not been checked yet.", Hint: pressCheck}
	case !v.Current:
		return stepResult{Status: stepTodo, Message: "The language model settings changed since the last check.", Hint: pressCheck}
	}
	res := failing(toChecks(v.Checks))
	if res.Status == stepDone {
		res.Message = "The model \"" + e.DefaultModel + "\" answers and can call tools."
	}
	res.CheckedAt = v.At
	return res
}

// checkDecisionModel reports the stored result of the decision model's
// last check, like checkLLMEndpoint: only force (the verify route) makes the
// model decide. A failing current check is failing; anything not proven,
// including no decision model at all, is todo, which an optional step may
// stay.
func (a *API) checkDecisionModel(ctx context.Context, force bool) stepResult {
	e, err := a.opts.LLM.DecisionEndpoint(ctx)
	if errors.Is(err, llm.ErrNoDecisionModel) {
		return stepResult{Status: stepTodo, Message: "No decision model. Your language model makes every decision.",
			Hint: "Optional. Add a decision model on the Models page to decide issue type, labels, duplicates and bug severity in seconds."}
	}
	if err != nil {
		return a.internalFailure(ctx, err)
	}
	if force {
		if _, err := a.opts.LLM.VerifyDecision(ctx, e.ID); err != nil {
			return a.internalFailure(ctx, err)
		}
		// The check stored the route it found.
		if fresh, err := a.opts.LLM.Get(ctx, e.ID); err == nil {
			e = fresh
		}
	}
	v, ok, err := a.opts.LLM.LastDecisionVerification(ctx, e.ID)
	if err != nil {
		return a.internalFailure(ctx, err)
	}
	const pressCheck = "Press Check to send the decision model a small test decision. " +
		"This uses the model, so it only happens when you ask for it. Until then jobs try it and fall back to the language model."
	switch {
	case !ok:
		return stepResult{Status: stepTodo, Message: "The decision model \"" + e.DecisionModel + "\" has not been checked yet.", Hint: pressCheck}
	case !v.Current:
		return stepResult{Status: stepTodo, Message: "The decision model settings changed since the last check.", Hint: pressCheck}
	}
	res := failing(toChecks(v.Checks))
	if res.Status == stepDone {
		res.Message = e.DecisionModel + " on " + e.Name + " answers decisions via /v1/" + cmp.Or(e.DecisionAPI, llm.DecisionAPISystemOne) + "."
	} else {
		res.Hint = strings.TrimSpace(res.Hint + " Until it answers, jobs use your language model.")
	}
	res.CheckedAt = v.At
	return res
}

func (a *API) checkRepository(ctx context.Context, force bool) stepResult {
	repos, err := a.opts.Forges.ListRepositories(ctx, forge.RepositoryFilter{})
	if err != nil {
		return a.internalFailure(ctx, err)
	}
	var enabled []forge.Repository
	for _, r := range repos {
		if r.Enabled {
			enabled = append(enabled, r)
		}
	}
	if len(enabled) == 0 {
		return stepResult{Status: stepTodo, Message: "No repository is being watched yet.",
			Hint: "Open the Repositories page, choose \"Add repository\", pick one the connection can see and choose which workflows run on it."}
	}
	var first stepResult
	for i, r := range enabled {
		if i >= maxCheckedRepos {
			break
		}
		res := a.checkOneRepository(ctx, r, force)
		if res.Status == stepDone {
			return res
		}
		if i == 0 {
			first = res
		}
	}
	return first
}

// storedRepository judges the repositories by their stored poll results
// alone, without asking the forge.
func (a *API) storedRepository(ctx context.Context) (stepResult, bool) {
	repos, err := a.opts.Forges.ListRepositories(ctx, forge.RepositoryFilter{})
	if err != nil {
		return stepResult{}, false
	}
	var first stepResult
	found := false
	for _, r := range repos {
		if !r.Enabled {
			continue
		}
		res := pollResult(r, nil)
		res.CheckedAt = r.LastPolledAt
		if res.Status == stepDone {
			return res, true
		}
		if !found {
			first, found = res, true
		}
	}
	return first, found
}

func (a *API) checkOneRepository(ctx context.Context, r forge.Repository, force bool) stepResult {
	name := r.Repo.FullName()
	var checks []forge.Check
	f, err := a.opts.Factory.ForConnection(ctx, r.ConnectionID)
	if err != nil {
		checks = []forge.Check{a.buildFailure(ctx, r.ConnectionID, err), skipped(forge.CheckRepoInstalled), skipped(forge.CheckRepoReadable)}
	} else if checks, err = f.VerifyRepository(ctx, r.Repo); err != nil {
		a.log.WarnContext(ctx, "setup: verifying repository failed", "repository", name, "err", err)
		checks = []forge.Check{{ID: forge.CheckRepoInstalled, Message: a.platformName(f.Kind()) + " could not be asked about " + name + " just now.", Hint: "Try again in a minute."},
			skipped(forge.CheckRepoReadable)}
	}
	out := toChecks(checks)
	if !checkOK(checks, forge.CheckRepoInstalled, forge.CheckRepoReadable) {
		return failing(out)
	}

	// The poll is what proves the whole path works (token, API calls,
	// stored cursors), so the verify route runs one now.
	if force && a.opts.Poller != nil {
		if err := a.opts.Poller.PollRepository(ctx, r.ID); err != nil {
			a.log.WarnContext(ctx, "setup: poll failed", "repository", name, "err", err)
		}
		if fresh, err := a.opts.Forges.GetRepository(ctx, r.ID); err == nil {
			r = fresh
		}
	}
	return pollResult(r, out)
}

// pollResult adds the outcome of r's last poll to the checks before it.
func pollResult(r forge.Repository, out []checkJSON) stepResult {
	name := r.Repo.FullName()
	poll := checkJSON{ID: "first_poll"}
	switch {
	case r.LastPolledAt.IsZero():
		out = append(out, checkJSON{ID: "first_poll", Message: name + " has not been checked for new activity yet.",
			Hint: "This happens automatically within a minute or two. Press Check again to do it right now."})
		return stepResult{Status: stepTodo, Message: out[len(out)-1].Message, Hint: out[len(out)-1].Hint, Checks: out}
	case r.LastError != "":
		poll.Message = "The last check of " + name + " for new activity failed."
		poll.Hint = "Open the repository on the Repositories page to see the details. Usual causes are a permission the connection lacks " +
			"(read access to contents, issues and pull requests) or the connection having lost access to the repository."
	default:
		poll.OK = true
		poll.Message = name + " is readable and was checked for new activity without problems."
	}
	out = append(out, poll)
	res := failing(out)
	if res.Status == stepDone {
		res.Message = poll.Message
	}
	return res
}

func (a *API) checkTestRun(ctx context.Context, _ bool) stepResult {
	var ok bool
	var err error
	if a.opts.TestRuns != nil {
		ok, err = a.opts.TestRuns.SuccessfulDryRun(ctx)
	}
	switch {
	case err != nil:
		return a.internalFailure(ctx, err)
	case !ok:
		return stepResult{Status: stepTodo, Message: "No test run has finished yet.",
			Hint: "Open a workflow, choose \"Dry run\" and pick a repository and a pull request or issue. Nothing is posted to the forge; you see the result in the run."}
	}
	return stepResult{Status: stepDone, Message: "A test run finished successfully.",
		Checks: []checkJSON{okCheck("dry_run", "A test run finished successfully.")}}
}
