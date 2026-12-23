package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// maxWatchedPerPoll bounds the forge reads one poll of a repository spends
// on watched events; the runs looked at least recently go first, so none
// starves.
const maxWatchedPerPoll = 10

// polled looks for the watched events (comment.thumbs_up, pull.feedback)
// on the repository's comments and pull requests that waiting runs watch,
// whatever repository the run is about. No forge event reports them, so
// each poll reads, through this repository's connection, the reactions on
// the comment or the feedback on the pull request a waiting case points
// at. It never moves a cursor; what it
// finds is consumed like any event, under a trigger id that makes it count
// once.
func (e *Engine) polled(ctx context.Context, repo forge.Repository) error {
	ids, err := queryIDs(ctx, e.o.DB, `SELECT r.id FROM runs r WHERE r.state = 'waiting' AND EXISTS (SELECT 1 FROM run_steps s
		WHERE s.run_id = r.id AND s.state = 'done' AND json_extract(s.watch, '$.repository_id') = ?)
		ORDER BY r.watched_at, r.created_at LIMIT ?`, repo.ID, maxWatchedPerPoll)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	fg, err := e.o.Forges.ForConnection(ctx, repo.ConnectionID)
	if err != nil {
		if _, broken := forge.ConnectionProblem(err); broken {
			return nil
		}
		return err
	}
	perms := permissions{}
	var errs []error
	for _, id := range ids {
		cctx, cancel := e.callCtx(ctx)
		err := e.watchRun(cctx, fg, repo, id, perms)
		cancel()
		if err != nil {
			if forge.Transient(err) || !isForgeError(err) {
				errs = append(errs, err)
			} else {
				e.log.WarnContext(ctx, "engine: cannot read a watched event", "run", id, "err", err)
			}
		}
		if _, err := e.o.DB.ExecContext(ctx, `UPDATE runs SET watched_at = ? WHERE id = ?`, store.Millis(e.now()), id); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// watchRun checks the open wait of one run for watched events.
func (e *Engine) watchRun(ctx context.Context, fg forge.Forge, repo forge.Repository, runID string, perms permissions) error {
	st, err := e.loadState(ctx, runID)
	if err != nil || st.run.State != StateWaiting {
		return err
	}
	for i := range st.list {
		r := &st.list[i]
		if r.Kind != kindWait || r.State != StateWaiting {
			continue
		}
		s := st.def.StepAt(r.Path)
		if s == nil || s.Wait == nil {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(s.Wait.For)) {
			for _, m := range s.Wait.For[name] {
				var ok bool
				switch m.Event {
				case "comment.thumbs_up":
					ok, err = e.watchThumbsUp(ctx, fg, repo, st, r, name, m, perms)
				case "pull.feedback":
					ok, err = e.watchFeedback(ctx, fg, repo, st, r, name, m, perms)
				case "pull.closed":
					ok, err = e.watchClosed(ctx, fg, repo, st, r, name, m)
				default:
					continue
				}
				if err != nil || ok {
					return err
				}
			}
		}
	}
	return nil
}

// watched is the step row m's of points at, the latest finished row of
// that step, when what it watches is in repo; the poll of its own
// repository reads it otherwise.
func watched(st *state, of string, repo forge.Repository) *stepRow {
	w := latestDone(st, of)
	if w == nil || cmp.Or(w.Watch.RepositoryID, st.run.RepositoryID) != repo.ID {
		return nil
	}
	return w
}

// latestDone is the step's latest finished row: the last iteration, and
// of rows finished in the same millisecond the later started.
func latestDone(st *state, stepID string) *stepRow {
	var last *stepRow
	for i := range st.list {
		r := &st.list[i]
		if r.StepID != stepID || r.State != StateDone {
			continue
		}
		if last == nil || r.FinishedAt.After(last.FinishedAt) ||
			(r.FinishedAt.Equal(last.FinishedAt) && iterationLess(last.Iteration, r.Iteration)) {
			last = r
		}
	}
	return last
}

// iterationLess orders iterations ("", "0", "1.2") numerically.
func iterationLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(pa), len(pb)) {
		na, _ := strconv.Atoi(pa[i])
		nb, _ := strconv.Atoi(pb[i])
		if na != nb {
			return na < nb
		}
	}
	return len(pa) < len(pb)
}

// permissions caches who has write access, by lower-cased login. It lives for
// one poll of one repository: without it a bot that leaves 20 comments costs
// 20 requests on every poll, and keeping it longer would miss access changes.
type permissions map[string]bool

// fromOK applies a matcher's from and write access to a watched event's
// author.
func (p permissions) fromOK(ctx context.Context, fg forge.Forge, repo forge.Repository, m workflow.Match, me self, login string) (bool, error) {
	if login == "" || me.is(login) {
		return false, nil
	}
	if len(m.From) > 0 && !containsFold(m.From, login) {
		return false, nil
	}
	key := strings.ToLower(login)
	if ok, known := p[key]; known {
		return ok, nil
	}
	ok, err := forge.CanCommand(ctx, fg, repo.Repo, forge.Comment{Author: forge.User{Login: login}})
	if err == nil {
		p[key] = ok
	}
	return ok, err
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(strings.TrimPrefix(x, "@"), s) {
			return true
		}
	}
	return false
}

// watchThumbsUp consumes a thumbs-up on the watched comment, given after
// its current text was posted (Watch.Since): a revised plan makes older
// reactions void.
func (e *Engine) watchThumbsUp(ctx context.Context, fg forge.Forge, repo forge.Repository, st *state, row *stepRow, outcome string, m workflow.Match, perms permissions) (bool, error) {
	w := watched(st, m.Of, repo)
	if w == nil || w.Watch.CommentID == 0 || !fg.Capabilities().ReactionUsers {
		return false, nil
	}
	reactions, err := fg.ListCommentReactions(ctx, repo.Repo, w.Watch.CommentID)
	if errors.Is(err, forge.ErrNotFound) {
		// Someone deleted the comment: nothing is left to react to, and
		// posting it again would undo what they did. The run ends quietly,
		// under an outcome no finally step of the templates writes for.
		_, err := e.cancelRun(ctx, st.run.ID, OutcomeCommentDeleted, "The comment it waited on was deleted.", nil,
			fmt.Sprintf("%s/comment.deleted:%d", repo.ID, w.Watch.CommentID))
		if isStateError(err) {
			return false, nil
		}
		return err == nil, err
	}
	if err != nil {
		return false, err
	}
	me, err := selfOf(ctx, fg)
	if err != nil {
		return false, err
	}
	for _, re := range reactions {
		if re.Reaction != forge.ReactionThumbsUp || re.At.IsZero() || re.At.Before(w.Watch.Since) {
			continue
		}
		ok, err := perms.fromOK(ctx, fg, repo, m, me, re.Login)
		if err != nil {
			return false, err
		}
		if !ok {
			continue
		}
		rec := watchedRecord(st, "comment.thumbs_up", re.Login)
		tid := fmt.Sprintf("%s/comment.thumbs_up:%d:%s:%d", repo.ID, w.Watch.CommentID, strings.ToLower(re.Login), store.Millis(re.At))
		// An earlier wait of the run may have taken this one; go on to the
		// next person's.
		if taken, err := e.consumeWait(ctx, st, row, outcome, rec, tid, nil); err != nil || taken {
			return taken, err
		}
	}
	return false, nil
}

// watchFeedback consumes feedback on the watched pull request that no
// earlier wait of the run counted: reviews and inline comments of people
// with write access (narrowed by from), not the assistant's own, not
// empty, not an approving review. The trigger id holds the head and the
// newest item, and every item is recorded as seen with it.
func (e *Engine) watchFeedback(ctx context.Context, fg forge.Forge, repo forge.Repository, st *state, row *stepRow, outcome string, m workflow.Match, perms permissions) (bool, error) {
	w := watched(st, m.Of, repo)
	if w == nil || w.Watch.Pull == 0 || !fg.Capabilities().ReviewReplies {
		return false, nil
	}
	fbs, err := fg.ListPullFeedback(ctx, repo.Repo, w.Watch.Pull)
	if err != nil {
		return false, err
	}
	me, err := selfOf(ctx, fg)
	if err != nil {
		return false, err
	}
	seen, err := e.seenItems(ctx, st.run.ID)
	if err != nil {
		return false, err
	}
	var keys []string
	var refs []any
	var newest int64
	by := ""
	for _, fb := range fbs {
		key := "seen:" + repo.ID + ":" + string(fb.Kind) + ":" + strconv.FormatInt(fb.ID, 10)
		if seen[key] || strings.TrimSpace(fb.Body) == "" || (fb.Kind == forge.FeedbackReview && fb.State == forge.ReviewApproved) {
			continue
		}
		ok, err := perms.fromOK(ctx, fg, repo, m, me, fb.Author)
		if err != nil {
			return false, err
		}
		if !ok {
			continue
		}
		keys = append(keys, key)
		refs = append(refs, map[string]any{"kind": string(fb.Kind), "id": fb.ID})
		if fb.ID >= newest {
			newest, by = fb.ID, fb.Author
		}
	}
	if len(keys) == 0 {
		return false, nil
	}
	pull, err := fg.GetPull(ctx, repo.Repo, w.Watch.Pull)
	if err != nil {
		return false, err
	}
	rec := watchedRecord(st, "pull.feedback", by)
	ref, err := e.repoRef(ctx, repo)
	if err != nil {
		return false, err
	}
	rec["item"] = normalizeMap(pullData(pull, ref, me))
	// The items this event counts, recorded as seen with it: the step that
	// answers them must not list them again, or it would answer items
	// that came later, which the next wait then counts again.
	rec["feedback"] = normalizeMap(map[string]any{"l": refs})["l"]
	tid := fmt.Sprintf("%s/pull.feedback:%d:%s:%d", repo.ID, w.Watch.Pull, pull.HeadSHA, newest)
	return e.consumeWait(ctx, st, row, outcome, rec, tid, keys)
}

// watchClosed consumes the end of the watched pull request when no event
// reported it to this wait: it was merged or closed while the run was busy
// (the event found no open wait then and is gone), or it was deleted. The
// pull request's state decides, read on every poll while the run waits.
func (e *Engine) watchClosed(ctx context.Context, fg forge.Forge, repo forge.Repository, st *state, row *stepRow, outcome string, m workflow.Match) (bool, error) {
	if m.Of == "" {
		return false, nil
	}
	w := watched(st, m.Of, repo)
	if w == nil || w.Watch.Pull == 0 {
		return false, nil
	}
	ref, err := e.repoRef(ctx, repo)
	if err != nil {
		return false, err
	}
	me, err := selfOf(ctx, fg)
	if err != nil {
		return false, err
	}
	pull, err := fg.GetPull(ctx, repo.Repo, w.Watch.Pull)
	var item map[string]any
	switch {
	case errors.Is(err, forge.ErrNotFound):
		item = pullData(forge.PullRequest{Number: w.Watch.Pull, State: forge.StateClosed}, ref, me)
	case err != nil:
		return false, err
	case pull.State == forge.StateOpen:
		return false, nil
	default:
		item = pullData(pull, ref, me)
	}
	rec := watchedRecord(st, "pull.closed", "")
	rec["item"] = normalizeMap(item)
	tid := fmt.Sprintf("%s/pull.closed:%d:state", repo.ID, w.Watch.Pull)
	return e.consumeWait(ctx, st, row, outcome, rec, tid, nil)
}

func (e *Engine) seenItems(ctx context.Context, runID string) (map[string]bool, error) {
	rows, err := e.o.DB.QueryContext(ctx, `SELECT trigger_id FROM run_events WHERE run_id = ? AND use = 'seen'`, runID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

// watchedRecord is a watched event as templates read it: its item is the
// run's item as the run started.
func watchedRecord(st *state, name, author string) map[string]any {
	item, _ := st.run.Data["item"].(map[string]any)
	return normalizeMap(eventData(name, author, item, nil, nil))
}

func normalizeMap(m map[string]any) map[string]any {
	v, err := roundTrip(m)
	if err != nil {
		return m
	}
	out, _ := v.(map[string]any)
	return out
}
