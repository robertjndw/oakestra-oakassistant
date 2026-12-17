package featurekit

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// BugEnrichmentID is the bug enrichment feature.
const BugEnrichmentID = "bug_enrichment"

// Severities of an enrichment result.
const (
	BugSeverityCritical = "critical"
	BugSeverityHigh     = "high"
	BugSeverityMedium   = "medium"
	BugSeverityLow      = "low"
	BugSeverityUnknown  = "unknown"
)

// Reproduction verdicts.
const (
	VerdictReproduced    = "reproduced"
	VerdictNotReproduced = "not_reproduced"
	VerdictInconclusive  = "inconclusive"
)

// Enrichment result caps.
const (
	MaxRestatement     = 3000
	MaxSuspectedFiles  = 10
	MaxSuspectedCommit = 5
	MaxRecipe          = 4000
	MaxCommands        = 20
	MaxCommandLen      = 1000
	MaxReproLog        = 8000
	MaxReproNotes      = 2000
	MaxCommitSummary   = 200
)

// EnrichResult is the bug_enrichment result.
type EnrichResult struct {
	Restatement        string            `json:"restatement"`
	MissingInformation []string          `json:"missing_information"`
	SuspectedFiles     []SuspectedFile   `json:"suspected_files"`
	SuspectedCommits   []SuspectedCommit `json:"suspected_commits"`
	ReproductionRecipe string            `json:"reproduction_recipe"`
	Severity           string            `json:"severity"`
	Confidence         float64           `json:"confidence"`
	// Reproduction is only meaningful when the run tool was offered; the
	// publisher drops it otherwise.
	Reproduction *ReproductionAttempt `json:"reproduction,omitempty"`
	// Decisions is set by the runner when a decision model answered.
	Decisions *Decisions `json:"decisions,omitempty"`
}

// SuspectedFile is a file that likely holds the bug.
type SuspectedFile struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// SuspectedCommit is a commit that may have introduced the bug.
type SuspectedCommit struct {
	SHA     string `json:"sha"`
	Summary string `json:"summary"`
	Reason  string `json:"reason"`
}

// ReproductionAttempt is what the agent did with the run tool.
type ReproductionAttempt struct {
	Verdict  string   `json:"verdict"`
	Commands []string `json:"commands"`
	Log      string   `json:"log"`
	Notes    string   `json:"notes,omitempty"`
}

var bugEnrichmentSchema = json.RawMessage(fmt.Sprintf(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["restatement", "missing_information", "suspected_files", "suspected_commits", "reproduction_recipe", "severity", "confidence"],
  "properties": {
    "restatement": {"type": "string", "minLength": 1, "maxLength": %d,
      "description": "The bug in your own words: expected behaviour, actual behaviour, conditions."},
    "missing_information": {"type": "array", "maxItems": %d, "items": {"type": "string", "minLength": 1, "maxLength": %d}},
    "suspected_files": {"type": "array", "maxItems": %d, "items": {
      "type": "object", "additionalProperties": false, "required": ["path", "reason"],
      "properties": {
        "path": {"type": "string", "minLength": 1, "maxLength": %d},
        "reason": {"type": "string", "minLength": 1, "maxLength": %d}
      }}},
    "suspected_commits": {"type": "array", "maxItems": %d, "items": {
      "type": "object", "additionalProperties": false, "required": ["sha", "summary", "reason"],
      "properties": {
        "sha": {"type": "string", "pattern": "^[0-9a-f]{7,40}$"},
        "summary": {"type": "string", "minLength": 1, "maxLength": %d},
        "reason": {"type": "string", "minLength": 1, "maxLength": %d}
      }}},
    "reproduction_recipe": {"type": "string", "minLength": 1, "maxLength": %d,
      "description": "The smallest steps (Markdown) that should show the bug, for a human to follow."},
    "severity": {"type": "string", "enum": ["critical", "high", "medium", "low", "unknown"]},
    "confidence": {"type": "number", "minimum": 0, "maximum": 1},
    "reproduction": {"type": "object", "additionalProperties": false, "required": ["verdict", "commands", "log"],
      "description": "Only when you had the run tool and tried to reproduce the bug.",
      "properties": {
        "verdict": {"type": "string", "enum": ["reproduced", "not_reproduced", "inconclusive"]},
        "commands": {"type": "array", "maxItems": %d, "items": {"type": "string", "minLength": 1, "maxLength": %d},
          "description": "The exact commands you ran, in order."},
        "log": {"type": "string", "maxLength": %d, "description": "The relevant part of the output."},
        "notes": {"type": "string", "maxLength": %d}
      }},
    "decisions": %s
  }
}`, MaxRestatement, MaxMissingInfo, MaxMissingInfoItem, MaxSuspectedFiles, MaxPathLen, MaxReasonLen,
	MaxSuspectedCommit, MaxCommitSummary, MaxReasonLen, MaxRecipe, MaxCommands, MaxCommandLen, MaxReproLog, MaxReproNotes, decisionsSchema))

// BugEnrichmentSchema returns the result schema of bug_enrichment.
func BugEnrichmentSchema() json.RawMessage {
	return append(json.RawMessage(nil), bugEnrichmentSchema...)
}

// EnrichInputs are the prompt inputs the server prepares for
// bug_enrichment.
type EnrichInputs struct {
	// ReproductionRequested is true when the repository has reproduction
	// on; the runner decides whether it can honour it.
	ReproductionRequested bool `json:"reproduction_requested,omitempty"`
	// Prompt is the task the workflow's author wrote in place of
	// EnrichPrompt; empty for the built-in one. With it the decision model
	// is not asked, since it would decide without the author's words.
	Prompt []PromptPart `json:"prompt,omitempty"`
}

// EnrichPrompt is the enrich step's task as built in. A workflow's author
// may replace it (EnrichInputs.Prompt); the run tool's rules, the issue,
// how to work and the result section stay.
const EnrichPrompt = "You enrich a bug report for the maintainers of a software repository, so whoever picks it up can " +
	"start right away. You have tools over a checkout of the repository's default branch. Restate the bug " +
	"precisely, find the code that most likely holds it, look for the commits that may have introduced it, list " +
	"what the reporter left out, and give the smallest recipe that should show the bug. Commits you name are " +
	"suspicions, never accusations; say why you suspect each one."

type bugEnrichmentKit struct{}

func (bugEnrichmentKit) ID() string { return BugEnrichmentID }

// Enrichment traces a bug through the code and, with reproduction, runs
// commands, so it needs more steps than triage but fewer than a review.
func (bugEnrichmentKit) DefaultMaxSteps() int { return 60 }

func (bugEnrichmentKit) Schema() json.RawMessage { return BugEnrichmentSchema() }

func (bugEnrichmentKit) Prompt(ctx context.Context, spec jobapi.Spec, ws Workspace) (Prompt, error) {
	var in EnrichInputs
	if err := decodeInputs(spec.Inputs, &in); err != nil {
		return Prompt{}, err
	}
	reproduce := ws.RunTool && spec.ToolSet == jobapi.ToolSetRun

	task, values := taskOf(in.Prompt, EnrichPrompt)
	var sys strings.Builder
	sys.WriteString(task + "\n\n")
	if reproduce {
		sys.WriteString("You also have the run tool and may try to reproduce the bug. Commands run as an unprivileged " +
			"user in a separate copy of the checkout with no credentials and no network access to other systems.\n\n")
	}
	sys.WriteString(agent.UntrustedNotice)

	var u strings.Builder
	fmt.Fprintf(&u, "# Enrich bug report #%d in %s\n\n", spec.Subject.Number, spec.Repo.FullName)
	writeIssue(&u, spec)

	fmt.Fprintf(&u, "\n## How to work\n\nThe checkout is %s. Find the code the report is about with grep, list_dir and "+
		"read_file. Use git_log with a path on the suspected files and git_blame on the suspected lines to find commits "+
		"that changed the behaviour; name a commit only when its change plausibly relates to the bug.\n", checkout(spec))

	switch {
	case reproduce:
		u.WriteString("\n## Reproduction\n\nTry to reproduce the bug with the run tool. ")
		writeRunEnvironment(&u, spec, ws)
		if r := spec.Reproduction; r != nil && strings.TrimSpace(r.TestCommand) != "" {
			fmt.Fprintf(&u, "The repository's test command is:\n\n%s\n\nPrefer a narrower test or a small script "+
				"that targets the reported behaviour; you may write files in your working copy for that. ", shellBlock(r.TestCommand))
		} else {
			u.WriteString("Write a small test or script in your working copy that exercises the reported behaviour. ")
		}
		fmt.Fprintf(&u, "Files you write there are not visible to read_file or grep. One command may run for at most %d "+
			"seconds, all commands together for %d seconds. Then fill reproduction with the verdict (reproduced only "+
			"when the output shows the reported wrong behaviour, not_reproduced when the scenario ran and behaved "+
			"correctly, inconclusive otherwise), the exact commands in order, and the relevant part of the output.\n",
			spec.Limits.RunTimeoutSeconds, spec.Limits.RunBudgetSeconds)
	case in.ReproductionRequested:
		u.WriteString("\n## Reproduction\n\nReproduction is enabled for this repository, but this runner cannot run " +
			"commands in a separate sandbox, so this is a static analysis. Leave out reproduction.\n")
	default:
		u.WriteString("\nThis is a static analysis: you cannot run code. Leave out reproduction.\n")
	}
	writeContext(ctx, &u, spec, ws)

	u.WriteString("\n## Result\n\nCall finish once. The result becomes one comment on the issue. missing_information " +
		"lists what the reporter should add, as short requests. The reproduction recipe is for a human: numbered " +
		"steps, the smallest that should show the bug. Severity is your estimate of the impact on users; use unknown " +
		"when the report does not say enough. Lists may be empty.\n")
	writeValues(&u, values)
	return Prompt{System: sys.String(), User: u.String()}, nil
}

// MaxSetupOutput caps the setup command's output in the prompt; the end,
// with the exit status, is what matters most.
const MaxSetupOutput = 6000

// writeRunEnvironment tells the model what the runner already installed
// and what network its own commands have, so it neither repeats the setup
// nor tries to download anything.
func writeRunEnvironment(u *strings.Builder, spec jobapi.Spec, ws Workspace) {
	net := "Your commands have no network access at all, not even loopback: connections to localhost or 127.0.0.1 " +
		"fail, Unix sockets work."
	if ws.RunNetwork == RunNetworkLoopback {
		net = "Your commands have no network access except a loopback interface of their own: servers you start on " +
			"localhost or 127.0.0.1 are reachable, nothing else is."
	}
	r := spec.Reproduction
	if ws.Setup != nil && r != nil {
		fmt.Fprintf(u, "Before you started, the runner ran the repository's setup command once, with network access, "+
			"in your working copy (%d seconds of the run budget):\n\n%s\n\nIts output ends with the exit status:\n\n%s\n\n"+
			"%s Everything your commands need must come from that setup step, the checkout or the runner image; do not try "+
			"to download dependencies, and do not run the setup command again. ",
			ws.Setup.Seconds, shellBlock(r.SetupCommand), agent.Fence("setup output", tailBytes(ws.Setup.Output, MaxSetupOutput), 0), net)
		return
	}
	fmt.Fprintf(u, "No setup command is configured, so nothing was installed for you. %s Use what the checkout and the "+
		"runner image provide; do not try to download dependencies. ", net)
}

// tailBytes keeps the last n bytes of s, cut at a rune boundary.
func tailBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for s != "" && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return "[...]\n" + s
}

// shellBlock quotes an admin's command as a code block. It is trusted
// text, so unlike repository content it is not fenced, but it may span
// lines and must stay one block.
func shellBlock(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	fence := "```"
	for strings.Contains(cmd, fence) {
		fence += "`"
	}
	return fence + "sh\n" + cmd + "\n" + fence
}
