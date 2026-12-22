package engine

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// optionalFields are the fields the catalog documents as missing at times:
// pull request fields on issues, an event's author when the forge does not
// say, its comment and command when there is none, a command's note, who
// answered on the dashboard and the note they gave.
var optionalFields = map[string][]string{
	"item":    {"draft", "merged", "fork", "head_sha", "head_ref", "base_ref"},
	"event":   {"author", "comment", "command", "feedback", "by", "note"},
	"command": {"note"},
}

// checkTree reports every difference between v and the catalog type typ.
func checkTree(c *workflow.Catalog, path string, v any, typ string) []string {
	var out []string
	bad := func(format string, args ...any) { out = append(out, path+": "+fmt.Sprintf(format, args...)) }
	switch typ {
	case workflow.TypeString, workflow.TypeLogin, workflow.TypeBranch, workflow.TypeRepository:
		if _, ok := v.(string); !ok {
			bad("%T, want a string", v)
		}
		return out
	case workflow.TypeInteger:
		if _, ok := v.(int64); !ok {
			bad("%T, want int64", v)
		}
		return out
	case workflow.TypeBoolean:
		if _, ok := v.(bool); !ok {
			bad("%T, want bool", v)
		}
		return out
	case workflow.TypeAny:
		return out
	}
	if elem, ok := strings.CutPrefix(typ, "list<"); ok {
		list, ok := v.([]any)
		if !ok {
			bad("%T, want a list", v)
			return out
		}
		for i, x := range list {
			out = append(out, checkTree(c, fmt.Sprintf("%s[%d]", path, i), x, strings.TrimSuffix(elem, ">"))...)
		}
		return out
	}
	var ot *workflow.ObjectType
	for i := range c.Types {
		if c.Types[i].Name == typ {
			ot = &c.Types[i]
		}
	}
	if ot == nil {
		bad("unknown type %s", typ)
		return out
	}
	m, ok := v.(map[string]any)
	if !ok {
		bad("%T, want an object", v)
		return out
	}
	declared := map[string]bool{}
	for _, f := range ot.Fields {
		declared[f.Name] = true
		x, ok := m[f.Name]
		if !ok {
			if !slices.Contains(optionalFields[typ], f.Name) {
				bad("field %s is missing", f.Name)
			}
			continue
		}
		out = append(out, checkTree(c, path+"."+f.Name, x, f.Type)...)
	}
	for k := range m {
		if !declared[k] {
			bad("field %s is not in the catalog", k)
		}
	}
	return out
}

func TestTreeMatchesCatalog(t *testing.T) {
	h := newHarness(t)
	c := h.reg.Catalog()
	h.save(template(t, "fix-with-approval"))
	h.save(template(t, "review"))
	is := h.issue("alice", "Crash", "It crashes.", "bug")
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak fix with care\nand a second line"))
	p := h.pull("alice")
	h.handle(pullEvent(forge.EventPullReviewRequested, p))
	h.settle()

	var fix, review Run
	for _, r := range h.runs() {
		if r.Subject.Pull {
			review = r
		} else {
			fix = r
		}
	}
	var problems []string
	problems = append(problems, checkTree(c, "fix.item", fix.Data["item"], workflow.OnIssue)...)
	problems = append(problems, checkTree(c, "fix.item", fix.Data["item"], "item")...)
	problems = append(problems, checkTree(c, "fix.event", fix.Data["event"], "event")...)
	ev, _ := fix.Data["event"].(map[string]any)
	if _, ok := ev["command"]; !ok {
		problems = append(problems, "fix.event has no command")
	}
	problems = append(problems, checkTree(c, "review.item", review.Data["item"], workflow.OnPull)...)
	problems = append(problems, checkTree(c, "review.event", review.Data["event"], "event")...)
	rev, _ := review.Data["event"].(map[string]any)
	if _, ok := rev["author"]; ok {
		problems = append(problems, "review.event names an author the forge does not give")
	}

	// A watched event, as the wait stores it, and the event of a pull
	// request the run opened.
	h.approve(fix.ID, "maint")
	approval := h.wantStep(fix.ID, "approval", StateDone, "approved")
	problems = append(problems, checkTree(c, "approval.event", approval.Event, "event")...)
	pr := h.openedPull(fix.ID)

	// The feedback event names the items it counted, so the step answering them
	// knows which.
	fb1 := h.forge.AddFeedback(repoA, pr.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "Rename it.", Path: "main.go", Line: 1})
	fb2 := h.forge.AddFeedback(repoA, pr.Number, forge.Feedback{Kind: forge.FeedbackReview, Author: "maint", Body: "And test it.", State: forge.ReviewCommented})
	h.polled()
	h.settle()
	var counted map[string]any
	for _, s := range h.stepRows(fix.ID, "review") {
		if s.Outcome == "feedback" {
			counted = s.Event
		}
	}
	problems = append(problems, checkTree(c, "feedback.event", counted, "event")...)
	wantRefs := []any{map[string]any{"kind": "inline", "id": fb1.ID}, map[string]any{"kind": "review", "id": fb2.ID}}
	if got := counted["feedback"]; !reflect.DeepEqual(got, wantRefs) {
		problems = append(problems, fmt.Sprintf("feedback.event.feedback is %v, want %v", got, wantRefs))
	}
	var inputs string
	if err := h.db.QueryRowContext(t.Context(), `SELECT inputs FROM run_steps WHERE run_id = ? AND step_id = 'revise'`, fix.ID).Scan(&inputs); err != nil {
		t.Fatal(err)
	}
	req, _ := decodeMap(inputs)["request"].(map[string]any)
	if !reflect.DeepEqual(req["feedback"], wantRefs) {
		problems = append(problems, fmt.Sprintf("fix.answer_feedback's request carries %v, want %v", req["feedback"], wantRefs))
	}

	h.closePull(pr, true)
	review2 := h.wantStep(fix.ID, "review", StateDone, "closed")
	problems = append(problems, checkTree(c, "review.event", review2.Event, "event")...)
	if merged, _ := review2.Event["item"].(map[string]any)["merged"].(bool); !merged {
		problems = append(problems, "the closed event's item is not the merged pull request")
	}

	// run in finally.
	got := h.run(fix.ID)
	for k := range runMap(got, nil) {
		if !slices.Contains([]string{"state", "outcome", "reason", "step", "uses", "event"}, k) {
			problems = append(problems, "run."+k+" is not a field of run")
		}
	}
	for _, p := range problems {
		t.Error(p)
	}
}

func TestPreviousOutputOfAnEarlierRun(t *testing.T) {
	h := newHarness(t)
	h.save(template(t, "plan-fix"))
	is := h.issue("alice", "Crash", "It crashes.")
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak fix"))
	h.settle()
	first := h.only()
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak stop"))
	h.settle()
	h.prepared = nil
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak fix"))
	h.do(func(e *Engine) error { return e.Tick(t.Context()) })
	var second Run
	for _, r := range h.runs() {
		if r.ID != first.ID {
			second = r
		}
	}
	row := h.wantStep(second.ID, "plan", StateRunning, "")
	j, err := h.m.Get(t.Context(), row.JobID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (owner{h.e}).Prepare(t.Context(), j); err != nil {
		t.Fatal(err)
	}
	env := h.prepared[len(h.prepared)-1]
	if env.Previous == nil || env.Previous.RunID != first.ID || env.Previous.Outcome != "planned" {
		t.Fatalf("previous %+v", env.Previous)
	}
	ev, _ := env.Data["event"].(map[string]any)
	if cmd, _ := ev["command"].(map[string]any); cmd["name"] != "fix" {
		t.Errorf("the step does not see the command that started the run: %v", ev)
	}
}
