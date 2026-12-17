package legacyimport

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/enrichplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/triageplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// optionTable is every option the features had, with a value other than
// its default and the mode in which it matters, and the input or part of
// the workflow it becomes. TestEveryOptionReachesTheWorkflow fails when an
// option of the stored types is missing here, and when one of them leaves
// the definition unchanged.
var optionTable = []struct {
	feature, mode, key, value, becomes string
}{
	{FeatureReview, modeApply, "auto_review", `true`, "the triggers pull.opened, pull.reopened, pull.ready_for_review, pull.head_changed"},
	{FeatureReview, modeApply, "review_drafts", `true`, "no draft condition beside auto_review (tested with auto_review on)"},
	{FeatureReview, modeApply, "request_changes", `false`, "review.request_changes and review.post.request_changes (apply only; suggest never requests changes)"},
	{FeatureReview, modeSuggest, "inline_min_severity", `"major"`, "review.post.inline_min_severity"},
	{FeatureReview, modeSuggest, "max_inline_comments", `3`, "review.post.max_inline_comments"},
	{FeatureReview, modeSuggest, "instructions", `"Be brief. Our Vue templates use {{ name }} and {{{ raw."`, "review.instructions"},
	{FeatureReview, modeSuggest, "comment_template", `"{{severity}}: {{title}}\n\n{{body}}\n\n{{suggestion}}"`, "review.post.comment_template"},
	{FeatureReview, modeSuggest, "summary_template", `"Summary\n\n{{findings}}"`, "review.post.summary_template"},

	{FeatureTriage, modeApply, "label_allowlist", `["bug"]`, "triage.label_allowlist"},
	{FeatureTriage, modeApply, "label_denylist", `["wontfix"]`, "triage.label_denylist"},
	{FeatureTriage, modeApply, "max_labels", `1`, "triage.max_labels"},
	{FeatureTriage, modeApply, "assign", `false`, "triage.assign"},
	{FeatureTriage, modeApply, "min_confidence", `0.9`, "triage.min_confidence"},
	{FeatureTriage, modeApply, "issue_type", `false`, "triage.issue_type"},
	{FeatureTriage, modeApply, "depth", `"thorough"`, "triage.depth"},
	{FeatureTriage, modeApply, "label_instructions", `{"bug":"Something is broken, such as a raw {{ value }} on a page."}`, "triage.label_instructions"},
	{FeatureTriage, modeApply, "needs_info_label", `"needs-info"`, "triage.needs_info_label"},
	{FeatureTriage, modeApply, "comment", `"never"`, "triage.comment"},

	{FeatureEnrich, modeApply, "bug_label", `"defect"`, "the label in the workflow's if; \"\" switches off the issue triggers and the label branch"},
	{FeatureEnrich, modeApply, "reproduced_label", `"confirmed"`, "enrich.reproduced_label"},
	{FeatureEnrich, modeApply, "cannot_reproduce_label", `"unconfirmed"`, "enrich.cannot_reproduce_label"},

	{FeatureFix, modeApply, "require_approval", `false`, "after_plan build instead of ask"},
	{FeatureFix, modeApply, "approvers", `["maintainer"]`, "from on every command, thumbs-up and feedback matcher (triggers, cancel_on, waits)"},
	{FeatureFix, modeApply, "draft", `false`, "pr.draft"},
	{FeatureFix, modeApply, "request_review", `false`, "pr.request_review"},
	{FeatureFix, modeApply, "pr_labels", `["bot"]`, "pr.pr_labels"},
	{FeatureFix, modeApply, "branch_prefix", `"bots/"`, "pr.branch_prefix"},
	{FeatureFix, modeApply, "max_changed_files", `5`, "max_changed_files of code, revise, pr and push"},
	{FeatureFix, modeApply, "max_feedback_rounds", `2`, "hand_over.max_rounds"},
	{FeatureFix, modeApply, "protected_paths", `["deploy/"]`, "protected_paths of code, revise, pr and push"},
	{FeatureFix, modeApply, "plan_expiry_days", `3`, "the approval wait's timeout and the expired status's days"},
	{FeatureFix, modeApply, "instructions", `"Keep it small."`, "instructions of plan, code and revise"},
}

var storedTypes = map[string]reflect.Type{
	FeatureReview: reflect.TypeFor[storedReview](),
	FeatureTriage: reflect.TypeFor[triageplan.Options](),
	FeatureEnrich: reflect.TypeFor[enrichplan.Options](),
	FeatureFix:    reflect.TypeFor[storedFix](),
}

// buildFrom parses raw as feature's options and builds the definition.
func buildFrom(t *testing.T, feature, mode, raw string) *workflow.Definition {
	t.Helper()
	g := &group{feature: feature, mode: mode}
	var probs []string
	switch feature {
	case FeatureReview:
		g.review, probs = parseReview(json.RawMessage(raw))
	case FeatureTriage:
		g.triage, probs = parseTriage(json.RawMessage(raw))
		g.enrichment = "Bug enrichment"
	case FeatureEnrich:
		g.enrich, probs = parseEnrich(json.RawMessage(raw))
	case FeatureFix:
		g.fix, probs = parseFix(json.RawMessage(raw))
	}
	if len(probs) > 0 {
		t.Fatalf("%s %s: problems %v", feature, raw, probs)
	}
	d, err := g.build()
	if err != nil {
		t.Fatal(err)
	}
	d.Name = "x"
	d.SetRepositories("fake:oak/app")
	if ps := workflow.Validate(d, blocks.MustCatalog()); len(ps) > 0 {
		t.Fatalf("%s %s %s: %v", feature, mode, raw, ps)
	}
	return d
}

// expanded is d as it runs, without its settings block, so what it shows
// is what the settings did to the steps and structure.
func expanded(t *testing.T, d *workflow.Definition) *workflow.Definition {
	t.Helper()
	x, err := workflow.Expand(d, blocks.MustCatalog())
	if err != nil {
		t.Fatal(err)
	}
	x.Settings = nil
	return x
}

// encode is the canonical JSON of d as it runs.
func encode(t *testing.T, d *workflow.Definition) []byte {
	t.Helper()
	b, err := expanded(t, d).Encode()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// find is the step id of d as it runs; nil when there is none or when it
// can never run: switched off by the settings, or after an end that always
// ends the run.
func find(t *testing.T, d *workflow.Definition, id string) *workflow.Step {
	t.Helper()
	var out *workflow.Step
	var visit func([]workflow.Step)
	visit = func(list []workflow.Step) {
		for i := range list {
			s := &list[i]
			if s.SwitchedOff() {
				continue
			}
			if s.ID == id && out == nil {
				out = s
			}
			if s.Repeat != nil {
				visit(s.Repeat.Steps)
			}
			if s.End != nil && s.If == nil {
				return
			}
		}
	}
	x := expanded(t, d)
	visit(x.Steps)
	visit(x.Finally)
	return out
}

func TestEveryOptionReachesTheWorkflow(t *testing.T) {
	seen := map[string]map[string]bool{}
	for _, tt := range optionTable {
		if seen[tt.feature] == nil {
			seen[tt.feature] = map[string]bool{}
		}
		seen[tt.feature][tt.key] = true
		t.Run(tt.feature+"/"+tt.key, func(t *testing.T) {
			base, with := "{}", `{"`+tt.key+`":`+tt.value+`}`
			if tt.key == "review_drafts" {
				base, with = `{"auto_review":true}`, `{"auto_review":true,"review_drafts":true}`
			}
			a := encode(t, buildFrom(t, tt.feature, tt.mode, base))
			b := encode(t, buildFrom(t, tt.feature, tt.mode, with))
			if bytes.Equal(a, b) {
				t.Errorf("%s=%s leaves the workflow as it is; it should become %s", tt.key, tt.value, tt.becomes)
			}
		})
	}
	for feature, typ := range storedTypes {
		for key := range jsonFields(typ) {
			if !seen[feature][key] {
				t.Errorf("%s option %s has no row in optionTable", feature, key)
			}
		}
	}
}

func TestOptionsInDetail(t *testing.T) {
	steps := func(d *workflow.Definition, id, key string) any {
		s := find(t, d, id)
		if s == nil {
			return nil
		}
		return s.With[key]
	}

	suggest := buildFrom(t, FeatureReview, modeSuggest, `{"request_changes":true,"auto_review":true}`)
	if steps(suggest, "review", "request_changes") != false {
		t.Errorf("suggest review requests changes: %v", steps(suggest, "review", "request_changes"))
	}
	if !expanded(t, suggest).ListensTo("pull.head_changed") || !strings.Contains(string(encode(t, suggest)), "item.draft") {
		t.Errorf("auto_review without review_drafts: %s", encode(t, suggest))
	}

	noBug := buildFrom(t, FeatureEnrich, modeApply, `{"bug_label":""}`)
	if x := expanded(t, noBug); x.ListensTo("issue.opened") || x.ListensTo("issue.updated") || strings.Contains(string(encode(t, noBug)), "item.labels") {
		t.Errorf("bug_label off still listens to labels: %s", encode(t, noBug))
	}
	defect := buildFrom(t, FeatureEnrich, modeApply, `{"bug_label":"defect"}`)
	if !strings.Contains(string(encode(t, defect)), `"defect"`) || strings.Contains(string(encode(t, defect)), `"bug"`) {
		t.Errorf("bug_label defect: %s", encode(t, defect))
	}

	fix := buildFrom(t, FeatureFix, modeApply, `{"approvers":["@Maintainer"],"plan_expiry_days":3}`)
	var narrowed, open int
	for _, l := range expanded(t, fix).Listeners() {
		m := l.Match
		switch {
		case m.Command != "" && slices.Equal(m.From, []string{"Maintainer"}):
			narrowed++
		case m.Event == "issue.assigned_to_assistant" && len(m.From) == 0:
			open++
		}
	}
	if narrowed == 0 || open == 0 {
		t.Errorf("approvers on the triggers: %+v", expanded(t, fix).Listeners())
	}
	for _, ms := range find(t, fix, "approval").Wait.For {
		for _, m := range ms {
			if !slices.Equal(m.From, []string{"Maintainer"}) {
				t.Errorf("approval matcher without the approvers: %+v", m)
			}
		}
	}
	if time.Duration(find(t, fix, "approval").Wait.Timeout) != 72*time.Hour {
		t.Errorf("approval timeout = %v", find(t, fix, "approval").Wait.Timeout)
	}
	noApproval := buildFrom(t, FeatureFix, modeApply, `{"require_approval":false}`)
	if find(t, noApproval, "approval") != nil {
		t.Error("require_approval off still waits for an approval")
	}
	// In suggest mode a fix never writes code, so require_approval off
	// does not pick the template that commits.
	fixSuggest := buildFrom(t, FeatureFix, modeSuggest, `{"require_approval":false}`)
	if find(t, fixSuggest, "pr") != nil || find(t, fixSuggest, "code") != nil {
		t.Error("suggest fix can open a pull request")
	}

	triage := buildFrom(t, FeatureTriage, modeApply, `{}`)
	if steps(triage, "enrich", "workflow") != "Bug enrichment" {
		t.Errorf("triage starts %v", steps(triage, "enrich", "workflow"))
	}
	g := &group{feature: FeatureTriage, mode: modeApply}
	g.triage, _ = parseTriage(nil)
	d, err := g.build()
	if err != nil {
		t.Fatal(err)
	}
	if find(t, d, "enrich") != nil {
		t.Error("triage without an enrichment workflow still starts one")
	}
}

// TestSuggestNeverWrites checks that no workflow made from suggest mode
// can write anything but its one comment: whatever the options say, its
// steps are among the ones a suggest template has.
func TestSuggestNeverWrites(t *testing.T) {
	writing := map[string]bool{"forge.add_labels": true, "forge.assign": true, "forge.set_issue_type": true,
		"forge.open_pull": true, "fix.push_and_reply": true, "fix.implement": true, "fix.feedback": true}
	full := map[string]string{}
	for _, tt := range optionTable {
		if tt.key == "label_denylist" {
			continue // exclusive with label_allowlist
		}
		full[tt.feature] += `,"` + tt.key + `":` + tt.value
	}
	for _, feature := range Features {
		d := buildFrom(t, feature, modeSuggest, "{"+strings.TrimPrefix(full[feature], ",")+"}")
		x := expanded(t, d)
		var visit func([]workflow.Step)
		visit = func(list []workflow.Step) {
			for _, s := range list {
				// A step the settings switched off, or one after an end
				// that always ends the run, never runs.
				if s.SwitchedOff() {
					continue
				}
				if writing[s.Uses] {
					t.Errorf("suggest %s has the writing step %s (%s)", feature, s.ID, s.Uses)
				}
				if s.Repeat != nil {
					visit(s.Repeat.Steps)
				}
				if s.End != nil && s.If == nil {
					return
				}
			}
		}
		visit(x.Steps)
		visit(x.Finally)
		if feature == FeatureReview {
			if v := find(t, d, "post").With["request_changes"]; v != false {
				t.Errorf("suggest review request_changes = %v", v)
			}
		}
	}
}

func TestOptionProblems(t *testing.T) {
	tests := []struct {
		feature, raw, want string
	}{
		{FeatureReview, `{"inline_min_severity":"loud"}`, "inline_min_severity"},
		{FeatureReview, `[1]`, "not"},
		{FeatureTriage, `{"max_labels":99}`, "max_labels 99 is out of range"},
		{FeatureTriage, `{"label_allowlist":["a\u0007b"]}`, "label_allowlist"},
		{FeatureEnrich, `{"bug_label":"a\u0007b"}`, "bug_label"},
		{FeatureFix, `{"max_feedback_rounds":99}`, "max_feedback_rounds"},
		{FeatureFix, `{"approvers":["not a login"]}`, "approvers"},
		{FeatureFix, `{"branch_prefix":"a..b/"}`, "branch_prefix"},
		{FeatureFix, `{"surprise":1}`, "surprise"},
	}
	for _, tt := range tests {
		var probs []string
		switch tt.feature {
		case FeatureReview:
			_, probs = parseReview(json.RawMessage(tt.raw))
		case FeatureTriage:
			_, probs = parseTriage(json.RawMessage(tt.raw))
		case FeatureEnrich:
			_, probs = parseEnrich(json.RawMessage(tt.raw))
		case FeatureFix:
			_, probs = parseFix(json.RawMessage(tt.raw))
		}
		if !slices.ContainsFunc(probs, func(p string) bool { return strings.Contains(p, tt.want) }) {
			t.Errorf("%s %s: problems %q, want one about %s", tt.feature, tt.raw, probs, tt.want)
		}
	}
}
