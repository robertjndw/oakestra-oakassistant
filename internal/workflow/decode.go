package workflow

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// DecodeJSON reads a definition from JSON. Unknown keys, wrong shapes,
// duplicate keys and oversized documents are errors; the error is
// Problems, listing every one found. It does not check the definition
// against a catalog: that is Validate.
func DecodeJSON(data []byte) (*Definition, error) {
	t, err := treeFromJSON(data)
	if err != nil {
		return nil, Problems{{Message: sentence(err.Error())}}
	}
	return decodeTree(t)
}

// DecodeYAML reads a definition from YAML into the same structure as
// DecodeJSON, with the same strictness. YAML comments are not kept.
func DecodeYAML(data []byte) (*Definition, error) {
	t, err := treeFromYAML(data)
	if err != nil {
		return nil, Problems{{Message: sentence(err.Error())}}
	}
	return decodeTree(t)
}

func sentence(s string) string {
	if s == "" {
		return s
	}
	s = strings.ToUpper(s[:1]) + s[1:]
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

func decodeTree(t any) (*Definition, error) {
	d := &decoder{}
	def := d.definition(t)
	if len(d.ps) > 0 {
		return nil, d.ps
	}
	return def, nil
}

type decoder struct{ ps Problems }

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// object returns v as an object with only the allowed keys, reporting the
// others; nil when v is not an object.
func (d *decoder) object(v any, path, what string, allowed ...string) map[string]any {
	m, ok := v.(map[string]any)
	if !ok {
		d.ps.add(path, "%s must be a mapping of keys to values, not %s.", what, describe(v))
		return nil
	}
	var unknown []string
	for k := range m {
		if !slices.Contains(allowed, k) {
			unknown = append(unknown, k)
		}
	}
	sort.Strings(unknown)
	for _, k := range unknown {
		d.ps.add(join(path, clip(k, 60)), "%q is not a key here; the keys allowed are %s.", clip(k, 60), strings.Join(allowed, ", "))
	}
	return m
}

func describe(v any) string {
	switch v.(type) {
	case nil:
		return "nothing (null)"
	case string:
		return "text"
	case bool:
		return "a boolean"
	case int64, float64:
		return "a number"
	case []any:
		return "a list"
	case map[string]any, orderedMap:
		return "a mapping"
	}
	return "an unsupported value"
}

func (d *decoder) str(m map[string]any, key, path string) string {
	v, ok := m[key]
	if !ok {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		d.ps.add(join(path, key), "%s must be text, not %s.", key, describe(v))
	}
	return s
}

func (d *decoder) boolean(m map[string]any, key, path string) bool {
	v, ok := m[key]
	if !ok {
		return false
	}
	b, ok := v.(bool)
	if !ok {
		d.ps.add(join(path, key), "%s must be true or false, not %s.", key, describe(v))
	}
	return b
}

func (d *decoder) list(m map[string]any, key, path string) []any {
	v, ok := m[key]
	if !ok {
		return nil
	}
	l, ok := v.([]any)
	if !ok {
		d.ps.add(join(path, key), "%s must be a list, not %s.", key, describe(v))
	}
	return l
}

func (d *decoder) strings(m map[string]any, key, path string) []string {
	var out []string
	for i, v := range d.list(m, key, path) {
		s, ok := v.(string)
		if !ok {
			d.ps.add(fmt.Sprintf("%s[%d]", join(path, key), i), "Each entry of %s must be text, not %s.", key, describe(v))
			continue
		}
		out = append(out, s)
	}
	return out
}

func (d *decoder) number(m map[string]any, key, path string) *float64 {
	v, ok := m[key]
	if !ok {
		return nil
	}
	switch n := v.(type) {
	case int64:
		f := float64(n)
		return &f
	case float64:
		return &n
	}
	d.ps.add(join(path, key), "%s must be a number, not %s.", key, describe(v))
	return nil
}

func (d *decoder) definition(t any) *Definition {
	m := d.object(t, "", "A workflow", "name", "description", "settings", "repositories", "triggers", "once_per", "if_running",
		"cancel_on", "if", "steps", "finally", "allow_private_to_public")
	if m == nil {
		return nil
	}
	def := &Definition{
		Name:                 d.str(m, "name", ""),
		Description:          d.str(m, "description", ""),
		OncePer:              d.str(m, "once_per", ""),
		IfRunning:            d.str(m, "if_running", ""),
		AllowPrivateToPublic: d.boolean(m, "allow_private_to_public", ""),
	}
	if v, ok := m["settings"]; ok {
		def.Settings = d.settings(v, "settings")
	}
	def.Triggers = d.triggers(m)
	// A run without an item is once per event and runs beside the others:
	// the item defaults would make every run of the workflow the same item.
	itemLess := ItemLess(def.Triggers)
	if def.OncePer == "" {
		def.OncePer = OncePerItem
		if itemLess {
			def.OncePer = OncePerEvent
		}
	}
	if def.IfRunning == "" {
		def.IfRunning = IfRunningSkip
		if itemLess {
			def.IfRunning = IfRunningAllow
		}
	}
	for i := range def.Triggers {
		t := &def.Triggers[i]
		if t.OncePer == def.OncePer {
			t.OncePer = ""
		}
		if t.Repository != nil {
			for j := range t.Repository.Events {
				if t.Repository.Events[j].OncePer == def.OncePer {
					t.Repository.Events[j].OncePer = ""
				}
			}
		}
	}
	def.CancelOn = d.cases(m, "cancel_on", "")
	if v, ok := m["if"]; ok {
		def.If = d.condition(v, "if", 0)
	}
	def.Steps = d.steps(m, "steps", "")
	if def.Steps == nil {
		def.Steps = []Step{}
	}
	def.Finally = d.steps(m, "finally", "")
	return def
}

// Matcher kinds for decoder.match: an event trigger, an event of a
// repository trigger, and a case of cancel_on or a wait.
const (
	matchTrigger = "trigger"
	matchEvent   = "event"
	matchCase    = "case"
)

// triggers reads the triggers. A definition without a repository trigger
// that lists repositories at the top or has matchers with an item directly
// among its triggers is of the older form, which stored versions (and the
// runs pinned to them) still have: it is lifted into one repository trigger
// in front, holding those repositories and matchers, with the event
// triggers after it. The older form is never written.
func (d *decoder) triggers(m map[string]any) []Trigger {
	list := d.list(m, "triggers", "")
	newForm := slices.ContainsFunc(list, func(v any) bool {
		tm, ok := v.(map[string]any)
		_, has := tm["repository"]
		return ok && has
	})
	_, topRepos := m["repositories"]
	out := []Trigger{}
	if newForm {
		if topRepos {
			d.ps.add("repositories", "Repositories belong to the repository trigger: name them under triggers[].repository.repositories.")
		}
		for i, v := range list {
			p := fmt.Sprintf("triggers[%d]", i)
			if tm, ok := v.(map[string]any); ok {
				if _, has := tm["repository"]; has {
					out = append(out, d.repositoryTrigger(tm, p))
					continue
				}
			}
			out = append(out, Trigger{Match: d.match(v, p, matchTrigger)})
		}
		return out
	}
	var lifted []Match
	var rest []Trigger
	for i, v := range list {
		mt := d.match(v, fmt.Sprintf("triggers[%d]", i), matchTrigger)
		if mt.Command != "" || mt.On != "" || len(mt.From) > 0 || itemEvent(mt.Event) {
			// An id on a matcher with an item named nothing outside the
			// definition, and events of a repository trigger take none.
			mt.ID = ""
			lifted = append(lifted, mt)
			continue
		}
		rest = append(rest, Trigger{Match: mt})
	}
	repos := d.strings(m, "repositories", "")
	if len(lifted) > 0 || len(repos) > 0 {
		if repos == nil {
			repos = []string{}
		}
		if lifted == nil {
			lifted = []Match{}
		}
		out = append(out, Trigger{Repository: &RepositoryTrigger{Repositories: repos, Events: lifted}})
	}
	return append(out, rest...)
}

func (d *decoder) repositoryTrigger(m map[string]any, path string) Trigger {
	m = d.object(m, path, "A trigger", "id", "if", "repository")
	t := Trigger{Match: Match{ID: d.str(m, "id", path)}}
	if _, ok := m["if"]; ok {
		d.ps.add(join(path, "if"), "%s", switchProblem)
	}
	rp := join(path, "repository")
	rt := &RepositoryTrigger{Repositories: []string{}, Events: []Match{}}
	t.Repository = rt
	rm := d.object(m["repository"], rp, "repository", "repositories", "events")
	if rm == nil {
		return t
	}
	if repos := d.strings(rm, "repositories", rp); repos != nil {
		rt.Repositories = repos
	}
	for j, v := range d.list(rm, "events", rp) {
		rt.Events = append(rt.Events, d.match(v, fmt.Sprintf("%s.events[%d]", rp, j), matchEvent))
	}
	return t
}

// switchProblem answers an if on a trigger or a matcher, which only the
// settings could decide: it would be a switch.
const switchProblem = "A trigger or matcher cannot have an if. Delete the event or the matcher instead."

// SettingConditionProblem answers a condition on a setting itself. A
// setting may be the value a field is compared with, never what decides
// whether a step or an event is there.
const SettingConditionProblem = "A condition cannot look at a setting. Delete the step or the event instead, " +
	"or compare a field with the setting, such as is: \"{{ settings.label }}\"."

// IsSettingField reports whether a condition's field is a setting.
func IsSettingField(field string) bool {
	return field == "settings" || strings.HasPrefix(field, "settings.")
}

func (d *decoder) match(v any, path, kind string) Match {
	keys := []string{"event", "command", "of", "from", "early", "if"}
	switch kind {
	case matchTrigger:
		keys = []string{"id", "event", "command", "on", "from", "once_per", "if", "with"}
	case matchEvent:
		keys = []string{"event", "command", "on", "from", "once_per", "if"}
	}
	m := d.object(v, path, "A matcher", keys...)
	if m == nil {
		return Match{}
	}
	if _, ok := m["if"]; ok {
		d.ps.add(join(path, "if"), "%s", switchProblem)
	}
	var with map[string]any
	if w, ok := m["with"]; ok {
		if wm, ok := w.(map[string]any); ok {
			if len(wm) > 0 {
				with = wm
			}
		} else {
			d.ps.add(join(path, "with"), "with must map input names to values, not %s.", describe(w))
		}
	}
	return Match{
		ID:      d.str(m, "id", path),
		With:    with,
		Event:   d.str(m, "event", path),
		Command: d.str(m, "command", path),
		On:      d.str(m, "on", path),
		Of:      d.str(m, "of", path),
		From:    d.strings(m, "from", path),
		OncePer: d.str(m, "once_per", path),
		Early:   d.boolean(m, "early", path),
	}
}

func (d *decoder) cases(m map[string]any, key, path string) Cases {
	v, ok := m[key]
	if !ok {
		return nil
	}
	p := join(path, key)
	cm, ok := v.(map[string]any)
	if !ok {
		d.ps.add(p, "%s must map outcome names to lists of matchers, not %s.", key, describe(v))
		return nil
	}
	out := Cases{}
	for _, name := range sortedKeys(cm) {
		cp := join(p, clip(name, 60))
		l, ok := cm[name].([]any)
		if !ok {
			d.ps.add(cp, "%s must be a list of matchers, not %s.", clip(name, 60), describe(cm[name]))
			continue
		}
		ms := []Match{}
		for i, mv := range l {
			ms = append(ms, d.match(mv, fmt.Sprintf("%s[%d]", cp, i), matchCase))
		}
		out[name] = ms
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (d *decoder) steps(m map[string]any, key, path string) []Step {
	var out []Step
	for i, v := range d.list(m, key, path) {
		out = append(out, d.step(v, fmt.Sprintf("%s[%d]", join(path, key), i)))
	}
	return out
}

func (d *decoder) step(v any, path string) Step {
	m := d.object(v, path, "A step", "id", "uses", "with", "if", "on_failure", "wait", "repeat", "end", "branch", "parallel")
	if m == nil {
		return Step{}
	}
	s := Step{ID: d.str(m, "id", path), Uses: d.str(m, "uses", path), OnFailure: d.str(m, "on_failure", path)}
	if s.OnFailure == "fail" {
		s.OnFailure = ""
	}
	if w, ok := m["with"]; ok {
		if wm, ok := w.(map[string]any); ok {
			if len(wm) > 0 {
				s.With = wm
			}
		} else {
			d.ps.add(join(path, "with"), "with must map input names to values, not %s.", describe(w))
		}
	}
	if c, ok := m["if"]; ok {
		s.If = d.condition(c, join(path, "if"), 0)
	}
	if w, ok := m["wait"]; ok {
		s.Wait = d.wait(w, join(path, "wait"))
	}
	if r, ok := m["repeat"]; ok {
		s.Repeat = d.repeat(r, join(path, "repeat"))
	}
	if e, ok := m["end"]; ok {
		s.End = d.end(e, join(path, "end"))
	}
	if b, ok := m["branch"]; ok {
		s.Branch = d.branch(b, join(path, "branch"))
	}
	if p, ok := m["parallel"]; ok {
		s.Parallel = d.parallel(p, join(path, "parallel"))
	}
	return s
}

func (d *decoder) branch(v any, path string) *Branch {
	m := d.object(v, path, "branch", "cases", "else")
	if m == nil {
		return &Branch{Cases: []BranchCase{}}
	}
	b := &Branch{Cases: []BranchCase{}, Else: d.steps(m, "else", path)}
	for i, cv := range d.list(m, "cases", path) {
		p := fmt.Sprintf("%s[%d]", join(path, "cases"), i)
		cm := d.object(cv, p, "A case", "name", "if", "steps")
		if cm == nil {
			b.Cases = append(b.Cases, BranchCase{Steps: []Step{}})
			continue
		}
		c := BranchCase{Name: d.str(cm, "name", p), Steps: d.steps(cm, "steps", p)}
		if cond, ok := cm["if"]; ok {
			c.If = d.condition(cond, join(p, "if"), 0)
		}
		if c.Steps == nil {
			c.Steps = []Step{}
		}
		b.Cases = append(b.Cases, c)
	}
	return b
}

func (d *decoder) parallel(v any, path string) *Parallel {
	m := d.object(v, path, "parallel", "lanes")
	if m == nil {
		return &Parallel{Lanes: []Lane{}}
	}
	p := &Parallel{Lanes: []Lane{}}
	for i, lv := range d.list(m, "lanes", path) {
		lp := fmt.Sprintf("%s[%d]", join(path, "lanes"), i)
		lm := d.object(lv, lp, "A lane", "name", "steps")
		if lm == nil {
			p.Lanes = append(p.Lanes, Lane{Steps: []Step{}})
			continue
		}
		l := Lane{Name: d.str(lm, "name", lp), Steps: d.steps(lm, "steps", lp)}
		if l.Steps == nil {
			l.Steps = []Step{}
		}
		p.Lanes = append(p.Lanes, l)
	}
	return p
}

func (d *decoder) wait(v any, path string) *Wait {
	m := d.object(v, path, "wait", "for", "timeout", "on_timeout")
	if m == nil {
		return &Wait{}
	}
	w := &Wait{For: d.cases(m, "for", path), OnTimeout: d.str(m, "on_timeout", path)}
	if w.OnTimeout == "" {
		w.OnTimeout = OnTimeoutEnd
	}
	if s := d.str(m, "timeout", path); strings.Contains(s, "{{") {
		w.TimeoutTemplate = s
	} else if s != "" {
		t, err := ParseDuration(s)
		if err != nil {
			d.ps.add(join(path, "timeout"), "%s", sentence(err.Error()))
		}
		w.Timeout = t
	}
	return w
}

func (d *decoder) repeat(v any, path string) *Repeat {
	m := d.object(v, path, "repeat", "max", "until", "cancel_on", "steps")
	if m == nil {
		return &Repeat{}
	}
	r := &Repeat{CancelOn: d.cases(m, "cancel_on", path), Steps: d.steps(m, "steps", path)}
	if n := d.number(m, "max", path); n != nil {
		if *n != float64(int(*n)) {
			d.ps.add(join(path, "max"), "max must be a whole number.")
		}
		r.Max = int(*n)
	}
	if c, ok := m["until"]; ok {
		r.Until = d.condition(c, join(path, "until"), 0)
	}
	if r.Steps == nil {
		r.Steps = []Step{}
	}
	return r
}

func (d *decoder) end(v any, path string) *End {
	m := d.object(v, path, "end", "state", "outcome", "reason")
	if m == nil {
		return &End{}
	}
	e := &End{State: d.str(m, "state", path), Outcome: d.str(m, "outcome", path), Reason: d.str(m, "reason", path)}
	if e.Outcome == "" {
		e.Outcome = e.State
	}
	return e
}

// askMissing is the sentence of an ask without its question.
const askMissing = "Write the question after ask, as a yes or no question about the item, such as ask: Does this pull request change behaviour that the docs describe?"

// maxConditionDepth bounds nesting of all, any and not.
const maxConditionDepth = 8

func (d *decoder) condition(v any, path string, depth int) *Condition {
	if depth > maxConditionDepth {
		d.ps.add(path, "Conditions may nest at most %d levels deep.", maxConditionDepth)
		return &Condition{}
	}
	m := d.object(v, path, "A condition", "all", "any", "not", "field", "is", "in", "contains", "exists",
		"gt", "gte", "lt", "lte", "ask", "threshold")
	if m == nil {
		return &Condition{}
	}
	c := &Condition{Field: d.str(m, "field", path)}
	if IsSettingField(c.Field) {
		d.ps.add(join(path, "field"), "%s", SettingConditionProblem)
	}
	if q, ok := m["ask"]; ok {
		// An ask without its question would otherwise read as no condition
		// at all, and the sentence about that says nothing of the question.
		if text, isText := q.(string); q == nil || (isText && strings.TrimSpace(text) == "") {
			d.ps.add(join(path, "ask"), "%s", askMissing)
		} else {
			c.Ask = d.str(m, "ask", path)
		}
	}
	for _, k := range []string{"all", "any"} {
		l := d.list(m, k, path)
		var subs []Condition
		for i, sv := range l {
			subs = append(subs, *d.condition(sv, fmt.Sprintf("%s[%d]", join(path, k), i), depth+1))
		}
		if l != nil && subs == nil {
			subs = []Condition{}
		}
		if k == "all" {
			c.All = subs
		} else {
			c.Any = subs
		}
	}
	if n, ok := m["not"]; ok {
		c.Not = d.condition(n, join(path, "not"), depth+1)
	}
	if iv, ok := m["is"]; ok {
		c.Is = d.scalar(iv, join(path, "is"))
	}
	if iv, ok := m["contains"]; ok {
		c.Contains = d.scalar(iv, join(path, "contains"))
	}
	if l := d.list(m, "in", path); l != nil {
		c.In = []any{}
		for i, x := range l {
			if s := d.scalar(x, fmt.Sprintf("%s[%d]", join(path, "in"), i)); s != nil {
				c.In = append(c.In, s.V)
			}
		}
	}
	if _, ok := m["exists"]; ok {
		b := d.boolean(m, "exists", path)
		c.Exists = &b
	}
	c.Gt, c.Gte, c.Lt, c.Lte = d.number(m, "gt", path), d.number(m, "gte", path), d.number(m, "lt", path), d.number(m, "lte", path)
	if t := d.number(m, "threshold", path); t != nil {
		c.Threshold = *t
	} else if c.Ask != "" {
		c.Threshold = DefaultThreshold
	}
	return c
}

func (d *decoder) scalar(v any, path string) *Value {
	switch v.(type) {
	case nil, string, bool, int64, float64:
		return &Value{V: v}
	}
	d.ps.add(path, "Compare with text, a number, a boolean or null, not %s.", describe(v))
	return nil
}
