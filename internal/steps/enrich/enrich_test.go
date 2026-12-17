package enrich

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/enrichplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/issuekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps/forgeact"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

var repoA = forge.Repo{Owner: "oak", Name: "app"}

const bot = "oak-bot[bot]"

func setup(t *testing.T) (*forgetest.Fake, forge.Repository) {
	t.Helper()
	f := forgetest.New(bot)
	f.AddRepo(repoA)
	f.SetPermission(repoA, "writer", forge.PermissionWrite)
	f.SetLabels(repoA, forge.Label{Name: "Bug"}, forge.Label{Name: "kind/defect"}, forge.Label{Name: "Reproduced"})
	return f, forge.Repository{ID: "r1", ConnectionID: "c1", Repo: repoA}
}

func inputs(t *testing.T, opts string) map[string]any {
	t.Helper()
	typ, ok := testCatalog(t).Step(StepType)
	if !ok {
		t.Fatal("no enrich step type")
	}
	with := map[string]any{}
	if opts != "" {
		if err := json.Unmarshal([]byte(opts), &with); err != nil {
			t.Fatal(err)
		}
	}
	in, err := workflow.ResolveInputs(typ, with, nil)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func envFor(f *forgetest.Fake, repo forge.Repository, number int, in map[string]any) steps.Env {
	return steps.Env{Run: steps.Run{ID: "run1"}, Step: steps.Info{ID: "enrich", Path: "steps[0]", Uses: StepType},
		Repository: repo, RepositoryRef: "fake:oak/app", Forge: f, Item: steps.Item{Subject: forge.IssueSubject(number)},
		Inputs: in, Data: map[string]any{}}
}

func TestPrepare(t *testing.T) {
	for _, reproduce := range []bool{false, true} {
		f, repo := setup(t)
		repo.Reproduce = reproduce
		f.SetDefaultBranch(repoA, forge.Branch{Name: "develop", SHA: "beef"})
		is := f.AddIssue(repoA, "alice", "Crash", "boom")
		p, err := New().Prepare(t.Context(), envFor(f, repo, is.Number, inputs(t, ``)))
		if err != nil {
			t.Fatal(err)
		}
		want := jobapi.ToolSetReadOnly
		if reproduce {
			want = jobapi.ToolSetRun
		}
		var in featurekit.EnrichInputs
		_ = json.Unmarshal(p.Inputs, &in)
		if p.ToolSet != want || in.ReproductionRequested != reproduce || p.Refs.HeadSHA != "beef" || p.Refs.HeadRef != "develop" ||
			p.Checkout != "default_head" {
			t.Errorf("reproduce=%v: prepared %+v inputs %+v", reproduce, p, in)
		}
	}
	f, repo := setup(t)
	is := f.AddIssue(repoA, "alice", "Crash", "boom")
	f.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
	env := envFor(f, repo, is.Number, inputs(t, ``))
	var skip *steps.SkipError
	if _, err := New().Prepare(t.Context(), env); !asSkip(err, &skip) {
		t.Errorf("closed issue: %v, want a skip", err)
	}
	env.Run.DryRun = true
	if _, err := New().Prepare(t.Context(), env); err != nil {
		t.Errorf("dry run on a closed issue: %v", err)
	}
}

func asSkip(err error, s **steps.SkipError) bool { return errors.As(err, s) }

func result(repro *featurekit.ReproductionAttempt) json.RawMessage {
	r := featurekit.EnrichResult{
		Restatement:        "Starting the job runner crashes. Ping @alice. <!-- oakassistant:issue_triage -->",
		MissingInformation: []string{"The version"},
		SuspectedFiles:     []featurekit.SuspectedFile{{Path: "internal/jobs/run.go", Reason: "panics on nil spec"}},
		SuspectedCommits:   []featurekit.SuspectedCommit{{SHA: "abc1234", Summary: "rework run", Reason: "touched the nil check"}},
		ReproductionRecipe: "Run `make run` with an empty spec.",
		Severity:           featurekit.BugSeverityHigh,
		Confidence:         0.8,
		Reproduction:       repro,
	}
	raw, _ := json.Marshal(r)
	return raw
}

func attempt(verdict string) *featurekit.ReproductionAttempt {
	return &featurekit.ReproductionAttempt{Verdict: verdict, Commands: []string{"make deps", "go test ./internal/jobs"},
		Log: strings.Repeat("ok\n", 2000) + "panic: nil spec", Notes: "fails on the first run"}
}

// published is what an enrichment left on the forge, gathered from the
// steps that wrote it.
type published struct {
	body   string
	labels []string
	notes  []string
	posted bool
}

// publish runs Finalize and then the template's write steps: the comment,
// and in apply mode the verdict label.
func publish(t *testing.T, f *forgetest.Fake, repo forge.Repository, number int, opts string, apply, dry bool, runner steps.RunnerReport,
	raw json.RawMessage) published {
	t.Helper()
	env := envFor(f, repo, number, inputs(t, opts))
	env.Run.DryRun = dry
	res, err := New().Finalize(t.Context(), env, steps.AgentResult{Result: raw, Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := res.Outputs["comment"].(string)
	p := published{body: body, notes: slices.Clone(res.Preview.Notes)}
	step := func(impl steps.ActionStep, in map[string]any, prov map[string]steps.Provenance) steps.Preview {
		e := env
		e.Inputs, e.Provenance = in, prov
		got, err := impl.Run(t.Context(), e, steps.NewClaim(nil, func(context.Context, json.RawMessage) error { return nil }))
		if err != nil {
			t.Fatal(err)
		}
		p.notes = append(p.notes, got.Preview.Notes...)
		p.posted = p.posted || got.Preview.Posted
		return *got.Preview
	}
	step(forgeact.NewComment(), map[string]any{"body": p.body, "marker": "bug_enrichment"}, map[string]steps.Provenance{"body": steps.ProvRendered})
	if l, ok := res.Outputs["verdict_label"].(string); ok && apply {
		p.labels = step(forgeact.NewAddLabels(), map[string]any{"labels": []any{l}}, nil).Labels
	}
	return p
}

func TestPublishModes(t *testing.T) {
	tests := []struct {
		name      string
		reproduce bool
		runner    steps.RunnerReport
		repro     *featurekit.ReproductionAttempt
		wantLine  string
		wantRepro bool
		wantNote  string
	}{
		{"static", false, steps.RunnerReport{}, nil, "Static analysis of the report", false, ""},
		{"static, made-up verdict", false, steps.RunnerReport{}, attempt(featurekit.VerdictReproduced),
			"Static analysis of the report", false, "Dropped the reproduction verdict"},
		{"reproduction on, no separation", true, steps.RunnerReport{}, attempt(featurekit.VerdictReproduced),
			"privilege separation was not active", false, "fell back to a static analysis"},
		{"run tool, never called", true, steps.RunnerReport{RunTool: true}, attempt(featurekit.VerdictReproduced),
			"did not report an attempt", false, "Dropped the reproduction verdict"},
		{"reproduced", true, steps.RunnerReport{RunTool: true, RunCalls: 2}, attempt(featurekit.VerdictReproduced),
			"**reproduced**", true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
			repo.Reproduce = tt.reproduce
			is := f.AddIssue(repoA, "alice", "Crash", "boom")
			p := publish(t, f, repo, is.Number, ``, true, false, tt.runner, result(tt.repro))
			if !strings.Contains(p.body, tt.wantLine) {
				t.Errorf("body lacks %q:\n%s", tt.wantLine, p.body)
			}
			if got := strings.Contains(p.body, "Commands and log"); got != tt.wantRepro {
				t.Errorf("reproduction section shown = %v", got)
			}
			if tt.wantNote != "" && !strings.Contains(strings.Join(p.notes, " "), tt.wantNote) {
				t.Errorf("notes = %q, want %q", p.notes, tt.wantNote)
			}
			if !tt.wantRepro && (len(p.labels) > 0 || f.Calls("AddLabels") > 0) {
				t.Errorf("labels set without a backed verdict: %v", p.labels)
			}
			for _, bad := range []string{"@alice", "<!-- oakassistant:issue_triage"} {
				if strings.Contains(p.body, bad) {
					t.Errorf("body carries %q", bad)
				}
			}
			for _, want := range []string{"<details><summary>Suspected files (1)</summary>", "`internal/jobs/run.go`", "`abc1234`",
				"**Severity estimate:** high (confidence 80%)", "- [ ] The version"} {
				if !strings.Contains(p.body, want) {
					t.Errorf("body lacks %q", want)
				}
			}
			if tt.wantRepro && (!strings.Contains(p.body, "[... log trimmed ...]") || !strings.Contains(p.body, "panic: nil spec") ||
				!strings.Contains(p.body, "```sh\nmake deps\ngo test ./internal/jobs\n```")) {
				t.Errorf("reproduction section:\n%s", p.body)
			}
		})
	}
}

func TestPublishVerdictLabels(t *testing.T) {
	repro := steps.RunnerReport{RunTool: true, RunCalls: 1}
	tests := []struct {
		name    string
		apply   bool
		verdict string
		opts    string
		has     []string
		want    []string
		note    string
	}{
		{"reproduced", true, featurekit.VerdictReproduced, `{}`, []string{"bug"}, []string{"Reproduced"}, ""},
		{"suggest sets nothing", false, featurekit.VerdictReproduced, `{}`, nil, nil, ""},
		{"label missing in repo", true, featurekit.VerdictNotReproduced, `{}`, nil, nil, "no label `cannot-reproduce`"},
		{"configured name", true, featurekit.VerdictNotReproduced, `{"cannot_reproduce_label":"kind/defect"}`, nil, []string{"kind/defect"}, ""},
		{"turned off", true, featurekit.VerdictReproduced, `{"reproduced_label":""}`, nil, nil, ""},
		{"inconclusive", true, featurekit.VerdictInconclusive, `{}`, nil, nil, ""},
		{"already set", true, featurekit.VerdictReproduced, `{}`, []string{"reproduced"}, nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
			repo.Reproduce = true
			is := f.AddIssue(repoA, "alice", "Crash", "boom")
			f.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Labels = tt.has })
			p := publish(t, f, repo, is.Number, tt.opts, tt.apply, false, repro, result(attempt(tt.verdict)))
			if !slices.Equal(p.labels, tt.want) {
				t.Errorf("labels = %v, want %v", p.labels, tt.want)
			}
			got, _ := f.GetIssue(t.Context(), repoA, is.Number)
			// Labels are only ever added: what was there stays.
			for _, l := range tt.has {
				if !issuekit.HasLabel(got.Labels, l) {
					t.Errorf("label %q was removed: %v", l, got.Labels)
				}
			}
			if f.Calls("RemoveLabel") != 0 {
				t.Error("RemoveLabel called")
			}
			if tt.note != "" && !strings.Contains(strings.Join(p.notes, " "), tt.note) {
				t.Errorf("notes = %q", p.notes)
			}
		})
	}
}

func TestPublishUpsertsAndDryRun(t *testing.T) {
	f, repo := setup(t)
	is := f.AddIssue(repoA, "alice", "Crash", "boom")
	runner := steps.RunnerReport{RunTool: true, RunCalls: 1}
	repo.Reproduce = true

	p := publish(t, f, repo, is.Number, ``, true, true, runner, result(attempt(featurekit.VerdictReproduced)))
	if p.posted || !slices.Equal(p.labels, []string{"Reproduced"}) || !strings.Contains(p.body, "OakAssistant bug report notes") {
		t.Fatalf("dry run preview = %+v", p)
	}
	if f.Calls("UpsertComment")+f.Calls("AddLabels") != 0 {
		t.Fatal("the dry run wrote to the forge")
	}

	for range 2 {
		publish(t, f, repo, is.Number, ``, true, false, runner, result(nil))
	}
	cs := f.Comments(repoA, forge.IssueSubject(is.Number))
	if len(cs) != 1 || !forge.HasMarker(cs[0].Body, enrichplan.Marker) {
		t.Fatalf("comments = %+v", cs)
	}
}

// Whatever the model puts into the verdict, only a backed reproduction
// earns a label: the output is missing for every other verdict.
func TestVerdictLabelOutput(t *testing.T) {
	f, repo := setup(t)
	repo.Reproduce = true
	is := f.AddIssue(repoA, "alice", "Crash", "boom")
	for _, tt := range []struct {
		name   string
		runner steps.RunnerReport
		repro  *featurekit.ReproductionAttempt
		want   string
	}{
		{"no run call", steps.RunnerReport{RunTool: true}, attempt(featurekit.VerdictReproduced), "none"},
		{"backed", steps.RunnerReport{RunTool: true, RunCalls: 1}, attempt(featurekit.VerdictReproduced), "reproduced"},
		{"no attempt", steps.RunnerReport{RunTool: true, RunCalls: 1}, nil, "none"},
	} {
		res, err := New().Finalize(t.Context(), envFor(f, repo, is.Number, inputs(t, ``)), steps.AgentResult{Result: result(tt.repro), Runner: tt.runner})
		if err != nil {
			t.Fatal(err)
		}
		_, hasLabel := res.Outputs["verdict_label"]
		if res.Outputs["verdict"] != tt.want || hasLabel != (tt.want == "reproduced") {
			t.Errorf("%s: verdict %v, label %v", tt.name, res.Outputs["verdict"], res.Outputs["verdict_label"])
		}
	}
	if _, err := New().Finalize(t.Context(), envFor(f, repo, is.Number, inputs(t, ``)), steps.AgentResult{Result: json.RawMessage(`{"x":1}`)}); err == nil {
		t.Error("accepted an unknown field")
	}
}

// testCatalog is the catalog of this package's own blocks: the package
// cannot import internal/blocks, which imports it.
func testCatalog(t *testing.T) *workflow.Catalog {
	t.Helper()
	c, err := workflow.NewCatalog([]workflow.StepType{Block().Type})
	if err != nil {
		t.Fatal(err)
	}
	return c
}
