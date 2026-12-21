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

// Template is a built-in workflow: the workflows the assistant ships with, in
// the YAML they are written in (comments included, which explain the
// variants and which options became structure).
type Template struct {
	// ID is the file name without .yaml, such as "fix-with-approval".
	ID   string
	YAML []byte
	// Category is the domain a builder lists the template under, one of
	// TemplateCategories. It is not part of the definition.
	Category string
}

// The domains templates are listed under.
const (
	TemplateCode     = "Code"
	TemplateIssues   = "Issues"
	TemplateMessages = "Messages and alerts"
)

// TemplateCategories lists the domains in the order a builder shows them.
func TemplateCategories() []string {
	return []string{TemplateCode, TemplateIssues, TemplateMessages}
}

// templateCategories keeps the category out of the YAML, which is the
// definition itself; a test fails for a template with no entry.
var templateCategories = map[string]string{
	"review":                  TemplateCode,
	"plan-fix":                TemplateCode,
	"fix-with-approval":       TemplateCode,
	"fix-now":                 TemplateCode,
	"weekly-docs":             TemplateCode,
	"pull-summary":            TemplateCode,
	"docs-after-merge":        TemplateCode,
	"task-to-pull":            TemplateCode,
	"pull-labeler":            TemplateCode,
	"stale-pulls":             TemplateCode,
	"triage":                  TemplateIssues,
	"enrichment":              TemplateIssues,
	"issue-assistant":         TemplateIssues,
	"needs-info-reminder":     TemplateIssues,
	"note-to-issue":           TemplateIssues,
	"issue-digest":            TemplateIssues,
	"alert-to-issue":          TemplateMessages,
	"alert-to-issue-approved": TemplateMessages,
	"question-to-chat":        TemplateMessages,
	"scheduled-report":        TemplateMessages,
	"scheduled-check":         TemplateMessages,
	"webhook-to-chat":         TemplateMessages,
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
		id := strings.TrimSuffix(path.Base(e), ".yaml")
		out = append(out, Template{ID: id, YAML: b, Category: templateCategories[id]})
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
