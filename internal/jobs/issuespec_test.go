package jobs

import (
	"context"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/enrich"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/prreview"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

func TestEnrichmentSpec(t *testing.T) {
	tests := []struct {
		name      string
		reproduce bool
		wantTools string
	}{
		{"static", false, jobapi.ToolSetReadOnly},
		{"reproduction", true, jobapi.ToolSetRun},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := features.Builtin(prreview.New(), enrich.New())
			h := newHarness(t, nil, withOptions(func(o *Options) { o.Features = reg }))
			setSetting(t, h.db, store.SettingJobTimeout, "40m")
			setup, test := "make deps", "make test"
			if _, err := h.repos.UpdateRepository(t.Context(), h.repo.ID, forge.RepositoryPatch{Reproduce: &tt.reproduce,
				SetupCommand: &setup, TestCommand: &test}); err != nil {
				t.Fatal(err)
			}
			h.forge.SetDefaultBranch(repoA, forge.Branch{Name: "trunk", SHA: "feedface"})
			is := h.forge.AddIssue(repoA, "alice", "Crash on start", "Steps: run it.")
			h.forge.AddComment(repoA, forge.IssueSubject(is.Number), "bob", "same here")
			h.forge.AddComment(repoA, forge.IssueSubject(is.Number), "oak-bot[bot]", "earlier bot output")
			j, created, err := h.m.Enqueue(t.Context(), Enqueue{Repo: h.repo, Kind: forgetest.Kind, Feature: features.BugEnrichment,
				Trigger: features.Trigger{Subject: forge.IssueSubject(is.Number), Key: "k"}, Mode: features.ModeSuggest})
			if err != nil || !created {
				t.Fatal(created, err)
			}
			j, tok := h.start(j.ID)
			spec, err := h.client(j.ID, tok).Spec(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			// The checkout is the default branch head, pinned as a SHA.
			if spec.Repo.HeadSHA != "feedface" || spec.Repo.HeadRef != "trunk" || spec.Subject.Kind != jobapi.SubjectIssue ||
				spec.Subject.Title != "Crash on start" {
				t.Fatalf("spec repo %+v subject %+v", spec.Repo, spec.Subject)
			}
			if len(spec.Comments) != 1 || spec.Comments[0].Author != "bob" {
				t.Errorf("comments = %+v, want only bob's", spec.Comments)
			}
			if spec.ToolSet != tt.wantTools {
				t.Fatalf("tool set = %q", spec.ToolSet)
			}
			if !tt.reproduce {
				if spec.Reproduction != nil || spec.Limits.RunBudgetSeconds != 0 || spec.Limits.RunMemoryMB != 0 {
					t.Errorf("static spec carries reproduction: %+v %+v", spec.Reproduction, spec.Limits)
				}
				return
			}
			if spec.Reproduction == nil || spec.Reproduction.SetupCommand != setup || spec.Reproduction.TestCommand != test {
				t.Fatalf("reproduction = %+v", spec.Reproduction)
			}
			// Half the 40 minute job for commands, at most 10 minutes each.
			if spec.Limits.RunBudgetSeconds != 1200 || spec.Limits.RunTimeoutSeconds != 600 {
				t.Errorf("limits = %+v", spec.Limits)
			}
			if want := runMemoryMB(store.DefaultJobMemoryMB); spec.Limits.RunMemoryMB != want || want != 1792 {
				t.Errorf("run memory = %d MiB, want %d (the default setting minus headroom)", spec.Limits.RunMemoryMB, want)
			}
		})
	}
}

// TestPullSpecNeverGetsRunTool guards the fork rule: whatever a feature
// asks for, a pull request job is never given the run tool.
func TestPullSpecNeverGetsRunTool(t *testing.T) {
	reg := features.Builtin(runPull{prreview.New()})
	h := newHarness(t, nil, withOptions(func(o *Options) { o.Features = reg }))
	on := true
	if _, err := h.repos.UpdateRepository(t.Context(), h.repo.ID, forge.RepositoryPatch{Reproduce: &on}); err != nil {
		t.Fatal(err)
	}
	if err := reg.SetModes(t.Context(), h.db, h.repo.ID, map[string]features.Mode{features.PRReview: features.ModeApply}); err != nil {
		t.Fatal(err)
	}
	j, tok := h.start(h.enqueue(h.addPull(forge.PullRequest{IsFork: true}), false).ID)
	spec, err := h.client(j.ID, tok).Spec(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if spec.ToolSet != jobapi.ToolSetReadOnly || spec.Reproduction != nil {
		t.Fatalf("pull request spec: tools %q reproduction %+v", spec.ToolSet, spec.Reproduction)
	}
}

// A pull request's spec names the default branch's head, the only commit
// the runner reads instruction files from. The author of a pull request,
// even from a fork, chooses its head and base but not this commit.
func TestPullSpecNamesTheDefaultCommit(t *testing.T) {
	h := newHarness(t, nil)
	h.forge.SetDefaultBranch(repoA, forge.Branch{Name: "trunk", SHA: "feedface"})
	pr := h.addPull(forge.PullRequest{IsFork: true, BaseRef: "release"})
	j, tok := h.start(h.enqueue(pr, false).ID)
	spec, err := h.client(j.ID, tok).Spec(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if spec.Repo.DefaultSHA != "feedface" || spec.Repo.DefaultRef != "trunk" || spec.Repo.HeadSHA != pr.HeadSHA {
		t.Fatalf("spec repo = %+v", spec.Repo)
	}
}

// runPull is pr_review asking for the run tool, which it never does.
type runPull struct{ *prreview.Feature }

func (r runPull) Prepare(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job) (features.Prepared, error) {
	p, err := r.Feature.Prepare(ctx, fg, repo, job)
	p.ToolSet = jobapi.ToolSetRun
	return p, err
}

func TestRunMemoryMB(t *testing.T) {
	tests := []struct{ jobMB, want int }{
		{2048, 1792},
		{1024, 768},
		{512, 256},
		{300, 150}, // a fixed headroom would leave almost nothing
		{128, 64},
	}
	for _, tt := range tests {
		if got := runMemoryMB(tt.jobMB); got != tt.want {
			t.Errorf("runMemoryMB(%d) = %d, want %d", tt.jobMB, got, tt.want)
		}
	}
}
