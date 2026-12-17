package legacyimport

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Repositories reads repositories and connections; *forge.Store
// implements it.
type Repositories interface {
	ListRepositories(ctx context.Context, f forge.RepositoryFilter) ([]forge.Repository, error)
	ListConnections(ctx context.Context) ([]forge.Connection, error)
}

// Engine is the part of *engine.Engine the import uses.
type Engine interface {
	Validate(ctx context.Context, d *workflow.Definition) (workflow.Problems, []string, error)
	ImportTx(ctx context.Context, tx *sql.Tx, plan engine.ImportPlan) (engine.ImportResult, error)
}

// Options are the import's dependencies.
type Options struct {
	DB     *store.DB
	Repos  Repositories
	Engine Engine
	Logger *slog.Logger
	Now    func() time.Time
}

// legacyOwner is the owner the fixed features' jobs carry (the default of
// jobs.owner since migration 00015).
const legacyOwner = "features"

// cancelReason is the error of the features' jobs that were still active.
const cancelReason = "OakAssistant was updated to run workflows instead of features, so this job was stopped. " +
	"Start it again from the workflow, with a comment command or a manual run."

// importedBy is the author of the workflows' first versions.
const importedBy = "import"

// Run imports the fixed features once: unless the setting
// store.SettingLegacyImport says it happened, it creates the workflows,
// carries fix runs over, records what the features handled, cancels their
// active jobs and stores the report, all in one transaction. It must run
// before the poller, the engine and the job loop start. A crash at any
// point leaves either nothing or everything, so the next start simply
// runs it again. What cannot be imported is a Problem in the report and a
// warning in the log, never an error; an error means the database could
// not be read or written, and nothing was changed.
func Run(ctx context.Context, o Options) (Report, error) {
	log := o.Logger
	if log == nil {
		log = slog.Default()
	}
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	if rep, done, err := Load(ctx, o.DB); err != nil || done {
		return rep, err
	}
	at := now()
	p := &plan{byID: map[string]repoInfo{}}
	var err error
	if p.repos, err = readRepositories(ctx, o.Repos); err != nil {
		return Report{}, err
	}
	for _, r := range p.repos {
		p.byID[r.repo.ID] = r
	}
	rows, err := readFeatureRows(ctx, o.DB)
	if err != nil {
		return Report{}, err
	}
	names, err := existingNames(ctx, o.DB)
	if err != nil {
		return Report{}, err
	}
	used := map[string]bool{}
	for _, n := range names {
		used[strings.ToLower(n)] = true
	}
	var ip engine.ImportPlan
	var checkErr error
	p.buildGroups(rows, used, func(g *group) bool {
		def, err := g.build()
		if err != nil {
			checkErr = err
			return false
		}
		def.Name = g.name
		// The feature templates have one repository trigger, the one the
		// features' repositories become.
		refs := make([]string, 0, len(g.repos))
		for _, r := range g.repos {
			refs = append(refs, r.ref)
		}
		def.SetRepositories(refs...)
		ps, _, err := o.Engine.Validate(ctx, def)
		if err != nil {
			checkErr = err
			return false
		}
		if len(ps) > 0 {
			for _, r := range g.repos {
				p.problem(&r, g.feature, "The %s workflow %q could not be created, so the feature is off here: %s", g.mode, g.name, ps.Error())
			}
			return false
		}
		g.def, g.index = def, len(ip.Workflows)
		ip.Workflows = append(ip.Workflows, engine.ImportWorkflow{Definition: def, By: importedBy})
		return true
	})
	if checkErr != nil {
		return Report{}, checkErr
	}
	fixRuns, err := readFixRuns(ctx, o.DB)
	if err != nil {
		return Report{}, err
	}
	rep := Report{At: store.Millis(at), Workflows: []ReportWorkflow{}}
	for _, fr := range fixRuns {
		run, ok, err := p.fixRunPlan(ctx, o.DB, fr, p.byRepo[FeatureFix][fr.repoID], at)
		if err != nil {
			return Report{}, err
		}
		if !ok {
			continue
		}
		ip.Runs = append(ip.Runs, run)
		if run.State == engine.StateWaiting {
			rep.WaitingRuns++
		} else {
			rep.EndedRuns++
		}
	}
	legacy, err := readLegacyJobs(ctx, o.DB)
	if err != nil {
		return Report{}, err
	}
	handled := p.handledRuns(legacy, at)
	ip.Runs = append(ip.Runs, handled...)

	err = o.DB.Tx(ctx, func(tx *sql.Tx) error {
		// Another server on the same database may have finished the import
		// while this one planned it; the setting is written in the same
		// transaction as everything else.
		if _, done, err := Load(ctx, tx); err != nil || done {
			if done {
				return errDone
			}
			return err
		}
		res, err := o.Engine.ImportTx(ctx, tx, ip)
		if err != nil {
			return err
		}
		rep.HandledItems = res.Runs - rep.WaitingRuns - rep.EndedRuns
		for _, g := range p.groups {
			if g.index < 0 {
				continue
			}
			w := ReportWorkflow{ID: res.Workflows[g.index].ID, Name: g.name, Feature: g.feature, Mode: g.mode, Repositories: []string{}}
			for _, r := range g.repos {
				w.Repositories = append(w.Repositories, r.repo.ID)
			}
			rep.Workflows = append(rep.Workflows, w)
		}
		if rep.CancelledJobs, err = jobs.EndOwnerTx(ctx, tx, legacyOwner, cancelReason, at); err != nil {
			return err
		}
		rep.Problems = append([]Problem{}, p.problems...)
		return store.PutSetting(ctx, tx, store.SettingLegacyImport, rep)
	})
	if errors.Is(err, errDone) {
		rep, _, err = Load(ctx, o.DB)
		return rep, err
	}
	if err != nil {
		return Report{}, fmt.Errorf("legacyimport: %w", err)
	}
	log.Info("imported the features into workflows", "workflows", len(rep.Workflows), "waiting_runs", rep.WaitingRuns,
		"ended_runs", rep.EndedRuns, "handled_items", rep.HandledItems, "cancelled_jobs", rep.CancelledJobs,
		"problems", len(rep.Problems))
	for _, pr := range rep.Problems {
		log.Warn("import: "+pr.Message, "repository", pr.Repository, "feature", pr.Feature, "issue", pr.Issue)
	}
	return rep, nil
}

var errDone = errors.New("legacyimport: imported already")

// build is the group's definition, without name and repositories.
func (g *group) build() (*workflow.Definition, error) {
	switch g.feature {
	case FeatureReview:
		return buildReview(g.mode, g.review)
	case FeatureTriage:
		return buildTriage(g.mode, g.triage, g.enrichment)
	case FeatureEnrich:
		return buildEnrich(g.mode, g.enrich)
	case FeatureFix:
		return buildFix(g.mode, g.fix)
	}
	return nil, fmt.Errorf("legacyimport: unknown feature %s", g.feature)
}
