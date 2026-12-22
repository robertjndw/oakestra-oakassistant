package engine

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// branchFlow decides on the agent's answer: a comment in the chosen arm,
// labels in the other, and a comment after the branch that reads the arm.
const branchFlow = `
name: Branch
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: go
          on: issue
steps:
  - id: ask
    uses: agent.run
    with:
      prompt: Is it a bug?
      output: {answer: string}
  - id: route
    branch:
      cases:
        - name: bug
          if: {field: steps.ask.output.answer, is: "yes"}
          steps:
            - id: say
              uses: forge.comment
              with:
                body: A bug.
                marker: bug
        - name: other
          if: {field: steps.ask.output.answer, is: "no"}
          steps:
            - id: tag
              uses: forge.add_labels
              with:
                labels: [question]
      else:
        - id: shrug
          uses: forge.comment
          with:
            body: Nothing matched.
            marker: shrug
  - id: after
    uses: forge.comment
    if: {field: steps.route.outcome, is: bug}
    with:
      body: After the bug arm.
      marker: after
`

func (h *harness) goCommand() string {
	h.t.Helper()
	is := h.issue("maint", "Something", "It happens.")
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak go"))
	h.settle()
	for _, r := range h.runs() {
		if r.Subject.Number == is.Number {
			return r.ID
		}
	}
	h.t.Fatal("no run")
	return ""
}

func TestBranchTakesTheFirstMatchingCase(t *testing.T) {
	for _, tc := range []struct {
		answer, arm string
		ran         []string
		skipped     []string
	}{
		{"yes", "bug", []string{"say", "after"}, []string{"tag", "shrug"}},
		{"no", "other", []string{"tag"}, []string{"say", "shrug", "after"}},
		{"maybe", "else", []string{"shrug"}, []string{"say", "tag", "after"}},
	} {
		t.Run(tc.answer, func(t *testing.T) {
			h := newHarness(t)
			h.results["agent.run"] = func(int) string { return fmt.Sprintf(`{"outputs":{"output":{"answer":%q}}}`, tc.answer) }
			h.save(yamlDef(t, branchFlow))
			runID := h.goCommand()
			h.wantRun(runID, StateDone, StateDone)
			h.wantStep(runID, "route", StateDone, tc.arm)
			for _, id := range tc.ran {
				h.wantStep(runID, id, StateDone, "")
			}
			for _, id := range tc.skipped {
				if rows := h.stepRows(runID, id); len(rows) > 0 && rows[0].State != StateSkipped {
					t.Errorf("%s is %s, want skipped or no row", id, rows[0].State)
				}
			}
		})
	}
}

// A branch's arm is stored before any step of it starts, so a change of
// what the condition reads (here: the agent's answer on a retry of the
// run) never moves an unfinished run to another arm.
func TestBranchArmIsKeptOnRetry(t *testing.T) {
	h := newHarness(t)
	h.behave["forge.comment"] = failAction
	h.save(yamlDef(t, branchFlow))
	runID := h.goCommand()
	h.wantRun(runID, StateFailed, "")
	// The branch row is closed like a repeat around a failed step.
	h.wantStep(runID, "route", StateCancelled, "bug")
	h.mu.Lock()
	delete(h.behave, "forge.comment")
	h.results["agent.run"] = func(int) string { return `{"outputs":{"output":{"answer":"no"}}}` }
	h.mu.Unlock()
	h.do(func(e *Engine) error { _, err := e.Retry(h.t.Context(), runID); return err })
	h.settle()
	h.wantRun(runID, StateDone, StateDone)
	h.wantStep(runID, "route", StateDone, "bug")
	if n := h.callCount("forge.add_labels"); n != 0 {
		t.Errorf("the other arm ran %d times", n)
	}
}

// parallelFlow runs two lanes: one with a slow agent, one with a comment,
// then a step after the parallel that reads both.
const parallelFlow = `
name: Parallel
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: go
          on: issue
steps:
  - id: both
    parallel:
      lanes:
        - name: slow
          steps:
            - id: think
              uses: agent.run
              with:
                prompt: Think long.
                output: {answer: string}
        - name: fast
          steps:
            - id: note
              uses: forge.comment
              with:
                body: Started.
                marker: note
  - id: done
    uses: forge.comment
    with:
      body: "Thought: {{ steps.think.output.answer }}, {{ steps.note.url }}"
      marker: done
`

func TestParallelLaneFinishesBesideALongJob(t *testing.T) {
	h := newHarness(t)
	h.save(yamlDef(t, parallelFlow))
	is := h.issue("maint", "Something", "")
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak go"))
	// The engine alone: the agent's job stays live, the other lane moves.
	h.tickEngine(4)
	runID := h.only().ID
	h.wantStep(runID, "note", StateDone, "")
	if rows := h.stepRows(runID, "think"); len(rows) != 1 || rows[0].State != StateRunning {
		t.Fatalf("think: %s", h.describe(runID))
	}
	if rows := h.stepRows(runID, "done"); len(rows) != 0 {
		t.Fatalf("the step after the parallel started early: %s", h.describe(runID))
	}
	h.settle()
	h.wantRun(runID, StateDone, StateDone)
	h.wantStep(runID, "both", StateDone, "")
	h.wantStep(runID, "done", StateDone, "")
	h.wantEffectsOnce()
}

// A lane that fails for good ends the run and cancels the other lane's
// job; a retry runs the failed lane again and keeps what the other did.
func TestParallelLaneFailureCancelAndRetry(t *testing.T) {
	h := newHarness(t)
	h.behave["forge.comment"] = failAction
	h.save(yamlDef(t, parallelFlow))
	is := h.issue("maint", "Something", "")
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak go"))
	h.tickEngine(4)
	runID := h.only().ID
	h.wantRun(runID, StateFailed, "")
	var live int
	if err := h.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM jobs WHERE owner = 'engine' AND state IN ('queued', 'launching', 'running')`).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if live != 0 {
		t.Errorf("%d jobs still live after the lane failed", live)
	}
	h.mu.Lock()
	delete(h.behave, "forge.comment")
	h.mu.Unlock()
	h.do(func(e *Engine) error { _, err := e.Retry(h.t.Context(), runID); return err })
	h.settle()
	h.wantRun(runID, StateDone, StateDone)
	h.wantStep(runID, "done", StateDone, "")
	h.wantEffectsOnce()
}

func TestParallelOnFailureContinue(t *testing.T) {
	h := newHarness(t)
	h.behave["forge.comment"] = func(ctx context.Context, env steps.Env, c *steps.Claim) (steps.Result, error) {
		if env.Step.ID == "note" {
			return failAction(ctx, env, c)
		}
		return steps.Result{Outputs: map[string]any{"url": "u"}}, nil
	}
	h.save(yamlDef(t, strings.Replace(parallelFlow, "                marker: note\n", "                marker: note\n              on_failure: continue\n", 1)))
	runID := h.goCommand()
	h.wantRun(runID, StateDone, StateDone)
	h.wantStep(runID, "note", StateFailed, "")
	h.wantStep(runID, "think", StateDone, "")
}

func TestParallelCancelStopsEveryLane(t *testing.T) {
	h := newHarness(t)
	h.save(yamlDef(t, parallelFlow))
	is := h.issue("maint", "Something", "")
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak go"))
	h.tickEngine(2)
	runID := h.only().ID
	h.do(func(e *Engine) error { _, err := e.Cancel(h.t.Context(), runID, "admin"); return err })
	h.settle()
	h.wantRun(runID, StateCancelled, "")
	var live int
	if err := h.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM jobs WHERE owner = 'engine' AND state IN ('queued', 'launching', 'running')`).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if live != 0 {
		t.Errorf("%d jobs live after the cancel", live)
	}
}

// branchParallelScenario runs a branch inside a lane of a parallel inside
// a repeat, so a crash point lands in every new kind of write.
const nestedFlow = `
name: Nested
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: go
          on: issue
steps:
  - id: loop
    repeat:
      max: 2
      steps:
        - id: lanes
          parallel:
            lanes:
              - name: a
                steps:
                  - id: ask
                    uses: agent.run
                    with:
                      prompt: Which?
                      output: {answer: string}
                  - id: pick
                    branch:
                      cases:
                        - name: first
                          if: {field: steps.ask.output.answer, is: "yes"}
                          steps:
                            - id: one
                              uses: forge.comment
                              with:
                                body: One.
                                marker: one
                      else:
                        - id: two
                          uses: forge.add_labels
                          with:
                            labels: [two]
              - name: b
                steps:
                  - id: tag
                    uses: forge.add_labels
                    with:
                      labels: [b]
`

func nestedScenario(h *harness) string {
	h.results["agent.run"] = func(it int) string {
		if it == 0 {
			return `{"outputs":{"output":{"answer":"yes"}}}`
		}
		return `{"outputs":{"output":{"answer":"no"}}}`
	}
	h.save(yamlDef(h.t, nestedFlow))
	return h.goCommand()
}

func (h *harness) wantNestedDone(runID string) {
	h.t.Helper()
	h.wantRun(runID, StateDone, StateDone)
	arms := map[string]int{}
	for _, s := range h.stepRows(runID, "pick") {
		if s.State == StateDone {
			arms[s.Outcome]++
		}
	}
	if arms["first"] != 1 || arms["else"] != 1 {
		h.t.Errorf("arms %v, want first and else once each: %s", arms, h.describe(runID))
	}
	h.wantEffectsOnce()
}

func TestNestedWithoutCrash(t *testing.T) {
	h := newHarness(t)
	h.wantNestedDone(nestedScenario(h))
}

func TestCrashAtEveryPointNested(t *testing.T) {
	probe := newHarness(t)
	var points []string
	var mu sync.Mutex
	probe.hook = func(p string) { mu.Lock(); points = append(points, p); mu.Unlock() }
	probe.rebuild()
	probe.wantNestedDone(nestedScenario(probe))
	kinds := map[string]bool{}
	for _, p := range points {
		kinds[p] = true
	}
	for _, want := range []string{"db:start-branch", "db:finish-branch", "db:finish-parallel", "db:insert-step"} {
		if !kinds[want] {
			t.Errorf("the scenario never reaches %s", want)
		}
	}
	for i, point := range points {
		t.Run(fmt.Sprintf("%03d %s", i, point), func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			var mu sync.Mutex
			n := 0
			h.hook = func(p string) {
				mu.Lock()
				n++
				hit := n == i+1
				mu.Unlock()
				if hit {
					panic(crash{point: p})
				}
			}
			h.rebuild()
			h.wantNestedDone(nestedScenario(h))
		})
	}
}

// randomFlow builds a random nesting of branches, parallels and repeats
// over actions and agents, from seed.
func randomFlow(seed uint64) string {
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	n := 0
	var b strings.Builder
	b.WriteString("name: Random\ntriggers:\n  - repository:\n      repositories: [fake:oak/app]\n      events: [{command: go, on: issue}]\nsteps:\n")
	var list func(indent string, depth int, inLane bool)
	leaf := func(indent string) {
		n++
		if r.IntN(2) == 0 {
			fmt.Fprintf(&b, "%s- id: s%d\n%s  uses: agent.run\n%s  with:\n%s    prompt: Go.\n", indent, n, indent, indent, indent)
			return
		}
		fmt.Fprintf(&b, "%s- id: s%d\n%s  uses: forge.add_labels\n%s  with:\n%s    labels: [l%d]\n", indent, n, indent, indent, indent, n)
	}
	list = func(indent string, depth int, inLane bool) {
		for range 1 + r.IntN(2) {
			k := r.IntN(5)
			if depth >= 3 {
				k = 0
			}
			n++
			id := n
			switch k {
			case 0, 1:
				leaf(indent)
			case 2:
				fmt.Fprintf(&b, "%s- id: b%d\n%s  branch:\n%s    cases:\n", indent, id, indent, indent)
				fmt.Fprintf(&b, "%s      - name: c%d\n%s        if: {field: item.title, is: \"%s\"}\n%s        steps:\n", indent, id, indent, "never", indent)
				list(indent+"          ", depth+1, inLane)
				fmt.Fprintf(&b, "%s      - name: d%d\n%s        if: {field: event.name, is: comment.created}\n%s        steps:\n", indent, id, indent, indent)
				list(indent+"          ", depth+1, inLane)
				fmt.Fprintf(&b, "%s    else:\n", indent)
				list(indent+"      ", depth+1, inLane)
			case 3:
				if inLane {
					leaf(indent)
					continue
				}
				fmt.Fprintf(&b, "%s- id: p%d\n%s  parallel:\n%s    lanes:\n", indent, id, indent, indent)
				for j := range 2 {
					fmt.Fprintf(&b, "%s      - name: l%d\n%s        steps:\n", indent, j, indent)
					list(indent+"          ", depth+1, true)
				}
			case 4:
				fmt.Fprintf(&b, "%s- id: r%d\n%s  repeat:\n%s    max: 2\n%s    steps:\n", indent, id, indent, indent, indent)
				list(indent+"      ", depth+1, inLane)
			}
		}
	}
	list("  ", 0, false)
	return b.String()
}

// TestRandomNestingReplaysAfterRestarts runs random nested definitions
// once without a crash and once with a crash at a random point, and wants
// the same step rows (path, iteration, state, outcome) both times.
func TestRandomNestingReplaysAfterRestarts(t *testing.T) {
	for seed := range uint64(12) {
		src := randomFlow(seed)
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			shape := func(crashAt int) (string, int) {
				h := newHarness(t)
				var mu sync.Mutex
				n := 0
				h.hook = func(p string) {
					mu.Lock()
					n++
					hit := crashAt > 0 && n == crashAt
					mu.Unlock()
					if hit {
						panic(crash{point: p})
					}
				}
				h.rebuild()
				h.save(yamlDef(t, src))
				runID := h.goCommand()
				h.wantRun(runID, StateDone, StateDone)
				h.wantEffectsOnce()
				var rows []string
				for _, s := range h.steps(runID) {
					rows = append(rows, fmt.Sprintf("%s[%s]=%s/%s", s.Path, s.Iteration, s.State, s.Outcome))
				}
				mu.Lock()
				defer mu.Unlock()
				slices.Sort(rows)
				return strings.Join(rows, "\n"), n
			}
			want, points := shape(0)
			r := rand.New(rand.NewPCG(seed, 1))
			for range 3 {
				at := 1 + r.IntN(max(points, 1))
				if got, _ := shape(at); got != want {
					t.Fatalf("crash at point %d of %d changed the rows\nsource:\n%s\ngot:\n%s\nwant:\n%s", at, points, src, got, want)
				}
			}
		})
	}
}
