package fixplan

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
)

// Marker is the hidden key of the plan comment on an issue, and of the
// hand-over comment on the pull request.
const Marker = "oakassistant:" + featurekit.FixIssueID

// PlanHeader starts every plan comment.
const PlanHeader = "**OakAssistant plan**"

// Commands on an issue or on the bot's pull request.
const (
	CommandFix     = "fix"
	CommandApprove = "approve"
	CommandStop    = "stop"
)

// Command renders a comment command as a code span, with the trigger this
// deployment uses (forge.DefaultTrigger when trigger is empty).
func Command(trigger, rest string) string {
	if trigger == "" {
		trigger = forge.DefaultTrigger
	}
	return safetext.Code(trigger + " " + rest)
}

// Next says what follows a fresh plan, and so what its last line says.
type Next string

// Nexts of a plan.
const (
	// NextApprove waits for an approver's thumbs-up or approve command.
	NextApprove Next = "approve"
	// NextBuild builds the plan right away.
	NextBuild Next = "build"
	// NextSuggest is a plan only: nothing is built.
	NextSuggest Next = "suggest"
)

// Footer is the last line of a fresh plan comment: what the reader can do
// now. A status line replaces it once the run moves on.
func Footer(trigger string, next Next, caps forge.Capabilities) string {
	revise := Command(trigger, CommandFix+" <change>") + " to revise"
	switch next {
	case NextSuggest:
		return "This is a plan only: change \"After the plan\" in the workflow's settings and OakAssistant can build it · " + revise
	case NextBuild:
		return "Starting on this without waiting for approval · " + Command(trigger, CommandStop) + " to cancel"
	case NextApprove:
	}
	start := "\U0001F44D to start"
	if !caps.ReactionUsers {
		// Without the names behind a reaction a thumbs-up proves nothing,
		// so only the command approves.
		start = Command(trigger, CommandApprove) + " to start"
	}
	return start + " · " + revise + " · " + Command(trigger, CommandStop) + " to cancel"
}

// PlanComment renders the plan comment: the plan, then one last line (the
// footer or a status). Model text goes through safetext.Line, so it stays
// on one line, notifies nobody and cannot carry a marker; paths are code
// spans.
func PlanComment(p featurekit.FixPlan, last string) string {
	var b strings.Builder
	b.WriteString(PlanHeader + "\n\n")
	b.WriteString(safetext.Line(p.Summary, featurekit.MaxPlanSummary))
	b.WriteString("\n\n")
	steps := p.Steps
	if len(steps) > featurekit.MaxPlanSteps {
		steps = steps[:featurekit.MaxPlanSteps]
	}
	for i, s := range steps {
		fmt.Fprintf(&b, "%d. %s: %s\n", i+1, safetext.Code(safetext.ClipText(forge.CleanPath(s.Path), featurekit.MaxPathLen)),
			safetext.Line(s.Change, featurekit.MaxStepChange))
	}
	qs := p.Questions
	if len(qs) > featurekit.MaxPlanQuestions {
		qs = qs[:featurekit.MaxPlanQuestions]
	}
	switch len(qs) {
	case 0:
	case 1:
		fmt.Fprintf(&b, "\n**Open question:** %s\n", safetext.Line(qs[0], featurekit.MaxPlanQuestion))
	default:
		b.WriteString("\n**Open questions:**\n")
		for _, q := range qs {
			fmt.Fprintf(&b, "- %s\n", safetext.Line(q, featurekit.MaxPlanQuestion))
		}
	}
	if last != "" {
		b.WriteString("\n" + last + "\n")
	}
	return b.String()
}

// NoPlanComment is the comment for a plan job that could not plan.
func NoPlanComment(trigger, reason string) string {
	return fmt.Sprintf("**OakAssistant could not plan a fix:** %s\n\nAdd what is missing to the issue, then %s to try again.\n",
		safetext.Line(reason, featurekit.MaxFixReason), Command(trigger, CommandFix))
}

// StatusComment renders the plan comment with status as its last line. A
// run without a plan (stopped while planning) has only the status.
func StatusComment(p *featurekit.FixPlan, status string) string {
	if p != nil {
		return PlanComment(*p, status)
	}
	return PlanHeader + "\n\n" + status + "\n"
}

// Planned reports whether p is a plan that can be built: one that does
// not say why it cannot be planned.
func Planned(p *featurekit.FixPlan) bool {
	return p != nil && strings.TrimSpace(p.CannotPlan) == ""
}

// WithStatus replaces the last line of a plan comment the assistant posted
// earlier (body as the forge returns it, marker line included) with
// status, keeping the plan above it as it was posted. ok is false for a
// body that is not a plan comment of this format, such as the could-not-
// plan comment, which a status never edits into something else.
func WithStatus(body, status string) (string, bool) {
	body = strings.TrimPrefix(body, forge.MarkerText(Marker)+"\n")
	body = strings.TrimRight(body, "\n")
	if !strings.HasPrefix(body, PlanHeader+"\n\n") {
		return "", false
	}
	i := strings.LastIndex(body, "\n")
	if i < len(PlanHeader) {
		return "", false
	}
	return body[:i+1] + status + "\n", true
}

// LastLine is the last line of a plan comment, its footer or status.
func LastLine(body string) string {
	body = strings.TrimRight(body, "\n")
	if i := strings.LastIndex(body, "\n"); i >= 0 {
		return body[i+1:]
	}
	return body
}

var conventionalRe = regexp.MustCompile(`^(feat|fix|refactor|perf|docs|test|build|ci|chore)(\([^()\s]+\))?!?: \S`)

// PullTitle makes the model's title a pull request title: one line, a
// Conventional Commit subject, at most MaxChangeTitle runes, no trailing
// period. A title without a type gets "fix", which is what the feature
// does. issue is 0 when the pull request fixes no issue.
func PullTitle(title string, issue int) string {
	t := strings.TrimRight(safetext.OneLine(title), ". ")
	if t == "" {
		t = "apply the requested change"
		if issue > 0 {
			t = fmt.Sprintf("resolve issue #%d", issue)
		}
	}
	if !conventionalRe.MatchString(t) {
		t = "fix: " + t
	}
	t = strings.TrimRight(safetext.ClipText(t, featurekit.MaxChangeTitle), ". ")
	// A title is plain text on every forge, but a mention in it still
	// notifies.
	return safetext.SafeText(t)
}

// CommitMessage is the message of a run's first commit; issue 0 links no
// issue.
func CommitMessage(title string, issue int) string {
	if issue <= 0 {
		return title + "\n"
	}
	return fmt.Sprintf("%s\n\nCloses #%d\n", title, issue)
}

// FeedbackCommitMessage is the message of a commit that answers reviewers.
func FeedbackCommitMessage(issue int) string {
	if issue <= 0 {
		return "fix: address review feedback\n"
	}
	return fmt.Sprintf("fix: address review feedback\n\nRefs #%d\n", issue)
}

// TestedLine says what was tested. Whether commands ran is the runner's
// word (runTool, runCalls): without the run tool, or without a single run
// call, nothing was tested whatever the result claims.
func TestedLine(t featurekit.FixTests, runTool bool, runCalls int, repo forge.Repository) string {
	note := safetext.Line(t.Note, featurekit.MaxTestNote)
	switch {
	case !runTool && (!repo.Reproduce || strings.TrimSpace(repo.TestCommand) == ""):
		return "Not run: no test command configured"
	case !runTool:
		return "Not run: the job runner could not run commands"
	case runCalls == 0:
		return "Not run: no command was run in this job"
	case t.Status == featurekit.TestsNotRun || (t.Status != featurekit.TestsPassed && t.Status != featurekit.TestsFailed):
		if note != "" {
			return "Not run: " + note
		}
		return "Not run"
	}
	line := "Tested: "
	if c := safetext.ClipText(safetext.OneLine(t.Command), featurekit.MaxTestCommand); c != "" {
		line += safetext.Code(c) + " "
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

// PullBody renders the pull request description.
func PullBody(trigger string, issue int, c featurekit.FixChange, tested string, caps forge.Capabilities) string {
	var b strings.Builder
	if issue > 0 {
		fmt.Fprintf(&b, "Closes #%d\n\n", issue)
	}
	if s := strings.TrimSpace(c.Summary); s != "" {
		b.WriteString(safetext.SafeText(safetext.ClipText(safetext.OneLine(s), featurekit.MaxChangeSummary)))
		b.WriteString("\n\n")
	}
	bullets := c.Bullets
	if len(bullets) > featurekit.MaxChangeBullets {
		bullets = bullets[:featurekit.MaxChangeBullets]
	}
	for _, bl := range bullets {
		fmt.Fprintf(&b, "- %s\n", safetext.Line(bl, featurekit.MaxChangeBullet))
	}
	if len(bullets) > 0 {
		b.WriteString("\n")
	}
	b.WriteString(tested + "\n\n")
	ask := Command(trigger, CommandFix+" <change>") + " or a review to ask for changes"
	if !caps.ReviewReplies {
		ask = Command(trigger, CommandFix+" <change>") + " to ask for changes"
	}
	b.WriteString(ask + " · " + Command(trigger, CommandStop) + " to end\n")
	return b.String()
}

// ShortSHA is a commit id as people quote it.
func ShortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// ReplyText is the model's reply made safe and short: the schema caps it,
// and the publisher must not trust that the runner applied the schema.
func ReplyText(s string) string {
	return safetext.ClipText(safetext.SafeText(strings.TrimSpace(s)), featurekit.MaxFixReply)
}

// Answer decides what one reply to a feedback item of kind becomes: a
// thumbs-up on the comment, a text, or nothing. A claimed fix without a
// commit is corrected here (whyNot), and a fix "as asked" is only silent
// where a reaction can say it.
func Answer(rp featurekit.FixReply, kind string, committed bool, sha, whyNot string, caps forge.Capabilities) (text string, thumb bool) {
	fixed := rp.Action == featurekit.ReplyFixed || rp.Action == featurekit.ReplyFixedDifferently
	reply := ReplyText(rp.Reply)
	done := "Done."
	if sha != "" {
		done = fmt.Sprintf("Done in %s.", safetext.Code(ShortSHA(sha)))
	}
	switch {
	case fixed && !committed:
		return whyNot, false
	case rp.Action == featurekit.ReplyFixed:
		if kind == string(forge.FeedbackInline) && caps.Reactions {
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

// HandOverComment is the comment on a pull request the bot gives up after
// rounds of feedback.
func HandOverComment(rounds int, branch string) string {
	return fmt.Sprintf("OakAssistant stops here after %d rounds of feedback. The pull request is yours: push to %s or merge it as it is.\n",
		rounds, safetext.Code(branch))
}

// maxNoteBytes caps what a maintainer wrote after "/oak fix" on its way
// into a prompt.
const maxNoteBytes = 4 << 10

// CommandNote is what the author wrote after the command name, through to
// the end of the comment: a change request often needs more than a line.
func CommandNote(body string, cmd forge.Command) string {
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
