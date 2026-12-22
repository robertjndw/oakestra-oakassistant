package workflow

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

// ItemLess reports whether runs of a definition with these triggers have no
// item: there is at least one trigger and every one names an event that is
// not one of this package's events with an item, so it comes from a trigger
// without one (webhook, schedule, manual). Decode uses it for the defaults
// of once_per and if_running before any catalog is at hand; an unknown
// event counts as without an item there and is refused by Validate.
func ItemLess(triggers []Trigger) bool {
	if len(triggers) == 0 {
		return false
	}
	for _, t := range triggers {
		if t.Repository != nil || t.Event == "" || itemEvent(t.Event) {
			return false
		}
	}
	return true
}

// itemEvent reports whether name is one of this package's events with an
// item, which only a repository trigger listens to.
func itemEvent(name string) bool {
	return slices.ContainsFunc(Events(), func(e EventType) bool { return e.Name == name })
}

// TriggerKey is what identifies trigger i of a definition outside it (the
// stored row of a webhook or a schedule): its id, else its event and place.
// A trigger with an id keeps what belongs to it across edits that move it.
func TriggerKey(t Trigger, i int) string {
	if t.ID != "" {
		return t.ID
	}
	return fmt.Sprintf("%s#%d", t.Event, i)
}

// Field is one field of a form a trigger declares (manual.started's
// fields input): an admin fills it in when starting a run, and the run
// reads it as event.inputs.<name>.
type Field struct {
	Name        string
	Type        string
	Label       string
	Description string
	Required    bool
	// Default is used when the field is left empty; nil for none.
	Default any
	// Enum lists the values a choice may take.
	Enum      []string
	Min, Max  *float64
	MaxLength int
}

// Form field types: a subset of the setting types, the ones a form fills
// with one value.
var fieldTypes = []string{SettingText, SettingLongText, SettingChoice, SettingBoolean, SettingNumber, SettingInteger}

// Bounds of a form.
const (
	MaxFields         = 20
	maxFieldLabel     = 100
	maxFieldDesc      = 500
	maxFieldTextValue = maxTextLength
)

// ValueType is the catalog type a field's value has in templates.
func (f Field) ValueType() vtype {
	switch f.Type {
	case SettingBoolean:
		return vtype{name: TypeBoolean}
	case SettingNumber:
		return vtype{name: TypeNumber}
	case SettingInteger:
		return vtype{name: TypeInteger}
	case SettingChoice:
		return vtype{name: TypeString, enum: f.Enum}
	}
	return vtype{name: TypeString}
}

// ParseFields reads a fields input (a mapping of field names to their
// declarations) into fields sorted by name, with the problems of each
// declaration under path.
func ParseFields(v any, path string) ([]Field, Problems) {
	var ps Problems
	m, ok := v.(map[string]any)
	if !ok {
		ps.add(path, "fields maps field names to their declarations, such as question: {type: text, required: true}.")
		return nil, ps
	}
	if len(m) > MaxFields {
		ps.add(path, "A form may have at most %d fields.", MaxFields)
	}
	var out []Field
	for _, name := range slices.Sorted(maps.Keys(m)) {
		p := path + "." + clip(name, 60)
		if !idRe.MatchString(name) {
			ps.add(p, "%q is not a field name: use lower-case letters, digits and _, starting with a letter.", clip(name, 60))
			continue
		}
		decl, ok := m[name].(map[string]any)
		if !ok {
			ps.add(p, "Declare the field %s as a mapping with at least its type, such as {type: text}.", name)
			continue
		}
		f := Field{Name: name}
		for _, k := range slices.Sorted(maps.Keys(decl)) {
			if !slices.Contains([]string{"type", "label", "description", "required", "default", "enum", "min", "max", "max_length"}, k) {
				ps.add(p+"."+clip(k, 40), "%q is not part of a field; a field has type, label, description, required, default, enum, min, max and max_length.", clip(k, 40))
			}
		}
		f.Type, _ = decl["type"].(string)
		if !slices.Contains(fieldTypes, f.Type) {
			ps.add(p+".type", "A field's type is one of %s.", strings.Join(fieldTypes, ", "))
			continue
		}
		if s, ok := decl["label"]; ok {
			f.Label, _ = s.(string)
			if _, isText := s.(string); !isText || utf8.RuneCountInString(f.Label) > maxFieldLabel || !plainLine(f.Label) {
				ps.add(p+".label", "The label is one line of at most %d characters.", maxFieldLabel)
			}
		}
		if s, ok := decl["description"]; ok {
			f.Description, _ = s.(string)
			if _, isText := s.(string); !isText || utf8.RuneCountInString(f.Description) > maxFieldDesc {
				ps.add(p+".description", "The description is text of at most %d characters.", maxFieldDesc)
			}
		}
		if r, ok := decl["required"]; ok {
			b, isBool := r.(bool)
			if !isBool {
				ps.add(p+".required", "required is true or false.")
			}
			f.Required = b
		}
		if e, ok := decl["enum"]; ok {
			list, _ := e.([]any)
			if f.Type != SettingChoice {
				ps.add(p+".enum", "enum only goes with the type choice.")
			}
			for i, x := range list {
				s, isText := x.(string)
				if !isText || strings.TrimSpace(s) == "" || !plainLine(s) || utf8.RuneCountInString(s) > maxSettingOptionText {
					ps.add(fmt.Sprintf("%s.enum[%d]", p, i), "A choice is one line of 1 to %d characters.", maxSettingOptionText)
					continue
				}
				f.Enum = append(f.Enum, s)
			}
			if len(list) > maxSettingOptions {
				ps.add(p+".enum", "A choice may have at most %d values.", maxSettingOptions)
			}
		}
		if f.Type == SettingChoice && len(f.Enum) == 0 {
			ps.add(p+".enum", "A choice needs its values under enum.")
		}
		for _, k := range []string{"min", "max"} {
			x, ok := decl[k]
			if !ok {
				continue
			}
			n, isNum := fieldNumber(x)
			if !isNum || (f.Type != SettingNumber && f.Type != SettingInteger) {
				ps.add(p+"."+k, "%s is a number and only bounds number and integer fields.", k)
				continue
			}
			if k == "min" {
				f.Min = &n
			} else {
				f.Max = &n
			}
		}
		if f.Min != nil && f.Max != nil && *f.Min > *f.Max {
			ps.add(p+".min", "min is above max.")
		}
		if x, ok := decl["max_length"]; ok {
			n, isNum := fieldNumber(x)
			if !isNum || n < 1 || n != float64(int(n)) || n > maxFieldTextValue || (f.Type != SettingText && f.Type != SettingLongText) {
				ps.add(p+".max_length", "max_length is a whole number from 1 to %d and only bounds text fields.", maxFieldTextValue)
			} else {
				f.MaxLength = int(n)
			}
		}
		if d, ok := decl["default"]; ok {
			if _, vps := f.check(d, p+".default"); len(vps) > 0 {
				ps = append(ps, vps...)
			} else {
				f.Default = d
			}
		}
		out = append(out, f)
	}
	return out, ps
}

func fieldNumber(x any) (float64, bool) {
	switch n := x.(type) {
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

// check judges one value of the field and returns it in the shape templates
// read (whole numbers as int64).
func (f Field) check(v any, path string) (any, Problems) {
	var ps Problems
	bad := func(want string) (any, Problems) {
		ps.add(path, "%s must be %s, not %s.", f.word(), want, describe(v))
		return nil, ps
	}
	switch f.Type {
	case SettingBoolean:
		if _, ok := v.(bool); !ok {
			return bad("true or false")
		}
		return v, nil
	case SettingNumber, SettingInteger:
		n, ok := fieldNumber(v)
		if !ok {
			return bad("a number")
		}
		if f.Type == SettingInteger && n != float64(int64(n)) {
			return bad("a whole number")
		}
		if (f.Min != nil && n < *f.Min) || (f.Max != nil && n > *f.Max) {
			ps.add(path, "%s must lie between %s and %s.", f.word(), bound(f.Min, "-"), bound(f.Max, "-"))
			return nil, ps
		}
		if f.Type == SettingInteger {
			return int64(n), nil
		}
		return n, nil
	}
	s, ok := v.(string)
	if !ok {
		return bad("text")
	}
	limit := maxFieldTextValue
	if f.Type == SettingText {
		limit = 1000
	}
	if f.MaxLength > 0 {
		limit = f.MaxLength
	}
	switch {
	case utf8.RuneCountInString(s) > limit:
		ps.add(path, "%s may be at most %d characters.", f.word(), limit)
	case f.Type != SettingLongText && !plainLine(s):
		ps.add(path, "%s must be one line.", f.word())
	case f.Type == SettingChoice && !slices.Contains(f.Enum, s):
		ps.add(path, "%s must be one of %s, not %q.", f.word(), strings.Join(f.Enum, ", "), clip(s, 40))
	}
	if len(ps) > 0 {
		return nil, ps
	}
	return s, nil
}

func (f Field) word() string {
	if f.Label != "" {
		return fmt.Sprintf("%s (%s)", f.Label, f.Name)
	}
	return f.Name
}

// FillForm checks the values an admin entered for fields and returns them
// with the defaults of the fields left out. Problems name each field as
// inputs.<name>, with a sentence. A value for a field the form does not
// declare is refused.
func FillForm(fields []Field, values map[string]any) (map[string]any, Problems) {
	var ps Problems
	out := map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if !slices.ContainsFunc(fields, func(f Field) bool { return f.Name == name }) {
			ps.add("inputs."+clip(name, 60), "The form has no field %q.", clip(name, 60))
		}
	}
	for _, f := range fields {
		p := "inputs." + f.Name
		v, ok := values[f.Name]
		if s, isText := v.(string); ok && (v == nil || (isText && s == "" && f.Type != SettingText && f.Type != SettingLongText)) {
			ok = false
		}
		if !ok {
			switch {
			case f.Default != nil:
				v = f.Default
			case f.Required:
				ps.add(p, "Fill in %s.", f.word())
				continue
			default:
				continue
			}
		}
		if s, isText := v.(string); ok && f.Required && isText && strings.TrimSpace(s) == "" {
			ps.add(p, "Fill in %s.", f.word())
			continue
		}
		val, vps := f.check(v, p)
		if len(vps) > 0 {
			ps = append(ps, vps...)
			continue
		}
		out[f.Name] = val
	}
	return out, ps
}
