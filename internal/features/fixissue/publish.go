package fixissue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Reasons a publish is skipped or refused, as the job list shows them.
const (
	skipStopped   = "The run was stopped before the result was ready; nothing was posted."
	skipConflict  = "Someone pushed to the pull request while the job ran, so nothing was committed; the feedback is answered again on the new commit."
	skipForbidden = "The forge connection may not push code to this repository; it needs write access to the repository's contents."
)

// Publish implements features.Feature. Each phase writes in steps that are
// safe to repeat and records in fix_runs how far it got, because package
// jobs retries a publish that failed half way.
func (f *Feature) Publish(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job, raw json.RawMessage, dryRun bool) (features.Preview, error) {
	res, err := features.DecodeResult[featurekit.FixResult](raw, "the fix result")
	if err != nil {
		return features.Preview{}, features.Permanent(err)
	}
	phase := phaseOf(job)
	if res.Phase != phase {
		return features.Preview{}, features.Permanent(fmt.Errorf("the fix result is for the %s phase, the job is a %s job", res.Phase, phase))
	}
	o := features.ParseOptions[Options](job.Options)
	switch phase {
	case features.PhasePlan:
		if res.Plan == nil || job.Subject.Pull {
			return features.Preview{}, features.Permanent(errors.New("the fix result of a plan job has no plan"))
		}
		return f.publishPlan(ctx, fg, repo, job, o, *res.Plan, dryRun)
	case features.PhaseImplement:
		if res.Change == nil || job.Subject.Pull {
			return features.Preview{}, features.Permanent(errors.New("the fix result of an implement job has no change"))
		}
		return f.publishChange(ctx, fg, repo, job, o, *res.Change, dryRun)
	case features.PhaseFeedback:
		if res.Replies == nil || !job.Subject.Pull {
			return features.Preview{}, features.Permanent(errors.New("the fix result of a feedback job has no replies"))
		}
		return f.publishReplies(ctx, fg, repo, job, o, res.Replies, dryRun)
	}
	return features.Preview{}, features.Permanent(fmt.Errorf("fix issue has no phase %q", phase))
}

func (f *Feature) publishPlan(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job, o Options, plan featurekit.FixPlan, dryRun bool) (features.Preview, error) {
	cannot := strings.TrimSpace(plan.CannotPlan)
	if cannot == "" && (strings.TrimSpace(plan.Summary) == "" || len(plan.Steps) == 0) {
		return features.Preview{}, features.Permanent(errors.New("the plan has no summary or no steps and does not say why"))
	}
	body := f.noPlanComment(cannot)
	if cannot == "" {
		body = planComment(plan, f.footer(job.Mode, o, fg.Capabilities()))
	}
	body = features.CapComment(body, fg.Capabilities())
	preview := features.Preview{Kind: "plan", Body: body}
	if dryRun {
		return preview, nil
	}
	r, found, err := f.get(ctx, repo.ID, job.Subject.Number)
	if err != nil {
		return features.Preview{}, err
	}
	// Prepare put the run into planning. Anything else means a person
	// stopped it or approved the earlier plan while this one was written.
	if !found || (r.state != statePlanning && r.state != stateAwaiting) {
		return features.Preview{}, features.Skip(skipStopped)
	}
	c, err := fg.UpsertComment(ctx, repo.Repo, forge.IssueSubject(job.Subject.Number), Marker, body)
	if err != nil {
		return features.Preview{}, err
	}
	preview.Posted, preview.URL = true, c.URL

	stored, err := json.Marshal(plan)
	if err != nil {
		return features.Preview{}, err
	}
	// The forge's time of the edit, not this server's: reactions are
	// compared with it, and they carry the forge's clock.
	posted := c.UpdatedAt
	if posted.IsZero() {
		posted = c.CreatedAt
	}
	if posted.IsZero() {
		posted = f.now()
	}
	revision := r.planRevision
	if r.publishJobID != job.ID {
		revision++
	}
	state := stateAwaiting
	if cannot != "" {
		state = stateStopped
	}
	_, err = f.update(ctx, r, []string{statePlanning, stateAwaiting},
		set{"state", state}, set{"plan", string(stored)}, set{"plan_comment_id", c.ID}, set{"plan_revision", revision},
		set{"plan_posted_at", store.Millis(posted)}, set{"status", ""}, set{"publish_job_id", job.ID})
	return preview, err
}

// checkChanges validates what the runner uploaded and returns it as commit
// files, or a sentence saying why it cannot be committed. The upload comes
// from a container that ran model-driven code, so nothing the runner
// checked is taken on trust.
func checkChanges(cs *jobapi.ChangeSet, base string, o Options) (files []forge.FileChange, shown []features.PreviewFile, reason string) {
	if cs == nil || len(cs.Files) == 0 {
		return nil, nil, "The job ended without changing a file."
	}
	if base != "" && cs.BaseSHA != base {
		return nil, nil, "The change was made on another commit than the one the job was started on."
	}
	if n, limit := len(cs.Files), o.maxChangedFiles(); n > limit {
		return nil, nil, fmt.Sprintf("The change touches %d files, more than the %d allowed here.", n, limit)
	}
	seen := map[string]bool{}
	for _, c := range cs.Files {
		if forge.ValidFilePath(c.Path) != nil || seen[c.Path] {
			return nil, nil, fmt.Sprintf("The change names a path that cannot be committed (%s).", features.Code(features.ClipText(c.Path, featurekit.MaxPathLen)))
		}
		seen[c.Path] = true
		for _, p := range o.protectedPaths() {
			if protects(p, c.Path) {
				return nil, nil, fmt.Sprintf("The change touches %s, which is protected in this repository.", features.Code(c.Path))
			}
		}
		if !c.Deleted && c.Mode != forge.ModeFile && c.Mode != forge.ModeExecutable {
			return nil, nil, fmt.Sprintf("The change holds something other than a regular file (%s).", features.Code(c.Path))
		}
		fc := forge.FileChange{Path: c.Path, Deleted: c.Deleted}
		if !c.Deleted {
			fc.Mode, fc.Content = c.Mode, c.Content
		}
		files = append(files, fc)
		shown = append(shown, features.PreviewFile{Path: c.Path, Deleted: c.Deleted})
	}
	return files, shown, ""
}

// protects reports whether the protected prefix covers path. Letter case
// is ignored: on a case-insensitive checkout ".GitHub/" is the same
// directory.
func protects(prefix, path string) bool {
	prefix, path = strings.ToLower(prefix), strings.ToLower(path)
	if prefix == "" {
		return false
	}
	if strings.HasSuffix(prefix, "/") {
		return strings.HasPrefix(path, prefix)
	}
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// giveUp ends a run that cannot become a pull request: the plan comment
// says why in one sentence and how to try again. reason is a sentence that
// is safe to post.
func (f *Feature) giveUp(ctx context.Context, fg forge.Forge, repo forge.Repository, r run, reason string) (features.Preview, error) {
	if _, err := f.update(ctx, r, []string{stateImplement}, set{"state", stateStopped}); err != nil {
		return features.Preview{}, err
	}
	c, err := f.writeStatus(ctx, fg, repo, r, f.statusFailed(reason))
	if err != nil {
		return features.Preview{}, err
	}
	return features.Preview{Kind: "plan", Body: features.CapComment(runComment(r, f.statusFailed(reason)), fg.Capabilities()),
		Posted: true, URL: c.URL, Notes: []string{reason}}, nil
}

func (f *Feature) publishChange(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job, o Options, change featurekit.FixChange, dryRun bool) (features.Preview, error) {
	issue := job.Subject.Number
	r, found, err := f.get(ctx, repo.ID, issue)
	if err != nil {
		return features.Preview{}, err
	}
	// The name the branch gets unless it is taken; once the run claimed one,
	// that one.
	branch := o.branch(issue)
	if r.branch != "" {
		branch = r.branch
	}
	title := pullTitle(change.Title, issue)
	body := features.CapComment(f.pullBody(issue, change, testedLine(change.Tests, job.Runner, repo), fg.Capabilities()), fg.Capabilities())
	files, shown, reason := checkChanges(job.Changes, r.baseSHA, o)
	if b := strings.TrimSpace(change.Blocked); b != "" {
		reason = "The plan could not be implemented as written: " + features.Line(b, featurekit.MaxFixReason)
	}
	preview := features.Preview{Kind: "pull", Title: title, Body: body, Files: shown, Branch: branch}
	if dryRun {
		if reason != "" {
			preview = features.Preview{Kind: "plan", Body: runComment(r, f.statusFailed(reason)), Notes: []string{reason}}
		}
		return preview, nil
	}
	if job.Mode != features.ModeApply {
		return features.Preview{}, features.Skip(skipNotApply)
	}
	// pr_open with this job's id is this publish again after its last
	// step; every step below is then a no-op that leads to the same end.
	if !found || (r.state != stateImplement && (r.state != statePROpen || r.publishJobID != job.ID)) {
		return features.Preview{}, features.Skip(skipStopped)
	}
	if reason != "" {
		return f.giveUp(ctx, fg, repo, r, reason)
	}
	def, err := fg.DefaultBranch(ctx, repo.Repo)
	if err != nil {
		return features.Preview{}, err
	}

	branch, sha, stop, err := f.commitOnce(ctx, fg, repo, r, job, o, forge.NewCommit{ParentSHA: r.baseSHA,
		Message: commitMessage(title, issue), Files: files})
	if err != nil {
		return features.Preview{}, err
	}
	if stop != nil {
		if _, err := f.giveUp(ctx, fg, repo, r, stop.reason); err != nil {
			return features.Preview{}, err
		}
		return features.Preview{}, stop.err
	}
	preview.Commit, preview.Branch = sha, branch

	pull, err := fg.OpenPull(ctx, repo.Repo, forge.NewPull{Title: title, Body: body, Head: branch, Base: def.Name, Draft: o.draft()})
	switch {
	case errors.Is(err, forge.ErrForbidden):
		if _, err := f.giveUp(ctx, fg, repo, r, skipForbidden); err != nil {
			return features.Preview{}, err
		}
		return features.Preview{}, features.Skip(skipForbidden)
	case errors.Is(err, forge.ErrInvalid):
		if _, err := f.giveUp(ctx, fg, repo, r, fmt.Sprintf("The forge refused a pull request from %s.", features.Code(branch))); err != nil {
			return features.Preview{}, err
		}
		return features.Preview{}, features.Permanent(fmt.Errorf("the forge refused a pull request from the branch %s", branch))
	case err != nil:
		return features.Preview{}, err
	}
	if _, err := f.update(ctx, r, nil, set{"pr_number", pull.Number}); err != nil {
		return features.Preview{}, err
	}
	r.prNumber = pull.Number
	preview.URL, preview.Posted = pull.URL, true

	labels, notes, err := repoLabels(ctx, fg, repo.Repo, o.PRLabels)
	if err != nil {
		return features.Preview{}, err
	}
	preview.Labels, preview.Notes = labels, notes
	if len(labels) > 0 {
		if err := fg.AddLabels(ctx, repo.Repo, forge.PullSubject(pull.Number), labels); err != nil {
			return features.Preview{}, err
		}
	}
	if o.requestReview() && r.approvedBy != "" {
		if err := fg.RequestReviewers(ctx, repo.Repo, pull.Number, []string{r.approvedBy}); err != nil {
			return features.Preview{}, err
		}
	}
	if _, err := f.writeStatus(ctx, fg, repo, r, statusOpened(pull.Number)); err != nil {
		return features.Preview{}, err
	}
	// A stop that came while this ran stays a stop: the pull request is
	// open, and people have it.
	_, err = f.update(ctx, r, []string{stateImplement, statePROpen}, set{"state", statePROpen}, set{"publish_job_id", job.ID})
	return preview, err
}

// stopped is why a commit can never happen: the sentence for the plan
// comment and the error for the job.
type stopped struct {
	reason string
	err    error
}

// maxBranchTries is how many names a run tries for its branch: the plain
// one, then "-2" up to "-9".
const maxBranchTries = 9

// branchNames are the names a run on issue may give its branch, preferred
// first. A restarted run usually finds the branch of its earlier pull
// request still there (forges keep the branch of a closed one), so it
// takes the next free name instead of asking people to delete it.
func branchNames(o Options, issue int) []string {
	base := o.branch(issue)
	names := []string{base}
	for i := 2; i <= maxBranchTries; i++ {
		names = append(names, fmt.Sprintf("%s-%d", base, i))
	}
	return names
}

// commitOnce makes the run's first commit, once, and returns the branch it
// went to. The branch name is written to the row before the commit and
// the commit id after it, so a publish that was cut short finds its own
// branch again and does not take it for someone else's: the claim in the
// row decides, never the name. A branch the run did not claim is not its
// own, whoever made it, and the bot does not write to it; it takes the
// first free name of branchNames instead. begin clears the claim when a
// run starts over, so a new run never adopts the old one's branch.
func (f *Feature) commitOnce(ctx context.Context, fg forge.Forge, repo forge.Repository, r run, job features.Job, o Options, c forge.NewCommit) (branch, sha string, stop *stopped, err error) {
	names := branchNames(o, r.issue)
	foreign := func(name string) *stopped {
		return &stopped{
			reason: fmt.Sprintf("The branch %s exists already and is not from this run; delete or rename it first.", features.Code(name)),
			err:    features.Permanent(fmt.Errorf("the branch %s exists already and is not from this run; delete or rename it, then ask for the fix again", name)),
		}
	}

	branch = r.branch
	if branch != "" {
		b, err := fg.GetBranch(ctx, repo.Repo, branch)
		switch {
		case err == nil:
			// Claimed by this run: the commit went through, whether or not its
			// id was recorded before the publish broke off.
			if r.commitSHA != b.SHA {
				if _, err := f.update(ctx, r, nil, set{"commit_sha", b.SHA}); err != nil {
					return "", "", nil, err
				}
			}
			return branch, b.SHA, nil, nil
		case !errors.Is(err, forge.ErrNotFound):
			return "", "", nil, err
		}
	} else {
		for _, name := range names {
			_, err := fg.GetBranch(ctx, repo.Repo, name)
			if errors.Is(err, forge.ErrNotFound) {
				branch = name
				break
			}
			if err != nil {
				return "", "", nil, err
			}
		}
		if branch == "" {
			s := &stopped{
				reason: fmt.Sprintf("The branches %s to %s all exist already; delete the ones that are not needed, then try again.",
					features.Code(names[0]), features.Code(names[len(names)-1])),
				err: features.Permanent(fmt.Errorf("the branches %s to %s all exist already", names[0], names[len(names)-1])),
			}
			return "", "", s, nil
		}
	}
	if _, err := f.update(ctx, r, nil, set{"branch", branch}, set{"commit_sha", ""}, set{"publish_job_id", job.ID}); err != nil {
		return "", "", nil, err
	}
	c.Branch = branch
	sha, err = fg.CommitFiles(ctx, repo.Repo, c)
	switch {
	case errors.Is(err, forge.ErrConflict):
		// Someone created the branch between the look and the commit.
		return "", "", foreign(branch), nil
	case errors.Is(err, forge.ErrForbidden):
		return "", "", &stopped{reason: skipForbidden, err: features.Skip(skipForbidden)}, nil
	case errors.Is(err, forge.ErrInvalid):
		return "", "", &stopped{reason: "The forge refused the commit.", err: features.Permanent(errors.New("the forge refused the commit"))}, nil
	case err != nil:
		return "", "", nil, err
	}
	_, err = f.update(ctx, r, nil, set{"commit_sha", sha})
	return branch, sha, nil, err
}

// repoLabels keeps the wanted labels the repository has, in its spelling,
// and names the others in notes: labels are never invented.
func repoLabels(ctx context.Context, fg forge.Forge, repo forge.Repo, want []string) (labels, notes []string, err error) {
	if len(want) == 0 {
		return nil, nil, nil
	}
	ls, err := fg.ListLabels(ctx, repo)
	if err != nil {
		return nil, nil, err
	}
	have := features.LabelSet(ls)
	for _, w := range want {
		name, ok := have[strings.ToLower(strings.TrimSpace(w))]
		if !ok {
			notes = append(notes, fmt.Sprintf("Did not set the label %q: the repository has no such label.", w))
			continue
		}
		if !features.HasLabel(labels, name) {
			labels = append(labels, name)
		}
	}
	return labels, notes, nil
}

func (f *Feature) publishReplies(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job, o Options, replies []featurekit.FixReply, dryRun bool) (features.Preview, error) {
	r, found, err := f.byPull(ctx, repo.ID, job.Subject.Number)
	if err != nil {
		return features.Preview{}, err
	}
	if !dryRun && job.Mode != features.ModeApply {
		return features.Preview{}, features.Skip(skipNotApply)
	}
	if !found || r.state != statePROpen {
		return features.Preview{}, features.Skip(skipNoRun)
	}
	pull, err := fg.GetPull(ctx, repo.Repo, r.prNumber)
	if err != nil {
		return features.Preview{}, err
	}
	if pull.State != forge.StateOpen || pull.IsFork || pull.HeadRef != r.branch {
		return features.Preview{}, features.Skip(skipPullGone)
	}
	who, err := newApprovers(ctx, fg, repo.Repo, o)
	if err != nil {
		return features.Preview{}, err
	}
	items, err := f.pending(ctx, fg, repo, r, who, job.Event)
	if err != nil {
		return features.Preview{}, err
	}
	byID := make(map[string]item, len(items))
	for _, it := range items {
		byID[it.id] = it
	}

	preview := features.Preview{Kind: "feedback", Branch: r.branch, URL: pull.URL}
	// The first write of this publish counts the round, so a retry, which
	// finds its own job id in the row, does not count it again and knows
	// which commit it already made.
	sha := ""
	if r.publishJobID == job.ID {
		sha = r.jobCommitSHA
	} else if !dryRun {
		if _, err := f.update(ctx, r, []string{statePROpen}, set{"publish_job_id", job.ID}, set{"job_commit_sha", ""},
			set{"feedback_rounds", r.feedbackRounds + 1}); err != nil {
			return features.Preview{}, err
		}
	}
	// whyNot answers the replies that claim a fix when nothing was
	// committed.
	whyNot := "No change was committed for this."
	if job.Changes != nil && len(job.Changes.Files) > 0 {
		files, shown, reason := checkChanges(job.Changes, "", o)
		switch {
		case reason != "":
			whyNot = "Nothing was committed: " + reason
			preview.Notes = append(preview.Notes, reason)
		case dryRun || sha != "":
			preview.Files = shown
		default:
			preview.Files = shown
			// The parent is the commit the runner worked on. CommitFiles
			// only fast-forwards, so it lands only while that still is the
			// head of the branch.
			sha, err = fg.CommitFiles(ctx, repo.Repo, forge.NewCommit{Branch: r.branch, ParentSHA: job.Changes.BaseSHA,
				Message: feedbackCommitMessage(r.issue), Files: files})
			switch {
			case errors.Is(err, forge.ErrConflict):
				return features.Preview{}, features.Skip(skipConflict)
			case errors.Is(err, forge.ErrForbidden):
				return features.Preview{}, features.Skip(skipForbidden)
			case errors.Is(err, forge.ErrInvalid):
				return features.Preview{}, features.Permanent(errors.New("the forge refused the commit"))
			case err != nil:
				return features.Preview{}, err
			}
			if _, err := f.update(ctx, r, nil, set{"commit_sha", sha}, set{"job_commit_sha", sha}); err != nil {
				return features.Preview{}, err
			}
		}
	}
	preview.Commit = sha
	committed := sha != "" || (dryRun && len(preview.Files) > 0)

	var log strings.Builder
	done := map[string]bool{}
	for _, rp := range replies {
		it, ok := byID[rp.ID]
		// An id that is not waiting is one the model made up, one it
		// repeated, or one an earlier try of this publish answered.
		if !ok || done[rp.ID] {
			continue
		}
		done[rp.ID] = true
		text, thumb := f.answer(rp, it, committed, sha, whyNot, fg.Capabilities())
		switch {
		case thumb:
			fmt.Fprintf(&log, "- %s by %s: %s, thumbs-up\n", features.Code(it.id), features.Code(it.fb.Author), rp.Action)
		case text != "":
			fmt.Fprintf(&log, "- %s by %s: %s, reply: %s\n", features.Code(it.id), features.Code(it.fb.Author), rp.Action, features.OneLine(text))
		default:
			fmt.Fprintf(&log, "- %s by %s: %s, no answer\n", features.Code(it.id), features.Code(it.fb.Author), rp.Action)
		}
		if dryRun {
			continue
		}
		switch {
		case thumb:
			err = fg.AddReaction(ctx, repo.Repo, forge.ReactionTarget{Subject: forge.PullSubject(pull.Number), CommentID: it.fb.ID, Inline: true},
				forge.ReactionThumbsUp)
		case text != "":
			err = fg.ReplyFeedback(ctx, repo.Repo, pull.Number, it.fb, text)
		}
		// A comment deleted since is answered as far as anyone can.
		if err != nil && !errors.Is(err, forge.ErrNotFound) {
			return features.Preview{}, err
		}
		if thumb || text != "" {
			preview.Posted = true
		}
		// Marked one by one: a retry after a failure half way must not
		// answer the earlier ones twice.
		if err := f.markAnswered(ctx, r, it.id); err != nil {
			return features.Preview{}, err
		}
	}
	if sha != "" {
		preview.Posted = true
	}
	preview.Body = log.String()
	if preview.Body == "" {
		preview.Body = "No feedback was answered.\n"
	}
	return preview, nil
}

// answer decides what one reply becomes: a thumbs-up on the comment, a
// text, or nothing. A claimed fix without a commit is corrected here, and
// a fix "as asked" is only silent where a reaction can say it.
func (f *Feature) answer(rp featurekit.FixReply, it item, committed bool, sha, whyNot string, caps forge.Capabilities) (text string, thumb bool) {
	fixed := rp.Action == featurekit.ReplyFixed || rp.Action == featurekit.ReplyFixedDifferently
	reply := replyText(rp.Reply)
	done := "Done."
	if sha != "" {
		done = fmt.Sprintf("Done in %s.", features.Code(shortSHA(sha)))
	}
	switch {
	case fixed && !committed:
		return whyNot, false
	case rp.Action == featurekit.ReplyFixed:
		if it.kind == string(forge.FeedbackInline) && caps.Reactions {
			return "", true
		}
		return done, false
	case rp.Action == featurekit.ReplyFixedDifferently && reply == "":
		return done, false
	case rp.Action == featurekit.ReplyIgnored:
		return "", false
	}
	return reply, false
}
