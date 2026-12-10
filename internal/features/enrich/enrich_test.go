package enrich

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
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

func TestLabelTrigger(t *testing.T) {
	tests := []struct {
		name   string
		kind   forge.EventKind
		author string
		labels []string
		opts   string
		pull   bool
		want   bool
	}{
		{"opened with bug", forge.EventIssueOpened, "alice", []string{"bug"}, `{}`, false, true},
		{"label added later", forge.EventIssueUpdated, "alice", []string{"Bug"}, `{}`, false, true},
		{"reopened", forge.EventIssueReopened, "alice", []string{"bug"}, `{}`, false, true},
		{"no bug label", forge.EventIssueOpened, "alice", []string{"docs"}, `{}`, false, false},
		{"configured label", forge.EventIssueOpened, "alice", []string{"kind/defect"}, `{"bug_label":"kind/defect"}`, false, true},
		{"default label not configured", forge.EventIssueOpened, "alice", []string{"bug"}, `{"bug_label":"kind/defect"}`, false, false},
		{"label trigger off", forge.EventIssueOpened, "alice", []string{"bug"}, `{"bug_label":""}`, false, false},
		{"bot's own issue", forge.EventIssueOpened, bot, []string{"bug"}, `{}`, false, false},
		{"pull request", forge.EventIssueOpened, "alice", []string{"bug"}, `{}`, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
			is := f.AddIssue(repoA, tt.author, "Crash", "boom")
			is = f.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Labels = tt.labels })
			ev := forge.Event{Kind: tt.kind, Repo: repoA, Subject: forge.Subject{Number: is.Number, Pull: tt.pull}, Issue: &is}
			got, err := New().Triggers(t.Context(), f, repo, ev, features.ModeSuggest, json.RawMessage(tt.opts))
			if err != nil {
				t.Fatal(err)
			}
			if (len(got) == 1) != tt.want {
				t.Fatalf("triggers = %+v, want trigger %v", got, tt.want)
			}
			// Every automatic trigger of one issue shares the key that
			// triage's follow-up uses, so they dedupe onto one job.
			if tt.want && (got[0].Key != features.KeyBugReport || got[0].Manual) {
				t.Errorf("trigger = %+v", got[0])
			}
		})
	}
}

func TestEnrichCommand(t *testing.T) {
	tests := []struct {
		name, author, body string
		onPull             bool
		want               bool
	}{
		{"writer", "writer", "/oak enrich", false, true},
		{"reader", "alice", "/oak enrich", false, false},
		{"bot", bot, "/oak enrich", false, false},
		{"triage command", "writer", "/oak triage", false, false},
		{"pull request", "writer", "/oak enrich", true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
			s := forge.IssueSubject(f.AddIssue(repoA, "alice", "Crash", "").Number)
			if tt.onPull {
				s = forge.PullSubject(f.AddPull(repoA, forge.PullRequest{Author: forge.User{Login: "alice"}}).Number)
			}
			c := f.AddComment(repoA, s, tt.author, tt.body)
			ev := forge.Event{Kind: forge.EventCommentCreated, Repo: repoA, Subject: s, Comment: &c}
			got, err := New().Triggers(t.Context(), f, repo, ev, features.ModeSuggest, nil)
			if err != nil {
				t.Fatal(err)
			}
			if (len(got) == 1) != tt.want {
				t.Fatalf("triggers = %+v, want trigger %v", got, tt.want)
			}
			if tt.want && (!got[0].Manual || got[0].Key != ev.TriggerID()) {
				t.Errorf("trigger = %+v", got[0])
			}
		})
	}
}

func TestPrepare(t *testing.T) {
	for _, reproduce := range []bool{false, true} {
		f, repo := setup(t)
		repo.Reproduce = reproduce
		f.SetDefaultBranch(repoA, forge.Branch{Name: "develop", SHA: "beef"})
		is := f.AddIssue(repoA, "alice", "Crash", "boom")
		p, err := New().Prepare(t.Context(), f, repo, features.Job{Feature: features.BugEnrichment, Subject: forge.IssueSubject(is.Number)})
		if err != nil {
			t.Fatal(err)
		}
		want := jobapi.ToolSetReadOnly
		if reproduce {
			want = jobapi.ToolSetRun
		}
		var in featurekit.EnrichInputs
		_ = json.Unmarshal(p.Inputs, &in)
		if p.ToolSet != want || in.ReproductionRequested != reproduce || p.Refs.HeadSHA != "beef" || p.Refs.HeadRef != "develop" {
			t.Errorf("reproduce=%v: prepared %+v inputs %+v", reproduce, p, in)
		}
	}
}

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

func TestPublishModes(t *testing.T) {
	tests := []struct {
		name      string
		reproduce bool
		runner    features.RunnerReport
		repro     *featurekit.ReproductionAttempt
		wantLine  string
		wantRepro bool
		wantNote  string
	}{
		{"static", false, features.RunnerReport{}, nil, "Static analysis of the report", false, ""},
		{"static, made-up verdict", false, features.RunnerReport{}, attempt(featurekit.VerdictReproduced),
			"Static analysis of the report", false, "Dropped the reproduction verdict"},
		{"reproduction on, no separation", true, features.RunnerReport{}, attempt(featurekit.VerdictReproduced),
			"privilege separation was not active", false, "fell back to a static analysis"},
		{"run tool, never called", true, features.RunnerReport{RunTool: true}, attempt(featurekit.VerdictReproduced),
			"did not report an attempt", false, "Dropped the reproduction verdict"},
		{"reproduced", true, features.RunnerReport{RunTool: true, RunCalls: 2}, attempt(featurekit.VerdictReproduced),
			"**reproduced**", true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
			repo.Reproduce = tt.reproduce
			is := f.AddIssue(repoA, "alice", "Crash", "boom")
			j := features.Job{Feature: features.BugEnrichment, Mode: features.ModeApply, Subject: forge.IssueSubject(is.Number), Runner: tt.runner}
			p, err := New().Publish(t.Context(), f, repo, j, result(tt.repro), false)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(p.Body, tt.wantLine) {
				t.Errorf("body lacks %q:\n%s", tt.wantLine, p.Body)
			}
			if got := strings.Contains(p.Body, "Commands and log"); got != tt.wantRepro {
				t.Errorf("reproduction section shown = %v", got)
			}
			if tt.wantNote != "" && !strings.Contains(strings.Join(p.Notes, " "), tt.wantNote) {
				t.Errorf("notes = %q, want %q", p.Notes, tt.wantNote)
			}
			if !tt.wantRepro && (len(p.Labels) > 0 || f.Calls("AddLabels") > 0) {
				t.Errorf("labels set without a backed verdict: %v", p.Labels)
			}
			for _, bad := range []string{"@alice", "<!-- oakassistant:issue_triage"} {
				if strings.Contains(p.Body, bad) {
					t.Errorf("body carries %q", bad)
				}
			}
			for _, want := range []string{"<details><summary>Suspected files (1)</summary>", "`internal/jobs/run.go`", "`abc1234`",
				"**Severity estimate:** high (confidence 80%)", "- [ ] The version"} {
				if !strings.Contains(p.Body, want) {
					t.Errorf("body lacks %q", want)
				}
			}
			if tt.wantRepro && (!strings.Contains(p.Body, "[... log trimmed ...]") || !strings.Contains(p.Body, "panic: nil spec") ||
				!strings.Contains(p.Body, "```sh\nmake deps\ngo test ./internal/jobs\n```")) {
				t.Errorf("reproduction section:\n%s", p.Body)
			}
		})
	}
}

func TestPublishVerdictLabels(t *testing.T) {
	repro := features.RunnerReport{RunTool: true, RunCalls: 1}
	tests := []struct {
		name    string
		mode    features.Mode
		verdict string
		opts    string
		has     []string
		want    []string
		note    string
	}{
		{"reproduced", features.ModeApply, featurekit.VerdictReproduced, `{}`, []string{"bug"}, []string{"Reproduced"}, ""},
		{"suggest sets nothing", features.ModeSuggest, featurekit.VerdictReproduced, `{}`, nil, nil, ""},
		{"label missing in repo", features.ModeApply, featurekit.VerdictNotReproduced, `{}`, nil, nil, `"cannot-reproduce": the repository has no such label`},
		{"configured name", features.ModeApply, featurekit.VerdictNotReproduced, `{"cannot_reproduce_label":"kind/defect"}`, nil, []string{"kind/defect"}, ""},
		{"turned off", features.ModeApply, featurekit.VerdictReproduced, `{"reproduced_label":""}`, nil, nil, ""},
		{"inconclusive", features.ModeApply, featurekit.VerdictInconclusive, `{}`, nil, nil, ""},
		{"already set", features.ModeApply, featurekit.VerdictReproduced, `{}`, []string{"reproduced"}, nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
			repo.Reproduce = true
			is := f.AddIssue(repoA, "alice", "Crash", "boom")
			f.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Labels = tt.has })
			j := features.Job{Feature: features.BugEnrichment, Mode: tt.mode, Subject: forge.IssueSubject(is.Number), Runner: repro,
				Options: json.RawMessage(tt.opts)}
			p, err := New().Publish(t.Context(), f, repo, j, result(attempt(tt.verdict)), false)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(p.Labels, tt.want) {
				t.Errorf("labels = %v, want %v", p.Labels, tt.want)
			}
			got, _ := f.GetIssue(t.Context(), repoA, is.Number)
			// Labels are only ever added: what was there stays.
			for _, l := range tt.has {
				if !features.HasLabel(got.Labels, l) {
					t.Errorf("label %q was removed: %v", l, got.Labels)
				}
			}
			if f.Calls("RemoveLabel") != 0 {
				t.Error("RemoveLabel called")
			}
			if tt.note != "" && !strings.Contains(strings.Join(p.Notes, " "), tt.note) {
				t.Errorf("notes = %q", p.Notes)
			}
		})
	}
}

func TestPublishUpsertsAndDryRun(t *testing.T) {
	f, repo := setup(t)
	is := f.AddIssue(repoA, "alice", "Crash", "boom")
	j := features.Job{Feature: features.BugEnrichment, Mode: features.ModeApply, Subject: forge.IssueSubject(is.Number),
		Runner: features.RunnerReport{RunTool: true, RunCalls: 1}}
	repo.Reproduce = true

	p, err := New().Publish(t.Context(), f, repo, j, result(attempt(featurekit.VerdictReproduced)), true)
	if err != nil {
		t.Fatal(err)
	}
	if p.Posted || !slices.Equal(p.Labels, []string{"Reproduced"}) || !strings.Contains(p.Body, "OakAssistant bug report notes") {
		t.Fatalf("dry run preview = %+v", p)
	}
	if f.Calls("UpsertComment")+f.Calls("AddLabels") != 0 {
		t.Fatal("the dry run wrote to the forge")
	}

	for range 2 {
		if _, err := New().Publish(t.Context(), f, repo, j, result(nil), false); err != nil {
			t.Fatal(err)
		}
	}
	cs := f.Comments(repoA, forge.IssueSubject(is.Number))
	if len(cs) != 1 || !forge.HasMarker(cs[0].Body, Marker) {
		t.Fatalf("comments = %+v", cs)
	}
}

func TestValidateOptions(t *testing.T) {
	tests := []struct {
		opts string
		ok   bool
	}{
		{`{}`, true},
		{DefaultOptions, true},
		{`{"bug_label":"","reproduced_label":"","cannot_reproduce_label":""}`, true},
		{`{"bug_label":"kind/bug"}`, true},
		{`{"bug_label":"  "}`, false},
		{`{"bug_label":"a\u0007"}`, false},
		{`{"bug_label":"` + strings.Repeat("x", featurekit.MaxLabelLen+1) + `"}`, false},
		{`{"reproduced_label":3}`, false},
		{`{"bug_labels":["bug"]}`, false},
		{`[]`, false},
	}
	for _, tt := range tests {
		if err := New().ValidateOptions(json.RawMessage(tt.opts)); (err == nil) != tt.ok {
			t.Errorf("ValidateOptions(%s) = %v, want ok %v", tt.opts, err, tt.ok)
		}
	}
}
