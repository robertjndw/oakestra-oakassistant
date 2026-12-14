package jobs

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// Sink turns poller events into jobs: for every implemented feature that
// is not off on the repository it asks the feature for triggers and
// enqueues them.
//
// It returns an error, so the poller delivers the event again later, for
// storage errors and for transient forge trouble (forge.Transient) while
// getting the connection or evaluating a feature's triggers: the dedupe
// key makes the features that succeeded the first time harmless to ask
// again. A permanent forge error is logged and drops the event for that
// feature, since asking again would fail the same way. The poller bounds
// how often one event is delivered again, so nothing wedges a stream.
//
// Automatic triggers on public input count against the flood caps; one
// over a cap is skipped and the event comes back as a *forge.SkippedEvent,
// which the poller shows as a warning and moves past.
type Sink struct{ m *Manager }

// Sink returns the poller.Sink of m.
func (m *Manager) Sink() Sink { return Sink{m: m} }

// Handle implements poller.Sink.
func (s Sink) Handle(ctx context.Context, repo forge.Repository, ev forge.Event) error {
	m := s.m
	var fg forge.Forge
	var skipped []string
	for _, info := range m.o.Features.List() {
		if !m.o.Features.Implemented(info.ID) {
			continue
		}
		f, _ := m.o.Features.Lookup(info.ID)
		mode, opts, err := m.o.Features.Setting(ctx, m.o.DB, repo.ID, info.ID)
		if err != nil {
			return err
		}
		if mode == features.ModeOff {
			continue
		}
		if fg == nil {
			if fg, err = m.o.Forges.ForConnection(ctx, repo.ConnectionID); err != nil {
				if _, broken := forge.ConnectionProblem(err); !broken {
					return fmt.Errorf("forge connection: %w", err)
				}
				m.log.WarnContext(ctx, "jobs: no forge for event; dropped", "repository", repo.Repo.FullName(), "err", err)
				return nil
			}
		}
		triggers, err := f.Triggers(ctx, fg, repo, ev, mode, opts)
		if err != nil {
			if forge.Transient(err) {
				return fmt.Errorf("%s triggers: %w", info.ID, err)
			}
			m.log.WarnContext(ctx, "jobs: feature could not evaluate event; dropped", "feature", info.ID,
				"repository", repo.Repo.FullName(), "kind", ev.Kind, "number", ev.Subject.Number, "err", err)
			continue
		}
		for _, t := range triggers {
			e := Enqueue{Repo: repo, Kind: fg.Kind(), Feature: info.ID, Trigger: t, Event: &ev, Mode: mode}
			if !t.Manual {
				e.Automatic, e.Author = true, eventAuthor(ev)
			}
			j, created, err := m.Enqueue(ctx, e)
			if skip, ok := errors.AsType[*forge.SkippedEvent](err); ok {
				m.log.WarnContext(ctx, "jobs: automatic trigger skipped by a flood cap", "feature", info.ID,
					"repository", repo.Repo.FullName(), "number", t.Subject.Number, "author", e.Author)
				skipped = append(skipped, skip.Reason)
				continue
			}
			if err != nil {
				return err
			}
			if created {
				m.log.InfoContext(ctx, "job queued", "job", j.ID, "feature", info.ID, "repository", repo.Repo.FullName(),
					"number", t.Subject.Number, "trigger", ev.Kind)
				if o, ok := f.(features.QueuedObserver); ok {
					o.TriggerQueued(ctx, fg, repo, ev, t)
				}
			} else if o, ok := f.(features.ExistingJobObserver); ok {
				o.TriggerExists(ctx, fg, repo, ev, j.State == StateDone || j.State == StateFailed || j.State == StateCancelled)
			}
		}
	}
	if len(skipped) > 0 {
		return &forge.SkippedEvent{Reason: strings.Join(skipped, " ")}
	}
	return nil
}

// Polled implements the poller's optional hook after a poll of repo: it
// asks every implemented feature that is not off there and implements
// features.Watcher for the jobs that are due and enqueues them like
// Handle does, without an event. A trigger over a flood cap is skipped
// with a warning, which comes back as a *forge.SkippedEvent like Handle's.
// A transient forge error of one feature is returned (joined with that
// warning, if any) once the others had their turn, so one forge hiccup
// does not starve the rest; the poller only logs it, and the next poll
// asks again. Other Watch errors are logged here and not returned.
func (s Sink) Polled(ctx context.Context, repo forge.Repository) error {
	m := s.m
	var fg forge.Forge
	var skipped []string
	var errs []error
	for _, info := range m.o.Features.List() {
		if !m.o.Features.Implemented(info.ID) {
			continue
		}
		f, _ := m.o.Features.Lookup(info.ID)
		w, ok := f.(features.Watcher)
		if !ok {
			continue
		}
		mode, opts, err := m.o.Features.Setting(ctx, m.o.DB, repo.ID, info.ID)
		if err != nil {
			return err
		}
		if mode == features.ModeOff {
			continue
		}
		if fg == nil {
			if fg, err = m.o.Forges.ForConnection(ctx, repo.ConnectionID); err != nil {
				return fmt.Errorf("forge connection: %w", err)
			}
		}
		triggers, err := w.Watch(ctx, fg, repo, mode, opts)
		if err != nil {
			if forge.Transient(err) {
				errs = append(errs, fmt.Errorf("%s watch: %w", info.ID, err))
				continue
			}
			// Unlike an event, nothing is lost: the feature is asked again
			// after the next poll anyway.
			m.log.WarnContext(ctx, "jobs: feature could not check what it waits for", "feature", info.ID,
				"repository", repo.Repo.FullName(), "err", err)
			continue
		}
		for _, t := range triggers {
			e := Enqueue{Repo: repo, Kind: fg.Kind(), Feature: info.ID, Trigger: t, Mode: mode, Automatic: !t.Manual}
			j, created, err := m.Enqueue(ctx, e)
			if skip, ok := errors.AsType[*forge.SkippedEvent](err); ok {
				m.log.WarnContext(ctx, "jobs: automatic trigger skipped by a flood cap", "feature", info.ID,
					"repository", repo.Repo.FullName(), "number", t.Subject.Number, "author", t.Author)
				skipped = append(skipped, skip.Reason)
				continue
			}
			if err != nil {
				return err
			}
			if created {
				m.log.InfoContext(ctx, "job queued", "job", j.ID, "feature", info.ID, "repository", repo.Repo.FullName(),
					"number", t.Subject.Number, "trigger", "watch", "phase", t.Phase)
			}
		}
	}
	if len(skipped) > 0 {
		errs = append(errs, &forge.SkippedEvent{Reason: strings.Join(skipped, " ")})
	}
	return errors.Join(errs...)
}

// eventAuthor is who caused ev: the comment's author for comments, the
// issue's or pull request's author otherwise.
func eventAuthor(ev forge.Event) string {
	switch {
	case ev.Comment != nil:
		return ev.Comment.Author.Login
	case ev.Pull != nil:
		return ev.Pull.Author.Login
	case ev.Issue != nil:
		return ev.Issue.Author.Login
	}
	return ""
}
