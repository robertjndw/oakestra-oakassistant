package e2e

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/poller"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	fixstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/fix"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps/forgeact"
)

// crashPoint says where the simulated server crash happens: at the n-th
// write of the forge (counted across the wrapped steps, from 1), before it
// reaches the forge or right after it did.
type crashPoint struct {
	n     int64
	after bool
}

// crashForge counts the writes of a step's forge and dies at the point.
type crashForge struct {
	forge.Forge
	at      crashPoint
	count   *atomic.Int64
	crashed *atomic.Bool
}

func (c crashForge) write(do func() error) error {
	n := c.count.Add(1)
	hit := n == c.at.n && !c.crashed.Load()
	if hit && !c.at.after {
		c.crashed.Store(true)
		panic(crashed{})
	}
	err := do()
	if hit && c.at.after {
		c.crashed.Store(true)
		panic(crashed{})
	}
	return err
}

func (c crashForge) UpsertComment(ctx context.Context, r forge.Repo, s forge.Subject, marker, body string) (out forge.Comment, err error) {
	err = c.write(func() error { out, err = c.Forge.UpsertComment(ctx, r, s, marker, body); return err })
	return out, err
}

func (c crashForge) AddLabels(ctx context.Context, r forge.Repo, s forge.Subject, labels []string) error {
	return c.write(func() error { return c.Forge.AddLabels(ctx, r, s, labels) })
}

func (c crashForge) SetAssignees(ctx context.Context, r forge.Repo, s forge.Subject, logins []string) error {
	return c.write(func() error { return c.Forge.SetAssignees(ctx, r, s, logins) })
}

func (c crashForge) AddReaction(ctx context.Context, r forge.Repo, t forge.ReactionTarget, re forge.Reaction) error {
	return c.write(func() error { return c.Forge.AddReaction(ctx, r, t, re) })
}

func (c crashForge) CommitFiles(ctx context.Context, r forge.Repo, nc forge.NewCommit) (sha string, err error) {
	err = c.write(func() error { sha, err = c.Forge.CommitFiles(ctx, r, nc); return err })
	return sha, err
}

func (c crashForge) OpenPull(ctx context.Context, r forge.Repo, p forge.NewPull) (out forge.PullRequest, err error) {
	err = c.write(func() error { out, err = c.Forge.OpenPull(ctx, r, p); return err })
	return out, err
}

func (c crashForge) RequestReviewers(ctx context.Context, r forge.Repo, n int, logins []string) error {
	return c.write(func() error { return c.Forge.RequestReviewers(ctx, r, n, logins) })
}

func (c crashForge) ReplyFeedback(ctx context.Context, r forge.Repo, n int, fb forge.Feedback, body string) error {
	return c.write(func() error { return c.Forge.ReplyFeedback(ctx, r, n, fb, body) })
}

// crashingStep runs an action with forges that die at the crash point.
type crashingStep struct {
	steps.ActionStep
	at      crashPoint
	count   *atomic.Int64
	crashed *atomic.Bool
}

func (s crashingStep) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	env.Forge = crashForge{Forge: env.Forge, at: s.at, count: s.count, crashed: s.crashed}
	env.TargetForge = crashForge{Forge: env.TargetForge, at: s.at, count: s.count, crashed: s.crashed}
	return s.ActionStep.Run(ctx, env, claim)
}

// restart builds a new engine and poller over the same database, as a
// server that comes back after the crash.
func (f *flow) restart() {
	f.t.Helper()
	logger := slog.New(slog.NewTextHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	f.eng = engine.New(f.engineOptions(logger))
	f.p = poller.New(poller.Options{DB: f.db, Repos: f.repos, Forges: f.factory, Sink: f.eng.Sink(), Now: f.fake.Now, Logger: logger})
}

// TestFlowFixCrashBetweenWrites crashes the server at every write of the
// steps that publish (the branch commit, the pull request, its label and
// reviewer, the statuses, each answer and the round's commit), before and
// after the write, and restarts it over the same database: in the end
// every write happened exactly once, on the branch the run claimed.
func TestFlowFixCrashBetweenWrites(t *testing.T) {
	wrapped := []string{forgeact.OpenPullStep, fixstep.PostStatusStep, fixstep.PushStep}
	// The writes of the scenario through those steps: approved status,
	// commit, pull request, label, reviewer, opened status, then the
	// round's commit, the thumbs-up and the reply.
	const writes = 9
	for n := int64(1); n <= writes; n++ {
		for _, after := range []bool{false, true} {
			at := crashPoint{n: n, after: after}
			t.Run(fmt.Sprintf("write %d after %v", n, after), func(t *testing.T) {
				t.Parallel()
				var count atomic.Int64
				var died atomic.Bool
				f := newFixFlow(t, flowOpts{wrap: func(id string, real steps.ActionStep) steps.ActionStep {
					if slices.Contains(wrapped, id) {
						return crashingStep{ActionStep: real, at: at, count: &count, crashed: &died}
					}
					return real
				}})
				f.fake.SetLabels(repoA, forge.Label{Name: "Bot"})
				f.save(fixFlowDef(t, "fix-with-approval", withInput("pr", "labels", []any{"Bot"})))
				is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
				f.assign(is.Number)
				f.poll()
				f.settle()
				f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak approve")
				f.poll()
				crashedNow := f.tickUntilCrash()
				if crashedNow {
					f.restart()
				}
				f.settle()
				if len(f.fake.OpenedPulls(repoA)) == 1 && !died.Load() {
					f.review(2, "one")
					f.poll()
					if f.tickUntilCrash() {
						f.restart()
					}
					f.settle()
				}
				if !died.Load() {
					t.Fatalf("never crashed (%d writes)", count.Load())
				}
				if len(f.fake.OpenedPulls(repoA)) == 1 && len(f.fake.Replies(repoA)) == 0 {
					f.review(2, "one")
					f.poll()
					f.settle()
				}
				run := f.wantRun(f.only(), engine.StateWaiting)
				pulls := f.fake.OpenedPulls(repoA)
				if len(pulls) != 1 || pulls[0].HeadRef != fixBranch1 || !slices.Equal(pulls[0].Labels, []string{"Bot"}) ||
					!slices.Equal(pulls[0].RequestedReviewers, []string{"maintainer"}) {
					t.Fatalf("pulls = %+v", pulls)
				}
				commits := f.fake.Commits(repoA)
				if len(commits) != 2 || commits[0].Branch != fixBranch1 || commits[1].Parent != commits[0].SHA {
					t.Errorf("commits = %+v", commits)
				}
				for b := range f.fake.Branches(repoA) {
					if strings.HasPrefix(b, fixBranch1+"-") {
						t.Errorf("a second branch was claimed: %s", b)
					}
				}
				replies := f.fake.Replies(repoA)
				if len(replies) != 1 {
					t.Errorf("replies = %+v", replies)
				}
				// A forge keeps one reaction per person and kind, so giving
				// the thumbs-up again after a crash right after it is the same
				// reaction; the fake logs every call, hence the distinct count.
				thumbs := map[forge.ReactionTarget]bool{}
				for _, r := range f.fake.Reactions(repoA) {
					if r.Target.Inline && r.Reaction == forge.ReactionThumbsUp {
						thumbs[r.Target] = true
					}
				}
				if len(thumbs) != 1 {
					t.Errorf("thumbs-up on feedback = %v", thumbs)
				}
				if n := len(f.fake.Comments(repoA, forge.IssueSubject(is.Number))); n != 2 {
					t.Errorf("issue comments = %d, want the plan and the command", n)
				}
				f.endsWith(is.Number, "Opened #2.")
				if n := len(f.rows(run, "pr")); n != 1 {
					t.Errorf("pr rows = %d", n)
				}
			})
		}
	}
}
