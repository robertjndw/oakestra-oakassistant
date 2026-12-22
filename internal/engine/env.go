package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// env builds what a step sees. Its inputs are resolved again from the
// template data: the walker rebuilds the same data from the same rows, so
// they are the inputs the row was started with, fenced parts included.
func (e *Engine) env(ctx context.Context, st *state, s *workflow.Step, row *stepRow, data map[string]any, loop *loopCtx) (steps.Env, error) {
	typ, ok := e.catalog.Step(s.Uses)
	if !ok {
		return steps.Env{}, fmt.Errorf("engine: unknown step type %q", s.Uses)
	}
	inputs, err := workflow.ResolveInputs(typ, s.With, data)
	if err != nil {
		return steps.Env{}, fmt.Errorf("engine: resolve inputs of %s: %w", stepLabel(s), err)
	}
	// A run without an item has no repository: Repository and Forge stay
	// zero, and a step reaches only the repository its input names.
	var repo forge.Repository
	var fg forge.Forge
	if !st.run.ItemLess {
		if repo, err = e.o.Repos.GetRepository(ctx, st.run.RepositoryID); err != nil {
			return steps.Env{}, err
		}
		if fg, err = e.forgeFor(ctx, st, repo); err != nil {
			return steps.Env{}, err
		}
	} else if ref := onRepository(inputs); ref != "" {
		// An action on an item an earlier step produced (its on input, an
		// issue or pull request output) works in that item's repository,
		// which the producing step named.
		if repo, err = e.repoByRef(ctx, ref); err != nil {
			return steps.Env{}, err
		}
		if fg, err = e.forgeFor(ctx, st, repo); err != nil {
			return steps.Env{}, err
		}
	}
	target, tfg := repo, fg
	if ref := e.targetRef(s); ref != "" {
		if target, err = e.repoByRef(ctx, ref); err != nil {
			return steps.Env{}, err
		}
		if target.ID != repo.ID || st.run.ItemLess {
			if tfg, err = e.forgeFor(ctx, st, target); err != nil {
				return steps.Env{}, err
			}
		}
	}
	prev, err := e.previous(ctx, st, s)
	if err != nil {
		return steps.Env{}, err
	}
	item, _ := st.run.Data["item"].(map[string]any)
	iteration := 0
	if loop != nil {
		iteration = loop.index
	}
	runID := st.run.ID
	var repoRef string
	if repo.ID != "" {
		if repoRef, err = e.repoRef(ctx, repo); err != nil {
			return steps.Env{}, err
		}
	}
	integ := e.o.Integrations
	if st.run.DryRun {
		integ = steps.ReadOnlyIntegrations(integ)
	}
	return steps.Env{
		Integrations: integ,
		Decider:      e.o.Decider,
		Run: steps.Run{ID: runID, WorkflowID: st.run.WorkflowID, WorkflowName: st.name, Version: st.run.Version,
			DryRun: st.run.DryRun, Automatic: st.run.Automatic, Author: st.run.Author, ParentRunID: st.run.ParentRunID,
			AllowPrivateToPublic: st.def.AllowPrivateToPublic, ItemLess: st.run.ItemLess},
		Step:          steps.Info{ID: s.ID, Path: row.Path, Uses: s.Uses, Iteration: iteration, Attempt: row.Attempt},
		Repository:    repo,
		RepositoryRef: repoRef,
		Forge:         fg,
		Target:        target,
		TargetForge:   tfg,
		Item:          steps.Item{Subject: st.run.Subject, Data: item},
		Event:         forgeEvent(st.run),
		Inputs:        inputs,
		Provenance:    e.provenance(st, s),
		Data:          data,
		Previous:      prev,
		Earlier:       earlier(st, s, row),
		Changes: func(ctx context.Context, ref any) (*steps.Changes, error) {
			return e.changesOf(ctx, runID, ref)
		},
		Now: e.o.Now,
	}, nil
}

// onRepository is the repository reference of a resolved on input, "" when
// there is none.
func onRepository(inputs map[string]any) string {
	m, _ := inputs["on"].(map[string]any)
	ref, _ := m["repository"].(string)
	return ref
}

// provenance says where each string input of s came from, from the pinned
// definition and the catalog, never from the text: an input without a
// template is the author's, and one that is exactly an output the catalog
// marks as rendered is that step type's own vetted text. Everything else is
// left out and counts as untrusted.
func (e *Engine) provenance(st *state, s *workflow.Step) map[string]steps.Provenance {
	out := map[string]steps.Provenance{}
	for name, v := range s.With {
		str, ok := v.(string)
		if !ok {
			continue
		}
		if !workflow.HasTemplate(str) {
			out[name] = steps.ProvAuthored
			continue
		}
		path, ok := workflow.ExactReference(str)
		if !ok {
			continue
		}
		seg := strings.Split(path, ".")
		if len(seg) != 3 || seg[0] != "steps" {
			continue
		}
		src := st.def.StepByID(seg[1])
		if src == nil {
			continue
		}
		typ, ok := e.catalog.Step(src.Uses)
		if !ok {
			continue
		}
		for _, o := range typ.Outputs {
			if o.Name == seg[2] && o.Rendered {
				out[name] = steps.ProvRendered
			}
		}
	}
	return out
}

// forgeFor is the forge of repo's connection as the run's steps get it:
// read-only in a dry run.
func (e *Engine) forgeFor(ctx context.Context, st *state, repo forge.Repository) (forge.Forge, error) {
	fg, err := e.o.Forges.ForConnection(ctx, repo.ConnectionID)
	if err != nil {
		return nil, err
	}
	if st.run.DryRun {
		return readOnly{fg}, nil
	}
	return fg, nil
}

// targetRef is the repository input of s, "" when s acts on the run's
// repository. Validate makes repository inputs literals, so the pinned
// definition holds the value.
func (e *Engine) targetRef(s *workflow.Step) string {
	typ, ok := e.catalog.Step(s.Uses)
	if !ok {
		return ""
	}
	for _, in := range typ.Inputs {
		if in.Type != workflow.TypeRepository {
			continue
		}
		if v, ok := s.With[in.Name].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

// targetID is the id of the repository s acts on.
func (e *Engine) targetID(ctx context.Context, st *state, s *workflow.Step) (string, error) {
	ref := e.targetRef(s)
	if ref == "" {
		return st.run.RepositoryID, nil
	}
	r, err := e.repoByRef(ctx, ref)
	if err != nil {
		return "", err
	}
	return r.ID, nil
}

// repoByRef resolves a account:owner/name reference. One that names
// nothing any more (the repository or connection was removed after the
// workflow was saved) is a problem that will not pass by itself.
func (e *Engine) repoByRef(ctx context.Context, ref string) (forge.Repository, error) {
	conns, err := e.o.Repos.ListConnections(ctx)
	if err != nil {
		return forge.Repository{}, err
	}
	all, err := e.o.Repos.ListRepositories(ctx, forge.RepositoryFilter{})
	if err != nil {
		return forge.Repository{}, err
	}
	r, problem := findRepository(conns, all, ref)
	if problem != "" {
		return forge.Repository{}, &stuckError{msg: problem}
	}
	return r, nil
}

// forgeEvent is the forge event that started the run, kept beside the
// template data.
func forgeEvent(r Run) *forge.Event {
	raw, ok := r.Data["forge_event"]
	if !ok {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var ev forge.Event
	if json.Unmarshal(b, &ev) != nil {
		return nil
	}
	return &ev
}

// changesOf reads a change set a step of this run kept, with the
// repository its job checked out as the job's row records it; a reference
// to another run's job reads as nothing.
func (e *Engine) changesOf(ctx context.Context, runID string, ref any) (*steps.Changes, error) {
	jobID, ok := steps.ChangesJob(ref)
	if !ok {
		return nil, nil
	}
	var n int
	if err := e.o.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM run_steps WHERE run_id = ? AND job_id = ?`, runID, jobID).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, nil
	}
	cs, err := e.o.Jobs.Changes(ctx, jobID)
	if err != nil || cs == nil {
		return nil, err
	}
	j, err := e.o.Jobs.Get(ctx, jobID)
	if err != nil {
		return nil, err
	}
	return &steps.Changes{Set: cs, Repository: j.CheckoutRepositoryID}, nil
}

// previous is the latest output of the same step (by id) of the same
// workflow on the same item from an earlier real run.
func (e *Engine) previous(ctx context.Context, st *state, s *workflow.Step) (*steps.Previous, error) {
	if s.ID == "" {
		return nil, nil
	}
	if st.run.ItemLess {
		return e.previousItemLess(ctx, st, s)
	}
	var runID, outcome, outputs string
	var preview sql.NullString
	var finished int64
	err := e.o.DB.QueryRowContext(ctx, `SELECT s.run_id, s.outcome, s.outputs, s.preview, s.finished_at
		FROM run_steps s JOIN runs r ON r.id = s.run_id
		WHERE s.step_id = ? AND s.state = 'done' AND r.workflow_id = ? AND r.repository_id = ? AND r.item_kind = ?
		  AND r.item_number = ? AND r.id != ? AND r.dry_run = 0 AND r.created_at <= ?
		ORDER BY s.finished_at DESC, s.id DESC LIMIT 1`,
		s.ID, st.run.WorkflowID, st.run.RepositoryID, kindOf(st.run.Subject), st.run.Subject.Number, st.run.ID,
		store.Millis(st.run.CreatedAt)).Scan(&runID, &outcome, &outputs, &preview, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return previousOf(runID, outcome, outputs, preview, finished), nil
}

// previousItemLess is previous for a run without an item: the latest
// output of the step in an earlier real run of the workflow, since every
// such run is about the same nothing.
func (e *Engine) previousItemLess(ctx context.Context, st *state, s *workflow.Step) (*steps.Previous, error) {
	var runID, outcome, outputs string
	var preview sql.NullString
	var finished int64
	err := e.o.DB.QueryRowContext(ctx, `SELECT s.run_id, s.outcome, s.outputs, s.preview, s.finished_at
		FROM run_steps s JOIN runs r ON r.id = s.run_id
		WHERE s.step_id = ? AND s.state = 'done' AND r.workflow_id = ? AND r.repository_id IS NULL
		  AND r.id != ? AND r.dry_run = 0 AND r.created_at <= ?
		ORDER BY s.finished_at DESC, s.id DESC LIMIT 1`,
		s.ID, st.run.WorkflowID, st.run.ID, store.Millis(st.run.CreatedAt)).Scan(&runID, &outcome, &outputs, &preview, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return previousOf(runID, outcome, outputs, preview, finished), nil
}

func previousOf(runID, outcome, outputs string, preview sql.NullString, finished int64) *steps.Previous {
	p := &steps.Previous{RunID: runID, Outputs: decodeMap(outputs), Outcome: outcome, FinishedAt: store.FromMillis(finished)}
	if preview.Valid {
		var pv steps.Preview
		if json.Unmarshal([]byte(preview.String), &pv) == nil {
			p.Preview = &pv
		}
	}
	return p
}

// earlier lists the rows of step s that finished before row in this run,
// done or failed, in the order they finished.
func earlier(st *state, s *workflow.Step, row *stepRow) []steps.Earlier {
	if s.ID == "" {
		return nil
	}
	var out []steps.Earlier
	for i := range st.list {
		r := &st.list[i]
		if r.ID == row.ID || r.StepID != s.ID || (r.State != StateDone && r.State != StateFailed) ||
			strings.HasPrefix(r.Path, "finally") != strings.HasPrefix(row.Path, "finally") {
			continue
		}
		e := steps.Earlier{State: r.State, Outcome: r.Outcome, Outputs: r.Outputs, FinishedAt: r.FinishedAt}
		if len(r.Inputs) > 0 {
			if m := decodeMap(string(r.Inputs)); m["truncated"] != true {
				e.Inputs = m
			}
		}
		if len(r.Preview) > 0 {
			var pv steps.Preview
			if json.Unmarshal(r.Preview, &pv) == nil {
				e.Preview = &pv
			}
		}
		out = append(out, e)
	}
	slices.SortStableFunc(out, func(a, b steps.Earlier) int { return a.FinishedAt.Compare(b.FinishedAt) })
	return out
}

func runnerReport(raw json.RawMessage) steps.RunnerReport {
	var t jobapi.Transcript
	if len(raw) == 0 || json.Unmarshal(raw, &t) != nil {
		return steps.RunnerReport{}
	}
	calls := 0
	for _, c := range t.Calls {
		if c.Tool == "run" {
			calls++
		}
	}
	return steps.RunnerReport{RunTool: t.RunTool, RunCalls: calls, ChangedFiles: t.ChangedFiles}
}

// jobsEnqueue is the job of an agent step. A run without an item has no
// repository of its own: its job belongs to the repository the step checks
// out, or to none for an agent without a workspace.
func jobsEnqueue(st *state, row *stepRow, target, kit, phase, head, title, url string) jobs.Enqueue {
	repoID := st.run.RepositoryID
	if st.run.ItemLess {
		repoID = target
	}
	return jobs.Enqueue{
		Owner: OwnerName, Key: row.JobKey, RepositoryID: repoID, Kit: kit, Phase: phase,
		Subject: st.run.Subject, HeadSHA: head, Title: title, URL: url, Event: forgeEvent(st.run),
		DryRun: st.run.DryRun, Author: st.run.Author,
	}
}

// errDryRun is what every write of the forge a dry run's steps get
// answers. It wraps forge.ErrForbidden, so a step that writes anyway fails
// instead of being retried.
var errDryRun = fmt.Errorf("engine: a dry run writes nothing: %w", forge.ErrForbidden)

// readOnly is the forge of a dry run's steps: reads go through, every
// write fails. Steps return a Preview in a dry run instead of writing; this
// makes sure nothing slips through.
type readOnly struct{ forge.Forge }

var _ forge.Forge = readOnly{}

// PostReview implements forge.Forge.
func (readOnly) PostReview(context.Context, forge.Repo, int, forge.Review) (forge.PostedReview, error) {
	return forge.PostedReview{}, errDryRun
}

// RemoveReviewRequest implements forge.Forge.
func (readOnly) RemoveReviewRequest(context.Context, forge.Repo, int, string) error { return errDryRun }

// UpsertComment implements forge.Forge.
func (readOnly) UpsertComment(context.Context, forge.Repo, forge.Subject, string, string) (forge.Comment, error) {
	return forge.Comment{}, errDryRun
}

// CreateIssue implements forge.Forge.
func (readOnly) CreateIssue(context.Context, forge.Repo, forge.NewIssue) (forge.Issue, error) {
	return forge.Issue{}, errDryRun
}

// AddLabels implements forge.Forge.
func (readOnly) AddLabels(context.Context, forge.Repo, forge.Subject, []string) error {
	return errDryRun
}

// RemoveLabel implements forge.Forge.
func (readOnly) RemoveLabel(context.Context, forge.Repo, forge.Subject, string) error {
	return errDryRun
}

// SetAssignees implements forge.Forge.
func (readOnly) SetAssignees(context.Context, forge.Repo, forge.Subject, []string) error {
	return errDryRun
}

// SetIssueType implements forge.Forge.
func (readOnly) SetIssueType(context.Context, forge.Repo, int, string) error { return errDryRun }

// AddReaction implements forge.Forge.
func (readOnly) AddReaction(context.Context, forge.Repo, forge.ReactionTarget, forge.Reaction) error {
	return errDryRun
}

// CommitFiles implements forge.Forge.
func (readOnly) CommitFiles(context.Context, forge.Repo, forge.NewCommit) (string, error) {
	return "", errDryRun
}

// OpenPull implements forge.Forge.
func (readOnly) OpenPull(context.Context, forge.Repo, forge.NewPull) (forge.PullRequest, error) {
	return forge.PullRequest{}, errDryRun
}

// RequestReviewers implements forge.Forge.
func (readOnly) RequestReviewers(context.Context, forge.Repo, int, []string) error { return errDryRun }

// ReplyFeedback implements forge.Forge.
func (readOnly) ReplyFeedback(context.Context, forge.Repo, int, forge.Feedback, string) error {
	return errDryRun
}
