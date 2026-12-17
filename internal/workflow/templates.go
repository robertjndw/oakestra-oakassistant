package workflow

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
)

//go:embed templates/*.yaml
var templateFS embed.FS

// Template is a built-in workflow: today's features as definitions, in
// the YAML they are written in (comments included, which explain the
// variants and which options became structure).
type Template struct {
	// ID is the file name without .yaml, such as "fix-issue".
	ID   string
	YAML []byte
}

// Definition decodes the template.
func (t Template) Definition() (*Definition, error) {
	d, err := DecodeYAML(t.YAML)
	if err != nil {
		return nil, fmt.Errorf("template %s: %w", t.ID, err)
	}
	return d, nil
}

// Templates returns the built-in templates sorted by id. The repository
// trigger of a template names no repository: whoever uses one chooses them.
func Templates() []Template {
	entries, err := fs.Glob(templateFS, "templates/*.yaml")
	if err != nil {
		panic(err) // the pattern is constant
	}
	out := make([]Template, 0, len(entries))
	for _, e := range entries {
		b, err := templateFS.ReadFile(e)
		if err != nil {
			panic(err) // embedded files are always readable
		}
		out = append(out, Template{ID: strings.TrimSuffix(path.Base(e), ".yaml"), YAML: b})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// LookupTemplate returns the built-in template with id.
func LookupTemplate(id string) (Template, bool) {
	for _, t := range Templates() {
		if t.ID == id {
			return t, true
		}
	}
	return Template{}, false
}
