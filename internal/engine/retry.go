package engine

import (
	"slices"
	"strconv"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// resetProducers adds to reset the finished agent steps whose change set was
// released when the run ended and is needed again: a step that uses it runs
// again, or never got to run. An agent step whose change set was used stays
// done even when another step names it too: a new one would differ from what
// the pull request holds. The containers around a step reset here are reset
// with it, or the walk would pass them by.
func resetProducers(st *state, held, reset map[string]bool) {
	for again := true; again; {
		again = false
		for i := range st.list {
			p := &st.list[i]
			if reset[p.ID] || p.State != StateDone || p.JobID == "" || held[p.JobID] || strings.HasPrefix(p.Path, "finally") ||
				!hasChangesOf(p.Outputs, p.JobID) || used(st, p, reset) || !neededAgain(st, p, reset) {
				continue
			}
			reset[p.ID], again = true, true
			for _, r := range st.list {
				if container(r.Kind) && terminal(r.State) && strings.HasPrefix(p.Path, r.Path+".") && within(p.Iteration, r.Iteration) {
					reset[r.ID] = true
				}
			}
		}
	}
}

// used reports whether a finished step that stays finished took the change
// set of the agent row p.
func used(st *state, p *stepRow, reset map[string]bool) bool {
	return slices.ContainsFunc(st.list, func(r stepRow) bool {
		return r.State == StateDone && !reset[r.ID] && hasChangesOf(decodeMap(string(r.Inputs)), p.JobID)
	})
}

// neededAgain reports whether a step that uses the change set of the agent
// row p runs once the rows in reset do. A step that has started names it in
// its stored inputs; one that has not has no row, so the definition's
// references tell.
func neededAgain(st *state, p *stepRow, reset map[string]bool) bool {
	for _, r := range st.list {
		if reset[r.ID] && hasChangesOf(decodeMap(string(r.Inputs)), p.JobID) {
			return true
		}
	}
	needed := false
	eachStep(st.def, func(s *workflow.Step, path string) {
		// Change sets of the main steps are released before finally runs.
		if needed || strings.HasPrefix(path, "finally") {
			return
		}
		for _, v := range s.With {
			for _, ref := range workflow.References(v) {
				for name, out := range p.Outputs {
					if !hasChangesOf(map[string]any{name: out}, p.JobID) {
						continue
					}
					switch ref {
					case "steps." + p.StepID + "." + name:
						needed = needed || readLater(st, p, path, reset)
					case "loop.previous." + p.StepID + "." + name:
						needed = needed || readNextRound(st, p, path, reset)
					}
				}
			}
		}
	})
	return needed
}

// readLater reports whether the step at path can still run and reads
// steps.<id> of row p when it does.
func readLater(st *state, p *stepRow, path string, reset map[string]bool) bool {
	own, theirs := repeatsAround(p.Path), repeatsAround(path)
	shared := 0
	for shared < min(len(own), len(theirs)) && own[shared] == theirs[shared] {
		shared++
	}
	round := outerRounds(p.Iteration, shared)
	return !madeLater(st, p, round) && canRun(st, path, round, reset)
}

// readNextRound is readLater for loop.previous.<id>: the step reads p from
// the round after p's, in the innermost repeat around the step.
func readNextRound(st *state, p *stepRow, path string, reset map[string]bool) bool {
	repeats := repeatsAround(path)
	n := len(repeats)
	if n == 0 || !strings.HasPrefix(p.Path, repeats[n-1]+".") {
		return false
	}
	round := outerRounds(p.Iteration, n)
	next := roundAt(round, n-1) + 1
	if s := st.def.StepAt(repeats[n-1]); s == nil || next >= s.Repeat.Max {
		return false
	}
	return !madeLater(st, p, round) && canRun(st, path, joinIter(outerRounds(round, n-1), next), reset)
}

// madeLater reports whether p's step has a later row within round: what
// reads the step from outside its repeat reads the last one.
func madeLater(st *state, p *stepRow, round string) bool {
	return slices.ContainsFunc(st.list, func(r stepRow) bool {
		return r.Path == p.Path && within(r.Iteration, round) && iterationLess(p.Iteration, r.Iteration)
	})
}

// canRun reports whether the step at path can still run within round once
// the rows in reset do. A repeat inside it with rounds left can still reach the
// step. Its until may end it first, but then the retry only cost a job, while
// a missing change set would fail the run.
func canRun(st *state, path, round string, reset map[string]bool) bool {
	// Done stays done: a finished container is in reset only to let the walk
	// reach an agent step inside it.
	closed := func(r *stepRow) bool { return terminal(r.State) && (r.State == StateDone || !reset[r.ID]) }
	for depth, at := range repeatsAround(path) {
		if depth < rounds(round) {
			continue
		}
		row := st.rows[rowKey{at, round}]
		if row == nil || closed(row) {
			break
		}
		newest := -1
		for _, r := range st.list {
			if strings.HasPrefix(r.Path, at+".") && within(r.Iteration, round) {
				newest = max(newest, roundAt(r.Iteration, depth))
			}
		}
		if s := st.def.StepAt(at); newest < 0 || s != nil && newest+1 < s.Repeat.Max {
			return true
		}
		round = joinIter(round, newest)
	}
	if row := st.rows[rowKey{path, round}]; row != nil {
		return reset[row.ID]
	}
	return !untaken(st, path, round) && !slices.ContainsFunc(st.list, func(r stepRow) bool {
		return container(r.Kind) && closed(&r) && strings.HasPrefix(path, r.Path+".") && within(round, r.Iteration)
	})
}

// repeatsAround are the paths of the repeats around the step at path,
// outermost first: one for each number in the step's iteration.
func repeatsAround(path string) []string {
	const inside = ".repeat.steps["
	var out []string
	for at := 0; ; {
		i := strings.Index(path[at:], inside)
		if i < 0 {
			return out
		}
		out = append(out, path[:at+i])
		at += i + len(inside)
	}
}

// rounds is how many repeats iteration iter is in.
func rounds(iter string) int {
	if iter == "" {
		return 0
	}
	return strings.Count(iter, ".") + 1
}

// outerRounds is iter in its n outermost repeats only.
func outerRounds(iter string, n int) string {
	return strings.Join(strings.Split(iter, ".")[:min(n, rounds(iter))], ".")
}

// roundAt is the round iter is at in the repeat with depth others around it.
func roundAt(iter string, depth int) int {
	parts := strings.Split(iter, ".")
	if depth >= len(parts) {
		return -1
	}
	n, err := strconv.Atoi(parts[depth])
	if err != nil {
		return -1
	}
	return n
}
