package workflow

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Expand returns d as it runs: every reference to a setting replaced by
// the setting's value, every condition the settings decide decided. It is
// the only place settings are read, and it runs before anything else
// looks at a definition (Validate checks the expanded definition, the
// engine only ever runs one), so every rule that demands a literal holds
// for a value that came from a setting exactly as for one written in
// place, and nothing a run sees can reach a setting.
//
//   - A value that is exactly {{ settings.<name> }} becomes the setting's
//     value with its type; a reference inside longer text becomes text. A
//     list setting that is an entry of a list is spliced into it.
//   - A setting's value is put in place once and never read again, and it
//     may only hold {{ where an input takes its text as written (the review
//     layouts, whose placeholders look like templates): anywhere else it
//     would be read as one.
//   - A check of field settings.<name> is decided. A step whose if the
//     settings make false is switched off (Step.SwitchedOff): it shows as
//     skipped, and its inputs are not checked. A matcher's if may only look
//     at settings, and a matcher whose if is false is left out, with a case
//     that has no matcher left.
//
// d itself is not changed; the result shares nothing with it.
func Expand(d *Definition, c *Catalog) (*Definition, error) {
	x, _, ps := expand(d, c)
	if len(ps) > 0 {
		return nil, ps
	}
	return x, nil
}

// UnusedSettings lists the settings nothing in d refers to, in order.
func UnusedSettings(d *Definition, c *Catalog) []string {
	var ps Problems
	checkSettings(d.Settings, &ps)
	if len(ps) > 0 {
		return nil
	}
	x := &expander{c: c, ss: d.Settings, pm: newPathMap(), used: map[string]bool{}}
	x.definition(cloneDefinition(d))
	var out []string
	for _, s := range d.Settings {
		if !x.used[s.Name] {
			out = append(out, s.Name)
		}
	}
	return out
}

// expand is Expand with the map from paths of the expanded definition to
// the paths the author wrote, which Validate needs to point its problems
// at the written definition.
func expand(d *Definition, c *Catalog) (*Definition, *pathMap, Problems) {
	pm := newPathMap()
	var ps Problems
	checkSettings(d.Settings, &ps)
	if len(ps) > 0 {
		return nil, pm, ps
	}
	x := &expander{c: c, ss: d.Settings, pm: pm, used: map[string]bool{}}
	out := cloneDefinition(d)
	x.definition(out)
	return out, pm, x.ps
}

// pathMap relates the expanded definition to the written one. Steps are
// never removed, so their paths are the same in both; what moves is the
// entries of lists that a setting was spliced into, matchers left out and
// conditions decided.
type pathMap struct {
	// index maps the expanded path of a list whose entries moved to the
	// written index of each of its entries.
	index map[string][]int
	// subs maps the expanded path of a value a setting gave to the
	// setting's own path, such as settings.labels.value[1].
	subs map[string]string
}

func newPathMap() *pathMap {
	return &pathMap{index: map[string][]int{}, subs: map[string]string{}}
}

// translate turns a problem about the expanded definition into one about
// the written definition: a problem with a value a setting gave points at
// the setting and says where it is used.
func (pm *pathMap) translate(p Problem) Problem {
	best := ""
	for s := range pm.subs {
		if len(s) > len(best) && (p.Path == s || strings.HasPrefix(p.Path, s+".") || strings.HasPrefix(p.Path, s+"[")) {
			best = s
		}
	}
	if best != "" {
		return Problem{Path: pm.subs[best] + p.Path[len(best):],
			Message: strings.TrimSuffix(p.Message, " ") + " (The setting is used at " + pm.written(best) + ".)"}
	}
	return Problem{Path: pm.written(p.Path), Message: p.Message}
}

// written renames each index of an expanded path to the written one.
func (pm *pathMap) written(p string) string {
	var exp, out strings.Builder
	for i := 0; i < len(p); i++ {
		if p[i] != '[' {
			exp.WriteByte(p[i])
			out.WriteByte(p[i])
			continue
		}
		j := strings.IndexByte(p[i:], ']')
		n, err := strconv.Atoi(p[i+1 : max(i+1, i+j)])
		if j < 0 || err != nil {
			exp.WriteString(p[i:])
			out.WriteString(p[i:])
			break
		}
		written := n
		if idx, ok := pm.index[exp.String()]; ok && n < len(idx) {
			written = idx[n]
		}
		fmt.Fprintf(&exp, "[%d]", n)
		fmt.Fprintf(&out, "[%d]", written)
		i += j
	}
	return out.String()
}

type expander struct {
	c    *Catalog
	ss   Settings
	pm   *pathMap
	ps   Problems
	used map[string]bool
}

func (x *expander) definition(d *Definition) {
	d.Triggers = x.triggers(d.Triggers)
	d.CancelOn = x.cases(d.CancelOn, "cancel_on", "cancel_on")
	if d.If != nil {
		d.If = settled(x.cond(d.If, "if", "if", false))
	}
	x.steps(d.Steps, "steps")
	x.steps(d.Finally, "finally")
}

// settled is the condition to keep: none when it holds whatever the run
// holds, a constant false when it never does.
func settled(c *Condition, known, val bool) *Condition {
	switch {
	case !known:
		return c
	case val:
		return nil
	}
	return &Condition{Const: new(false)}
}

func (x *expander) steps(list []Step, base string) {
	for i := range list {
		s := &list[i]
		p := fmt.Sprintf("%s[%d]", base, i)
		if s.If != nil {
			s.If = settled(x.cond(s.If, p+".if", p+".if", false))
		}
		if s.Uses != "" && s.With != nil {
			st, _ := x.c.Step(s.Uses)
			for _, k := range sortedKeys(s.With) {
				verbatim := false
				if in, ok := st.Input(k); ok {
					verbatim = in.Verbatim
				}
				s.With[k] = x.value(s.With[k], p+".with."+k, p+".with."+k, verbatim)
			}
		}
		if w := s.Wait; w != nil {
			w.For = x.cases(w.For, p+".wait.for", p+".wait.for")
			if w.TimeoutTemplate != "" {
				x.timeout(w, p+".wait.timeout")
			}
		}
		if r := s.Repeat; r != nil {
			if r.Until != nil {
				c, known, val := x.cond(r.Until, p+".repeat.until", p+".repeat.until", false)
				if known {
					c = &Condition{Const: new(val)}
				}
				r.Until = c
			}
			r.CancelOn = x.cases(r.CancelOn, p+".repeat.cancel_on", p+".repeat.cancel_on")
		}
		if b := s.Branch; b != nil {
			for j := range b.Cases {
				if c := b.Cases[j].If; c != nil {
					cp := fmt.Sprintf("%s.branch.cases[%d].if", p, j)
					// A case settled by the settings keeps its place as a
					// constant: the first case that holds wins, so dropping
					// it would change which arm a run takes.
					c, known, val := x.cond(c, cp, cp, false)
					if known {
						c = &Condition{Const: new(val)}
					}
					b.Cases[j].If = c
				}
			}
		}
		if e := s.End; e != nil && e.Reason != "" {
			if r, ok := x.str(e.Reason, p+".end.reason", p+".end.reason", false).(string); ok {
				e.Reason = r
			} else {
				x.ps.add(p+".end.reason", "The reason is text, so a setting placed in it must be text too.")
			}
		}
		for _, l := range s.Children(p) {
			x.steps(l.Steps, l.Path)
		}
	}
}

func (x *expander) timeout(w *Wait, p string) {
	r := x.str(w.TimeoutTemplate, p, p, false)
	s, ok := r.(string)
	switch {
	case !ok:
		x.ps.add(p, "A timeout is text such as 14d; write it as \"{{ settings.days }}d\" when the setting is a number of days.")
	case strings.Contains(s, "{{"):
		x.ps.add(p, "A timeout can only be built from settings: it is configuration, never something a run reads.")
	default:
		t, err := ParseDuration(s)
		if err != nil {
			x.ps.add(p, "%s", sentence(err.Error()))
		}
		w.Timeout = t
	}
	w.TimeoutTemplate = ""
}

// matchers expands a list of matchers, leaving out those whose if the
// settings make false.
// triggers expands the triggers. An event trigger whose if is false is left
// out, like any matcher; a repository trigger keeps its place and is
// switched off (Trigger.Off), so the indexes stored for repository
// triggers (where each listens) mean the same in the written and the
// expanded definition. Repository references are never templates.
func (x *expander) triggers(ts []Trigger) []Trigger {
	out := []Trigger{}
	var idx []int
	dropped := false
	for i := range ts {
		t := ts[i]
		op, ep := fmt.Sprintf("triggers[%d]", i), fmt.Sprintf("triggers[%d]", len(out))
		if t.Repository == nil {
			ms := x.matchers([]Match{t.Match}, "triggers", "triggers", i, len(out))
			if len(ms) == 0 {
				dropped = true
				continue
			}
			t.Match = ms[0]
			out = append(out, t)
			idx = append(idx, i)
			continue
		}
		if t.If != nil {
			_, known, val := x.cond(t.If, op+".if", ep+".if", true)
			t.If = nil
			if known && !val {
				t.Off = true
			}
		}
		written := len(t.Repository.Events)
		t.Repository.Events = x.matchers(t.Repository.Events, op+".repository.events", ep+".repository.events", 0, 0)
		if t.Repository.Events == nil {
			t.Repository.Events = []Match{}
		}
		if written > 0 && len(t.Repository.Events) == 0 {
			t.Off = true
		}
		out = append(out, t)
		idx = append(idx, i)
	}
	if dropped {
		x.pm.index["triggers"] = idx
	}
	return out
}

// matchers expands a list of matchers, leaving out those whose if is
// false. first and firstOut are the written and expanded index of ms[0]
// in its list, for a list expanded one entry at a time (the triggers).
func (x *expander) matchers(ms []Match, op, ep string, first, firstOut int) []Match {
	var out []Match
	var idx []int
	dropped := false
	for i := range ms {
		m := ms[i]
		mop, mep := fmt.Sprintf("%s[%d]", op, first+i), fmt.Sprintf("%s[%d]", ep, firstOut+len(out))
		if m.If != nil {
			_, known, val := x.cond(m.If, mop+".if", mep+".if", true)
			if known && !val {
				dropped = true
				continue
			}
			m.If = nil
		}
		if m.Command != "" {
			if s, ok := x.str(m.Command, mop+".command", mep+".command", false).(string); ok {
				m.Command = s
			} else {
				x.ps.add(mop+".command", "A command is a name, so a setting placed here must be text.")
			}
		}
		if m.From != nil {
			m.From = x.logins(m.From, mop+".from", mep+".from")
		}
		if m.With != nil {
			et, _ := x.c.Event(m.Event)
			for _, k := range sortedKeys(m.With) {
				verbatim := false
				if in, ok := et.Input(k); ok {
					verbatim = in.Verbatim
				}
				m.With[k] = x.value(m.With[k], mop+".with."+k, mep+".with."+k, verbatim)
			}
		}
		out = append(out, m)
		idx = append(idx, i)
	}
	// The triggers keep their own index map (triggers above).
	if dropped && op != "triggers" {
		x.pm.index[ep] = idx
	}
	return out
}

func (x *expander) logins(from []string, op, ep string) []string {
	in := make([]any, len(from))
	for i, s := range from {
		in[i] = s
	}
	l, _ := x.list(in, op, ep, false).([]any)
	out := make([]string, 0, len(l))
	for i, v := range l {
		s, ok := v.(string)
		if !ok {
			x.ps.add(fmt.Sprintf("%s[%d]", op, i), "from lists logins, so a setting placed here must be logins or text.")
			continue
		}
		out = append(out, s)
	}
	return out
}

func (x *expander) cases(cs Cases, op, ep string) Cases {
	if cs == nil {
		return nil
	}
	out := Cases{}
	for _, name := range sortedCaseNames(cs) {
		ms := x.matchers(cs[name], op+"."+name, ep+"."+name, 0, 0)
		if len(ms) == 0 && len(cs[name]) > 0 {
			continue
		}
		if ms == nil {
			ms = []Match{}
		}
		out[name] = ms
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// settingRef returns the setting a template path names; ok is false for
// paths that are not about settings.
func (x *expander) settingRef(path, op string) (*Setting, bool) {
	name, found := strings.CutPrefix(path, "settings.")
	if path == "settings" {
		x.ps.add(op, "Name the setting: settings.<name>. %s", x.ss.names())
		return nil, true
	}
	if !found {
		return nil, false
	}
	if strings.Contains(name, ".") {
		x.ps.add(op, "settings.%s: a setting is one value, which cannot be looked into.", name)
		return nil, true
	}
	s, ok := x.ss.Lookup(name)
	if !ok {
		names := make([]string, len(x.ss))
		for i, s := range x.ss {
			names[i] = s.Name
		}
		x.ps.add(op, "No setting is named %s.%s %s", clip(name, 60), didYouMean(name, names), x.ss.names())
		return nil, true
	}
	x.used[name] = true
	return s, true
}

// placeable reports whether s's value may be put where op is; a value
// holding {{ only may where it is taken as written.
func (x *expander) placeable(s *Setting, op string, verbatim bool) bool {
	if verbatim || !hasTemplate(s.Value) {
		return true
	}
	x.ps.add("settings."+s.Name+".value", "The value holds {{, which %s would read as a template. Only an input that takes its text as written, such as review.post's comment_template, may get it.", op)
	return false
}

func (x *expander) value(v any, op, ep string, verbatim bool) any {
	switch t := v.(type) {
	case string:
		return x.str(t, op, ep, verbatim)
	case []any:
		return x.list(t, op, ep, verbatim)
	case map[string]any:
		out := make(map[string]any, len(t))
		for _, k := range slices.Sorted(maps.Keys(t)) {
			out[k] = x.value(t[k], op+"."+k, ep+"."+k, verbatim)
		}
		return out
	}
	return v
}

// list expands the entries of l, splicing in a list setting that is one
// of them.
func (x *expander) list(l []any, op, ep string, verbatim bool) any {
	out := make([]any, 0, len(l))
	idx := make([]int, 0, len(l))
	spliced := false
	for i, e := range l {
		eop := fmt.Sprintf("%s[%d]", op, i)
		if p, ok := ExactReference(e); ok {
			if s, isSetting := x.settingRef(p, eop); isSetting {
				if s == nil {
					out, idx = append(out, e), append(idx, i)
					continue
				}
				if entries, isList := s.Value.([]any); isList {
					if x.placeable(s, eop, verbatim) {
						for k, v := range entries {
							x.pm.subs[fmt.Sprintf("%s[%d]", ep, len(out))] = fmt.Sprintf("settings.%s.value[%d]", s.Name, k)
							out, idx = append(out, v), append(idx, i)
						}
					}
					spliced = true
					continue
				}
			}
		}
		out = append(out, x.value(e, eop, fmt.Sprintf("%s[%d]", ep, len(out)), verbatim))
		idx = append(idx, i)
	}
	if spliced {
		x.pm.index[ep] = idx
	}
	return out
}

// str expands the settings in one string: an exact reference becomes the
// value, references inside text become text. Other templates are left as
// they are, for the run to fill.
func (x *expander) str(s, op, ep string, verbatim bool) any {
	parts, err := parseTemplate(s)
	if err != nil {
		return s // Validate names what is wrong with it
	}
	if p, ok := exactPath(parts); ok {
		st, isSetting := x.settingRef(p, op)
		if !isSetting || st == nil || !x.placeable(st, op, verbatim) {
			return s
		}
		x.pm.subs[ep] = "settings." + st.Name + ".value"
		return clone(st.Value)
	}
	if verbatim {
		// Only an exact reference fills an input taken as written: its own
		// placeholders look like templates and are not ours to read.
		return s
	}
	var b strings.Builder
	changed, others := false, 0
	for _, pt := range parts {
		if pt.path == "" {
			b.WriteString(pt.text)
			continue
		}
		st, isSetting := x.settingRef(pt.path, op)
		if !isSetting || st == nil {
			if !isSetting {
				others++
			}
			b.WriteString("{{ " + pt.path + " }}")
			continue
		}
		if !x.placeable(st, op, false) {
			b.WriteString("{{ " + pt.path + " }}")
			continue
		}
		t, err := text(st.Value)
		if err != nil {
			x.ps.add(op, "settings.%s is %s, which cannot be placed inside text.", st.Name, st.Type)
			b.WriteString("{{ " + pt.path + " }}")
			continue
		}
		b.WriteString(t)
		changed = true
	}
	if !changed {
		return s
	}
	out := b.String()
	// A value must stay a value: braces in it could join the text around it
	// into a template the author never wrote.
	if again, err := parseTemplate(out); err != nil || countPaths(again) != others {
		x.ps.add(op, "A setting placed here would join the text around it into a template; change the setting or the text.")
		return s
	}
	return out
}

func countPaths(parts []part) int {
	n := 0
	for _, p := range parts {
		if p.path != "" {
			n++
		}
	}
	return n
}

// cond decides every check of a setting in c. known reports that the
// settings decide the whole condition, val its value; otherwise the
// returned condition is what is left to decide at run time. With
// onlySettings (a matcher's if) anything but a setting is a problem.
func (x *expander) cond(c *Condition, op, ep string, onlySettings bool) (out *Condition, known, val bool) {
	switch {
	case c.Const != nil:
		return c, true, *c.Const
	case c.Ask != "":
		if onlySettings {
			x.ps.add(op+".ask", "A matcher's if may only look at settings: it decides whether the matcher exists at all.")
		}
		return c, false, false
	case c.Not != nil:
		n, k, v := x.cond(c.Not, op+".not", ep+".not", onlySettings)
		if k {
			return nil, true, !v
		}
		c.Not = n
		return c, false, false
	case c.All != nil || c.Any != nil:
		return x.combination(c, op, ep, onlySettings)
	}
	x.condValues(c, op, ep)
	st, isSetting := x.settingRef(c.Field, op+".field")
	if !isSetting {
		if onlySettings && c.Field != "" {
			x.ps.add(op+".field", "A matcher's if may only look at settings, such as field: settings.auto_review: it decides whether the matcher exists at all.")
		}
		return c, false, false
	}
	if st == nil {
		return c, false, false
	}
	v := &validator{c: x.c}
	v.operator(c, settingVType(st), op)
	x.ps = append(x.ps, v.ps...)
	b, err := (&evaluator{data: map[string]any{"settings": map[string]any{st.Name: st.Value}}}).check(c)
	if err != nil {
		x.ps.add(op, "%s", sentence(err.Error()))
		return c, false, false
	}
	return nil, true, b
}

func (x *expander) combination(c *Condition, op, ep string, onlySettings bool) (*Condition, bool, bool) {
	list, key, isAll := c.Any, "any", false
	if c.All != nil {
		list, key, isAll = c.All, "all", true
	}
	if len(list) == 0 {
		return c, false, false // Validate says it needs a condition
	}
	var keep []Condition
	var idx []int
	decided := false
	for i := range list {
		sub, k, v := x.cond(&list[i], fmt.Sprintf("%s.%s[%d]", op, key, i), fmt.Sprintf("%s.%s[%d]", ep, key, len(keep)), onlySettings)
		if !k {
			keep, idx = append(keep, *sub), append(idx, i)
			continue
		}
		// all fails on one false, any holds on one true.
		if v != isAll {
			decided = true
		}
	}
	switch {
	case decided:
		return nil, true, !isAll
	case len(keep) == 0:
		return nil, true, isAll
	}
	if len(keep) < len(list) {
		x.pm.index[ep+"."+key] = idx
	}
	if isAll {
		c.All = keep
	} else {
		c.Any = keep
	}
	return c, false, false
}

// condValues expands settings in the values a field is compared with.
func (x *expander) condValues(c *Condition, op, ep string) {
	isScalar := func(v any, p string) bool {
		switch v.(type) {
		case nil, string, bool, int64, float64:
			return true
		}
		x.ps.add(op+p, "A field is compared with text, a number, a boolean or null, so a setting placed here must be one of them.")
		return false
	}
	scalar := func(v any, p string) any {
		s, ok := v.(string)
		if !ok {
			return v
		}
		if r := x.str(s, op+p, ep+p, false); isScalar(r, p) {
			return r
		}
		return v
	}
	if c.Is != nil {
		c.Is = &Value{V: scalar(c.Is.V, ".is")}
	}
	if c.Contains != nil {
		c.Contains = &Value{V: scalar(c.Contains.V, ".contains")}
	}
	if c.In != nil {
		// list has expanded every entry once already, splicing included.
		l, _ := x.list(c.In, op+".in", ep+".in", false).([]any)
		kept := make([]any, 0, len(l))
		for i, v := range l {
			if isScalar(v, fmt.Sprintf(".in[%d]", i)) {
				kept = append(kept, v)
			}
		}
		c.In = kept
	}
}

// settingVType is the type a setting has for field checks.
func settingVType(s *Setting) vtype {
	switch s.Type {
	case SettingBoolean:
		return vtype{name: TypeBoolean}
	case SettingNumber:
		return vtype{name: TypeNumber}
	case SettingInteger:
		return vtype{name: TypeInteger}
	case SettingChoice:
		enum := make([]string, len(s.Options))
		for i, o := range s.Options {
			enum[i] = o.Value
		}
		return vtype{name: TypeString, enum: enum}
	case SettingLabels, SettingList, SettingLogins:
		return vtype{name: "list<string>"}
	case SettingMap:
		return vtype{name: "map<string>"}
	}
	return vtype{name: TypeString}
}

func clone(v any) any {
	switch t := v.(type) {
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = clone(e)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			out[k] = clone(e)
		}
		return out
	}
	return v
}

func cloneDefinition(d *Definition) *Definition {
	out := *d
	out.Settings = slices.Clone(d.Settings)
	for i := range out.Settings {
		out.Settings[i].Value = clone(out.Settings[i].Value)
		out.Settings[i].Options = slices.Clone(out.Settings[i].Options)
	}
	out.Triggers = cloneTriggers(d.Triggers)
	out.CancelOn = cloneCases(d.CancelOn)
	out.If = cloneCondition(d.If)
	out.Steps = cloneSteps(d.Steps)
	out.Finally = cloneSteps(d.Finally)
	return &out
}

func cloneTriggers(ts []Trigger) []Trigger {
	if ts == nil {
		return nil
	}
	out := make([]Trigger, len(ts))
	for i, t := range ts {
		t.Match = cloneMatches([]Match{t.Match})[0]
		if t.Repository != nil {
			t.Repository = &RepositoryTrigger{Repositories: slices.Clone(t.Repository.Repositories),
				Events: cloneMatches(t.Repository.Events)}
		}
		out[i] = t
	}
	return out
}

func cloneMatches(ms []Match) []Match {
	if ms == nil {
		return nil
	}
	out := make([]Match, len(ms))
	for i, m := range ms {
		m.From = slices.Clone(m.From)
		m.If = cloneCondition(m.If)
		if m.With != nil {
			m.With, _ = clone(m.With).(map[string]any)
		}
		out[i] = m
	}
	return out
}

func cloneCases(cs Cases) Cases {
	if cs == nil {
		return nil
	}
	out := make(Cases, len(cs))
	for k, ms := range cs {
		out[k] = cloneMatches(ms)
	}
	return out
}

func cloneCondition(c *Condition) *Condition {
	if c == nil {
		return nil
	}
	out := *c
	if c.All != nil {
		out.All = make([]Condition, len(c.All))
		for i := range c.All {
			out.All[i] = *cloneCondition(&c.All[i])
		}
	}
	if c.Any != nil {
		out.Any = make([]Condition, len(c.Any))
		for i := range c.Any {
			out.Any[i] = *cloneCondition(&c.Any[i])
		}
	}
	out.Not = cloneCondition(c.Not)
	if c.Is != nil {
		out.Is = &Value{V: clone(c.Is.V)}
	}
	if c.Contains != nil {
		out.Contains = &Value{V: clone(c.Contains.V)}
	}
	if c.In != nil {
		out.In, _ = clone(c.In).([]any)
	}
	return &out
}

func cloneSteps(list []Step) []Step {
	if list == nil {
		return nil
	}
	out := make([]Step, len(list))
	for i, s := range list {
		s.If = cloneCondition(s.If)
		if s.With != nil {
			s.With, _ = clone(s.With).(map[string]any)
		}
		if s.Wait != nil {
			w := *s.Wait
			w.For = cloneCases(w.For)
			s.Wait = &w
		}
		if s.Repeat != nil {
			r := *s.Repeat
			r.Until = cloneCondition(r.Until)
			r.CancelOn = cloneCases(r.CancelOn)
			r.Steps = cloneSteps(r.Steps)
			s.Repeat = &r
		}
		if s.End != nil {
			e := *s.End
			s.End = &e
		}
		if s.Branch != nil {
			b := Branch{Cases: make([]BranchCase, len(s.Branch.Cases)), Else: cloneSteps(s.Branch.Else)}
			for j, c := range s.Branch.Cases {
				b.Cases[j] = BranchCase{Name: c.Name, If: cloneCondition(c.If), Steps: cloneSteps(c.Steps)}
			}
			s.Branch = &b
		}
		if s.Parallel != nil {
			p := Parallel{Lanes: make([]Lane, len(s.Parallel.Lanes))}
			for j, l := range s.Parallel.Lanes {
				p.Lanes[j] = Lane{Name: l.Name, Steps: cloneSteps(l.Steps)}
			}
			s.Parallel = &p
		}
		out[i] = s
	}
	return out
}

// ExpandTraced is Expand with a function that turns a problem found on the
// expanded definition into one about d as written, for checks the caller
// runs on the expanded definition itself (repositories, step types).
func ExpandTraced(d *Definition, c *Catalog) (*Definition, func(Problem) Problem, error) {
	x, pm, ps := expand(d, c)
	if len(ps) > 0 {
		return nil, nil, ps
	}
	return x, pm.translate, nil
}
