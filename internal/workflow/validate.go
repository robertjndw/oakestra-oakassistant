package workflow

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Limits checked by Validate. They are generous for anything a person
// writes and keep a definition small enough to store, show and run.
const (
	MaxNameLength        = 100
	maxDescriptionLength = 2000
	maxRepositories      = 100
	maxTriggers          = 20
	maxStepsTotal        = 100
	maxRepeatDepth       = 3
	MaxRepeat            = 100
	maxCases             = 10
	maxMatchers          = 10
	maxFrom              = 50
	maxAsks              = 5
	maxAskLength         = 500
	maxReasonLength      = 1000
	// MaxWaitMessage bounds a wait's message, in characters, as written.
	MaxWaitMessage      = 1000
	maxTextLength       = 16000
	maxLoginLength      = 100
	maxPathPrefixLength = 200
	MinWaitTimeout      = time.Minute
	MaxWaitTimeout      = 365 * 24 * time.Hour
)

var (
	idRe      = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	commandRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	// loginRe is loose on purpose: forges differ in what a login may hold.
	loginRe   = regexp.MustCompile(`^@?[A-Za-z0-9][A-Za-z0-9_.\[\]-]*$`)
	segmentRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
)

// MaxConnectionName is the longest connection name, in characters.
const MaxConnectionName = 100

// ConnectionNameProblem says why a name cannot be a connection's, "" when
// it can. A name is written into repository references, so it may hold
// spaces and colons (the reference splits at its last colon, which an
// owner/name path never holds), but not what would make a reference
// ambiguous or read as a template.
func ConnectionNameProblem(name string) string {
	switch {
	case name == "" || utf8.RuneCountInString(name) > MaxConnectionName:
		return fmt.Sprintf("must be 1 to %d characters", MaxConnectionName)
	case strings.TrimSpace(name) != name:
		return "must not start or end with a space"
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return "must not hold control characters"
	case strings.Contains(name, "{{"):
		return "must not contain {{, which workflows read as the start of a template"
	}
	return ""
}

// ParseRepository splits a repository reference "account:owner/name".
// The connection's name may hold colons, so the split is at the last one;
// the owner may hold slashes (groups on some forges); the name is what
// follows the last one.
func ParseRepository(ref string) (connection, owner, name string, err error) {
	c := strings.LastIndex(ref, ":")
	if c < 0 {
		return "", "", "", fmt.Errorf("%q is not a repository; write account:owner/name, such as github:oakestra/oakestra", clip(ref, 80))
	}
	conn, path := ref[:c], ref[c+1:]
	i := strings.LastIndex(path, "/")
	if i <= 0 || ConnectionNameProblem(conn) != "" {
		return "", "", "", fmt.Errorf("%q is not a repository; write account:owner/name, such as github:oakestra/oakestra", clip(ref, 80))
	}
	owner, name = path[:i], path[i+1:]
	for _, seg := range append(strings.Split(owner, "/"), name) {
		if !segmentRe.MatchString(seg) || seg == "." || seg == ".." {
			return "", "", "", fmt.Errorf("%q is not a repository; write account:owner/name, such as github:oakestra/oakestra", clip(ref, 80))
		}
	}
	return conn, owner, name, nil
}

// stepInfo is what validation knows about one step with an id.
type stepInfo struct {
	step      *Step
	path      string
	order     int
	ancestors []*stepInfo // enclosing repeats, outermost first
	// arms are the branch arms and parallel lanes around the step,
	// outermost first; a step cannot read one in a sibling arm.
	arms    []arm
	finally bool
	typ     *StepType
	// lane is the innermost parallel around the step, nil outside any.
	lane *stepInfo
}

// arm is one arm of a branch or lane of a parallel: the control step and
// the path of the list.
type arm struct {
	owner *stepInfo
	list  string
}

// siblingArm returns the control step whose other arm holds what is read
// (by the arms of the reader, the arms of what it reads), nil when they
// share every arm they both are in.
func siblingArm(reader, read []arm) *stepInfo {
	for _, r := range read {
		for _, w := range reader {
			if r.owner == w.owner && r.list != w.list {
				return r.owner
			}
		}
	}
	return nil
}

func (si *stepInfo) inside(r *stepInfo) bool {
	return slices.Contains(si.ancestors, r)
}

// scope is where a reference or matcher is checked.
type scope struct {
	steps     bool // steps.* may be read
	order     int  // a step read must come before this position
	ancestors []*stepInfo
	arms      []arm
	finally   bool
	exclude   *stepInfo // the repeat whose until is checked
	ask       bool
	// waitEvent is set where event is the event a wait or cancel case
	// matched, a forge event, not the trigger's.
	waitEvent bool
}

func (sc scope) innermost() *stepInfo {
	if sc.exclude != nil {
		return sc.exclude
	}
	if len(sc.ancestors) == 0 {
		return nil
	}
	return sc.ancestors[len(sc.ancestors)-1]
}

type validator struct {
	c     *Catalog
	d     *Definition
	ps    Problems
	ids   map[string]*stepInfo
	infos map[*Step]*stepInfo
	asks  int
	// itemLess is true when every trigger is one without an item (webhook,
	// schedule, manual): runs have no repository and no item.
	itemLess bool
	// calls are the workflow.call steps seen, for Calls.
	calls []Call
}

// Validate checks d against the catalog and returns every problem, each
// with its path and a sentence for an admin; none means d can be saved.
// What needs outside data (that the repositories exist, private to public
// flows, one assignment listener per repository) is left to the caller;
// Repositories and ListensTo give it what it needs.
//
// The settings come first: the block is checked on its own, then Expand
// puts every value in place and the rest is checked on the expanded
// definition, so a value from a setting meets the same rules as one
// written in place. Every problem points at the definition as written: a
// problem with a value a setting gave names the setting and where it is
// used.
func Validate(d *Definition, c *Catalog) Problems {
	x, pm, ps := expand(d, c)
	if x == nil {
		return ps
	}
	v := &validator{c: c, d: x, ids: map[string]*stepInfo{}, infos: map[*Step]*stepInfo{}, itemLess: itemLessIn(x, c)}
	v.index()
	v.definition()
	reported := map[string]bool{}
	for _, p := range ps {
		reported[p.Path] = true
	}
	for _, p := range v.ps {
		// A reference the expansion could not fill was named there already.
		if t := pm.translate(p); !reported[t.Path] {
			ps = append(ps, t)
		}
	}
	return ps
}

// index numbers every step in document order and records ids, so
// references can be checked against what comes before them.
func (v *validator) index() {
	order, total := 0, 0
	var walk func(steps []Step, base string, anc []*stepInfo, arms []arm, lane *stepInfo, finally bool)
	walk = func(steps []Step, base string, anc []*stepInfo, arms []arm, lane *stepInfo, finally bool) {
		for i := range steps {
			s := &steps[i]
			p := fmt.Sprintf("%s[%d]", base, i)
			total++
			si := &stepInfo{step: s, path: p, order: order, ancestors: anc, arms: arms, lane: lane, finally: finally}
			order++
			if s.Uses != "" {
				if st, ok := v.c.Step(s.Uses); ok {
					si.typ = &st
				}
			}
			v.infos[s] = si
			if s.ID != "" {
				if prev, dup := v.ids[s.ID]; dup {
					v.ps.add(p+".id", "The id %q is used by %s already; ids must be unique in a workflow.", s.ID, prev.path)
				} else {
					v.ids[s.ID] = si
				}
			}
			inner := anc
			if s.Repeat != nil {
				if len(anc) >= maxRepeatDepth {
					v.ps.add(p+".repeat", "Repeats may nest at most %d deep.", maxRepeatDepth)
				}
				inner = append(slices.Clone(anc), si)
			}
			innerLane := lane
			if s.Parallel != nil {
				innerLane = si
			}
			for _, l := range s.Children(p) {
				innerArms := arms
				if s.Branch != nil || s.Parallel != nil {
					innerArms = append(slices.Clone(arms), arm{owner: si, list: l.Path})
				}
				walk(l.Steps, l.Path, inner, innerArms, innerLane, finally)
			}
		}
	}
	walk(v.d.Steps, "steps", nil, nil, nil, false)
	walk(v.d.Finally, "finally", nil, nil, nil, true)
	if total > maxStepsTotal {
		v.ps.add("steps", "A workflow may have at most %d steps, counting those in repeats and finally; this one has %d.", maxStepsTotal, total)
	}
}

func (v *validator) definition() {
	d := v.d
	switch name := strings.TrimSpace(d.Name); {
	case name == "":
		v.ps.add("name", "Give the workflow a name.")
	case name != d.Name || !plainLine(d.Name):
		v.ps.add("name", "The name must be one line without leading or trailing spaces.")
	case utf8.RuneCountInString(d.Name) > MaxNameLength:
		v.ps.add("name", "The name may be at most %d characters.", MaxNameLength)
	}
	if utf8.RuneCountInString(d.Description) > maxDescriptionLength {
		v.ps.add("description", "The description may be at most %d characters.", maxDescriptionLength)
	}
	if !slices.Contains([]string{OncePerItem, OncePerHead, OncePerEvent}, d.OncePer) {
		v.ps.add("once_per", "once_per must be item, head or event, not %q.", clip(d.OncePer, 40))
	}
	if !slices.Contains([]string{IfRunningSkip, IfRunningReplace, IfRunningAllow}, d.IfRunning) {
		v.ps.add("if_running", "if_running must be skip, replace or allow, not %q.", clip(d.IfRunning, 40))
	}
	v.itemLessRules()
	matchers := 0
	for _, t := range d.Triggers {
		matchers++
		if t.Repository != nil {
			matchers += len(t.Repository.Events)
		}
	}
	switch {
	case len(d.Triggers) == 0:
		v.ps.add("triggers", "Add at least one trigger: a repository trigger with its events, a webhook, a schedule or a form.")
	case matchers > maxTriggers:
		v.ps.add("triggers", "A workflow may have at most %d triggers and events of repository triggers together.", maxTriggers)
	}
	ids := map[string]string{}
	repos := 0
	for i, t := range d.Triggers {
		p := fmt.Sprintf("triggers[%d]", i)
		if t.Repository != nil {
			repos += len(t.Repository.Repositories)
			v.repositoryTrigger(t, p)
		} else {
			v.eventTrigger(t, p)
		}
		switch prev, dup := ids[t.ID]; {
		case t.ID == "":
		case !idRe.MatchString(t.ID):
			v.ps.add(p+".id", "%q is not an id: use lower-case letters, digits and _, starting with a letter, at most 64.", clip(t.ID, 70))
		case dup:
			v.ps.add(p+".id", "The id %q is used by %s already; trigger ids must be unique in a workflow.", t.ID, prev)
		default:
			ids[t.ID] = p
		}
	}
	if repos > maxRepositories {
		v.ps.add("triggers", "A workflow's repository triggers may name at most %d repositories together.", maxRepositories)
	}
	v.cases(d.CancelOn, "cancel_on", scope{steps: true, order: 1 << 30, waitEvent: true}, true)
	if d.If != nil {
		v.condition(d.If, "if", scope{ask: true}, 0)
	}
	if len(d.Steps) == 0 {
		v.ps.add("steps", "Add at least one step.")
	}
	v.stepList(d.Steps, "steps", false)
	v.stepList(d.Finally, "finally", true)
}

func plainLine(s string) bool {
	return !strings.ContainsFunc(s, unicode.IsControl)
}

// repositoryTrigger checks a repository trigger: its references and its
// events. No repositories is not a problem here (a template or a draft has
// none); the engine refuses it on an enabled workflow.
func (v *validator) repositoryTrigger(t Trigger, path string) {
	rp := path + ".repository"
	seen := map[string]bool{}
	for j, r := range t.Repository.Repositories {
		p := fmt.Sprintf("%s.repositories[%d]", rp, j)
		if _, _, _, err := ParseRepository(r); err != nil {
			v.ps.add(p, "%s", sentence(err.Error()))
		} else if seen[strings.ToLower(r)] {
			v.ps.add(p, "%s is listed twice.", r)
		}
		seen[strings.ToLower(r)] = true
	}
	if len(t.Repository.Events) == 0 {
		v.ps.add(rp+".events", "Add at least one event or comment command the trigger starts runs on.")
	}
	for j, m := range t.Repository.Events {
		p := fmt.Sprintf("%s.events[%d]", rp, j)
		if et, ok := v.c.Event(m.Event); ok && et.Dashboard {
			v.ps.add(p+".event", "%s is a button on a run's page, so it only works in a wait's cases; it starts no run.", et.Name)
			continue
		}
		if et, ok := v.c.Event(m.Event); ok && !et.HasItem() {
			v.ps.add(p+".event", "%s is about no issue or pull request, so it is a trigger of its own, not an event of a repository trigger.", et.Name)
			continue
		}
		if m.ID != "" {
			v.ps.add(p+".id", "An id names the trigger, not one of its events; put it next to repository.")
		}
		v.trigger(m, p)
	}
}

// eventTrigger checks a trigger outside a repository trigger: only events
// without an item stand there.
func (v *validator) eventTrigger(t Trigger, path string) {
	if et, ok := v.c.Event(t.Event); t.Command != "" || ok && et.HasItem() {
		what := "A comment command"
		if t.Command == "" {
			what = et.Name
		}
		v.ps.add(path, "%s is about an issue or pull request, so it belongs among the events of a repository trigger, "+
			"which also names the repositories it listens to.", what)
		return
	}
	v.trigger(t.Match, path)
}

func (v *validator) trigger(t Match, path string) {
	v.match(t, path, scope{}, "trigger")
	if et, ok := v.c.Event(t.Event); ok && et.NeedsID && t.ID == "" {
		v.ps.add(path+".id", "A %s trigger needs an id, such as id: alerts: what belongs to it outside the workflow (its address and secret) is kept under that id and survives edits.", et.Name)
	}
	once := t.OncePer
	if once == "" {
		once = v.d.OncePer
	} else if !slices.Contains([]string{OncePerItem, OncePerHead, OncePerEvent}, once) {
		v.ps.add(path+".once_per", "once_per must be item, head or event, not %q.", clip(once, 40))
		return
	}
	if v.itemLess {
		if t.OncePer != "" && t.OncePer != OncePerEvent {
			v.ps.add(path+".once_per", "once_per %s needs an item, and runs of this workflow have none: each event starts its own run.", t.OncePer)
		}
		return
	}
	if once != OncePerHead {
		return
	}
	item := t.On
	if t.Event != "" {
		if et, ok := v.c.Event(t.Event); ok && et.Item != "any" {
			item = et.Item
		}
	}
	if item != OnPull {
		v.ps.add(path, "once_per head needs a trigger on pull requests: only they have a head commit. Use an event on pull requests, or on: pull.")
	}
}

// match checks a matcher; kind is trigger, cancel or wait.
func (v *validator) match(m Match, path string, sc scope, kind string) {
	switch {
	case m.Event == "" && m.Command == "":
		v.ps.add(path, "Name an event or a command.")
		return
	case m.Event != "" && m.Command != "":
		v.ps.add(path, "Name an event or a command, not both.")
		return
	}
	var et EventType
	if m.Event != "" {
		var ok bool
		if et, ok = v.c.Event(m.Event); !ok {
			v.ps.add(path+".event", "%q is not an event; the catalog lists the events there are.", clip(m.Event, 60))
			return
		}
		if et.Watched && kind != "wait" {
			v.ps.add(path+".event", "%s is found by watching, so it only works in a wait, with of naming the step to watch.", et.Name)
		}
		if et.Watched && m.Of == "" && kind == "wait" {
			v.ps.add(path, "%s needs of: the step whose %s to watch.", et.Name, targetWord(et.Target))
		}
		if et.Dashboard {
			v.dashboardMatch(m, et, path, kind)
		} else if len(m.From) > 0 && !et.Sender {
			v.ps.add(path+".from", "The code host does not say who caused %s, so from cannot apply to it.", et.Name)
		}
		if kind == "trigger" && len(et.Inputs) > 0 {
			v.inputs(et.Name, et.Inputs, m.With, path, scope{})
		}
	} else if !commandRe.MatchString(m.Command) {
		v.ps.add(path+".command", "%q is not a command name: use lower-case letters, digits, - and _, starting with a letter.", clip(m.Command, 40))
	}
	if m.On != "" {
		switch {
		case kind != "trigger":
			v.ps.add(path+".on", "on only narrows triggers; here events are on the run's item, or on what of names.")
		case m.On != OnIssue && m.On != OnPull:
			v.ps.add(path+".on", "on must be issue or pull, not %q.", clip(m.On, 40))
		case m.Event != "" && et.Item != "any":
			v.ps.add(path+".on", "%s is always on %s, so on adds nothing; leave it out.", et.Name, itemWord(et.Item))
		}
	}
	if m.Early && (kind != "wait" || m.Command == "") {
		v.ps.add(path+".early", "early only applies to commands in a wait: it keeps a command that came while the run was busy for the wait to come.")
	}
	if m.ID != "" && kind != "trigger" {
		v.ps.add(path+".id", "id only names triggers.")
	}
	if m.With != nil {
		switch {
		case kind != "trigger":
			v.ps.add(path+".with", "with only goes with triggers.")
		case m.Event == "":
			v.ps.add(path+".with", "A command takes no inputs, so leave with out.")
		case len(et.Inputs) == 0:
			v.ps.add(path+".with", "%s takes no inputs, so leave with out.", et.Name)
		}
	}
	if m.OncePer != "" && kind != "trigger" {
		v.ps.add(path+".once_per", "once_per only applies to triggers.")
	}
	if m.Of != "" && !et.Dashboard {
		if kind == "trigger" {
			v.ps.add(path+".of", "of cannot be used in a trigger: a new run has no steps yet.")
		} else {
			want := []string{OnIssue, OnPull}
			if m.Event != "" {
				switch {
				case et.Target != "":
					want = []string{et.Target}
				case et.Item != "any":
					want = []string{et.Item}
				}
			}
			v.of(m.Of, want, path+".of", sc)
		}
	}
	switch {
	case m.By == "":
	case m.By != ByItemAuthor:
		v.ps.add(path+".by", "by must be %s, not %q; name logins under from.", ByItemAuthor, clip(m.By, 40))
	case m.Event != EventCommentCreated:
		v.ps.add(path+".by", "by only goes with %s; to limit who may give a command, use from.", EventCommentCreated)
	case m.Of != "":
		v.ps.add(path+".by", "by refers to the run's own item, so it cannot go with of; leave one of them out.")
	}
	if len(m.From) > maxFrom {
		v.ps.add(path+".from", "from may list at most %d logins.", maxFrom)
	}
	for i, l := range m.From {
		if !validLogin(l) {
			v.ps.add(fmt.Sprintf("%s.from[%d]", path, i), "%q is not a login such as \"alice\".", clip(l, 40))
		}
	}
}

// dashboardMatch checks a matcher on a dashboard event (dashboard.answered):
// a button on the run's page, which only a wait has and which is about the
// run itself, answered by an admin rather than someone on the code host.
func (v *validator) dashboardMatch(m Match, et EventType, path, kind string) {
	switch kind {
	case "trigger":
		v.ps.add(path+".event", "%s is a button on a run's page, so it only works in a wait's cases; it starts no run.", et.Name)
	case "cancel":
		v.ps.add(path+".event", "%s is a button on a run's page, so it only works in a wait's cases. To stop a run from the dashboard, cancel it there.", et.Name)
	}
	if m.Of != "" {
		v.ps.add(path+".of", "%s is answered on the run's page, not on something a step posted; leave of out.", et.Name)
	}
	if len(m.From) > 0 {
		v.ps.add(path+".from", "from narrows who on the code host may cause an event; %s is answered by an admin on the run's page, so leave from out.", et.Name)
	}
}

func validLogin(l string) bool { return len(l) <= maxLoginLength && loginRe.MatchString(l) }

func targetWord(t string) string {
	if t == "comment" {
		return "comment"
	}
	return "pull request"
}

func itemWord(t string) string {
	if t == OnIssue {
		return "an issue"
	}
	return "a pull request"
}

// of checks that id names a step, readable from sc, with an output of one
// of the types in want.
func (v *validator) of(id string, want []string, path string, sc scope) {
	si, ok := v.ids[id]
	if !ok {
		v.ps.add(path, "No step has the id %q.%s", clip(id, 60), v.idHint(id, sc))
		return
	}
	if msg := v.reachable(si, sc); msg != "" {
		v.ps.add(path, "%s", msg)
		return
	}
	if si.typ != nil {
		for _, o := range si.typ.Outputs {
			if slices.Contains(want, o.Type) {
				return
			}
		}
	}
	words := make([]string, len(want))
	for i, w := range want {
		words[i] = targetWord(w)
		if w == OnIssue {
			words[i] = "issue"
		}
	}
	v.ps.add(path, "The step %s opens or posts nothing these events can happen on; they need a %s.", id, strings.Join(words, " or "))
}

// reachable says why si cannot be read from sc, "" when it can.
func (v *validator) reachable(si *stepInfo, sc scope) string {
	id := si.step.ID
	switch {
	case !sc.steps:
		return "Only event and item are known here, before any step ran."
	case si.finally && !sc.finally:
		return fmt.Sprintf("The step %s is in finally, which runs after everything else.", id)
	case si == sc.exclude || slices.Contains(sc.ancestors, si):
		return fmt.Sprintf("The repeat %s is still running here; its outcome is only known after it.", id)
	case sc.finally && !si.finally:
		return ""
	case si.order >= sc.order:
		return fmt.Sprintf("The step %s comes later; a step can only read steps before it (inside a repeat, loop.previous.%s reads the previous iteration).", id, id)
	case si.step.End != nil:
		return fmt.Sprintf("The step %s ends the run; there is nothing to read from it.", id)
	}
	if owner := siblingArm(sc.arms, si.arms); owner != nil {
		if owner.step.Parallel != nil {
			return fmt.Sprintf("The step %s is in another lane of the same parallel; lanes run side by side and cannot read each other. Steps after the parallel can read every lane.", id)
		}
		return fmt.Sprintf("The step %s is in another arm of the same branch, which never runs together with this one. Steps after the branch can read every arm.", id)
	}
	return ""
}

func (v *validator) cases(cs Cases, path string, sc scope, cancel bool) {
	if len(cs) > maxCases {
		v.ps.add(path, "At most %d cases are allowed.", maxCases)
	}
	kind := "wait"
	if cancel {
		kind = "cancel"
	}
	for _, name := range slices.Sorted(maps.Keys(cs)) {
		p := path + "." + clip(name, 60)
		if !idRe.MatchString(name) {
			v.ps.add(p, "%q is not a case name: use lower-case letters, digits and _, starting with a letter.", clip(name, 60))
		}
		if name == OutcomeTimeout && !cancel {
			v.ps.add(p, "timeout is the outcome of the wait's timeout; give this case another name.")
		}
		ms := cs[name]
		switch {
		case len(ms) == 0:
			v.ps.add(p, "List at least one matcher for %s.", name)
		case len(ms) > maxMatchers:
			v.ps.add(p, "A case may list at most %d matchers.", maxMatchers)
		}
		for i, m := range ms {
			v.match(m, fmt.Sprintf("%s[%d]", p, i), sc, kind)
		}
	}
}

func (v *validator) stepList(steps []Step, base string, finally bool) {
	for i := range steps {
		v.step(&steps[i], fmt.Sprintf("%s[%d]", base, i), finally)
	}
}

func (v *validator) scopeOf(si *stepInfo) scope {
	return scope{steps: true, order: si.order, ancestors: si.ancestors, arms: si.arms, finally: si.finally}
}

func (v *validator) step(s *Step, path string, finally bool) {
	si := v.infos[s]
	sc := v.scopeOf(si)
	n := 0
	for _, set := range []bool{s.Uses != "", s.Wait != nil, s.Delay != nil, s.Repeat != nil, s.End != nil, s.Branch != nil, s.Parallel != nil} {
		if set {
			n++
		}
	}
	if n != 1 {
		v.ps.add(path, "A step needs exactly one of uses, wait, delay, repeat, end, branch and parallel.")
	}
	container := s.Branch != nil || s.Parallel != nil
	if s.ID != "" && !idRe.MatchString(s.ID) {
		v.ps.add(path+".id", "%q is not an id: use lower-case letters, digits and _, starting with a letter, at most 64.", clip(s.ID, 70))
	}
	if s.ID == "" && s.Uses == "" && !container && n == 1 {
		v.ps.add(path, "Give this step an id: wait, delay, repeat and end steps are named in run.step and their outcome is read by id.")
	}
	if finally && s.Uses == "" && !container && n == 1 {
		v.ps.add(path, "finally may only use step types, branches and parallels: there is nothing left to wait for, delay, repeat or end.")
	}
	if si.lane != nil && n == 1 {
		switch {
		case s.Wait != nil:
			v.ps.add(path, "A lane of a parallel cannot wait: a run waits in one place only. Put the wait after the parallel.")
		case s.Delay != nil:
			v.ps.add(path, "A lane of a parallel cannot pause with a delay: a run pauses in one place only. Put the delay before or after the parallel.")
		case s.End != nil:
			v.ps.add(path, "A lane of a parallel cannot end the run while the other lanes still work. Put the end after the parallel, with a condition on what the lane found.")
		case s.Parallel != nil:
			v.ps.add(path, "A parallel cannot hold another parallel; give the outer one more lanes instead.")
		}
	}
	if s.If != nil {
		v.condition(s.If, path+".if", sc, 0)
	}
	if s.Uses == "" && s.With != nil {
		v.ps.add(path+".with", "with only goes with uses.")
	}
	switch {
	case s.OnFailure != "" && s.OnFailure != OnFailureContinue:
		v.ps.add(path+".on_failure", "on_failure must be fail or continue, not %q.", clip(s.OnFailure, 40))
	case s.OnFailure != "" && s.Uses == "":
		v.ps.add(path+".on_failure", "on_failure only goes with uses: control steps do not fail on their own.")
	}
	switch {
	case s.Uses != "":
		if si.typ != nil && v.itemLess {
			v.needs(si, path)
		}
		if si.typ == nil {
			ids := make([]string, len(v.c.Steps))
			for i, st := range v.c.Steps {
				ids[i] = st.ID
			}
			v.ps.add(path+".uses", "%q is not a step type.%s The step types are %s.", clip(s.Uses, 60), didYouMean(s.Uses, ids), strings.Join(ids, ", "))
			return
		}
		v.with(si, path, sc)
		if on, ok := si.typ.Input("on"); ok && on.Type == OnPull && !on.Required && v.itemType() == OnIssue && s.With["on"] == nil {
			v.ps.add(path+".uses", "%s works on a pull request, and this workflow is only about issues. Name the pull request in the input on, or listen to a pull request event.", s.Uses)
		}
	case s.Wait != nil:
		v.wait(s.Wait, path+".wait", sc)
	case s.Delay != nil:
		v.delay(s.Delay, path+".delay")
	case s.Repeat != nil:
		v.repeat(si, path+".repeat")
	case s.End != nil:
		v.end(s.End, path+".end", sc)
	case s.Branch != nil:
		v.branch(s.Branch, path+".branch", sc, finally)
	case s.Parallel != nil:
		v.parallel(si, path+".parallel", finally)
	}
}

// Bounds of branches and parallels.
const (
	MaxBranchCases = 10
	MinLanes       = 2
	MaxLanes       = 5
)

func (v *validator) branch(b *Branch, path string, sc scope, finally bool) {
	switch {
	case len(b.Cases) == 0:
		v.ps.add(path+".cases", "A branch needs at least one case.")
	case len(b.Cases) > MaxBranchCases:
		v.ps.add(path+".cases", "A branch may have at most %d cases.", MaxBranchCases)
	}
	seen := map[string]bool{}
	for j := range b.Cases {
		c := &b.Cases[j]
		p := fmt.Sprintf("%s.cases[%d]", path, j)
		switch {
		case c.Name == OutcomeElse:
			v.ps.add(p+".name", "else is the name of the branch's else arm; give this case another name.")
		case !idRe.MatchString(c.Name):
			v.ps.add(p+".name", "%q is not a case name: use lower-case letters, digits and _, starting with a letter.", clip(c.Name, 60))
		case seen[c.Name]:
			v.ps.add(p+".name", "Another case of this branch is called %s already; case names must be unique in a branch.", c.Name)
		}
		seen[c.Name] = true
		if c.If == nil {
			v.ps.add(p+".if", "Give the case a condition (if); the branch takes the first case whose condition holds, and else when none does.")
		} else {
			v.condition(c.If, p+".if", sc, 0)
		}
		v.stepList(c.Steps, p+".steps", finally)
	}
	v.stepList(b.Else, path+".else", finally)
}

func (v *validator) parallel(si *stepInfo, path string, finally bool) {
	p := si.step.Parallel
	if len(p.Lanes) < MinLanes || len(p.Lanes) > MaxLanes {
		v.ps.add(path+".lanes", "A parallel needs %d to %d lanes.", MinLanes, MaxLanes)
	}
	seen := map[string]bool{}
	for j := range p.Lanes {
		l := &p.Lanes[j]
		lp := fmt.Sprintf("%s.lanes[%d]", path, j)
		switch {
		case !idRe.MatchString(l.Name):
			v.ps.add(lp+".name", "%q is not a lane name: use lower-case letters, digits and _, starting with a letter.", clip(l.Name, 60))
		case seen[l.Name]:
			v.ps.add(lp+".name", "Another lane of this parallel is called %s already; lane names must be unique in a parallel.", l.Name)
		}
		seen[l.Name] = true
		if len(l.Steps) == 0 {
			v.ps.add(lp+".steps", "A lane needs at least one step.")
		}
		v.stepList(l.Steps, lp+".steps", finally)
	}
	v.exclusiveAcrossLanes(si, path)
}

// exclusiveAcrossLanes refuses two steps of one type in different lanes of
// the parallel at path that give the same literal value to an input the
// catalog marks Exclusive (a comment's marker): each would overwrite what
// the other wrote, in whatever order the lanes happen to run.
func (v *validator) exclusiveAcrossLanes(si *stepInfo, path string) {
	type key struct{ uses, input, value string }
	first := map[key]string{}
	firstLane := map[key]int{}
	for j, l := range si.step.Parallel.Lanes {
		WalkList(StepList{Path: fmt.Sprintf("%s.lanes[%d].steps", path, j), Steps: l.Steps}, func(s *Step, p string) Visit {
			o := v.infos[s]
			if o == nil || o.typ == nil {
				return Continue
			}
			for _, in := range o.typ.Inputs {
				val, ok := s.With[in.Name].(string)
				if !in.Exclusive || !ok || val == "" {
					continue
				}
				k := key{s.Uses, in.Name, val}
				prev, seen := first[k]
				switch {
				case !seen:
					first[k], firstLane[k] = p, j
				case firstLane[k] != j:
					v.ps.add(p+".with."+in.Name, "%s in another lane uses the %s %q too; lanes run side by side, so each would overwrite what the other wrote. Give each its own %s.", prev, in.Name, clip(val, 60), in.Name)
				}
			}
			return Continue
		})
	}
}

func (v *validator) wait(w *Wait, path string, sc scope) {
	if len(w.For) == 0 {
		v.ps.add(path+".for", "List at least one case to wait for.")
	}
	if v.itemLess {
		for _, name := range slices.Sorted(maps.Keys(w.For)) {
			for i, m := range w.For[name] {
				// A dashboard answer is about the run itself, which every run has.
				if m.Of == "" && m.Event != EventDashboardAnswered {
					v.ps.add(fmt.Sprintf("%s.for.%s[%d]", path, clip(name, 60), i), "A run of this workflow has no item, so a wait only sees events on what an earlier step opened or posted: add of, naming that step.")
				}
			}
		}
	}
	v.cases(w.For, path+".for", sc, false)
	switch t := time.Duration(w.Timeout); {
	case t == 0:
		v.ps.add(path+".timeout", "Give the wait a timeout such as 14d; no wait lasts forever.")
	case t < MinWaitTimeout || t > MaxWaitTimeout:
		v.ps.add(path+".timeout", "The timeout must lie between 1m and 365d.")
	}
	if w.OnTimeout != OnTimeoutEnd && w.OnTimeout != OnTimeoutContinue {
		v.ps.add(path+".on_timeout", "on_timeout must be end or continue, not %q.", clip(w.OnTimeout, 40))
	}
	if w.Message != "" {
		switch {
		case len(w.DashboardCases()) == 0:
			v.ps.add(path+".message", "The message is shown above the buttons of the wait's %s cases on the run's page, and this wait has none; "+
				"add a case with {event: %s} or leave the message out.", EventDashboardAnswered, EventDashboardAnswered)
		case utf8.RuneCountInString(w.Message) > MaxWaitMessage:
			v.ps.add(path+".message", "The message may be at most %d characters.", MaxWaitMessage)
		}
		v.value(w.Message, TypeString, Input{}, path+".message", sc)
	}
}

// delay checks a delay's duration, bounded like a wait's timeout.
func (v *validator) delay(d *Delay, path string) {
	switch t := time.Duration(d.Duration); {
	case t == 0:
		v.ps.add(path, "Give the delay a duration such as 2h.")
	case t < MinWaitTimeout || t > MaxWaitTimeout:
		v.ps.add(path, "A delay must lie between 1m and 365d.")
	}
}

func (v *validator) repeat(si *stepInfo, path string) {
	r := si.step.Repeat
	if r.Max < 1 || r.Max > MaxRepeat {
		v.ps.add(path+".max", "max must lie between 1 and %d.", MaxRepeat)
	}
	if len(r.Steps) == 0 {
		v.ps.add(path+".steps", "A repeat needs at least one step.")
	}
	// until runs after an iteration: it sees the whole body, but not the
	// repeat's own outcome.
	end := si.order + 1
	for _, o := range v.infos {
		if o.inside(si) && o.order >= end {
			end = o.order + 1
		}
	}
	inner := scope{steps: true, order: end, ancestors: si.ancestors, arms: si.arms, exclude: si}
	if r.Until != nil {
		v.condition(r.Until, path+".until", inner, 0)
	}
	if v.itemLess && len(r.CancelOn) > 0 {
		v.ps.add(path+".cancel_on", "cancel_on matches events on the run's item, and runs of this workflow have none; leave it out.")
	}
	v.cases(r.CancelOn, path+".cancel_on", scope{steps: true, order: 1 << 30, waitEvent: true}, true)
	v.stepList(r.Steps, path+".steps", false)
}

func (v *validator) end(e *End, path string, sc scope) {
	if !slices.Contains([]string{StateDone, StateFailed, StateCancelled}, e.State) {
		v.ps.add(path+".state", "state must be done, failed or cancelled, not %q.", clip(e.State, 40))
	}
	if !idRe.MatchString(e.Outcome) {
		v.ps.add(path+".outcome", "%q is not an outcome name: use lower-case letters, digits and _.", clip(e.Outcome, 40))
	}
	if utf8.RuneCountInString(e.Reason) > maxReasonLength {
		v.ps.add(path+".reason", "The reason may be at most %d characters.", maxReasonLength)
	}
	v.value(e.Reason, TypeString, Input{}, path+".reason", sc)
}

func (v *validator) condition(c *Condition, path string, sc scope, depth int) {
	kinds := 0
	for _, set := range []bool{c.All != nil, c.Any != nil, c.Not != nil, c.Field != "", c.Ask != ""} {
		if set {
			kinds++
		}
	}
	ops := 0
	for _, set := range []bool{c.Is != nil, c.In != nil, c.Contains != nil, c.Exists != nil, c.Gt != nil, c.Gte != nil, c.Lt != nil, c.Lte != nil} {
		if set {
			ops++
		}
	}
	switch {
	case kinds == 0 && ops == 1:
		v.ps.add(path+".field", "Choose the field this condition checks.")
		return
	case kinds == 0:
		v.ps.add(path, "Choose what this condition checks: a field, a question for the model, or a group (all, any, not).")
		return
	case kinds > 1:
		v.ps.add(path, "A condition is exactly one of all, any, not, a field check or ask.")
		return
	}
	if c.Field == "" && ops > 0 {
		v.ps.add(path, "Comparisons need a field to compare.")
	}
	if c.Ask == "" && c.Threshold != 0 {
		v.ps.add(path+".threshold", "threshold only goes with ask.")
	}
	switch {
	case c.All != nil || c.Any != nil:
		list, key := c.All, "all"
		if c.Any != nil {
			list, key = c.Any, "any"
		}
		if len(list) == 0 {
			v.ps.add(path+"."+key, "%s needs at least one condition.", key)
		}
		for i := range list {
			v.condition(&list[i], fmt.Sprintf("%s.%s[%d]", path, key, i), sc, depth+1)
		}
	case c.Not != nil:
		v.condition(c.Not, path+".not", sc, depth+1)
	case c.Ask != "":
		v.ask(c, path, sc)
	default:
		if ops != 1 {
			v.ps.add(path, "A field check needs exactly one of is, in, contains, exists, gt, gte, lt and lte.")
			return
		}
		t, ok := v.path(c.Field, path+".field", sc)
		if ok {
			v.operator(c, t, path)
		}
	}
}

func (v *validator) ask(c *Condition, path string, sc scope) {
	if !sc.ask {
		v.ps.add(path+".ask", "ask only works in the workflow's if: the answer is asked once per run and kept.")
		return
	}
	v.asks++
	if v.asks == maxAsks+1 {
		v.ps.add(path+".ask", "A workflow may ask at most %d questions.", maxAsks)
	}
	switch {
	case strings.TrimSpace(c.Ask) == "":
		v.ps.add(path+".ask", "%s", askMissing)
	case utf8.RuneCountInString(c.Ask) > maxAskLength:
		v.ps.add(path+".ask", "A question may be at most %d characters.", maxAskLength)
	case strings.Contains(c.Ask, "{{"):
		v.ps.add(path+".ask", "A question must be written out: the decision sees the item on its own, fenced as untrusted.")
	}
	if c.Threshold <= 0 || c.Threshold > 1 {
		v.ps.add(path+".threshold", "threshold must be above 0 and at most 1.")
	}
}

func (v *validator) operator(c *Condition, t vtype, path string) {
	// Data from outside may be compared with anything; a value of another
	// type at run time just makes the check false.
	open := func(t string) bool { return t == TypeAny || t == TypeData }
	scalar := func(val any, p string, elem vtype) {
		switch x := val.(type) {
		case nil:
			return
		case string:
			switch {
			case strings.Contains(x, "{{"):
				v.comparedTemplate(x, p)
			case !open(elem.name) && !slices.Contains([]string{TypeString, TypeLogin, TypeBranch, TypeRepository}, elem.name):
				v.ps.add(p, "%s is %s, so compare it with %s, not text.", c.Field, typeWord(elem.name), typeWord(elem.name))
			case len(elem.enum) > 0 && !slices.ContainsFunc(elem.enum, func(e string) bool { return strings.EqualFold(e, x) }):
				v.ps.add(p, "%s is one of %s, never %q.", c.Field, strings.Join(elem.enum, ", "), clip(x, 40))
			}
		case bool:
			if elem.name != TypeBoolean && !open(elem.name) {
				v.ps.add(p, "%s is %s, not true or false.", c.Field, typeWord(elem.name))
			}
		default:
			if elem.name != TypeNumber && elem.name != TypeInteger && !open(elem.name) {
				v.ps.add(p, "%s is %s, not a number.", c.Field, typeWord(elem.name))
			}
		}
	}
	listy, _ := elemOf(t.name)
	compare := listy == "" && (t.fields == nil) && textual(t.name)
	switch {
	case c.Is != nil, c.In != nil:
		if !compare {
			v.ps.add(path+".field", "%s is %s; is and in compare text, numbers and booleans (use contains for lists).", c.Field, typeWord(t.name))
			return
		}
		if c.Is != nil {
			scalar(c.Is.V, path+".is", t)
		}
		if c.In != nil && len(c.In) == 0 {
			v.ps.add(path+".in", "in needs at least one value.")
		}
		for i, x := range c.In {
			scalar(x, fmt.Sprintf("%s.in[%d]", path, i), t)
		}
	case c.Contains != nil:
		switch k, e := elemOf(t.name); {
		case k == "list":
			scalar(c.Contains.V, path+".contains", vtype{name: e})
		case open(t.name):
			// It may be a list at run time, which can hold any scalar.
			scalar(c.Contains.V, path+".contains", t)
		case t.name == TypeString:
			if s, ok := c.Contains.V.(string); ok && strings.Contains(s, "{{") {
				v.comparedTemplate(s, path+".contains")
			} else if !ok {
				v.ps.add(path+".contains", "%s is text, so contains takes text.", c.Field)
			}
		default:
			v.ps.add(path+".field", "%s is %s; contains needs a list or text.", c.Field, typeWord(t.name))
		}
	case c.Exists != nil:
	default:
		if t.name != TypeNumber && t.name != TypeInteger && !open(t.name) {
			v.ps.add(path+".field", "%s is %s; gt, gte, lt and lte compare numbers.", c.Field, typeWord(t.name))
		}
	}
}

// comparedTemplate refuses a template as a compared value: conditions
// compare literally, so the check would always be false. Settings are
// expanded by now, and Expand already reported any that are unknown.
func (v *validator) comparedTemplate(s, path string) {
	refs := References(s)
	if len(refs) > 0 && !slices.ContainsFunc(refs, func(r string) bool { return !IsSettingField(r) }) {
		return
	}
	v.ps.add(path, "A condition can only compare with a value you write out or a setting, not with a template.")
}

func typeWord(t string) string {
	switch t {
	case TypeString:
		return "text"
	case TypeInteger:
		return "a whole number"
	case TypeNumber:
		return "a number"
	case TypeBoolean:
		return "true or false"
	case TypeLogin:
		return "a login"
	case TypeAny:
		return "any value"
	case TypeData:
		return "data from outside"
	}
	if k, e := elemOf(t); k == "list" {
		return "a list of " + strings.TrimPrefix(typeWord(e), "a ")
	} else if k == "map" {
		return "a mapping of names to " + strings.TrimPrefix(typeWord(e), "a ")
	}
	return "a " + t
}

// path resolves a template or field path in sc to its type.
func (v *validator) path(p, at string, sc scope) (vtype, bool) {
	if !pathRe.MatchString(p) {
		v.ps.add(at, "%q is not a path such as steps.plan.summary.", clip(p, 60))
		return vtype{}, false
	}
	segs := strings.Split(p, ".")
	var t vtype
	rest := segs[1:]
	switch segs[0] {
	case "event":
		t = vtype{name: "event"}
		if v.itemLess && !sc.waitEvent {
			t = v.itemLessEvent()
		}
	case "item":
		if v.itemLess {
			v.ps.add(at, "Runs of this workflow have no item: its triggers (a webhook, a schedule, a form) are about no issue or pull request. Read event instead.")
			return vtype{}, false
		}
		t = vtype{name: v.itemType()}
	case "settings":
		// Expand put every setting in place and named every reference it
		// could not fill.
		return vtype{}, false
	case "steps":
		if len(segs) < 2 {
			v.ps.add(at, "Name the step: steps.<id>.")
			return vtype{}, false
		}
		si, ok := v.ids[segs[1]]
		if !ok {
			v.ps.add(at, "No step has the id %q.%s", segs[1], v.idHint(segs[1], sc))
			return vtype{}, false
		}
		if msg := v.reachable(si, sc); msg != "" {
			v.ps.add(at, "%s", msg)
			return vtype{}, false
		}
		t, rest = v.record(si), segs[2:]
	case "loop":
		in := sc.innermost()
		if in == nil || sc.finally {
			v.ps.add(at, "loop only exists inside a repeat.")
			return vtype{}, false
		}
		switch {
		case len(segs) == 2 && segs[1] == "index":
			return vtype{name: TypeInteger}, true
		case len(segs) >= 3 && segs[1] == "previous":
			si, ok := v.ids[segs[2]]
			if !ok {
				v.ps.add(at, "No step has the id %q.", segs[2])
				return vtype{}, false
			}
			if !si.inside(in) {
				v.ps.add(at, "loop.previous reads steps of the repeat %s, and %s is not one of them.", in.step.ID, segs[2])
				return vtype{}, false
			}
			if si.step.End != nil {
				v.ps.add(at, "The step %s ends the run; there is nothing to read from it.", segs[2])
				return vtype{}, false
			}
			t, rest = v.record(si), segs[3:]
		default:
			v.ps.add(at, "loop has index and previous.<id>.")
			return vtype{}, false
		}
	case "run":
		if !sc.steps {
			v.ps.add(at, "run is only available in steps.")
			return vtype{}, false
		}
		t = vtype{name: "run", fields: map[string]vtype{"id": {name: TypeString}, "url": {name: TypeString}}}
		ended := map[string]vtype{
			"state":   {name: TypeString, enum: []string{StateDone, StateFailed, StateCancelled}},
			"outcome": {name: TypeString},
			"reason":  {name: TypeString},
			"step":    {name: TypeString},
			"uses":    {name: TypeString},
			"event":   {name: "event"},
		}
		if sc.finally {
			maps.Copy(t.fields, ended)
		} else if len(rest) > 0 {
			if _, ok := ended[rest[0]]; ok {
				v.ps.add(at, "run.%s is only available in finally; other steps can use run.id and run.url.", rest[0])
				return vtype{}, false
			}
		}
	default:
		v.ps.add(at, "%s is not something a workflow can read; paths start with event, item, steps, loop, run or settings.", segs[0])
		return vtype{}, false
	}
	walked := segs[0]
	switch segs[0] {
	case "steps":
		walked = "steps." + segs[1]
	case "loop":
		walked = "loop.previous." + segs[2]
	}
	for _, s := range rest {
		f, ok, lookable := v.c.field(t, s)
		if !lookable {
			v.ps.add(at, "%s is %s, which cannot be looked into.", walked, typeWord(t.name))
			return vtype{}, false
		}
		if !ok {
			v.ps.add(at, "%s has no field %s.%s", walked, s, v.fieldHint(t, walked, s))
			return vtype{}, false
		}
		t, walked = f, walked+"."+s
	}
	return t, true
}

// itemType is what the triggers say the run's item is: issue or pull when
// they all agree, item otherwise.
func (v *validator) itemType() string {
	kind := ""
	for _, l := range v.d.Listeners() {
		t := l.Match
		k := t.On
		if t.Event != "" {
			et, _ := v.c.Event(t.Event)
			k = et.Item
		}
		if k != OnIssue && k != OnPull || (kind != "" && kind != k) {
			return "item"
		}
		kind = k
	}
	if kind == "" {
		return "item"
	}
	return kind
}

// record is the type of steps.<id>.
func (v *validator) record(si *stepInfo) vtype {
	f := map[string]vtype{"state": {name: TypeString, enum: []string{"done", "skipped", "failed"}}}
	s := si.step
	switch {
	case s.Wait != nil:
		outs := slices.Sorted(maps.Keys(s.Wait.For))
		if s.Wait.OnTimeout == OnTimeoutContinue {
			outs = append(outs, OutcomeTimeout)
		}
		f["outcome"] = vtype{name: TypeString, enum: outs}
		f["event"] = vtype{name: "event"}
	case s.Delay != nil:
		f["outcome"] = vtype{name: TypeString, enum: []string{OutcomeElapsed}}
	case s.Repeat != nil:
		f["outcome"] = vtype{name: TypeString, enum: []string{OutcomeUntil, OutcomeMax}}
		f["iterations"] = vtype{name: TypeInteger}
	case s.Branch != nil:
		var outs []string
		for _, c := range s.Branch.Cases {
			outs = append(outs, c.Name)
		}
		if len(s.Branch.Else) > 0 {
			outs = append(outs, OutcomeElse)
		}
		f["outcome"] = vtype{name: TypeString, enum: outs}
	case si.typ != nil:
		if len(si.typ.Outcomes) > 0 {
			f["outcome"] = vtype{name: TypeString, enum: si.typ.Outcomes}
		}
		for _, o := range si.typ.Outputs {
			if o.Requires == nil || o.Requires.met(si.typ, s.With) {
				f[o.Name] = vtype{name: o.Type, enum: o.Enum}
			}
		}
		if si.typ.DynamicOutput != "" {
			f["output"] = schemaType(s.With[si.typ.DynamicOutput])
			// Only an editing agent changes files.
			if tools, _ := s.With["tools"].(string); !AgentEdits(tools) {
				delete(f, "changes")
			}
		}
	}
	return vtype{name: "step", fields: f}
}

var schemaTypes = []string{TypeString, TypeInteger, TypeNumber, TypeBoolean, "list<string>"}

// reservedOutput is a field name an agent's output may not declare: the
// runner strips a result's decisions block, which only it may write.
const reservedOutput = "decisions"

// MaxOutputFields bounds an agent step's declared output: at the kit's text
// bound per field, the fields stay within what the engine stores for a
// step (kit.MaxAgentFields is the same number).
const MaxOutputFields = 20

func schemaType(v any) vtype {
	t := vtype{name: "output", fields: map[string]vtype{}}
	m, _ := v.(map[string]any)
	for k, x := range m {
		if s, ok := x.(string); ok && slices.Contains(schemaTypes, s) {
			t.fields[k] = vtype{name: s}
		}
	}
	return t
}

func (v *validator) with(si *stepInfo, path string, sc scope) {
	st, s := si.typ, si.step
	v.inputs(st.ID, st.Inputs, s.With, path, sc)
	// Go by the inputs, not the step id, so any step type with a workspace or
	// a context input (such as decide.ask) gets these checks.
	if _, ok := st.Input("workspace"); ok {
		v.agentWorkspace(si, path)
	}
	if hasAgentContext(st) {
		v.contextEntries(si, path)
	}
	switch st.ID {
	case "triage.run":
		if nonEmptyList(s.With["label_allowlist"]) && nonEmptyList(s.With["label_denylist"]) {
			v.ps.add(path+".with", "label_allowlist and label_denylist cannot both be set; use one of them.")
		}
	case "workflow.start":
		if w, _ := s.With["workflow"].(string); strings.EqualFold(w, v.d.Name) {
			v.ps.add(path+".with.workflow", "A workflow cannot start itself.")
		}
	case CallStep:
		v.call(si, path, sc)
	}
}

// inputs checks with, the inputs given to owner (a step type's id or an
// event's name), against ins, the inputs owner declares.
func (v *validator) inputs(owner string, ins []Input, with map[string]any, path string, sc scope) {
	v.unknownInputs(owner, ins, with, path)
	for _, in := range ins {
		val, ok := with[in.Name]
		p := path + ".with." + in.Name
		if !ok {
			if in.Required && in.Default == nil {
				v.ps.add(p, "The input %s is required (%s).", in.Name, strings.TrimSuffix(in.Description, "."))
			}
			continue
		}
		if in.Literal || in.Verbatim {
			if !in.Verbatim && hasTemplate(val) {
				if in.Type == TypeRepository {
					v.ps.add(p, "%s must be written out as account:owner/name, such as github:oakestra/docs, not filled from a template: where a step reads or writes is configuration, so text from an issue or a model can never move it.", in.Name)
				} else {
					v.ps.add(p, "%s must be written out, not filled from a template: it decides where the step writes, on whose word it acts or what the model trusts.", in.Name)
				}
				continue
			}
		}
		v.value(val, in.Type, in, p, sc)
	}
}

func (v *validator) unknownInputs(owner string, ins []Input, with map[string]any, path string) {
	for _, name := range slices.Sorted(maps.Keys(with)) {
		if _, ok := inputNamed(ins, name); !ok {
			names := make([]string, len(ins))
			for i, in := range ins {
				names[i] = in.Name
			}
			v.ps.add(path+".with."+clip(name, 60), "%q is not an input of %s.%s It takes %s.", clip(name, 60), owner, didYouMean(name, names), strings.Join(names, ", "))
		}
	}
}

func nonEmptyList(v any) bool {
	l, ok := v.([]any)
	return ok && len(l) > 0
}

// hasTemplate reports whether any string in v contains "{{".
func hasTemplate(v any) bool {
	switch t := v.(type) {
	case string:
		return strings.Contains(t, "{{")
	case []any:
		return slices.ContainsFunc(t, hasTemplate)
	case map[string]any:
		for _, x := range t {
			if hasTemplate(x) {
				return true
			}
		}
	}
	return false
}

// value checks val against type t; in carries the input's bounds and
// formats (zero for values that are not inputs).
func (v *validator) value(val any, t string, in Input, path string, sc scope) {
	if s, ok := val.(string); ok && !in.Verbatim {
		parts, err := parseTemplate(s)
		if err != nil {
			v.ps.add(path, "%s", sentence(err.Error()))
			return
		}
		if p, ok := exactPath(parts); ok {
			got, ok := v.path(p, path, sc)
			switch {
			case !ok:
			case !assignable(got.name, t):
				v.ps.add(path, "This expects %s, but %s is %s.%s", typeWord(t), p, typeWord(got.name), typeHint(got.name, t))
			case got.name == TypeData && (len(in.Enum) > 0 || in.Format != ""):
				v.ps.add(path, "%s is data from outside, which never decides a value from a fixed list or a name such as a label; write the value out.", p)
			}
			return
		}
		templated := false
		for _, pt := range parts {
			if pt.path == "" {
				continue
			}
			templated = true
			if got, ok := v.path(pt.path, path, sc); ok && !textual(got.name) {
				v.ps.add(path, "%s is %s, which cannot be placed inside text.", pt.path, typeWord(got.name))
			}
		}
		if templated {
			if len(in.Enum) > 0 || in.Format == FormatLabel {
				for _, pt := range parts {
					if pt.path == "" {
						continue
					}
					if got, ok := v.path(pt.path, path, sc); ok && got.name == TypeData {
						v.ps.add(path, "%s is data from outside, which never decides a value from a fixed list or a name such as a label; write the value out.", pt.path)
					}
				}
			}
			if !assignable(TypeString, t) {
				v.ps.add(path, "This expects %s; text with templates in it is only text.%s", typeWord(t), typeHint(TypeString, t))
			}
			if in.MaxLength > 0 && utf8.RuneCountInString(s) > in.MaxLength {
				v.ps.add(path, "This may be at most %d characters.", in.MaxLength)
			}
			return
		}
	}
	v.literal(val, t, in, path, sc)
}

func (v *validator) literal(val any, t string, in Input, path string, sc scope) {
	bad := func() { v.ps.add(path, "This expects %s, not %s.", typeWord(t), describe(val)) }
	if val == nil {
		v.ps.add(path, "This needs a value; leave the input out to get its default.")
		return
	}
	if k, e := elemOf(t); k != "" {
		elemIn := Input{Enum: in.Enum, MaxLength: in.MaxLength, Format: in.Format, Verbatim: in.Verbatim}
		switch x := val.(type) {
		case []any:
			if k != "list" {
				bad()
				return
			}
			if in.MaxItems > 0 && len(x) > in.MaxItems {
				v.ps.add(path, "This may list at most %d entries.", in.MaxItems)
			}
			for i, e2 := range x {
				// An empty entry means nothing in a list of names; only a
				// single label input may be empty to turn itself off.
				if str, ok := e2.(string); ok && str == "" && in.Format == FormatLabel {
					v.ps.add(fmt.Sprintf("%s[%d]", path, i), "This is not a label name: it is empty.")
					continue
				}
				v.value(e2, e, elemIn, fmt.Sprintf("%s[%d]", path, i), sc)
			}
		case map[string]any:
			if k != "map" {
				bad()
				return
			}
			if in.MaxItems > 0 && len(x) > in.MaxItems {
				v.ps.add(path, "This may name at most %d entries.", in.MaxItems)
			}
			for _, key := range slices.Sorted(maps.Keys(x)) {
				if strings.TrimSpace(key) == "" || utf8.RuneCountInString(key) > MaxLabelLength || !plainLine(key) {
					v.ps.add(path, "%q is not a name of 1 to %d characters on one line.", clip(key, 40), MaxLabelLength)
				}
				v.value(x[key], e, Input{MaxLength: in.MaxLength, Format: in.Format, Verbatim: in.Verbatim}, path+"."+clip(key, 60), sc)
			}
		default:
			bad()
		}
		return
	}
	switch t {
	case TypeString, TypeLogin, TypeRepository:
		s, ok := val.(string)
		if !ok {
			bad()
			return
		}
		limit := in.MaxLength
		if limit == 0 {
			limit = maxTextLength
		}
		if utf8.RuneCountInString(s) > limit {
			v.ps.add(path, "This may be at most %d characters.", limit)
		}
		if len(in.Enum) > 0 && !slices.Contains(in.Enum, s) {
			v.ps.add(path, "This must be one of %s, not %q.", strings.Join(in.Enum, ", "), clip(s, 40))
		}
		switch {
		case t == TypeLogin && !validLogin(s):
			v.ps.add(path, "%q is not a login such as \"alice\".", clip(s, 40))
		case t == TypeRepository:
			if _, _, _, err := ParseRepository(s); err != nil {
				v.ps.add(path, "%s", sentence(err.Error()))
			}
		}
		v.format(s, in.Format, path)
	case TypeInteger, TypeNumber:
		var f float64
		switch n := val.(type) {
		case int64:
			f = float64(n)
		case float64:
			if t == TypeInteger {
				v.ps.add(path, "This expects a whole number.")
				return
			}
			f = n
		default:
			bad()
			return
		}
		if (in.Min != nil && f < *in.Min) || (in.Max != nil && f > *in.Max) {
			v.ps.add(path, "This must lie between %s and %s.", bound(in.Min, "-"), bound(in.Max, "-"))
		}
	case TypeBoolean:
		if _, ok := val.(bool); !ok {
			bad()
		}
	case TypeSchema:
		m, ok := val.(map[string]any)
		if !ok {
			bad()
			return
		}
		if len(m) > MaxOutputFields {
			v.ps.add(path, "An output may declare at most %d fields.", MaxOutputFields)
		}
		for _, k := range slices.Sorted(maps.Keys(m)) {
			s, _ := m[k].(string)
			switch {
			case !idRe.MatchString(k):
				v.ps.add(path+"."+clip(k, 60), "%q is not a field name: use lower-case letters, digits and _, starting with a letter.", clip(k, 60))
			case k == reservedOutput:
				v.ps.add(path+"."+k, "%s is reserved for the decision model's answers; give the field another name.", k)
			}
			if !slices.Contains(schemaTypes, s) {
				v.ps.add(path+"."+clip(k, 60), "A field's type is one of %s.", strings.Join(schemaTypes, ", "))
			}
		}
	case TypeFields:
		_, fps := ParseFields(val, path)
		v.ps = append(v.ps, fps...)
	case TypeAny:
	case TypeData:
		// Any JSON goes out as it is; text in it may place values, which
		// keep their JSON type when a string is one template alone.
		switch x := val.(type) {
		case map[string]any:
			for _, k := range slices.Sorted(maps.Keys(x)) {
				v.value(x[k], TypeData, Input{}, path+"."+clip(k, 60), sc)
			}
		case []any:
			for i, e := range x {
				v.value(e, TypeData, Input{}, fmt.Sprintf("%s[%d]", path, i), sc)
			}
		}
	default:
		// Objects and branches only come from steps and events.
		v.ps.add(path, "This expects %s, which only a template such as {{ steps.<id>.<output> }} can give.", typeWord(t))
	}
}

func bound(f *float64, none string) string {
	if f == nil {
		return none
	}
	return fmt.Sprintf("%g", *f)
}

// Formats of literal text inputs.
const (
	FormatLabel = "label"
	// FormatInstruction is a few lines of text for the model: not blank,
	// line breaks and tabs allowed, no other control characters.
	FormatInstruction  = "instruction"
	FormatPathPrefix   = "path_prefix"
	FormatBranchPrefix = "branch_prefix"
	// FormatIntegration names an HTTP integration and FormatChat a chat
	// one (Slack, Mattermost, Discord). Only the server knows which exist;
	// the engine checks the name and the kind when a workflow is saved.
	FormatIntegration = "integration"
	FormatChat        = "chat_integration"
)

// MaxIntegrationName bounds an integration's name in a workflow.
const MaxIntegrationName = 100

func (v *validator) format(s, f, path string) {
	switch f {
	case FormatIntegration, FormatChat:
		if strings.TrimSpace(s) == "" || strings.TrimSpace(s) != s || !plainLine(s) || utf8.RuneCountInString(s) > MaxIntegrationName {
			v.ps.add(path, "%q is not a service's name: one line of 1 to %d characters, as it is called under Integrations.", clip(s, 40), MaxIntegrationName)
		}
	case FormatLabel:
		if s != "" && (strings.TrimSpace(s) == "" || !plainLine(s)) {
			v.ps.add(path, "%q is not a label name: one line, not only spaces.", clip(s, 40))
		}
	case FormatInstruction:
		if strings.TrimSpace(s) == "" || strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) {
			v.ps.add(path, "This is not an instruction: it is blank or holds control characters.")
		}
	case FormatPathPrefix:
		p := strings.TrimSuffix(s, "/")
		if utf8.RuneCountInString(s) > maxPathPrefixLength || p == "" || strings.HasPrefix(p, "/") || !plainLine(p) ||
			slices.ContainsFunc(strings.Split(p, "/"), func(seg string) bool { return seg == "" || seg == "." || seg == ".." }) {
			v.ps.add(path, "%q is not a path relative to the repository root such as \".github/\" or \"go.mod\".", clip(s, 40))
		}
	case FormatBranchPrefix:
		if !validBranchPrefix(s) {
			v.ps.add(path, `%q does not make a valid branch name with "issue-<number>" after it; use something like "oakassistant/" or "bot-".`, clip(s, 40))
		}
	}
}

// validBranchPrefix follows git's ref name rules for prefix+"issue-1".
func validBranchPrefix(p string) bool {
	name := p + "issue-1"
	if strings.HasPrefix(name, "/") || strings.HasPrefix(name, "-") || strings.Contains(name, "..") ||
		strings.Contains(name, "//") || strings.Contains(name, "@{") || strings.ContainsAny(name, " ~^:?*[\\") || !plainLine(name) {
		return false
	}
	for seg := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(seg, ".") || strings.HasSuffix(seg, ".lock") {
			return false
		}
	}
	return true
}

// hasAgentContext tells a step type with the agent's context input: the
// input of that name whose values are AgentContext.
func hasAgentContext(st *StepType) bool {
	for _, in := range st.Inputs {
		if in.Name == "context" && slices.Equal(in.Enum, AgentContext) {
			return true
		}
	}
	return false
}

// contextEntries checks the entries of a context input: there is an item
// to fetch them from, each is fetched once, and the diff only exists on pull
// requests.
func (v *validator) contextEntries(si *stepInfo, path string) {
	if v.itemLess && nonEmptyList(si.step.With["context"]) {
		instead := "place what the question needs under about"
		if _, ok := si.typ.Input("prompt"); ok {
			instead = "place what the model needs into the prompt"
		}
		v.ps.add(path+".with.context", "Runs of this workflow have no item, so there is no context to fetch; leave context out "+
			"and %s with templates such as {{ event.body }}.", instead)
	}
	list, _ := si.step.With["context"].([]any)
	seen := map[string]bool{}
	for i, x := range list {
		c, _ := x.(string)
		p := fmt.Sprintf("%s.with.context[%d]", path, i)
		if seen[c] {
			v.ps.add(p, "%s is listed twice; list it once.", c)
		}
		seen[c] = true
		if c == ContextDiff && v.itemType() == OnIssue {
			v.ps.add(p, "item.diff only exists on pull requests, and every trigger of this workflow is on issues. Remove it, or trigger on pull requests.")
		}
	}
}

// idHint says which step ids a reference could have meant: the closest
// one, and the ids of the steps that can be read from sc.
func (v *validator) idHint(id string, sc scope) string {
	var readable []string
	for name, si := range v.ids {
		if v.reachable(si, sc) == "" {
			readable = append(readable, name)
		}
	}
	sort.Strings(readable)
	if len(readable) == 0 {
		return " No step this one can read has an id; give the step you mean an id, such as id: write, and refer to it as steps.write."
	}
	return didYouMean(id, readable) + " The steps this one can read are " + strings.Join(readable, ", ") + "."
}

// fieldHint says what a path could have named instead of a missing field.
func (v *validator) fieldHint(t vtype, walked, name string) string {
	if t.name == "step" && name == "changes" {
		return " Only an agent step with tools: edit or edit_run changes files; set tools on the step " + strings.TrimPrefix(walked, "steps.") + "."
	}
	if t.name == "step" {
		id := walked[strings.LastIndex(walked, ".")+1:]
		if si := v.ids[id]; si != nil && si.typ != nil {
			for _, o := range si.typ.Outputs {
				if o.Name == name && o.Requires != nil {
					return fmt.Sprintf(" The step %s only gives %s with %s: %s.", id, name, o.Requires.Input, o.Requires.Value)
				}
			}
		}
	}
	if t.name == "output" {
		names := slices.Sorted(maps.Keys(t.fields))
		if len(names) == 0 {
			return " The step declares no output; add it to the step, such as output: {" + name + ": string}."
		}
		return didYouMean(name, names) + " Declare it under the step's output, which has " + strings.Join(names, ", ") + "."
	}
	var names []string
	if t.fields != nil {
		names = slices.Sorted(maps.Keys(t.fields))
	} else if o, ok := v.c.object(t.name); ok {
		for _, f := range o.Fields {
			names = append(names, f.Name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return didYouMean(name, names) + " It has " + strings.Join(names, ", ") + "."
}

// typeHint explains the type rules where a mismatch is common.
func typeHint(from, to string) string {
	switch {
	case (to == TypeLogin || to == TypeBranch) && from == TypeString:
		return " Text written by a model or a person never decides whom a step acts on or where it pushes: write the value out, or take it from a field of that type such as item.author."
	case to == "changes":
		return " Use the changes output of an agent step with tools: edit, such as {{ steps.write.changes }}."
	case textual(to) && !textual(from):
		return " Pick a field of it instead, such as " + fieldExample(from) + "."
	}
	return ""
}

func fieldExample(t string) string {
	switch t {
	case "item", OnIssue, OnPull:
		return "item.title"
	case "comment":
		return "steps.<id>.comment.url"
	}
	return "steps.<id>.<output>"
}

// didYouMean names the option closest to s when it is a likely typo.
func didYouMean(s string, options []string) string {
	best, bestD := "", 0
	for _, o := range options {
		d := editDistance(strings.ToLower(s), strings.ToLower(o))
		if o != s && (best == "" || d < bestD) {
			best, bestD = o, d
		}
	}
	if best == "" || bestD > max(1, min(3, len(s)/3)) {
		return ""
	}
	return " Did you mean " + best + "?"
}

// editDistance is the optimal string alignment distance of a and b in
// runes: Levenshtein plus swapped neighbours, the most common typo.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	d := make([][]int, len(ra)+1)
	for i := range d {
		d[i] = make([]int, len(rb)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(ra); i++ {
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(ra)][len(rb)]
}
