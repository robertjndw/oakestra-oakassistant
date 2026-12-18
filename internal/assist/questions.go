package assist

import (
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Kinds of names a definition may get wrong.
const (
	nameRepository  = "repository"
	nameIntegration = "integration"
	nameChat        = "chat"
)

// nameUse is one place of a definition that holds a name: a repository
// reference or an integration's name. path is where the value is in the
// definition as written (a setting's value when a setting gave it), owner
// the trigger or step it belongs to.
type nameUse struct {
	kind  string
	path  string
	owner string
}

// nameUses lists the places of d that hold names, found the way the
// engine's checks find them: the repositories of repository triggers, step
// inputs of type repository, and inputs with an integration format. They
// are judged on the expansion and pointed back at d as written, so a
// problem's path can be matched against them whatever settings d uses.
func nameUses(c *workflow.Catalog, d *workflow.Definition) []nameUse {
	x, written, err := workflow.ExpandTraced(d, c)
	if err != nil {
		return nil
	}
	back := func(p string) string { return written(workflow.Problem{Path: p}).Path }
	var out []nameUse
	for i, t := range x.Triggers {
		if t.Repository == nil {
			continue
		}
		owner := fmt.Sprintf("triggers[%d]", i)
		for j := range t.Repository.Repositories {
			out = append(out, nameUse{kind: nameRepository, owner: owner,
				path: back(fmt.Sprintf("%s.repository.repositories[%d]", owner, j))})
		}
	}
	x.Walk(func(s *workflow.Step, path string) workflow.Visit {
		st, ok := c.Step(s.Uses)
		if !ok {
			return workflow.Continue
		}
		for _, in := range st.Inputs {
			kind := ""
			switch {
			case in.Type == workflow.TypeRepository:
				kind = nameRepository
			case in.Format == workflow.FormatIntegration:
				kind = nameIntegration
			case in.Format == workflow.FormatChat:
				kind = nameChat
			default:
				continue
			}
			if _, ok := s.With[in.Name]; ok {
				out = append(out, nameUse{kind: kind, owner: path, path: back(path + ".with." + in.Name)})
			}
		}
		return workflow.Continue
	})
	return out
}

// under reports whether path is p or lies below it.
func under(path, p string) bool {
	return path == p || strings.HasPrefix(path, p+".") || strings.HasPrefix(path, p+"[")
}

// nameProblems are the problems of ps that are about a name of d: a
// repository, account or integration that does not exist, cannot be seen
// or has the wrong kind. They are matched by path, never by wording.
func nameProblems(c *workflow.Catalog, d *workflow.Definition, ps workflow.Problems) map[int]nameUse {
	uses := nameUses(c, d)
	out := map[int]nameUse{}
	for i, p := range ps {
		for _, u := range uses {
			if under(p.Path, u.path) {
				out[i] = u
				break
			}
		}
	}
	return out
}

// serverQuestions asks what only the admin can answer and the checks found
// missing: repositories for a repository trigger that names none, and a
// name for each trigger or step whose repository, account or integration
// does not exist. Each lists the names known as options.
func serverQuestions(c *workflow.Catalog, d *workflow.Definition, ps workflow.Problems, names Names) []Question {
	var out []Question
	seen := map[string]bool{}
	add := func(kind, owner string) {
		if seen[kind+"|"+owner] || len(out) >= MaxQuestions {
			return
		}
		seen[kind+"|"+owner] = true
		out = append(out, nameQuestion(kind, owner, names))
	}
	for i, t := range d.Triggers {
		if t.Repository != nil && len(t.Repository.Repositories) == 0 {
			add(nameRepository, fmt.Sprintf("triggers[%d]", i))
		}
	}
	found := nameProblems(c, d, ps)
	for i := range ps {
		if u, ok := found[i]; ok {
			add(u.kind, u.owner)
		}
	}
	return out
}

func nameQuestion(kind, owner string, names Names) Question {
	switch kind {
	case nameRepository:
		q := Question{Topic: "Repository", Path: owner, Options: firstN(names.Repositories, maxOptions)}
		if strings.HasPrefix(owner, "triggers[") {
			q.Question = "Which repositories should this trigger listen to? Write each as account:owner/name."
		} else {
			q.Question = "Which repository should this step work on? Write it as account:owner/name."
		}
		if len(names.Repositories) == 0 {
			q.Assumption = noRepositories(names.Accounts)
		}
		return q
	default:
		var opts []string
		for _, in := range names.Integrations {
			if in.Chat == (kind == nameChat) {
				opts = append(opts, in.Name)
			}
		}
		q := Question{Topic: "Integration", Path: owner, Options: firstN(opts, maxOptions)}
		if kind == nameChat {
			q.Question = "Which chat integration (Slack, Mattermost or Discord) should this step send to?"
		} else {
			q.Question = "Which HTTP integration should this step call?"
		}
		if len(opts) == 0 {
			q.Assumption = "None of that kind is set up yet; add one under Integrations first."
		}
		return q
	}
}

func noRepositories(accounts []string) string {
	if len(accounts) == 0 {
		return "No account is set up yet; set one up under Integrations first."
	}
	return clip("No repository is added yet; any repository these accounts can see works: "+strings.Join(accounts, ", ")+".", maxQField)
}

func firstN(s []string, n int) []string {
	var out []string
	for _, v := range s {
		if len(out) == n {
			break
		}
		out = append(out, clip(v, maxOption))
	}
	return out
}
