// Package featurekit is the part of every feature that both binaries
// share: the result schema and its Go type, the prompt inputs the server
// prepares, and the prompt assembly the runner does over its checkout.
//
// It imports only agent (fencing, guidance files) and jobapi, never the
// store, the forge clients or the Oakestra client, so the runner image
// stays free of server code and credentials. The server side of a feature
// (triggers, Prepare, Publish) lives in internal/features/<feature> and
// uses the same schema from here, so the runner's self-check and the
// server's validation before publishing can never drift apart.
//
// Kits: pr_review (prreview.go), issue_triage (triage.go) and
// bug_enrichment (enrich.go); issue.go has the issue rendering both issue
// kits share, with the title, body and comments fenced as untrusted text.
// Lists the server passes in (labels, assignable logins, CODEOWNERS, issue
// titles) are fenced too: they come from the forge and can be written by
// third parties, and so are a pull request's branch names, changed paths
// and an issue's current labels. What stays outside a fence (logins, the
// default branch) goes through oneLine, which turns control characters and
// the Unicode line and paragraph separators into spaces. The enrichment prompt offers reproduction only when the
// spec asks for the run tool and the runner reports it is available
// (Workspace.RunTool); otherwise it says why the analysis is static.
//
// Adding a feature means a file here with its Kit (registered in kits)
// and a package under internal/features implementing features.Feature.
package featurekit
