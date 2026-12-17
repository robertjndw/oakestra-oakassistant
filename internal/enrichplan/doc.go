// Package enrichplan holds what bug enrichment does with a result for the
// enrich step type (internal/steps/enrich); legacyimport reads its Options to
// carry stored bug_enrichment options over. Analyse checks the reproduction
// verdict against what the runner reports (a verdict is only kept when the run
// tool was offered and called) and Render words the comment. The package
// imports forge, featurekit, issuekit and safetext, and no step or engine.
package enrichplan
