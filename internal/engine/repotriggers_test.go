package engine

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

const repoRefDocs = "fake:oak/docs"

// twoRepos listens to new issues on oak/app and to the command b on
// oak/docs, each through a repository trigger of its own.
const twoRepos = `
name: Two
if_running: skip
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - event: issue.opened
  - repository:
      repositories: [fake:oak/docs]
      events:
        - command: b
          on: issue
          once_per: event
steps:
  - id: look
    uses: agent
    with:
      prompt: Look.
`

// saveAs saves d as written, without the harness's repository.
func (h *harness) saveAs(d *workflow.Definition) Workflow {
	h.t.Helper()
	s, err := h.e.Save(h.t.Context(), SaveRequest{Definition: d, By: "admin"})
	if err != nil {
		h.t.Fatalf("save %s: %v", d.Name, err)
	}
	return s.Workflow
}

func (h *harness) commandIn(r forge.Repo, s forge.Subject, author, body string) forge.Event {
	c := h.forge.AddComment(r, s, author, body)
	return forge.Event{Kind: forge.EventCommentCreated, Subject: s, Comment: &c}
}

// An event on a repository reaches only the repository triggers that name
// that repository: trigger 0's issue.opened on oak/app, trigger 1's command
// on oak/docs, and neither on the other repository.
func TestRepositoryTriggersListenOnlyWhereTheyName(t *testing.T) {
	h := newHarness(t)
	docs := h.addDocs()
	h.saveAs(yamlDef(t, twoRepos))

	runsOn := func(repoID string) int {
		n := 0
		for _, r := range h.runs() {
			if r.RepositoryID == repoID {
				n++
			}
		}
		return n
	}

	// issue.opened belongs to trigger 0 and so to oak/app only.
	onDocs := h.forge.AddIssue(repoDocs, "alice", "Docs issue", "")
	h.handleIn(docs, issueEvent(forge.EventIssueOpened, onDocs))
	if n := runsOn(docs.ID); n != 0 {
		t.Fatalf("issue.opened on oak/docs started %d runs, want 0", n)
	}
	onApp := h.issue("alice", "App issue", "")
	h.handle(issueEvent(forge.EventIssueOpened, onApp))
	if n := runsOn(h.repo.ID); n != 1 {
		t.Fatalf("issue.opened on oak/app started %d runs, want 1", n)
	}

	// The command b belongs to trigger 1: on oak/app it starts nothing and,
	// since no trigger there knows it, gets no answer either.
	other := h.issue("alice", "Another app issue", "")
	cmdApp := h.command(forge.IssueSubject(other.Number), "maint", "/oak b")
	h.handle(cmdApp)
	if n := runsOn(h.repo.ID); n != 1 {
		t.Fatalf("/oak b on oak/app: %d runs there, want 1", n)
	}
	for _, re := range h.forge.Reactions(repoA) {
		if re.Target.CommentID == cmdApp.Comment.ID {
			t.Errorf("/oak b on oak/app got %q, want no reaction", re.Reaction)
		}
	}

	// On oak/docs it starts a run, and a second one while that run is live
	// is refused (once per event, if_running: skip) with the confused reaction, because a
	// trigger there names it.
	h.handleIn(docs, h.commandIn(repoDocs, forge.IssueSubject(onDocs.Number), "maint", "/oak b"))
	if n := runsOn(docs.ID); n != 1 {
		t.Fatalf("/oak b on oak/docs started %d runs, want 1", n)
	}
	again := h.commandIn(repoDocs, forge.IssueSubject(onDocs.Number), "maint", "/oak b")
	h.handleIn(docs, again)
	if n := runsOn(docs.ID); n != 1 {
		t.Fatalf("a second /oak b on oak/docs: %d runs, want 1", n)
	}
	var got forge.Reaction
	for _, re := range h.forge.Reactions(repoDocs) {
		if re.Target.CommentID == again.Comment.ID {
			got = re.Reaction
		}
	}
	if got != forge.ReactionConfused {
		t.Errorf("the refused /oak b on oak/docs got %q, want confused", got)
	}
	h.settle()
	for _, r := range h.runs() {
		h.wantRun(r.ID, StateDone, "")
	}
}

// assignedOnly listens to the assignment on one repository and to new
// issues on another.
func assignedOnly(name, assignedOn, openedOn string) *workflow.Definition {
	return mustYAML(`
name: ` + name + `
triggers:
  - repository:
      repositories: [` + openedOn + `]
      events:
        - event: issue.opened
  - repository:
      repositories: [` + assignedOn + `]
      events:
        - event: issue.assigned_to_assistant
steps:
  - id: look
    uses: agent
    with:
      prompt: Look.
`)
}

func mustYAML(src string) *workflow.Definition {
	d, err := workflow.DecodeYAML([]byte(src))
	if err != nil {
		panic(err)
	}
	return d
}

// Only one enabled workflow per repository may listen to the assignment,
// judged per repository: only the triggers that name a repository count
// there.
func TestAssignmentListenerIsPerRepository(t *testing.T) {
	h := newHarness(t)
	h.addDocs()
	fix := template(t, "fix-issue")
	fix.SetRepositories(repoRefA)
	h.saveAs(fix)

	// The assignment on oak/docs only, new issues on oak/app: no conflict.
	if _, err := h.e.Save(t.Context(), SaveRequest{Definition: assignedOnly("Docs", repoRefDocs, repoRefA)}); err != nil {
		t.Fatalf("assignment on another repository: %v", err)
	}
	// The assignment on oak/app, where the fix template has it: refused,
	// also when that trigger is the second one.
	_, err := h.e.Save(t.Context(), SaveRequest{Definition: assignedOnly("App", repoRefA, repoRefDocs)})
	if !hasProblem(err, "issue.assigned_to_assistant") {
		t.Fatalf("assignment on the same repository: %v", err)
	}
	// Switched off it saves, and enabling it is refused the same way.
	off := false
	s, err := h.e.Save(t.Context(), SaveRequest{Definition: assignedOnly("App", repoRefA, repoRefDocs), Enabled: &off})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.e.SetEnabled(t.Context(), s.Workflow.ID, true); !hasProblem(err, "issue.assigned_to_assistant") {
		t.Errorf("enable with the assignment on the same repository: %v", err)
	}
}

// An enabled workflow needs a repository in each repository trigger; one
// switched off does not, and enabling it asks again.
func TestRepositoryTriggerWithoutRepository(t *testing.T) {
	const src = `
name: Draft
triggers:
  - repository:
      repositories: []
      events:
        - command: go
          on: issue
steps:
  - id: look
    uses: agent
    with:
      prompt: Look.
`
	want := []workflow.Problem{{Path: "triggers[0].repository.repositories", Message: "Choose at least one repository, or save the workflow switched off."}}
	h := newHarness(t)
	_, err := h.e.Save(t.Context(), SaveRequest{Definition: yamlDef(t, src)})
	if ps, _ := errors.AsType[workflow.Problems](err); !slices.Equal([]workflow.Problem(ps), want) {
		t.Fatalf("enabled save: %v, want %v", err, want)
	}
	if ps, _, err := h.e.Validate(t.Context(), yamlDef(t, src)); err != nil || len(ps) != 0 {
		t.Errorf("validate: %v, %v; a draft without repositories is valid", ps, err)
	}
	off := false
	s, err := h.e.Save(t.Context(), SaveRequest{Definition: yamlDef(t, src), Enabled: &off})
	if err != nil {
		t.Fatalf("save switched off: %v", err)
	}
	err = h.e.SetEnabled(t.Context(), s.Workflow.ID, true)
	if ps, _ := errors.AsType[workflow.Problems](err); !slices.Equal([]workflow.Problem(ps), want) {
		t.Fatalf("enable: %v, want %v", err, want)
	}
	if w, _ := h.e.Workflow(t.Context(), s.Workflow.ID); w.Enabled {
		t.Fatal("the refused enable switched the workflow on")
	}
	d := yamlDef(t, src)
	d.SetRepositories(repoRefA)
	if _, err := h.e.Save(t.Context(), SaveRequest{ID: s.Workflow.ID, Definition: d}); err != nil {
		t.Fatalf("save with a repository: %v", err)
	}
	if err := h.e.SetEnabled(t.Context(), s.Workflow.ID, true); err != nil {
		t.Fatalf("enable with a repository: %v", err)
	}
	// Each repository trigger is judged on its own.
	two := yamlDef(t, strings.Replace(src, "steps:", `  - repository:
      repositories: []
      events: [{event: issue.opened}]
steps:`, 1))
	two.Name = "Two"
	two.SetRepositories(repoRefA)
	_, err = h.e.Save(t.Context(), SaveRequest{Definition: two})
	if got := problemPaths(err); !slices.Equal(got, []string{"triggers[1].repository.repositories"}) {
		t.Errorf("second trigger without repositories: %v", err)
	}
}

// recordingAdder adds repositories to the harness's store, as the admin
// API does, and records what it was asked.
type recordingAdder struct {
	h       *harness
	added   []forge.Repo
	removed []string
}

func (a *recordingAdder) AddRepository(ctx context.Context, connectionID string, repo forge.Repo) (forge.Repository, error) {
	a.added = append(a.added, repo)
	return a.h.repos.CreateRepository(ctx, forge.Repository{ConnectionID: connectionID, Repo: repo, Enabled: true})
}

func (a *recordingAdder) RemoveRepository(ctx context.Context, id string) error {
	a.removed = append(a.removed, id)
	_, err := a.h.repos.DeleteRepositoryIfUnused(ctx, id)
	return err
}

func (h *harness) storedRepos() map[string]string {
	h.t.Helper()
	all, err := h.repos.ListRepositories(h.t.Context(), forge.RepositoryFilter{})
	if err != nil {
		h.t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range all {
		out[r.Repo.FullName()] = r.ID
	}
	return out
}

// onDocs listens on oak/docs, which the forge lists but nobody added.
func onDocs(name, extra string) *workflow.Definition {
	return mustYAML(`
name: ` + name + `
triggers:
  - repository:
      repositories: [fake:oak/docs]
      events:
        - command: look
          on: issue
steps:
  - id: look
    uses: agent
    with:
      prompt: Look.
` + extra)
}

// A save that names a repository its connection can see but nobody added
// adds it through the request's adder, after every other check passed, and
// takes it back when the save fails after all.
func TestSaveAddsRepositoriesItNames(t *testing.T) {
	setup := func(t *testing.T) (*harness, *recordingAdder) {
		h := newHarness(t)
		h.forge.AddRepo(repoDocs)
		return h, &recordingAdder{h: h}
	}

	t.Run("added", func(t *testing.T) {
		h, add := setup(t)
		if ps, _, err := h.e.Validate(t.Context(), onDocs("Look", "")); err != nil || len(ps) != 0 {
			t.Fatalf("validate: %v, %v", ps, err)
		}
		if _, ok := h.storedRepos()["oak/docs"]; ok {
			t.Fatal("validate added the repository")
		}
		s, err := h.e.Save(t.Context(), SaveRequest{Definition: onDocs("Look", ""), Repositories: add})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(add.added, []forge.Repo{repoDocs}) || len(add.removed) != 0 {
			t.Fatalf("added %v, removed %v", add.added, add.removed)
		}
		id := h.storedRepos()["oak/docs"]
		ids, err := h.e.RepositoryIDs(t.Context(), s.Workflow.ID)
		if err != nil || !slices.Equal(ids, []string{id}) {
			t.Fatalf("repositories %v (%v), want [%s]", ids, err, id)
		}
		// The workflow listens there at once.
		docs, err := h.repos.GetRepository(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		h.forge.SetPermission(repoDocs, "maint", forge.PermissionWrite)
		is := h.forge.AddIssue(repoDocs, "alice", "Docs", "")
		h.handleIn(docs, h.commandIn(repoDocs, forge.IssueSubject(is.Number), "maint", "/oak look"))
		if r := h.only(); r.RepositoryID != id {
			t.Errorf("run on %s, want %s", r.RepositoryID, id)
		}
	})

	t.Run("without an adder", func(t *testing.T) {
		h, _ := setup(t)
		_, err := h.e.Save(t.Context(), SaveRequest{Definition: onDocs("Look", "")})
		if !hasProblem(err, "has not been added") || !slices.Equal(problemPaths(err), []string{"triggers[0].repository.repositories[0]"}) {
			t.Errorf("save: %v", err)
		}
	})

	for _, tt := range []struct {
		name, extra, want string
	}{
		{"one the account cannot see", "      repository: fake:oak/nope\n", "cannot see"},
		{"another problem", "  - id: look\n    uses: agent\n    with:\n      prompt: Again.\n", "look"},
	} {
		t.Run(tt.name+" adds nothing", func(t *testing.T) {
			h, add := setup(t)
			_, err := h.e.Save(t.Context(), SaveRequest{Definition: onDocs("Look", tt.extra), Repositories: add})
			if !hasProblem(err, tt.want) {
				t.Errorf("save: %v, want a problem with %q", err, tt.want)
			}
			if len(add.added) != 0 {
				t.Errorf("added %v", add.added)
			}
		})
	}

	for _, tt := range []struct {
		name  string
		first func(h *harness)
		d     func(t *testing.T) *workflow.Definition
		want  string
	}{
		{"name taken", func(h *harness) {
			d := yamlDef(h.t, noteFlow)
			d.Name = "Look"
			h.save(d)
		}, func(*testing.T) *workflow.Definition { return onDocs("Look", "") }, "named"},
		{"assignment conflict", func(h *harness) {
			h.save(template(h.t, "fix-issue"))
		}, func(t *testing.T) *workflow.Definition {
			d := template(t, "fix-issue")
			d.Name = "Fix two"
			d.SetRepositories(repoRefA, repoRefDocs)
			return d
		}, "issue.assigned_to_assistant"},
	} {
		t.Run(tt.name+" takes it back", func(t *testing.T) {
			h, add := setup(t)
			tt.first(h)
			_, err := h.e.Save(t.Context(), SaveRequest{Definition: tt.d(t), Repositories: add})
			if !hasProblem(err, tt.want) {
				t.Fatalf("save: %v, want a problem with %q", err, tt.want)
			}
			if len(add.added) != 1 || len(add.removed) != 1 {
				t.Fatalf("added %v, removed %v", add.added, add.removed)
			}
			if _, ok := h.storedRepos()["oak/docs"]; ok {
				t.Error("the repository the failed save added is still there")
			}
		})
	}
}

// start_workflow starts a target only through a repository trigger that
// names the run's repository and listens to workflow.started.
func TestStartWorkflowFollowsRepositoryTriggers(t *testing.T) {
	for _, tt := range []struct {
		name     string
		triggers string
		started  bool
	}{
		{"named with workflow.started", `
  - repository:
      repositories: [fake:oak/app]
      events: [{command: ask, on: issue}, {event: workflow.started}]`, true},
		{"workflow.started on another repository", `
  - repository:
      repositories: [fake:oak/app]
      events: [{command: ask, on: issue}]
  - repository:
      repositories: [fake:oak/docs]
      events: [{event: workflow.started}]`, false},
		{"not on the repository at all", `
  - repository:
      repositories: [fake:oak/docs]
      events: [{command: ask, on: issue}, {event: workflow.started}]`, false},
		{"second trigger names it", `
  - repository:
      repositories: [fake:oak/docs]
      events: [{command: ask, on: issue}]
  - repository:
      repositories: [fake:oak/app]
      events: [{event: workflow.started}]`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.addDocs()
			ask := h.saveAs(yamlDef(t, "name: Ask\ntriggers:"+tt.triggers+"\nsteps:\n  - id: answer\n    uses: agent\n    with:\n      prompt: Answer.\n"))
			h.save(yamlDef(t, goFlow))
			is := h.issue("alice", "Question", "")
			h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak go"))
			h.settle()
			var asked, caller []Run
			for _, r := range h.runs() {
				if r.WorkflowID == ask.ID {
					asked = append(asked, r)
				} else {
					caller = append(caller, r)
				}
			}
			if len(caller) != 1 {
				t.Fatalf("%d caller runs", len(caller))
			}
			st := h.steps(caller[0].ID)[0]
			if tt.started {
				if len(asked) != 1 || st.State != StateDone {
					t.Errorf("%d runs of Ask, start step %s %q; want one run", len(asked), st.State, st.Error)
				}
				return
			}
			if len(asked) != 0 || st.State != StateSkipped {
				t.Errorf("%d runs of Ask, start step %s; want skipped and none", len(asked), st.State)
			}
		})
	}
}

// An admin's run and a backfill need a repository trigger that names the
// repository.
func TestManualRunsNeedARepositoryTrigger(t *testing.T) {
	h := newHarness(t)
	h.addDocs()
	d := yamlDef(t, askFlow)
	d.SetRepositories(repoRefDocs)
	w := h.saveAs(d)
	is := h.issue("alice", "Question", "")
	_, err := h.e.Start(t.Context(), StartRequest{WorkflowID: w.ID, RepositoryID: h.repo.ID, Subject: forge.IssueSubject(is.Number), By: "admin"})
	if se, ok := errors.AsType[*StateError](err); !ok || !strings.Contains(se.Msg, "does not run on this repository") {
		t.Errorf("start: %v", err)
	}
	_, err = h.e.Backfill(t.Context(), BackfillRequest{WorkflowID: w.ID, RepositoryID: h.repo.ID, Numbers: []int{is.Number}, By: "admin"})
	if se, ok := errors.AsType[*StateError](err); !ok || !strings.Contains(se.Msg, "does not run on this repository") {
		t.Errorf("backfill: %v", err)
	}
	if n := len(h.runs()); n != 0 {
		t.Errorf("%d runs", n)
	}
}

// The visibility check judges a run on every repository any repository
// trigger listens to: a private repository in the second trigger whose
// run writes into a public one is refused like one in the first.
func TestVisibilitySeesEveryRepositoryTrigger(t *testing.T) {
	second := `
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: fix
          on: issue
steps:`
	for _, tt := range []struct {
		name    string
		second  bool
		allow   bool
		refused bool
	}{
		{"public only", false, false, false},
		{"private in the second trigger", true, false, true},
		{"allowed", true, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.addDocs()
			h.forge.SetPrivate(repoA, true)
			d := yamlDef(t, docsFlow)
			d.SetRepositories(repoRefDocs)
			if tt.second {
				d = yamlDef(t, strings.Replace(docsFlow, "steps:", second, 1))
				d.SetRepositories(repoRefDocs)
			}
			d.AllowPrivateToPublic = tt.allow
			_, err := h.e.Save(t.Context(), SaveRequest{Definition: d})
			if got := hasProblem(err, "allow_private_to_public"); got != tt.refused {
				t.Errorf("save: %v, want refused %v", err, tt.refused)
			}
			if !tt.refused && err != nil {
				t.Errorf("save: %v", err)
			}
		})
	}
}

// A version stored in the older form (top-level repositories, matchers
// directly under triggers) still decodes: its run goes on, and the
// workflow keeps listening through the lifted trigger at index 0.
func TestOlderFormVersionStillRuns(t *testing.T) {
	h := newHarness(t)
	w := h.save(yamlDef(t, askFlow))
	is := h.issue("alice", "Question", "")
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak ask"))
	r := h.only()

	var raw string
	if err := h.db.QueryRowContext(t.Context(), `SELECT definition FROM workflow_versions WHERE workflow_id = ? AND version = 1`, w.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var def map[string]any
	if err := json.Unmarshal([]byte(raw), &def); err != nil {
		t.Fatal(err)
	}
	var stored struct {
		Triggers []struct {
			Repository map[string]any `json:"repository"`
		} `json:"triggers"`
	}
	if err := json.Unmarshal([]byte(raw), &stored); err != nil || len(stored.Triggers) != 1 || stored.Triggers[0].Repository == nil {
		t.Fatalf("stored definition %s (%v)", raw, err)
	}
	trig := stored.Triggers[0].Repository
	def["repositories"] = trig["repositories"]
	def["triggers"] = trig["events"]
	old, err := json.Marshal(def)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(old), `"repository"`) {
		t.Fatalf("not the older form: %s", old)
	}
	if _, err := h.db.ExecContext(t.Context(), `UPDATE workflow_versions SET definition = ? WHERE workflow_id = ? AND version = 1`,
		string(old), w.ID); err != nil {
		t.Fatal(err)
	}
	h.rebuild()

	h.settle()
	h.wantRun(r.ID, StateDone, "")
	got, err := h.e.Workflow(t.Context(), w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if refs := got.Definition.ListenedRepositories(); !slices.Equal(refs, []string{repoRefA}) {
		t.Errorf("listened repositories %v", refs)
	}
	next := h.issue("alice", "Another", "")
	h.handle(h.command(forge.IssueSubject(next.Number), "maint", "/oak ask"))
	h.settle()
	if n := len(h.runs()); n != 2 {
		t.Errorf("%d runs after a second command, want 2", n)
	}
}

// A connection's name is what its owner typed, spaces and colons included,
// and a reference to one of its repositories saves and resolves like any.
func TestSaveResolvesConnectionNamesWithSpacesAndColons(t *testing.T) {
	for _, name := range []string{"GitHub App", "team: prod"} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			conn, err := h.repos.CreateConnection(t.Context(), forge.ConnectionInput{Name: name, Kind: forgetest.Kind,
				BaseURL: "https://forge.example/api", Secret: []byte("key")})
			if err != nil {
				t.Fatal(err)
			}
			repo, err := h.repos.CreateRepository(t.Context(), forge.Repository{ConnectionID: conn.ID, Repo: repoA, Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			def := mustYAML(`
name: Spaces
triggers:
  - repository:
      repositories: ["` + name + `:oak/app"]
      events:
        - command: look
          on: issue
steps:
  - id: look
    uses: agent
    with:
      prompt: Look.
`)
			s, err := h.e.Save(t.Context(), SaveRequest{Definition: def})
			if err != nil {
				t.Fatal(err)
			}
			ids, err := h.e.RepositoryIDs(t.Context(), s.Workflow.ID)
			if err != nil || !slices.Equal(ids, []string{repo.ID}) {
				t.Fatalf("repositories %v (%v), want [%s]", ids, err, repo.ID)
			}
		})
	}
}
