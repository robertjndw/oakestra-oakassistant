package forgeact

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Bounds of forge.list_items. A line holds a clipped title, at most
// listLabelsShown labels and listAssigneesShown assignees, so with the
// excerpt it stays well under a kilobyte, and MaxListText caps the whole
// list whatever the limit: one step can never flood a prompt or a message.
const (
	DefaultListLimit   = 30
	MaxListLimit       = 100
	MaxListText        = 24 << 10
	MaxListIdleDays    = 365
	listTitleRunes     = 200
	listExcerptRunes   = 280
	listLabelsShown    = 10
	listAssigneesShown = 5
)

// Values of forge.list_items' kind and order inputs.
const (
	ListIssues      = "issues"
	ListPulls       = "pulls"
	OrderNewest     = "newest"
	OrderLeastFresh = "least_recently_updated"
)

// ListItems is the action step type forge.list_items: it reads the open
// issues or pull requests of a repository and writes nothing.
type ListItems struct{}

// NewListItems returns the step type.
func NewListItems() *ListItems { return &ListItems{} }

var (
	_ steps.ActionStep   = (*ListItems)(nil)
	_ steps.InputChecker = (*ListItems)(nil)
)

// CheckInputs implements steps.InputChecker: forge.PullRequest carries no
// assignees and issues have no drafts, so a filter on them would silently
// match everything or nothing.
func (*ListItems) CheckInputs(with map[string]any) []steps.InputProblem {
	kind, _ := with["kind"].(string)
	if kind == "" {
		kind = ListIssues
	}
	var ps []steps.InputProblem
	if kind == ListPulls && with["unassigned"] == true {
		ps = append(ps, steps.InputProblem{Input: "unassigned", Message: "Pull requests have no assignees here; unassigned only goes with kind: issues."})
	}
	if kind == ListIssues && with["skip_drafts"] == true {
		ps = append(ps, steps.InputProblem{Input: "skip_drafts", Message: "Issues have no drafts; skip_drafts only goes with kind: pulls."})
	}
	return ps
}

// listed is one issue or pull request as the step sees it.
type listed struct {
	number    int
	title     string
	body      string
	url       string
	author    string
	labels    []string
	assignees []string
	draft     bool
	updated   time.Time
}

// Run implements steps.ActionStep.
func (*ListItems) Run(ctx context.Context, env steps.Env, _ *steps.Claim) (steps.Result, error) {
	repo, fg := env.Target, env.TargetForge
	if repo.ID == "" || fg == nil {
		return steps.Result{}, steps.Fail("The step has no repository to list; name one under repository.", nil)
	}
	ref, _ := env.Inputs["repository"].(string)
	if ref == "" {
		ref = env.RepositoryRef
	}
	kind := cmp.Or(steps.StringInput(env.Inputs, "kind"), ListIssues)
	items, cut, err := listOpen(ctx, fg, repo.Repo, kind)
	switch {
	case errors.Is(err, forge.ErrForbidden), errors.Is(err, forge.ErrNotFound):
		return steps.Result{}, steps.Fail(fmt.Sprintf("The code host did not let the assistant list the %s of %s.", kindWord(kind), ref), err)
	case err != nil:
		return steps.Result{}, err
	}
	now := time.Now()
	if env.Now != nil {
		now = env.Now()
	}
	f := listFilter{
		labels:     steps.NonBlankStrings(env.Inputs["labels"]),
		without:    steps.NonBlankStrings(env.Inputs["without_labels"]),
		unassigned: kind == ListIssues && steps.BoolInput(env.Inputs, "unassigned", false),
		skipDrafts: kind == ListPulls && steps.BoolInput(env.Inputs, "skip_drafts", false),
	}
	if days := steps.WholeIntInput(env.Inputs, "idle_days", 0); days > 0 {
		f.idleSince = now.Add(-time.Duration(min(days, MaxListIdleDays)) * 24 * time.Hour)
	}
	items = slices.DeleteFunc(items, func(it listed) bool { return !f.keep(it) })
	if steps.StringInput(env.Inputs, "order") == OrderLeastFresh {
		slices.SortStableFunc(items, func(a, b listed) int { return a.updated.Compare(b.updated) })
	}
	limit := min(max(steps.WholeIntInput(env.Inputs, "limit", DefaultListLimit), 1), MaxListLimit)
	if len(items) > limit {
		items, cut = items[:limit], true
	}
	text, shown := renderList(items, kind, steps.BoolInput(env.Inputs, "excerpts", false))
	if shown < len(items) {
		cut = true
	}
	note := fmt.Sprintf("Listed %d open %s of %s.", shown, kindWord(kind), ref)
	if shown == 1 {
		note = fmt.Sprintf("Listed 1 open %s of %s.", strings.TrimSuffix(kindWord(kind), "s"), ref)
	}
	if cut {
		note += " The list was cut short."
	}
	return steps.Result{
		Outputs: map[string]any{"items": text, "count": int64(shown), "truncated": cut},
		Note:    safetext.ClipText(note, 480),
	}, nil
}

func kindWord(kind string) string {
	if kind == ListPulls {
		return "pull requests"
	}
	return "issues"
}

// listOpen reads every open item of kind the forge lists in one call, in
// its order (newest first).
func listOpen(ctx context.Context, fg forge.Forge, repo forge.Repo, kind string) ([]listed, bool, error) {
	if kind == ListPulls {
		ps, cut, err := fg.ListOpenPulls(ctx, repo)
		out := make([]listed, 0, len(ps))
		for _, p := range ps {
			out = append(out, listed{number: p.Number, title: p.Title, body: p.Body, url: p.URL, author: p.Author.Login,
				labels: p.Labels, draft: p.Draft, updated: p.UpdatedAt})
		}
		return out, cut, err
	}
	is, cut, err := fg.ListOpenIssues(ctx, repo)
	out := make([]listed, 0, len(is))
	for _, i := range is {
		out = append(out, listed{number: i.Number, title: i.Title, body: i.Body, url: i.URL, author: i.Author.Login,
			labels: i.Labels, assignees: i.Assignees, updated: i.UpdatedAt})
	}
	return out, cut, err
}

// listFilter holds the filters, applied on the server after listing.
type listFilter struct {
	labels, without []string
	unassigned      bool
	skipDrafts      bool
	idleSince       time.Time
}

func (f listFilter) keep(it listed) bool {
	// Label names compare without case, as the code hosts treat them.
	has := func(l string) bool {
		return slices.ContainsFunc(it.labels, func(x string) bool { return strings.EqualFold(x, l) })
	}
	switch {
	case !f.idleSince.IsZero() && it.updated.After(f.idleSince):
		return false
	case f.unassigned && len(it.assignees) > 0:
		return false
	case f.skipDrafts && it.draft:
		return false
	case slices.ContainsFunc(f.without, has):
		return false
	}
	for _, l := range f.labels {
		if !has(l) {
			return false
		}
	}
	return true
}

// renderList writes one line per item until MaxListText, and returns the
// text and how many items it holds. Titles and excerpts are public text:
// they go through SafeText (no notifying mention, no marker) and logins and
// labels are code spans, so the list is harmless wherever a workflow puts
// it. It is still not a rendered output, so a comment defuses it again and
// an agent's prompt fences it like any value a template brings in.
func renderList(items []listed, kind string, excerpts bool) (text string, shown int) {
	var b strings.Builder
	for _, it := range items {
		line := listLine(it, kind, excerpts)
		if b.Len()+len(line)+1 > MaxListText {
			break
		}
		if shown > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
		shown++
	}
	return b.String(), shown
}

func listLine(it listed, kind string, excerpt bool) string {
	title := safetext.Line(it.title, listTitleRunes)
	if strings.TrimSpace(title) == "" {
		title = "(no title)"
	}
	parts := []string{fmt.Sprintf("- #%d %s", it.number, title)}
	if it.draft {
		parts = append(parts, "draft")
	}
	if it.author != "" {
		parts = append(parts, "by "+safetext.Code(it.author))
	}
	if len(it.labels) > 0 {
		parts = append(parts, "labels: "+codeList(it.labels, listLabelsShown))
	}
	if kind == ListIssues {
		if len(it.assignees) > 0 {
			parts = append(parts, "assigned: "+codeList(it.assignees, listAssigneesShown))
		} else {
			parts = append(parts, "unassigned")
		}
	}
	if !it.updated.IsZero() {
		parts = append(parts, "updated "+it.updated.UTC().Format(time.DateOnly))
	}
	if it.url != "" {
		parts = append(parts, safetext.NoMarkers(safetext.OneLine(it.url)))
	}
	line := strings.Join(parts, " | ")
	if excerpt {
		if ex := safetext.Line(it.body, listExcerptRunes); strings.TrimSpace(ex) != "" {
			line += "\n  " + ex
		}
	}
	return line
}

// codeList shows up to n names as code spans and says how many more there
// are.
func codeList(names []string, n int) string {
	var out []string
	for i, s := range names {
		if i == n {
			out = append(out, fmt.Sprintf("and %d more", len(names)-n))
			break
		}
		out = append(out, safetext.Code(s))
	}
	return strings.Join(out, ", ")
}

// ListItemsBlock is the catalog entry and implementation of forge.list_items.
func ListItemsBlock() steps.Block {
	return steps.Block{Impl: &ListItems{}, Type: workflow.StepType{ID: ListItemsStep, Kind: workflow.KindAction,
		Title: "List issues or pull requests", Category: workflow.CategoryRepository, Icon: "list-filter", Needs: workflow.NeedsRepository, Reads: true,
		Description: "Lists the open issues or pull requests of a repository, filtered by labels, assignees and how long nobody " +
			"updated them, so a scheduled or webhook workflow can work on the state of a repository. It writes nothing. The list is " +
			"text, one line per item, with mentions defused; an agent's prompt gets it fenced as data.",
		Inputs: []workflow.Input{
			{Name: "repository", Type: workflow.TypeRepository, Literal: true,
				Description: "The repository to list, as account:owner/name; the run's repository when left out."},
			{Name: "kind", Type: workflow.TypeString, Enum: []string{ListIssues, ListPulls}, Default: ListIssues,
				Description: "Whether to list open issues or open pull requests."},
			{Name: "labels", Type: "list<string>", Format: workflow.FormatLabel, MaxItems: workflow.MaxLabels, MaxLength: workflow.MaxLabelLength,
				Description: "Only items carrying every one of these labels."},
			{Name: "without_labels", Type: "list<string>", Format: workflow.FormatLabel, MaxItems: workflow.MaxLabels, MaxLength: workflow.MaxLabelLength,
				Description: "Leave out items carrying any of these labels."},
			{Name: "idle_days", Type: workflow.TypeInteger, Min: workflow.Bound(1), Max: workflow.Bound(MaxListIdleDays),
				Description: "Only items nobody updated for at least this many days, for stale ones."},
			{Name: "unassigned", Type: workflow.TypeBoolean, Default: false,
				Description: "Only issues nobody is assigned to; issues only."},
			{Name: "skip_drafts", Type: workflow.TypeBoolean, Default: false,
				Description: "Leave out draft pull requests; pull requests only."},
			{Name: "order", Type: workflow.TypeString, Enum: []string{OrderNewest, OrderLeastFresh}, Default: OrderNewest,
				Description: "Newest first, or the ones nobody updated for the longest first."},
			{Name: "limit", Type: workflow.TypeInteger, Default: int64(DefaultListLimit), Min: workflow.Bound(1), Max: workflow.Bound(MaxListLimit),
				Description: "The most items to list."},
			{Name: "excerpts", Type: workflow.TypeBoolean, Default: false,
				Description: "Add the start of each item's description, one short line."},
		},
		Outputs: []workflow.Output{
			{Name: "items", Type: workflow.TypeString,
				Description: "The items, one line each: number, title, author, labels, assignees, last update and link. Titles come from whoever opened them."},
			{Name: "count", Type: workflow.TypeInteger, Description: "How many items the list holds."},
			{Name: "truncated", Type: workflow.TypeBoolean,
				Description: "True when the code host's listing, the limit or the size cap left items out."},
		}}}
}
