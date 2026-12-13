package fixissue

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

const planHeader = "**OakAssistant plan**"

// command renders a comment command as a code span, with the trigger this
// deployment uses.
func (f *Feature) command(rest string) string {
	t := f.Trigger
	if t == "" {
		t = forge.DefaultTrigger
	}
	return features.Code(t + " " + rest)
}

// footer is the last line of a fresh plan comment: what the reader can do
// now. A status line replaces it once the run moves on.
func (f *Feature) footer(mode features.Mode, o Options, caps forge.Capabilities) string {
	revise := f.command(CommandFix+" <change>") + " to revise"
	switch {
	case !canBuild(mode, caps):
		return "This is a plan only: set Fix issue to apply for this repository and OakAssistant can build it · " + revise
	case !o.requireApproval():
		return "Starting on this without waiting for approval · " + f.command(CommandStop) + " to cancel"
	}
	start := "\U0001F44D to start"
	if !caps.ReactionUsers {
		// Without the names behind a reaction a thumbs-up proves nothing,
		// so only the command approves.
		start = f.command(CommandApprove) + " to start"
	}
	return start + " · " + revise + " · " + f.command(CommandStop) + " to cancel"
}

// planComment renders the plan comment: the plan, then one last line (the
// footer or a status). Model text goes through features.Line, so it stays
// on one line, notifies nobody and cannot carry a marker; paths are code
// spans.
func planComment(p featurekit.FixPlan, last string) string {
	var b strings.Builder
	b.WriteString(planHeader + "\n\n")
	b.WriteString(features.Line(p.Summary, featurekit.MaxPlanSummary))
	b.WriteString("\n\n")
	steps := p.Steps
	if len(steps) > featurekit.MaxPlanSteps {
		steps = steps[:featurekit.MaxPlanSteps]
	}
	for i, s := range steps {
		fmt.Fprintf(&b, "%d. %s: %s\n", i+1, features.Code(features.ClipText(forge.CleanPath(s.Path), featurekit.MaxPathLen)),
			features.Line(s.Change, featurekit.MaxStepChange))
	}
	qs := p.Questions
	if len(qs) > featurekit.MaxPlanQuestions {
		qs = qs[:featurekit.MaxPlanQuestions]
	}
	switch len(qs) {
	case 0:
	case 1:
		fmt.Fprintf(&b, "\n**Open question:** %s\n", features.Line(qs[0], featurekit.MaxPlanQuestion))
	default:
		b.WriteString("\n**Open questions:**\n")
		for _, q := range qs {
			fmt.Fprintf(&b, "- %s\n", features.Line(q, featurekit.MaxPlanQuestion))
		}
	}
	if last != "" {
		b.WriteString("\n" + last + "\n")
	}
	return b.String()
}

// noPlanComment is the comment for a plan job that could not plan.
func (f *Feature) noPlanComment(reason string) string {
	return fmt.Sprintf("**OakAssistant could not plan a fix:** %s\n\nAdd what is missing to the issue, then %s to try again.\n",
		features.Line(reason, featurekit.MaxFixReason), f.command(CommandFix))
}

// runComment renders the plan comment of r with status as its last line.
// A run without a plan (stopped while planning) has only the status.
func runComment(r run, status string) string {
	if p, ok := r.planned(); ok {
		return planComment(p, status)
	}
	return planHeader + "\n\n" + status + "\n"
}

var conventionalRe = regexp.MustCompile(`^(feat|fix|refactor|perf|docs|test|build|ci|chore)(\([^()\s]+\))?!?: \S`)

// pullTitle makes the model's title a pull request title: one line, a
// Conventional Commit subject, at most MaxChangeTitle runes, no trailing
// period. A title without a type gets "fix", which is what the feature
// does.
func pullTitle(title string, issue int) string {
	t := strings.TrimRight(features.OneLine(title), ". ")
	if t == "" {
		t = fmt.Sprintf("resolve issue #%d", issue)
	}
	if !conventionalRe.MatchString(t) {
		t = "fix: " + t
	}
	t = strings.TrimRight(features.ClipText(t, featurekit.MaxChangeTitle), ". ")
	// A title is plain text on every forge, but a mention in it still
	// notifies.
	return features.SafeText(t)
}

// commitMessage is the message of the run's first commit.
func commitMessage(title string, issue int) string {
	return fmt.Sprintf("%s\n\nCloses #%d\n", title, issue)
}

// feedbackCommitMessage is the message of a commit that answers reviewers.
func feedbackCommitMessage(issue int) string {
	return fmt.Sprintf("fix: address review feedback\n\nRefs #%d\n", issue)
}

// testedLine says what was tested. Whether commands ran is the runner's
// word: without the run tool, or without a single run call, nothing was
// tested whatever the result claims.
func testedLine(t featurekit.FixTests, r features.RunnerReport, repo forge.Repository) string {
	note := features.Line(t.Note, featurekit.MaxTestNote)
	switch {
	case !r.RunTool && (!repo.Reproduce || strings.TrimSpace(repo.TestCommand) == ""):
		return "Not run: no test command configured"
	case !r.RunTool:
		return "Not run: the job runner could not run commands"
	case r.RunCalls == 0:
		return "Not run: no command was run in this job"
	case t.Status == featurekit.TestsNotRun || (t.Status != featurekit.TestsPassed && t.Status != featurekit.TestsFailed):
		if note != "" {
			return "Not run: " + note
		}
		return "Not run"
	}
	line := "Tested: "
	if c := features.ClipText(features.OneLine(t.Command), featurekit.MaxTestCommand); c != "" {
		line += features.Code(c) + " "
	}
	if t.Status == featurekit.TestsPassed {
		return line + "passed"
	}
	line += "failed"
	if note != "" {
		line += " (" + note + ")"
	}
	return line
}

// pullBody renders the pull request description.
func (f *Feature) pullBody(issue int, c featurekit.FixChange, tested string, caps forge.Capabilities) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Closes #%d\n\n", issue)
	if s := strings.TrimSpace(c.Summary); s != "" {
		b.WriteString(features.SafeText(features.ClipText(features.OneLine(s), featurekit.MaxChangeSummary)))
		b.WriteString("\n\n")
	}
	bullets := c.Bullets
	if len(bullets) > featurekit.MaxChangeBullets {
		bullets = bullets[:featurekit.MaxChangeBullets]
	}
	for _, bl := range bullets {
		fmt.Fprintf(&b, "- %s\n", features.Line(bl, featurekit.MaxChangeBullet))
	}
	if len(bullets) > 0 {
		b.WriteString("\n")
	}
	b.WriteString(tested + "\n\n")
	ask := f.command(CommandFix+" <change>") + " or a review to ask for changes"
	if !caps.ReviewReplies {
		ask = f.command(CommandFix+" <change>") + " to ask for changes"
	}
	b.WriteString(ask + " · " + f.command(CommandStop) + " to end\n")
	return b.String()
}

// shortSHA is a commit id as people quote it.
func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// replyText is the model's reply made safe and short: the schema caps it,
// and the publisher must not trust that the runner applied the schema.
func replyText(s string) string {
	return features.ClipText(features.SafeText(strings.TrimSpace(s)), featurekit.MaxFixReply)
}

// Status lines of the plan comment.

func statusApproved(by string) string {
	if by == "" {
		return "Working on it."
	}
	return fmt.Sprintf("Approved by %s, working on it.", features.Code(by))
}

func statusOpened(pr int) string { return fmt.Sprintf("Opened #%d.", pr) }

func (f *Feature) statusStopped(by string, pr int) string {
	s := "Stopped"
	if by != "" {
		s += " by " + features.Code(by)
	}
	if pr > 0 {
		return fmt.Sprintf("%s. #%d stays open for people to finish.", s, pr)
	}
	return fmt.Sprintf("%s. %s starts over.", s, f.command(CommandFix))
}

// statusFailed says in one sentence why no pull request came of the plan.
// reason is a full sentence, already safe to post.
func (f *Feature) statusFailed(reason string) string {
	return fmt.Sprintf("No pull request: %s %s to try again.", reason, f.command(CommandFix+" <change>"))
}
