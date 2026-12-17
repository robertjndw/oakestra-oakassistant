package engine

import (
	"context"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// react answers on the forge what an event came to, best effort: eyes on a
// command a run took or started from, or that asks for what a run already
// did (no reaction would look as if nobody had read it), a thumbs-up on a
// command that cancelled a run and on the item when an assignment or review
// request started one, confused on a command that matched but was refused.
// Runs from events are never dry runs, so these never come from one.
func (e *Engine) react(ctx context.Context, fg forge.Forge, repo forge.Repository, in *incoming, res *settled) {
	if !fg.Capabilities().Reactions {
		return
	}
	add := func(t forge.ReactionTarget, r forge.Reaction) {
		if err := fg.AddReaction(ctx, repo.Repo, t, r); err != nil {
			e.log.DebugContext(ctx, "engine: reaction failed", "repository", repo.Repo.FullName(), "err", err)
		}
	}
	if c := in.ev.Comment; c != nil && in.cmd != nil {
		target := forge.ReactionTarget{Subject: in.subject, CommentID: c.ID}
		switch {
		case res.cancel:
			add(target, forge.ReactionThumbsUp)
		case res.taken || res.started:
			add(target, forge.ReactionEyes)
		case res.refused:
			add(target, forge.ReactionConfused)
		case res.exists:
			add(target, forge.ReactionEyes)
		}
		return
	}
	if res.started && (in.ev.Kind == forge.EventIssueAssigned || in.ev.Kind == forge.EventPullReviewRequested) {
		add(forge.ReactionTarget{Subject: in.subject}, forge.ReactionThumbsUp)
	}
}

// observe tells the step types of the workflows a trigger was settled for,
// once per step type and workflow.
func (e *Engine) observe(ctx context.Context, fg forge.Forge, repo forge.Repository, in *incoming, res *settled) {
	for _, o := range res.observed {
		if o.verdict == "" {
			continue
		}
		done := map[string]bool{}
		eachLiveStep(o.def, func(s *workflow.Step, _ string) {
			if done[s.Uses] {
				return
			}
			done[s.Uses] = true
			obs, ok := e.impl(s.Uses).(steps.TriggerObserver)
			if !ok {
				return
			}
			obs.TriggerSettled(ctx, steps.Trigger{Verdict: o.verdict, Workflow: o.name, Repository: repo, Forge: fg,
				Event: in.ev, RunState: o.state})
		})
	}
}
