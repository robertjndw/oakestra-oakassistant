package engine

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// incoming is an event as the matchers see it: a forge event from the
// poller, a watched event the watcher found, or a command kept for a wait.
type incoming struct {
	// names are the neutral event names it goes by (catalog events whose
	// forge_event is the event's kind).
	names []string
	// cmd is the comment command it carries, nil for none.
	cmd *forge.Command
	// repoID and subject are the item it happened on.
	repoID  string
	subject forge.Subject
	// author is who caused it, "" when the forge does not say.
	author    string
	triggerID string
	// sender is true when author really caused it (catalog Sender), so
	// from can apply.
	sender bool
	// rerun lets it start a failed run under the same key again although
	// it is not a command (catalog Rerun).
	rerun bool
	// itemAuthor is who opened the item it happened on, for matchers with
	// by; nil matches none.
	itemAuthor func(ctx context.Context) (string, error)
	// ev is the forge event, zero for watched and kept events.
	ev forge.Event
	// writer answers whether author may run commands here, once.
	writer func(ctx context.Context) (bool, error)
	// record is the event as templates read it; item is filled in when
	// something needs it.
	record map[string]any
}

// neutralNames returns the catalog's names for a forge event kind.
func (e *Engine) neutralNames(kind forge.EventKind) (names []string, sender, rerun bool) {
	for _, et := range e.catalog.Events {
		if et.ForgeEvent != "" && et.ForgeEvent == string(kind) {
			names = append(names, et.Name)
			sender = sender || et.Sender
			rerun = rerun || et.Rerun
		}
	}
	return names, sender, rerun
}

// eventAuthor is who an event is attributed to: the comment's author for
// comments, the issue's or pull request's author otherwise (who the flood
// caps count against).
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

// targetFunc resolves what a matcher with of points at, as a run knows it.
type targetFunc func(of string) (place, bool)

// matches reports whether m matches in. targets resolves of for matchers
// in cancel_on and wait cases; without of such a matcher is about the
// run's item (item). In triggers both are unset. Commands, and everything
// a from narrows, need write access: from never widens who may cause it.
// by item_author needs none. Validation refuses it on commands and on
// matchers with of, so the item it happened on is the run's.
func matches(ctx context.Context, m workflow.Match, in *incoming, item *place, targets targetFunc) (bool, error) {
	switch {
	case m.Event != "":
		if !slices.Contains(in.names, m.Event) {
			return false, nil
		}
	case m.Command != "":
		if in.cmd == nil || in.cmd.Name != m.Command {
			return false, nil
		}
	default:
		return false, nil
	}
	switch m.On {
	case workflow.OnIssue:
		if in.subject.Pull {
			return false, nil
		}
	case workflow.OnPull:
		if !in.subject.Pull {
			return false, nil
		}
	}
	if item != nil {
		want := *item
		if m.Of != "" {
			t, ok := targets(m.Of)
			if !ok {
				return false, nil
			}
			want = t
		}
		if in.repoID != want.repoID || in.subject != want.subject {
			return false, nil
		}
	}
	if len(m.From) > 0 {
		if in.author == "" || !slices.ContainsFunc(m.From, func(l string) bool {
			return strings.EqualFold(strings.TrimPrefix(l, "@"), in.author)
		}) {
			return false, nil
		}
	}
	if m.By != "" {
		if m.By != workflow.ByItemAuthor || in.itemAuthor == nil || in.author == "" {
			return false, nil
		}
		opener, err := in.itemAuthor(ctx)
		if err != nil || !strings.EqualFold(opener, in.author) {
			return false, err
		}
	}
	if m.Command != "" || len(m.From) > 0 {
		if in.writer == nil {
			return false, nil
		}
		return in.writer(ctx)
	}
	return true, nil
}

// openerOf returns who opened the item in happened on. A comment event does
// not carry its item, so this may read the forge, once per event.
func (e *Engine) openerOf(fg forge.Forge, repo forge.Repository, in *incoming) func(ctx context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		rec, err := e.record(ctx, fg, repo, in)
		if err != nil {
			return "", err
		}
		item, _ := rec["item"].(map[string]any)
		login, _ := item["author"].(string)
		return login, nil
	}
}

// writerCheck caches whether login may run commands on repo: write access,
// and never the assistant itself.
func writerCheck(fg forge.Forge, repo forge.Repo, login string) func(ctx context.Context) (bool, error) {
	var done, ok bool
	return func(ctx context.Context) (bool, error) {
		if done {
			return ok, nil
		}
		v, err := forge.CanCommand(ctx, fg, repo, forge.Comment{Author: forge.User{Login: login}})
		if err != nil {
			return false, err
		}
		done, ok = true, v
		return ok, nil
	}
}

// describeMatchers renders matchers for a sentence: "command approve,
// comment.thumbs_up on post".
func describeMatchers(ms []workflow.Match) string {
	parts := make([]string, 0, len(ms))
	for _, m := range ms {
		s := m.Event
		if m.Command != "" {
			s = "command " + m.Command
		}
		if m.Of != "" {
			s += " on " + m.Of
		}
		if m.By == workflow.ByItemAuthor {
			s += " by the item's author"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ", ")
}

// onceScope is the once_per part of a run's dedupe key. The matcher's setting
// wins over the definition's; eventID identifies the trigger.
func onceScope(m *workflow.Match, def *workflow.Definition, item map[string]any, eventID string) string {
	switch cmp.Or(m.OncePer, def.OncePer) {
	case workflow.OncePerHead:
		head, _ := item["head_sha"].(string)
		return "head:" + head
	case workflow.OncePerEvent:
		return "event:" + eventID
	default:
		return "item"
	}
}

// dedupeKey is a run's key: workflow, repository, item and the trigger's
// once_per scope.
func dedupeKey(workflowID, repoID string, s forge.Subject, scope string) string {
	return fmt.Sprintf("wf|%s|%s|%s:%d|%s", workflowID, repoID, kindOf(s), s.Number, scope)
}
