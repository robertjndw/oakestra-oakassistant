package workflow

import (
	"slices"
	"strings"
)

// Flow is what one run of a definition reads and writes. Run is the
// listened repository the run is on; Reads holds it (the run's item and
// event come from there) and what the steps read, Writes what they write.
// A step without a repository input acts on Run. A run without an item has
// Run "" and reads and writes only what its steps name; a step there that
// names no repository (an agent without a workspace) reads and writes none.
type Flow struct {
	Run    string
	Reads  []string
	Writes []string
}

// Repositories lists one Flow per repository d listens to (the union over
// its repository triggers), for the checks
// that need outside data (a private repository feeding a public one, a
// repository that does not exist). Content only flows within one run, so
// two listened repositories never feed each other unless a step names one
// of them. A step type that neither reads nor writes adds nothing. The
// lists are sorted and without duplicates. A step the settings switched
// off neither reads nor writes. Call it on an expanded definition that
// passed Validate: repository inputs are literals then.
func Repositories(d *Definition, c *Catalog) []Flow {
	add := func(list *[]string, r string) {
		if !slices.ContainsFunc(*list, func(x string) bool { return strings.EqualFold(x, r) }) {
			*list = append(*list, r)
		}
	}
	var out []Flow
	runs := d.ListenedRepositories()
	if IsItemLess(d, c) {
		runs = []string{""}
	}
	for _, run := range runs {
		f := Flow{Run: run, Reads: []string{}, Writes: []string{}}
		if run != "" {
			add(&f.Reads, run)
		}
		d.Walk(func(s *Step, _ string) Visit {
			st, ok := c.Step(s.Uses)
			if !ok || (!st.Reads && !st.Writes) || s.SwitchedOff() {
				return Continue
			}
			target := run
			for _, in := range st.Inputs {
				if r, ok := s.With[in.Name].(string); ok && in.Type == TypeRepository {
					target = r
				}
			}
			if target == "" {
				return Continue
			}
			if st.Reads {
				add(&f.Reads, target)
			}
			if st.Writes {
				add(&f.Writes, target)
			}
			return Continue
		})
		slices.Sort(f.Reads)
		slices.Sort(f.Writes)
		out = append(out, f)
	}
	return out
}

// ListensTo reports whether a repository trigger of d starts runs on event,
// such as issue.assigned_to_assistant, of which only one enabled workflow
// per repository may listen.
func (d *Definition) ListensTo(event string) bool {
	return slices.ContainsFunc(d.Listeners(), func(l Listener) bool { return l.Match.Event == event })
}
