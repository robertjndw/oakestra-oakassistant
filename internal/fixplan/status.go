package fixplan

import (
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
)

// Status lines of the plan comment. Each is one sentence or two, and the
// ones that end a run say how to start again.

// StatusBuilding is the line while a plan nobody had to approve is built.
func StatusBuilding() string { return "Working on it." }

// StatusApproved is the line while an approved plan is built.
func StatusApproved(by string) string {
	if by == "" {
		return StatusBuilding()
	}
	return fmt.Sprintf("Approved by %s, working on it.", safetext.Code(by))
}

// StatusOpened is the line once the pull request is open.
func StatusOpened(pr int) string { return fmt.Sprintf("Opened #%d.", pr) }

// StatusStopped is the line of a run a person stopped; pr is its pull
// request, 0 for none.
func StatusStopped(by string, pr int) string {
	s := "Stopped"
	if by != "" {
		s += " by " + safetext.Code(by)
	}
	if pr > 0 {
		return fmt.Sprintf("%s. #%d stays open for people to finish.", s, pr)
	}
	return fmt.Sprintf("%s. %s starts over.", s, Command(CommandFix))
}

// StatusFailed says in one sentence why no pull request came of the plan.
// reason is a full sentence, already safe to post.
func StatusFailed(reason string) string {
	return fmt.Sprintf("No pull request: %s %s to try again.", reason, Command(CommandFix+" <change>"))
}

// StatusNoPlan is the line of a plan job that ended without a plan. On a
// revision (planned) the comment still shows the earlier plan, so the line
// says that no new one came of the request.
func StatusNoPlan(why string, planned bool) string {
	if planned {
		return fmt.Sprintf("No new plan: %s %s to try again.", why, Command(CommandFix+" <change>"))
	}
	return fmt.Sprintf("No plan: %s %s to try again.", why, Command(CommandFix))
}

// StatusExpired is the line of a plan nobody approved in days.
func StatusExpired(days int) string {
	return fmt.Sprintf("Expired: nobody approved this plan in %d days. %s starts over.", days, Command(CommandFix))
}

// StatusMerged is the line once the pull request was merged.
func StatusMerged(pr int) string { return fmt.Sprintf("Merged in #%d.", pr) }

// StatusClosed is the line once the pull request was closed unmerged (or
// is gone).
func StatusClosed(pr int) string {
	return fmt.Sprintf("#%d was closed without merging. %s starts over.", pr, Command(CommandFix))
}

// StatusHandedOver is the line once the bot gave the pull request to
// people.
func StatusHandedOver(pr, rounds int) string {
	return fmt.Sprintf("Opened #%d. Handed over to people after %d rounds of feedback.", pr, rounds)
}

// Final reports whether a status line ends a run for good: stopped, no
// plan, no pull request, expired, merged, closed. A line that only says
// where a live run stands (building, approved, opened) never replaces one of these,
// so a late write cannot overwrite the more specific word.
func Final(line string) bool {
	for _, p := range []string{"Stopped", "No pull request: ", "No plan: ", "No new plan: ", "Expired: ", "Merged in #"} {
		if strings.HasPrefix(line, p) {
			return true
		}
	}
	return strings.HasPrefix(line, "#") && strings.Contains(line, " was closed without merging.")
}

// Done reports whether a status line says the run's pull request was
// merged or closed: a new request then starts from scratch rather than
// revising the old plan.
func Done(line string) bool {
	return strings.HasPrefix(line, "Merged in #") || (strings.HasPrefix(line, "#") && strings.Contains(line, " was closed without merging."))
}

// maxEndReason caps the reason a status line quotes: one sentence, not the
// whole error.
const maxEndReason = 160

// EndReason makes a job's or step's stored error the sentence of a status
// line: its first sentence, on one line, clipped and safe to post. The
// error is plain language already; this keeps a long one from filling the
// comment.
func EndReason(reason string) string {
	s := safetext.OneLine(reason)
	if i := strings.Index(s, ". "); i >= 0 {
		s = s[:i+1]
	}
	if s == "" {
		s = "The step ended without a result."
	}
	if c, cut := safetext.Clip(s, maxEndReason); cut {
		s = strings.TrimRight(c, " .,;:") + "..."
	}
	if !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, "!") && !strings.HasSuffix(s, "?") {
		s += "."
	}
	return safetext.SafeText(s)
}
