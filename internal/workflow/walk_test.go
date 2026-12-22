package workflow

import (
	"strconv"
	"testing"
)

func TestStepAt(t *testing.T) {
	tp, _ := LookupTemplate("fix-with-approval")
	d, err := tp.Definition()
	if err != nil {
		t.Fatal(err)
	}
	// Every step is found again under the path the engine stores for it.
	waits := 0
	var walk func(prefix, list string, steps []Step)
	walk = func(prefix, list string, steps []Step) {
		for i := range steps {
			p := prefix + list + "[" + strconv.Itoa(i) + "]"
			if got := d.StepAt(p); got != &steps[i] {
				t.Errorf("StepAt(%s) = %p, want %p", p, got, &steps[i])
			}
			if steps[i].Wait != nil {
				waits++
			}
			if steps[i].Repeat != nil {
				walk(p+".repeat.", "steps", steps[i].Repeat.Steps)
			}
		}
	}
	walk("", "steps", d.Steps)
	walk("", "finally", d.Finally)
	if waits == 0 {
		t.Fatal("the fix template has no wait")
	}
	for _, p := range []string{"steps[99]", "finally[99]", "nonsense", "steps[0].other", "steps[0].repeat.finally[0]"} {
		if st := d.StepAt(p); st != nil {
			t.Errorf("StepAt(%s) = %+v, want nil", p, st)
		}
	}
	if (*Definition)(nil).StepAt("steps[0]") != nil {
		t.Error("StepAt of no definition")
	}
}

func TestWalk(t *testing.T) {
	tp, _ := LookupTemplate("fix-with-approval")
	d, err := tp.Definition()
	if err != nil {
		t.Fatal(err)
	}
	// Walk visits every step once, in document order: a step comes before
	// the steps it holds and after the steps of every earlier sibling.
	var paths []string
	d.Walk(func(s *Step, p string) Visit {
		if d.StepAt(p) != s {
			t.Errorf("%s is not where Walk says", p)
		}
		paths = append(paths, p)
		return Continue
	})
	want := 0
	var count func([]Step)
	count = func(l []Step) {
		for i := range l {
			want++
			if l[i].Repeat != nil {
				count(l[i].Repeat.Steps)
			}
		}
	}
	count(d.Steps)
	count(d.Finally)
	if len(paths) != want || want == 0 {
		t.Fatalf("walked %d steps, want %d", len(paths), want)
	}
	for i := 1; i < len(paths); i++ {
		if paths[i] == paths[i-1] {
			t.Errorf("%s visited twice", paths[i])
		}
	}
	// SkipChildren leaves out what a step holds, Stop ends the walk.
	var top []string
	d.Walk(func(_ *Step, p string) Visit {
		top = append(top, p)
		return SkipChildren
	})
	if len(top) != len(d.Steps)+len(d.Finally) {
		t.Errorf("SkipChildren walked %v", top)
	}
	n := 0
	d.Walk(func(*Step, string) Visit {
		n++
		return Stop
	})
	if n != 1 {
		t.Errorf("Stop walked %d steps", n)
	}
	if id := d.StepByID(d.Steps[0].ID); d.Steps[0].ID != "" && id != &d.Steps[0] {
		t.Errorf("StepByID = %p, want %p", id, &d.Steps[0])
	}
}
