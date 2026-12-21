package workflow

import (
	"slices"
	"strings"
)

// CallStep is the step type that starts another workflow through its form
// and hands it values (steps.CallWorkflow; this package names no step type
// otherwise, but the values a call hands over are judged here, where the
// type rules live).
const CallStep = "workflow.call"

// Call is one workflow.call step of a definition: the workflow it names and
// the values it hands over, typed as Validate types them at the step's
// place. The engine judges a call against its target's form (CheckCall),
// which only it can read.
type Call struct {
	// Path is the step's path, such as steps[2].
	Path     string
	Workflow string
	Inputs   []CallValue
}

// CallValue is one entry of a call's inputs.
type CallValue struct {
	// Field is the form field it fills; Path is where it is written, such as
	// steps[2].with.inputs.title.
	Field string
	Path  string
	// Value is the value as written. Literal is set when it holds no
	// template, so the form's own check judges it as it is.
	Value   any
	Literal bool
	// Ref is the path of a value that is exactly one template, and Type its
	// type; text with templates in it has Type string and no Ref. Type is ""
	// when the reference is unknown (Validate names it).
	Ref  string
	Type string
	// Data marks a value that places data from outside (a webhook's body),
	// whole or inside text.
	Data bool
}

// Calls lists the workflow.call steps of d in document order. Call it on a
// definition that passed Validate; its paths are those of d's expansion,
// which ExpandTraced translates back.
func Calls(d *Definition, c *Catalog) []Call {
	x, _, _ := expand(d, c)
	if x == nil {
		return nil
	}
	v := &validator{c: c, d: x, ids: map[string]*stepInfo{}, infos: map[*Step]*stepInfo{}, itemLess: itemLessIn(x, c)}
	v.index()
	v.definition()
	return v.calls
}

// call checks a workflow.call step's inputs as far as the step alone can
// say (the keys are field names, not too many) and records what each value
// is for CheckCall. The values themselves were checked as data already,
// which every value fits.
func (v *validator) call(si *stepInfo, path string, sc scope) {
	s := si.step
	name, _ := s.With["workflow"].(string)
	if strings.EqualFold(name, v.d.Name) {
		v.ps.add(path+".with.workflow", "A workflow cannot start itself.")
	}
	call := Call{Path: path, Workflow: name}
	in, _ := s.With["inputs"].(map[string]any)
	for _, k := range sortedKeys(in) {
		p := path + ".with.inputs." + clip(k, 60)
		if !idRe.MatchString(k) {
			v.ps.add(p, "%q is not a field name: use lower-case letters, digits and _, starting with a letter, as the form's fields are named.", clip(k, 60))
			continue
		}
		cv := CallValue{Field: k, Path: p, Value: in[k], Literal: !hasTemplate(in[k])}
		if str, ok := in[k].(string); ok && !cv.Literal {
			cv.Ref, cv.Type, cv.Data = v.quietType(str, path, sc)
		}
		call.Inputs = append(call.Inputs, cv)
	}
	v.calls = append(v.calls, call)
}

// quietType types a templated string the way value does, without adding
// problems (value has named them already): the path and type of an exact
// reference, TypeString for text with templates in it, and whether data
// from outside is placed.
func (v *validator) quietType(s, at string, sc scope) (ref, typ string, data bool) {
	parts, err := parseTemplate(s)
	if err != nil {
		return "", "", false
	}
	saved := v.ps
	defer func() { v.ps = saved }()
	if p, ok := exactPath(parts); ok {
		t, ok := v.path(p, at, sc)
		if !ok {
			return p, "", false
		}
		return p, t.name, t.name == TypeData
	}
	for _, pt := range parts {
		if pt.path == "" {
			continue
		}
		if t, ok := v.path(pt.path, at, sc); ok && t.name == TypeData {
			data = true
		}
	}
	return "", TypeString, data
}

// CheckCall judges a call's values against the fields of its target's form,
// by the rules a step input follows: a literal value must fit its field as
// the form would take it from an admin (Field.check, the same check
// FillForm makes), a reference must have a type the field's type takes, data
// from outside never fills a choice, and every required field without a
// default must be given. Problems point at the call's inputs. A value whose
// type is only known at run time is checked again by FillForm when the step
// runs.
func CheckCall(call Call, fields []Field) Problems {
	var ps Problems
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = f.Name
	}
	given := map[string]bool{}
	for _, cv := range call.Inputs {
		given[cv.Field] = true
		i := slices.IndexFunc(fields, func(f Field) bool { return f.Name == cv.Field })
		if i < 0 {
			if len(fields) == 0 {
				ps.add(cv.Path, "The workflow %q's form has no fields; leave inputs out.", call.Workflow)
			} else {
				ps.add(cv.Path, "The workflow %q's form has no field %q.%s It has %s.", call.Workflow, cv.Field,
					didYouMean(cv.Field, names), strings.Join(names, ", "))
			}
			continue
		}
		f := fields[i]
		ft := f.ValueType()
		switch {
		case cv.Literal:
			if s, isText := cv.Value.(string); cv.Value == nil || (isText && s == "" && f.Type != SettingText && f.Type != SettingLongText) {
				// FillForm takes an empty value as left out.
				given[cv.Field] = false
				continue
			}
			_, vps := f.check(cv.Value, cv.Path)
			ps = append(ps, vps...)
		case cv.Type == "":
		case cv.Data && len(ft.enum) > 0:
			what := cv.Ref
			if what == "" {
				what = "This text"
			}
			ps.add(cv.Path, "%s is data from outside, which never decides a value from a fixed list such as the choice %s; write the value out.", firstUpper(what), f.word())
		case cv.Ref != "" && !assignable(cv.Type, ft.name):
			ps.add(cv.Path, "%s expects %s, but %s is %s.%s", f.word(), typeWord(ft.name), cv.Ref, typeWord(cv.Type), typeHint(cv.Type, ft.name))
		case cv.Ref == "" && !assignable(TypeString, ft.name):
			ps.add(cv.Path, "%s expects %s; text with templates in it is only text.", f.word(), typeWord(ft.name))
		}
	}
	for _, f := range fields {
		if f.Required && f.Default == nil && !given[f.Name] {
			ps.add(call.Path+".with.inputs", "The workflow %q's form needs %s: add it under inputs.", call.Workflow, f.word())
		}
	}
	return ps
}

func firstUpper(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// FormFields is the form of a manual.started trigger: its fields input,
// parsed. Problems mean the trigger's form is not valid (Validate refuses
// that, so a stored version has none).
func FormFields(t Match) ([]Field, Problems) {
	f, ok := t.With["fields"]
	if !ok {
		f = map[string]any{}
	}
	return ParseFields(f, "fields")
}

// FormTrigger is the first manual.started trigger of d and its key, the one
// a workflow.call starts; ok false when d has none.
func FormTrigger(d *Definition) (t Match, key string, ok bool) {
	for i, x := range d.Triggers {
		if x.Repository == nil && x.Event == formEvent {
			return x.Match, TriggerKey(x, i), true
		}
	}
	return Match{}, "", false
}

// formEvent is the event of the form trigger (package triggers/manual
// defines it; this package imports no internal package).
const formEvent = "manual.started"
