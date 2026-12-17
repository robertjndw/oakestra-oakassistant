package forgeact

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/fixplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

const base = forgetest.DefaultHeadSHA

func changeSet(paths ...string) *jobapi.ChangeSet {
	cs := &jobapi.ChangeSet{BaseSHA: base}
	for _, p := range paths {
		cs.Files = append(cs.Files, jobapi.FileChange{Path: p, Mode: jobapi.ModeFile, Content: []byte("package x\n")})
	}
	return cs
}

// pullEnv is the env of a forge.open_pull step on issue #1 whose changes
// value reads cs.
func pullEnv(t *testing.T, cs *jobapi.ChangeSet) (*forgetest.Fake, steps.Env) {
	t.Helper()
	f, env, is := setup(t)
	f.SetPermission(repoA, "maint", forge.PermissionWrite)
	f.SetLabels(repoA, forge.Label{Name: "Bot"})
	env.Target, env.TargetForge = env.Repository, f
	env.Changes = func(context.Context, any) (*steps.Changes, error) {
		return &steps.Changes{Set: cs, Repository: env.Repository.ID}, nil
	}
	env.Data = map[string]any{"item": map[string]any{"kind": "issue", "number": int64(is.Number), "repository": env.RepositoryRef}}
	return f, env
}

// pullInputs resolves the step's inputs as the engine does.
func pullInputs(t *testing.T, with map[string]any) map[string]any {
	t.Helper()
	typ, ok := testCatalog(t).Step(OpenPullStep)
	if !ok {
		t.Fatal("no forge.open_pull in the catalog")
	}
	all := map[string]any{"changes": map[string]any{"kind": "changes", "job_id": "j1", "base_sha": base, "files": int64(1)},
		"title": "fix: stop the loop", "body": "Closes #1\n", "issue": map[string]any{"kind": "issue", "number": int64(1), "repository": "fake:oak/app"}}
	for k, v := range with {
		if v == nil {
			delete(all, k)
			continue
		}
		all[k] = v
	}
	in, err := workflow.ResolveInputs(typ, all, nil)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func TestOpenPull(t *testing.T) {
	f, env := pullEnv(t, changeSet("internal/auth/retry.go"))
	in := pullInputs(t, map[string]any{"pr_labels": []any{"Bot", "made-up"}, "reviewer": "maint"})
	m := &memClaim{}
	res, err := run(t, NewOpenPull(), env, in, map[string]steps.Provenance{"title": steps.ProvRendered, "body": steps.ProvRendered}, m)
	if err != nil {
		t.Fatal(err)
	}
	pulls := f.OpenedPulls(repoA)
	if len(pulls) != 1 {
		t.Fatalf("pulls = %+v", pulls)
	}
	p := pulls[0]
	if p.HeadRef != "oakassistant/issue-1" || p.BaseRef != "main" || !p.Draft || p.Title != "fix: stop the loop" ||
		!slices.Equal(p.Labels, []string{"Bot"}) || !slices.Equal(p.RequestedReviewers, []string{"maint"}) {
		t.Errorf("pull = %+v", p)
	}
	c := f.Commits(repoA)
	if len(c) != 1 || c[0].Parent != base || c[0].Branch != "oakassistant/issue-1" || c[0].Message != "fix: stop the loop\n\nCloses #1\n" {
		t.Errorf("commits = %+v", c)
	}
	if res.Watch == nil || res.Watch.Pull != p.Number || res.Outputs["branch"] != "oakassistant/issue-1" || res.Outputs["number"] != int64(p.Number) {
		t.Errorf("result = %+v", res)
	}
	pull, _ := res.Outputs["pull"].(map[string]any)
	if pull["head_ref"] != "oakassistant/issue-1" || pull["repository"] != "fake:oak/app" || pull["by_assistant"] != true {
		t.Errorf("pull output = %+v", pull)
	}
	if res.Preview == nil || !slices.Contains(res.Preview.Notes, "The repository has no label `made-up`, so it was left out.") && len(res.Preview.Notes) == 0 {
		t.Errorf("preview = %+v", res.Preview)
	}
	// Run again with the claim: nothing is written twice.
	if _, err := run(t, NewOpenPull(), env, in, nil, m); err != nil {
		t.Fatal(err)
	}
	if len(f.Commits(repoA)) != 1 || len(f.OpenedPulls(repoA)) != 1 || f.Calls("AddLabels") != 1 || f.Calls("RequestReviewers") != 1 {
		t.Errorf("a rerun wrote again: commits %d, pulls %d, labels %d, reviewers %d",
			len(f.Commits(repoA)), len(f.OpenedPulls(repoA)), f.Calls("AddLabels"), f.Calls("RequestReviewers"))
	}
}

// TestOpenPullRefusesChanges: the step checks the files itself, whatever made
// them.
func TestOpenPullRefusesChanges(t *testing.T) {
	link := changeSet("a.go")
	link.Files[0].Mode = "120000"
	tests := []struct {
		name string
		cs   *jobapi.ChangeSet
		with map[string]any
		want string
	}{
		{"empty", &jobapi.ChangeSet{BaseSHA: base}, nil, fixplan.ReasonNoChange},
		{"gone", nil, nil, "The changed files are no longer available, so nothing was committed."},
		{"protected by default", changeSet("a.go", ".github/workflows/ci.yml"), map[string]any{"protected_paths": nil},
			"The change touches `.github/workflows/ci.yml`, which is protected in this repository."},
		{"protected in another case", changeSet(".GitHub/x"), nil, "The change touches `.GitHub/x`, which is protected in this repository."},
		{"protected by the input", changeSet("docs/x.md"), map[string]any{"protected_paths": []any{"docs/"}},
			"The change touches `docs/x.md`, which is protected in this repository."},
		{"too many", changeSet("a", "b", "c"), map[string]any{"max_changed_files": int64(2)}, "The change touches 3 files, more than the 2 allowed here."},
		{"not a file", link, nil, "The change holds something other than a regular file (`a.go`)."},
		{"unsafe path", changeSet("../etc/passwd"), nil, "The change names a path that cannot be committed (`../etc/passwd`)."},
		{"git directory", changeSet("x/.git/config"), nil, "The change names a path that cannot be committed (`x/.git/config`)."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, env := pullEnv(t, tt.cs)
			_, err := run(t, NewOpenPull(), env, pullInputs(t, tt.with), nil, &memClaim{})
			fe, ok := errors.AsType[*steps.FailError](err)
			if !ok || fe.Reason != tt.want {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if f.Calls("CommitFiles")+f.Calls("OpenPull") != 0 {
				t.Error("a refused change reached the forge")
			}
		})
	}
}

// TestOpenPullBranches is the branch half of TestOpenPullBranches: taken names
// are skipped, all taken fails, a branch created after the look is a conflict
// and never overwritten, the default branch is never a candidate, and a forge
// without write access fails with the sentence.
func TestOpenPullBranches(t *testing.T) {
	t.Run("taken names are skipped", func(t *testing.T) {
		f, env := pullEnv(t, changeSet("a.go"))
		f.SetBranch(repoA, "oakassistant/issue-1", "c0ffee")
		if _, err := run(t, NewOpenPull(), env, pullInputs(t, nil), nil, &memClaim{}); err != nil {
			t.Fatal(err)
		}
		if b := f.Branches(repoA); b["oakassistant/issue-1"] != "c0ffee" || b["oakassistant/issue-1-2"] == "" {
			t.Errorf("branches = %v", b)
		}
	})
	t.Run("all taken", func(t *testing.T) {
		f, env := pullEnv(t, changeSet("a.go"))
		for _, n := range fixplan.BranchNames("oakassistant/issue-1") {
			f.SetBranch(repoA, n, "c0ffee")
		}
		_, err := run(t, NewOpenPull(), env, pullInputs(t, nil), nil, &memClaim{})
		fe, ok := errors.AsType[*steps.FailError](err)
		if !ok || !strings.Contains(fe.Reason, "all exist already") || f.Calls("CommitFiles") != 0 {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("created after the look", func(t *testing.T) {
		f, env := pullEnv(t, changeSet("a.go"))
		f.FailNext("CommitFiles", forge.ErrConflict)
		m := &memClaim{}
		_, err := run(t, NewOpenPull(), env, pullInputs(t, nil), nil, m)
		fe, ok := errors.AsType[*steps.FailError](err)
		if !ok || fe.Reason != fixplan.ReasonForeignBranch("oakassistant/issue-1") {
			t.Fatalf("err = %v", err)
		}
		if f.Calls("OpenPull") != 0 || !strings.Contains(string(m.raw), `"branch":"oakassistant/issue-1"`) {
			t.Errorf("opened %d, claim %s", f.Calls("OpenPull"), m.raw)
		}
		// The branch is somebody else's: a retry leaves it alone and takes
		// the next name.
		f.SetBranch(repoA, "oakassistant/issue-1", "c0ffee")
		if _, err := run(t, NewOpenPull(), env, pullInputs(t, nil), nil, m); err != nil {
			t.Fatal(err)
		}
		ps := f.OpenedPulls(repoA)
		if len(ps) != 1 || ps[0].HeadRef != "oakassistant/issue-1-2" || f.Branches(repoA)["oakassistant/issue-1"] != "c0ffee" {
			t.Errorf("pulls %+v, branches %v", ps, f.Branches(repoA))
		}
	})
	t.Run("changes made again", func(t *testing.T) {
		// The pull request was refused and the run retried, which makes the
		// changes again in a new job.
		f, env := pullEnv(t, changeSet("a.go"))
		f.FailNext("OpenPull", forge.ErrForbidden)
		m := &memClaim{}
		if _, err := run(t, NewOpenPull(), env, pullInputs(t, nil), nil, m); err == nil {
			t.Fatal("the refused pull request did not fail the step")
		}
		again := changeSet("b.go")
		env.Changes = func(context.Context, any) (*steps.Changes, error) {
			return &steps.Changes{Set: again, Repository: env.Repository.ID}, nil
		}
		in := pullInputs(t, map[string]any{"changes": map[string]any{"kind": "changes", "job_id": "j2", "base_sha": base, "files": int64(1)}})
		if _, err := run(t, NewOpenPull(), env, in, nil, m); err != nil {
			t.Fatal(err)
		}
		cs, ps := f.Commits(repoA), f.OpenedPulls(repoA)
		if len(cs) != 2 || len(ps) != 1 || ps[0].HeadSHA != cs[1].SHA || cs[1].Changed[0].Path != "b.go" {
			t.Errorf("commits %+v, pulls %+v", cs, ps)
		}
	})
	t.Run("claimed branch after a crash", func(t *testing.T) {
		// The branch moved to the commit the claim announced, and the crash
		// came before that was recorded.
		f, env := pullEnv(t, changeSet("a.go"))
		f.SetBranch(repoA, "oakassistant/issue-1", "c0ffee")
		m := &memClaim{raw: []byte(`{"branch":"oakassistant/issue-1","job":"j1","made":"c0ffee"}`)}
		if _, err := run(t, NewOpenPull(), env, pullInputs(t, nil), nil, m); err != nil {
			t.Fatal(err)
		}
		if f.Calls("CommitFiles") != 0 || len(f.OpenedPulls(repoA)) != 1 || f.OpenedPulls(repoA)[0].HeadRef != "oakassistant/issue-1" {
			t.Errorf("commits %d, pulls %+v", f.Calls("CommitFiles"), f.OpenedPulls(repoA))
		}
	})
	t.Run("default branch", func(t *testing.T) {
		f, env := pullEnv(t, changeSet("a.go"))
		f.SetDefaultBranch(repoA, forge.Branch{Name: "oakassistant/issue-1", SHA: base})
		if _, err := run(t, NewOpenPull(), env, pullInputs(t, nil), nil, &memClaim{}); err != nil {
			t.Fatal(err)
		}
		for _, c := range f.Commits(repoA) {
			if c.Branch == "oakassistant/issue-1" {
				t.Errorf("committed to the default branch: %+v", c)
			}
		}
	})
	t.Run("forbidden", func(t *testing.T) {
		f, env := pullEnv(t, changeSet("a.go"))
		f.FailNext("CommitFiles", forge.ErrForbidden)
		_, err := run(t, NewOpenPull(), env, pullInputs(t, nil), nil, &memClaim{})
		fe, ok := errors.AsType[*steps.FailError](err)
		if !ok || fe.Reason != fixplan.ReasonForbidden {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("no commits on this forge", func(t *testing.T) {
		f, env := pullEnv(t, changeSet("a.go"))
		caps := f.Capabilities()
		caps.Commits = false
		f.SetCapabilities(caps)
		_, err := run(t, NewOpenPull(), env, pullInputs(t, nil), nil, &memClaim{})
		fe, ok := errors.AsType[*steps.FailError](err)
		if !ok || fe.Reason != noCommits || f.Calls("CommitFiles") != 0 {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("another repository", func(t *testing.T) {
		_, env := pullEnv(t, changeSet("a.go"))
		env.Target.ID = "r2"
		_, err := run(t, NewOpenPull(), env, pullInputs(t, nil), nil, &memClaim{})
		fe, ok := errors.AsType[*steps.FailError](err)
		if !ok || fe.Reason != otherRepo {
			t.Fatalf("err = %v", err)
		}
	})
	// The job's record decides, not the step's target: changes made in
	// another repository never land in the run's, and a set whose job
	// recorded no checkout is refused too.
	for name, from := range map[string]string{"changes from another repository": "r2", "changes of unknown origin": ""} {
		t.Run(name, func(t *testing.T) {
			f, env := pullEnv(t, changeSet("a.go"))
			cs := changeSet("a.go")
			env.Changes = func(context.Context, any) (*steps.Changes, error) {
				return &steps.Changes{Set: cs, Repository: from}, nil
			}
			_, err := run(t, NewOpenPull(), env, pullInputs(t, nil), nil, &memClaim{})
			fe, ok := errors.AsType[*steps.FailError](err)
			if !ok || fe.Reason != otherRepo || f.Calls("CommitFiles") != 0 || f.Calls("GetBranch") != 0 {
				t.Fatalf("err = %v, commits %d", err, f.Calls("CommitFiles"))
			}
		})
	}
}

// TestOpenPullInAnotherRepository: changes made in a repository other than
// the run's are committed there, under a claimed run branch (the issue
// belongs to the run's repository, so it names no branch), with that
// repository's labels and default branch; the run's repository is not
// written.
func TestOpenPullInAnotherRepository(t *testing.T) {
	f, env := pullEnv(t, changeSet("docs/a.md"))
	docs := forge.Repo{Owner: "oak", Name: "docs"}
	f.AddRepo(docs)
	f.SetDefaultBranch(docs, forge.Branch{Name: "trunk", SHA: base})
	f.SetLabels(docs, forge.Label{Name: "Docs"})
	env.Target = forge.Repository{ID: "r2", ConnectionID: "c1", Repo: docs}
	env.Changes = func(context.Context, any) (*steps.Changes, error) {
		return &steps.Changes{Set: changeSet("docs/a.md"), Repository: "r2"}, nil
	}
	in := pullInputs(t, map[string]any{"repository": "fake:oak/docs", "pr_labels": []any{"Docs", "Bot"}})
	m := &memClaim{}
	res, err := run(t, NewOpenPull(), env, in, nil, m)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(f.OpenedPulls(repoA)) + len(f.Commits(repoA)); n != 0 {
		t.Errorf("the run's repository got %d writes", n)
	}
	ps := f.OpenedPulls(docs)
	if len(ps) != 1 || ps[0].BaseRef != "trunk" || !strings.HasPrefix(ps[0].HeadRef, "oakassistant/run-") ||
		!slices.Equal(ps[0].Labels, []string{"Docs"}) {
		t.Fatalf("pulls %+v", ps)
	}
	pull, _ := res.Outputs["pull"].(map[string]any)
	if pull["repository"] != "fake:oak/docs" || res.Watch == nil || res.Watch.Pull != ps[0].Number {
		t.Errorf("outputs %+v watch %+v", res.Outputs, res.Watch)
	}
	var cl pullClaim
	if err := json.Unmarshal(m.raw, &cl); err != nil || cl.Branch != ps[0].HeadRef || cl.Made == "" || cl.Commit != cl.Made {
		t.Errorf("claim %+v (%v)", cl, err)
	}
}

// TestOpenPullDefusesText: a title and body a model or an issue wrote
// notify nobody and carry no marker; vetted ones go as they are.
func TestOpenPullDefusesText(t *testing.T) {
	const hostile = "fix: ping @alice <!-- oakassistant:fix_issue -->"
	for _, tt := range []struct {
		name  string
		prov  map[string]steps.Provenance
		clean bool
	}{
		{"untrusted", nil, true},
		{"rendered", map[string]steps.Provenance{"title": steps.ProvRendered, "body": steps.ProvRendered}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, env := pullEnv(t, changeSet("a.go"))
			in := pullInputs(t, map[string]any{"title": hostile, "body": hostile, "draft": false})
			if _, err := run(t, NewOpenPull(), env, in, tt.prov, &memClaim{}); err != nil {
				t.Fatal(err)
			}
			p := f.OpenedPulls(repoA)[0]
			dirty := strings.Contains(p.Title+p.Body, "@alice") || strings.Contains(p.Title+p.Body, "<!-- oakassistant")
			if dirty == tt.clean || p.Draft {
				t.Errorf("pull = %+v", p)
			}
		})
	}
}

// TestOpenPullDryRun writes nothing and shows the pull request.
func TestOpenPullDryRun(t *testing.T) {
	f, env := pullEnv(t, changeSet("a.go"))
	env.Run.DryRun = true
	res, err := run(t, NewOpenPull(), env, pullInputs(t, nil), nil, &memClaim{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Preview == nil || res.Preview.Posted || res.Preview.Branch != "oakassistant/issue-1" || len(res.Preview.Files) != 1 {
		t.Errorf("preview = %+v", res.Preview)
	}
	if f.Calls("CommitFiles")+f.Calls("OpenPull") != 0 {
		t.Error("a dry run wrote")
	}
}

func TestUnassignAssistant(t *testing.T) {
	f, env, is := setup(t)
	f.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Assignees = []string{"alice", "OakAssistant", bot} })
	if _, err := run(t, NewUnassignAssistant(), env, map[string]any{}, nil, &memClaim{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetIssue(t.Context(), repoA, is.Number); !slices.Equal(got.Assignees, []string{"alice"}) {
		t.Errorf("assignees = %v", got.Assignees)
	}
	res, err := run(t, NewUnassignAssistant(), env, map[string]any{}, nil, &memClaim{})
	if err != nil || f.Calls("SetAssignees") != 1 || res.Note == "" {
		t.Errorf("second run: %v, %d writes", err, f.Calls("SetAssignees"))
	}
}

// An issue names the branch only when it is an issue of the repository
// the pull request is opened in; one that names no repository is the
// run's.
func TestIssueOfBelongsToTheTarget(t *testing.T) {
	env := steps.Env{RepositoryRef: "fake:oak/app"}
	for _, tt := range []struct {
		name   string
		inputs map[string]any
		want   int
	}{
		{"run's issue, run's repository", map[string]any{"issue": map[string]any{"kind": "issue", "number": int64(3), "repository": "fake:oak/app"}}, 3},
		{"no repository named, run's repository", map[string]any{"issue": map[string]any{"kind": "issue", "number": int64(3)}}, 3},
		{"run's issue, other target", map[string]any{"repository": "fake:oak/docs", "issue": map[string]any{"kind": "issue", "number": int64(3), "repository": "fake:oak/app"}}, 0},
		{"no repository named, other target", map[string]any{"repository": "fake:oak/docs", "issue": map[string]any{"kind": "issue", "number": int64(3)}}, 0},
		{"target's issue", map[string]any{"repository": "fake:oak/docs", "issue": map[string]any{"kind": "issue", "number": int64(3), "repository": "FAKE:oak/Docs"}}, 3},
	} {
		env.Inputs = tt.inputs
		if got := issueOf(env); got != tt.want {
			t.Errorf("%s: %d, want %d", tt.name, got, tt.want)
		}
	}
}

// The options of fix_issue's pull request reach forge.open_pull as inputs:
// no draft, no review request and another branch prefix.
func TestOpenPullOptions(t *testing.T) {
	f, env := pullEnv(t, changeSet("a.go"))
	in := pullInputs(t, map[string]any{"draft": false, "request_review": false, "branch_prefix": "bot-", "reviewer": "maint"})
	if _, err := run(t, NewOpenPull(), env, in, map[string]steps.Provenance{"title": steps.ProvRendered, "body": steps.ProvRendered}, &memClaim{}); err != nil {
		t.Fatal(err)
	}
	pulls := f.OpenedPulls(repoA)
	if len(pulls) != 1 || pulls[0].Draft || len(pulls[0].RequestedReviewers) != 0 || pulls[0].HeadRef != "bot-issue-1" {
		t.Errorf("pulls = %+v", pulls)
	}
}

// testCatalog is the catalog of this package's own blocks: the package
// cannot import internal/blocks, which imports it.
func testCatalog(t *testing.T) *workflow.Catalog {
	t.Helper()
	c, err := workflow.NewCatalog([]workflow.StepType{OpenPullBlock().Type})
	if err != nil {
		t.Fatal(err)
	}
	return c
}
