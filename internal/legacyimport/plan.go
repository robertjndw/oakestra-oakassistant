package legacyimport

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// repoInfo is a repository with the reference workflows name it by.
type repoInfo struct {
	repo forge.Repository
	ref  string
}

func (r repoInfo) name() string { return r.repo.Repo.FullName() }

// group is the repositories that had one feature in the same mode with the
// same effective options: they become one workflow.
type group struct {
	feature string
	mode    string
	key     string
	repos   []repoInfo
	review  reviewOptions
	triage  triageOptions
	enrich  enrichOptions
	fix     fixOptions
	// enrichment is the enrichment workflow of a triage group's
	// repositories, "" where bug enrichment is off.
	enrichment string
	name       string
	def        *workflow.Definition
	// index is the workflow's place in the import plan, -1 when it was not
	// imported.
	index int
}

// plan is everything the import read and decided before it writes.
type plan struct {
	repos    []repoInfo
	byID     map[string]repoInfo
	groups   []*group
	byRepo   map[string]map[string]*group // feature -> repository id -> group
	problems []Problem
}

func (p *plan) problem(r *repoInfo, feature, format string, args ...any) {
	pr := Problem{Feature: feature, Message: fmt.Sprintf(format, args...)}
	if r != nil {
		pr.RepositoryID, pr.Repository = r.repo.ID, r.name()
	}
	p.problems = append(p.problems, pr)
}

// readRepositories lists every repository with its reference.
func readRepositories(ctx context.Context, repos Repositories) ([]repoInfo, error) {
	conns, err := repos.ListConnections(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, c := range conns {
		names[c.ID] = c.Name
	}
	list, err := repos.ListRepositories(ctx, forge.RepositoryFilter{})
	if err != nil {
		return nil, err
	}
	out := make([]repoInfo, 0, len(list))
	for _, r := range list {
		out = append(out, repoInfo{repo: r, ref: names[r.ConnectionID] + ":" + r.Repo.FullName()})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].ref) < strings.ToLower(out[j].ref) })
	return out, nil
}

type featureRow struct {
	mode    string
	options json.RawMessage
}

// readFeatureRows reads repo_features, the fixed features' table, which
// the import only reads and leaves as it is.
func readFeatureRows(ctx context.Context, q store.Querier) (map[string]map[string]featureRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT repository_id, feature, mode, options FROM repo_features`)
	if err != nil {
		return nil, fmt.Errorf("legacyimport: read repo_features: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]map[string]featureRow{}
	for rows.Next() {
		var repoID, feature, mode, options string
		if err := rows.Scan(&repoID, &feature, &mode, &options); err != nil {
			return nil, err
		}
		if out[repoID] == nil {
			out[repoID] = map[string]featureRow{}
		}
		out[repoID][feature] = featureRow{mode: mode, options: json.RawMessage(options)}
	}
	return out, rows.Err()
}

// buildGroups decides, per feature and repository, the mode and options
// the feature ran with, and groups repositories that ran it alike.
//
// Each feature's groups are named and checked (accept) before the next
// feature is grouped: triage, which comes after enrichment, starts the
// enrichment workflow of its repositories by name, and only one that was
// actually created.
func (p *plan) buildGroups(rows map[string]map[string]featureRow, used map[string]bool, accept func(*group) bool) {
	p.byRepo = map[string]map[string]*group{}
	for _, feature := range Features {
		p.byRepo[feature] = map[string]*group{}
		groups := map[string]*group{}
		var order []*group
		for i := range p.repos {
			r := &p.repos[i]
			row, ok := rows[r.repo.ID][feature]
			mode := defaultMode
			if ok {
				mode = row.mode
			}
			switch mode {
			case modeOff:
				continue
			case modeSuggest, modeApply:
			default:
				p.problem(r, feature, "The mode %q is unknown, so no workflow was created for it; the feature stays off here.", mode)
				continue
			}
			g := &group{feature: feature, mode: mode, index: -1}
			var probs []string
			var opts any
			switch feature {
			case FeatureReview:
				g.review, probs = parseReview(row.options)
				opts = g.review
			case FeatureTriage:
				g.triage, probs = parseTriage(row.options)
				// A triage workflow can start one enrichment workflow, so
				// repositories whose enrichment differs need their own.
				g.enrichment = ""
				if eg := p.byRepo[FeatureEnrich][r.repo.ID]; eg != nil {
					g.enrichment = eg.name
				}
				opts = struct {
					O triageOptions
					E string
				}{g.triage, g.enrichment}
			case FeatureEnrich:
				g.enrich, probs = parseEnrich(row.options)
				opts = g.enrich
			case FeatureFix:
				g.fix, probs = parseFix(row.options)
				opts = g.fix
			}
			for _, pr := range probs {
				p.problem(r, feature, "In the %s options, %s.", featureLabels[feature], pr)
			}
			raw, _ := json.Marshal(opts)
			g.key = mode + "|" + string(raw)
			if have, ok := groups[g.key]; ok {
				g = have
			} else {
				groups[g.key] = g
				order = append(order, g)
			}
			g.repos = append(g.repos, *r)
		}
		// A workflow lists at most maxRepoPerFlow repositories.
		var chunks []*group
		for _, g := range order {
			for len(g.repos) > maxRepoPerFlow {
				rest := *g
				rest.repos = g.repos[maxRepoPerFlow:]
				g.repos = g.repos[:maxRepoPerFlow]
				chunks = append(chunks, g)
				g = &rest
			}
			chunks = append(chunks, g)
		}
		nameGroups(chunks, used)
		for _, g := range chunks {
			if !accept(g) {
				continue
			}
			for _, r := range g.repos {
				p.byRepo[feature][r.repo.ID] = g
			}
			p.groups = append(p.groups, g)
		}
	}
}

// baseNames are the names of the built-in templates.
var baseNames = map[string]string{
	FeatureReview: "Pull request review",
	FeatureTriage: "Issue triage",
	FeatureEnrich: "Bug enrichment",
	FeatureFix:    "Fix issue",
}

// nameGroups names each group after its template, with the mode and its
// repositories when the feature has several groups, unique among used
// (lower case, as the database compares names), which it extends.
func nameGroups(gs []*group, used map[string]bool) {
	for _, g := range gs {
		base := baseNames[g.feature]
		name := base
		if len(gs) > 1 {
			desc := g.repos[0].name()
			if n := len(g.repos) - 1; n == 1 {
				desc += " and 1 more"
			} else if n > 1 {
				desc += fmt.Sprintf(" and %d more", n)
			}
			name = fmt.Sprintf("%s (%s, %s)", base, g.mode, desc)
		}
		unique := name
		for i := 2; used[strings.ToLower(unique)]; i++ {
			unique = fmt.Sprintf("%s %d", name, i)
		}
		used[strings.ToLower(unique)] = true
		g.name = unique
	}
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func existingNames(ctx context.Context, q store.Querier) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT name FROM workflows WHERE deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}
