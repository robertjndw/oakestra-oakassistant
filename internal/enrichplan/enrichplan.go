package enrichplan

import (
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/issuekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
)

// CommandName is the comment command that asks for enrichment.
const CommandName = "enrich"

// Marker is the hidden key of the enrichment comment on an issue.
const Marker = "oakassistant:" + featurekit.BugEnrichmentID

// Option defaults.
const (
	DefaultReproducedLabel      = "reproduced"
	DefaultCannotReproduceLabel = "cannot-reproduce"
)

// Options are the enrich step's label inputs. Pointers tell an absent input
// (default) from an explicit "" (off).
type Options struct {
	// ReproducedLabel and CannotReproduceLabel are the verdict label after
	// a reproduction attempt, if the repository has them; "" turns either
	// off.
	ReproducedLabel      *string
	CannotReproduceLabel *string
}

func orDefault(p *string, def string) string {
	if p == nil {
		return def
	}
	return strings.TrimSpace(*p)
}

// ReproducedLabelName is the label for a reproduced bug.
func (o Options) ReproducedLabelName() string {
	return orDefault(o.ReproducedLabel, DefaultReproducedLabel)
}

// CannotReproduceLabelName is the label for a bug that did not reproduce.
func (o Options) CannotReproduceLabelName() string {
	return orDefault(o.CannotReproduceLabel, DefaultCannotReproduceLabel)
}

// Run is what the runner reported about the job, which decides whether a
// reproduction verdict can be believed.
type Run struct {
	// RunTool is true when the run tool was offered.
	RunTool bool
	// RunCalls counts the run tool calls the model made.
	RunCalls int
	// Reproduce is the repository's reproduction switch.
	Reproduce bool
}

// Analysis is what a result comes to once the runner's word is applied.
type Analysis struct {
	// Body is the rendered comment, cut to the forge's size limit.
	Body string
	// Notes say what was dropped or fell back.
	Notes []string
	// Repro is the reproduction attempt that stays, nil when none counts.
	Repro *featurekit.ReproductionAttempt
}

// Analyse renders the comment for res. Whether commands ran is the
// runner's word, not the model's: a verdict from a job whose runner offered
// no run tool, or in which no run call happened, was made up and is
// dropped.
func Analyse(res featurekit.EnrichResult, r Run, caps forge.Capabilities) Analysis {
	var notes []string
	repro := res.Reproduction
	mode := modeStatic
	switch {
	case r.RunTool && repro != nil && r.RunCalls > 0:
		mode = modeReproduced
	case r.RunTool:
		mode = modeNoAttempt
	case r.Reproduce:
		mode = modeNoSandbox
	}
	if repro != nil && mode != modeReproduced {
		notes = append(notes, "Dropped the reproduction verdict: no command ran in this job.")
		repro = nil
	}
	if mode == modeNoSandbox {
		notes = append(notes, "Reproduction is on, but the runner's privilege separation was not active or it could not confine commands without network; fell back to a static analysis.")
	}
	return Analysis{Body: safetext.CapComment(Render(res, repro, mode), caps), Notes: notes, Repro: repro}
}

// maxLogRunes caps the reproduction log in the comment; the start shows
// what ran, the end usually holds the failure.
const (
	maxLogRunes  = 4000
	logHeadRunes = 1000
)

// How a run ended up, for the comment's first line.
const (
	modeStatic     = "static"
	modeNoSandbox  = "no_sandbox"
	modeNoAttempt  = "no_attempt"
	modeReproduced = "reproduction"
)

// VerdictLabelName is the label a reproduction verdict earns by the
// options, "" when it earns none. It is only a name: whoever writes it
// checks it against the repository (forge.add_labels does).
func VerdictLabelName(o Options, verdict string) string {
	switch verdict {
	case featurekit.VerdictReproduced:
		return o.ReproducedLabelName()
	case featurekit.VerdictNotReproduced:
		return o.CannotReproduceLabelName()
	}
	return ""
}

var severityText = map[string]string{
	featurekit.BugSeverityCritical: "critical",
	featurekit.BugSeverityHigh:     "high",
	featurekit.BugSeverityMedium:   "medium",
	featurekit.BugSeverityLow:      "low",
	featurekit.BugSeverityUnknown:  "unknown",
}

var verdictText = map[string]string{
	featurekit.VerdictReproduced:    "reproduced",
	featurekit.VerdictNotReproduced: "not reproduced",
	featurekit.VerdictInconclusive:  "inconclusive",
}

// Render writes the comment: the short parts in the open, the long ones in
// <details>. Model text goes through SafeText (no mentions, no hidden
// markers); paths and SHAs are code spans; commands and the log are code
// blocks.
func Render(res featurekit.EnrichResult, repro *featurekit.ReproductionAttempt, mode string) string {
	var b strings.Builder
	b.WriteString("**OakAssistant bug report notes**\n\n")
	switch mode {
	case modeReproduced:
		fmt.Fprintf(&b, "_Reproduction attempted in a sandbox: **%s**._\n\n", verdictText[repro.Verdict])
	case modeNoAttempt:
		b.WriteString("_Reproduction was possible, but the agent did not report an attempt; this is a static analysis._\n\n")
	case modeNoSandbox:
		b.WriteString("_Reproduction is enabled for this repository, but the job runner could not run commands in a " +
			"separate sandbox (its privilege separation was not active or it could not confine commands without network), so this is a static analysis only._\n\n")
	default:
		b.WriteString("_Static analysis of the report and the code; nothing was run._\n\n")
	}
	restatement, _ := safetext.Clip(strings.TrimSpace(res.Restatement), featurekit.MaxRestatement)
	b.WriteString(safetext.SafeText(restatement))
	sev := severityText[res.Severity]
	if sev == "" {
		sev = "unknown"
	}
	fmt.Fprintf(&b, "\n\n**Severity estimate:** %s (confidence %s)\n", sev, issuekit.Percent(res.Confidence))

	if len(res.MissingInformation) > 0 {
		b.WriteString("\n**Missing information.** It would help if the reporter added:\n")
		for _, m := range res.MissingInformation {
			fmt.Fprintf(&b, "- [ ] %s\n", safetext.Line(m, featurekit.MaxMissingInfoItem))
		}
	}
	if len(res.SuspectedFiles) > 0 {
		fmt.Fprintf(&b, "\n<details><summary>Suspected files (%d)</summary>\n\n", len(res.SuspectedFiles))
		for _, f := range res.SuspectedFiles {
			fmt.Fprintf(&b, "- %s: %s\n", safetext.Code(forge.CleanPath(f.Path)), safetext.Line(f.Reason, featurekit.MaxReasonLen))
		}
		b.WriteString("\n</details>\n")
	}
	if len(res.SuspectedCommits) > 0 {
		fmt.Fprintf(&b, "\n<details><summary>Suspected commits (%d)</summary>\n\n", len(res.SuspectedCommits))
		b.WriteString("Suspected from the history of the files above, not confirmed causes.\n\n")
		for _, c := range res.SuspectedCommits {
			fmt.Fprintf(&b, "- %s %s: %s\n", safetext.Code(c.SHA), safetext.Line(c.Summary, featurekit.MaxCommitSummary),
				safetext.Line(c.Reason, featurekit.MaxReasonLen))
		}
		b.WriteString("\n</details>\n")
	}
	recipe, _ := safetext.Clip(strings.TrimSpace(res.ReproductionRecipe), featurekit.MaxRecipe)
	b.WriteString("\n<details><summary>Suggested minimal reproduction</summary>\n\n")
	b.WriteString(safetext.SafeText(recipe))
	b.WriteString("\n\n</details>\n")

	if repro != nil {
		b.WriteString("\n<details><summary>Commands and log of the reproduction attempt</summary>\n\n")
		if len(repro.Commands) > 0 {
			b.WriteString(safetext.CodeBlock(strings.Join(repro.Commands, "\n"), "sh"))
			b.WriteString("\n\n")
		}
		if n := strings.TrimSpace(repro.Notes); n != "" {
			notes, _ := safetext.Clip(n, featurekit.MaxReproNotes)
			b.WriteString(safetext.SafeText(notes))
			b.WriteString("\n\n")
		}
		if lg := strings.TrimSpace(repro.Log); lg != "" {
			b.WriteString(safetext.CodeBlock(trimLog(lg), "text"))
			b.WriteString("\n")
		}
		b.WriteString("\n</details>\n")
	}
	return b.String()
}

// trimLog keeps the start and the end of a long log.
func trimLog(s string) string {
	r := []rune(s)
	if len(r) <= maxLogRunes {
		return s
	}
	tail := maxLogRunes - logHeadRunes
	return string(r[:logHeadRunes]) + "\n[... log trimmed ...]\n" + string(r[len(r)-tail:])
}
