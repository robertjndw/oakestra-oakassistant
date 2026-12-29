# Extending

How to add a forge, a step type or a trigger. The import rules and invariants are in
[AGENTS.md](../AGENTS.md).

## Another forge

To support GitLab, Gitea or Forgejo, write one adapter package under
`internal/forge/<name>` and register its driver in `cmd/oas-server`
(`forge.NewFactory(forges, nil, logger, github.Driver, <name>.Driver)`); nothing else in the
core changes. The package exports a `forge.Kind` and a `forge.Driver`: `Platform()` describes
the connection (name, what a connection is there, default API base, the admin-entered fields
kept in the connection's `config`, the one sealed secret, whether a stand-in account makes
sense), `Validate` checks a connection without network calls and starts every message with the
field's key, and `New` builds a `forge.Forge` (polling with cursors and, where possible, ETags;
reads; the writes; `Capabilities()`; `VerifyConnection` and `VerifyRepository` with
plain-language checks). What the adapter learns from the platform goes into the connection's
driver state through `forge.Settings.UpdateState`. Optional interfaces add a registration flow
from the setup page (`forge.Registrar`), install links and accounts (`forge.Installer`) and the
setup checklist's wording and error hints (`forge.Guide`); without them the admin API uses
neutral text. Everything above the forge layer branches on `Capabilities` (including
`Suggestions` and `MaxCommentRunes`), never on the kind. Errors must wrap the sentinels in
`internal/forge` (`ErrNotFound`, `ErrUnauthorized`, ...) or be a `*forge.RateLimitError`.
`CloneCredentials` must return a clone URL plus a short-lived read-only token and the user name
git sends with it as basic authentication. The admin API lists the registered platforms under
`GET /admin/v1/platforms` and the UI builds the connection form from that, so a token-based
platform needs no frontend code. `internal/forge/forgetest` has the in-memory fake the other
packages test against; its `Driver` is a minimal token-style adapter. See "Adding a platform" in
`internal/forge/doc.go`.

## Another step type

Write a package under `internal/steps/<name>` that exports its
`steps.Block`: the catalog entry (`workflow.StepType`: id, kind, title, category, a lucide icon
name, what a run needs, its inputs with types, defaults and bounds, its outputs and outcomes;
shared inputs such as `workflow.InstructionsInput` are in `internal/workflow/inputs.go`) beside
the implementation. Then add one line to `Steps` in `internal/blocks`, which builds the catalog
and the registry the server runs and checks that every block has a unique id, an implementation
of its kind and a description for every input and output. The line's place matters: the catalog
lists step types in that order, grouped by category (the constants in
`internal/workflow/catalog.go`, such as `CategoryRepository`), and `TestCatalogOrder` pins it, so
update it there. A step type that writes to the forge must also be decided in `TestChangesFlag`
(`Changes: true` when it does more than comment or review, else listed there). The frontend keeps a
copy of the catalog in `frontend/addon/test/catalog.json`: regenerate it with `go test
./internal/blocks -run FrontendCatalog -update` and review the diff. An agent step type
implements `steps.AgentStep`: the runner half goes into `internal/kit` (a `Kit`: id, result
JSON Schema, prompt over the checkout, registered in `kit.go`), and the server half
(`Prepare`, `ResultSchema`, `Finalize`) turns the validated result into outputs. An action step
type implements `steps.ActionStep`: `Run` writes to the forge, saves a claim before it writes
and returns a preview in a dry run. A step type whose jobs come in kinds names the phase and uses a
`kit.PhasedKit` for a prompt per phase. One that must notice what the forge reports through
no event (a reaction, a review) is found by watching: the catalog marks the event as watched, and
the engine's watcher reads it after each poll. A step type that changes code asks for an editing
tool set in `Prepared.ToolSet` and never commits in the runner: an action step commits the
uploaded change set (`Env.Changes`); `internal/steps/fix` is the example. The editor, the
templates and the validation read the catalog, so no UI code is needed for a new step type.
A new built-in workflow goes into `internal/workflow/templates/*.yaml`, and its id needs an entry
in `templateCategories` in `internal/workflow/templates.go` (a test fails without one).
`AGENTS.md` lists the import rules that keep the runner free of server code and secrets.

A worked example, an action that adds a reaction to the run's item:

```go
// internal/steps/react/react.go
package react

type React struct{}

func (React) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	content, _ := env.Inputs["content"].(string)
	if env.Run.DryRun {
		return steps.Result{Preview: &steps.Preview{Kind: "reaction", Title: content}}, nil
	}
	var done struct{ Done bool }
	if _, err := claim.Load(&done); err != nil || done.Done {
		return steps.Result{}, err // a replay after a crash does not react twice
	}
	if err := claim.Save(ctx, struct{ Done bool }{true}); err != nil {
		return steps.Result{}, err // ErrStopped: the run was cancelled, write nothing
	}
	return steps.Result{Note: "Reacted."}, env.Forge.AddReaction(ctx, env.Repository.Repo,
		forge.ReactionTarget{Subject: env.Item.Subject}, forge.Reaction(content))
}

func Block() steps.Block {
	return steps.Block{Impl: React{}, Type: workflow.StepType{ID: "forge.react", Kind: workflow.KindAction,
		Title: "React", Category: workflow.CategoryRepository, Icon: "smile", Needs: workflow.NeedsItem, Writes: true,
		Description: "Adds a reaction to the run's item.",
		Inputs: []workflow.Input{{Name: "content", Type: workflow.TypeString, Literal: true, Required: true,
			Enum: []string{"+1", "eyes", "rocket"}, Description: "The reaction."}}}}
}
```

and `react.Block(),` in `Steps` in `internal/blocks/blocks.go`. A step that calls an outside
service goes through `env.Integrations` and `steps.SendOnce` instead of a claim of its own
(`internal/steps/httpreq`). A reaction does not change the repository, so
the example would be listed in `TestChangesFlag` beside the steps that write only a comment or a review.

## Another trigger without an item

It is a package under `internal/triggers/<name>` that exports a
`triggers.Block`: the event's catalog entry (`workflow.EventType` with `Category:
workflow.CategoryGeneral`, a `Source`, its `with` inputs and its `event.*` fields) and a
`triggers.Trigger` (`CheckInputs` judges its `with` beyond what the catalog says, `Manual` builds
the fields of a run an admin starts by hand). It starts runs only through the engine's
`triggers.Host` (`Start` with the workflow, the trigger's key, a dedupe scope and the fields), never
through the database, so dedupe, caps and `if_running` stay in one place. A trigger that fires on a
clock also implements `triggers.Scheduled` (`Next`); one called from outside implements
`triggers.Addressed` (and `triggers.Secretive` for a credential). For example, a trigger that fires
when a file appears in a bucket would poll in its own runner, like `schedule.Runner`, and call
`Host.Start` with the object's name as the scope, so a file never starts two runs. Add one line to
`Triggers` in `internal/blocks/blocks.go`; the catalog, the editor and validation pick the event up
from there.
