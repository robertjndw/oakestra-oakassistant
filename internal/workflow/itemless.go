package workflow

import (
	"maps"
	"strings"
)

// Workspace values of the agent step: a checkout of a repository, or none
// at all (the model works on the prompt alone, with no tool but finish).
const (
	WorkspaceRepository = "repository"
	WorkspaceNone       = "none"
)

// AgentWorkspace is the workspace input of an agent step as written in with,
// WorkspaceRepository when left out.
func AgentWorkspace(with map[string]any) string {
	if w, _ := with["workspace"].(string); w != "" {
		return w
	}
	return WorkspaceRepository
}

// IsItemLess reports whether runs of d have no repository and no item:
// every trigger is on an event of the catalog without one (EventType.HasItem
// false). Validate refuses a definition whose triggers mix both kinds.
func IsItemLess(d *Definition, c *Catalog) bool { return itemLessIn(d, c) }

func itemLessIn(d *Definition, c *Catalog) bool {
	if len(d.Triggers) == 0 {
		return false
	}
	for _, t := range d.Triggers {
		et, ok := c.Event(t.Event)
		if t.Command != "" || !ok || et.HasItem() {
			return false
		}
	}
	return true
}

// itemLessRules are the rules of a workflow whose runs have no item, and the
// rule that a workflow's triggers do not mix the two kinds.
func (v *validator) itemLessRules() {
	d := v.d
	with, without := 0, 0
	for _, t := range d.Triggers {
		if et, ok := v.c.Event(t.Event); ok && t.Command == "" && !et.HasItem() {
			without++
		} else if t.Command != "" || ok {
			with++
		}
	}
	if with > 0 && without > 0 {
		v.ps.add("triggers", "A workflow's triggers are either all about an issue or pull request (forge events, commands, "+
			"workflow.started) or all without one (webhook.received, schedule.due, manual.started), since its steps either have "+
			"an item to work on or not. Split this workflow in two.")
		return
	}
	if !v.itemLess {
		return
	}
	if len(d.Repositories) > 0 {
		v.ps.add("repositories", "A workflow whose triggers have no item listens to no repository; leave repositories out and "+
			"name the repository on each step that needs one (its repository input).")
	}
	if len(d.CancelOn) > 0 {
		v.ps.add("cancel_on", "cancel_on matches events on the run's item, and runs of this workflow have none; leave it out.")
	}
	if d.OncePer != OncePerEvent {
		v.ps.add("once_per", "once_per %s needs an item, and runs of this workflow have none: each event starts its own run, so leave once_per out.", clip(d.OncePer, 40))
	}
}

// itemLessEvent is the type of event in a workflow without an item: the
// name and the fields of every trigger's event. A field one trigger has and
// another lacks is missing in the other's runs, which the missing-value
// rules handle like any missing value.
func (v *validator) itemLessEvent() vtype {
	fields := map[string]vtype{"name": {name: TypeString}}
	for _, t := range v.d.Triggers {
		et, ok := v.c.Event(t.Event)
		if !ok {
			continue
		}
		for _, f := range et.Fields {
			ft := vtype{name: f.Type, enum: f.Enum}
			if f.Type == TypeForm {
				ft = formType(et, t, fields[f.Name])
			}
			fields[f.Name] = ft
		}
	}
	return vtype{name: "event", fields: fields}
}

// formType is the type of a form's values: one field per declared field of
// the trigger's fields input, merged into what other triggers declared.
func formType(et EventType, t Match, prev vtype) vtype {
	out := vtype{name: "inputs", fields: map[string]vtype{}}
	maps.Copy(out.fields, prev.fields)
	for _, in := range et.Inputs {
		if in.Type != TypeFields {
			continue
		}
		fs, _ := ParseFields(t.With[in.Name], "")
		for _, f := range fs {
			out.fields[f.Name] = f.ValueType()
		}
	}
	return out
}

// needs refuses, in a workflow without an item, a step type that works on
// the run's item, and one that needs a repository without its repository
// input naming one. An agent without a workspace needs no repository.
func (v *validator) needs(si *stepInfo, path string) {
	st, s := si.typ, si.step
	switch st.Needs {
	case NeedsItem:
		if _, has := st.Input("on"); has && s.With["on"] != nil {
			return
		}
		hint := ""
		if _, has := st.Input("on"); has {
			hint = " Name what it acts on under on, such as {{ steps.open.pull }}."
		}
		v.ps.add(path+".uses", "%s works on the run's issue or pull request, and runs of this workflow have none: its triggers "+
			"(a webhook, a schedule, a form) are about no item.%s", st.ID, hint)
	case NeedsRepository:
		if _, has := st.Input("workspace"); has && st.Kind == KindAgent && AgentWorkspace(s.With) == WorkspaceNone {
			return
		}
		var name string
		for _, in := range st.Inputs {
			if in.Type == TypeRepository {
				name = in.Name
			}
		}
		if name == "" {
			v.ps.add(path+".uses", "%s needs the run's repository, and runs of this workflow have none.", st.ID)
			return
		}
		if r, _ := s.With[name].(string); strings.TrimSpace(r) == "" {
			hint := ""
			if st.Kind == KindAgent {
				hint = " An agent that needs no repository takes workspace: none instead."
			}
			v.ps.add(path+".with", "%s needs a repository, and runs of this workflow have none: name it under %s, such as "+
				"github:oakestra/docs.%s", st.ID, name, hint)
		}
	}
}

// agentWorkspace checks the agent step's workspace against its other
// inputs: without a workspace there is nothing to check out, no tool but
// finish and, in a run without an item, no item to fetch context from.
func (v *validator) agentWorkspace(si *stepInfo, path string) {
	with := si.step.With
	ws := AgentWorkspace(with)
	if ws != WorkspaceNone {
		if _, set := with["context"]; set && v.itemLess && nonEmptyList(with["context"]) {
			v.ps.add(path+".with.context", "Runs of this workflow have no item, so there is no context to fetch; leave context out "+
				"and place what the model needs into the prompt with templates such as {{ event.body }}.")
		}
		return
	}
	if _, set := with["repository"]; set {
		v.ps.add(path+".with.repository", "An agent with workspace: none checks nothing out, so it takes no repository; set workspace: repository to work on one.")
	}
	if t, _ := with["tools"].(string); t != "" && t != AgentToolsRead {
		v.ps.add(path+".with.tools", "An agent with workspace: none has no files to read, change or run, so it has no tools but finish; leave tools out.")
	}
	if v.itemLess && nonEmptyList(with["context"]) {
		v.ps.add(path+".with.context", "Runs of this workflow have no item, so there is no context to fetch; leave context out "+
			"and place what the model needs into the prompt with templates such as {{ event.body }}.")
	}
}
