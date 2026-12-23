package forgetest

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// Epoch is where a Fake's clock starts.
var Epoch = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

// Fake is an in-memory forge.Forge. Every change made through its test
// API or through the Forge methods advances its clock by one second, so
// updated_at values are distinct and ordered without sleeping.
type Fake struct {
	mu   sync.Mutex
	self forge.User
	caps forge.Capabilities
	// handle is what Handle reports; SetHandle sets it.
	handle string
	now    time.Time
	repos  map[string]*repoState
	next   int64 // comment and review ids

	// MaxItems caps polling pages; 0 means no cap. Set it before use.
	MaxItems int
	// MaxDiscovered caps the repositories Discover lists, in name order,
	// and sets Truncated past it, like a forge listing that stops at its
	// page cap; 0 means no cap. Set it before use.
	MaxDiscovered int
	// OnCommit, when set, names the commits CommitFiles makes: it gets the
	// commit without its SHA and returns the id to store it under. A test
	// that serves a real repository to the runner uses it to make the same
	// commit there, so the runner can fetch what the bot committed. It is
	// called with the Fake locked and must not call back into it. Set it
	// before use.
	OnCommit func(r forge.Repo, c FakeCommit) (string, error)

	failures     map[string][]error
	rateLimited  time.Time
	calls        map[string]int
	notModified  map[string]int
	failedChecks map[string]forge.Check
}

type repoState struct {
	issues     map[int]*forge.Issue
	pulls      map[int]*forge.PullRequest
	comments   []*forge.Comment
	diffs      map[int]forge.Diff
	labels     []forge.Label
	assignable []forge.User
	issueTypes []forge.IssueType
	perms      map[string]forge.Permission
	codeowners string
	// private is what Discover reports as the repository's visibility.
	private bool
	// noIssues is a repository with issues turned off.
	noIssues  bool
	reviews   map[int][]PostedReview
	reactions []Reaction
	// labelEvents are label changes on issues, oldest first; Title is
	// filled in when they are listed.
	labelEvents []forge.LabelEvent
	number      int
	branch      forge.Branch

	// The git side of fixing issues: commits made through CommitFiles by
	// id (and in order), branch heads other than the default branch, the
	// pull requests OpenPull opened, review feedback per pull request,
	// people's reactions per conversation comment, and the bot's replies.
	commits       map[string]*FakeCommit
	commitOrder   []string
	branches      map[string]string
	opened        []int
	feedback      map[int][]*forge.Feedback
	userReactions map[int64][]forge.UserReaction
	replies       []Reply
}

// PostedReview is a review the Fake received.
type PostedReview struct {
	ID       int64
	Author   string
	HeadSHA  string
	Verdict  forge.Verdict
	Body     string
	Comments []forge.ReviewComment
}

// Reaction is a reaction the Fake received.
type Reaction struct {
	Target   forge.ReactionTarget
	Reaction forge.Reaction
}

var _ forge.Forge = (*Fake)(nil)

// New returns a Fake whose bot account is self.
func New(self string) *Fake {
	return &Fake{
		self: forge.User{Login: self, Bot: true},
		caps: forge.Capabilities{InlineReviews: true, RequestChanges: true, ConditionalRequests: true, Reactions: true,
			Suggestions:   true,
			ReactionUsers: true, Commits: true, ReviewReplies: true},
		now:         Epoch,
		repos:       map[string]*repoState{},
		failures:    map[string][]error{},
		calls:       map[string]int{},
		notModified: map[string]int{},
	}
}

// ---- test API ----

// Now is the Fake's clock.
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// Advance moves the clock forward.
func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

func (f *Fake) tick() time.Time {
	f.now = f.now.Add(time.Second)
	return f.now
}

// AddRepo creates an empty repository.
func (f *Fake) AddRepo(r forge.Repo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.repo(r)
}

func (f *Fake) repo(r forge.Repo) *repoState {
	key := strings.ToLower(r.FullName())
	rs, ok := f.repos[key]
	if !ok {
		rs = &repoState{issues: map[int]*forge.Issue{}, pulls: map[int]*forge.PullRequest{},
			diffs: map[int]forge.Diff{}, perms: map[string]forge.Permission{}, reviews: map[int][]PostedReview{},
			commits: map[string]*FakeCommit{}, branches: map[string]string{}, feedback: map[int][]*forge.Feedback{},
			userReactions: map[int64][]forge.UserReaction{}}
		f.repos[key] = rs
	}
	return rs
}

func (f *Fake) existing(r forge.Repo) (*repoState, error) {
	rs, ok := f.repos[strings.ToLower(r.FullName())]
	if !ok {
		return nil, fmt.Errorf("repository %s: %w", r, forge.ErrNotFound)
	}
	return rs, nil
}

// AddIssue opens an issue and returns it.
func (f *Fake) AddIssue(r forge.Repo, author, title, body string) forge.Issue {
	f.mu.Lock()
	defer f.mu.Unlock()
	rs := f.repo(r)
	rs.number++
	now := f.tick()
	is := &forge.Issue{Number: rs.number, Title: title, Body: body, State: forge.StateOpen,
		Author: forge.User{Login: author}, Labels: []string{}, Assignees: []string{},
		URL: fmt.Sprintf("https://forge.test/%s/issues/%d", r, rs.number), CreatedAt: now, UpdatedAt: now}
	rs.issues[is.Number] = is
	return *is
}

// UpdateIssue changes an issue through fn and bumps its updated_at.
func (f *Fake) UpdateIssue(r forge.Repo, n int, fn func(*forge.Issue)) forge.Issue {
	f.mu.Lock()
	defer f.mu.Unlock()
	is := f.repo(r).issues[n]
	if is == nil {
		panic(fmt.Sprintf("forgetest: no issue %d in %s", n, r))
	}
	fn(is)
	is.UpdatedAt = f.tick()
	is.ClosedAt = closedAt(is.State == forge.StateClosed, is.ClosedAt, is.UpdatedAt)
	return *is
}

// closedAt keeps the first close time and clears it on reopening.
func closedAt(closed bool, before, now time.Time) time.Time {
	switch {
	case !closed:
		return time.Time{}
	case before.IsZero():
		return now
	}
	return before
}

// AddPull opens a pull request. Number, State, URL and the timestamps are
// assigned; HeadSHA defaults to "sha1".
func (f *Fake) AddPull(r forge.Repo, p forge.PullRequest) forge.PullRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	rs := f.repo(r)
	rs.number++
	now := f.tick()
	p.Number = rs.number
	p.State = forge.StateOpen
	p.HeadSHA = cmp.Or(p.HeadSHA, "sha1")
	p.BaseSHA = cmp.Or(p.BaseSHA, "base1")
	p.HeadRef = cmp.Or(p.HeadRef, "feature")
	p.BaseRef = cmp.Or(p.BaseRef, "main")
	if p.Labels == nil {
		p.Labels = []string{}
	}
	p.URL = fmt.Sprintf("https://forge.test/%s/pull/%d", r, p.Number)
	p.CreatedAt, p.UpdatedAt = now, now
	rs.pulls[p.Number] = &p
	return p
}

// PushPull moves a pull request's head to sha.
func (f *Fake) PushPull(r forge.Repo, n int, sha string) forge.PullRequest {
	return f.UpdatePull(r, n, func(p *forge.PullRequest) { p.HeadSHA = sha })
}

// UpdatePull changes a pull request through fn and bumps its updated_at.
func (f *Fake) UpdatePull(r forge.Repo, n int, fn func(*forge.PullRequest)) forge.PullRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.repo(r).pulls[n]
	if p == nil {
		panic(fmt.Sprintf("forgetest: no pull request %d in %s", n, r))
	}
	fn(p)
	p.UpdatedAt = f.tick()
	p.ClosedAt = closedAt(p.State == forge.StateClosed, p.ClosedAt, p.UpdatedAt)
	p.MergedAt = closedAt(p.Merged, p.MergedAt, p.UpdatedAt)
	return *p
}

// AddComment writes a conversation comment.
func (f *Fake) AddComment(r forge.Repo, s forge.Subject, author, body string) forge.Comment {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.addComment(f.repo(r), r, s, forge.User{Login: author}, body)
}

func (f *Fake) addComment(rs *repoState, r forge.Repo, s forge.Subject, author forge.User, body string) *forge.Comment {
	f.next++
	now := f.tick()
	kind := "issues"
	if s.Pull {
		kind = "pull"
	}
	c := &forge.Comment{ID: f.next, Subject: s, Author: author, Body: body,
		URL: fmt.Sprintf("https://forge.test/%s/%s/%d#comment-%d", r, kind, s.Number, f.next), CreatedAt: now, UpdatedAt: now}
	rs.comments = append(rs.comments, c)
	return c
}

// EditComment changes a comment's body and bumps its updated_at.
func (f *Fake) EditComment(r forge.Repo, id int64, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.repo(r).comments {
		if c.ID == id {
			c.Body = body
			c.UpdatedAt = f.tick()
			return
		}
	}
	panic(fmt.Sprintf("forgetest: no comment %d in %s", id, r))
}

// SetCommentReactions sets the thumbs reported with comment id.
func (f *Fake) SetCommentReactions(r forge.Repo, id int64, re forge.Reactions) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.repo(r).comments {
		if c.ID == id {
			c.Reactions = re
			return
		}
	}
	panic(fmt.Sprintf("forgetest: no comment %d in %s", id, r))
}

// SetDiff sets what GetPullDiff returns for pull request n.
func (f *Fake) SetDiff(r forge.Repo, n int, d forge.Diff) {
	f.mu.Lock()
	f.repo(r).diffs[n] = d
	f.mu.Unlock()
}

// SetLabels sets the repository's labels.
func (f *Fake) SetLabels(r forge.Repo, labels ...forge.Label) {
	f.mu.Lock()
	f.repo(r).labels = labels
	f.mu.Unlock()
}

// AddLabelAs adds label to issue n as actor, someone other than the bot,
// and records the event if the issue did not carry the label yet.
func (f *Fake) AddLabelAs(r forge.Repo, n int, actor, label string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.labelAs(r, n, actor, label, true)
}

// RemoveLabelAs removes label from issue n as actor and records the event
// if the issue carried the label.
func (f *Fake) RemoveLabelAs(r forge.Repo, n int, actor, label string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.labelAs(r, n, actor, label, false)
}

func (f *Fake) labelAs(r forge.Repo, n int, actor, label string, add bool) {
	rs := f.repo(r)
	is := rs.issues[n]
	if is == nil {
		panic(fmt.Sprintf("forgetest: no issue %d in %s", n, r))
	}
	i := slices.Index(is.Labels, label)
	switch {
	case add && i < 0:
		is.Labels = append(is.Labels, label)
	case !add && i >= 0:
		is.Labels = slices.Delete(is.Labels, i, i+1)
	default:
		return
	}
	is.UpdatedAt = f.tick()
	f.recordLabel(rs, forge.IssueSubject(n), actor, label, add)
}

// recordLabel records a label change made just now. Changes on pull
// requests are not recorded: ListLabelEvents never reports them.
func (f *Fake) recordLabel(rs *repoState, s forge.Subject, actor, label string, added bool) {
	if s.Pull {
		return
	}
	rs.labelEvents = append(rs.labelEvents, forge.LabelEvent{Issue: s.Number, Label: label, Added: added, Actor: actor, At: f.now})
}

// SetIssueTypes sets the issue types issues of r can be given; none (the
// default) is a repository whose owner has none.
func (f *Fake) SetIssueTypes(r forge.Repo, types ...forge.IssueType) {
	f.mu.Lock()
	f.repo(r).issueTypes = types
	f.mu.Unlock()
}

// SetAssignable sets the assignable users.
func (f *Fake) SetAssignable(r forge.Repo, logins ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rs := f.repo(r)
	rs.assignable = nil
	for _, l := range logins {
		rs.assignable = append(rs.assignable, forge.User{Login: l})
	}
}

// SetPermission sets login's permission on r.
func (f *Fake) SetPermission(r forge.Repo, login string, p forge.Permission) {
	f.mu.Lock()
	f.repo(r).perms[strings.ToLower(login)] = p
	f.mu.Unlock()
}

// DefaultHeadSHA is the head of a Fake repository's default branch
// ("main") until SetDefaultBranch changes it.
const DefaultHeadSHA = "0123456789abcdef0123456789abcdef01234567"

// SetDefaultBranch sets the default branch and its head commit.
func (f *Fake) SetDefaultBranch(r forge.Repo, b forge.Branch) {
	f.mu.Lock()
	f.repo(r).branch = b
	f.mu.Unlock()
}

// SetCodeowners sets the CODEOWNERS content.
func (f *Fake) SetCodeowners(r forge.Repo, content string) {
	f.mu.Lock()
	f.repo(r).codeowners = content
	f.mu.Unlock()
}

// SetPrivate sets the visibility Discover reports for r.
func (f *Fake) SetPrivate(r forge.Repo, private bool) {
	f.mu.Lock()
	f.repo(r).private = private
	f.mu.Unlock()
}

// DisableIssues turns issues off (or on again) in r: CreateIssue then
// wraps forge.ErrForbidden, as GitHub's 410 does.
func (f *Fake) DisableIssues(r forge.Repo, off bool) {
	f.mu.Lock()
	f.repo(r).noIssues = off
	f.mu.Unlock()
}

// Reviews returns the reviews posted on pull request n.
func (f *Fake) Reviews(r forge.Repo, n int) []PostedReview {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.repo(r).reviews[n])
}

// Comments returns the comments on s, oldest first.
func (f *Fake) Comments(r forge.Repo, s forge.Subject) []forge.Comment {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []forge.Comment
	for _, c := range f.repo(r).comments {
		if c.Subject == s {
			out = append(out, *c)
		}
	}
	return out
}

// Reactions returns the reactions added in r.
func (f *Fake) Reactions(r forge.Repo) []Reaction {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.repo(r).reactions)
}

// FailNext makes the next call of method (a Forge method name such as
// "ListChangedPulls") return err. Several calls queue up.
func (f *Fake) FailNext(method string, err error) {
	f.mu.Lock()
	f.failures[method] = append(f.failures[method], err)
	f.mu.Unlock()
}

// RateLimitUntil makes every call fail with a *forge.RateLimitError until
// the Fake's clock reaches t.
func (f *Fake) RateLimitUntil(t time.Time) {
	f.mu.Lock()
	f.rateLimited = t
	f.mu.Unlock()
}

// Calls reports how often method was called.
func (f *Fake) Calls(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[method]
}

// NotModified reports how often a polling method answered not-modified.
func (f *Fake) NotModified(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.notModified[method]
}

// enter counts a call and returns its injected failure, if any. The caller
// holds f.mu.
func (f *Fake) enter(method string) error {
	f.calls[method]++
	if q := f.failures[method]; len(q) > 0 {
		f.failures[method] = q[1:]
		return q[0]
	}
	if f.now.Before(f.rateLimited) {
		return &forge.RateLimitError{RetryAt: f.rateLimited}
	}
	return nil
}

// ---- forge.Forge ----

// Capabilities implements forge.Forge.
func (f *Fake) Capabilities() forge.Capabilities {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.caps
}

// SetCapabilities replaces what Capabilities reports, for tests of callers
// that degrade on a forge without some ability. The Fake's methods keep
// working whatever it reports.
func (f *Fake) SetCapabilities(c forge.Capabilities) {
	f.mu.Lock()
	f.caps = c
	f.mu.Unlock()
}

// SetHandle sets the login Handle reports, "" for none.
func (f *Fake) SetHandle(login string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handle = login
}

// Handle implements forge.Forge.
func (f *Fake) Handle() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.handle
}

// Self implements forge.Forge.
func (f *Fake) Self(context.Context) (forge.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("Self"); err != nil {
		return forge.User{}, err
	}
	return f.self, nil
}

// Discover implements forge.Forge.
func (f *Fake) Discover(context.Context) (forge.Discovery, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("Discover"); err != nil {
		return forge.Discovery{}, err
	}
	d := forge.Discovery{Accounts: []string{}, Repositories: []forge.DiscoveredRepo{}}
	seen := map[string]bool{}
	for key, rs := range f.repos {
		r, err := forge.ParseRepo(key)
		if err != nil {
			continue
		}
		if !seen[r.Owner] {
			seen[r.Owner] = true
			d.Accounts = append(d.Accounts, r.Owner)
		}
		d.Repositories = append(d.Repositories, forge.DiscoveredRepo{Repo: r, Private: rs.private})
	}
	slices.Sort(d.Accounts)
	slices.SortFunc(d.Repositories, func(a, b forge.DiscoveredRepo) int { return strings.Compare(a.Repo.FullName(), b.Repo.FullName()) })
	if f.MaxDiscovered > 0 && len(d.Repositories) > f.MaxDiscovered {
		d.Repositories, d.Truncated = d.Repositories[:f.MaxDiscovered], true
	}
	return d, nil
}

// page applies Since, ordering, the cap and the ETag to a listing.
func page[T any](f *Fake, method string, q forge.PollQuery, items []T, updated func(T) time.Time) forge.Page[T] {
	var out []T
	for _, it := range items {
		if !updated(it).Before(q.Since) {
			out = append(out, it)
		}
	}
	slices.SortStableFunc(out, func(a, b T) int { return updated(a).Compare(updated(b)) })
	truncated := false
	if f.MaxItems > 0 && len(out) > f.MaxItems {
		out, truncated = out[:f.MaxItems], true
	}
	raw, _ := json.Marshal(struct {
		Since time.Time
		Items []T
	}{q.Since, out})
	sum := sha256.Sum256(raw)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	if q.ETag != "" && q.ETag == etag {
		f.notModified[method]++
		return forge.Page[T]{ETag: etag, NotModified: true}
	}
	return forge.Page[T]{Items: out, ETag: etag, Truncated: truncated}
}

// ListChangedIssues implements forge.Forge.
func (f *Fake) ListChangedIssues(_ context.Context, r forge.Repo, q forge.PollQuery) (forge.Page[forge.Issue], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("ListChangedIssues"); err != nil {
		return forge.Page[forge.Issue]{}, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return forge.Page[forge.Issue]{}, err
	}
	var all []forge.Issue
	for _, is := range rs.issues {
		all = append(all, cloneIssue(*is))
	}
	slices.SortFunc(all, func(a, b forge.Issue) int { return a.Number - b.Number })
	return page(f, "ListChangedIssues", q, all, func(i forge.Issue) time.Time { return i.UpdatedAt }), nil
}

// ListChangedPulls implements forge.Forge.
func (f *Fake) ListChangedPulls(_ context.Context, r forge.Repo, q forge.PollQuery) (forge.Page[forge.PullRequest], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("ListChangedPulls"); err != nil {
		return forge.Page[forge.PullRequest]{}, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return forge.Page[forge.PullRequest]{}, err
	}
	return page(f, "ListChangedPulls", q, f.sortedPulls(rs), func(p forge.PullRequest) time.Time { return p.UpdatedAt }), nil
}

func (f *Fake) sortedPulls(rs *repoState) []forge.PullRequest {
	var all []forge.PullRequest
	for _, p := range rs.pulls {
		all = append(all, clonePull(*p))
	}
	slices.SortFunc(all, func(a, b forge.PullRequest) int { return a.Number - b.Number })
	return all
}

// ListComments implements forge.Forge.
func (f *Fake) ListComments(_ context.Context, r forge.Repo, q forge.PollQuery) (forge.Page[forge.Comment], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("ListComments"); err != nil {
		return forge.Page[forge.Comment]{}, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return forge.Page[forge.Comment]{}, err
	}
	all := make([]forge.Comment, 0, len(rs.comments))
	for _, c := range rs.comments {
		all = append(all, clipComment(*c))
	}
	return page(f, "ListComments", q, all, func(c forge.Comment) time.Time { return c.UpdatedAt }), nil
}

// ListOpenPulls implements forge.Forge.
func (f *Fake) ListOpenPulls(_ context.Context, r forge.Repo) ([]forge.PullRequest, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("ListOpenPulls"); err != nil {
		return nil, false, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return nil, false, err
	}
	var out []forge.PullRequest
	for _, p := range f.sortedPulls(rs) {
		if p.State == forge.StateOpen {
			out = append(out, p)
		}
	}
	slices.Reverse(out)
	if f.MaxItems > 0 && len(out) > f.MaxItems {
		return out[:f.MaxItems], true, nil
	}
	return out, false, nil
}

// ListOpenIssues implements forge.Forge: open issues, newest first, cut
// at MaxItems like the polling pages.
func (f *Fake) ListOpenIssues(_ context.Context, r forge.Repo) ([]forge.Issue, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("ListOpenIssues"); err != nil {
		return nil, false, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return nil, false, err
	}
	out := []forge.Issue{}
	for _, is := range rs.issues {
		if is.State == forge.StateOpen {
			out = append(out, cloneIssue(*is))
		}
	}
	slices.SortFunc(out, func(a, b forge.Issue) int { return b.Number - a.Number })
	if f.MaxItems > 0 && len(out) > f.MaxItems {
		return out[:f.MaxItems], true, nil
	}
	return out, false, nil
}

// GetIssue implements forge.Forge.
func (f *Fake) GetIssue(_ context.Context, r forge.Repo, n int) (forge.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("GetIssue"); err != nil {
		return forge.Issue{}, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return forge.Issue{}, err
	}
	is, ok := rs.issues[n]
	if !ok {
		return forge.Issue{}, fmt.Errorf("issue %d: %w", n, forge.ErrNotFound)
	}
	return cloneIssue(*is), nil
}

// GetPull implements forge.Forge.
func (f *Fake) GetPull(_ context.Context, r forge.Repo, n int) (forge.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("GetPull"); err != nil {
		return forge.PullRequest{}, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return forge.PullRequest{}, err
	}
	p, ok := rs.pulls[n]
	if !ok {
		return forge.PullRequest{}, fmt.Errorf("pull request %d: %w", n, forge.ErrNotFound)
	}
	return clonePull(*p), nil
}

// GetPullDiff implements forge.Forge.
func (f *Fake) GetPullDiff(_ context.Context, r forge.Repo, n int) (forge.Diff, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("GetPullDiff"); err != nil {
		return forge.Diff{}, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return forge.Diff{}, err
	}
	if _, ok := rs.pulls[n]; !ok {
		return forge.Diff{}, fmt.Errorf("pull request %d: %w", n, forge.ErrNotFound)
	}
	d := rs.diffs[n]
	d.Files = slices.Clone(d.Files)
	return d, nil
}

// ListLabels implements forge.Forge.
func (f *Fake) ListLabels(_ context.Context, r forge.Repo) ([]forge.Label, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("ListLabels"); err != nil {
		return nil, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return nil, err
	}
	return append([]forge.Label{}, rs.labels...), nil
}

// ListAssignableUsers implements forge.Forge.
func (f *Fake) ListAssignableUsers(_ context.Context, r forge.Repo) ([]forge.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("ListAssignableUsers"); err != nil {
		return nil, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return nil, err
	}
	return append([]forge.User{}, rs.assignable...), nil
}

// ListIssueTypes implements forge.Forge.
func (f *Fake) ListIssueTypes(_ context.Context, r forge.Repo) ([]forge.IssueType, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("ListIssueTypes"); err != nil {
		return nil, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return nil, err
	}
	return append([]forge.IssueType{}, rs.issueTypes...), nil
}

// UserPermission implements forge.Forge.
func (f *Fake) UserPermission(_ context.Context, r forge.Repo, login string) (forge.Permission, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("UserPermission"); err != nil {
		return forge.PermissionNone, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return forge.PermissionNone, err
	}
	return rs.perms[strings.ToLower(login)], nil
}

// Codeowners implements forge.Forge.
func (f *Fake) Codeowners(_ context.Context, r forge.Repo) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("Codeowners"); err != nil {
		return "", err
	}
	rs, err := f.existing(r)
	if err != nil {
		return "", err
	}
	return rs.codeowners, nil
}

// ListSubjectComments implements forge.Forge.
func (f *Fake) ListSubjectComments(_ context.Context, r forge.Repo, s forge.Subject) ([]forge.Comment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("ListSubjectComments"); err != nil {
		return nil, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return nil, err
	}
	if err := f.subjectExists(rs, s); err != nil {
		return nil, err
	}
	out := []forge.Comment{}
	for _, c := range rs.comments {
		if c.Subject == s {
			out = append(out, clipComment(*c))
		}
	}
	return out, nil
}

// ListRecentIssues implements forge.Forge.
func (f *Fake) ListRecentIssues(_ context.Context, r forge.Repo, limit int) ([]forge.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("ListRecentIssues"); err != nil {
		return nil, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return nil, err
	}
	var all []forge.Issue
	for _, is := range rs.issues {
		if is.State == forge.StateOpen {
			all = append(all, cloneIssue(*is))
		}
	}
	slices.SortFunc(all, func(a, b forge.Issue) int { return b.Number - a.Number })
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	return all, nil
}

// SearchIssues implements forge.Forge like GitHub's search: issues open or
// closed whose title or body contains any of words (case-insensitive),
// ranked by the number of distinct words matched, newest first among
// equals.
func (f *Fake) SearchIssues(_ context.Context, r forge.Repo, words []string, limit int) ([]forge.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("SearchIssues"); err != nil {
		return nil, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return nil, err
	}
	var terms []string
	for _, w := range words {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" && !slices.Contains(terms, w) {
			terms = append(terms, w)
		}
	}
	if len(terms) == 0 {
		return nil, nil
	}
	type hit struct {
		is    forge.Issue
		score int
	}
	var hits []hit
	for _, is := range rs.issues {
		text := strings.ToLower(is.Title + "\n" + is.Body)
		score := 0
		for _, t := range terms {
			if strings.Contains(text, t) {
				score++
			}
		}
		if score > 0 {
			hits = append(hits, hit{cloneIssue(*is), score})
		}
	}
	slices.SortFunc(hits, func(a, b hit) int {
		return cmp.Or(b.score-a.score, b.is.CreatedAt.Compare(a.is.CreatedAt), b.is.Number-a.is.Number)
	})
	out := []forge.Issue{}
	for _, h := range hits {
		if limit > 0 && len(out) == limit {
			break
		}
		out = append(out, h.is)
	}
	return out, nil
}

// ListLabelEvents implements forge.Forge: label changes on issues, newest
// first, with each issue's current title.
func (f *Fake) ListLabelEvents(_ context.Context, r forge.Repo, limit int) ([]forge.LabelEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("ListLabelEvents"); err != nil {
		return nil, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return nil, err
	}
	out := []forge.LabelEvent{}
	for _, ev := range slices.Backward(rs.labelEvents) {
		if limit > 0 && len(out) == limit {
			break
		}
		if is := rs.issues[ev.Issue]; is != nil {
			ev.Title = is.Title
		}
		out = append(out, ev)
	}
	return out, nil
}

// IssueLabelEvents implements forge.Forge: one issue's label changes,
// oldest first, with its current title. A pull request is ErrNotFound.
func (f *Fake) IssueLabelEvents(_ context.Context, r forge.Repo, n int) ([]forge.LabelEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("IssueLabelEvents"); err != nil {
		return nil, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return nil, err
	}
	is := rs.issues[n]
	if is == nil {
		return nil, fmt.Errorf("issue %d: %w", n, forge.ErrNotFound)
	}
	out := []forge.LabelEvent{}
	for _, ev := range rs.labelEvents {
		if ev.Issue == n {
			ev.Title = is.Title
			out = append(out, ev)
		}
	}
	return out, nil
}

// DefaultBranch implements forge.Forge.
func (f *Fake) DefaultBranch(_ context.Context, r forge.Repo) (forge.Branch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("DefaultBranch"); err != nil {
		return forge.Branch{}, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return forge.Branch{}, err
	}
	if rs.branch.Name == "" {
		return forge.Branch{Name: "main", SHA: DefaultHeadSHA}, nil
	}
	return rs.branch, nil
}

// CloneCredentials implements forge.Forge. The token names the access, so
// tests can tell read from write credentials.
func (f *Fake) CloneCredentials(_ context.Context, r forge.Repo, readOnly bool) (forge.CloneCredentials, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("CloneCredentials"); err != nil {
		return forge.CloneCredentials{}, err
	}
	if _, err := f.existing(r); err != nil {
		return forge.CloneCredentials{}, err
	}
	tok := "fake-write-token"
	if readOnly {
		tok = "fake-read-token"
	}
	return forge.CloneCredentials{URL: "https://forge.test/" + r.FullName() + ".git", Username: "x-access-token",
		Token: tok, ExpiresAt: f.now.Add(time.Hour)}, nil
}

// PostReview implements forge.Forge with the same rules as the real
// implementations: one review per head SHA, and comments off the diff (or
// ranges across hunks) folded into the body, before the footer.
func (f *Fake) PostReview(_ context.Context, r forge.Repo, n int, rv forge.Review) (forge.PostedReview, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("PostReview"); err != nil {
		return forge.PostedReview{}, err
	}
	if rv.Verdict != forge.VerdictComment && rv.Verdict != forge.VerdictRequestChanges {
		return forge.PostedReview{}, fmt.Errorf("verdict %q: %w", rv.Verdict, forge.ErrInvalid)
	}
	rs, err := f.existing(r)
	if err != nil {
		return forge.PostedReview{}, err
	}
	if _, ok := rs.pulls[n]; !ok {
		return forge.PostedReview{}, fmt.Errorf("pull request %d: %w", n, forge.ErrNotFound)
	}
	url := fmt.Sprintf("https://forge.test/%s/pull/%d#review", r, n)
	for _, x := range rs.reviews[n] {
		if strings.EqualFold(x.Author, f.self.Login) && x.HeadSHA == rv.HeadSHA {
			return forge.PostedReview{URL: url, AlreadyPosted: true}, nil
		}
	}
	inline, folded := splitReviewComments(rv.Comments, forge.ChangedLines(rs.diffs[n]))
	body := forge.ReviewBody(rv.Body, folded, rv.Footer)
	f.next++
	f.tick()
	rs.reviews[n] = append(rs.reviews[n], PostedReview{ID: f.next, Author: f.self.Login, HeadSHA: rv.HeadSHA,
		Verdict: rv.Verdict, Body: body, Comments: inline})
	state := forge.ReviewCommented
	if rv.Verdict == forge.VerdictRequestChanges {
		state = forge.ReviewChangesRequested
	}
	rs.feedback[n] = append(rs.feedback[n], &forge.Feedback{ID: f.next, Kind: forge.FeedbackReview, Author: f.self.Login,
		Body: body, State: state, CommitSHA: rv.HeadSHA, URL: url, CreatedAt: f.now})
	return forge.PostedReview{URL: url, Body: body, Inline: inline, Folded: folded}, nil
}

// RemoveReviewRequest implements forge.Forge.
func (f *Fake) RemoveReviewRequest(_ context.Context, r forge.Repo, n int, login string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("RemoveReviewRequest"); err != nil {
		return err
	}
	rs, err := f.existing(r)
	if err != nil {
		return err
	}
	p, ok := rs.pulls[n]
	if !ok {
		return fmt.Errorf("pull request %d: %w", n, forge.ErrNotFound)
	}
	kept := slices.DeleteFunc(slices.Clone(p.RequestedReviewers), func(l string) bool { return strings.EqualFold(l, login) })
	if len(kept) != len(p.RequestedReviewers) {
		p.RequestedReviewers = kept
		p.UpdatedAt = f.tick()
	}
	return nil
}

// UpsertComment implements forge.Forge.
func (f *Fake) UpsertComment(_ context.Context, r forge.Repo, s forge.Subject, marker, body string) (forge.Comment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("UpsertComment"); err != nil {
		return forge.Comment{}, err
	}
	if err := forge.ValidMarker(marker); err != nil {
		return forge.Comment{}, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return forge.Comment{}, err
	}
	if err := f.subjectExists(rs, s); err != nil {
		return forge.Comment{}, err
	}
	text := forge.WithMarker(marker, body)
	for _, c := range rs.comments {
		if c.Subject == s && strings.EqualFold(c.Author.Login, f.self.Login) && forge.HasMarker(c.Body, marker) {
			c.Body = text
			c.UpdatedAt = f.tick()
			return *c, nil
		}
	}
	return *f.addComment(rs, r, s, f.self, text), nil
}

// CreateIssue implements forge.Forge. Like GitHub's adapter it first looks
// for the bot's own issue carrying the marker; unlike a real forge it
// keeps unknown labels as given.
func (f *Fake) CreateIssue(_ context.Context, r forge.Repo, n forge.NewIssue) (forge.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("CreateIssue"); err != nil {
		return forge.Issue{}, err
	}
	if err := n.Validate(); err != nil {
		return forge.Issue{}, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return forge.Issue{}, err
	}
	if rs.noIssues {
		return forge.Issue{}, fmt.Errorf("issues are disabled: %w", forge.ErrForbidden)
	}
	for _, is := range f.sortedIssues(rs) {
		if strings.EqualFold(is.Author.Login, f.self.Login) && forge.HasMarker(is.Body, n.Marker) {
			return cloneIssue(is), nil
		}
	}
	rs.number++
	now := f.tick()
	is := &forge.Issue{Number: rs.number, Title: n.Title, Body: n.MarkedBody(), State: forge.StateOpen,
		Author: f.self, Labels: append([]string{}, n.Labels...), Assignees: []string{},
		URL: fmt.Sprintf("https://forge.test/%s/issues/%d", r, rs.number), CreatedAt: now, UpdatedAt: now}
	rs.issues[is.Number] = is
	return cloneIssue(*is), nil
}

func (f *Fake) sortedIssues(rs *repoState) []forge.Issue {
	out := make([]forge.Issue, 0, len(rs.issues))
	for _, is := range rs.issues {
		out = append(out, *is)
	}
	slices.SortFunc(out, func(a, b forge.Issue) int { return b.Number - a.Number })
	return out
}

func (f *Fake) subjectExists(rs *repoState, s forge.Subject) error {
	if s.Pull {
		if _, ok := rs.pulls[s.Number]; !ok {
			return fmt.Errorf("pull request %d: %w", s.Number, forge.ErrNotFound)
		}
		return nil
	}
	if _, ok := rs.issues[s.Number]; !ok {
		return fmt.Errorf("issue %d: %w", s.Number, forge.ErrNotFound)
	}
	return nil
}

// labelsOf returns a pointer to the label and assignee lists of s and a
// function that bumps its updated_at.
func (f *Fake) fieldsOf(rs *repoState, s forge.Subject) (labels, assignees *[]string, bump func(), err error) {
	if err := f.subjectExists(rs, s); err != nil {
		return nil, nil, nil, err
	}
	if s.Pull {
		p := rs.pulls[s.Number]
		return &p.Labels, &p.Assignees, func() { p.UpdatedAt = f.tick() }, nil
	}
	is := rs.issues[s.Number]
	return &is.Labels, &is.Assignees, func() { is.UpdatedAt = f.tick() }, nil
}

// AddLabels implements forge.Forge.
func (f *Fake) AddLabels(_ context.Context, r forge.Repo, s forge.Subject, labels []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("AddLabels"); err != nil {
		return err
	}
	rs, err := f.existing(r)
	if err != nil {
		return err
	}
	cur, _, bump, err := f.fieldsOf(rs, s)
	if err != nil {
		return err
	}
	var added []string
	for _, l := range labels {
		if !slices.Contains(*cur, l) {
			*cur = append(*cur, l)
			added = append(added, l)
		}
	}
	bump()
	for _, l := range added {
		f.recordLabel(rs, s, f.self.Login, l, true)
	}
	return nil
}

// RemoveLabel implements forge.Forge.
func (f *Fake) RemoveLabel(_ context.Context, r forge.Repo, s forge.Subject, label string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("RemoveLabel"); err != nil {
		return err
	}
	rs, err := f.existing(r)
	if err != nil {
		return err
	}
	cur, _, bump, err := f.fieldsOf(rs, s)
	if err != nil {
		return err
	}
	if i := slices.Index(*cur, label); i >= 0 {
		*cur = slices.Delete(*cur, i, i+1)
		bump()
		f.recordLabel(rs, s, f.self.Login, label, false)
	}
	return nil
}

// SetAssignees implements forge.Forge.
func (f *Fake) SetAssignees(_ context.Context, r forge.Repo, s forge.Subject, logins []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("SetAssignees"); err != nil {
		return err
	}
	rs, err := f.existing(r)
	if err != nil {
		return err
	}
	_, cur, bump, err := f.fieldsOf(rs, s)
	if err != nil {
		return err
	}
	*cur = append([]string{}, logins...)
	bump()
	return nil
}

// SetIssueType implements forge.Forge. A name that is not one of the
// repository's issue types answers ErrInvalid, as GitHub's 422 does.
func (f *Fake) SetIssueType(_ context.Context, r forge.Repo, n int, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("SetIssueType"); err != nil {
		return err
	}
	rs, err := f.existing(r)
	if err != nil {
		return err
	}
	is, ok := rs.issues[n]
	if !ok {
		return fmt.Errorf("issue %d: %w", n, forge.ErrNotFound)
	}
	i := slices.IndexFunc(rs.issueTypes, func(t forge.IssueType) bool { return strings.EqualFold(t.Name, name) })
	if i < 0 {
		return fmt.Errorf("issue type %q: %w", name, forge.ErrInvalid)
	}
	is.Type = rs.issueTypes[i].Name
	is.UpdatedAt = f.tick()
	return nil
}

// AddReaction implements forge.Forge.
func (f *Fake) AddReaction(_ context.Context, r forge.Repo, t forge.ReactionTarget, re forge.Reaction) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("AddReaction"); err != nil {
		return err
	}
	rs, err := f.existing(r)
	if err != nil {
		return err
	}
	if err := f.subjectExists(rs, t.Subject); err != nil {
		return err
	}
	switch {
	case t.CommentID != 0 && t.Inline:
		if f.inline(rs, t.Subject.Number, t.CommentID) == nil {
			return fmt.Errorf("inline comment %d: %w", t.CommentID, forge.ErrNotFound)
		}
	case t.CommentID != 0:
		rs.userReactions[t.CommentID] = append(rs.userReactions[t.CommentID],
			forge.UserReaction{Login: f.self.Login, Reaction: re, At: f.now})
	}
	rs.reactions = append(rs.reactions, Reaction{Target: t, Reaction: re})
	return nil
}

// The clones clip text on the way out, as every real implementation does,
// so a test that seeds a huge body sees what a forge would hand over.
func clipComment(c forge.Comment) forge.Comment {
	c.Body = forge.ClipText(c.Body, forge.MaxTextBytes)
	return c
}

func cloneIssue(is forge.Issue) forge.Issue {
	is.Title, is.Body = forge.ClipText(is.Title, forge.MaxTextBytes), forge.ClipText(is.Body, forge.MaxTextBytes)
	is.Labels = append([]string{}, is.Labels...)
	is.Assignees = append([]string{}, is.Assignees...)
	return is
}

func clonePull(p forge.PullRequest) forge.PullRequest {
	p.Title, p.Body = forge.ClipText(p.Title, forge.MaxTextBytes), forge.ClipText(p.Body, forge.MaxTextBytes)
	p.Labels = append([]string{}, p.Labels...)
	p.Assignees = append([]string{}, p.Assignees...)
	p.RequestedReviewers = slices.Clone(p.RequestedReviewers)
	return p
}

// Kind is the connection kind of the Fake's Driver.
const Kind forge.Kind = "fake"

// Driver returns a forge.Driver that hands out f for every connection, so
// code that goes through forge.Factory can run against the Fake. It is
// also the smallest example of an adapter for a token-based platform: no
// config fields, a one-line secret, no handle, and none of the optional
// Registrar, Installer and Guide.
func Driver(f *Fake) forge.Driver { return fakeDriver{f} }

type fakeDriver struct{ f *Fake }

// Platform describes the Fake as a platform whose connections are one
// access token.
func (fakeDriver) Platform() forge.Platform {
	return forge.Platform{
		Kind:           Kind,
		Name:           "Fake forge",
		Identity:       "access token",
		DefaultBaseURL: "https://forge.example/api",
		BaseURLHelp:    "The fake answers on any address.",
		Fields:         []forge.Field{},
		Secret: forge.Field{Key: "token", Label: "Access token", Required: true, MaxLen: 4096,
			Help: "Any one-line value."},
	}
}

// Validate refuses a token with a line break, the one check a token-based
// adapter makes without calling its platform.
func (fakeDriver) Validate(_ forge.Connection, secret []byte) error {
	if strings.ContainsAny(string(secret), "\r\n") {
		return errors.New("token: must be one line")
	}
	return nil
}

func (d fakeDriver) New(forge.Connection, []byte, forge.Settings) (forge.Forge, error) {
	return d.f, nil
}

// FailCheck makes the self-check id fail with message and hint until
// PassCheck. Unlisted checks pass.
func (f *Fake) FailCheck(id, message, hint string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failedChecks == nil {
		f.failedChecks = map[string]forge.Check{}
	}
	f.failedChecks[id] = forge.Check{ID: id, Message: message, Hint: hint}
}

// PassCheck undoes FailCheck.
func (f *Fake) PassCheck(id string) {
	f.mu.Lock()
	delete(f.failedChecks, id)
	f.mu.Unlock()
}

func (f *Fake) checks(ids []string, pass map[string]string) []forge.Check {
	out := make([]forge.Check, 0, len(ids))
	for _, id := range ids {
		if c, ok := f.failedChecks[id]; ok {
			out = append(out, c)
			continue
		}
		out = append(out, forge.Check{ID: id, OK: true, Message: pass[id]})
	}
	return out
}

// VerifyConnection implements forge.Forge.
func (f *Fake) VerifyConnection(ctx context.Context) ([]forge.Check, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["VerifyConnection"]++
	return f.checks([]string{forge.CheckCredentials, forge.CheckPermissions, forge.CheckInstallations}, map[string]string{
		forge.CheckCredentials:   "The fake forge accepted the credentials.",
		forge.CheckPermissions:   "The fake forge grants every permission.",
		forge.CheckInstallations: "The fake forge is installed.",
	}), nil
}

// VerifyRepository implements forge.Forge. A repository the Fake does not
// know fails the installation check.
func (f *Fake) VerifyRepository(ctx context.Context, r forge.Repo) ([]forge.Check, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["VerifyRepository"]++
	out := f.checks([]string{forge.CheckRepoInstalled, forge.CheckRepoReadable}, map[string]string{
		forge.CheckRepoInstalled: "The fake forge can see " + r.FullName() + ".",
		forge.CheckRepoReadable:  "The fake forge can read " + r.FullName() + ".",
	})
	if _, err := f.existing(r); err != nil {
		out[0] = forge.Check{ID: forge.CheckRepoInstalled, Message: r.FullName() + " does not exist on the fake forge.",
			Hint: "Add it with Fake.AddRepo."}
		out[1].OK, out[1].Message = false, "Skipped because the repository is not reachable."
	}
	return out, nil
}

// splitReviewComments separates the comments that can sit on the diff from
// the ones that must go into the body. A comment is inline when its line
// is on the new side of the diff and, for a range, when the whole range is
// in one hunk. A range that is not is folded whole rather than shortened
// to its last line: its body may carry a suggestion that replaces exactly
// the range, which on a single line would replace the wrong code. Choosing
// a different anchor is up to the caller. Comments with an empty body are
// dropped. It is how GitHub places them, which the fake mimics.
func splitReviewComments(comments []forge.ReviewComment, lines map[string]map[int]int) (inline, folded []forge.ReviewComment) {
	for _, c := range comments {
		c.Path, c.Body = forge.CleanPath(c.Path), strings.TrimSpace(c.Body)
		if !c.IsRange() {
			c.StartLine = 0
		}
		if c.Body == "" {
			continue
		}
		_, onDiff := lines[c.Path][c.Line]
		if c.Line > 0 && onDiff && (!c.IsRange() || forge.RangeInHunk(lines, c.Path, c.StartLine, c.Line)) {
			inline = append(inline, c)
		} else {
			folded = append(folded, c)
		}
	}
	return inline, folded
}
