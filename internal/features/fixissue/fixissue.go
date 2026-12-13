package fixissue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Option defaults and bounds.
const (
	DefaultBranchPrefix      = "oakassistant/"
	DefaultMaxChangedFiles   = 20
	DefaultMaxFeedbackRounds = 5
	DefaultPlanExpiryDays    = 14
	DefaultProtectedPath     = ".github/"

	MaxChangedFilesLimit   = 100
	MaxFeedbackRoundsLimit = 20
	MaxPlanExpiryDays      = 90
	MaxApprovers           = 50
	MaxLoginLen            = 100
	MaxProtectedPaths      = 50
	MaxProtectedPathLen    = 200
	MaxPRLabels            = 20
	MaxBranchPrefixLen     = 50
	// MaxInstructions matches the review feature's instructions.
	MaxInstructions = 4000
)

// Options are the feature options of a repository. Pointers tell an
// absent key (default) from an explicit false, 0 or ""; an absent list is
// the default and an empty one is empty.
type Options struct {
	// RequireApproval off lets the bot implement a plan right after
	// posting it.
	RequireApproval *bool `json:"require_approval,omitempty"`
	// Approvers narrows who may approve, revise, stop and give feedback;
	// they still need write access. Empty means everyone with write access.
	Approvers []string `json:"approvers,omitempty"`
	// Draft opens the pull request as a draft.
	Draft *bool `json:"draft,omitempty"`
	// RequestReview asks whoever approved the plan to review the pull
	// request.
	RequestReview *bool `json:"request_review,omitempty"`
	// PRLabels are set on the pull request, where the repository has them.
	PRLabels []string `json:"pr_labels,omitempty"`
	// BranchPrefix comes before "issue-<number>" in the branch name.
	BranchPrefix *string `json:"branch_prefix,omitempty"`
	// MaxChangedFiles is the most files a change may touch.
	MaxChangedFiles *int `json:"max_changed_files,omitempty"`
	// MaxFeedbackRounds is how many feedback jobs a pull request gets
	// before the bot hands it over.
	MaxFeedbackRounds *int `json:"max_feedback_rounds,omitempty"`
	// ProtectedPaths are path prefixes the bot never commits to.
	ProtectedPaths []string `json:"protected_paths,omitempty"`
	// PlanExpiryDays is how long an unapproved plan is watched.
	PlanExpiryDays *int `json:"plan_expiry_days,omitempty"`
	// Instructions is the admins' guidance for the plan and the code.
	Instructions string `json:"instructions,omitempty"`
}

// DefaultOptions is Options with every key at its default.
const DefaultOptions = `{"require_approval":true,"approvers":[],"draft":true,"request_review":true,"pr_labels":[],` +
	`"branch_prefix":"oakassistant/","max_changed_files":20,"max_feedback_rounds":5,"protected_paths":[".github/"],` +
	`"plan_expiry_days":14,"instructions":""}`

func boolOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

// intOr falls back to the default for a stored value out of range too:
// options written by another version must not stop the feature.
func intOr(p *int, def, lo, hi int) int {
	if p == nil || *p < lo || *p > hi {
		return def
	}
	return *p
}

func (o Options) requireApproval() bool { return boolOr(o.RequireApproval, true) }
func (o Options) draft() bool           { return boolOr(o.Draft, true) }
func (o Options) requestReview() bool   { return boolOr(o.RequestReview, true) }

func (o Options) maxChangedFiles() int {
	return intOr(o.MaxChangedFiles, DefaultMaxChangedFiles, 1, MaxChangedFilesLimit)
}

func (o Options) maxFeedbackRounds() int {
	return intOr(o.MaxFeedbackRounds, DefaultMaxFeedbackRounds, 0, MaxFeedbackRoundsLimit)
}

func (o Options) planExpiry() time.Duration {
	return time.Duration(intOr(o.PlanExpiryDays, DefaultPlanExpiryDays, 1, MaxPlanExpiryDays)) * 24 * time.Hour
}

func (o Options) branchPrefix() string {
	if o.BranchPrefix == nil || validBranchPrefix(*o.BranchPrefix) != nil {
		return DefaultBranchPrefix
	}
	return *o.BranchPrefix
}

func (o Options) protectedPaths() []string {
	if o.ProtectedPaths == nil {
		return []string{DefaultProtectedPath}
	}
	return o.ProtectedPaths
}

func (o Options) instructions() string {
	return features.ClipText(strings.TrimSpace(o.Instructions), MaxInstructions)
}

// branch is the branch of the run on issue number.
func (o Options) branch(number int) string {
	return fmt.Sprintf("%sissue-%d", o.branchPrefix(), number)
}

// loginRe is loose on purpose: forges differ in what a login may hold, and
// the list is only ever compared with logins the forge reported.
var loginRe = regexp.MustCompile(`^@?[A-Za-z0-9][A-Za-z0-9_.\[\]-]*$`)

func validBranchPrefix(p string) error {
	if utf8.RuneCountInString(p) > MaxBranchPrefixLen {
		return fmt.Errorf("branch_prefix may be at most %d characters", MaxBranchPrefixLen)
	}
	if forge.ValidBranchName(p+"issue-1") != nil {
		return errors.New(`branch_prefix must make a valid branch name with "issue-<number>" after it, such as "oakassistant/" or "bot-"`)
	}
	return nil
}

// Commands on an issue or on the bot's pull request.
const (
	CommandFix     = "fix"
	CommandApprove = "approve"
	CommandStop    = "stop"
)

// Marker is the hidden key of the plan comment on an issue, and of the
// hand-over comment on the pull request.
const Marker = "oakassistant:" + featurekit.FixIssueID

// Feature implements features.Feature and features.Watcher for fix_issue.
type Feature struct {
	// DB holds fix_runs, the table this package owns.
	DB store.Querier
	// Trigger starts comment commands; forge.DefaultTrigger when empty.
	Trigger string
	// Now is the clock of manual keys and plan expiry; time.Now when nil.
	Now func() time.Time
}

// New returns the feature over db.
func New(db store.Querier) *Feature { return &Feature{DB: db} }

var (
	_ features.Feature = (*Feature)(nil)
	_ features.Watcher = (*Feature)(nil)
)

// Info implements features.Feature.
func (*Feature) Info() features.Info {
	info := features.FixIssueInfo
	info.DefaultOptions = json.RawMessage(DefaultOptions)
	return info
}

// ResultSchema implements features.Feature.
func (*Feature) ResultSchema() json.RawMessage { return featurekit.FixIssueSchema() }

// ValidateOptions implements features.Feature.
func (*Feature) ValidateOptions(raw json.RawMessage) error {
	var o Options
	if err := features.DecodeOptions(raw, &o); err != nil {
		return err
	}
	if len(o.Approvers) > MaxApprovers {
		return fmt.Errorf("approvers may list at most %d logins", MaxApprovers)
	}
	for _, a := range o.Approvers {
		if len(a) > MaxLoginLen || !loginRe.MatchString(a) {
			return fmt.Errorf("approvers must be logins such as \"alice\", not %q", features.ClipText(a, MaxLoginLen))
		}
	}
	if len(o.PRLabels) > MaxPRLabels {
		return fmt.Errorf("pr_labels may list at most %d labels", MaxPRLabels)
	}
	for _, l := range o.PRLabels {
		if !features.ValidLabelName(l) {
			return fmt.Errorf("pr_labels must be label names of 1 to %d characters without control characters", featurekit.MaxLabelLen)
		}
	}
	if o.BranchPrefix != nil {
		if err := validBranchPrefix(*o.BranchPrefix); err != nil {
			return err
		}
	}
	for _, c := range []struct {
		name   string
		v      *int
		lo, hi int
	}{
		{"max_changed_files", o.MaxChangedFiles, 1, MaxChangedFilesLimit},
		{"max_feedback_rounds", o.MaxFeedbackRounds, 0, MaxFeedbackRoundsLimit},
		{"plan_expiry_days", o.PlanExpiryDays, 1, MaxPlanExpiryDays},
	} {
		if c.v != nil && (*c.v < c.lo || *c.v > c.hi) {
			return fmt.Errorf("%s must be between %d and %d", c.name, c.lo, c.hi)
		}
	}
	if len(o.ProtectedPaths) > MaxProtectedPaths {
		return fmt.Errorf("protected_paths may list at most %d paths", MaxProtectedPaths)
	}
	for _, p := range o.ProtectedPaths {
		if len(p) > MaxProtectedPathLen || forge.ValidFilePath(strings.TrimSuffix(p, "/")) != nil {
			return fmt.Errorf("protected_paths must be paths relative to the repository root such as \".github/\" or \"go.mod\", not %q",
				features.ClipText(p, MaxProtectedPathLen))
		}
	}
	if utf8.RuneCountInString(o.Instructions) > MaxInstructions {
		return fmt.Errorf("instructions may be at most %d characters", MaxInstructions)
	}
	return nil
}

func (f *Feature) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

// ManualTrigger implements features.Feature: a manual run plans the issue.
// The later phases have their own triggers (an approval, feedback), which
// the admin API cannot stand in for.
func (f *Feature) ManualTrigger(ctx context.Context, fg forge.Forge, repo forge.Repository, number int) (features.Trigger, error) {
	is, err := fg.GetIssue(ctx, repo.Repo, number)
	if err != nil {
		return features.Trigger{}, err
	}
	t := features.IssueTrigger(is, features.ManualKey(f.now()), true)
	t.Phase = features.PhasePlan
	return t, nil
}

// canBuild reports whether the run may go past the plan: only in apply
// mode, and only where the forge lets the bot push a branch and open a
// pull request.
func canBuild(mode features.Mode, caps forge.Capabilities) bool {
	return mode == features.ModeApply && caps.Commits
}

// approvers decides who may steer a run, with the permission lookups of
// one call cached: a busy pull request has many comments by few people.
type approvers struct {
	fg    forge.Forge
	repo  forge.Repo
	list  []string
	self  string
	known map[string]bool
}

func newApprovers(ctx context.Context, fg forge.Forge, repo forge.Repo, o Options) (*approvers, error) {
	self, err := fg.Self(ctx)
	if err != nil {
		return nil, err
	}
	return &approvers{fg: fg, repo: repo, list: o.Approvers, self: self.Login, known: map[string]bool{}}, nil
}

// isSelf reports whether login is the bot's own account.
func (a *approvers) isSelf(login string) bool { return strings.EqualFold(a.self, login) }

// ok reports whether login may approve, revise, stop and give feedback:
// write access, and a place on the approvers list when there is one. The
// bot itself never may, so its own comments cannot steer it.
func (a *approvers) ok(ctx context.Context, login string) (bool, error) {
	key := strings.ToLower(login)
	if v, seen := a.known[key]; seen {
		return v, nil
	}
	allowed := login != "" && !a.isSelf(login)
	if allowed && len(a.list) > 0 {
		allowed = false
		for _, l := range a.list {
			if strings.EqualFold(strings.TrimPrefix(l, "@"), login) {
				allowed = true
				break
			}
		}
	}
	if allowed {
		p, err := a.fg.UserPermission(ctx, a.repo, login)
		switch {
		case errors.Is(err, forge.ErrNotFound):
			allowed = false
		case err != nil:
			return false, err
		default:
			allowed = p >= forge.PermissionWrite
		}
	}
	a.known[key] = allowed
	return allowed, nil
}
