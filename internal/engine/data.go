package engine

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// The data templates read is a plain tree of maps, lists and scalars,
// built to the object types of the workflow catalog (item, issue, pull,
// comment, command, event). A test compares it with the catalog so the
// two cannot drift apart. Values missing on the forge (who caused an
// event the forge does not attribute) are left out rather than set to "",
// so templates and field checks see them as missing.

// maxNoteBytes caps a command's note on its way into prompts and rows.
const maxNoteBytes = 4 << 10

// maxStepNote bounds the sentence a step says about what it did.
const maxStepNote = 500

// self is who the assistant is on a forge: its account and its handle.
type self struct {
	login  string
	handle string
}

func (s self) is(login string) bool {
	return login != "" && (strings.EqualFold(login, s.login) || (s.handle != "" && strings.EqualFold(login, s.handle)))
}

func selfOf(ctx context.Context, fg forge.Forge) (self, error) {
	u, err := fg.Self(ctx)
	if err != nil {
		return self{}, err
	}
	return self{login: u.Login, handle: fg.Handle()}, nil
}

func strList(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

// issueData is an issue as the catalog type issue.
func issueData(is forge.Issue, repoRef string, me self) map[string]any {
	return map[string]any{
		"kind":         itemIssue,
		"number":       int64(is.Number),
		"title":        is.Title,
		"body":         is.Body,
		"url":          is.URL,
		"state":        string(is.State),
		"author":       is.Author.Login,
		"by_assistant": me.is(is.Author.Login),
		"labels":       strList(is.Labels),
		"assignees":    strList(is.Assignees),
		"repository":   repoRef,
	}
}

// pullData is a pull request as the catalog type pull. Pull requests have
// no assignees in forge.PullRequest, so the list is empty.
func pullData(p forge.PullRequest, repoRef string, me self) map[string]any {
	return map[string]any{
		"kind":         itemPull,
		"number":       int64(p.Number),
		"title":        p.Title,
		"body":         p.Body,
		"url":          p.URL,
		"state":        string(p.State),
		"author":       p.Author.Login,
		"by_assistant": me.is(p.Author.Login),
		"labels":       strList(p.Labels),
		"assignees":    []any{},
		"repository":   repoRef,
		"draft":        p.Draft,
		"merged":       p.Merged,
		"fork":         p.IsFork,
		"head_sha":     p.HeadSHA,
		"head_ref":     p.HeadRef,
		"base_ref":     p.BaseRef,
	}
}

func commentData(c forge.Comment) map[string]any {
	return map[string]any{
		"id":     c.ID,
		"url":    c.URL,
		"body":   c.Body,
		"author": c.Author.Login,
	}
}

// commandData is a parsed command. note is everything after the command's
// name through to the end of the comment, since a change request often
// needs more than a line; it is left out when there is none.
func commandData(body string, cmd forge.Command) map[string]any {
	m := map[string]any{"name": cmd.Name, "args": cmd.Args}
	if n := commandNote(body, cmd); n != "" {
		m["note"] = n
	}
	return m
}

func commandNote(body string, cmd forge.Command) string {
	args := strings.TrimSpace(cmd.Args)
	if args == "" {
		return ""
	}
	note := args
	if i := strings.Index(body, args); i >= 0 {
		note = strings.TrimSpace(body[i:])
	}
	return forge.ClipText(note, maxNoteBytes)
}

// eventData is an event as the catalog type event.
func eventData(name, author string, item, comment, command map[string]any) map[string]any {
	m := map[string]any{"name": name, "item": item}
	if author != "" {
		m["author"] = author
	}
	if comment != nil {
		m["comment"] = comment
	}
	if command != nil {
		m["command"] = command
	}
	return m
}

// repoRef is a repository as workflows name it: connection:owner/name.
func (e *Engine) repoRef(ctx context.Context, repo forge.Repository) (string, error) {
	conns, err := e.o.Repos.ListConnections(ctx)
	if err != nil {
		return "", err
	}
	for _, c := range conns {
		if c.ID == repo.ConnectionID {
			return c.Name + ":" + repo.Repo.FullName(), nil
		}
	}
	return "", fmt.Errorf("engine: connection %s of repository %s not found", repo.ConnectionID, repo.ID)
}

// fetchItem reads the issue or pull request s from the forge as item data.
func (e *Engine) fetchItem(ctx context.Context, fg forge.Forge, repo forge.Repository, s forge.Subject) (map[string]any, error) {
	ref, err := e.repoRef(ctx, repo)
	if err != nil {
		return nil, err
	}
	me, err := selfOf(ctx, fg)
	if err != nil {
		return nil, err
	}
	if s.Pull {
		p, err := fg.GetPull(ctx, repo.Repo, s.Number)
		if err != nil {
			return nil, err
		}
		return pullData(p, ref, me), nil
	}
	is, err := fg.GetIssue(ctx, repo.Repo, s.Number)
	if err != nil {
		return nil, err
	}
	return issueData(is, ref, me), nil
}

// runMap is run.* in finally. uses is the step type of the step the run
// ended at, so a finally step can tell where the run stood without knowing
// the ids an author gave the steps.
func runMap(r Run, def *workflow.Definition) map[string]any {
	m := map[string]any{"state": r.State, "outcome": r.Outcome}
	if r.Reason != "" {
		m["reason"] = r.Reason
	}
	if r.EndStep != "" {
		m["step"] = r.EndStep
		if s := stepByID(def, r.EndStep); s != nil && s.Uses != "" {
			m["uses"] = s.Uses
		}
	}
	if len(r.EndEvent) > 0 {
		m["event"] = r.EndEvent
	}
	return m
}

// record is steps.<id> for a finished row: its state, its outcome where
// it has one, a wait's event and the outputs. A failed or skipped step has
// only its state, so whatever needs its outputs is skipped.
func record(row *stepRow) map[string]any {
	rec := map[string]any{"state": row.State}
	if row.State != StateDone {
		return rec
	}
	maps.Copy(rec, row.Outputs)
	if row.Outcome != "" {
		rec["outcome"] = row.Outcome
	}
	if row.Kind == kindWait && len(row.Event) > 0 {
		rec["event"] = row.Event
	}
	return rec
}

func stepByID(def *workflow.Definition, id string) *workflow.Step {
	if def == nil {
		return nil
	}
	return def.StepByID(id)
}
