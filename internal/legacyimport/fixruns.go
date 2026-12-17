package legacyimport

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// fixRun is one row of fix_runs, the fix_issue feature's table, which the
// import only reads and leaves as it is.
type fixRun struct {
	repoID       string
	issue        int
	state        string
	plan         string
	commentID    int64
	postedAt     int64
	approvedBy   string
	branch       string
	commitSHA    string
	pr           int
	rounds       int
	answered     []string
	publishJobID string
	createdAt    int64
}

// States of fix_runs.
const (
	fixPlanning     = "planning"
	fixAwaiting     = "awaiting_approval"
	fixImplementing = "implementing"
	fixPROpen       = "pr_open"
	fixHandedOver   = "handed_over"
)

func readFixRuns(ctx context.Context, q store.Querier) ([]fixRun, error) {
	rows, err := q.QueryContext(ctx, `SELECT repository_id, issue, state, plan, plan_comment_id, plan_posted_at, approved_by,
		branch, commit_sha, pr_number, feedback_rounds, answered, publish_job_id, created_at
		FROM fix_runs WHERE state IN ('planning', 'awaiting_approval', 'implementing', 'pr_open', 'handed_over')
		ORDER BY repository_id, issue`)
	if err != nil {
		return nil, fmt.Errorf("legacyimport: read fix_runs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []fixRun
	for rows.Next() {
		var r fixRun
		var answered string
		if err := rows.Scan(&r.repoID, &r.issue, &r.state, &r.plan, &r.commentID, &r.postedAt, &r.approvedBy, &r.branch,
			&r.commitSHA, &r.pr, &r.rounds, &answered, &r.publishJobID, &r.createdAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(answered), &r.answered); err != nil {
			r.answered = nil
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// subjectInfo is what the features' jobs recorded about an issue or pull
// request: enough for the run's item without asking the forge, which may be
// down while the import runs.
type subjectInfo struct {
	title, url, author string
	// key is the dedupe key's last part of the earliest plan job, the
	// trigger that started the run.
	key string
}

func readSubject(ctx context.Context, q store.Querier, repoID, kind string, number int, phase string) (subjectInfo, error) {
	var s subjectInfo
	where := ""
	args := []any{repoID, kind, number}
	if phase != "" {
		where = " AND phase = ?"
		args = append(args, phase)
	}
	rows, err := q.QueryContext(ctx, `SELECT subject_title, subject_url, author, dedupe_key FROM jobs
		WHERE repository_id = ? AND subject_kind = ? AND number = ? AND owner = 'features'`+where+`
		ORDER BY created_at DESC`, args...)
	if err != nil {
		return s, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var title, url, author, key string
		if err := rows.Scan(&title, &url, &author, &key); err != nil {
			return s, err
		}
		if s.title == "" {
			s.title, s.url = title, url
		}
		// The earliest job with an author is the one that started the run.
		if author != "" {
			s.author = author
		}
		s.key = lastKeyPart(key)
	}
	return s, rows.Err()
}

// lastKeyPart is the trigger part of a jobs.dedupe_key, which the features
// wrote as kind|connection|owner/name|feature|number|key.
func lastKeyPart(key string) string {
	parts := strings.SplitN(key, "|", 6)
	if len(parts) < 6 {
		return ""
	}
	return parts[5]
}

// Sentences of a fix run that could not be carried over. They end a run
// through its finally steps, which put the reason on the plan comment
// (fixplan.EndReason keeps the first sentence) followed by how to start
// again.
const (
	reasonPlanning     = "OakAssistant was updated while it was writing this plan."
	reasonImplementing = "OakAssistant was updated while it was writing the change."
)

// fixRunPlan turns one fix run into a run of the fix workflow g, or
// reports why it cannot. It returns ok false with a problem recorded.
func (p *plan) fixRunPlan(ctx context.Context, q store.Querier, fr fixRun, g *group, now time.Time) (engine.ImportRun, bool, error) {
	r, known := p.byID[fr.repoID]
	if !known {
		return engine.ImportRun{}, false, nil
	}
	issue := forge.IssueSubject(fr.issue)
	if g == nil {
		p.fixProblem(r, fr, "fix_issue is off on this repository, so OakAssistant no longer follows this issue's fix; %s",
			stateAdvice(fr))
		return engine.ImportRun{}, false, nil
	}
	apply, approval := g.mode == modeApply, g.mode == modeApply && g.fix.RequireApproval
	switch fr.state {
	case fixAwaiting:
		if apply && !approval {
			p.fixProblem(r, fr, "the plan waits for an approval, but fix_issue no longer requires one here, so the run was not carried over; comment /oak fix to start over")
			return engine.ImportRun{}, false, nil
		}
	case fixPROpen, fixHandedOver:
		if !apply {
			p.fixProblem(r, fr, "pull request #%d stays open, but fix_issue is not in apply mode here, so OakAssistant no longer answers feedback on it", fr.pr)
			return engine.ImportRun{}, false, nil
		}
	case fixImplementing:
		if !apply {
			p.fixProblem(r, fr, "the change was being written, but fix_issue is not in apply mode here, so the plan comment was not updated; comment /oak fix to start over")
			return engine.ImportRun{}, false, nil
		}
	}
	info, err := readSubject(ctx, q, fr.repoID, "issue", fr.issue, "plan")
	if err != nil {
		return engine.ImportRun{}, false, err
	}
	item := map[string]any{"kind": "issue", "number": int64(fr.issue), "title": info.title, "url": info.url, "state": "open",
		"by_assistant": false, "labels": []any{}, "assignees": []any{}, "repository": r.ref}
	event := map[string]any{"name": eventName(info.key), "item": item}
	if info.author != "" {
		event["author"] = info.author
	}
	// The fix templates run once per event: the run takes the key of the
	// trigger that started the feature's run, so that trigger delivered
	// again finds it taken. A run started otherwise (a manual run) gets
	// the item's key, which no trigger of these templates makes; while it
	// waits, if_running keeps a second run off the issue.
	scope := "item"
	if s := scopeOf(FeatureFix, fr.repoID, info.key); strings.HasPrefix(s, "event:") {
		scope = s
	}
	run := engine.ImportRun{Workflow: g.index, RepositoryID: fr.repoID, Subject: issue, Scope: scope, Item: item, Event: event,
		Author: info.author, CreatedAt: store.FromMillis(fr.createdAt)}
	var planOut map[string]any
	if fr.plan != "" {
		if err := json.Unmarshal([]byte(fr.plan), &planOut); err != nil {
			planOut = nil
		}
	}
	planned := func(iter string) []engine.ImportStep {
		summary, _ := planOut["summary"].(string)
		summary = safetext.Line(summary, featurekit.MaxPlanSummary)
		return []engine.ImportStep{
			{StepID: "plan", Iteration: iter, State: engine.StateDone, Outcome: "planned",
				Outputs: map[string]any{"plan": planOut, "summary": summary}},
			{StepID: "gone", Iteration: iter, State: engine.StateSkipped, Error: engine.SkipCondition},
			{StepID: "post", Iteration: iter, State: engine.StateDone,
				Outputs: map[string]any{"comment": map[string]any{"id": fr.commentID, "url": "", "body": "", "author": ""}, "url": ""},
				Watch:   &steps.Watch{CommentID: fr.commentID, Since: store.FromMillis(fr.postedAt)}, WatchRepositoryID: fr.repoID},
			{StepID: "cannot_plan", Iteration: iter, State: engine.StateSkipped, Error: engine.SkipCondition},
		}
	}
	needPlan := fr.state != fixPlanning
	if needPlan && (planOut == nil || fr.commentID == 0) {
		p.fixProblem(r, fr, "its stored plan or plan comment could not be read, so the run was not carried over; comment /oak fix to start over")
		return engine.ImportRun{}, false, nil
	}
	switch fr.state {
	case fixPlanning:
		run.State, run.FinallyPending, run.Outcome, run.EndStep = engine.StateCancelled, true, engine.StateCancelled, "plan"
		run.Reason, run.EndedAt = reasonPlanning, now
		run.Steps = []engine.ImportStep{
			{StepID: "planning", State: "cancelled"},
			{StepID: "plan", Iteration: "0", State: "cancelled", Error: reasonPlanning},
		}
	case fixAwaiting:
		run.State = engine.StateWaiting
		run.Steps = append([]engine.ImportStep{{StepID: "planning", State: engine.StateRunning}}, planned("0")...)
		days := g.fix.PlanExpiryDays
		run.Steps = append(run.Steps, engine.ImportStep{StepID: "approval", Iteration: "0", State: engine.StateWaiting,
			Deadline: store.FromMillis(fr.postedAt).Add(time.Duration(days) * 24 * time.Hour)})
	case fixImplementing:
		run.State, run.FinallyPending, run.Outcome, run.EndStep = engine.StateCancelled, true, engine.StateCancelled, "code"
		run.Reason, run.EndedAt = reasonImplementing, now
		run.Steps = append(p.approvedSteps(fr, g, planned), engine.ImportStep{StepID: "code", State: "cancelled", Error: reasonImplementing})
	case fixPROpen, fixHandedOver:
		if fr.pr == 0 || fr.branch == "" {
			p.fixProblem(r, fr, "its pull request or branch is not recorded, so the run was not carried over")
			return engine.ImportRun{}, false, nil
		}
		prInfo, err := readSubject(ctx, q, fr.repoID, "pull", fr.pr, "")
		if err != nil {
			return engine.ImportRun{}, false, err
		}
		run.State = engine.StateWaiting
		run.Steps = p.approvedSteps(fr, g, planned)
		pull := map[string]any{"kind": "pull", "number": int64(fr.pr), "title": prInfo.title, "body": "", "url": prInfo.url,
			"state": "open", "author": "", "by_assistant": true, "labels": []any{}, "assignees": []any{}, "repository": r.ref,
			"draft": false, "merged": false, "fork": false, "head_sha": fr.commitSHA, "head_ref": fr.branch, "base_ref": ""}
		run.Steps = append(run.Steps,
			engine.ImportStep{StepID: "code", State: engine.StateDone, Outcome: "done", Outputs: map[string]any{"title": prInfo.title, "body": ""}},
			engine.ImportStep{StepID: "not_built", State: engine.StateSkipped, Error: engine.SkipCondition},
			engine.ImportStep{StepID: "blocked", State: engine.StateSkipped, Error: engine.SkipCondition},
			engine.ImportStep{StepID: "pr", State: engine.StateDone,
				Outputs: map[string]any{"pull": pull, "url": prInfo.url, "number": int64(fr.pr), "branch": fr.branch},
				Claim: map[string]any{"branch": fr.branch, "commit": fr.commitSHA, "made": fr.commitSHA, "pull": fr.pr, "url": prInfo.url,
					"labeled": true, "reviewed": true},
				Watch: &steps.Watch{Pull: fr.pr}, WatchRepositoryID: fr.repoID},
			engine.ImportStep{StepID: "opened", State: engine.StateDone},
		)
		run.Targets = []engine.ImportTarget{{RepositoryID: fr.repoID, Subject: forge.PullSubject(fr.pr)}}
		// One done round per published round, so fix.push_and_reply's
		// history counts them toward max_feedback_rounds and skips what
		// they answered.
		iter := 0
		for ; iter < fr.rounds; iter++ {
			it := strconv.Itoa(iter)
			answered := []any{}
			if iter == fr.rounds-1 {
				answered = strs(fr.answered)
			}
			run.Steps = append(run.Steps,
				engine.ImportStep{StepID: "review", Iteration: it, State: engine.StateDone, Outcome: "feedback",
					Event: map[string]any{"name": "pull.feedback", "item": pull}},
				engine.ImportStep{StepID: "hand_over", Iteration: it, State: engine.StateDone, Outputs: map[string]any{"handed": false}},
				engine.ImportStep{StepID: "revise", Iteration: it, State: engine.StateSkipped, Error: "Carried over from before the update."},
				engine.ImportStep{StepID: "push", Iteration: it, State: engine.StateDone, Outcome: "nothing",
					Outputs: map[string]any{"answered": answered, "rounds": int64(iter + 1)}},
			)
		}
		if fr.rounds == 0 && len(fr.answered) > 0 {
			p.fixProblem(r, fr, "it lists answered feedback without a published round; the answers are kept as seen, but not counted as a round")
		}
		it := strconv.Itoa(iter)
		if fr.state == fixPROpen {
			run.Steps = append(run.Steps,
				engine.ImportStep{StepID: "feedback", State: engine.StateRunning},
				engine.ImportStep{StepID: "review", Iteration: it, State: engine.StateWaiting, Deadline: now.Add(365 * 24 * time.Hour)})
		} else {
			run.Steps = append(run.Steps,
				engine.ImportStep{StepID: "review", Iteration: it, State: engine.StateDone, Outcome: "feedback",
					Event: map[string]any{"name": "pull.feedback", "item": pull}},
				engine.ImportStep{StepID: "hand_over", Iteration: it, State: engine.StateDone, Outputs: map[string]any{"handed": true}},
				engine.ImportStep{StepID: "revise", Iteration: it, State: engine.StateSkipped, Error: engine.SkipCondition},
				engine.ImportStep{StepID: "push", Iteration: it, State: engine.StateSkipped, Error: "Carried over from before the update."},
				engine.ImportStep{StepID: "feedback", State: engine.StateDone, Outcome: "until",
					Outputs: map[string]any{"iterations": int64(iter + 1)}},
				engine.ImportStep{StepID: "handed", State: engine.StateWaiting, Deadline: now.Add(365 * 24 * time.Hour)})
		}
		for _, a := range fr.answered {
			kind, id, ok := strings.Cut(a, ":")
			if !ok {
				continue
			}
			if kind == "comment" {
				// A command on the pull request: its event is recognised
				// by its trigger id, so a redelivery is not answered again.
				run.Events = append(run.Events, engine.ImportEvent{TriggerID: fr.repoID + "/" + string(forge.EventCommentCreated) + ":" + id, Use: "wait"})
				continue
			}
			run.Events = append(run.Events, engine.ImportEvent{TriggerID: "seen:" + fr.repoID + ":" + kind + ":" + id, Use: "seen"})
		}
	default:
		return engine.ImportRun{}, false, nil
	}
	return run, true, nil
}

// approvedSteps are the rows of a run whose plan was approved, or built
// without an approval: the planning repeat done after one iteration, the
// ends that did not apply and the approved status.
func (p *plan) approvedSteps(fr fixRun, g *group, planned func(string) []engine.ImportStep) []engine.ImportStep {
	out := []engine.ImportStep{{StepID: "planning", State: engine.StateDone, Outcome: workflow.OutcomeUntil,
		Outputs: map[string]any{"iterations": int64(1)}}}
	out = append(out, planned("0")...)
	noApproval := engine.SkipSwitchedOff
	if g.fix.RequireApproval {
		ev := map[string]any{"name": "comment.created"}
		if fr.approvedBy != "" {
			ev["author"] = fr.approvedBy
		}
		out = append(out, engine.ImportStep{StepID: "approval", Iteration: "0", State: engine.StateDone, Outcome: "approved", Event: ev})
		noApproval = engine.SkipCondition
	} else {
		out = append(out, engine.ImportStep{StepID: "approval", Iteration: "0", State: engine.StateSkipped, Error: engine.SkipSwitchedOff})
	}
	return append(out,
		engine.ImportStep{StepID: "suggested", State: engine.StateSkipped, Error: engine.SkipSwitchedOff},
		engine.ImportStep{StepID: "expired", State: engine.StateSkipped, Error: noApproval},
		engine.ImportStep{StepID: "not_approved", State: engine.StateSkipped, Error: noApproval},
		engine.ImportStep{StepID: "approved", State: engine.StateDone})
}

func (p *plan) fixProblem(r repoInfo, fr fixRun, format string, args ...any) {
	p.problems = append(p.problems, Problem{RepositoryID: r.repo.ID, Repository: r.name(), Feature: FeatureFix, Issue: fr.issue,
		Message: upperFirst(fmt.Sprintf(format, args...)) + "."})
}

func stateAdvice(fr fixRun) string {
	if fr.state == fixPROpen || fr.state == fixHandedOver {
		return fmt.Sprintf("pull request #%d stays open for people to finish", fr.pr)
	}
	return "comment /oak fix to start over once a fix workflow covers it"
}

// eventName is the catalog's name of the event behind a job's key.
func eventName(key string) string {
	kind, _, _ := strings.Cut(key, ":")
	switch forge.EventKind(kind) {
	case forge.EventIssueAssigned:
		return "issue.assigned_to_assistant"
	case forge.EventCommentCreated:
		return "comment.created"
	default:
		return "manual"
	}
}
