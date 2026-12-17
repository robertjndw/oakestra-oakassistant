package triageplan

import (
	"context"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// Inputs builds the prompt inputs of one triage: the labels triage may
// choose (already narrowed by the lists), the users it may name, the
// duplicate candidates and what people did with labels before. Every list
// is filtered to what Build accepts later, so the model never picks
// something that is dropped. thorough asks for the code to be read whatever
// the options say.
func Inputs(ctx context.Context, fg forge.Forge, repo forge.Repo, number int, title string, opts Options, thorough bool) (featurekit.TriageInputs, error) {
	var zero featurekit.TriageInputs
	labels, err := fg.ListLabels(ctx, repo)
	if err != nil {
		return zero, err
	}
	users, err := fg.ListAssignableUsers(ctx, repo)
	if err != nil {
		return zero, err
	}
	codeowners, err := fg.Codeowners(ctx, repo)
	if err != nil {
		return zero, err
	}
	recent, err := fg.ListRecentIssues(ctx, repo, recentIssueHints)
	if err != nil {
		return zero, err
	}
	// The search and the label history only sharpen the hints; a forge
	// that cannot answer them (a search rate limit, a token without the
	// events permission) must not cost the issue its triage.
	matches, err := fg.SearchIssues(ctx, repo, searchWords(title), searchHints)
	if err := hardError(ctx, err); err != nil {
		return zero, err
	}
	events, err := fg.ListLabelEvents(ctx, repo, labelEventWindow)
	if err := hardError(ctx, err); err != nil {
		return zero, err
	}
	self, err := fg.Self(ctx)
	if err != nil {
		return zero, err
	}
	threshold := opts.Threshold()
	in := featurekit.TriageInputs{Labels: []featurekit.LabelInfo{}, Assignable: []string{}, Codeowners: codeowners,
		MaxLabels: opts.MaxCount(), Depth: opts.DepthMode(), MinConfidence: &threshold}
	if thorough {
		in.Depth = featurekit.DepthThorough
	}
	eligible := opts.Eligible(labels)
	rules := opts.Rules()
	for _, l := range labels {
		k := strings.ToLower(strings.TrimSpace(l.Name))
		if _, ok := eligible[k]; ok {
			in.Labels = append(in.Labels, featurekit.LabelInfo{Name: l.Name, Description: l.Description, Instructions: rules[k]})
		}
	}
	for _, u := range users {
		if !strings.EqualFold(u.Login, self.Login) {
			in.Assignable = append(in.Assignable, u.Login)
		}
	}
	in.RecentIssues = duplicateHints(number, matches, recent)
	in.Examples, in.Corrections = labelHistory(events, number, self.Login, eligible)
	return in, nil
}
