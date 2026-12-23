package workflow

import (
	"cmp"
	"fmt"
	"slices"
)

const getItemStep = "forge.get_item"

// changingFields are the fields of item that change while a run waits.
var changingFields = []string{"item.state", "item.labels", "item.draft", "item.merged", "item.assignees"}

// Warnings returns likely mistakes in d, each as "path: sentence": a comment
// command that works only once per item, and a check after a wait or delay on
// a field of item that may have changed since the run started. d must be
// expanded and valid.
func Warnings(d *Definition, c *Catalog) []string {
	var out []string
	for _, l := range d.Listeners() {
		// Once per head is not the default, so someone chose it.
		if l.Match.Command != "" && cmp.Or(l.Match.OncePer, d.OncePer) == OncePerItem {
			out = append(out, fmt.Sprintf("%s: the command %s runs only once per issue or pull request; set once_per: event to run it every time someone writes it.",
				l.Path, l.Match.Command))
		}
	}

	v := &validator{c: c, d: d, ids: map[string]*stepInfo{}, infos: map[*Step]*stepInfo{}}
	v.index()
	var pauses []*stepInfo
	for _, si := range v.infos {
		if si.step.Wait != nil || si.step.Delay != nil {
			pauses = append(pauses, si)
		}
	}
	hint := "To stop when it is closed, list issue.closed or pull.closed under cancel_on."
	if _, ok := c.Step(getItemStep); ok {
		hint = "Read the item again with " + getItemStep + " and check its output; to stop when it is closed, list issue.closed or pull.closed under cancel_on."
	}
	check := func(cond *Condition, path string, si *stepInfo) {
		// A repeat's until runs after its steps, so a pause inside counts.
		paused := slices.ContainsFunc(pauses, func(p *stepInfo) bool {
			sameRepeat := p.inside(si) || slices.ContainsFunc(si.ancestors, p.inside)
			return (p.order < si.order || sameRepeat) && siblingArm(si.arms, p.arms) == nil
		})
		if !paused {
			return
		}
		eachField(cond, path, func(field, at string) {
			if slices.Contains(changingFields, field) {
				out = append(out, fmt.Sprintf("%s: %s is as it was when the run started and may have changed during the wait or delay. %s", at, field, hint))
			}
		})
	}
	d.Walk(func(s *Step, path string) Visit {
		si := v.infos[s]
		check(s.If, path+".if", si)
		if s.Repeat != nil {
			check(s.Repeat.Until, path+".repeat.until", si)
		}
		if s.Branch != nil {
			for j := range s.Branch.Cases {
				check(s.Branch.Cases[j].If, fmt.Sprintf("%s.branch.cases[%d].if", path, j), si)
			}
		}
		return Continue
	})
	return out
}

// eachField calls fn for every field check in c with the check's path.
func eachField(c *Condition, path string, fn func(field, at string)) {
	if c == nil {
		return
	}
	for i := range c.All {
		eachField(&c.All[i], fmt.Sprintf("%s.all[%d]", path, i), fn)
	}
	for i := range c.Any {
		eachField(&c.Any[i], fmt.Sprintf("%s.any[%d]", path, i), fn)
	}
	eachField(c.Not, path+".not", fn)
	if c.Field != "" {
		fn(c.Field, path+".field")
	}
}
