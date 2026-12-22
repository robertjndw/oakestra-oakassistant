package e2e

import (
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// The built-in workflows leave on the code host and send to the model what
// the golden files hold, so a change of wording shows as a diff.

func TestGoldenWorkflowReview(t *testing.T) {
	for _, id := range goldenReviews {
		t.Run(id, func(t *testing.T) {
			checkGolden(t, goldenName(id), renderSeen(runWorkflowReview(t, id)))
		})
	}
}

func TestGoldenWorkflowTriage(t *testing.T) {
	for _, id := range goldenTriages {
		t.Run(id, func(t *testing.T) {
			f := newFlow(t, triageScript, flowOpts{})
			compareSetup(f.fake)
			f.save(issueFlow(t, id, withoutFollowUp))
			is := f.fake.AddIssue(repoA, "erin", hostileTitle, hostileBody)
			f.poll()
			f.settle()
			f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak triage")
			f.poll()
			f.settle()
			checkGolden(t, goldenName(id), renderIssue(watchIssue(f.fake, is.Number, f.llm.Requests())))
		})
	}
}

func TestGoldenWorkflowEnrichment(t *testing.T) {
	for _, id := range goldenEnrichments {
		t.Run(id, func(t *testing.T) {
			f := newFlow(t, enrichScript, flowOpts{})
			compareSetup(f.fake)
			f.save(issueFlow(t, id))
			is := addIssue(f.fake, "erin", hostileTitle, hostileBody, "Bug")
			f.poll()
			f.settle()
			f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak enrich")
			f.poll()
			f.settle()
			checkGolden(t, goldenName(id), renderIssue(watchIssue(f.fake, is.Number, f.llm.Requests())))
		})
	}
}

func TestGoldenWorkflowFix(t *testing.T) {
	for _, id := range goldenFixes {
		t.Run(id, func(t *testing.T) {
			f := newFixFlow(t, flowOpts{})
			f.save(fixFlowDef(t, id))
			is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
			var b strings.Builder
			for _, st := range fixScenario[:fixStages[id]] {
				st.do(f.fake, is.Number)
				f.poll()
				f.settle()
				b.WriteString(renderFix(st.name, watchFix(f.fake, is.Number, f.base, f.llm.Requests())))
			}
			checkGolden(t, goldenName(id), b.String())
		})
	}
}

// commentAs is the triage comment in three forms: always is the template's
// step, when_needed its when input, never no comment step at all.
func commentAs(option string) func(*workflow.Definition) {
	switch option {
	case "when_needed":
		return withInput("comment", "when", "when_needed")
	case "never":
		return withoutStep("comment")
	}
	return func(*workflow.Definition) {}
}

func TestGoldenWorkflowRefusedIssueType(t *testing.T) {
	for _, tt := range refusedCases {
		t.Run(tt.name, func(t *testing.T) {
			f := newFlow(t, refusedScript(tt.result), flowOpts{})
			compareSetup(f.fake)
			f.fake.FailNext("SetIssueType", tt.refusal)
			f.save(issueFlow(t, "triage-with-writes", commentAs(tt.comment)))
			f.save(issueFlow(t, "enrichment"))
			is := addIssue(f.fake, "erin", "Panic on start", "It panics.")
			f.poll()
			f.settle()
			checkGolden(t, goldenName("refused", tt.name), renderIssue(watchIssue(f.fake, is.Number, f.llm.Requests())))
		})
	}
}
