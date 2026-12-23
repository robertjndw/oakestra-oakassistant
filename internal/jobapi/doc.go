// Package jobapi is the wire contract between the server and a runner
// container: the job spec, the result envelope, progress events, the
// routes under /internal/v1/jobs/{id}/ and the environment a job service
// gets. It also holds the small HTTP client the runner uses.
//
// It imports nothing from this module, so cmd/oas-runner can depend on it
// without pulling in the store, the forge clients or the Oakestra client.
//
// A job service's environment carries only the server's public URL, the
// job id and a random per-job start token (EnvPublicURL, EnvJobID,
// EnvJobToken). The SLA environment is readable by other Oakestra users,
// so the start token is good for one GET spec only: the answer carries a
// session token (Spec.SessionToken) that Client keeps in memory and sends
// on every later call, and a second GET spec with the start token stops
// the job. The server stores only sha256 hashes and clears them when the
// job ends or its result is accepted. Everything else (clone credentials,
// prompts, the model) comes from GET spec; the LLM API key never reaches
// the runner, which talks to the server's LLM proxy with the session token
// as its bearer.
//
// Spec.Workspace is "" (check out Repo) or WorkspaceNone (nothing to check
// out: Repo is empty and there is no clone token). The client sends
// HeaderCapabilities with Capabilities on every call; the server serves a
// spec without a workspace only to a runner that lists
// CapabilityWorkspaceNone, and a spec whose kit inputs carry an author's
// own task (a step's changed prompt) only to one that lists
// CapabilityCustomPrompt; an agent step that shows the repository's labels
// needs CapabilityRepositoryLabels.
//
// A job given a decision model at launch gets Spec.Decisions; the runner
// asks it through RouteDecide (Client.Decide), again only with the session
// token. The question and answer types mirror llm's so the wire contract
// stays in this standard-library-only package, and
// DecideRequest.Validate holds the caps the proxy enforces (choice, yes/no
// or score questions only, at most MaxDecisionQuestions).
//
// Spec.Limits carries the limits the server fixed at launch: the steps,
// the context size the agent compacts against, the output cap per request
// and the tokens left under the job's ceiling. An incomplete result names
// which limit ended it (ErrorSteps, ErrorBudget), apart from the
// endpoint's own quota (ErrorQuota) and a request the endpoint refused as
// invalid (ErrorRequest), so the server can say what to change.
//
// A job whose tool set edits (ToolSetEdit, ToolSetEditRun) never gets a
// forge write token. Its runner posts the files that differ from the
// commit it checked out as one ChangeSet through RouteChanges
// (Client.PostChanges: session token, at most once per attempt, at most
// MaxChangesBytes) and only then the result, whose Transcript.ChangedFiles
// is the runner's count; the server commits. An empty change set is
// posted as such. Paths follow CheckChangePath, which the server applies
// again, modes are ModeFile or ModeExecutable, and a job over
// Limits.MaxChangedFiles or the runner's size caps ends as incomplete with
// ErrorChanges instead of posting part of its work. Spec.Phase names the
// step of a step type that runs as several jobs.
package jobapi
