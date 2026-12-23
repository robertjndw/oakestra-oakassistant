package forgeact

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Bounds of forge.changed_files' paths input.
const (
	MaxPathPatterns   = 50
	maxPatternLength  = 200
	changedFilesInput = "paths"
)

// ChangedFiles is the action step type forge.changed_files: which files of
// a pull request match a list of path patterns.
type ChangedFiles struct{}

var (
	_ steps.ActionStep   = ChangedFiles{}
	_ steps.InputChecker = ChangedFiles{}
)

// CheckInputs implements steps.InputChecker.
func (ChangedFiles) CheckInputs(with map[string]any) []steps.InputProblem {
	if _, err := pathPatterns(with[changedFilesInput]); err != nil {
		return []steps.InputProblem{{Input: changedFilesInput, Message: err.Error()}}
	}
	return nil
}

func pathPatterns(v any) ([]*regexp.Regexp, error) {
	var out []*regexp.Regexp
	for _, p := range steps.Strings(v) {
		p = strings.TrimSpace(p)
		if p == "" || strings.HasPrefix(p, "!") {
			return nil, fmt.Errorf("%q is not a path pattern; use one such as docs/** or *.md (a leading ! is not supported)", p)
		}
		re, err := forge.PathPattern(p)
		if err != nil {
			return nil, fmt.Errorf("%q is not a path pattern; use one such as docs/** or *.md", p)
		}
		out = append(out, re)
	}
	return out, nil
}

// Run implements steps.ActionStep. A renamed file counts under both its
// names, so moving something out of a directory is a change to it.
func (ChangedFiles) Run(ctx context.Context, env steps.Env, _ *steps.Claim) (steps.Result, error) {
	s, err := target(env)
	if err != nil {
		return steps.Result{}, err
	}
	if !s.Pull {
		return steps.Result{}, steps.Skip("An issue has no changed files; the step works on pull requests.")
	}
	res, err := pathPatterns(env.Inputs[changedFilesInput])
	if err != nil {
		return steps.Result{}, steps.Fail("A path pattern of the step cannot be read.", err)
	}
	d, err := env.Forge.GetPullDiff(ctx, env.Repository.Repo, s.Number)
	if err != nil {
		return steps.Result{}, err
	}
	matches := func(path string) bool {
		if path == "" {
			return false
		}
		for _, re := range res {
			if re.MatchString(path) {
				return true
			}
		}
		return len(res) == 0
	}
	var b strings.Builder
	count, textCut := 0, false
	for _, f := range d.Files {
		if !matches(f.Path) && !matches(f.PreviousPath) {
			continue
		}
		count++
		line := fmt.Sprintf("- %s (%s, +%d -%d)", safetext.NoMarkers(safetext.Code(f.Path)), f.Status, f.Additions, f.Deletions)
		if textCut || b.Len()+len(line) >= MaxListText {
			textCut = true
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
	}
	note := fmt.Sprintf("%d of %d changed files match.", count, len(d.Files))
	if d.Truncated {
		note = fmt.Sprintf("%d of the %d changed files the code host listed match; it did not list them all.", count, len(d.Files))
		if count == 0 {
			note += " One of the missing files may match."
		}
	}
	return steps.Result{Outputs: map[string]any{"matched": count > 0, "count": int64(count), "files": b.String(), "truncated": d.Truncated || textCut}, Note: note}, nil
}

// ChangedFilesBlock is the catalog entry and implementation of
// forge.changed_files.
func ChangedFilesBlock() steps.Block {
	return steps.Block{Impl: ChangedFiles{}, Type: workflow.StepType{ID: ChangedFilesStep, Kind: workflow.KindAction,
		Title: "Check changed files", Category: workflow.CategoryRepository, Icon: "file-diff", Needs: workflow.NeedsItem, Reads: true,
		Description: "Tells which files a pull request changes and whether any match your paths, without asking a model. " +
			"Branch on matched to set labels by path, for example. It writes nothing and is skipped on an issue.",
		Inputs: []workflow.Input{
			{Name: "on", Type: workflow.OnPull, Description: "The pull request to look at; the run's item when left out."},
			{Name: changedFilesInput, Type: "list<string>", Literal: true, MaxItems: MaxPathPatterns, MaxLength: maxPatternLength,
				Description: "Path patterns as in a CODEOWNERS file: docs/** for everything beneath docs, *.go for a name anywhere, /*.md for the top directory only. A file counts when any pattern matches. All files count when left out."},
		},
		Outputs: []workflow.Output{
			{Name: "matched", Type: workflow.TypeBoolean, Description: "True when at least one changed file matches. If truncated is also true, false means unknown."},
			{Name: "count", Type: workflow.TypeInteger, Description: "How many changed files match."},
			{Name: "files", Type: workflow.TypeString, Description: "The matching files, one line each with what happened to them. The paths come from the pull request's author."},
			{Name: "truncated", Type: workflow.TypeBoolean, Description: "True when the code host did not list every changed file, or the files text was cut."},
		}}}
}
