package forgetest

import (
	"cmp"
	"context"
	"crypto/sha1" //nolint:gosec // commit ids look like git's, nothing relies on the hash being strong
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// FakeCommit is a commit the Fake made through CommitFiles. Files is the
// whole tree after the commit, path to file; Changed are the files the
// commit was given.
type FakeCommit struct {
	SHA     string
	Parent  string
	Branch  string
	Message string
	Files   map[string]forge.FileChange
	Changed []forge.FileChange
}

func cloneCommit(c FakeCommit) FakeCommit {
	c.Files = maps.Clone(c.Files)
	c.Changed = slices.Clone(c.Changed)
	return c
}

// Reply is an answer the bot gave to review feedback through
// ReplyFeedback.
type Reply struct {
	Number int
	To     forge.Feedback
	Body   string
}

// ---- test API ----

// SetBranch points branch name of r at sha, creating it when absent. For
// the default branch use SetDefaultBranch.
func (f *Fake) SetBranch(r forge.Repo, name, sha string) {
	f.mu.Lock()
	f.repo(r).branches[name] = sha
	f.mu.Unlock()
}

// Commits returns the commits CommitFiles made in r, oldest first.
func (f *Fake) Commits(r forge.Repo) []FakeCommit {
	f.mu.Lock()
	defer f.mu.Unlock()
	rs := f.repo(r)
	out := make([]FakeCommit, 0, len(rs.commitOrder))
	for _, sha := range rs.commitOrder {
		out = append(out, cloneCommit(*rs.commits[sha]))
	}
	return out
}

// Commit returns commit sha of r, if CommitFiles made it.
func (f *Fake) Commit(r forge.Repo, sha string) (FakeCommit, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.repo(r).commits[sha]
	if !ok || c.Branch == "" {
		return FakeCommit{}, false
	}
	return cloneCommit(*c), true
}

// Branches returns every branch head of r, the default branch included.
func (f *Fake) Branches(r forge.Repo) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	rs := f.repo(r)
	out := maps.Clone(rs.branches)
	def := f.defaultBranch(rs)
	out[def.Name] = def.SHA
	return out
}

// OpenedPulls returns the pull requests OpenPull opened in r, oldest
// first, as they are now.
func (f *Fake) OpenedPulls(r forge.Repo) []forge.PullRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	rs := f.repo(r)
	out := make([]forge.PullRequest, 0, len(rs.opened))
	for _, n := range rs.opened {
		out = append(out, clonePull(*rs.pulls[n]))
	}
	return out
}

// Replies returns the bot's answers to review feedback in r, oldest first.
func (f *Fake) Replies(r forge.Repo) []Reply {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.repo(r).replies)
}

// React adds login's reaction to conversation comment id, as a person
// reacting on the forge would.
func (f *Fake) React(r forge.Repo, commentID int64, login string, re forge.Reaction) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rs := f.repo(r)
	if !slices.ContainsFunc(rs.comments, func(c *forge.Comment) bool { return c.ID == commentID }) {
		panic(fmt.Sprintf("forgetest: no comment %d in %s", commentID, r))
	}
	rs.userReactions[commentID] = append(rs.userReactions[commentID], forge.UserReaction{Login: login, Reaction: re, At: f.tick()})
}

// AddFeedback adds review feedback on pull request n as fb.Author: a
// submitted review (Kind FeedbackReview, State one of the Review* states)
// or an inline comment (FeedbackInline, InReplyTo for a reply). ID, URL
// and CreatedAt are assigned, CommitSHA defaults to the pull request's
// head, and the stored feedback is returned.
func (f *Fake) AddFeedback(r forge.Repo, n int, fb forge.Feedback) forge.Feedback {
	f.mu.Lock()
	defer f.mu.Unlock()
	rs := f.repo(r)
	p := rs.pulls[n]
	if p == nil {
		panic(fmt.Sprintf("forgetest: no pull request %d in %s", n, r))
	}
	if fb.Kind != forge.FeedbackReview && fb.Kind != forge.FeedbackInline {
		panic(fmt.Sprintf("forgetest: feedback kind %q", fb.Kind))
	}
	return *f.addFeedback(rs, r, p, fb)
}

func (f *Fake) addFeedback(rs *repoState, r forge.Repo, p *forge.PullRequest, fb forge.Feedback) *forge.Feedback {
	f.next++
	fb.ID = f.next
	fb.CreatedAt = f.tick()
	fb.CommitSHA = cmp.Or(fb.CommitSHA, p.HeadSHA)
	anchor := "discussion_r"
	if fb.Kind == forge.FeedbackReview {
		anchor = "pullrequestreview-"
	}
	fb.URL = fmt.Sprintf("https://forge.test/%s/pull/%d#%s%d", r, p.Number, anchor, fb.ID)
	rs.feedback[p.Number] = append(rs.feedback[p.Number], &fb)
	return &fb
}

func (f *Fake) inline(rs *repoState, n int, id int64) *forge.Feedback {
	for _, fb := range rs.feedback[n] {
		if fb.ID == id && fb.Kind == forge.FeedbackInline {
			return fb
		}
	}
	return nil
}

func (f *Fake) defaultBranch(rs *repoState) forge.Branch {
	if rs.branch.Name == "" {
		return forge.Branch{Name: "main", SHA: DefaultHeadSHA}
	}
	return rs.branch
}

// head is the head of branch name, the default branch included.
func (f *Fake) head(rs *repoState, name string) (string, bool) {
	if def := f.defaultBranch(rs); def.Name == name {
		return def.SHA, true
	}
	sha, ok := rs.branches[name]
	return sha, ok
}

// commit returns commit sha. A branch head the Fake did not make (seeded
// with SetBranch or SetDefaultBranch) is a commit with an empty tree.
func (f *Fake) commit(rs *repoState, sha string) (*FakeCommit, bool) {
	if c, ok := rs.commits[sha]; ok {
		return c, true
	}
	if f.defaultBranch(rs).SHA == sha || slices.Contains(slices.Collect(maps.Values(rs.branches)), sha) {
		c := &FakeCommit{SHA: sha, Files: map[string]forge.FileChange{}}
		rs.commits[sha] = c
		return c, true
	}
	return nil, false
}

// ---- forge.Forge ----

// ListCommentReactions implements forge.Forge.
func (f *Fake) ListCommentReactions(_ context.Context, r forge.Repo, commentID int64) ([]forge.UserReaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("ListCommentReactions"); err != nil {
		return nil, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(rs.comments, func(c *forge.Comment) bool { return c.ID == commentID }) {
		return nil, fmt.Errorf("comment %d: %w", commentID, forge.ErrNotFound)
	}
	return append([]forge.UserReaction{}, rs.userReactions[commentID]...), nil
}

// GetBranch implements forge.Forge.
func (f *Fake) GetBranch(_ context.Context, r forge.Repo, name string) (forge.Branch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("GetBranch"); err != nil {
		return forge.Branch{}, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return forge.Branch{}, err
	}
	sha, ok := f.head(rs, name)
	if !ok {
		return forge.Branch{}, fmt.Errorf("branch %s: %w", name, forge.ErrNotFound)
	}
	return forge.Branch{Name: name, SHA: sha}, nil
}

// CommitFiles implements forge.Forge with the same rules as the real
// implementations. Deleting a path the parent does not have is ErrInvalid,
// as GitHub refuses such a tree. Open pull requests from the branch move
// to the new head. FailNext("CommitFiles", forge.ErrForbidden) stands in
// for a connection without write access.
func (f *Fake) CommitFiles(ctx context.Context, r forge.Repo, c forge.NewCommit) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("CommitFiles"); err != nil {
		return "", err
	}
	rs, err := f.existing(r)
	if err != nil {
		return "", err
	}
	if err := c.Validate(); err != nil {
		return "", err
	}
	if c.Branch == f.defaultBranch(rs).Name {
		return "", fmt.Errorf("refusing to commit to the default branch %s: %w", c.Branch, forge.ErrInvalid)
	}
	cur, exists := f.head(rs, c.Branch)
	if exists && cur != c.ParentSHA {
		return "", fmt.Errorf("branch %s is at %s, not %s: %w", c.Branch, cur, c.ParentSHA, forge.ErrConflict)
	}
	parent, ok := f.commit(rs, c.ParentSHA)
	if !ok {
		return "", fmt.Errorf("commit %s: %w", c.ParentSHA, forge.ErrNotFound)
	}
	files := maps.Clone(parent.Files)
	for _, fc := range c.Files {
		if fc.Deleted {
			if _, ok := files[fc.Path]; !ok {
				return "", fmt.Errorf("deleting %s, which %s does not have: %w", fc.Path, c.ParentSHA, forge.ErrInvalid)
			}
			delete(files, fc.Path)
			continue
		}
		fc.Content = slices.Clone(fc.Content)
		files[fc.Path] = fc
	}
	fc := &FakeCommit{Parent: c.ParentSHA, Branch: c.Branch, Message: c.Message, Files: files, Changed: slices.Clone(c.Files)}
	var sha string
	if f.OnCommit != nil {
		if sha, err = f.OnCommit(r, cloneCommit(*fc)); err != nil {
			return "", err
		}
	} else {
		h := sha1.New() //nolint:gosec // see the import
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00%d", c.ParentSHA, c.Branch, c.Message, len(rs.commitOrder))
		for _, p := range slices.Sorted(maps.Keys(files)) {
			fmt.Fprintf(h, "\x00%s\x00%s\x00%s", p, files[p].Mode, files[p].Content)
		}
		sha = hex.EncodeToString(h.Sum(nil))
	}
	if c.Created != nil {
		if err := c.Created(ctx, sha); err != nil {
			return "", err
		}
	}
	fc.SHA = sha
	rs.commits[sha] = fc
	rs.commitOrder = append(rs.commitOrder, sha)
	rs.branches[c.Branch] = sha
	now := f.tick()
	for _, p := range rs.pulls {
		if p.State == forge.StateOpen && p.HeadRef == c.Branch && !p.IsFork {
			p.HeadSHA, p.UpdatedAt = sha, now
		}
	}
	return sha, nil
}

// OpenPull implements forge.Forge. Both branches must exist (a missing one
// is ErrInvalid, as GitHub's 422); the bot is the author.
func (f *Fake) OpenPull(_ context.Context, r forge.Repo, np forge.NewPull) (forge.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("OpenPull"); err != nil {
		return forge.PullRequest{}, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return forge.PullRequest{}, err
	}
	if err := forge.ValidBranchName(np.Head); err != nil {
		return forge.PullRequest{}, err
	}
	if err := forge.ValidBranchName(np.Base); err != nil {
		return forge.PullRequest{}, err
	}
	if np.Head == np.Base || strings.TrimSpace(np.Title) == "" {
		return forge.PullRequest{}, fmt.Errorf("pull request needs a title and two different branches: %w", forge.ErrInvalid)
	}
	for _, p := range f.sortedPulls(rs) {
		if p.State == forge.StateOpen && p.HeadRef == np.Head && p.BaseRef == np.Base && !p.IsFork {
			return p, nil
		}
	}
	head, okHead := f.head(rs, np.Head)
	base, okBase := f.head(rs, np.Base)
	if !okHead || !okBase {
		return forge.PullRequest{}, fmt.Errorf("branch %s or %s does not exist: %w", np.Head, np.Base, forge.ErrInvalid)
	}
	rs.number++
	now := f.tick()
	p := &forge.PullRequest{Number: rs.number, Title: np.Title, Body: np.Body, State: forge.StateOpen, Draft: np.Draft,
		Author: f.self, Labels: []string{}, HeadSHA: head, BaseSHA: base, HeadRef: np.Head, BaseRef: np.Base,
		URL: fmt.Sprintf("https://forge.test/%s/pull/%d", r, rs.number), CreatedAt: now, UpdatedAt: now}
	rs.pulls[p.Number] = p
	rs.opened = append(rs.opened, p.Number)
	return clonePull(*p), nil
}

// RequestReviewers implements forge.Forge. Logins without at least read
// permission (SetPermission) and the pull request's author are skipped,
// as GitHub refuses them.
func (f *Fake) RequestReviewers(_ context.Context, r forge.Repo, n int, logins []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("RequestReviewers"); err != nil {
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
	changed := false
	for _, l := range logins {
		if rs.perms[strings.ToLower(l)] < forge.PermissionRead || strings.EqualFold(l, p.Author.Login) ||
			slices.ContainsFunc(p.RequestedReviewers, func(x string) bool { return strings.EqualFold(x, l) }) {
			continue
		}
		p.RequestedReviewers = append(p.RequestedReviewers, l)
		changed = true
	}
	if changed {
		p.UpdatedAt = f.tick()
	}
	return nil
}

// ListPullFeedback implements forge.Forge: reviews with a body (the bot's
// own posted reviews included) and every inline comment, oldest first.
func (f *Fake) ListPullFeedback(_ context.Context, r forge.Repo, n int) ([]forge.Feedback, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("ListPullFeedback"); err != nil {
		return nil, err
	}
	rs, err := f.existing(r)
	if err != nil {
		return nil, err
	}
	if _, ok := rs.pulls[n]; !ok {
		return nil, fmt.Errorf("pull request %d: %w", n, forge.ErrNotFound)
	}
	out := []forge.Feedback{}
	for _, fb := range rs.feedback[n] {
		if fb.Kind == forge.FeedbackReview && strings.TrimSpace(fb.Body) == "" {
			continue
		}
		c := *fb
		c.Body = forge.ClipText(c.Body, forge.MaxTextBytes)
		out = append(out, c)
	}
	slices.SortStableFunc(out, func(a, b forge.Feedback) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// ReplyFeedback implements forge.Forge. An inline reply is stored as the
// bot's inline comment in the thread, a review answer as its conversation
// comment on the pull request; both are also kept for Replies.
func (f *Fake) ReplyFeedback(_ context.Context, r forge.Repo, n int, fb forge.Feedback, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("ReplyFeedback"); err != nil {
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
	if strings.TrimSpace(body) == "" {
		return fmt.Errorf("empty reply: %w", forge.ErrInvalid)
	}
	switch fb.Kind {
	case forge.FeedbackInline:
		root := f.inline(rs, n, cmp.Or(fb.InReplyTo, fb.ID))
		if root == nil {
			return fmt.Errorf("inline comment %d: %w", cmp.Or(fb.InReplyTo, fb.ID), forge.ErrNotFound)
		}
		f.addFeedback(rs, r, p, forge.Feedback{Kind: forge.FeedbackInline, Author: f.self.Login, Body: body,
			Path: root.Path, Line: root.Line, DiffHunk: root.DiffHunk, InReplyTo: root.ID})
	case forge.FeedbackReview:
		f.addComment(rs, r, forge.PullSubject(n), f.self, body)
	default:
		return fmt.Errorf("feedback kind %q: %w", fb.Kind, forge.ErrInvalid)
	}
	rs.replies = append(rs.replies, Reply{Number: n, To: fb, Body: body})
	return nil
}

// DeleteComment removes conversation comment id and its reactions, as a
// person deleting it on the forge would.
func (f *Fake) DeleteComment(r forge.Repo, id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rs := f.repo(r)
	rs.comments = slices.DeleteFunc(rs.comments, func(c *forge.Comment) bool { return c.ID == id })
	delete(rs.userReactions, id)
}

// DeletePull removes pull request n, as a forge does with a pull request
// of a deleted fork or one an admin removed: reads answer ErrNotFound.
func (f *Fake) DeletePull(r forge.Repo, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.repo(r).pulls, n)
}
