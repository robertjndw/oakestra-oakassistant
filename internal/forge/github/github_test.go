package github

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
)

var (
	base = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	repo = forge.Repo{Owner: "acme", Name: "widgets"}
)

type env struct {
	g     *forgetest.GitHub
	url   string
	c     *Client
	now   time.Time
	saved []map[string]int64
}

// newEnv serves g and builds a client with its own clock, which starts
// where the fake's does so token expiry lines up.
func newEnv(t *testing.T, g *forgetest.GitHub) *env {
	t.Helper()
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	e := &env{g: g, url: srv.URL, now: base}
	e.c = e.client(t, g.PrivateKeyPEM(), nil)
	return e
}

func (e *env) client(t *testing.T, key []byte, inst map[string]int64) *Client {
	t.Helper()
	var st driverState
	c, err := New(conn(e.url, "42", driverState{Installations: inst}), key, forge.Settings{
		UpdateState: func(_ context.Context, fn func(json.RawMessage) (json.RawMessage, error)) error {
			old, _ := json.Marshal(st)
			raw, err := fn(old)
			if err != nil {
				return err
			}
			next := parseState(raw)
			if !maps.Equal(next.Installations, st.Installations) {
				e.saved = append(e.saved, next.Installations)
			}
			st = next
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	c.now = func() time.Time { return e.now }
	return c
}

// conn is a GitHub connection to base for App appID with driver state st.
func conn(base, appID string, st driverState) forge.Connection {
	raw, _ := json.Marshal(st)
	return forge.Connection{ID: "c_1", BaseURL: base, Config: map[string]string{configAppID: appID}, State: raw}
}

func withHandle(c forge.Connection, h string) forge.Connection {
	c.Handle = h
	return c
}

// fakeWithRepo is a fake with acme/widgets installed.
func fakeWithRepo() *forgetest.GitHub {
	g := forgetest.NewGitHub()
	g.SetNow(base)
	g.AddRepo("acme/widgets")
	g.AddInstallation("acme")
	return g
}

func TestSignJWT(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := signJWT(key, "42", base)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("token has %d parts", len(parts))
	}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
		t.Fatalf("signature: %v", err)
	}
	var header map[string]string
	var claims struct {
		Iat, Exp int64
		Iss      string
	}
	h, _ := base64.RawURLEncoding.DecodeString(parts[0])
	c, _ := base64.RawURLEncoding.DecodeString(parts[1])
	if json.Unmarshal(h, &header) != nil || json.Unmarshal(c, &claims) != nil {
		t.Fatalf("undecodable header %s or claims %s", h, c)
	}
	if header["alg"] != "RS256" || header["typ"] != "JWT" {
		t.Errorf("header = %v", header)
	}
	if claims.Iss != "42" || claims.Iat != base.Add(-time.Minute).Unix() || claims.Exp != base.Add(9*time.Minute).Unix() {
		t.Errorf("claims = %+v", claims)
	}
}

func TestAppJWTIsCached(t *testing.T) {
	e := newEnv(t, fakeWithRepo())
	a, _ := e.c.appJWT()
	e.now = e.now.Add(7 * time.Minute)
	b, _ := e.c.appJWT()
	e.now = e.now.Add(2 * time.Minute)
	c, _ := e.c.appJWT()
	if a != b || b == c {
		t.Fatalf("JWT reuse: same within 8m = %v, renewed after = %v", a == b, b != c)
	}
}

func pemOf(t *testing.T, typ string, der []byte) []byte {
	t.Helper()
	return pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der})
}

func TestValidate(t *testing.T) {
	rk, _ := rsa.GenerateKey(rand.Reader, 2048)
	pkcs8, _ := x509.MarshalPKCS8PrivateKey(rk)
	ek, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ec8, _ := x509.MarshalPKCS8PrivateKey(ek)
	pkcs1 := pemOf(t, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(rk))
	tests := []struct {
		name    string
		conn    forge.Connection
		key     []byte
		wantErr bool
	}{
		{"pkcs1 default base", conn("", "42", driverState{}), pkcs1, false},
		{"pkcs8 enterprise", conn("https://ghe.example.com/api/v3", "42", driverState{}), pemOf(t, "PRIVATE KEY", pkcs8), false},
		{"ec key", conn("", "42", driverState{}), pemOf(t, "PRIVATE KEY", ec8), true},
		{"not pem", conn("", "42", driverState{}), []byte("hello"), true},
		{"app id not numeric", conn("", "Iv1.abc", driverState{}), pkcs1, true},
		{"app id missing", forge.Connection{}, pkcs1, true},
		{"base not http", conn("ftp://x", "42", driverState{}), pkcs1, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Driver.Validate(tt.conn, tt.key)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), "PRIVATE KEY") {
				t.Fatalf("error echoes the key: %v", err)
			}
		})
	}
}

func TestTokenNarrowing(t *testing.T) {
	g := fakeWithRepo()
	pr := g.AddPull("acme/widgets", forgetest.GHPull{Title: "p", User: "dave", HeadSHA: "h1"})
	is := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "i", User: "dave"})
	g.SetCollaborator("acme/widgets", "dave", "write")
	const head = "2222222222222222222222222222222222222222"
	g.SetBranch("acme/widgets", "main", head, true)
	comment := g.AddComment("acme/widgets", is, "dave", "a plan")
	inline := g.AddReviewComment("acme/widgets", pr, forgetest.GHPullComment{User: "dave", Path: "a.go", Line: 1, Body: "nit"})
	e := newEnv(t, g)

	type perm = map[string]string
	tests := []struct {
		name string
		call func(c *Client) error
		want []perm
	}{
		{"issues", func(c *Client) error {
			_, err := c.ListChangedIssues(t.Context(), repo, forge.PollQuery{})
			return err
		}, []perm{{"issues": "read"}}},
		{"pulls", func(c *Client) error {
			_, err := c.ListChangedPulls(t.Context(), repo, forge.PollQuery{})
			return err
		}, []perm{{"pull_requests": "read"}}},
		{"comments", func(c *Client) error {
			_, err := c.ListComments(t.Context(), repo, forge.PollQuery{})
			return err
		}, []perm{{"issues": "read", "pull_requests": "read"}}},
		{"diff", func(c *Client) error { _, err := c.GetPullDiff(t.Context(), repo, pr); return err }, []perm{{"pull_requests": "read"}}},
		{"codeowners", func(c *Client) error { _, err := c.Codeowners(t.Context(), repo); return err }, []perm{{"contents": "read"}}},
		{"permission", func(c *Client) error { _, err := c.UserPermission(t.Context(), repo, "dave"); return err }, []perm{{"metadata": "read"}}},
		{"clone read", func(c *Client) error { _, err := c.CloneCredentials(t.Context(), repo, true); return err }, []perm{{"contents": "read"}}},
		{"clone write", func(c *Client) error { _, err := c.CloneCredentials(t.Context(), repo, false); return err }, []perm{{"contents": "write"}}},
		{"comment on issue", func(c *Client) error {
			_, err := c.UpsertComment(t.Context(), repo, forge.IssueSubject(is), "oakassistant:x", "hi")
			return err
		}, []perm{{"issues": "write"}}},
		{"label on pull", func(c *Client) error {
			return c.AddLabels(t.Context(), repo, forge.PullSubject(pr), []string{"bug"})
		}, []perm{{"pull_requests": "write"}}},
		{"review", func(c *Client) error {
			_, err := c.PostReview(t.Context(), repo, pr, forge.Review{HeadSHA: "h1", Verdict: forge.VerdictComment, Body: "ok"})
			return err
		}, []perm{{"pull_requests": "read"}, {"pull_requests": "write"}}},
		{"branch", func(c *Client) error { _, err := c.GetBranch(t.Context(), repo, "main"); return err }, []perm{{"contents": "read"}}},
		{"commit", func(c *Client) error {
			_, err := c.CommitFiles(t.Context(), repo, forge.NewCommit{Branch: "oakassistant/x", ParentSHA: head, Message: "m",
				Files: []forge.FileChange{{Path: "a.txt", Mode: forge.ModeFile, Content: []byte("a")}}})
			return err
		}, []perm{{"metadata": "read"}, {"contents": "write"}}},
		{"open pull", func(c *Client) error {
			_, err := c.OpenPull(t.Context(), repo, forge.NewPull{Title: "t", Head: "oakassistant/x", Base: "main"})
			return err
		}, []perm{{"pull_requests": "read"}, {"pull_requests": "write"}}},
		{"request reviewers", func(c *Client) error {
			return c.RequestReviewers(t.Context(), repo, pr, []string{"dave"})
		}, []perm{{"pull_requests": "write"}}},
		{"reactions", func(c *Client) error { _, err := c.ListCommentReactions(t.Context(), repo, comment); return err },
			[]perm{{"issues": "read", "pull_requests": "read"}}},
		{"feedback", func(c *Client) error { _, err := c.ListPullFeedback(t.Context(), repo, pr); return err },
			[]perm{{"pull_requests": "read"}}},
		{"reply", func(c *Client) error {
			return c.ReplyFeedback(t.Context(), repo, pr, forge.Feedback{ID: inline, Kind: forge.FeedbackInline}, "done")
		}, []perm{{"pull_requests": "write"}}},
		{"react inline", func(c *Client) error {
			return c.AddReaction(t.Context(), repo, forge.ReactionTarget{Subject: forge.PullSubject(pr), CommentID: inline, Inline: true}, forge.ReactionThumbsUp)
		}, []perm{{"pull_requests": "write"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := e.client(t, g.PrivateKeyPEM(), nil)
			before := len(g.TokenRequests())
			if err := tt.call(c); err != nil {
				t.Fatal(err)
			}
			got := g.TokenRequests()[before:]
			if len(got) != len(tt.want) {
				t.Fatalf("token requests = %+v, want %v", got, tt.want)
			}
			for i, tr := range got {
				if !maps.Equal(tr.Permissions, tt.want[i]) || !slices.Equal(tr.Repositories, []string{"widgets"}) {
					t.Errorf("token %d = %+v, want permissions %v for [widgets]", i, tr, tt.want[i])
				}
			}
		})
	}
}

func TestTokenCaching(t *testing.T) {
	tests := []struct {
		name  string
		ttl   time.Duration
		mints int
	}{
		{"reused while valid", time.Hour, 1},
		// A token closer to expiry than the margin is never handed out.
		{"renewed near expiry", 4 * time.Minute, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := fakeWithRepo()
			g.TokenTTL = tt.ttl
			e := newEnv(t, g)
			for range 3 {
				if _, err := e.c.ListChangedIssues(t.Context(), repo, forge.PollQuery{}); err != nil {
					t.Fatal(err)
				}
			}
			if n := len(g.TokenRequests()); n != tt.mints {
				t.Fatalf("mints = %d, want %d", n, tt.mints)
			}
		})
	}
}

func TestInstallationDiscovery(t *testing.T) {
	g := fakeWithRepo()
	e := newEnv(t, g)
	if _, err := e.c.ListChangedIssues(t.Context(), repo, forge.PollQuery{}); err != nil {
		t.Fatal(err)
	}
	if len(e.saved) != 1 || e.saved[0]["acme"] == 0 {
		t.Fatalf("saved installations = %v", e.saved)
	}
	other := forge.Repo{Owner: "nobody", Name: "x"}
	count := func() int {
		n := 0
		for _, r := range g.Requests() {
			if r == "GET /app/installations" {
				n++
			}
		}
		return n
	}
	// Right after a discovery an unknown owner is not looked up again.
	if _, err := e.c.ListChangedIssues(t.Context(), other, forge.PollQuery{}); !errors.Is(err, forge.ErrNotInstalled) {
		t.Fatalf("err = %v, want ErrNotInstalled", err)
	}
	e.now = e.now.Add(2 * time.Minute)
	before := count()
	for range 2 {
		_, err := e.c.ListChangedIssues(t.Context(), other, forge.PollQuery{})
		if !errors.Is(err, forge.ErrNotInstalled) {
			t.Fatalf("err = %v, want ErrNotInstalled", err)
		}
	}
	if got := count() - before; got != 1 {
		t.Fatalf("rediscoveries for an unknown owner within a minute = %d, want 1", got)
	}

	// A cached id is used without asking GitHub.
	c := e.client(t, g.PrivateKeyPEM(), map[string]int64{"ACME": e.saved[0]["acme"]})
	before = count()
	if _, err := c.ListChangedIssues(t.Context(), repo, forge.PollQuery{}); err != nil {
		t.Fatal(err)
	}
	if count() != before {
		t.Fatal("cached installation was rediscovered")
	}
}

func TestConditionalPolling(t *testing.T) {
	g := fakeWithRepo()
	g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "one", User: "dave"})
	g.AddPull("acme/widgets", forgetest.GHPull{Title: "p", User: "dave", HeadSHA: "a"})
	e := newEnv(t, g)
	ctx := t.Context()

	p1, err := e.c.ListChangedIssues(ctx, repo, forge.PollQuery{Since: base})
	if err != nil || p1.ETag == "" || len(p1.Items) != 1 || p1.NotModified {
		t.Fatalf("first page = %+v, %v", p1, err)
	}
	p2, err := e.c.ListChangedIssues(ctx, repo, forge.PollQuery{Since: base, ETag: p1.ETag})
	if err != nil || !p2.NotModified || len(p2.Items) != 0 || p2.ETag != p1.ETag {
		t.Fatalf("repeat with ETag = %+v, %v; want not modified", p2, err)
	}
	g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "two", User: "dave"})
	p3, err := e.c.ListChangedIssues(ctx, repo, forge.PollQuery{Since: base, ETag: p1.ETag})
	if err != nil || p3.NotModified || len(p3.Items) != 2 {
		t.Fatalf("after a change = %+v, %v", p3, err)
	}

	q1, err := e.c.ListChangedPulls(ctx, repo, forge.PollQuery{})
	if err != nil || len(q1.Items) != 1 {
		t.Fatalf("pulls = %+v, %v", q1, err)
	}
	if q2, err := e.c.ListChangedPulls(ctx, repo, forge.PollQuery{ETag: q1.ETag}); err != nil || !q2.NotModified {
		t.Fatalf("pulls with ETag = %+v, %v", q2, err)
	}
}

func TestRateLimits(t *testing.T) {
	g := fakeWithRepo()
	e := newEnv(t, g)
	ctx := t.Context()
	list := func() error {
		_, err := e.c.ListChangedIssues(ctx, repo, forge.PollQuery{})
		return err
	}
	if err := list(); err != nil { // warms the installation and token caches
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		inject    func()
		secondary bool
		retryAt   time.Time
		firstOK   bool
	}{
		{"primary", func() { g.RateLimitNext(false, 10*time.Minute) }, false, base.Add(10 * time.Minute), false},
		{"secondary", func() { g.RateLimitNext(true, 30*time.Second) }, true, base.Add(30 * time.Second), false},
		{"budget spent", func() { g.ExhaustNext(base.Add(20 * time.Minute)) }, false, base.Add(20 * time.Minute), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e.now = base
			g.SetNow(base)
			tt.inject()
			err := list()
			if tt.firstOK {
				if err != nil {
					t.Fatalf("request that spent the budget failed: %v", err)
				}
			} else {
				rl, ok := forge.AsRateLimit(err)
				if !ok || rl.Secondary != tt.secondary || !rl.RetryAt.Equal(tt.retryAt) {
					t.Fatalf("err = %v, want rate limit secondary=%v until %s", err, tt.secondary, tt.retryAt)
				}
			}
			sent := len(g.Requests())
			if _, ok := forge.AsRateLimit(list()); !ok {
				t.Fatal("call during the limit did not fail with a rate limit")
			}
			if len(g.Requests()) != sent {
				t.Fatal("a request went out while the limit was in force")
			}
			e.now = tt.retryAt.Add(time.Second)
			if err := list(); err != nil {
				t.Fatalf("after the limit: %v", err)
			}
		})
	}
}

func TestPaginationCapIsSurfaced(t *testing.T) {
	g := fakeWithRepo()
	g.PageSize = 1
	for range maxPollPages + 2 {
		g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "x", User: "dave"})
	}
	e := newEnv(t, g)
	p, err := e.c.ListChangedIssues(t.Context(), repo, forge.PollQuery{})
	if err != nil || !p.Truncated || len(p.Items) != maxPollPages {
		t.Fatalf("page = %d items, truncated %v, err %v", len(p.Items), p.Truncated, err)
	}
	// Oldest first, so the next poll from the last item continues.
	if !slices.IsSortedFunc(p.Items, func(a, b forge.Issue) int { return a.UpdatedAt.Compare(b.UpdatedAt) }) {
		t.Fatal("items not in updated order")
	}
}

// GitHub lets nobody request a review from an App's bot, so review
// requests only work through the handle, which comes with the connection.
func TestHandle(t *testing.T) {
	g := fakeWithRepo()
	pr := g.AddPull("acme/widgets", forgetest.GHPull{Title: "fix", User: "eve", HeadSHA: "h", Reviewers: []string{"dave", "OakAssistant"}})
	e := newEnv(t, g)
	if e.c.Handle() != "" {
		t.Fatalf("without a handle: handle %q", e.c.Handle())
	}
	c, err := New(withHandle(conn(e.url, "42", driverState{}), " OakAssistant "), g.PrivateKeyPEM(), forge.Settings{})
	if err != nil {
		t.Fatal(err)
	}
	if c.Handle() != "OakAssistant" {
		t.Fatalf("with a handle: handle %q", c.Handle())
	}
	// A login that cannot exist on GitHub matches nobody but keeps the
	// connection usable.
	if _, err := New(withHandle(conn(e.url, "42", driverState{}), "not.a_login"), g.PrivateKeyPEM(), forge.Settings{}); err != nil {
		t.Fatalf("odd handle: %v", err)
	}

	ctx := t.Context()
	for range 2 { // the second time there is nothing to remove, which is no error
		if err := c.RemoveReviewRequest(ctx, repo, pr, "oakassistant"); err != nil {
			t.Fatal(err)
		}
	}
	p, err := c.GetPull(ctx, repo, pr)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.RequestedReviewers) != 1 || p.RequestedReviewers[0] != "dave" {
		t.Errorf("requested reviewers = %v, want only dave", p.RequestedReviewers)
	}
	if err := c.RemoveReviewRequest(ctx, repo, 999, "oakassistant"); !errors.Is(err, forge.ErrNotFound) {
		t.Errorf("unknown pull request: err = %v", err)
	}
}

func TestPollMapping(t *testing.T) {
	g := fakeWithRepo()
	is := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "bug", User: "dave", Labels: []string{"bug"}})
	pr := g.AddPull("acme/widgets", forgetest.GHPull{Title: "fix", User: "eve", HeadSHA: "h", BaseSHA: "b",
		Fork: true, Draft: true, Reviewers: []string{"oak[bot]"}})
	g.AddPull("acme/widgets", forgetest.GHPull{Title: "old", User: "eve", HeadSHA: "o", Merged: true, State: "closed"})
	g.AddComment("acme/widgets", is, "dave", "on issue")
	g.AddComment("acme/widgets", pr, "oak[bot]", "on pull")
	e := newEnv(t, g)
	ctx := t.Context()

	issues, err := e.c.ListChangedIssues(ctx, repo, forge.PollQuery{})
	if err != nil || len(issues.Items) != 1 || issues.Items[0].Number != is || issues.Items[0].Labels[0] != "bug" {
		t.Fatalf("issues = %+v, %v (pull requests must be filtered out)", issues.Items, err)
	}
	pulls, err := e.c.ListChangedPulls(ctx, repo, forge.PollQuery{})
	if err != nil || len(pulls.Items) != 2 {
		t.Fatalf("pulls = %+v, %v", pulls.Items, err)
	}
	p := pulls.Items[0]
	if p.Number != pr || !p.IsFork || !p.Draft || p.HeadSHA != "h" || p.BaseSHA != "b" || p.RequestedReviewers[0] != "oak[bot]" {
		t.Errorf("pull = %+v", p)
	}
	if q := pulls.Items[1]; !q.Merged || q.State != forge.StateClosed || q.IsFork {
		t.Errorf("merged pull = %+v", q)
	}
	// Only the pull request updated at or after since comes back.
	since, err := e.c.ListChangedPulls(ctx, repo, forge.PollQuery{Since: pulls.Items[1].UpdatedAt})
	if err != nil || len(since.Items) != 1 || since.Items[0].Title != "old" {
		t.Fatalf("pulls since = %+v, %v", since.Items, err)
	}
	cs, err := e.c.ListComments(ctx, repo, forge.PollQuery{})
	if err != nil || len(cs.Items) != 2 {
		t.Fatalf("comments = %+v, %v", cs.Items, err)
	}
	if cs.Items[0].Subject != forge.IssueSubject(is) || cs.Items[1].Subject != forge.PullSubject(pr) || !cs.Items[1].Author.Bot {
		t.Errorf("comment subjects = %+v / %+v", cs.Items[0], cs.Items[1])
	}
	g.UpdateIssue("acme/widgets", pr, func(i *forgetest.GHIssue) { i.Assignees = []string{"dave"} })
	g.CloseIssue("acme/widgets", is, "")
	closed, err := e.c.GetIssue(ctx, repo, is)
	if err != nil || closed.ClosedAt.IsZero() || !issues.Items[0].ClosedAt.IsZero() {
		t.Errorf("closed issue = %+v, %v; open one closed at %v", closed, err, issues.Items[0].ClosedAt)
	}
	if got, err := e.c.GetPull(ctx, repo, pr); err != nil || !slices.Equal(got.Assignees, []string{"dave"}) || !got.ClosedAt.IsZero() || !got.MergedAt.IsZero() {
		t.Errorf("assigned pull = %+v, %v", got, err)
	}
	if q := pulls.Items[1]; q.MergedAt.IsZero() || !q.MergedAt.Equal(q.ClosedAt) {
		t.Errorf("merged at %v, closed at %v", q.MergedAt, q.ClosedAt)
	}
	open, truncated, err := e.c.ListOpenPulls(ctx, repo)
	if err != nil || truncated || len(open) != 1 || open[0].Number != pr {
		t.Fatalf("open pulls = %+v, %v, %v", open, truncated, err)
	}
	if _, err := e.c.GetIssue(ctx, repo, pr); !errors.Is(err, forge.ErrNotFound) {
		t.Errorf("GetIssue on a pull request = %v, want ErrNotFound", err)
	}
	if got, err := e.c.GetPull(ctx, repo, pr); err != nil || got.HeadSHA != "h" {
		t.Errorf("GetPull = %+v, %v", got, err)
	}
	if self, err := e.c.Self(ctx); err != nil || self.Login != "oak[bot]" || !self.Bot {
		t.Errorf("Self = %+v, %v", self, err)
	}
}

func TestUpsertCommentCreatesThenEdits(t *testing.T) {
	g := fakeWithRepo()
	is := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "bug", User: "dave"})
	// Someone quoting the marker must not have their comment edited.
	g.AddComment("acme/widgets", is, "dave", forge.MarkerText("oakassistant:triage")+" quoted")
	e := newEnv(t, g)
	ctx := t.Context()
	s := forge.IssueSubject(is)

	first, err := e.c.UpsertComment(ctx, repo, s, "oakassistant:triage", "v1")
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.c.UpsertComment(ctx, repo, s, "oakassistant:triage", "v2")
	if err != nil {
		t.Fatal(err)
	}
	cs := g.Comments("acme/widgets", is)
	if len(cs) != 2 || first.ID != second.ID || cs[1].ID != first.ID {
		t.Fatalf("comments = %+v (first %d, second %d)", cs, first.ID, second.ID)
	}
	if cs[1].Body != forge.WithMarker("oakassistant:triage", "v2") || !strings.HasSuffix(cs[0].Body, "quoted") {
		t.Fatalf("bodies = %q / %q", cs[0].Body, cs[1].Body)
	}
	if second.Subject != s || second.Author.Login != "oak[bot]" {
		t.Errorf("returned comment = %+v", second)
	}
	if _, err := e.c.UpsertComment(ctx, repo, s, "bad -- marker", "x"); err == nil {
		t.Error("marker that breaks out of an HTML comment accepted")
	}
}

func TestCreateIssueRetryAfterCrash(t *testing.T) {
	const marker = "oakassistant:wf_issue"
	g := fakeWithRepo()
	// The first attempt created the issue and crashed before saving it. A
	// newer issue by a person and a pull request quoting the marker are
	// not it.
	crashed := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "report", User: "oak[bot]", Body: forge.WithMarker(marker, "text")})
	g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "copy", User: "mallory", Body: forge.WithMarker(marker, "text")})
	e := newEnv(t, g)
	got, err := e.c.CreateIssue(t.Context(), repo, forge.NewIssue{Title: "report", Body: "text", Marker: marker})
	if err != nil {
		t.Fatal(err)
	}
	if got.Number != crashed {
		t.Fatalf("issue %d, want the first attempt's %d", got.Number, crashed)
	}
	for _, r := range g.Requests() {
		if strings.HasPrefix(r, "POST") && strings.HasSuffix(r, "/issues") {
			t.Errorf("request %s created a second issue", r)
		}
		if strings.Contains(r, "/search/") {
			t.Errorf("request %s used the lagging search API", r)
		}
	}
	made, err := e.c.CreateIssue(t.Context(), repo, forge.NewIssue{Title: "other", Body: "b", Labels: []string{"bug"}, Marker: "oakassistant:next"})
	if err != nil {
		t.Fatal(err)
	}
	if made.Number == crashed || made.Author.Login != "oak[bot]" || !forge.HasMarker(made.Body, "oakassistant:next") || !slices.Equal(made.Labels, []string{"bug"}) {
		t.Errorf("created = %+v", made)
	}
	if _, err := e.c.CreateIssue(t.Context(), repo, forge.NewIssue{Title: "x", Body: forge.MarkerText(marker), Marker: marker}); !errors.Is(err, forge.ErrInvalid) {
		t.Errorf("body with a marker: %v, want forge.ErrInvalid", err)
	}
}

func TestCreateIssueRefusals(t *testing.T) {
	n := forge.NewIssue{Title: "t", Marker: "oakassistant:x"}
	tests := []struct {
		name  string
		setup func(g *forgetest.GitHub, inst int64)
	}{
		{"app lacks issues write", func(g *forgetest.GitHub, _ int64) { g.Permissions["issues"] = "read" }},
		{"installation lacks issues write", func(g *forgetest.GitHub, inst int64) {
			g.SetInstallationPermissions(inst, map[string]string{"issues": "read", "pull_requests": "write", "contents": "write", "metadata": "read"})
		}},
		{"issues disabled", func(g *forgetest.GitHub, _ int64) { g.DisableIssues("acme/widgets") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := fakeWithRepo()
			tt.setup(g, g.AddInstallation("acme"))
			e := newEnv(t, g)
			if _, err := e.c.CreateIssue(t.Context(), repo, n); !errors.Is(err, forge.ErrForbidden) {
				t.Fatalf("CreateIssue = %v, want forge.ErrForbidden", err)
			}
		})
	}
}

func TestCreateIssueRateLimit(t *testing.T) {
	g := fakeWithRepo()
	e := newEnv(t, g)
	if _, err := e.c.CreateIssue(t.Context(), repo, forge.NewIssue{Title: "t", Marker: "oakassistant:warm"}); err != nil {
		t.Fatal(err)
	}
	g.RateLimitNext(false, 10*time.Minute)
	_, err := e.c.CreateIssue(t.Context(), repo, forge.NewIssue{Title: "t", Marker: "oakassistant:y"})
	if rl, ok := forge.AsRateLimit(err); !ok || rl.RetryAt.Before(base.Add(10*time.Minute)) {
		t.Fatalf("CreateIssue = %v, want a rate limit from %s on", err, base.Add(10*time.Minute))
	}
}

// patch has two hunks: new lines 1-3 and 10-12.
const patch = "@@ -1,2 +1,3 @@\n a\n+b\n c\n@@ -9,2 +10,3 @@\n x\n+y\n z"

func TestPostReview(t *testing.T) {
	g := fakeWithRepo()
	pr := g.AddPull("acme/widgets", forgetest.GHPull{Title: "p", User: "dave", HeadSHA: "h1"})
	g.SetFiles("acme/widgets", pr, forgetest.GHFile{Filename: "main.go", Status: "modified", Patch: patch})
	e := newEnv(t, g)
	ctx := t.Context()
	rv := forge.Review{HeadSHA: "h1", Verdict: forge.VerdictComment, Body: "Looks fine.", Footer: "<!-- m -->", Comments: []forge.ReviewComment{
		{Path: "./main.go", Line: 2, Body: "nice"},
		{Path: "main.go", StartLine: 10, Line: 12, Body: "range"},
		{Path: "main.go", StartLine: 3, Line: 3, Body: "start not before line"},
		{Path: "README.md", Body: "whole file"},
	}}

	got, err := e.c.PostReview(ctx, repo, pr, rv)
	if err != nil || got.AlreadyPosted || len(got.Inline) != 3 || len(got.Folded) != 1 {
		t.Fatalf("PostReview = %+v, %v", got, err)
	}
	if got.Inline[2].StartLine != 0 {
		t.Errorf("a start line not before the line was kept: %+v", got.Inline[2])
	}
	for _, req := range g.Requests() {
		if strings.HasSuffix(req, "/files") || strings.Contains(req, "/files?") {
			t.Errorf("PostReview listed the files: %s", req)
		}
	}
	again, err := e.c.PostReview(ctx, repo, pr, rv)
	if err != nil || !again.AlreadyPosted {
		t.Fatalf("second PostReview for the same SHA = %+v, %v", again, err)
	}
	reviews := g.Reviews("acme/widgets", pr)
	if len(reviews) != 1 {
		t.Fatalf("reviews = %d, want 1", len(reviews))
	}
	r := reviews[0]
	want := []forge.ReviewComment{{Path: "main.go", Line: 2, Body: "nice"}, {Path: "main.go", StartLine: 10, Line: 12, Body: "range"}}
	if r.Event != "COMMENT" || r.CommitID != "h1" || len(r.Comments) != 3 {
		t.Fatalf("review = %+v", r)
	}
	for i, w := range want {
		c := r.Comments[i]
		wantStartSide := ""
		if w.StartLine > 0 {
			wantStartSide = "RIGHT"
		}
		if c.Path != w.Path || c.Line != w.Line || c.StartLine != w.StartLine || c.Side != "RIGHT" || c.StartSide != wantStartSide {
			t.Errorf("comment %d = %+v, want %+v", i, c, w)
		}
	}
	if r.Body != got.Body || !strings.Contains(r.Body, "`README.md`: whole file") || !strings.HasSuffix(r.Body, "\n\n<!-- m -->") {
		t.Errorf("body = %q, reported %q", r.Body, got.Body)
	}

	g.UpdatePull("acme/widgets", pr, func(p *forgetest.GHPull) { p.HeadSHA = "h2" })
	if _, err := e.c.PostReview(ctx, repo, pr, forge.Review{HeadSHA: "h2", Verdict: forge.VerdictRequestChanges, Body: "Fix it."}); err != nil {
		t.Fatal(err)
	}
	if rs := g.Reviews("acme/widgets", pr); len(rs) != 2 || rs[1].Event != "REQUEST_CHANGES" {
		t.Fatalf("reviews after new head = %+v", rs)
	}

	for _, v := range []forge.Verdict{"approve", "APPROVE", ""} {
		if _, err := e.c.PostReview(ctx, repo, pr, forge.Review{HeadSHA: "h3", Verdict: v, Body: "x"}); !errors.Is(err, forge.ErrInvalid) {
			t.Errorf("verdict %q: err = %v, want ErrInvalid", v, err)
		}
	}
	for _, rs := range g.Reviews("acme/widgets", pr) {
		if rs.Event == "APPROVE" {
			t.Fatal("the bot approved")
		}
	}
}

// TestPostReviewFallbacks covers the fallbacks after GitHub refuses inline
// comments: ranges go first, then every comment.
func TestPostReviewFallbacks(t *testing.T) {
	tests := []struct {
		name                    string
		rejectInline, rejectRng bool
		comments                []forge.ReviewComment
		wantInline              []int // lines of the comments left inline
		wantFolded              []string
		wantPosts               int
	}{
		{
			name:       "range refused keeps single lines",
			rejectRng:  true,
			comments:   []forge.ReviewComment{{Path: "main.go", Line: 2, Body: "one"}, {Path: "main.go", StartLine: 10, Line: 12, Body: "rng"}},
			wantInline: []int{2},
			wantFolded: []string{"`main.go:10-12`: rng"},
			wantPosts:  2,
		},
		{
			name:       "range across hunks refused by GitHub",
			comments:   []forge.ReviewComment{{Path: "main.go", Line: 2, Body: "one"}, {Path: "main.go", StartLine: 2, Line: 11, Body: "across"}},
			wantInline: []int{2},
			wantFolded: []string{"`main.go:2-11`: across"},
			wantPosts:  2,
		},
		{
			name:         "everything refused",
			rejectInline: true,
			comments:     []forge.ReviewComment{{Path: "main.go", Line: 2, Body: "one"}, {Path: "main.go", StartLine: 10, Line: 12, Body: "rng"}},
			wantFolded:   []string{"`main.go:2`: one", "`main.go:10-12`: rng"},
			wantPosts:    3,
		},
		{
			name:       "single line off the diff skips the range step",
			comments:   []forge.ReviewComment{{Path: "main.go", Line: 2, Body: "one"}, {Path: "main.go", Line: 99, Body: "off"}},
			wantFolded: []string{"`main.go:2`: one", "`main.go:99`: off"},
			wantPosts:  2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := fakeWithRepo()
			g.RejectInline, g.RejectRanges = tt.rejectInline, tt.rejectRng
			pr := g.AddPull("acme/widgets", forgetest.GHPull{Title: "p", User: "dave", HeadSHA: "h1"})
			g.SetFiles("acme/widgets", pr, forgetest.GHFile{Filename: "main.go", Status: "modified", Patch: patch})
			e := newEnv(t, g)
			got, err := e.c.PostReview(t.Context(), repo, pr, forge.Review{HeadSHA: "h1", Verdict: forge.VerdictComment, Body: "b",
				Footer: "<!-- m -->", Comments: tt.comments})
			if err != nil {
				t.Fatal(err)
			}
			posts := 0
			for _, req := range g.Requests() {
				if strings.HasPrefix(req, "POST ") && strings.HasSuffix(req, "/reviews") {
					posts++
				}
			}
			if posts != tt.wantPosts {
				t.Errorf("review posts = %d, want %d", posts, tt.wantPosts)
			}
			rs := g.Reviews("acme/widgets", pr)
			if len(rs) != 1 {
				t.Fatalf("reviews = %+v", rs)
			}
			var lines []int
			for _, c := range rs[0].Comments {
				lines = append(lines, c.Line)
			}
			if !slices.Equal(lines, tt.wantInline) || len(got.Inline) != len(tt.wantInline) || len(got.Folded) != len(tt.wantFolded) {
				t.Errorf("inline lines %v (reported %+v), want %v; folded %+v", lines, got.Inline, tt.wantInline, got.Folded)
			}
			for _, f := range tt.wantFolded {
				if !strings.Contains(rs[0].Body, f) {
					t.Errorf("body %q lacks %q", rs[0].Body, f)
				}
			}
			if rs[0].Body != got.Body || !strings.HasSuffix(got.Body, "\n\n<!-- m -->") {
				t.Errorf("posted body %q, reported %q", rs[0].Body, got.Body)
			}
		})
	}
}

func TestWritesAndReads(t *testing.T) {
	g := fakeWithRepo()
	is := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "bug", User: "dave"})
	g.SetLabels("acme/widgets", "bug", "docs")
	g.SetCollaborator("acme/widgets", "dave", "maintain")
	g.SetCollaborator("acme/widgets", "tina", "triage")
	g.SetContent("acme/widgets", "docs/CODEOWNERS", "* @dave\n")
	cid := g.AddComment("acme/widgets", is, "dave", "/oak triage")
	e := newEnv(t, g)
	ctx := t.Context()
	s := forge.IssueSubject(is)

	if err := e.c.AddLabels(ctx, repo, s, []string{"bug", "docs"}); err != nil {
		t.Fatal(err)
	}
	if err := e.c.RemoveLabel(ctx, repo, s, "docs"); err != nil {
		t.Fatal(err)
	}
	if err := e.c.RemoveLabel(ctx, repo, s, "docs"); err != nil {
		t.Fatalf("removing an unset label: %v", err)
	}
	if err := e.c.SetAssignees(ctx, repo, s, []string{"dave"}); err != nil {
		t.Fatal(err)
	}
	if got := g.Issue("acme/widgets", is); !slices.Equal(got.Labels, []string{"bug"}) || !slices.Equal(got.Assignees, []string{"dave"}) {
		t.Fatalf("issue = %+v", got)
	}
	if err := e.c.SetAssignees(ctx, repo, s, nil); err != nil || len(g.Issue("acme/widgets", is).Assignees) != 0 {
		t.Fatalf("clearing assignees: %v", err)
	}
	if err := e.c.AddReaction(ctx, repo, forge.ReactionTarget{Subject: s, CommentID: cid}, forge.ReactionEyes); err != nil {
		t.Fatal(err)
	}
	if got := g.Reactions("acme/widgets"); len(got) != 1 || !strings.HasSuffix(got[0], ":eyes") {
		t.Fatalf("reactions = %v", got)
	}

	for login, want := range map[string]forge.Permission{"dave": forge.PermissionWrite, "tina": forge.PermissionTriage, "zed": forge.PermissionNone} {
		if p, err := e.c.UserPermission(ctx, repo, login); err != nil || p != want {
			t.Errorf("UserPermission(%s) = %v, %v; want %v", login, p, err, want)
		}
	}
	if co, err := e.c.Codeowners(ctx, repo); err != nil || co != "* @dave\n" {
		t.Errorf("Codeowners = %q, %v", co, err)
	}
	if ls, err := e.c.ListLabels(ctx, repo); err != nil || len(ls) != 2 {
		t.Errorf("ListLabels = %+v, %v", ls, err)
	}
	if us, err := e.c.ListAssignableUsers(ctx, repo); err != nil || len(us) != 2 {
		t.Errorf("ListAssignableUsers = %+v, %v", us, err)
	}
	cred, err := e.c.CloneCredentials(ctx, repo, true)
	if err != nil || cred.URL != e.url+"/acme/widgets.git" || cred.Username != "x-access-token" || cred.Token == "" || cred.ExpiresAt.IsZero() {
		t.Errorf("CloneCredentials = %v, %v", cred, err)
	}
	if strings.Contains(cred.String(), cred.Token) {
		t.Error("CloneCredentials.String shows the token")
	}

	d, err := e.c.Discover(ctx)
	if err != nil || !slices.Equal(d.Accounts, []string{"acme"}) || len(d.Repositories) != 1 || d.Repositories[0].Repo != repo {
		t.Fatalf("Discover = %+v, %v", d, err)
	}
}

func TestWebBase(t *testing.T) {
	for in, want := range map[string]string{
		"https://api.github.com":            "https://github.com",
		"https://ghe.example.com/api/v3":    "https://ghe.example.com",
		"https://ghe.example.com/api/v3/":   "https://ghe.example.com",
		"http://127.0.0.1:8080":             "http://127.0.0.1:8080",
		"https://example.com/github/api/v3": "https://example.com/github",
	} {
		if got, err := webBase(strings.TrimRight(in, "/")); err != nil || got != want {
			t.Errorf("webBase(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func checks(t *testing.T, got []forge.Check, want map[string]bool) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("checks = %+v", got)
	}
	for _, c := range got {
		ok, known := want[c.ID]
		if !known || c.OK != ok || c.Message == "" {
			t.Errorf("check %+v, want ok=%v", c, ok)
		}
		if !c.OK && c.Hint == "" && !strings.HasPrefix(c.Message, "Not checked") {
			t.Errorf("failing check %s has no hint", c.ID)
		}
		for _, leak := range []string{"Bad credentials", "HTTP ", "ghs_", "eyJ", "PRIVATE KEY", "github: "} {
			if strings.Contains(c.Message+c.Hint, leak) {
				t.Errorf("check %s leaks %q: %q / %q", c.ID, leak, c.Message, c.Hint)
			}
		}
	}
}

func TestVerifyConnection(t *testing.T) {
	otherKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	tests := []struct {
		name     string
		setup    func(g *forgetest.GitHub)
		wrongKey bool
		want     map[string]bool
		contains string
	}{
		{"all good", func(*forgetest.GitHub) {}, false,
			map[string]bool{forge.CheckCredentials: true, forge.CheckPermissions: true, forge.CheckInstallations: true}, "acme"},
		{"wrong key", func(*forgetest.GitHub) {}, true,
			map[string]bool{forge.CheckCredentials: false, forge.CheckPermissions: false, forge.CheckInstallations: false}, "App ID and private key"},
		{"missing permissions", func(g *forgetest.GitHub) {
			delete(g.Permissions, "contents")
			g.Permissions["issues"] = "read"
		}, false, map[string]bool{forge.CheckCredentials: true, forge.CheckPermissions: false, forge.CheckInstallations: true},
			"Issues: Read and write, Contents: Read and write"},
		// Apps registered before fixing issues have contents read-only;
		// the other step types keep working, so the check passes with a note.
		{"contents read-only", func(g *forgetest.GitHub) { g.Permissions["contents"] = "read" }, false,
			map[string]bool{forge.CheckCredentials: true, forge.CheckPermissions: true, forge.CheckInstallations: true},
			"Fixing issues also needs Contents: Read and write"},
		{"not installed", func(*forgetest.GitHub) {}, false,
			map[string]bool{forge.CheckCredentials: true, forge.CheckPermissions: true, forge.CheckInstallations: false}, "not installed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := forgetest.NewGitHub()
			g.AddRepo("acme/widgets")
			if tt.name != "not installed" {
				g.AddInstallation("acme")
			}
			tt.setup(g)
			e := newEnv(t, g)
			c := e.c
			if tt.wrongKey {
				c = e.client(t, pemOf(t, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(otherKey)), nil)
			}
			got, err := c.VerifyConnection(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			checks(t, got, tt.want)
			all := ""
			for _, ch := range got {
				all += ch.Message + " "
			}
			if !strings.Contains(all, tt.contains) {
				t.Errorf("messages %q do not mention %q", all, tt.contains)
			}
		})
	}
}

func TestVerifyRepository(t *testing.T) {
	tests := []struct {
		name  string
		setup func(g *forgetest.GitHub)
		want  map[string]bool
		note  bool // the installed check mentions that fixing issues is unavailable
	}{
		{"installed and readable", func(g *forgetest.GitHub) { g.AddInstallation("acme") },
			map[string]bool{forge.CheckRepoInstalled: true, forge.CheckRepoReadable: true}, false},
		{"installation without contents write", func(g *forgetest.GitHub) {
			id := g.AddInstallation("acme")
			g.SetInstallationPermissions(id, map[string]string{"issues": "write", "pull_requests": "write", "contents": "read", "metadata": "read"})
		}, map[string]bool{forge.CheckRepoInstalled: true, forge.CheckRepoReadable: true}, true},
		{"owner without installation", func(g *forgetest.GitHub) { g.AddInstallation("other") },
			map[string]bool{forge.CheckRepoInstalled: false, forge.CheckRepoReadable: false}, false},
		{"repository not selected", func(g *forgetest.GitHub) {
			g.AddRepo("acme/other")
			g.AddInstallation("acme", "acme/other")
		}, map[string]bool{forge.CheckRepoInstalled: false, forge.CheckRepoReadable: false}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := forgetest.NewGitHub()
			g.AddRepo("acme/widgets")
			tt.setup(g)
			e := newEnv(t, g)
			got, err := e.c.VerifyRepository(t.Context(), repo)
			if err != nil {
				t.Fatal(err)
			}
			checks(t, got, tt.want)
			if note := strings.Contains(got[0].Message, "Fixing issues is not available"); note != tt.note {
				t.Errorf("installed check %q: note about fixing issues = %v, want %v", got[0].Message, note, tt.note)
			}
		})
	}
}

func TestAppRegistrationURL(t *testing.T) {
	tests := []struct {
		base, org string
		public    bool
		wantPath  string
		wantErr   bool
	}{
		{"", "", false, "https://github.com/settings/apps/new", false},
		{"", "", true, "https://github.com/settings/apps/new", false},
		{"https://api.github.com", "acme", false, "https://github.com/organizations/acme/settings/apps/new", false},
		{"https://ghe.example.com/api/v3", "acme-labs", true, "https://ghe.example.com/organizations/acme-labs/settings/apps/new", false},
		{"", "acme/../x", false, "", true},
		{"ftp://x", "", false, "", true},
	}
	for _, tt := range tests {
		got, err := AppRegistrationURL(tt.base, tt.org, "", tt.public)
		if (err != nil) != tt.wantErr {
			t.Fatalf("AppRegistrationURL(%q, %q) err = %v", tt.base, tt.org, err)
		}
		if err != nil {
			continue
		}
		path, query, _ := strings.Cut(got, "?")
		if path != tt.wantPath {
			t.Errorf("path = %q, want %q", path, tt.wantPath)
		}
		q, _ := url.ParseQuery(query)
		wantName := "OakAssistant"
		if tt.org != "" {
			wantName = tt.org + "-oakassistant"
		}
		for k, v := range map[string]string{"webhook_active": "false", "issues": "write", "pull_requests": "write",
			"contents": "write", "metadata": "read", "name": wantName} {
			if q.Get(k) != v {
				t.Errorf("%s = %q, want %q", k, q.Get(k), v)
			}
		}
		if want := strconv.FormatBool(tt.public); q.Get("public") != want {
			t.Errorf("public = %q, want %q", q.Get("public"), want)
		}
		if q.Get("url") == "" || q.Get("description") == "" {
			t.Errorf("url or description missing: %v", q)
		}
	}
}

// Errors reach logs and repositories.last_error, so none may carry a
// token, the JWT or the key.
func TestErrorsCarryNoSecrets(t *testing.T) {
	g := fakeWithRepo()
	e := newEnv(t, g)
	ctx := t.Context()
	otherKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	bad := e.client(t, pemOf(t, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(otherKey)), nil)
	var errs []error
	_, err := bad.ListChangedIssues(ctx, repo, forge.PollQuery{})
	errs = append(errs, err)
	_, err = e.c.GetPull(ctx, repo, 999)
	errs = append(errs, err)
	_, err = e.c.ListChangedIssues(ctx, forge.Repo{Owner: "acme", Name: "missing"}, forge.PollQuery{})
	errs = append(errs, err)
	g.Permissions["issues"] = "read"
	_, err = e.c.UpsertComment(ctx, repo, forge.IssueSubject(1), "m", "x")
	errs = append(errs, err)
	g.RateLimitNext(true, time.Minute)
	_, err = e.c.ListComments(ctx, repo, forge.PollQuery{})
	errs = append(errs, err)

	key := string(g.PrivateKeyPEM())
	for i, err := range errs {
		if err == nil {
			t.Fatalf("call %d did not fail", i)
		}
		s := err.Error()
		if strings.Contains(s, "ghs_") || strings.Contains(s, "eyJ") || strings.Contains(s, "PRIVATE KEY") || strings.Contains(key, s) {
			t.Errorf("error %d leaks a secret: %s", i, s)
		}
	}
	if !errors.Is(errs[0], forge.ErrUnauthorized) || !errors.Is(errs[1], forge.ErrNotFound) || !errors.Is(errs[2], forge.ErrInvalid) {
		t.Errorf("sentinels: %v / %v / %v", errs[0], errs[1], errs[2])
	}
}

func TestIssueContextReads(t *testing.T) {
	g := fakeWithRepo()
	first := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "first", User: "dave"})
	closed := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "closed", User: "dave", State: "closed"})
	pr := g.AddPull("acme/widgets", forgetest.GHPull{Title: "a pull", User: "dave", HeadSHA: "h"})
	last := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "last", User: "erin"})
	g.AddComment("acme/widgets", first, "erin", "me too")
	g.AddComment("acme/widgets", last, "dave", "other issue")
	g.AddComment("acme/widgets", first, "dave", "details")
	g.SetBranch("acme/widgets", "release/2.x", "abc123", true)
	e := newEnv(t, g)
	ctx := t.Context()

	cs, err := e.c.ListSubjectComments(ctx, repo, forge.IssueSubject(first))
	if err != nil || len(cs) != 2 || cs[0].Body != "me too" || cs[1].Author.Login != "dave" || cs[0].Subject != forge.IssueSubject(first) {
		t.Fatalf("ListSubjectComments = %+v, %v", cs, err)
	}

	recent, err := e.c.ListRecentIssues(ctx, repo, 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	for _, is := range recent {
		got = append(got, is.Number)
	}
	// Newest first, open only, the pull request left out.
	if !slices.Equal(got, []int{last, first}) {
		t.Fatalf("ListRecentIssues = %v (closed %d, pull %d)", got, closed, pr)
	}
	if one, err := e.c.ListRecentIssues(ctx, repo, 1); err != nil || len(one) != 1 || one[0].Number != last {
		t.Fatalf("ListRecentIssues limit 1 = %+v, %v", one, err)
	}
	open, truncated, err := e.c.ListOpenIssues(ctx, repo)
	got = nil
	for _, is := range open {
		got = append(got, is.Number)
	}
	if err != nil || truncated || !slices.Equal(got, []int{last, first}) {
		t.Fatalf("ListOpenIssues = %v, %v, %v", got, truncated, err)
	}

	b, err := e.c.DefaultBranch(ctx, repo)
	if err != nil || b != (forge.Branch{Name: "release/2.x", SHA: "abc123"}) {
		t.Fatalf("DefaultBranch = %+v, %v", b, err)
	}
	g.SetBranch("acme/widgets", "main", "x", true)
	g.SetBranch("acme/widgets", "main", "", false)
	if _, err := e.c.DefaultBranch(ctx, repo); !errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("DefaultBranch without a head = %v", err)
	}
}

// TestOversizedListPages: a page over the response cap must not wedge the
// listing. It is read again in smaller pages, and an item too large on its
// own is skipped and counted instead of failing every later poll.
func TestOversizedListPages(t *testing.T) {
	g := fakeWithRepo()
	e := newEnv(t, g)
	e.c.bodyCap = 64 << 10
	n := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "x", User: "mallory"})
	for i := range 60 {
		body := strings.Repeat("y", 2<<10)
		if i == 37 {
			body = strings.Repeat("一", 30<<10) // 90 KiB, over the cap alone
		}
		g.AddComment("acme/widgets", n, "mallory", body)
	}
	page, err := e.c.ListComments(t.Context(), repo, forge.PollQuery{})
	if err != nil {
		t.Fatalf("ListComments: %v", err)
	}
	if len(page.Items) != 59 || page.Skipped != 1 || page.Truncated {
		t.Fatalf("items %d, skipped %d, truncated %v", len(page.Items), page.Skipped, page.Truncated)
	}
	seen := map[int64]bool{}
	for _, c := range page.Items {
		if seen[c.ID] {
			t.Fatalf("comment %d listed twice", c.ID)
		}
		seen[c.ID] = true
	}

	// Without a page size the listing cannot be resumed; it fails
	// instead of decoding a cut body.
	r, err := e.c.repoRequest(t.Context(), repo, permCommentsRead, http.MethodGet, "/repos/acme/widgets/issues/"+strconv.Itoa(n)+"/comments", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.c.do(t.Context(), r, nil); !errors.Is(err, errTooLarge) {
		t.Errorf("unpaged oversized answer: %v", err)
	}
}

func TestBodiesAreClipped(t *testing.T) {
	g := fakeWithRepo()
	e := newEnv(t, g)
	n := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "x", User: "mallory", Body: strings.Repeat("b", 3*forge.MaxTextBytes)})
	g.AddComment("acme/widgets", n, "mallory", strings.Repeat("一", forge.MaxTextBytes))
	is, err := e.c.GetIssue(t.Context(), repo, n)
	if err != nil {
		t.Fatal(err)
	}
	page, err := e.c.ListComments(t.Context(), repo, forge.PollQuery{})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("comments %v %v", page.Items, err)
	}
	for name, body := range map[string]string{"issue": is.Body, "comment": page.Items[0].Body} {
		if len(body) > forge.MaxTextBytes || !strings.HasSuffix(body, "[truncated]") || !utf8.ValidString(body) {
			t.Errorf("%s body: %d bytes, valid %v", name, len(body), utf8.ValidString(body))
		}
	}
}

func TestIssueTypes(t *testing.T) {
	for _, basePath := range []string{"", "/api/v3"} {
		t.Run("base"+basePath, func(t *testing.T) {
			g := fakeWithRepo()
			g.BasePath = basePath
			e := newEnv(t, g)
			e.url += basePath
			e.c = e.client(t, g.PrivateKeyPEM(), nil)
			ctx := t.Context()
			n := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "t", User: "erin"})

			// A user-owned repository (no types) lists none, without error.
			if types, err := e.c.ListIssueTypes(ctx, repo); err != nil || len(types) != 0 {
				t.Fatalf("no types: %v, %v", types, err)
			}
			g.SetIssueTypes("acme/widgets", "Task", "Bug")
			types, err := e.c.ListIssueTypes(ctx, repo)
			if err != nil || !slices.Equal(types, []forge.IssueType{{Name: "Task"}, {Name: "Bug"}}) {
				t.Fatalf("types = %v, %v", types, err)
			}
			if err := e.c.SetIssueType(ctx, repo, n, "bug"); err != nil {
				t.Fatal(err)
			}
			if got, err := e.c.GetIssue(ctx, repo, n); err != nil || got.Type != "Bug" {
				t.Fatalf("issue = %+v, %v", got, err)
			}
			if err := e.c.SetIssueType(ctx, repo, n, "Epic"); !errors.Is(err, forge.ErrInvalid) {
				t.Errorf("unknown type: %v", err)
			}
			// Both calls use the repository token: issues:read to list,
			// issues:write to set.
			var perms []map[string]string
			for _, r := range g.TokenRequests() {
				perms = append(perms, r.Permissions)
			}
			if !slices.ContainsFunc(perms, func(p map[string]string) bool { return maps.Equal(p, map[string]string{"issues": "read"}) }) ||
				!slices.ContainsFunc(perms, func(p map[string]string) bool { return maps.Equal(p, map[string]string{"issues": "write"}) }) {
				t.Errorf("token permissions = %v", perms)
			}
		})
	}
}

func TestGraphQLURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://api.github.com":        "https://api.github.com/graphql",
		"https://ghe.example/api/v3":    "https://ghe.example/api/graphql",
		"http://127.0.0.1:10040/api/v3": "http://127.0.0.1:10040/api/graphql",
	} {
		if got := graphqlURL(in); got != want {
			t.Errorf("graphqlURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSearchWords(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{"plain", []string{"crash", "Panic"}, []string{"crash", "Panic"}},
		{"qualifiers and quotes dropped", []string{"label:bug", `"exact phrase"`, "it's", "ok"}, []string{"ok"}},
		{"operators dropped", []string{"OR", "and", "Not", "x"}, []string{"x"}},
		{"separators split", []string{"crash/hang", "(start)", "a+b"}, []string{"crash", "hang", "start", "a", "b"}},
		{"no exclusion", []string{"-flaky", "--", "..."}, []string{"flaky"}},
		{"kept characters", []string{"v1.2.3", "snake_case", "kebab-case"}, []string{"v1.2.3", "snake_case", "kebab-case"}},
		{"duplicates", []string{"Crash", "crash", "CRASH"}, []string{"Crash"}},
		{"too long", []string{strings.Repeat("a", maxSearchWordLen+1), "b"}, []string{"b"}},
		{"capped", []string{"a", "b", "c", "d", "e", "f", "g"}, []string{"a", "b", "c", "d", "e", "f"}},
		{"empty", []string{"", " ", ":"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := searchWords(tt.in); !slices.Equal(got, tt.want) {
				t.Errorf("searchWords(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestSearchIssues(t *testing.T) {
	for _, basePath := range []string{"", "/api/v3"} {
		t.Run("base"+basePath, func(t *testing.T) {
			g := fakeWithRepo()
			g.BasePath = basePath
			e := newEnv(t, g)
			e.url += basePath
			e.c = e.client(t, g.PrivateKeyPEM(), nil)
			ctx := t.Context()
			one := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "Crash on start", Body: "segfault", User: "dave"})
			two := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "saving fails", Body: "a PANIC and a crash", User: "dave", State: "closed"})
			g.AddPull("acme/widgets", forgetest.GHPull{Title: "fix the crash", User: "dave", HeadSHA: "h"})
			g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "unrelated", User: "erin"})
			three := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "another crash", User: "erin"})

			got, err := e.c.SearchIssues(ctx, repo, []string{"crash", "panic", "label:secret"}, 10)
			if err != nil {
				t.Fatal(err)
			}
			var nums []int
			for _, is := range got {
				nums = append(nums, is.Number)
			}
			// Both words first, then newest first; closed issues are in,
			// the pull request is not.
			if want := []int{two, three, one}; !slices.Equal(nums, want) {
				t.Fatalf("SearchIssues = %v, want %v", nums, want)
			}
			if got[0].State != forge.StateClosed {
				t.Errorf("state = %q", got[0].State)
			}
			if lim, err := e.c.SearchIssues(ctx, repo, []string{"crash"}, 1); err != nil || len(lim) != 1 {
				t.Fatalf("limit 1 = %+v, %v", lim, err)
			}
			sent := len(g.Requests())
			if none, err := e.c.SearchIssues(ctx, repo, []string{"OR", "is:pr"}, 10); err != nil || none != nil || len(g.Requests()) != sent {
				t.Fatalf("no usable words = %v, %v, %d requests", none, err, len(g.Requests())-sent)
			}
			if !slices.Contains(g.Requests(), "GET /search/issues") {
				t.Errorf("requests = %v", g.Requests())
			}
			for _, r := range g.TokenRequests() {
				if !maps.Equal(r.Permissions, map[string]string{"issues": "read"}) || !slices.Equal(r.Repositories, []string{"widgets"}) {
					t.Errorf("token request = %+v", r)
				}
			}
		})
	}
}

// TestSearchRateLimitIsSeparate: the search budget is GitHub's smallest;
// spending it must not stall the installation's other calls.
func TestSearchRateLimitIsSeparate(t *testing.T) {
	g := fakeWithRepo()
	g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "crash", User: "dave"})
	e := newEnv(t, g)
	ctx := t.Context()
	if _, err := e.c.ListRecentIssues(ctx, repo, 5); err != nil { // warms the token cache
		t.Fatal(err)
	}
	g.RateLimitNext(false, time.Minute)
	if _, err := e.c.SearchIssues(ctx, repo, []string{"crash"}, 5); err == nil {
		t.Fatal("search under a rate limit succeeded")
	} else if _, ok := forge.AsRateLimit(err); !ok {
		t.Fatalf("err = %v", err)
	}
	sent := len(g.Requests())
	if _, ok := forge.AsRateLimit(func() error { _, err := e.c.SearchIssues(ctx, repo, []string{"crash"}, 5); return err }()); !ok {
		t.Fatal("search during its limit did not fail fast")
	}
	if len(g.Requests()) != sent {
		t.Fatal("a search went out while its limit was in force")
	}
	if _, err := e.c.ListRecentIssues(ctx, repo, 5); err != nil {
		t.Fatalf("other calls blocked by the search limit: %v", err)
	}
	e.now = base.Add(time.Minute + time.Second)
	if got, err := e.c.SearchIssues(ctx, repo, []string{"crash"}, 5); err != nil || len(got) != 1 {
		t.Fatalf("after the limit = %v, %v", got, err)
	}
}

func TestListLabelEvents(t *testing.T) {
	g := fakeWithRepo()
	n := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "it breaks", User: "dave"})
	pr := g.AddPull("acme/widgets", forgetest.GHPull{Title: "a pull", User: "dave", HeadSHA: "h"})
	e := newEnv(t, g)
	ctx := t.Context()
	self, err := e.c.Self(ctx)
	if err != nil {
		t.Fatal(err)
	}

	g.AddLabelAs("acme/widgets", n, "erin", "bug")
	g.AddLabelAs("acme/widgets", n, "erin", "bug") // no change, no event
	if err := e.c.AddLabels(ctx, repo, forge.IssueSubject(n), []string{"needs-info", "bug"}); err != nil {
		t.Fatal(err)
	}
	if err := e.c.RemoveLabel(ctx, repo, forge.IssueSubject(n), "bug"); err != nil {
		t.Fatal(err)
	}
	g.RemoveLabelAs("acme/widgets", n, "erin", "needs-info")
	g.AddLabelAs("acme/widgets", pr, "erin", "docs")

	evs, err := e.c.ListLabelEvents(ctx, repo, 50)
	if err != nil {
		t.Fatal(err)
	}
	type ev struct {
		label, actor string
		added        bool
	}
	var got []ev
	for _, x := range evs {
		if x.Issue != n || x.Title != "it breaks" || x.At.IsZero() {
			t.Errorf("event = %+v", x)
		}
		got = append(got, ev{x.Label, x.Actor, x.Added})
	}
	want := []ev{{"needs-info", "erin", false}, {"bug", self.Login, false}, {"needs-info", self.Login, true}, {"bug", "erin", true}}
	if !slices.Equal(got, want) {
		t.Fatalf("ListLabelEvents = %+v, want %+v", got, want)
	}
	for i := 1; i < len(evs); i++ {
		if evs[i].At.After(evs[i-1].At) {
			t.Errorf("not newest first: %+v", evs)
		}
	}
	// The newest page entry is the pull request's, which is dropped.
	if one, err := e.c.ListLabelEvents(ctx, repo, 2); err != nil || len(one) != 1 || one[0].Label != "needs-info" || one[0].Added {
		t.Fatalf("limit 2 = %+v, %v", one, err)
	}
	if !slices.Contains(g.Requests(), "GET /repos/acme/widgets/issues/events") {
		t.Errorf("requests = %v", g.Requests())
	}
}

func TestIssueLabelEvents(t *testing.T) {
	g := fakeWithRepo()
	n := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "it breaks", User: "dave"})
	other := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "other", User: "dave"})
	pr := g.AddPull("acme/widgets", forgetest.GHPull{Title: "a pull", User: "dave", HeadSHA: "h"})
	e := newEnv(t, g)
	ctx := t.Context()

	g.AddLabelAs("acme/widgets", n, "erin", "bug")
	g.AddLabelAs("acme/widgets", other, "erin", "docs")
	g.AddLabelAs("acme/widgets", n, "erin", "area/ui")
	g.RemoveLabelAs("acme/widgets", n, "frank", "bug")
	g.AddLabelAs("acme/widgets", pr, "erin", "docs")

	evs, err := e.c.IssueLabelEvents(ctx, repo, n)
	if err != nil {
		t.Fatal(err)
	}
	type ev struct {
		label, actor string
		added        bool
	}
	var got []ev
	for _, x := range evs {
		if x.Issue != n || x.Title != "it breaks" || x.At.IsZero() {
			t.Errorf("event = %+v", x)
		}
		got = append(got, ev{x.Label, x.Actor, x.Added})
	}
	want := []ev{{"bug", "erin", true}, {"area/ui", "erin", true}, {"bug", "frank", false}}
	if !slices.Equal(got, want) {
		t.Fatalf("IssueLabelEvents = %+v, want %+v", got, want)
	}
	for _, num := range []int{pr, 999} {
		if _, err := e.c.IssueLabelEvents(ctx, repo, num); !errors.Is(err, forge.ErrNotFound) {
			t.Errorf("#%d: err = %v, want ErrNotFound", num, err)
		}
	}
	if !slices.Contains(g.Requests(), "GET /repos/acme/widgets/issues/1/events") {
		t.Errorf("requests = %v", g.Requests())
	}
}

func TestStateReasonAndReactions(t *testing.T) {
	g := fakeWithRepo()
	e := newEnv(t, g)
	ctx := t.Context()
	tests := []struct {
		reason, want string
	}{
		{"", ""},
		{"completed", forge.StateReasonCompleted},
		{"not_planned", forge.StateReasonNotPlanned},
		{"duplicate", forge.StateReasonDuplicate},
		{"reopened", ""},
		{"something_new", ""},
	}
	for _, tt := range tests {
		n := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "t", User: "dave"})
		g.CloseIssue("acme/widgets", n, tt.reason)
		is, err := e.c.GetIssue(ctx, repo, n)
		if err != nil {
			t.Fatal(err)
		}
		if is.StateReason != tt.want {
			t.Errorf("state_reason %q = %q, want %q", tt.reason, is.StateReason, tt.want)
		}
	}

	n := g.AddIssue("acme/widgets", forgetest.GHIssue{Title: "t", User: "dave"})
	id := g.AddComment("acme/widgets", n, "dave", "hello")
	plain := g.AddComment("acme/widgets", n, "dave", "no thumbs")
	g.SetCommentReactions("acme/widgets", id, 3, 1)
	cs, err := e.c.ListSubjectComments(ctx, repo, forge.IssueSubject(n))
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]forge.Reactions{id: {Up: 3, Down: 1}, plain: {}}
	for _, c := range cs {
		if c.Reactions != want[c.ID] {
			t.Errorf("comment %d reactions = %+v, want %+v", c.ID, c.Reactions, want[c.ID])
		}
	}
	page, err := e.c.ListComments(ctx, repo, forge.PollQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range page.Items {
		if c.ID == id && c.Reactions != (forge.Reactions{Up: 3, Down: 1}) {
			t.Errorf("polled reactions = %+v", c.Reactions)
		}
	}
}

// An App or installation without Contents: Read and write keeps every
// other call working, and CommitFiles reports the missing permission as
// forbidden rather than as an invalid request.
func TestCommitFilesWithoutWriteAccess(t *testing.T) {
	const head = "3333333333333333333333333333333333333333"
	tests := []struct {
		name  string
		setup func(g *forgetest.GitHub, inst int64)
	}{
		{"app", func(g *forgetest.GitHub, _ int64) { g.Permissions["contents"] = "read" }},
		{"installation", func(g *forgetest.GitHub, inst int64) {
			g.SetInstallationPermissions(inst, map[string]string{"issues": "write", "pull_requests": "write", "contents": "read", "metadata": "read"})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := forgetest.NewGitHub()
			g.SetNow(base)
			g.AddRepo("acme/widgets")
			inst := g.AddInstallation("acme")
			g.SetBranch("acme/widgets", "main", head, true)
			tt.setup(g, inst)
			e := newEnv(t, g)
			_, err := e.c.CommitFiles(t.Context(), repo, forge.NewCommit{Branch: "oakassistant/x", ParentSHA: head, Message: "m",
				Files: []forge.FileChange{{Path: "a.txt", Mode: forge.ModeFile, Content: []byte("a")}}})
			if !errors.Is(err, forge.ErrForbidden) || errors.Is(err, forge.ErrInvalid) {
				t.Fatalf("CommitFiles = %v, want forge.ErrForbidden only", err)
			}
			if !strings.Contains(err.Error(), "Contents: Read and write") {
				t.Errorf("error %q does not name the permission", err)
			}
			if msg := forge.PlainError(err); !strings.Contains(msg, "permission") {
				t.Errorf("PlainError = %q, want it to point at a permission", msg)
			}
			for _, r := range g.Requests() {
				if strings.Contains(r, "/git/") {
					t.Errorf("request %s went out without write access", r)
				}
			}
			if _, err := e.c.DefaultBranch(t.Context(), repo); err != nil {
				t.Errorf("DefaultBranch without write access: %v", err)
			}
			if _, err := e.c.CloneCredentials(t.Context(), repo, true); err != nil {
				t.Errorf("read-only clone without write access: %v", err)
			}
		})
	}
}

// TestCommitFilesCreated checks that the caller learns the commit's id
// before the branch moves, and that its error leaves the branch alone.
func TestCommitFilesCreated(t *testing.T) {
	g := fakeWithRepo()
	const head = "5555555555555555555555555555555555555555"
	g.SetBranch("acme/widgets", "main", head, true)
	e := newEnv(t, g)
	var told string
	stop := errors.New("stop")
	nc := forge.NewCommit{Branch: "oakassistant/issue-9", ParentSHA: head, Message: "m",
		Files:   []forge.FileChange{{Path: "a.txt", Mode: forge.ModeFile, Content: []byte("a")}},
		Created: func(_ context.Context, sha string) error { told = sha; return stop }}
	if _, err := e.c.CommitFiles(t.Context(), repo, nc); !errors.Is(err, stop) || told == "" {
		t.Fatalf("CommitFiles = %v, told %q", err, told)
	}
	if _, err := e.c.GetBranch(t.Context(), repo, nc.Branch); !errors.Is(err, forge.ErrNotFound) {
		t.Errorf("the branch exists after the caller refused: %v", err)
	}
	nc.Created = func(_ context.Context, sha string) error { told = sha; return nil }
	sha, err := e.c.CommitFiles(t.Context(), repo, nc)
	if err != nil || sha != told {
		t.Errorf("CommitFiles = %q, %v, told %q", sha, err, told)
	}
}

// CommitFiles goes through the Git Data API: base64 blobs, a tree on the
// parent's with null entries for deletions, a commit, and a ref that is
// created, then moved without force.
func TestCommitFilesRequests(t *testing.T) {
	g := fakeWithRepo()
	const head = "4444444444444444444444444444444444444444"
	g.SetBranch("acme/widgets", "main", head, true)
	g.SetContent("acme/widgets", "old.txt", "old")
	e := newEnv(t, g)
	first, err := e.c.CommitFiles(t.Context(), repo, forge.NewCommit{Branch: "oakassistant/issue-7", ParentSHA: head, Message: "Fix #7",
		Files: []forge.FileChange{
			{Path: "bin/tool", Mode: forge.ModeExecutable, Content: []byte{0, 1, 2, 0xff}},
			{Path: "old.txt", Deleted: true},
		}})
	if err != nil {
		t.Fatal(err)
	}
	c, ok := g.GitCommit("acme/widgets", first)
	if !ok || c.Files["bin/tool"] != string([]byte{0, 1, 2, 0xff}) || c.Modes["bin/tool"] != forge.ModeExecutable || c.Message != "Fix #7" {
		t.Errorf("commit = %+v, want the binary executable and the message", c)
	}
	if _, ok := c.Files["old.txt"]; ok || !slices.Equal(c.Parents, []string{head}) {
		t.Errorf("commit = %+v, want old.txt deleted on top of %s", c, head)
	}
	before := len(g.Requests())
	if _, err := e.c.CommitFiles(t.Context(), repo, forge.NewCommit{Branch: "oakassistant/issue-7", ParentSHA: first, Message: "More",
		Files: []forge.FileChange{{Path: "a.txt", Mode: forge.ModeFile, Content: []byte("a")}}}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GET /repos/acme/widgets",
		"GET /repos/acme/widgets/branches/oakassistant/issue-7",
		"GET /repos/acme/widgets/git/commits/" + first,
		"POST /repos/acme/widgets/git/blobs",
		"POST /repos/acme/widgets/git/trees",
		"POST /repos/acme/widgets/git/commits",
		"PATCH /repos/acme/widgets/git/refs/heads/oakassistant/issue-7",
	}
	if got := g.Requests()[before:]; !slices.Equal(got, want) {
		t.Errorf("requests = %q, want %q", got, want)
	}
}
