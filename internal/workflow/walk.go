package workflow

import "fmt"

// StepList is one list of steps with its path in the definition, such as
// steps, finally or steps[2].repeat.steps. A step's path is the list's path
// followed by [index].
type StepList struct {
	Path  string
	Steps []Step
}

// Lists returns the definition's top-level step lists: steps, then finally.
func (d *Definition) Lists() []StepList {
	return []StepList{{Path: "steps", Steps: d.Steps}, {Path: "finally", Steps: d.Finally}}
}

// Children returns the step lists s holds directly, s being at path, in
// document order: a repeat's steps, a branch's arms (each case, then
// else), a parallel's lanes, nothing for any other step. Every walk
// over a definition learns what a step holds here, so a new kind of
// container only has to be added in this one place.
func (s *Step) Children(path string) []StepList {
	switch {
	case s.Repeat != nil:
		return []StepList{{Path: path + ".repeat.steps", Steps: s.Repeat.Steps}}
	case s.Branch != nil:
		out := make([]StepList, 0, len(s.Branch.Cases)+1)
		for j, c := range s.Branch.Cases {
			out = append(out, StepList{Path: fmt.Sprintf("%s.branch.cases[%d].steps", path, j), Steps: c.Steps})
		}
		return append(out, StepList{Path: path + ".branch.else", Steps: s.Branch.Else})
	case s.Parallel != nil:
		out := make([]StepList, 0, len(s.Parallel.Lanes))
		for j, l := range s.Parallel.Lanes {
			out = append(out, StepList{Path: fmt.Sprintf("%s.parallel.lanes[%d].steps", path, j), Steps: l.Steps})
		}
		return out
	}
	return nil
}

// Arm is the name of the branch arm or parallel lane that list path p of
// the step at path is, as Children names them: a case's name, OutcomeElse,
// or a lane's name; "" when p is none of its arms.
func (s *Step) Arm(path, p string) string {
	switch {
	case s.Branch != nil:
		for j, c := range s.Branch.Cases {
			if p == fmt.Sprintf("%s.branch.cases[%d].steps", path, j) {
				return c.Name
			}
		}
		if p == path+".branch.else" {
			return OutcomeElse
		}
	case s.Parallel != nil:
		for j, l := range s.Parallel.Lanes {
			if p == fmt.Sprintf("%s.parallel.lanes[%d].steps", path, j) {
				return l.Name
			}
		}
	}
	return ""
}

// Visit tells a walk where to go after a step.
type Visit int

// Visits.
const (
	// Continue goes into the step's children, then on to the next step.
	Continue Visit = iota
	// SkipChildren goes on to the next step without the step's children.
	SkipChildren
	// Stop ends the walk.
	Stop
)

// WalkList calls fn for every step of l and every step nested in them,
// depth first in document order, with the step's path; the steps are the
// list's own, so fn may change them. It reports false when fn stopped the
// walk.
func WalkList(l StepList, fn func(s *Step, path string) Visit) bool {
	for i := range l.Steps {
		s := &l.Steps[i]
		p := fmt.Sprintf("%s[%d]", l.Path, i)
		switch fn(s, p) {
		case Stop:
			return false
		case SkipChildren:
			continue
		case Continue:
		}
		for _, c := range s.Children(p) {
			if !WalkList(c, fn) {
				return false
			}
		}
	}
	return true
}

// Walk is WalkList over the definition's steps, then its finally steps.
func (d *Definition) Walk(fn func(s *Step, path string) Visit) {
	for _, l := range d.Lists() {
		if !WalkList(l, fn) {
			return
		}
	}
}

// StepAt returns the step at path, such as steps[2].repeat.steps[0] or
// finally[1], nil when there is none or d is nil.
func (d *Definition) StepAt(path string) *Step {
	if d == nil {
		return nil
	}
	var found *Step
	d.Walk(func(s *Step, p string) Visit {
		switch {
		case p == path:
			found = s
			return Stop
		case len(path) > len(p) && path[:len(p)] == p && path[len(p)] == '.':
			return Continue
		}
		return SkipChildren
	})
	return found
}

// StepByID returns the step with the given id, wherever it is (main steps,
// repeats, finally). Validate makes ids unique across the definition.
func (d *Definition) StepByID(id string) *Step {
	var found *Step
	d.Walk(func(s *Step, _ string) Visit {
		if s.ID == id {
			found = s
			return Stop
		}
		return Continue
	})
	return found
}
