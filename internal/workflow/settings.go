package workflow

import (
	"bytes"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Setting is one fixed value of a definition, named in its settings block
// and read by the rest of the definition as {{ settings.<name> }} or, in a
// condition, as field settings.<name>. Settings are constants: Expand puts
// their values in place before anything else looks at the definition, so
// nothing a run sees (an event, an item, a step's output, a model) can reach
// or change one.
//
// A setting is written in short form, the value alone (a boolean, a number,
// text or a list of text, whose type follows from the value), or in long
// form, a mapping with the value and what a settings form needs to show it.
type Setting struct {
	Name  string
	Value any
	// Type is one of the SettingTypes; Decode fills it in for the short
	// form.
	Type  string
	Label string
	Help  string
	// Group puts settings under one heading in a form.
	Group string
	// Min and Max bound a number; MaxLength bounds text and each entry of a
	// list or mapping, MaxItems the entries. Each may only tighten the
	// type's own bound.
	Min       *float64
	Max       *float64
	MaxLength int
	MaxItems  int
	// Options are the values a choice may take.
	Options []SettingOption
}

// SettingOption is one value of a choice, with the words a form shows for
// it.
type SettingOption struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
}

// Settings is a definition's settings block, in the order it was written,
// which is the order a form shows them in.
type Settings []Setting

// Setting types.
const (
	SettingBoolean  = "boolean"
	SettingNumber   = "number"
	SettingInteger  = "integer"
	SettingText     = "text"
	SettingLongText = "longtext"
	SettingChoice   = "choice"
	SettingLabel    = "label"
	SettingLabels   = "labels"
	SettingList     = "list"
	SettingLogins   = "logins"
	SettingMap      = "map"
)

// SettingType describes a setting type for whoever builds a form: the shape
// of its value and its bounds.
type SettingType struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// MaxLength bounds text and each text entry; MaxItems the entries of a
	// list or mapping. A setting may tighten both.
	MaxLength int `json:"max_length,omitempty"`
	MaxItems  int `json:"max_items,omitempty"`
}

// Bounds of a settings block. A definition is a few kilobytes, and a form
// with more than a few dozen fields is no longer read.
const (
	MaxSettings          = 50
	maxSettingLabel      = 100
	maxSettingHelp       = 1000
	maxSettingGroup      = 60
	maxSettingOptions    = 20
	maxSettingOptionText = 100
)

var settingNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// SettingTypes lists the setting types in the order a builder offers them.
func SettingTypes() []SettingType {
	return []SettingType{
		{Name: SettingBoolean, Description: "On or off: true or false."},
		{Name: SettingNumber, Description: "A number, with min and max when set."},
		{Name: SettingInteger, Description: "A whole number, with min and max when set."},
		{Name: SettingText, Description: "One line of text, which may be empty.", MaxLength: 1000},
		{Name: SettingLongText, Description: "Text over several lines, which may be empty.", MaxLength: maxTextLength},
		{Name: SettingChoice, Description: "One of its options' values."},
		{Name: SettingLabel, Description: "One label name; empty for none.", MaxLength: MaxLabelLength},
		{Name: SettingLabels, Description: "A list of label names.", MaxLength: MaxLabelLength, MaxItems: MaxListedLabels},
		{Name: SettingList, Description: "A list of lines of text, such as path prefixes.", MaxLength: 500, MaxItems: 100},
		{Name: SettingLogins, Description: "A list of logins, such as alice.", MaxLength: maxLoginLength, MaxItems: maxFrom},
		{Name: SettingMap, Description: "A mapping of names to text, such as a rule per label name. Always in long form.",
			MaxLength: maxTextLength, MaxItems: MaxListedLabels},
	}
}

func settingType(name string) (SettingType, bool) {
	for _, t := range SettingTypes() {
		if t.Name == name {
			return t, true
		}
	}
	return SettingType{}, false
}

func settingTypeNames() string {
	var names []string
	for _, t := range SettingTypes() {
		names = append(names, t.Name)
	}
	return strings.Join(names, ", ")
}

// shortType is the type the short form of v has, "" when v has no short
// form: a mapping is always written in long form, so a map setting is
// never mistaken for one.
func shortType(v any) string {
	switch t := v.(type) {
	case bool:
		return SettingBoolean
	case int64, float64:
		return SettingNumber
	case string:
		if strings.Contains(t, "\n") {
			return SettingLongText
		}
		return SettingText
	case []any:
		for _, e := range t {
			if _, ok := e.(string); !ok {
				return ""
			}
		}
		return SettingList
	}
	return ""
}

// short reports whether s says nothing but its value, so its canonical
// form is the value alone.
func (s Setting) short() bool {
	return s.Label == "" && s.Help == "" && s.Group == "" && s.Min == nil && s.Max == nil && s.MaxLength == 0 &&
		s.MaxItems == 0 && s.Options == nil && s.Type != "" && s.Type == shortType(s.Value)
}

// MarshalJSON implements json.Marshaler: the short form when it says
// everything, the long form otherwise.
func (s Setting) MarshalJSON() ([]byte, error) {
	if s.short() {
		return marshalCanonical(s.Value)
	}
	return marshalCanonical(struct {
		Value     any             `json:"value"`
		Type      string          `json:"type"`
		Label     string          `json:"label,omitempty"`
		Help      string          `json:"help,omitempty"`
		Group     string          `json:"group,omitempty"`
		Min       *float64        `json:"min,omitempty"`
		Max       *float64        `json:"max,omitempty"`
		MaxLength int             `json:"max_length,omitempty"`
		MaxItems  int             `json:"max_items,omitempty"`
		Options   []SettingOption `json:"options,omitempty"`
	}{s.Value, s.Type, s.Label, s.Help, s.Group, s.Min, s.Max, s.MaxLength, s.MaxItems, s.Options})
}

// MarshalJSON implements json.Marshaler: an object in the written order,
// which a map would sort.
func (ss Settings) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, s := range ss {
		if i > 0 {
			b.WriteByte(',')
		}
		k, err := marshalCanonical(s.Name)
		if err != nil {
			return nil, err
		}
		v, err := s.MarshalJSON()
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// Lookup returns the setting named name.
func (ss Settings) Lookup(name string) (*Setting, bool) {
	for i := range ss {
		if ss[i].Name == name {
			return &ss[i], true
		}
	}
	return nil, false
}

func (ss Settings) names() string {
	if len(ss) == 0 {
		return "This workflow has no settings."
	}
	names := make([]string, len(ss))
	for i, s := range ss {
		names[i] = s.Name
	}
	return "The settings are " + strings.Join(names, ", ") + "."
}

// SetSetting gives the setting name the value v. Go values take the form a
// decoded value has ([]string becomes a list, int an int64, map[string]string
// a mapping), so a definition built in code encodes like a written one.
// Validate judges the value against the setting's type.
func (d *Definition) SetSetting(name string, v any) error {
	s, ok := d.Settings.Lookup(name)
	if !ok {
		return fmt.Errorf("the workflow %q has no setting %s", d.Name, name)
	}
	s.Value = plainValue(v)
	return nil
}

func plainValue(v any) any {
	switch t := v.(type) {
	case int:
		return int64(t)
	case int32:
		return int64(t)
	case float32:
		return float64(t)
	case float64:
		if n, err := normalizeFloat(t); err == nil {
			return n
		}
	case []string:
		out := make([]any, len(t))
		for i, s := range t {
			out[i] = s
		}
		return out
	case map[string]string:
		out := make(map[string]any, len(t))
		for k, s := range t {
			out[k] = s
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = plainValue(e)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			out[k] = plainValue(e)
		}
		return out
	}
	return v
}

// orderedMap is a mapping whose keys keep the order they were written in.
// Only the settings block decodes into one: everywhere else the order of
// keys means nothing.
type orderedMap struct {
	keys []string
	m    map[string]any
}

func (d *decoder) settings(v any, path string) Settings {
	var keys []string
	var m map[string]any
	switch t := v.(type) {
	case orderedMap:
		keys, m = t.keys, t.m
	case map[string]any:
		keys, m = slices.Sorted(maps.Keys(t)), t
	default:
		d.ps.add(path, "settings must map setting names to values, not %s.", describe(v))
		return nil
	}
	if len(keys) > MaxSettings {
		d.ps.add(path, "A workflow may have at most %d settings.", MaxSettings)
		return nil
	}
	out := Settings{}
	for _, name := range keys {
		p := join(path, clip(name, 60))
		if !settingNameRe.MatchString(name) {
			d.ps.add(p, "%q is not a setting name: use lower-case letters, digits and _, starting with a letter, at most 40.", clip(name, 60))
			continue
		}
		out = append(out, d.setting(name, m[name], p))
	}
	return out
}

func (d *decoder) setting(name string, v any, path string) Setting {
	s := Setting{Name: name}
	m, long := v.(map[string]any)
	if !long {
		s.Value, s.Type = v, shortType(v)
		if s.Type == "" {
			d.ps.add(path, "Write %s as true or false, a number, text or a list of text, or in long form with value and type.", name)
		}
		return s
	}
	m = d.object(m, path, "A setting", "value", "type", "label", "help", "group", "min", "max", "max_length", "max_items", "options")
	val, ok := m["value"]
	if !ok {
		d.ps.add(path, "Give %s its value under value.", name)
	}
	s.Value = val
	s.Type = d.str(m, "type", path)
	if _, given := m["type"]; !given && ok {
		s.Type = shortType(val)
		if s.Type == "" {
			d.ps.add(join(path, "type"), "Say which type %s is: one of %s.", name, settingTypeNames())
		}
	}
	s.Label, s.Help, s.Group = d.str(m, "label", path), d.str(m, "help", path), d.str(m, "group", path)
	s.Min, s.Max = d.number(m, "min", path), d.number(m, "max", path)
	s.MaxLength, s.MaxItems = d.whole(m, "max_length", path), d.whole(m, "max_items", path)
	for i, ov := range d.list(m, "options", path) {
		op := fmt.Sprintf("%s[%d]", join(path, "options"), i)
		om := d.object(ov, op, "An option", "value", "label")
		if om == nil {
			continue
		}
		s.Options = append(s.Options, SettingOption{Value: d.str(om, "value", op), Label: d.str(om, "label", op)})
	}
	if _, given := m["options"]; given && s.Options == nil {
		s.Options = []SettingOption{}
	}
	return s
}

func (d *decoder) whole(m map[string]any, key, path string) int {
	n := d.number(m, key, path)
	if n == nil {
		return 0
	}
	if *n != float64(int(*n)) || *n < 1 {
		d.ps.add(join(path, key), "%s must be a whole number above 0.", key)
		return 0
	}
	return int(*n)
}

// checkSettings checks the settings block on its own: names, shapes,
// bounds and every value against its type. Whether a value may be put
// where it is used is the expansion's to judge.
func checkSettings(ss Settings, ps *Problems) {
	if len(ss) > MaxSettings {
		ps.add("settings", "A workflow may have at most %d settings.", MaxSettings)
	}
	seen := map[string]bool{}
	for _, s := range ss {
		p := "settings." + s.Name
		if seen[s.Name] {
			ps.add(p, "The setting %s is named twice.", s.Name)
		}
		seen[s.Name] = true
		if !settingNameRe.MatchString(s.Name) {
			ps.add(p, "%q is not a setting name: use lower-case letters, digits and _, starting with a letter, at most 40.", clip(s.Name, 60))
			continue
		}
		checkSetting(s, p, ps)
	}
}

func checkSetting(s Setting, p string, ps *Problems) {
	t, ok := settingType(s.Type)
	if !ok {
		ps.add(p+".type", "%q is not a setting type; the types are %s.", clip(s.Type, 40), settingTypeNames())
		return
	}
	oneLine := func(text, key string, limit int) {
		switch {
		case utf8.RuneCountInString(text) > limit:
			ps.add(p+"."+key, "The %s may be at most %d characters.", key, limit)
		case !plainLine(text):
			ps.add(p+"."+key, "The %s must be one line.", key)
		}
	}
	oneLine(s.Label, "label", maxSettingLabel)
	oneLine(s.Group, "group", maxSettingGroup)
	if utf8.RuneCountInString(s.Help) > maxSettingHelp {
		ps.add(p+".help", "The help may be at most %d characters.", maxSettingHelp)
	}
	numeric := s.Type == SettingNumber || s.Type == SettingInteger
	if !numeric && (s.Min != nil || s.Max != nil) {
		ps.add(p, "min and max only bound numbers.")
	}
	if s.Min != nil && s.Max != nil && *s.Min > *s.Max {
		ps.add(p+".min", "min is above max.")
	}
	if s.MaxLength > 0 && t.MaxLength == 0 {
		ps.add(p+".max_length", "max_length only bounds text, labels, lists and mappings.")
	} else if s.MaxLength > t.MaxLength {
		ps.add(p+".max_length", "max_length may be at most %d for %s.", t.MaxLength, s.Type)
	}
	if s.MaxItems > 0 && t.MaxItems == 0 {
		ps.add(p+".max_items", "max_items only bounds lists and mappings.")
	} else if s.MaxItems > t.MaxItems {
		ps.add(p+".max_items", "max_items may be at most %d for %s.", t.MaxItems, s.Type)
	}
	if s.Type == SettingChoice {
		checkOptions(s.Options, p, ps)
	} else if s.Options != nil {
		ps.add(p+".options", "options only go with the type choice.")
	}
	if s.Value == nil {
		ps.add(p+".value", "Give %s a value.", s.Name)
		return
	}
	maxLen, maxItems := t.MaxLength, t.MaxItems
	if s.MaxLength > 0 && s.MaxLength < maxLen {
		maxLen = s.MaxLength
	}
	if s.MaxItems > 0 && s.MaxItems < maxItems {
		maxItems = s.MaxItems
	}
	checkSettingValue(s, p+".value", maxLen, maxItems, ps)
}

func checkOptions(opts []SettingOption, p string, ps *Problems) {
	switch {
	case len(opts) == 0:
		ps.add(p+".options", "A choice needs options, each with a value and a label.")
	case len(opts) > maxSettingOptions:
		ps.add(p+".options", "A choice may have at most %d options.", maxSettingOptions)
	}
	seen := map[string]bool{}
	for i, o := range opts {
		op := fmt.Sprintf("%s.options[%d]", p, i)
		switch {
		case strings.TrimSpace(o.Value) == "" || o.Value != strings.TrimSpace(o.Value) || !plainLine(o.Value) ||
			utf8.RuneCountInString(o.Value) > maxSettingOptionText:
			ps.add(op+".value", "An option's value is one line of 1 to %d characters without surrounding spaces.", maxSettingOptionText)
		case seen[o.Value]:
			ps.add(op+".value", "The option %q is listed twice.", o.Value)
		}
		seen[o.Value] = true
		if utf8.RuneCountInString(o.Label) > maxSettingOptionText || !plainLine(o.Label) {
			ps.add(op+".label", "An option's label is one line of at most %d characters.", maxSettingOptionText)
		}
	}
}

func checkSettingValue(s Setting, p string, maxLen, maxItems int, ps *Problems) {
	v := s.Value
	bad := func(want string) {
		ps.add(p, "%s is %s, so its value must be %s, not %s.", s.Name, s.Type, want, describe(v))
	}
	text := func(x string, at string, multiLine bool, limit int) bool {
		switch {
		case utf8.RuneCountInString(x) > limit:
			ps.add(at, "This may be at most %d characters.", limit)
		case !multiLine && !plainLine(x):
			ps.add(at, "This must be one line.")
		case multiLine && strings.ContainsFunc(x, func(r rune) bool { return unicode.IsControl(r) && !strings.ContainsRune("\n\r\t", r) }):
			ps.add(at, "This may hold line breaks and tabs, but no other control characters.")
		default:
			return true
		}
		return false
	}
	list := func(each func(x, at string)) {
		l, ok := v.([]any)
		if !ok {
			bad("a list")
			return
		}
		if len(l) > maxItems {
			ps.add(p, "This may list at most %d entries.", maxItems)
		}
		for i, e := range l {
			at := fmt.Sprintf("%s[%d]", p, i)
			x, ok := e.(string)
			if !ok {
				ps.add(at, "Each entry must be text, not %s.", describe(e))
				continue
			}
			each(x, at)
		}
	}
	switch s.Type {
	case SettingBoolean:
		if _, ok := v.(bool); !ok {
			bad("true or false")
		}
	case SettingNumber, SettingInteger:
		var f float64
		switch n := v.(type) {
		case int64:
			f = float64(n)
		case float64:
			if s.Type == SettingInteger {
				bad("a whole number")
				return
			}
			f = n
		default:
			bad("a number")
			return
		}
		switch {
		case (s.Min != nil && f < *s.Min) && s.Max == nil:
			ps.add(p, "This must be at least %s.", bound(s.Min, ""))
		case (s.Max != nil && f > *s.Max) && s.Min == nil:
			ps.add(p, "This must be at most %s.", bound(s.Max, ""))
		case (s.Min != nil && f < *s.Min) || (s.Max != nil && f > *s.Max):
			ps.add(p, "This must lie between %s and %s.", bound(s.Min, ""), bound(s.Max, ""))
		}
	case SettingText, SettingLongText:
		x, ok := v.(string)
		if !ok {
			bad("text")
			return
		}
		text(x, p, s.Type == SettingLongText, maxLen)
	case SettingChoice:
		x, ok := v.(string)
		if !ok {
			bad("text")
			return
		}
		if len(s.Options) > 0 && !slices.ContainsFunc(s.Options, func(o SettingOption) bool { return o.Value == x }) {
			vals := make([]string, len(s.Options))
			for i, o := range s.Options {
				vals[i] = o.Value
			}
			ps.add(p, "This must be one of %s, not %q.", strings.Join(vals, ", "), clip(x, 40))
		}
	case SettingLabel:
		x, ok := v.(string)
		if !ok {
			bad("text")
			return
		}
		if text(x, p, false, maxLen) && x != "" && strings.TrimSpace(x) == "" {
			ps.add(p, "%q is not a label name: it is only spaces.", x)
		}
	case SettingLabels:
		list(func(x, at string) {
			if text(x, at, false, maxLen) && strings.TrimSpace(x) == "" {
				ps.add(at, "This is not a label name: it is empty.")
			}
		})
	case SettingList:
		list(func(x, at string) { text(x, at, false, maxLen) })
	case SettingLogins:
		list(func(x, at string) {
			if len(x) > maxLen || !validLogin(x) {
				ps.add(at, "%q is not a login such as \"alice\".", clip(x, 40))
			}
		})
	case SettingMap:
		m, ok := v.(map[string]any)
		if !ok {
			bad("a mapping of names to text")
			return
		}
		if len(m) > maxItems {
			ps.add(p, "This may name at most %d entries.", maxItems)
		}
		for _, k := range slices.Sorted(maps.Keys(m)) {
			at := p + "." + clip(k, 60)
			if strings.TrimSpace(k) == "" || utf8.RuneCountInString(k) > MaxLabelLength || !plainLine(k) {
				ps.add(at, "%q is not a name of 1 to %d characters on one line.", clip(k, 40), MaxLabelLength)
			}
			x, ok := m[k].(string)
			if !ok {
				ps.add(at, "Each entry must be text, not %s.", describe(m[k]))
				continue
			}
			text(x, at, true, maxLen)
		}
	}
}
