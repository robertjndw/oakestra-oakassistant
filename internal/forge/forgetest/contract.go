package forgetest

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// Env is the world one Contract subtest runs in: the forge under test
// plus the means to seed and change what it sees. An adapter's test double
// implements it on top of its own seeding methods; every call of
// newEnv hands out an empty, independent world with one repository.
//
// Seeding calls are made in order and each must yield an update time later
// than any before it, or implement Clock so the suite can make it so.
type Env interface {
	// Forge is the forge under test, acting as an account that can read
	// and write Repo. It is built once per Env.
	Forge() forge.Forge
	// Repo is the repository every subtest works in.
	Repo() forge.Repo

	// AddIssue opens an issue by author and returns its number.
	AddIssue(author, title, body string) int
	// AddPull opens a pull request by author whose head is headSHA and
	// whose changes are d, and returns its number.
	AddPull(author, title, headSHA string, d forge.Diff) int
	// AddComment writes a conversation comment by author on s and returns
	// its id.
	AddComment(s forge.Subject, author, body string) int64
	// PushHead moves pull request number to a new head commit.
	PushHead(number int, headSHA string)

	// Grant gives login write access to Repo, so it can be asked for a
	// review.
	Grant(login string)
	// React adds login's reaction to conversation comment commentID.
	React(commentID int64, login string, r forge.Reaction)
	// AddReview submits a review of pull request number by author with
	// state (forge.ReviewCommented, ReviewChangesRequested or
	// ReviewApproved) and body, and returns its id.
	AddReview(number int, author, state, body string) int64
	// AddInlineComment adds an inline review comment by author on line of
	// path in pull request number, a reply in that thread when inReplyTo is
	// set, and returns its id.
	AddInlineComment(number int, author, path string, line int, body string, inReplyTo int64) int64
	// FileAt returns the content of path in commit sha, false when the
	// commit has no such file. The suite only asks about commits the forge
	// under test made.
	FileAt(sha, path string) ([]byte, bool)
}

// Clock is an optional ability of an Env: moving the double's clock
// forward, so seeded items get distinct update times without sleeping.
type Clock interface {
	Advance(d time.Duration)
}

// Failure is a condition Failer can make the next call fail with.
type Failure int

// Failures a double can inject. The forge must map them to the sentinels
// of package forge: forge.ErrUnauthorized, forge.ErrForbidden,
// forge.ErrUnavailable and *forge.RateLimitError.
const (
	FailUnauthorized Failure = iota + 1
	FailForbidden
	FailServerError
	FailRateLimited
)

func (f Failure) String() string {
	switch f {
	case FailUnauthorized:
		return "unauthorized"
	case FailForbidden:
		return "forbidden"
	case FailServerError:
		return "server error"
	case FailRateLimited:
		return "rate limited"
	}
	return fmt.Sprintf("failure(%d)", int(f))
}

// Failer is an optional ability of an Env: making the next call of a Forge
// method (named like the method, "GetIssue") fail the way the platform
// would for f. The call has been made once before, so credentials the
// forge fetches lazily are already cached and the failure lands on the
// call itself. A double that cannot tell methods apart fails whatever
// request comes next. Only that one call fails.
type Failer interface {
	FailNext(method string, f Failure)
}

// ReviewRecord is a review the double received from the forge under test.
type ReviewRecord struct {
	HeadSHA string
	// Approved is true for an approving review, which the forge must
	// never post.
	Approved bool
}

// ReviewLog is an optional ability of an Env: listing the reviews the
// double received for pull request number, in the order they arrived.
type ReviewLog interface {
	Reviews(number int) []ReviewRecord
}

// Contract runs the suite every forge adapter must pass: the polling,
// idempotency, error and text rules documented on forge.Forge and in the
// forge package documentation. newEnv builds a fresh Env per subtest. A
// subtest skips where the Env lacks an optional ability (Clock, Failer,
// ReviewLog) or where the forge's Capabilities say the rule does not
// apply.
//
// Rules that belong to one platform (token narrowing, fork detection,
// label events, issue types, search) are left to the adapter's own tests.
func Contract(t *testing.T, newEnv func(t *testing.T) Env) {
	t.Helper()
	tests := []struct {
		name string
		run  func(t *testing.T, e Env)
	}{
		{"Self", contractSelf},
		{"GetIssue", contractGetIssue},
		{"GetPull", contractGetPull},
		{"GetPullDiff", contractGetPullDiff},
		{"NotFound", contractNotFound},
		{"ListChangedIssues", contractChangedIssues},
		{"ListChangedPulls", contractChangedPulls},
		{"ListComments", contractListComments},
		{"ConditionalRequests", contractConditional},
		{"ListOpenPulls", contractOpenPulls},
		{"ListOpenIssues", contractOpenIssues},
		{"ListSubjectComments", contractSubjectComments},
		{"PostReviewOncePerHead", contractReviewOnce},
		{"PostReviewPlacesComments", contractReviewComments},
		{"UpsertComment", contractUpsert},
		{"UpsertCommentIgnoresOthers", contractUpsertOthers},
		{"CreateIssue", contractCreateIssue},
		{"Labels", contractLabels},
		{"SetAssignees", contractAssignees},
		{"TextClipped", contractClipped},
		{"CloneCredentials", contractClone},
		{"Failures", contractFailures},
		{"GetBranch", contractGetBranch},
		{"CommitFiles", contractCommitFiles},
		{"CommitFilesRefusals", contractCommitRefusals},
		{"OpenPull", contractOpenPull},
		{"RequestReviewers", contractRequestReviewers},
		{"ListCommentReactions", contractCommentReactions},
		{"ListPullFeedback", contractPullFeedback},
		{"ReplyFeedback", contractReplyFeedback},
		{"ReactInline", contractReactInline},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.run(t, newEnv(t))
		})
	}
}

// contractDiff is the one-file change every pull request of the suite
// carries: two added lines.
var contractDiff = forge.Diff{Files: []forge.FilePatch{{
	Path: "hello.txt", Status: forge.FileAdded, Additions: 2,
	Patch: "@@ -0,0 +1,2 @@\n+hello\n+world",
}}}

// step separates two seedings in time where the Env can.
func step(e Env) {
	if c, ok := e.(Clock); ok {
		c.Advance(time.Minute)
	}
}

func numbers[T any](items []T, number func(T) int) []int {
	out := make([]int, 0, len(items))
	for _, it := range items {
		out = append(out, number(it))
	}
	return out
}

func issueNumber(i forge.Issue) int      { return i.Number }
func pullNumber(p forge.PullRequest) int { return p.Number }

func wantNumbers(t *testing.T, what string, got, want []int) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func contractSelf(t *testing.T, e Env) {
	u, err := e.Forge().Self(t.Context())
	if err != nil {
		t.Fatalf("Self: %v", err)
	}
	if u.Login == "" {
		t.Error("Self has no login")
	}
}

func contractGetIssue(t *testing.T, e Env) {
	n := e.AddIssue("dave", "It breaks", "steps to reproduce")
	is, err := e.Forge().GetIssue(t.Context(), e.Repo(), n)
	if err != nil {
		t.Fatalf("GetIssue: %v", err)
	}
	if is.Number != n || is.Title != "It breaks" || is.Body != "steps to reproduce" {
		t.Errorf("GetIssue = %+v", is)
	}
	if is.State != forge.StateOpen || is.Author.Login != "dave" {
		t.Errorf("state %q author %q, want open by dave", is.State, is.Author.Login)
	}
	if is.CreatedAt.IsZero() || is.UpdatedAt.IsZero() || is.URL == "" {
		t.Errorf("issue lacks times or url: %+v", is)
	}
}

func contractGetPull(t *testing.T, e Env) {
	n := e.AddPull("erin", "Add hello", "abc123", contractDiff)
	p, err := e.Forge().GetPull(t.Context(), e.Repo(), n)
	if err != nil {
		t.Fatalf("GetPull: %v", err)
	}
	if p.Number != n || p.Title != "Add hello" || p.HeadSHA != "abc123" {
		t.Errorf("GetPull = %+v", p)
	}
	if p.State != forge.StateOpen || p.Author.Login != "erin" || p.URL == "" {
		t.Errorf("state %q author %q url %q", p.State, p.Author.Login, p.URL)
	}
	e.PushHead(n, "def456")
	p, err = e.Forge().GetPull(t.Context(), e.Repo(), n)
	if err != nil {
		t.Fatal(err)
	}
	if p.HeadSHA != "def456" {
		t.Errorf("head after push = %q, want def456", p.HeadSHA)
	}
}

func contractGetPullDiff(t *testing.T, e Env) {
	n := e.AddPull("erin", "Add hello", "abc123", contractDiff)
	d, err := e.Forge().GetPullDiff(t.Context(), e.Repo(), n)
	if err != nil {
		t.Fatalf("GetPullDiff: %v", err)
	}
	if len(d.Files) != 1 || d.Truncated {
		t.Fatalf("diff = %+v, want one file, not truncated", d)
	}
	f := d.Files[0]
	if f.Path != "hello.txt" || f.Status != forge.FileAdded || f.Additions != 2 || !strings.Contains(f.Patch, "+hello") {
		t.Errorf("file = %+v", f)
	}
}

func contractNotFound(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	issue := e.AddIssue("dave", "an issue", "")
	pull := e.AddPull("erin", "a pull", "abc123", contractDiff)
	const missing = 9999
	calls := []struct {
		name string
		do   func() error
	}{
		{"GetIssue", func() error { _, err := f.GetIssue(ctx, repo, missing); return err }},
		{"GetPull", func() error { _, err := f.GetPull(ctx, repo, missing); return err }},
		{"GetPull of an issue", func() error { _, err := f.GetPull(ctx, repo, issue); return err }},
		{"GetPullDiff", func() error { _, err := f.GetPullDiff(ctx, repo, missing); return err }},
		{"ListSubjectComments", func() error { _, err := f.ListSubjectComments(ctx, repo, forge.IssueSubject(missing)); return err }},
		{"UpsertComment", func() error {
			_, err := f.UpsertComment(ctx, repo, forge.IssueSubject(missing), "oakassistant:test", "body")
			return err
		}},
		{"AddLabels", func() error { return f.AddLabels(ctx, repo, forge.IssueSubject(missing), []string{"bug"}) }},
		{"PostReview", func() error {
			_, err := f.PostReview(ctx, repo, missing, forge.Review{HeadSHA: "abc123", Verdict: forge.VerdictComment, Body: "x"})
			return err
		}},
	}
	for _, c := range calls {
		if err := c.do(); !errors.Is(err, forge.ErrNotFound) {
			t.Errorf("%s of an unknown number = %v, want forge.ErrNotFound", c.name, err)
		}
	}
	// The seeded items still resolve, so the checks above are not
	// answering "not found" for everything.
	if _, err := f.GetIssue(ctx, repo, issue); err != nil {
		t.Errorf("GetIssue of a real issue: %v", err)
	}
	if _, err := f.GetPull(ctx, repo, pull); err != nil {
		t.Errorf("GetPull of a real pull request: %v", err)
	}
}

// seedIssues opens three issues a minute apart and a pull request after
// them, and returns the issues as the forge reports them.
func seedIssues(t *testing.T, e Env) (issues []forge.Issue, pull int) {
	t.Helper()
	for _, title := range []string{"first", "second", "third"} {
		n := e.AddIssue("dave", title, "body of "+title)
		is, err := e.Forge().GetIssue(t.Context(), e.Repo(), n)
		if err != nil {
			t.Fatal(err)
		}
		issues = append(issues, is)
		step(e)
	}
	pull = e.AddPull("erin", "a pull", "abc123", contractDiff)
	for i := 1; i < len(issues); i++ {
		if !issues[i-1].UpdatedAt.Before(issues[i].UpdatedAt) {
			t.Skip("the Env gives items seeded one after the other equal update times; implement Clock")
		}
	}
	return issues, pull
}

func contractChangedIssues(t *testing.T, e Env) {
	issues, pull := seedIssues(t, e)
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	all, err := f.ListChangedIssues(ctx, repo, forge.PollQuery{})
	if err != nil {
		t.Fatalf("ListChangedIssues: %v", err)
	}
	want := numbers(issues, issueNumber)
	wantNumbers(t, "issues from the beginning (pull requests excluded)", numbers(all.Items, issueNumber), want)
	if slices.Contains(numbers(all.Items, issueNumber), pull) {
		t.Errorf("ListChangedIssues returned pull request %d", pull)
	}
	// The cursor is inclusive: an item updated exactly at Since is
	// returned again, and callers dedupe.
	from, err := f.ListChangedIssues(ctx, repo, forge.PollQuery{Since: issues[1].UpdatedAt})
	if err != nil {
		t.Fatal(err)
	}
	wantNumbers(t, "issues since the second one's update time", numbers(from.Items, issueNumber), want[1:])
	after, err := f.ListChangedIssues(ctx, repo, forge.PollQuery{Since: issues[2].UpdatedAt.Add(time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Items) != 0 {
		t.Errorf("issues after the newest update = %v, want none", numbers(after.Items, issueNumber))
	}
	// An update moves the issue to the end.
	if err := f.AddLabels(ctx, repo, forge.IssueSubject(issues[0].Number), []string{"bug"}); err != nil {
		t.Fatal(err)
	}
	again, err := f.ListChangedIssues(ctx, repo, forge.PollQuery{Since: issues[2].UpdatedAt})
	if err != nil {
		t.Fatal(err)
	}
	got := numbers(again.Items, issueNumber)
	if len(got) == 0 || got[len(got)-1] != issues[0].Number {
		t.Errorf("issues after labelling the first = %v, want it last", got)
	}
	if !slices.IsSortedFunc(again.Items, func(a, b forge.Issue) int { return a.UpdatedAt.Compare(b.UpdatedAt) }) {
		t.Errorf("issues are not oldest first: %+v", again.Items)
	}
}

func contractChangedPulls(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	e.AddIssue("dave", "an issue", "")
	step(e)
	one := e.AddPull("erin", "one", "sha1", contractDiff)
	step(e)
	two := e.AddPull("erin", "two", "sha2", contractDiff)
	p1, err := f.GetPull(ctx, repo, one)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := f.GetPull(ctx, repo, two)
	if err != nil {
		t.Fatal(err)
	}
	if !p1.UpdatedAt.Before(p2.UpdatedAt) {
		t.Skip("the Env gives items seeded one after the other equal update times; implement Clock")
	}
	all, err := f.ListChangedPulls(ctx, repo, forge.PollQuery{})
	if err != nil {
		t.Fatalf("ListChangedPulls: %v", err)
	}
	wantNumbers(t, "pulls from the beginning (issues excluded)", numbers(all.Items, pullNumber), []int{one, two})
	from, err := f.ListChangedPulls(ctx, repo, forge.PollQuery{Since: p2.UpdatedAt})
	if err != nil {
		t.Fatal(err)
	}
	wantNumbers(t, "pulls since the second one's update time", numbers(from.Items, pullNumber), []int{two})
	// A push bumps the pull request, and the page shows the new head.
	step(e)
	e.PushHead(one, "sha3")
	again, err := f.ListChangedPulls(ctx, repo, forge.PollQuery{Since: p2.UpdatedAt})
	if err != nil {
		t.Fatal(err)
	}
	wantNumbers(t, "pulls after pushing the first", numbers(again.Items, pullNumber), []int{two, one})
	if got := again.Items[len(again.Items)-1].HeadSHA; got != "sha3" {
		t.Errorf("head in the page = %q, want sha3", got)
	}
}

func contractListComments(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	issue := e.AddIssue("dave", "an issue", "")
	pull := e.AddPull("erin", "a pull", "abc123", contractDiff)
	step(e)
	c1 := e.AddComment(forge.IssueSubject(issue), "frank", "first")
	step(e)
	c2 := e.AddComment(forge.PullSubject(pull), "gina", "second")
	step(e)
	c3 := e.AddComment(forge.IssueSubject(issue), "frank", "third")

	all, err := f.ListComments(ctx, repo, forge.PollQuery{})
	if err != nil {
		t.Fatalf("ListComments: %v", err)
	}
	ids := func(cs []forge.Comment) []int64 {
		out := make([]int64, 0, len(cs))
		for _, c := range cs {
			out = append(out, c.ID)
		}
		return out
	}
	if got, want := ids(all.Items), []int64{c1, c2, c3}; !slices.Equal(got, want) {
		t.Fatalf("comments from the beginning = %v, want %v", got, want)
	}
	if !slices.IsSortedFunc(all.Items, func(a, b forge.Comment) int { return a.UpdatedAt.Compare(b.UpdatedAt) }) {
		t.Errorf("comments are not oldest first: %+v", all.Items)
	}
	second := all.Items[1]
	if !all.Items[0].UpdatedAt.Before(second.UpdatedAt) {
		t.Skip("the Env gives items seeded one after the other equal update times; implement Clock")
	}
	if second.Subject != forge.PullSubject(pull) || second.Author.Login != "gina" || second.Body != "second" {
		t.Errorf("second comment = %+v, want gina's on the pull request", second)
	}
	from, err := f.ListComments(ctx, repo, forge.PollQuery{Since: second.UpdatedAt})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ids(from.Items), []int64{c2, c3}; !slices.Equal(got, want) {
		t.Errorf("comments since the second one's update time = %v, want %v (inclusive)", got, want)
	}
}

func contractConditional(t *testing.T, e Env) {
	f := e.Forge()
	if !f.Capabilities().ConditionalRequests {
		t.Skip("the forge does not report ConditionalRequests")
	}
	ctx, repo := t.Context(), e.Repo()
	e.AddIssue("dave", "an issue", "")
	e.AddPull("erin", "a pull", "abc123", contractDiff)
	step(e)
	e.AddComment(forge.IssueSubject(1), "frank", "hello")
	q := forge.PollQuery{}

	issues, err := f.ListChangedIssues(ctx, repo, q)
	if err != nil {
		t.Fatal(err)
	}
	if issues.ETag == "" {
		t.Fatal("ListChangedIssues returned no ETag")
	}
	q.ETag = issues.ETag
	same, err := f.ListChangedIssues(ctx, repo, q)
	if err != nil {
		t.Fatal(err)
	}
	if !same.NotModified || len(same.Items) != 0 {
		t.Errorf("repeating the ETag of issues: NotModified %v, %d items, want not modified and none", same.NotModified, len(same.Items))
	}
	step(e)
	e.AddIssue("dave", "another", "")
	changed, err := f.ListChangedIssues(ctx, repo, q)
	if err != nil {
		t.Fatal(err)
	}
	if changed.NotModified || len(changed.Items) != 2 {
		t.Errorf("after a change: NotModified %v, %d items, want the new page with 2", changed.NotModified, len(changed.Items))
	}

	pulls, err := f.ListChangedPulls(ctx, repo, forge.PollQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if pulls.ETag == "" {
		t.Fatal("ListChangedPulls returned no ETag")
	}
	same2, err := f.ListChangedPulls(ctx, repo, forge.PollQuery{ETag: pulls.ETag})
	if err != nil {
		t.Fatal(err)
	}
	if !same2.NotModified || len(same2.Items) != 0 {
		t.Errorf("repeating the ETag of pulls: NotModified %v, %d items", same2.NotModified, len(same2.Items))
	}

	comments, err := f.ListComments(ctx, repo, forge.PollQuery{})
	if err != nil {
		t.Fatal(err)
	}
	same3, err := f.ListComments(ctx, repo, forge.PollQuery{ETag: comments.ETag})
	if err != nil {
		t.Fatal(err)
	}
	if comments.ETag == "" || !same3.NotModified || len(same3.Items) != 0 {
		t.Errorf("repeating the ETag of comments: ETag %q, NotModified %v, %d items", comments.ETag, same3.NotModified, len(same3.Items))
	}
}

func contractOpenPulls(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	e.AddIssue("dave", "an issue", "")
	step(e)
	one := e.AddPull("erin", "one", "sha1", contractDiff)
	step(e)
	two := e.AddPull("erin", "two", "sha2", contractDiff)
	step(e)
	three := e.AddPull("erin", "three", "sha3", contractDiff)
	pulls, truncated, err := f.ListOpenPulls(ctx, repo)
	if err != nil {
		t.Fatalf("ListOpenPulls: %v", err)
	}
	if truncated {
		t.Error("ListOpenPulls reports truncation of three pull requests")
	}
	wantNumbers(t, "open pulls, newest first", numbers(pulls, pullNumber), []int{three, two, one})
	for _, p := range pulls {
		if p.State != forge.StateOpen || p.HeadSHA == "" {
			t.Errorf("pull %d = state %q head %q", p.Number, p.State, p.HeadSHA)
		}
	}
}

func contractOpenIssues(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	one := e.AddIssue("dave", "one", "")
	step(e)
	e.AddPull("erin", "a pull", "abc123", contractDiff)
	step(e)
	two := e.AddIssue("dave", "two", "")
	issues, truncated, err := f.ListOpenIssues(ctx, repo)
	if err != nil {
		t.Fatalf("ListOpenIssues: %v", err)
	}
	if truncated {
		t.Error("ListOpenIssues reports truncation of two issues")
	}
	wantNumbers(t, "open issues (pull requests excluded), newest first", numbers(issues, issueNumber), []int{two, one})
}

func contractSubjectComments(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	issue := e.AddIssue("dave", "an issue", "")
	pull := e.AddPull("erin", "a pull", "abc123", contractDiff)
	step(e)
	e.AddComment(forge.IssueSubject(issue), "frank", "one")
	step(e)
	e.AddComment(forge.PullSubject(pull), "gina", "elsewhere")
	step(e)
	e.AddComment(forge.IssueSubject(issue), "gina", "two")
	step(e)
	e.AddComment(forge.IssueSubject(issue), "frank", "three")

	got, err := f.ListSubjectComments(ctx, repo, forge.IssueSubject(issue))
	if err != nil {
		t.Fatalf("ListSubjectComments: %v", err)
	}
	var bodies []string
	for _, c := range got {
		bodies = append(bodies, c.Body)
		if c.Subject != forge.IssueSubject(issue) {
			t.Errorf("comment %d is on %+v, want the issue", c.ID, c.Subject)
		}
	}
	if want := []string{"one", "two", "three"}; !slices.Equal(bodies, want) {
		t.Errorf("comments on the issue = %q, want %q (oldest first, none from the pull request)", bodies, want)
	}
	onPull, err := f.ListSubjectComments(ctx, repo, forge.PullSubject(pull))
	if err != nil {
		t.Fatal(err)
	}
	if len(onPull) != 1 || onPull[0].Body != "elsewhere" || onPull[0].Author.Login != "gina" {
		t.Errorf("comments on the pull request = %+v", onPull)
	}
	none := e.AddIssue("dave", "quiet", "")
	empty, err := f.ListSubjectComments(ctx, repo, forge.IssueSubject(none))
	if err != nil || len(empty) != 0 {
		t.Errorf("comments on a quiet issue = %v, %v, want none", empty, err)
	}
}

// reviewsOf is the log of reviews for pull request n, or nil and false
// when the Env keeps none.
func reviewsOf(e Env, n int) ([]ReviewRecord, bool) {
	l, ok := e.(ReviewLog)
	if !ok {
		return nil, false
	}
	return l.Reviews(n), true
}

func contractReviewOnce(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	n := e.AddPull("erin", "a pull", "head1", contractDiff)
	review := func(head string, v forge.Verdict) forge.Review {
		return forge.Review{HeadSHA: head, Verdict: v, Body: "Looks fine.", Footer: "footer for " + head}
	}

	first, err := f.PostReview(ctx, repo, n, review("head1", forge.VerdictComment))
	if err != nil {
		t.Fatalf("PostReview: %v", err)
	}
	if first.AlreadyPosted {
		t.Error("the first review of a head reports AlreadyPosted")
	}
	if !strings.Contains(first.Body, "Looks fine.") || !strings.HasSuffix(strings.TrimSpace(first.Body), "footer for head1") {
		t.Errorf("posted body = %q, want the text and then the footer last", first.Body)
	}
	again, err := f.PostReview(ctx, repo, n, review("head1", forge.VerdictComment))
	if err != nil {
		t.Fatalf("second PostReview: %v", err)
	}
	if !again.AlreadyPosted {
		t.Error("a second review of the same head was posted again")
	}
	// A different verdict does not make the head a new one.
	other, err := f.PostReview(ctx, repo, n, review("head1", forge.VerdictRequestChanges))
	if err != nil {
		t.Fatal(err)
	}
	if !other.AlreadyPosted {
		t.Error("a review of the same head with another verdict was posted again")
	}
	if log, ok := reviewsOf(e, n); ok && len(log) != 1 {
		t.Errorf("the forge holds %d reviews of head1, want 1", len(log))
	}

	// A push makes a new head, which gets its own review.
	e.PushHead(n, "head2")
	next, err := f.PostReview(ctx, repo, n, review("head2", forge.VerdictRequestChanges))
	if err != nil {
		t.Fatal(err)
	}
	if next.AlreadyPosted {
		t.Error("the review of a new head reports AlreadyPosted")
	}
	if log, ok := reviewsOf(e, n); ok {
		for _, r := range log {
			if r.Approved {
				t.Errorf("the forge received an approving review of %s", r.HeadSHA)
			}
		}
		if len(log) != 2 {
			t.Errorf("the forge holds %d reviews after two heads, want 2", len(log))
		}
	}

	if _, err := f.PostReview(ctx, repo, n, forge.Review{HeadSHA: "head3", Verdict: "approve", Body: "x"}); !errors.Is(err, forge.ErrInvalid) {
		t.Errorf("PostReview with an approving verdict = %v, want forge.ErrInvalid", err)
	}
	if log, ok := reviewsOf(e, n); ok && len(log) != 2 {
		t.Errorf("a refused verdict reached the forge: %d reviews", len(log))
	}
}

func contractReviewComments(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	n := e.AddPull("erin", "a pull", "head1", contractDiff)
	comments := []forge.ReviewComment{
		{Path: "hello.txt", Line: 1, Body: "on a changed line"},
		{Path: "hello.txt", Line: 40, Body: "on a line the diff lacks"},
		{Path: "hello.txt", Body: "on the file as a whole"},
	}
	got, err := f.PostReview(ctx, repo, n, forge.Review{HeadSHA: "head1", Verdict: forge.VerdictComment,
		Body: "Summary.", Comments: comments, Footer: "the footer"})
	if err != nil {
		t.Fatalf("PostReview: %v", err)
	}
	// Every note ends up somewhere: inline, or folded into the body where
	// the forge cannot place it. A forge may fold more than it must (one
	// refused line can cost a review its inline notes), never less.
	if len(got.Inline)+len(got.Folded) != len(comments) {
		t.Errorf("%d inline and %d folded, want the %d notes accounted for", len(got.Inline), len(got.Folded), len(comments))
	}
	for _, c := range got.Folded {
		if !strings.Contains(got.Body, c.Body) {
			t.Errorf("folded note %q is not in the posted body %q", c.Body, got.Body)
		}
	}
	for _, c := range got.Inline {
		if c.Line == 0 || c.Line == 40 {
			t.Errorf("note %q on line %d was placed inline, but the diff has no such line", c.Body, c.Line)
		}
	}
	if !strings.HasSuffix(strings.TrimSpace(got.Body), "the footer") {
		t.Errorf("body = %q, want the footer last", got.Body)
	}

	// With only a note the diff holds, a forge with inline reviews places
	// it on its line.
	n = e.AddPull("erin", "another pull", "head2", contractDiff)
	one, err := f.PostReview(ctx, repo, n, forge.Review{HeadSHA: "head2", Verdict: forge.VerdictComment,
		Body: "Summary.", Comments: comments[:1]})
	if err != nil {
		t.Fatal(err)
	}
	if !f.Capabilities().InlineReviews {
		if len(one.Inline) != 0 {
			t.Errorf("the forge lacks InlineReviews but placed %d notes inline", len(one.Inline))
		}
		return
	}
	if len(one.Inline) != 1 || one.Inline[0].Line != 1 || len(one.Folded) != 0 {
		t.Errorf("inline = %+v, folded = %+v, want the note on line 1 placed", one.Inline, one.Folded)
	}
}

func contractUpsert(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	issue := e.AddIssue("dave", "an issue", "")
	pull := e.AddPull("erin", "a pull", "abc123", contractDiff)
	for _, s := range []forge.Subject{forge.IssueSubject(issue), forge.PullSubject(pull)} {
		name := "issue"
		if s.Pull {
			name = "pull"
		}
		t.Run(name, func(t *testing.T) {
			const marker = "oakassistant:contract"
			first, err := f.UpsertComment(ctx, repo, s, marker, "first text")
			if err != nil {
				t.Fatalf("UpsertComment: %v", err)
			}
			if first.ID == 0 || !strings.Contains(first.Body, "first text") || !forge.HasMarker(first.Body, marker) {
				t.Errorf("created comment = %+v, want text and marker", first)
			}
			second, err := f.UpsertComment(ctx, repo, s, marker, "second text")
			if err != nil {
				t.Fatal(err)
			}
			if second.ID != first.ID {
				t.Errorf("the same marker made comment %d, want an edit of %d", second.ID, first.ID)
			}
			if !strings.Contains(second.Body, "second text") || strings.Contains(second.Body, "first text") {
				t.Errorf("edited body = %q, want the new text only", second.Body)
			}
			listed, err := f.ListSubjectComments(ctx, repo, s)
			if err != nil {
				t.Fatal(err)
			}
			if len(listed) != 1 || listed[0].ID != first.ID || !strings.Contains(listed[0].Body, "second text") {
				t.Errorf("comments = %+v, want the one, edited", listed)
			}
			third, err := f.UpsertComment(ctx, repo, s, "oakassistant:other", "another text")
			if err != nil {
				t.Fatal(err)
			}
			if third.ID == first.ID {
				t.Error("a different marker edited the first comment")
			}
			listed, err = f.ListSubjectComments(ctx, repo, s)
			if err != nil {
				t.Fatal(err)
			}
			if len(listed) != 2 {
				t.Errorf("%d comments after two markers, want 2", len(listed))
			}
			if _, err := f.UpsertComment(ctx, repo, s, "not a marker!", "x"); err == nil {
				t.Error("an invalid marker was accepted")
			}
		})
	}
}

func contractCreateIssue(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	const marker = "oakassistant:contract_issue"
	// Someone else quoting the marker is not the bot's issue.
	foreign := e.AddIssue("mallory", "copied", forge.WithMarker(marker, "mallory's text"))
	first, err := f.CreateIssue(ctx, repo, forge.NewIssue{Title: "weekly report", Body: "the text", Marker: marker})
	if err != nil {
		t.Fatalf("CreateIssue: %v", err)
	}
	if first.Number == 0 || first.Number == foreign || first.Title != "weekly report" ||
		!strings.Contains(first.Body, "the text") || !forge.HasMarker(first.Body, marker) {
		t.Fatalf("created issue = %+v, want the title, the text and the marker, not mallory's issue %d", first, foreign)
	}
	// A retry after a crash finds the first issue, even when text differs.
	again, err := f.CreateIssue(ctx, repo, forge.NewIssue{Title: "weekly report", Body: "the text, again", Marker: marker})
	if err != nil {
		t.Fatal(err)
	}
	if again.Number != first.Number {
		t.Errorf("the same marker opened issue %d, want %d", again.Number, first.Number)
	}
	other, err := f.CreateIssue(ctx, repo, forge.NewIssue{Title: "weekly report", Marker: "oakassistant:other"})
	if err != nil {
		t.Fatal(err)
	}
	if other.Number == first.Number {
		t.Error("a different marker returned the first issue")
	}
	// CreateIssue must not treat a matching KeyMarker as the same issue.
	const key = "oakassistant:contract_key"
	for _, m := range []string{"oakassistant:third", "oakassistant:fourth"} {
		if _, err := f.CreateIssue(ctx, repo, forge.NewIssue{Title: "keyed", Marker: m, KeyMarker: key}); err != nil {
			t.Fatal(err)
		}
	}
	open, _, err := f.ListOpenIssues(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	keyed := 0
	for _, is := range open {
		if forge.HasMarker(is.Body, key) {
			keyed++
		}
	}
	if len(open) != 5 || keyed != 2 {
		t.Errorf("%d open issues, %d with the key, want mallory's and the bot's four, two with it", len(open), keyed)
	}
	bad := []forge.NewIssue{
		{Title: "x", Marker: "not a marker!"},
		{Title: "x", Marker: marker, KeyMarker: "not a marker!"},
		{Title: " ", Marker: marker},
		{Title: "x", Body: forge.MarkerText(marker), Marker: marker},
		{Title: "x <!-- y -->", Marker: marker},
	}
	for _, n := range bad {
		if _, err := f.CreateIssue(ctx, repo, n); !errors.Is(err, forge.ErrInvalid) {
			t.Errorf("CreateIssue(%+v) = %v, want forge.ErrInvalid", n, err)
		}
	}
}

func contractUpsertOthers(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	issue := e.AddIssue("dave", "an issue", "")
	const marker = "oakassistant:contract"
	// Someone else quoting the marker (a copied comment) is not the
	// bot's comment and must not be edited.
	foreign := e.AddComment(forge.IssueSubject(issue), "mallory", forge.WithMarker(marker, "mallory's text"))
	got, err := f.UpsertComment(ctx, repo, forge.IssueSubject(issue), marker, "the bot's text")
	if err != nil {
		t.Fatalf("UpsertComment: %v", err)
	}
	if got.ID == foreign {
		t.Fatal("UpsertComment edited a comment of another user")
	}
	listed, err := f.ListSubjectComments(ctx, repo, forge.IssueSubject(issue))
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 2 || listed[0].ID != foreign || !strings.Contains(listed[0].Body, "mallory's text") {
		t.Errorf("comments = %+v, want mallory's untouched and the bot's after it", listed)
	}
}

func contractLabels(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	issue := e.AddIssue("dave", "an issue", "")
	pull := e.AddPull("erin", "a pull", "abc123", contractDiff)
	labelsOf := func(s forge.Subject) []string {
		t.Helper()
		if s.Pull {
			p, err := f.GetPull(ctx, repo, s.Number)
			if err != nil {
				t.Fatal(err)
			}
			return slices.Sorted(slices.Values(p.Labels))
		}
		is, err := f.GetIssue(ctx, repo, s.Number)
		if err != nil {
			t.Fatal(err)
		}
		return slices.Sorted(slices.Values(is.Labels))
	}
	for _, s := range []forge.Subject{forge.IssueSubject(issue), forge.PullSubject(pull)} {
		name := "issue"
		if s.Pull {
			name = "pull"
		}
		t.Run(name, func(t *testing.T) {
			if err := f.AddLabels(ctx, repo, s, []string{"bug", "p1"}); err != nil {
				t.Fatalf("AddLabels: %v", err)
			}
			if got := labelsOf(s); !slices.Equal(got, []string{"bug", "p1"}) {
				t.Errorf("labels = %q, want bug and p1", got)
			}
			if err := f.AddLabels(ctx, repo, s, []string{"bug"}); err != nil {
				t.Errorf("adding a label that is set: %v", err)
			}
			if got := labelsOf(s); !slices.Equal(got, []string{"bug", "p1"}) {
				t.Errorf("labels after adding again = %q, want no duplicate", got)
			}
			if err := f.RemoveLabel(ctx, repo, s, "bug"); err != nil {
				t.Fatalf("RemoveLabel: %v", err)
			}
			if got := labelsOf(s); !slices.Equal(got, []string{"p1"}) {
				t.Errorf("labels after removing bug = %q, want p1", got)
			}
			if err := f.RemoveLabel(ctx, repo, s, "bug"); err != nil {
				t.Errorf("removing a label that is not set: %v, want success", err)
			}
			if err := f.RemoveLabel(ctx, repo, s, "never-set"); err != nil {
				t.Errorf("removing a label that never was set: %v, want success", err)
			}
			if got := labelsOf(s); !slices.Equal(got, []string{"p1"}) {
				t.Errorf("labels after the no-op removals = %q, want p1", got)
			}
			if err := f.AddLabels(ctx, repo, s, nil); err != nil {
				t.Errorf("adding no labels: %v", err)
			}
		})
	}
}

func contractAssignees(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	n := e.AddIssue("dave", "an issue", "")
	assignees := func() []string {
		t.Helper()
		is, err := f.GetIssue(ctx, repo, n)
		if err != nil {
			t.Fatal(err)
		}
		return slices.Sorted(slices.Values(is.Assignees))
	}
	set := func(logins ...string) {
		t.Helper()
		if err := f.SetAssignees(ctx, repo, forge.IssueSubject(n), logins); err != nil {
			t.Fatalf("SetAssignees(%q): %v", logins, err)
		}
	}
	set("alice", "bob")
	if got := assignees(); !slices.Equal(got, []string{"alice", "bob"}) {
		t.Errorf("assignees = %q, want alice and bob", got)
	}
	set("carol")
	if got := assignees(); !slices.Equal(got, []string{"carol"}) {
		t.Errorf("assignees after replacing = %q, want only carol", got)
	}
	set()
	if got := assignees(); len(got) != 0 {
		t.Errorf("assignees after clearing = %q, want none", got)
	}
	pr := e.AddPull("erin", "a pull request", "abc123", contractDiff)
	if err := f.SetAssignees(ctx, repo, forge.PullSubject(pr), []string{"alice"}); err != nil {
		t.Fatalf("SetAssignees on a pull request: %v", err)
	}
	if p, err := f.GetPull(ctx, repo, pr); err != nil || !slices.Equal(p.Assignees, []string{"alice"}) {
		t.Errorf("pull request assignees = %q, %v, want alice", p.Assignees, err)
	}
}

func contractClipped(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	huge := strings.Repeat("0123456789abcdef", 4*forge.MaxTextBytes/16)
	if len(huge) <= forge.MaxTextBytes {
		t.Fatal("the suite's text is not above the limit")
	}
	issue := e.AddIssue("dave", huge, huge)
	pull := e.AddPull("erin", huge, "abc123", contractDiff)
	comment := e.AddComment(forge.IssueSubject(issue), "frank", huge)
	check := func(what, s string) {
		t.Helper()
		if len(s) > forge.MaxTextBytes {
			t.Errorf("%s is %d bytes, want at most forge.MaxTextBytes (%d)", what, len(s), forge.MaxTextBytes)
		}
	}

	is, err := f.GetIssue(ctx, repo, issue)
	if err != nil {
		t.Fatal(err)
	}
	check("GetIssue title", is.Title)
	check("GetIssue body", is.Body)
	if is.Body == "" || is.Title == "" {
		t.Error("GetIssue dropped the huge text, want it cut")
	}
	p, err := f.GetPull(ctx, repo, pull)
	if err != nil {
		t.Fatal(err)
	}
	check("GetPull title", p.Title)

	issues, err := f.ListChangedIssues(ctx, repo, forge.PollQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range issues.Items {
		check("ListChangedIssues title", it.Title)
		check("ListChangedIssues body", it.Body)
	}
	open, _, err := f.ListOpenIssues(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range open {
		check("ListOpenIssues title", it.Title)
		check("ListOpenIssues body", it.Body)
	}
	pulls, err := f.ListChangedPulls(ctx, repo, forge.PollQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range pulls.Items {
		check("ListChangedPulls title", it.Title)
		check("ListChangedPulls body", it.Body)
	}
	polled, err := f.ListComments(ctx, repo, forge.PollQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(polled.Items, func(c forge.Comment) bool { return c.ID == comment }) {
		t.Error("ListComments dropped the huge comment, want it cut")
	}
	for _, c := range polled.Items {
		check("ListComments body", c.Body)
	}
	listed, err := f.ListSubjectComments(ctx, repo, forge.IssueSubject(issue))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range listed {
		check("ListSubjectComments body", c.Body)
	}
}

func contractClone(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	for _, readOnly := range []bool{true, false} {
		t.Run(fmt.Sprintf("readOnly=%v", readOnly), func(t *testing.T) {
			c, err := f.CloneCredentials(ctx, repo, readOnly)
			if err != nil {
				t.Fatalf("CloneCredentials: %v", err)
			}
			if !strings.HasPrefix(c.URL, "https://") && !strings.HasPrefix(c.URL, "http://") {
				t.Errorf("URL = %q, want an HTTP(S) clone URL", c.URL)
			}
			if c.Token == "" {
				t.Fatal("no token")
			}
			if !strings.Contains(c.URL, repo.Name) {
				t.Errorf("URL %q does not name the repository %s", c.URL, repo)
			}
			if strings.Contains(c.URL, c.Token) {
				t.Error("the token is part of the URL, where git would persist it")
			}
			for _, s := range []string{c.String(), fmt.Sprintf("%+v", c), fmt.Sprintf("%v", []forge.CloneCredentials{c})} {
				if strings.Contains(s, c.Token) {
					t.Errorf("formatted credentials %q leak the token", s)
				}
			}
		})
	}
}

func contractFailures(t *testing.T, e Env) {
	fl, ok := e.(Failer)
	if !ok {
		t.Skip("the Env cannot inject failures (Failer)")
	}
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	n := e.AddIssue("dave", "an issue", "")
	// One successful call first, so whatever the forge fetches lazily
	// (installation tokens) is cached and the failure hits the call.
	if _, err := f.GetIssue(ctx, repo, n); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		fail  Failure
		check func(error) bool
		want  string
	}{
		{FailUnauthorized, func(err error) bool { return errors.Is(err, forge.ErrUnauthorized) }, "forge.ErrUnauthorized"},
		{FailForbidden, func(err error) bool { return errors.Is(err, forge.ErrForbidden) }, "forge.ErrForbidden"},
		{FailServerError, func(err error) bool { return errors.Is(err, forge.ErrUnavailable) }, "forge.ErrUnavailable"},
		{FailRateLimited, func(err error) bool {
			rl, ok := forge.AsRateLimit(err)
			return ok && !rl.RetryAt.IsZero()
		}, "*forge.RateLimitError with a retry time"},
	}
	for _, tt := range tests {
		t.Run(tt.fail.String(), func(t *testing.T) {
			fl.FailNext("GetIssue", tt.fail)
			_, err := f.GetIssue(ctx, repo, n)
			if err == nil || !tt.check(err) {
				t.Fatalf("GetIssue under %s = %v, want %s", tt.fail, err, tt.want)
			}
			// The condition passes: the next call works. A forge may keep
			// backing off until the retry time a rate limit named.
			_, err = f.GetIssue(ctx, repo, n)
			if _, limited := forge.AsRateLimit(err); err != nil && (tt.fail != FailRateLimited || !limited) {
				t.Errorf("GetIssue after the failure: %v", err)
			}
		})
	}
}
