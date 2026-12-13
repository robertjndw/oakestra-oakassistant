// Package featurekit is the part of every feature that both binaries
// share: the result schema and its Go type, the prompt inputs the server
// prepares, and the prompt assembly the runner does over its checkout.
//
// It imports only agent (fencing, instruction files) and jobapi, never the
// store, the forge clients or the Oakestra client, so the runner image
// stays free of server code and credentials. The server side of a feature
// (triggers, Prepare, Publish) lives in internal/features/<feature> and
// uses the same schema from here, so the runner's self-check and the
// server's validation before publishing can never drift apart.
//
// Kits: pr_review (prreview.go), issue_triage (triage.go),
// bug_enrichment (enrich.go) and fix_issue (fixissue.go); issue.go has the issue rendering both issue
// kits share, with the title, body and comments fenced as untrusted text.
// Lists the server passes in (labels, assignable logins, CODEOWNERS, issue
// titles) are fenced too: they come from the forge and can be written by
// third parties, and so are a pull request's branch names, changed paths
// and an issue's current labels. What stays outside a fence (logins, the
// default branch) goes through oneLine, which turns control characters and
// the Unicode line and paragraph separators into spaces. The enrichment
// prompt offers reproduction only when the spec asks for the run tool and
// the runner reports it is available (Workspace.RunTool); otherwise it says
// why the analysis is static. With reproduction it quotes the setup
// command's fenced result (Workspace.Setup; the runner ran it with network
// access) and says which network the model's commands have
// (Workspace.RunNetwork: loopback only or none), so the model neither
// reruns the setup nor tries to download.
//
// Instruction files (writeGuidance in issue.go): every prompt carries the
// repository's AGENTS.md, CLAUDE.md and CONTRIBUTING.md, and the review
// prompt REVIEW.md as well, as a "Repository instructions" section the
// model follows. They are read from the tree of Spec.Repo.DefaultSHA, the
// default branch's head as the server saw it, and from nowhere else: a
// pull request's own copies in the checkout are content like any other
// file, so its author cannot instruct the bot. Only people who can write
// to the default branch can, which is why the files are not fenced. They
// come before the admins' notes and instructions and rank below them, and
// the prompt says they change neither the result format nor the tools nor
// the handling of untrusted text. Each file is capped at 16 KiB and all
// together at 32 KiB; a spec without DefaultSHA has no such section.
//
// Decisions (decide.go): issue_triage and bug_enrichment implement
// Decider. Questions builds a decide request within jobapi's caps (one
// choice for the type, a yes/no per eligible label and per shown open
// issue, a bug report checklist; a severity score for enrichment), Apply
// turns the answers into result fields, the decisions block (probabilities
// per answer and the threshold) and, unless they make the whole result
// (Complete, a Fast triage), a fenced "already decided" prompt section.
// Triage inputs carry more than the label list: a label's admin
// Instructions (shown to the agent, and the Yes criterion of its question
// in place of the description), duplicate candidates that may be closed
// (RecentIssues: word search matches first, then the newest open issues),
// Examples (labels maintainers gave other issues) and Corrections (labels
// the bot set that a maintainer removed). The agent gets the last two as
// fenced sections; the decision model, which sees only its input text, gets
// them as a short context block after the issue, capped so the issue keeps
// its room (triage_decide.go).
// Labels are asked all or not at all: more than fit the 64 question cap
// next to the duplicate window go to the agent, and a Fast triage then runs
// Thorough. Both issue schemas carry the optional decisions property;
// AgentSchema removes it from what the agent's finish tool offers, and the
// runner alone writes it (Overlay, StripDecisions).
//
// The review prompt's fixed rules (what to report, verifying, severity,
// finding shape, placement, suggestions, summary) sit in the system prompt,
// which is never compacted, so they stay short. It has the model diff with
// git_diff line_numbers=true and cite only numbered lines, because a line
// outside the diff cannot carry an inline comment. A finding without path
// is general and one with line 0 is about the whole file; the publisher
// places both in the review body. ReviewInputs.Instructions, set by the
// repository's admins, is trusted and goes in unfenced after the agent
// notes, ranked above the default rules but never above the schema.
//
// The fix_issue kit (fixissue.go) is a PhasedKit: one schema with a phase
// and the blocks plan, change and replies, and one prompt per phase, picked
// by Spec.Phase. As in the review prompt the fixed rules sit in the system
// prompt, each with its reason, and all three end with the same voice
// rule. The issue, its comments, an earlier plan, a maintainer's change
// request, the approved plan (model text made from an issue), the pull
// request's text and every reviewer comment with its diff hunk are fenced;
// the admins' instructions, protected paths and file limit are not. The
// implement and feedback prompts describe the run tool only when the spec
// asks for the edit tools with it and the runner offers it.
//
// Each kit names its default steps (DefaultMaxSteps): the server stores a
// job's limits at launch from them (or the job_max_steps setting), and the
// Settings page shows them through the features API. A PhasedKit names
// them per phase (PhaseMaxSteps, StepsFor).
//
// Adding a feature means a file here with its Kit (registered in kits)
// and a package under internal/features implementing features.Feature.
package featurekit
