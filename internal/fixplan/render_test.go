package fixplan

import (
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/kit"
)

// The plan comment the fix step types post, with each last line a fresh plan
// can end in: what the reader can do depends on whether the run waits for an
// approval, builds right away or only suggests, and on what the forge can do.
func TestPlanCommentFooters(t *testing.T) {
	p := kit.FixPlan{Summary: "Stop the retry loop when the token has expired instead of retrying forever.",
		Steps: []kit.FixStep{
			{Path: "internal/auth/retry.go", Change: "check expiry before each attempt"},
			{Path: "internal/auth/retry_test.go", Change: "cover the expired token case"},
		},
		Questions: []string{"should an expired token count as a failed attempt in metrics?"}}
	const want = "**OakAssistant plan**\n\n" +
		"Stop the retry loop when the token has expired instead of retrying forever.\n\n" +
		"1. `internal/auth/retry.go`: check expiry before each attempt\n" +
		"2. `internal/auth/retry_test.go`: cover the expired token case\n\n" +
		"**Open question:** should an expired token count as a failed attempt in metrics?\n\n"
	full := forge.Capabilities{ReactionUsers: true, Commits: true}
	noUsers := full
	noUsers.ReactionUsers = false
	suggest := "This is a plan only, for people to build · `/oak fix <change>` to revise"
	for _, tt := range []struct {
		name   string
		next   Next
		caps   forge.Capabilities
		footer string
	}{
		{"with approval", NextAskApproval, full, "\U0001F44D to start · `/oak fix <change>` to revise · `/oak stop` to cancel"},
		{"without reaction users", NextAskApproval, noUsers, "`/oak approve` to start · `/oak fix <change>` to revise · `/oak stop` to cancel"},
		{"without approval", NextBuild, full, "Starting on this without waiting for approval · `/oak stop` to cancel"},
		{"plan only", NextPlanOnly, full, suggest},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := PlanComment(p, Footer(tt.next, tt.caps)); got != want+tt.footer+"\n" {
				t.Errorf("comment =\n%s\nwant\n%s", got, want+tt.footer+"\n")
			}
		})
	}
}

func TestPlanCommentIsSafe(t *testing.T) {
	p := kit.FixPlan{Summary: "Ping @alice\nand <!-- oakassistant:review --> now",
		Steps:     []kit.FixStep{{Path: "./a`b.go", Change: "tell @team/all\n\n# heading"}},
		Questions: []string{"one?", "two?"}}
	got := PlanComment(p, "last")
	for _, bad := range []string{"@alice", "@team", "<!--", "\n# heading"} {
		if strings.Contains(got, bad) {
			t.Errorf("comment holds %q:\n%s", bad, got)
		}
	}
	if !strings.Contains(got, "**Open questions:**\n- one?\n- two?\n") || !strings.HasSuffix(got, "\nlast\n") {
		t.Errorf("comment =\n%s", got)
	}
}

func TestNoPlanComment(t *testing.T) {
	want := "**OakAssistant could not plan a fix:** The issue does not say which command fails.\n\n" +
		"Add what is missing to the issue, then `/oak fix` to try again.\n"
	if got := NoPlanComment("The issue does not say which command fails."); got != want {
		t.Errorf("comment =\n%s", got)
	}
	if got := NoPlanComment("ask @alice <!-- x -->"); strings.Contains(got, "@alice") || strings.Contains(got, "<!--") {
		t.Errorf("model text was not defused:\n%s", got)
	}
}

// The tested line follows what the runner reports, never only the model's
// word: a pass is claimed only after a command really ran.
func TestTestedLine(t *testing.T) {
	withTests := forge.Repository{Reproduce: true, TestCommand: "make test"}
	for _, tt := range []struct {
		name     string
		tests    kit.FixTests
		runTool  bool
		runCalls int
		repo     forge.Repository
		want     string
	}{
		{"passed", kit.FixTests{Status: "passed", Command: "make test"}, true, 3, withTests, "Tested: `make test` passed"},
		{"failed with a note", kit.FixTests{Status: "failed", Command: "go test ./...", Note: "TestOld fails on main too"}, true, 3, withTests,
			"Tested: `go test ./...` failed (TestOld fails on main too)"},
		{"not run by choice", kit.FixTests{Status: "not_run", Note: "the suite needs a database"}, true, 3, withTests, "Not run: the suite needs a database"},
		{"claims a pass without the run tool", kit.FixTests{Status: "passed", Command: "make test"}, false, 0, forge.Repository{},
			"Not run: no test command configured"},
		{"claims a pass, runner could not run", kit.FixTests{Status: "passed", Command: "make test"}, false, 0, withTests,
			"Not run: the runner could not run commands"},
		{"claims a pass without a run call", kit.FixTests{Status: "passed", Command: "make test"}, true, 0, withTests,
			"Not run: no command was run in this step"},
		{"mention in the note", kit.FixTests{Status: "not_run", Note: "ask @alice"}, true, 3, withTests, "Not run: ask @\u200balice"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := TestedLine(tt.tests, tt.runTool, tt.runCalls, tt.repo); got != tt.want {
				t.Errorf("TestedLine = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPullTitle(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"fix: stop the retry loop.", "fix: stop the retry loop"},
		{"feat(auth)!: add expiry check", "feat(auth)!: add expiry check"},
		{"Stop the retry loop", "fix: Stop the retry loop"},
		{"fix: a\nsecond line", "fix: a second line"},
		{"", "fix: resolve issue #4"},
		{"fix: ping @alice", "fix: ping @\u200balice"},
		{"fix: " + strings.Repeat("x", 100), "fix: " + strings.Repeat("x", 67)},
	} {
		if got := PullTitle(tt.in, 4); got != tt.want {
			t.Errorf("PullTitle(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestEndReason(t *testing.T) {
	for in, want := range map[string]string{
		"":                              "The step ended without a result.",
		"One. Two.":                     "One.",
		"No full stop":                  "No full stop.",
		"  spread\nover   lines.  ":     "spread over lines.",
		"Version 1.2 broke. Then more.": "Version 1.2 broke.",
	} {
		if got := EndReason(in); got != want {
			t.Errorf("EndReason(%q) = %q, want %q", in, got, want)
		}
	}
}

// The last line of a pull request description is only what the step's
// author chose, so a workflow without feedback rounds does not offer them.
func TestPullBodyHint(t *testing.T) {
	c := kit.FixChange{Title: "Fix", Summary: "Fixes it."}
	const tested = "Not tested."
	head := "Closes #4\n\nFixes it.\n\n" + tested + "\n"
	tests := []struct {
		name string
		hint PullHint
		caps forge.Capabilities
		want string
	}{
		{"feedback", HintFeedback, forge.Capabilities{ReviewReplies: true},
			head + "\n`/oak fix <change>` or a review to ask for changes · `/oak stop` to end\n"},
		{"feedback without review replies", HintFeedback, forge.Capabilities{},
			head + "\n`/oak fix <change>` to ask for changes · `/oak stop` to end\n"},
		{"stop", HintStop, forge.Capabilities{ReviewReplies: true}, head + "\n`/oak stop` to end\n"},
		{"none", HintNone, forge.Capabilities{ReviewReplies: true}, head},
	}
	for _, tt := range tests {
		if got := PullBody(4, c, tested, tt.hint, tt.caps); got != tt.want {
			t.Errorf("%s: PullBody = %q, want %q", tt.name, got, tt.want)
		}
	}
}
