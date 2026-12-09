package enrich

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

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

// Publish implements features.Feature.
func (*Feature) Publish(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job, raw json.RawMessage, dryRun bool) (features.Preview, error) {
	res, err := decodeResult(raw)
	if err != nil {
		return features.Preview{}, features.Permanent(err)
	}
	if job.Subject.Pull {
		return features.Preview{}, features.Permanent(fmt.Errorf("bug enrichment publishes on issues only"))
	}
	opts := parseOptions(job.Options)
	var notes []string

	// Whether commands ran is the runner's word, not the model's: a
	// verdict from a job whose runner offered no run tool, or in which no
	// run call happened, was made up and is dropped.
	repro := res.Reproduction
	mode := modeStatic
	switch {
	case job.Runner.RunTool && repro != nil && job.Runner.RunCalls > 0:
		mode = modeReproduced
	case job.Runner.RunTool:
		mode = modeNoAttempt
	case repo.Reproduce:
		mode = modeNoSandbox
	}
	if repro != nil && mode != modeReproduced {
		notes = append(notes, "Dropped the reproduction verdict: no command ran in this job.")
		repro = nil
	}
	if mode == modeNoSandbox {
		notes = append(notes, "Reproduction is on, but the runner's privilege separation was not active or it could not confine commands without network; fell back to a static analysis.")
	}

	var labels []string
	if repro != nil && job.Mode == features.ModeApply {
		labels, notes, err = verdictLabels(ctx, fg, repo.Repo, job.Subject.Number, opts, repro.Verdict, notes)
		if err != nil {
			return features.Preview{}, err
		}
	}

	body := render(res, repro, mode)
	preview := features.Preview{Kind: "comment", Body: body, Labels: labels, Notes: notes}
	if dryRun {
		return preview, nil
	}
	s := forge.IssueSubject(job.Subject.Number)
	c, err := fg.UpsertComment(ctx, repo.Repo, s, Marker, body)
	if err != nil {
		return features.Preview{}, err
	}
	preview.Posted, preview.URL = true, c.URL
	if len(labels) > 0 {
		if err := fg.AddLabels(ctx, repo.Repo, s, labels); err != nil {
			return features.Preview{}, err
		}
	}
	return preview, nil
}

// verdictLabels picks the label a verdict earns in apply mode: only one
// the repository already has (labels are never invented) and that the
// issue does not carry yet. Labels are only ever added: whatever is on the
// issue, a person may have set it, so nothing is removed.
func verdictLabels(ctx context.Context, fg forge.Forge, repo forge.Repo, number int, o Options, verdict string, notes []string) (labels, notesOut []string, err error) {
	want := ""
	switch verdict {
	case featurekit.VerdictReproduced:
		want = o.reproducedLabel()
	case featurekit.VerdictNotReproduced:
		want = o.cannotReproduceLabel()
	}
	if want == "" {
		return nil, notes, nil
	}
	ls, err := fg.ListLabels(ctx, repo)
	if err != nil {
		return nil, notes, err
	}
	name, ok := features.LabelSet(ls)[strings.ToLower(want)]
	if !ok {
		return nil, append(notes, fmt.Sprintf("Did not set the label %q: the repository has no such label.", want)), nil
	}
	is, err := fg.GetIssue(ctx, repo, number)
	if err != nil {
		return nil, notes, err
	}
	if features.HasLabel(is.Labels, name) {
		return nil, notes, nil
	}
	return []string{name}, notes, nil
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

// render writes the comment: the short parts in the open, the long ones in
// <details>. Model text goes through SafeText (no mentions, no hidden
// markers); paths and SHAs are code spans; commands and the log are code
// blocks.
func render(res featurekit.EnrichResult, repro *featurekit.ReproductionAttempt, mode string) string {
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
	restatement, _ := features.Clip(strings.TrimSpace(res.Restatement), featurekit.MaxRestatement)
	b.WriteString(features.SafeText(restatement))
	sev := severityText[res.Severity]
	if sev == "" {
		sev = "unknown"
	}
	fmt.Fprintf(&b, "\n\n**Severity estimate:** %s (confidence %s)\n", sev, features.Percent(res.Confidence))

	if len(res.MissingInformation) > 0 {
		b.WriteString("\n**Missing information.** It would help if the reporter added:\n")
		for _, m := range res.MissingInformation {
			fmt.Fprintf(&b, "- [ ] %s\n", line(m, featurekit.MaxMissingInfoItem))
		}
	}
	if len(res.SuspectedFiles) > 0 {
		fmt.Fprintf(&b, "\n<details><summary>Suspected files (%d)</summary>\n\n", len(res.SuspectedFiles))
		for _, f := range res.SuspectedFiles {
			fmt.Fprintf(&b, "- %s: %s\n", features.Code(forge.CleanPath(f.Path)), line(f.Reason, featurekit.MaxReasonLen))
		}
		b.WriteString("\n</details>\n")
	}
	if len(res.SuspectedCommits) > 0 {
		fmt.Fprintf(&b, "\n<details><summary>Suspected commits (%d)</summary>\n\n", len(res.SuspectedCommits))
		b.WriteString("Suspected from the history of the files above, not confirmed causes.\n\n")
		for _, c := range res.SuspectedCommits {
			fmt.Fprintf(&b, "- %s %s: %s\n", features.Code(c.SHA), line(c.Summary, featurekit.MaxCommitSummary),
				line(c.Reason, featurekit.MaxReasonLen))
		}
		b.WriteString("\n</details>\n")
	}
	recipe, _ := features.Clip(strings.TrimSpace(res.ReproductionRecipe), featurekit.MaxRecipe)
	b.WriteString("\n<details><summary>Suggested minimal reproduction</summary>\n\n")
	b.WriteString(features.SafeText(recipe))
	b.WriteString("\n\n</details>\n")

	if repro != nil {
		b.WriteString("\n<details><summary>Commands and log of the reproduction attempt</summary>\n\n")
		if len(repro.Commands) > 0 {
			b.WriteString(features.CodeBlock(strings.Join(repro.Commands, "\n"), "sh"))
			b.WriteString("\n\n")
		}
		if n := strings.TrimSpace(repro.Notes); n != "" {
			notes, _ := features.Clip(n, featurekit.MaxReproNotes)
			b.WriteString(features.SafeText(notes))
			b.WriteString("\n\n")
		}
		if lg := strings.TrimSpace(repro.Log); lg != "" {
			b.WriteString(features.CodeBlock(trimLog(lg), "text"))
			b.WriteString("\n")
		}
		b.WriteString("\n</details>\n")
	}
	out, cut := features.Clip(features.NoMarkers(b.String()), features.MaxCommentRunes)
	if cut {
		out += "\n\n[comment shortened to fit the forge's size limit]"
	}
	return out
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

func line(s string, n int) string {
	s, _ = features.Clip(features.OneLine(s), n)
	return features.SafeText(s)
}
