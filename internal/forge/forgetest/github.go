package forgetest

import (
	"cmp"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// GitHub is a fake of the GitHub REST API subset the github package uses,
// to serve with httptest. It checks App JWT signatures against its own
// key, mints installation tokens and enforces their repository and
// permission narrowing on every call, answers conditional requests with
// 304, paginates with Link headers, and can inject rate limit answers.
type GitHub struct {
	mu sync.Mutex

	// AppID, Slug and Name identify the App; Permissions are what it was
	// granted. Change them before serving requests.
	AppID       int64
	Slug        string
	Name        string
	Permissions map[string]string
	// TokenTTL is the lifetime of minted tokens (default one hour).
	TokenTTL time.Duration
	// PageSize caps per_page, so tests paginate with few items.
	PageSize int
	// RejectInline answers 422 to reviews that carry inline comments, and
	// RejectRanges to reviews that carry a multi-line one.
	RejectInline bool
	RejectRanges bool
	// BasePath is where the API is mounted, for example "/api/v3" as on
	// GitHub Enterprise Server; ServeHTTP strips it and answers 404 to
	// anything outside it.
	BasePath string
	// OnCommit, when set, names the commits made through the Git Data
	// API: it gets the commit with its tree resolved and SHA empty, and
	// returns the id to store it under. OnBranch, when set, hears every
	// branch the Git Data API creates or moves, before the fake moves it.
	// An error from either answers 500. fakeforge uses both to make the
	// same commits and branches in the bare repository it serves over git,
	// so a runner can fetch what the bot committed. They are called with
	// the fake locked and must not call back into it. Set them before
	// serving requests.
	OnCommit func(full string, c GHCommit) (string, error)
	OnBranch func(full, name, sha string) error

	// clock is the real clock of a live fake (NewLiveGitHub); nil means
	// the test clock in now. In a live fake, now is the last timestamp
	// handed out instead.
	clock func() time.Time

	key     *rsa.PrivateKey
	now     time.Time
	next    int64
	inst    []*ghInstall
	repos   map[string]*ghRepo
	tokens  map[string]*tokenGrant
	tokReqs []TokenRequest
	reqs    []string
	limits  []limitAnswer
	// failures are statuses the next requests answer with.
	failures []int
	exhaust  *time.Time
	// nextSub numbers what GitHub counts apart from issues and comments
	// (review comments, reactions, git objects), so seeding them leaves
	// the comment ids tests know unchanged.
	nextSub int64
	// manifestCodes are the unused codes of the App manifest flow.
	manifestCodes map[string]bool
}

type ghInstall struct {
	id      int64
	account string
	repos   []string // lower-case full names; nil means all of the account's
	// perms are the permissions the account accepted; nil means the App's.
	perms map[string]string
}

// granted is what the installation's tokens may carry.
func (in *ghInstall) granted(app map[string]string) map[string]string {
	if in.perms != nil {
		return in.perms
	}
	return app
}

type tokenGrant struct {
	inst    *ghInstall
	repos   []string
	perms   map[string]string
	expires time.Time
}

// TokenRequest is one installation token mint the fake received.
type TokenRequest struct {
	Installation int64
	Repositories []string
	Permissions  map[string]string
}

type limitAnswer struct {
	secondary bool
	wait      time.Duration
}

// GHIssue is an issue (or the issue side of a pull request) in the fake.
type GHIssue struct {
	Number    int
	Title     string
	Body      string
	State     string
	User      string
	Labels    []string
	Assignees []string
	// Type is the issue type's name, "" for none.
	Type string
	// StateReason is served as state_reason ("completed", "not_planned",
	// "duplicate", "reopened"); empty is null.
	StateReason string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	// ClosedAt is set by the fake.
	ClosedAt time.Time
}

// GHPull is a pull request in the fake. Its labels and assignees live on
// the issue with the same number.
type GHPull struct {
	Number  int
	Title   string
	Body    string
	User    string
	State   string
	HeadSHA string
	BaseSHA string
	// HeadRef and BaseRef are branch names, "feature" and "main" when
	// empty.
	HeadRef   string
	BaseRef   string
	Fork      bool
	Draft     bool
	Merged    bool
	Reviewers []string
	CreatedAt time.Time
	UpdatedAt time.Time
	// ClosedAt is set by the fake, on a merge too.
	ClosedAt time.Time
}

// GHComment is a conversation comment in the fake.
type GHComment struct {
	ID     int64
	Number int
	User   string
	Body   string
	// Up and Down are the "+1" and "-1" counts of the comment's reactions.
	Up        int
	Down      int
	CreatedAt time.Time
	UpdatedAt time.Time
}

// GHReview is a review the fake received, or one AddReviewAs submitted.
// Event is what the review was posted with (COMMENT, REQUEST_CHANGES or
// APPROVE); the listing serves it as GitHub's state (COMMENTED, ...).
type GHReview struct {
	ID          int64
	User        string
	CommitID    string
	Event       string
	Body        string
	Comments    []GHReviewComment
	SubmittedAt time.Time
}

// GHReviewComment is an inline comment of a GHReview.
type GHReviewComment struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line,omitempty"`
	StartSide string `json:"start_side,omitempty"`
	Line      int    `json:"line"`
	Side      string `json:"side"`
	Body      string `json:"body"`
}

// GHFile is one changed file of a pull request.
type GHFile struct {
	Filename  string `json:"filename"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Patch     string `json:"patch,omitempty"`
}

type ghRepo struct {
	owner, name string
	private     bool
	noIssues    bool
	issues      map[int]*GHIssue
	pulls       map[int]*GHPull
	comments    []*GHComment
	reviews     map[int][]GHReview
	files       map[int][]GHFile
	labels      []string
	issueTypes  []string
	collabs     map[string]string
	contents    map[string]string
	reactions   []string
	// labelEvents are label changes, oldest first.
	labelEvents []ghLabelEvent
	number      int
	// branches maps branch names to head commits; defaultBranch is "main"
	// when empty.
	branches      map[string]string
	defaultBranch string

	// The Git Data API: blobs, flat trees (path to entry) and commits by
	// id, inline review comments, and who reacted how per reaction target
	// ("comment-<id>" or "review-comment-<id>").
	blobs          map[string][]byte
	trees          map[string]map[string]ghTreeEntry
	commits        map[string]*ghCommit
	reviewComments []*GHPullComment
	userReactions  map[string][]ghUserReaction
}

type ghLabelEvent struct {
	id     int64
	number int
	actor  string
	label  string
	added  bool
	at     time.Time
}

// NewGitHub returns a fake App "oak" (id 42) with the permissions the
// addon needs, contents write included, and a fresh RSA key. Tests of an
// App or installation without write access set Permissions["contents"]
// to "read" or use SetInstallationPermissions.
func NewGitHub() *GitHub {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return &GitHub{AppID: 42, Slug: "oak", TokenTTL: time.Hour, key: key, now: Epoch,
		Permissions: map[string]string{"issues": "write", "pull_requests": "write", "contents": "write", "metadata": "read"},
		repos:       map[string]*ghRepo{}, tokens: map[string]*tokenGrant{}}
}

// NewLiveGitHub is NewGitHub on the real clock, for a fake that serves
// a long-running process (cmd/oas-fakeforge) rather than a test. Items get
// whole-second timestamps, rounded up and strictly increasing, so an item
// created right after a poll is never stamped before it.
func NewLiveGitHub() *GitHub {
	g := NewGitHub()
	g.clock = time.Now
	g.now = time.Time{}
	return g
}

// maxRecorded bounds the request and token logs of a live fake, which
// would otherwise grow for as long as the process runs.
const maxRecorded = 1000

// PrivateKeyPEM is the App's private key as GitHub hands it out.
func (g *GitHub) PrivateKeyPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(g.key)})
}

// ManifestCode issues a code of the App manifest flow, as GitHub appends
// one to the redirect URL once a person created the App. The conversion
// route (POST /app-manifests/{code}/conversions) accepts it once and
// answers with this fake's App.
func (g *GitHub) ManifestCode() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.next++
	code := "manifest-code-" + strconv.FormatInt(g.next, 10)
	if g.manifestCodes == nil {
		g.manifestCodes = map[string]bool{}
	}
	g.manifestCodes[code] = true
	return code
}

// convertManifest answers a manifest conversion. Like GitHub it asks for
// no credentials: the code is the secret.
func (g *GitHub) convertManifest(w http.ResponseWriter, r *http.Request, path string) {
	code := strings.TrimSuffix(strings.TrimPrefix(path, "/app-manifests/"), "/conversions")
	if r.Method != http.MethodPost || !g.manifestCodes[code] {
		g.fail(w, http.StatusNotFound, "Not Found")
		return
	}
	delete(g.manifestCodes, code)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"id": g.AppID, "slug": g.Slug, "name": cmp.Or(g.Name, "OakAssistant test"),
		"pem":         string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(g.key)})),
		"permissions": g.Permissions})
}

// PublicKey verifies the App JWTs the client signs.
func (g *GitHub) PublicKey() *rsa.PublicKey { return &g.key.PublicKey }

// SetNow sets the fake's clock, which token expiry and new items use.
// A live fake ignores it.
func (g *GitHub) SetNow(t time.Time) {
	g.mu.Lock()
	if g.clock == nil {
		g.now = t
	}
	g.mu.Unlock()
}

// current is the time token expiry and JWTs are checked against.
func (g *GitHub) current() time.Time {
	if g.clock != nil {
		return g.clock()
	}
	return g.now
}

// tick returns the timestamp of a new change.
func (g *GitHub) tick() time.Time {
	if g.clock == nil {
		g.now = g.now.Add(time.Second)
		return g.now
	}
	t := g.clock().UTC()
	if r := t.Truncate(time.Second); r.Before(t) {
		t = r.Add(time.Second)
	}
	if !t.After(g.now) {
		t = g.now.Add(time.Second)
	}
	g.now = t
	return t
}

// AddRepo creates repository "owner/name".
func (g *GitHub) AddRepo(full string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.repo(full)
}

func (g *GitHub) repo(full string) *ghRepo {
	key := strings.ToLower(full)
	r, ok := g.repos[key]
	if !ok {
		owner, name, _ := strings.Cut(full, "/")
		r = &ghRepo{owner: owner, name: name, issues: map[int]*GHIssue{}, pulls: map[int]*GHPull{},
			reviews: map[int][]GHReview{}, files: map[int][]GHFile{}, collabs: map[string]string{}, contents: map[string]string{},
			branches: map[string]string{}, blobs: map[string][]byte{}, trees: map[string]map[string]ghTreeEntry{},
			commits: map[string]*ghCommit{}, userReactions: map[string][]ghUserReaction{}}
		g.repos[key] = r
	}
	return r
}

// AddInstallation installs the App on account, limited to repos (full
// names) or on all of the account's repositories when none are given.
func (g *GitHub) AddInstallation(account string, repos ...string) int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.next++
	in := &ghInstall{id: g.next, account: account}
	for _, r := range repos {
		in.repos = append(in.repos, strings.ToLower(r))
	}
	g.inst = append(g.inst, in)
	return in.id
}

// AddIssue adds an issue and returns its number. Zero fields get defaults.
func (g *GitHub) AddIssue(full string, is GHIssue) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := g.repo(full)
	r.number++
	now := g.tick()
	is.Number = r.number
	if is.State == "" {
		is.State = "open"
	}
	if is.CreatedAt.IsZero() {
		is.CreatedAt = now
	}
	if is.UpdatedAt.IsZero() {
		is.UpdatedAt = is.CreatedAt
	}
	is.ClosedAt = closedAt(is.State == "closed", is.ClosedAt, is.UpdatedAt)
	r.issues[is.Number] = &is
	return is.Number
}

// AddPull adds a pull request (and its issue side) and returns its number.
func (g *GitHub) AddPull(full string, p GHPull) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := g.repo(full)
	r.number++
	now := g.tick()
	p.Number = r.number
	if p.State == "" {
		p.State = "open"
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = p.CreatedAt
	}
	p.ClosedAt = closedAt(p.State == "closed", p.ClosedAt, p.UpdatedAt)
	r.pulls[p.Number] = &p
	r.issues[p.Number] = &GHIssue{Number: p.Number, Title: p.Title, State: p.State, User: p.User,
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
	return p.Number
}

// AddComment adds a comment on issue or pull request n.
func (g *GitHub) AddComment(full string, n int, user, body string) int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.addComment(g.repo(full), n, user, body).ID
}

func (g *GitHub) addComment(r *ghRepo, n int, user, body string) *GHComment {
	g.next++
	now := g.tick()
	c := &GHComment{ID: g.next, Number: n, User: user, Body: body, CreatedAt: now, UpdatedAt: now}
	r.comments = append(r.comments, c)
	return c
}

// CloseIssue closes issue n with a state_reason ("" for none), as closing
// it on GitHub does, and bumps its updated_at.
func (g *GitHub) CloseIssue(full string, n int, reason string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	is := g.repo(full).issues[n]
	if is == nil {
		panic(fmt.Sprintf("forgetest: no issue %d in %s", n, full))
	}
	is.State, is.StateReason = "closed", reason
	is.UpdatedAt = g.tick()
	is.ClosedAt = closedAt(true, is.ClosedAt, is.UpdatedAt)
}

// UpdateIssue changes issue (or the issue side of pull request) n through
// fn and bumps its updated_at, as a person editing it on GitHub would.
func (g *GitHub) UpdateIssue(full string, n int, fn func(*GHIssue)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	is := g.repo(full).issues[n]
	if is == nil {
		panic(fmt.Sprintf("forgetest: no issue %d in %s", n, full))
	}
	fn(is)
	is.UpdatedAt = g.tick()
	is.ClosedAt = closedAt(is.State == "closed", is.ClosedAt, is.UpdatedAt)
}

// SetCommentReactions sets the thumbs up and down counts reported with
// comment id.
func (g *GitHub) SetCommentReactions(full string, id int64, up, down int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range g.repo(full).comments {
		if c.ID == id {
			c.Up, c.Down = up, down
			return
		}
	}
	panic(fmt.Sprintf("forgetest: no comment %d in %s", id, full))
}

// SetFiles sets the changed files of pull request n.
func (g *GitHub) SetFiles(full string, n int, files ...GHFile) {
	g.mu.Lock()
	g.repo(full).files[n] = files
	g.mu.Unlock()
}

// SetCollaborator gives login a role (admin, maintain, write, triage,
// read) on the repository.
func (g *GitHub) SetCollaborator(full, login, role string) {
	g.mu.Lock()
	g.repo(full).collabs[strings.ToLower(login)] = role
	g.mu.Unlock()
}

// SetContent sets a file of the default branch.
func (g *GitHub) SetContent(full, path, content string) {
	g.mu.Lock()
	g.repo(full).contents[path] = content
	g.mu.Unlock()
}

// SetBranch sets branch name to sha; with isDefault it becomes the
// repository's default branch.
func (g *GitHub) SetBranch(full, name, sha string, isDefault bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := g.repo(full)
	r.branches[name] = sha
	if isDefault {
		r.defaultBranch = name
	}
}

// defaultLabels are the colour and description GitHub gives the labels of
// a new repository, so a demo against the fake shows them as people know
// them.
var defaultLabels = map[string][2]string{
	"bug":              {"d73a4a", "Something isn't working"},
	"documentation":    {"0075ca", "Improvements or additions to documentation"},
	"duplicate":        {"cfd3d7", "This issue or pull request already exists"},
	"enhancement":      {"a2eeef", "New feature or request"},
	"good first issue": {"7057ff", "Good for newcomers"},
	"help wanted":      {"008672", "Extra attention is needed"},
	"invalid":          {"e4e669", "This doesn't seem right"},
	"question":         {"d876e3", "Further information is requested"},
	"wontfix":          {"ffffff", "This will not be worked on"},
}

func labelJSON(name string) map[string]string {
	if d, ok := defaultLabels[strings.ToLower(name)]; ok {
		return map[string]string{"name": name, "color": d[0], "description": d[1]}
	}
	return map[string]string{"name": name, "color": "ededed"}
}

// SetLabels sets the repository's labels.
func (g *GitHub) SetLabels(full string, names ...string) {
	g.mu.Lock()
	g.repo(full).labels = names
	g.mu.Unlock()
}

// AddLabelAs adds label to issue (or pull request) n as actor, someone
// other than the App, and records the labeled event if the issue did not
// carry the label yet.
func (g *GitHub) AddLabelAs(full string, n int, actor, label string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := g.repo(full)
	g.changeLabel(r, r.issues[n], actor, label, true)
}

// RemoveLabelAs removes label from issue (or pull request) n as actor and
// records the unlabeled event if the issue carried the label.
func (g *GitHub) RemoveLabelAs(full string, n int, actor, label string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := g.repo(full)
	g.changeLabel(r, r.issues[n], actor, label, false)
}

// changeLabel applies one label change and records its event; a change
// that changes nothing records none, as on GitHub.
func (g *GitHub) changeLabel(r *ghRepo, is *GHIssue, actor, label string, add bool) bool {
	if is == nil {
		panic(fmt.Sprintf("forgetest: no issue in %s/%s", r.owner, r.name))
	}
	i := slices.Index(is.Labels, label)
	switch {
	case add && i < 0:
		is.Labels = append(is.Labels, label)
	case !add && i >= 0:
		is.Labels = slices.Delete(is.Labels, i, i+1)
	default:
		return false
	}
	g.next++
	is.UpdatedAt = g.tick()
	r.labelEvents = append(r.labelEvents, ghLabelEvent{id: g.next, number: is.Number, actor: actor, label: label, added: add, at: is.UpdatedAt})
	if g.clock != nil && len(r.labelEvents) > maxRecorded {
		r.labelEvents = slices.Clone(r.labelEvents[len(r.labelEvents)-maxRecorded/2:])
	}
	return true
}

// SetIssueTypes sets the enabled issue types of the repository's owner,
// served through GraphQL; none (the default) is a user-owned repository.
func (g *GitHub) SetIssueTypes(full string, names ...string) {
	g.mu.Lock()
	g.repo(full).issueTypes = names
	g.mu.Unlock()
}

// Issue returns issue (or pull request) n as it is now.
func (g *GitHub) Issue(full string, n int) GHIssue {
	g.mu.Lock()
	defer g.mu.Unlock()
	if is := g.repo(full).issues[n]; is != nil {
		return *is
	}
	return GHIssue{}
}

// Pull returns pull request n as it is now.
func (g *GitHub) Pull(full string, n int) GHPull {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p := g.repo(full).pulls[n]; p != nil {
		return *p
	}
	return GHPull{}
}

// UpdatePull changes pull request n through fn and bumps updated_at.
func (g *GitHub) UpdatePull(full string, n int, fn func(*GHPull)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	p := g.repo(full).pulls[n]
	fn(p)
	p.UpdatedAt = g.tick()
	p.ClosedAt = closedAt(p.State == "closed", p.ClosedAt, p.UpdatedAt)
	g.repo(full).issues[n].UpdatedAt = p.UpdatedAt
}

// Comments returns the comments on n.
func (g *GitHub) Comments(full string, n int) []GHComment {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []GHComment
	for _, c := range g.repo(full).comments {
		if c.Number == n {
			out = append(out, *c)
		}
	}
	return out
}

// Comment returns conversation comment id, wherever it is.
func (g *GitHub) Comment(full string, id int64) (GHComment, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if c := g.findComment(g.repo(full), id); c != nil {
		return *c, true
	}
	return GHComment{}, false
}

// Reviews returns the reviews posted on pull request n.
func (g *GitHub) Reviews(full string, n int) []GHReview {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.repo(full).reviews[n])
}

// Reactions returns "target:content" for every reaction in the repository.
func (g *GitHub) Reactions(full string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.repo(full).reactions)
}

// TokenRequests returns every token mint so far.
func (g *GitHub) TokenRequests() []TokenRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.tokReqs)
}

// Requests returns "METHOD /path" for every request so far.
func (g *GitHub) Requests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.reqs)
}

// RateLimitNext answers the next request with a rate limit: the primary
// limit (403, no budget left, reset after wait) or a secondary limit (403
// with Retry-After of wait).
func (g *GitHub) RateLimitNext(secondary bool, wait time.Duration) {
	g.mu.Lock()
	g.limits = append(g.limits, limitAnswer{secondary: secondary, wait: wait})
	g.mu.Unlock()
}

// FailNext answers the next request with status and a plain message, as
// GitHub does for a rejected token (401), a missing permission (403) or an
// outage (5xx). Several calls queue up.
func (g *GitHub) FailNext(status int) {
	g.mu.Lock()
	g.failures = append(g.failures, status)
	g.mu.Unlock()
}

// ExhaustNext lets the next request succeed but report that the budget is
// used up until reset, as GitHub does with the last request of the hour.
func (g *GitHub) ExhaustNext(reset time.Time) {
	g.mu.Lock()
	g.exhaust = &reset
	g.mu.Unlock()
}

// ---- HTTP ----

type ghCtx struct {
	w     http.ResponseWriter
	r     *http.Request
	path  string // below BasePath
	grant *tokenGrant
}

func (g *GitHub) fail(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": msg})
}

// ServeHTTP implements http.Handler.
func (g *GitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	path, ok := strings.CutPrefix(r.URL.Path, g.BasePath)
	// GitHub Enterprise Server serves GraphQL at /api/graphql, beside
	// rather than below its REST base /api/v3.
	if gql := strings.TrimSuffix(g.BasePath, "/v3") + graphqlPath; r.URL.Path == gql {
		path, ok = graphqlPath, true
	}
	if !ok {
		g.fail(w, http.StatusNotFound, "Not Found")
		return
	}
	g.reqs = append(g.reqs, r.Method+" "+path)
	if g.clock != nil && len(g.reqs) > maxRecorded {
		g.reqs = slices.Clone(g.reqs[len(g.reqs)-maxRecorded/2:])
	}
	if len(g.limits) > 0 {
		l := g.limits[0]
		g.limits = g.limits[1:]
		if l.secondary {
			w.Header().Set("Retry-After", strconv.Itoa(int(l.wait.Seconds())))
			g.fail(w, http.StatusForbidden, "You have exceeded a secondary rate limit.")
			return
		}
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(g.current().Add(l.wait).Unix(), 10))
		g.fail(w, http.StatusForbidden, "API rate limit exceeded.")
		return
	}
	if len(g.failures) > 0 {
		status := g.failures[0]
		g.failures = g.failures[1:]
		g.fail(w, status, http.StatusText(status))
		return
	}
	if g.exhaust != nil {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(g.exhaust.Unix(), 10))
		g.exhaust = nil
	}
	if strings.HasPrefix(path, "/app-manifests/") && strings.HasSuffix(path, "/conversions") {
		g.convertManifest(w, r, path)
		return
	}
	if strings.HasPrefix(path, "/app") {
		if !g.checkJWT(r) {
			g.fail(w, http.StatusUnauthorized, "A JSON web token could not be decoded")
			return
		}
		g.serveApp(w, r, path)
		return
	}
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	grant, ok := g.tokens[tok]
	if !ok || !g.current().Before(grant.expires) {
		g.fail(w, http.StatusUnauthorized, "Bad credentials")
		return
	}
	c := &ghCtx{w: w, r: r, path: path, grant: grant}
	if path == graphqlPath {
		g.graphql(c)
		return
	}
	if path == "/installation/repositories" {
		g.installationRepos(c)
		return
	}
	if path == "/search/issues" && r.Method == http.MethodGet {
		g.searchIssues(c)
		return
	}
	g.serveRepo(c)
}

const graphqlPath = "/graphql"

// graphql answers the one query the github package sends: a repository's
// issue types. Anything else is a GraphQL error, as GitHub answers it.
func (g *GitHub) graphql(c *ghCtx) {
	var body struct {
		Query     string            `json:"query"`
		Variables map[string]string `json:"variables"`
	}
	if c.r.Method != http.MethodPost || json.NewDecoder(c.r.Body).Decode(&body) != nil {
		g.fail(c.w, http.StatusBadRequest, "Problems parsing JSON")
		return
	}
	gqlErr := func(msg string) {
		g.json(c.w, c.r, map[string]any{"data": nil, "errors": []map[string]string{{"message": msg}}})
	}
	if !strings.Contains(body.Query, "issueTypes") {
		gqlErr("unsupported query")
		return
	}
	r, ok := g.repos[strings.ToLower(body.Variables["owner"]+"/"+body.Variables["name"])]
	if !ok || !c.grant.canSee(r) {
		gqlErr("Could not resolve to a Repository")
		return
	}
	if !covers(c.grant.perms["issues"], "read") {
		gqlErr("Resource not accessible by integration")
		return
	}
	nodes := []map[string]any{}
	for _, n := range r.issueTypes {
		nodes = append(nodes, map[string]any{"name": n, "description": nil, "isEnabled": true})
	}
	g.json(c.w, c.r, map[string]any{"data": map[string]any{"repository": map[string]any{
		"issueTypes": map[string]any{"nodes": nodes}}}})
}

func (g *GitHub) checkJWT(r *http.Request) bool {
	parts := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
	if len(parts) != 3 {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(&g.key.PublicKey, crypto.SHA256, sum[:], sig) != nil {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var cl struct {
		Iss string `json:"iss"`
		Exp int64  `json:"exp"`
		Iat int64  `json:"iat"`
	}
	if json.Unmarshal(raw, &cl) != nil {
		return false
	}
	return cl.Iss == strconv.FormatInt(g.AppID, 10) && cl.Exp > g.current().Unix() && cl.Exp-cl.Iat <= 600
}

func (g *GitHub) serveApp(w http.ResponseWriter, r *http.Request, path string) {
	switch {
	case r.Method == http.MethodGet && path == "/app":
		g.json(w, r, map[string]any{"id": g.AppID, "slug": g.Slug, "name": cmp.Or(g.Name, "OakAssistant test"), "permissions": g.Permissions})
	case r.Method == http.MethodGet && path == "/app/installations":
		items := make([]any, 0, len(g.inst))
		for _, in := range g.inst {
			items = append(items, map[string]any{"id": in.id, "account": map[string]string{"login": in.account}})
		}
		g.paginate(w, r, items)
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/app/installations/") && strings.HasSuffix(path, "/access_tokens"):
		g.mint(w, r, path)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/app/installations/"):
		id, _ := strconv.ParseInt(strings.TrimPrefix(path, "/app/installations/"), 10, 64)
		for _, in := range g.inst {
			if in.id == id {
				g.json(w, r, map[string]any{"id": in.id, "account": map[string]string{"login": in.account},
					"permissions": in.granted(g.Permissions)})
				return
			}
		}
		g.fail(w, http.StatusNotFound, "Not Found")
	default:
		g.fail(w, http.StatusNotFound, "Not Found")
	}
}

func (g *GitHub) mint(w http.ResponseWriter, r *http.Request, path string) {
	id, _ := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(path, "/app/installations/"), "/access_tokens"), 10, 64)
	var in *ghInstall
	for _, x := range g.inst {
		if x.id == id {
			in = x
		}
	}
	if in == nil {
		g.fail(w, http.StatusNotFound, "Not Found")
		return
	}
	var body struct {
		Repositories []string          `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		g.fail(w, http.StatusBadRequest, "Problems parsing JSON")
		return
	}
	g.tokReqs = append(g.tokReqs, TokenRequest{Installation: id, Repositories: body.Repositories, Permissions: maps.Clone(body.Permissions)})
	if g.clock != nil && len(g.tokReqs) > maxRecorded {
		g.tokReqs = slices.Clone(g.tokReqs[len(g.tokReqs)-maxRecorded/2:])
	}
	granted := in.granted(g.Permissions)
	for p, lvl := range body.Permissions {
		if !covers(granted[p], lvl) {
			g.fail(w, http.StatusUnprocessableEntity, "The permissions requested are not granted to this installation.")
			return
		}
	}
	var repos []string
	for _, name := range body.Repositories {
		full := strings.ToLower(in.account + "/" + name)
		if _, ok := g.repos[full]; !ok || (in.repos != nil && !slices.Contains(in.repos, full)) {
			g.fail(w, http.StatusUnprocessableEntity, "There is at least one repository that does not exist or is not accessible to the parent installation.")
			return
		}
		repos = append(repos, full)
	}
	g.next++
	tok := fmt.Sprintf("ghs_fake%d", g.next)
	perms := maps.Clone(body.Permissions)
	if perms == nil {
		perms = maps.Clone(granted)
	}
	perms["metadata"] = "read"
	now := g.current()
	exp := now.Add(g.TokenTTL)
	for k, t := range g.tokens {
		if !now.Before(t.expires) {
			delete(g.tokens, k)
		}
	}
	g.tokens[tok] = &tokenGrant{inst: in, repos: repos, perms: perms, expires: exp}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"token": tok, "expires_at": exp.UTC().Format(time.RFC3339)})
}

func covers(have, want string) bool {
	rank := map[string]int{"read": 1, "write": 2, "admin": 3}
	return rank[have] >= rank[want] && rank[want] > 0
}

// TokenCan reports whether an unexpired installation token reaches
// repository full with at least level of perm, as GitHub decides it for
// git over HTTP.
func (g *GitHub) TokenCan(token, full, perm, level string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	grant, ok := g.tokens[token]
	if !ok || !g.current().Before(grant.expires) {
		return false
	}
	r, ok := g.repos[strings.ToLower(full)]
	return ok && grant.canSee(r) && covers(grant.perms[perm], level)
}

// canSee reports whether the token reaches the repository.
func (gr *tokenGrant) canSee(r *ghRepo) bool {
	full := strings.ToLower(r.owner + "/" + r.name)
	if !strings.EqualFold(r.owner, gr.inst.account) {
		return false
	}
	if gr.inst.repos != nil && !slices.Contains(gr.inst.repos, full) {
		return false
	}
	return gr.repos == nil || slices.Contains(gr.repos, full)
}

func (g *GitHub) installationRepos(c *ghCtx) {
	var items []any
	for _, key := range slices.Sorted(maps.Keys(g.repos)) {
		r := g.repos[key]
		if c.grant.canSee(r) {
			items = append(items, map[string]any{"name": r.name, "private": r.private, "owner": map[string]string{"login": r.owner}})
		}
	}
	page, link := g.slice(c.r, items)
	if link != "" {
		c.w.Header().Set("Link", link)
	}
	g.json(c.w, c.r, map[string]any{"total_count": len(items), "repositories": page})
}

// need checks the token's permission; it writes the 403 itself.
func (g *GitHub) need(c *ghCtx, perm, level string) bool {
	if covers(c.grant.perms[perm], level) {
		return true
	}
	g.fail(c.w, http.StatusForbidden, "Resource not accessible by integration")
	return false
}

// needSubject is need for routes shared by issues and pull requests,
// which GitHub accepts with either permission.
func (g *GitHub) needSubject(c *ghCtx, r *ghRepo, n int, level string) bool {
	if _, isPull := r.pulls[n]; isPull && covers(c.grant.perms["pull_requests"], level) {
		return true
	}
	return g.need(c, "issues", level)
}

func (g *GitHub) serveRepo(c *ghCtx) {
	rest, ok := strings.CutPrefix(c.path, "/repos/")
	if !ok {
		g.fail(c.w, http.StatusNotFound, "Not Found")
		return
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 {
		g.fail(c.w, http.StatusNotFound, "Not Found")
		return
	}
	r, ok := g.repos[strings.ToLower(parts[0]+"/"+parts[1])]
	if !ok || !c.grant.canSee(r) {
		g.fail(c.w, http.StatusNotFound, "Not Found")
		return
	}
	p := parts[2:]
	m := c.r.Method
	num := func(i int) int {
		if i >= len(p) {
			return 0
		}
		n, _ := strconv.Atoi(p[i])
		return n
	}
	switch {
	case len(p) == 0 && m == http.MethodGet:
		if g.need(c, "metadata", "read") {
			g.json(c.w, c.r, map[string]any{"full_name": r.owner + "/" + r.name, "private": r.private,
				"default_branch": cmp.Or(r.defaultBranch, "main")})
		}
	case len(p) >= 2 && p[0] == "branches" && m == http.MethodGet:
		if !g.need(c, "contents", "read") {
			return
		}
		name := strings.Join(p[1:], "/")
		sha, ok := r.branches[name]
		if !ok {
			g.fail(c.w, http.StatusNotFound, "Branch not found")
			return
		}
		g.json(c.w, c.r, map[string]any{"name": name, "commit": map[string]string{"sha": sha}})
	case len(p) == 1 && p[0] == "issues" && r.noIssues && (m == http.MethodGet || m == http.MethodPost):
		g.fail(c.w, http.StatusGone, "Issues are disabled for this repo")
	case len(p) == 1 && p[0] == "issues" && m == http.MethodGet:
		if g.need(c, "issues", "read") {
			g.listIssues(c, r)
		}
	case len(p) == 1 && p[0] == "issues" && m == http.MethodPost:
		g.createIssue(c, r)
	case len(p) == 2 && p[0] == "issues" && p[1] == "events" && m == http.MethodGet:
		if g.need(c, "issues", "read") {
			g.listLabelEvents(c, r)
		}
	case len(p) == 3 && p[0] == "issues" && p[2] == "events" && num(1) > 0 && m == http.MethodGet:
		if g.need(c, "issues", "read") {
			g.issueLabelEvents(c, r, num(1))
		}
	case len(p) == 2 && p[0] == "issues" && p[1] == "comments" && m == http.MethodGet:
		if g.need(c, "issues", "read") {
			g.listComments(c, r, 0)
		}
	case len(p) == 3 && p[0] == "issues" && p[1] == "comments" && m == http.MethodPatch:
		g.editComment(c, r, int64(num(2)))
	case len(p) == 4 && p[0] == "issues" && p[1] == "comments" && p[3] == "reactions" && m == http.MethodPost:
		g.react(c, r, "comment-"+p[2], 0)
	case len(p) == 4 && p[0] == "issues" && p[1] == "comments" && p[3] == "reactions" && m == http.MethodGet:
		g.listReactions(c, r, int64(num(2)))
	case len(p) == 4 && p[0] == "pulls" && p[1] == "comments" && p[3] == "reactions" && m == http.MethodPost:
		g.reactInline(c, r, int64(num(2)))
	case len(p) == 3 && p[0] == "pulls" && p[2] == "comments" && m == http.MethodGet:
		g.listReviewComments(c, r, num(1))
	case len(p) == 5 && p[0] == "pulls" && p[2] == "comments" && p[4] == "replies" && m == http.MethodPost:
		g.replyReviewComment(c, r, num(1), int64(num(3)))
	case len(p) == 1 && p[0] == "pulls" && m == http.MethodPost:
		g.createPull(c, r)
	case len(p) == 3 && p[0] == "pulls" && p[2] == "requested_reviewers" && m == http.MethodPost:
		g.requestReviewers(c, r, num(1))
	case len(p) >= 2 && p[0] == "git":
		g.serveGit(c, r, p[1:])
	case len(p) == 2 && p[0] == "issues" && m == http.MethodGet:
		if is := r.issues[num(1)]; is == nil {
			g.fail(c.w, http.StatusNotFound, "Not Found")
		} else if g.needSubject(c, r, is.Number, "read") {
			g.json(c.w, c.r, g.issueJSON(r, is))
		}
	case len(p) == 2 && p[0] == "issues" && m == http.MethodPatch:
		g.patchIssue(c, r, num(1))
	case len(p) == 3 && p[0] == "issues" && p[2] == "comments":
		g.issueComments(c, r, num(1))
	case len(p) == 3 && p[0] == "issues" && p[2] == "labels" && m == http.MethodPost:
		g.addLabels(c, r, num(1))
	case len(p) == 4 && p[0] == "issues" && p[2] == "labels" && m == http.MethodDelete:
		g.removeLabel(c, r, num(1), p[3])
	case len(p) == 3 && p[0] == "issues" && p[2] == "reactions" && m == http.MethodPost:
		g.react(c, r, "issue-"+p[1], num(1))
	case len(p) == 1 && p[0] == "pulls" && m == http.MethodGet:
		if g.need(c, "pull_requests", "read") {
			g.listPulls(c, r)
		}
	case len(p) == 2 && p[0] == "pulls" && m == http.MethodGet:
		if pr := r.pulls[num(1)]; pr == nil {
			g.fail(c.w, http.StatusNotFound, "Not Found")
		} else if g.need(c, "pull_requests", "read") {
			g.json(c.w, c.r, g.pullJSON(r, pr))
		}
	case len(p) == 3 && p[0] == "pulls" && p[2] == "files" && m == http.MethodGet:
		if r.pulls[num(1)] == nil {
			g.fail(c.w, http.StatusNotFound, "Not Found")
		} else if g.need(c, "pull_requests", "read") {
			items := []any{}
			for _, f := range r.files[num(1)] {
				items = append(items, f)
			}
			g.paginate(c.w, c.r, items)
		}
	case len(p) == 3 && p[0] == "pulls" && p[2] == "reviews":
		g.reviews(c, r, num(1))
	case len(p) == 3 && p[0] == "pulls" && p[2] == "requested_reviewers" && m == http.MethodDelete:
		g.removeReviewRequest(c, r, num(1))
	case len(p) == 1 && p[0] == "labels" && m == http.MethodGet:
		if g.need(c, "issues", "read") {
			items := []any{}
			for _, l := range r.labels {
				items = append(items, labelJSON(l))
			}
			g.paginate(c.w, c.r, items)
		}
	case len(p) == 1 && p[0] == "assignees" && m == http.MethodGet:
		if g.need(c, "issues", "read") {
			items := []any{}
			for _, l := range slices.Sorted(maps.Keys(r.collabs)) {
				items = append(items, map[string]string{"login": l, "type": "User"})
			}
			g.paginate(c.w, c.r, items)
		}
	case len(p) == 3 && p[0] == "collaborators" && p[2] == "permission" && m == http.MethodGet:
		if !g.need(c, "metadata", "read") {
			return
		}
		role, ok := r.collabs[strings.ToLower(p[1])]
		if !ok {
			g.fail(c.w, http.StatusNotFound, "Not Found")
			return
		}
		legacy := map[string]string{"admin": "admin", "maintain": "write", "write": "write", "triage": "read", "read": "read"}[role]
		g.json(c.w, c.r, map[string]string{"permission": legacy, "role_name": role})
	case len(p) >= 2 && p[0] == "contents" && m == http.MethodGet:
		if !g.need(c, "contents", "read") {
			return
		}
		content, ok := r.contents[strings.Join(p[1:], "/")]
		if !ok {
			g.fail(c.w, http.StatusNotFound, "Not Found")
			return
		}
		c.w.Header().Set("Content-Type", "application/vnd.github.raw")
		_, _ = c.w.Write([]byte(content))
	default:
		g.fail(c.w, http.StatusNotFound, "Not Found")
	}
}

func (g *GitHub) issueJSON(r *ghRepo, is *GHIssue) map[string]any {
	labels := []map[string]string{}
	for _, l := range is.Labels {
		labels = append(labels, map[string]string{"name": l})
	}
	kind := "issues"
	out := map[string]any{"number": is.Number, "title": is.Title, "body": is.Body, "state": is.State,
		"user": map[string]string{"login": is.User, "type": "User"}, "labels": labels, "assignees": loginsJSON(is.Assignees),
		"created_at": is.CreatedAt, "updated_at": is.UpdatedAt, "type": nil, "state_reason": nil, "closed_at": timeJSON(is.ClosedAt)}
	if is.StateReason != "" {
		out["state_reason"] = is.StateReason
	}
	if is.Type != "" {
		out["type"] = map[string]any{"name": is.Type}
	}
	if _, ok := r.pulls[is.Number]; ok {
		kind = "pull"
		out["pull_request"] = map[string]string{"url": "x"}
	}
	out["html_url"] = fmt.Sprintf("https://github.test/%s/%s/%s/%d", r.owner, r.name, kind, is.Number)
	return out
}

func (g *GitHub) pullJSON(r *ghRepo, p *GHPull) map[string]any {
	base := map[string]any{"ref": cmp.Or(p.BaseRef, "main"), "sha": p.BaseSHA, "repo": map[string]string{"full_name": r.owner + "/" + r.name}}
	headRepo := r.owner + "/" + r.name
	if p.Fork {
		headRepo = "someone/" + r.name
	}
	var merged any
	if p.Merged {
		merged = cmp.Or(p.ClosedAt, p.UpdatedAt)
	}
	labels := []map[string]string{}
	for _, l := range r.issues[p.Number].Labels {
		labels = append(labels, map[string]string{"name": l})
	}
	return map[string]any{"number": p.Number, "title": p.Title, "state": p.State, "draft": p.Draft, "merged_at": merged,
		"body": p.Body, "user": map[string]string{"login": p.User, "type": userType(p.User)}, "labels": labels,
		"head": map[string]any{"ref": cmp.Or(p.HeadRef, "feature"), "sha": p.HeadSHA, "repo": map[string]string{"full_name": headRepo}},
		"base": base, "requested_reviewers": loginsJSON(p.Reviewers), "assignees": loginsJSON(r.issues[p.Number].Assignees),
		"html_url":   fmt.Sprintf("https://github.test/%s/%s/pull/%d", r.owner, r.name, p.Number),
		"created_at": p.CreatedAt, "updated_at": p.UpdatedAt, "closed_at": timeJSON(p.ClosedAt)}
}

func loginsJSON(logins []string) []map[string]string {
	out := []map[string]string{}
	for _, l := range logins {
		out = append(out, map[string]string{"login": l})
	}
	return out
}

// timeJSON encodes an unset time as null, as GitHub does.
func timeJSON(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func (g *GitHub) commentJSON(r *ghRepo, c *GHComment) map[string]any {
	kind := "issues"
	if _, ok := r.pulls[c.Number]; ok {
		kind = "pull"
	}
	return map[string]any{"id": c.ID, "body": c.Body, "user": map[string]string{"login": c.User, "type": userType(c.User)},
		"html_url":   fmt.Sprintf("https://github.test/%s/%s/%s/%d#issuecomment-%d", r.owner, r.name, kind, c.Number, c.ID),
		"issue_url":  fmt.Sprintf("https://api.github.test/repos/%s/%s/issues/%d", r.owner, r.name, c.Number),
		"created_at": c.CreatedAt, "updated_at": c.UpdatedAt,
		"reactions": map[string]int{"total_count": c.Up + c.Down, "+1": c.Up, "-1": c.Down}}
}

func userType(login string) string {
	if strings.HasSuffix(login, "[bot]") {
		return "Bot"
	}
	return "User"
}

func since(r *http.Request) time.Time {
	t, _ := time.Parse(time.RFC3339, r.URL.Query().Get("since"))
	return t
}

// listIssues honours since, state (GitHub's default is open) and
// sort=created&direction=desc; anything else lists by updated_at
// ascending, which is what polling asks for.
func (g *GitHub) listIssues(c *ghCtx, r *ghRepo) {
	q := c.r.URL.Query()
	s := since(c.r)
	state := cmp.Or(q.Get("state"), "open")
	all := slices.Collect(maps.Values(r.issues))
	if creator := q.Get("creator"); creator != "" {
		all = slices.DeleteFunc(all, func(is *GHIssue) bool { return !strings.EqualFold(is.User, creator) })
	}
	if q.Get("sort") == "created" && q.Get("direction") == "desc" {
		slices.SortFunc(all, func(a, b *GHIssue) int { return b.CreatedAt.Compare(a.CreatedAt) })
	} else {
		slices.SortFunc(all, func(a, b *GHIssue) int { return a.UpdatedAt.Compare(b.UpdatedAt) })
	}
	items := []any{}
	for _, is := range all {
		if !is.UpdatedAt.Before(s) && (state == "all" || state == is.State) {
			items = append(items, g.issueJSON(r, is))
		}
	}
	g.paginate(c.w, c.r, items)
}

// DisableIssues turns issues off in full ("owner/name"): listing and
// creating answer 410, as GitHub does.
func (g *GitHub) DisableIssues(full string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.repo(full).noIssues = true
}

// createIssue opens an issue as the App. Unknown labels are created, as
// GitHub does for a token that can push.
func (g *GitHub) createIssue(c *ghCtx, r *ghRepo) {
	if !g.need(c, "issues", "write") {
		return
	}
	var body struct {
		Title  string   `json:"title"`
		Body   string   `json:"body"`
		Labels []string `json:"labels"`
	}
	_ = json.NewDecoder(c.r.Body).Decode(&body)
	if strings.TrimSpace(body.Title) == "" {
		g.fail(c.w, http.StatusUnprocessableEntity, "Validation Failed")
		return
	}
	r.number++
	now := g.tick()
	is := &GHIssue{Number: r.number, Title: body.Title, Body: body.Body, State: "open", User: g.bot(),
		Labels: append([]string{}, body.Labels...), CreatedAt: now, UpdatedAt: now}
	r.issues[is.Number] = is
	g.created(c, g.issueJSON(r, is))
}

// bot is the login the App acts as.
func (g *GitHub) bot() string { return g.Slug + "[bot]" }

// listLabelEvents serves the repository's issue events, newest first. The
// fake only knows label changes; like GitHub it lists those on pull
// requests too, with the pull_request object on their issue.
func (g *GitHub) listLabelEvents(c *ghCtx, r *ghRepo) {
	items := []any{}
	for _, ev := range slices.Backward(r.labelEvents) {
		kind := "unlabeled"
		if ev.added {
			kind = "labeled"
		}
		var issue any
		if is := r.issues[ev.number]; is != nil {
			issue = g.issueJSON(r, is)
		}
		items = append(items, map[string]any{"id": ev.id, "event": kind,
			"actor": map[string]string{"login": ev.actor, "type": userType(ev.actor)},
			"label": map[string]string{"name": ev.label, "color": "ededed"}, "issue": issue, "created_at": ev.at})
	}
	g.paginate(c.w, c.r, items)
}

// issueLabelEvents serves one issue's label events, oldest first. Like
// GitHub's, they carry no issue object, and a pull request's are served
// too.
func (g *GitHub) issueLabelEvents(c *ghCtx, r *ghRepo, n int) {
	if r.issues[n] == nil {
		g.fail(c.w, http.StatusNotFound, "Not Found")
		return
	}
	items := []any{}
	for _, ev := range r.labelEvents {
		if ev.number != n {
			continue
		}
		kind := "unlabeled"
		if ev.added {
			kind = "labeled"
		}
		items = append(items, map[string]any{"id": ev.id, "event": kind,
			"actor": map[string]string{"login": ev.actor, "type": userType(ev.actor)},
			"label": map[string]string{"name": ev.label, "color": "ededed"}, "created_at": ev.at})
	}
	g.paginate(c.w, c.r, items)
}

// searchIssues answers the issue search the github package sends: one
// repo: qualifier, is:issue or is:pr, and words joined with OR, matched
// case-insensitively in titles and bodies. Results rank by the number of
// distinct words matched, newest first among equals. Other qualifiers are
// ignored, and a search without a repository the token reaches is a 422,
// as GitHub answers it.
func (g *GitHub) searchIssues(c *ghCtx) {
	if !g.need(c, "issues", "read") {
		return
	}
	var (
		full  string
		kind  string
		words []string
	)
	for f := range strings.FieldsSeq(c.r.URL.Query().Get("q")) {
		key, val, ok := strings.Cut(f, ":")
		switch {
		case ok && key == "repo":
			full = strings.ToLower(val)
		case ok && key == "is":
			kind = val
		case ok, f == "OR":
		default:
			words = append(words, strings.ToLower(f))
		}
	}
	r, ok := g.repos[full]
	if !ok || !c.grant.canSee(r) {
		g.fail(c.w, http.StatusUnprocessableEntity, "The listed users and repositories cannot be searched either because the resources do not exist or you do not have permission to view them.")
		return
	}
	type hit struct {
		is    *GHIssue
		score int
	}
	var hits []hit
	for _, is := range r.issues {
		if _, isPull := r.pulls[is.Number]; (isPull && kind == "issue") || (!isPull && kind == "pr") {
			continue
		}
		text := strings.ToLower(is.Title + "\n" + is.Body)
		score := 0
		for _, w := range slices.Compact(slices.Sorted(slices.Values(words))) {
			if strings.Contains(text, w) {
				score++
			}
		}
		if score > 0 {
			hits = append(hits, hit{is, score})
		}
	}
	slices.SortFunc(hits, func(a, b hit) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return cmp.Or(b.is.CreatedAt.Compare(a.is.CreatedAt), b.is.Number-a.is.Number)
	})
	items := []any{}
	for _, h := range hits {
		items = append(items, g.issueJSON(r, h.is))
	}
	page, _ := g.slice(c.r, items)
	g.json(c.w, c.r, map[string]any{"total_count": len(items), "incomplete_results": false, "items": page})
}

// listPulls honours state, sort=updated and the head (owner:branch) and
// base filters.
func (g *GitHub) listPulls(c *ghCtx, r *ghRepo) {
	q := c.r.URL.Query()
	all := slices.Collect(maps.Values(r.pulls))
	if q.Get("sort") == "updated" {
		slices.SortFunc(all, func(a, b *GHPull) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	} else {
		slices.SortFunc(all, func(a, b *GHPull) int { return b.CreatedAt.Compare(a.CreatedAt) })
	}
	items := []any{}
	headOwner, headRef, _ := strings.Cut(q.Get("head"), ":")
	for _, p := range all {
		if q.Get("state") != "all" && cmp.Or(q.Get("state"), "open") != p.State {
			continue
		}
		if q.Get("head") != "" && (p.Fork || !strings.EqualFold(headOwner, r.owner) || cmp.Or(p.HeadRef, "feature") != headRef) {
			continue
		}
		if q.Get("base") != "" && cmp.Or(p.BaseRef, "main") != q.Get("base") {
			continue
		}
		items = append(items, g.pullJSON(r, p))
	}
	g.paginate(c.w, c.r, items)
}

func (g *GitHub) listComments(c *ghCtx, r *ghRepo, n int) {
	s := since(c.r)
	all := slices.Clone(r.comments)
	slices.SortStableFunc(all, func(a, b *GHComment) int { return a.UpdatedAt.Compare(b.UpdatedAt) })
	items := []any{}
	for _, x := range all {
		if (n == 0 || x.Number == n) && !x.UpdatedAt.Before(s) {
			items = append(items, g.commentJSON(r, x))
		}
	}
	g.paginate(c.w, c.r, items)
}

func (g *GitHub) issueComments(c *ghCtx, r *ghRepo, n int) {
	if r.issues[n] == nil {
		g.fail(c.w, http.StatusNotFound, "Not Found")
		return
	}
	if c.r.Method == http.MethodGet {
		if g.needSubject(c, r, n, "read") {
			g.listComments(c, r, n)
		}
		return
	}
	if c.r.Method != http.MethodPost || !g.needSubject(c, r, n, "write") {
		if c.r.Method != http.MethodPost {
			g.fail(c.w, http.StatusNotFound, "Not Found")
		}
		return
	}
	var body struct {
		Body string `json:"body"`
	}
	_ = json.NewDecoder(c.r.Body).Decode(&body)
	cm := g.addComment(r, n, g.Slug+"[bot]", body.Body)
	c.w.Header().Set("Content-Type", "application/json")
	c.w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(c.w).Encode(g.commentJSON(r, cm))
}

func (g *GitHub) editComment(c *ghCtx, r *ghRepo, id int64) {
	for _, x := range r.comments {
		if x.ID != id {
			continue
		}
		if !g.needSubject(c, r, x.Number, "write") {
			return
		}
		var body struct {
			Body string `json:"body"`
		}
		_ = json.NewDecoder(c.r.Body).Decode(&body)
		x.Body = body.Body
		x.UpdatedAt = g.tick()
		g.json(c.w, c.r, g.commentJSON(r, x))
		return
	}
	g.fail(c.w, http.StatusNotFound, "Not Found")
}

func (g *GitHub) patchIssue(c *ghCtx, r *ghRepo, n int) {
	is := r.issues[n]
	if is == nil {
		g.fail(c.w, http.StatusNotFound, "Not Found")
		return
	}
	if !g.needSubject(c, r, n, "write") {
		return
	}
	var body struct {
		Assignees *[]string `json:"assignees"`
		Type      *string   `json:"type"`
	}
	_ = json.NewDecoder(c.r.Body).Decode(&body)
	if body.Type != nil {
		i := slices.IndexFunc(r.issueTypes, func(t string) bool { return strings.EqualFold(t, *body.Type) })
		if i < 0 {
			g.fail(c.w, http.StatusUnprocessableEntity, "Validation Failed")
			return
		}
		is.Type = r.issueTypes[i]
	}
	if body.Assignees != nil {
		is.Assignees = *body.Assignees
	}
	is.UpdatedAt = g.tick()
	g.json(c.w, c.r, g.issueJSON(r, is))
}

func (g *GitHub) addLabels(c *ghCtx, r *ghRepo, n int) {
	is := r.issues[n]
	if is == nil {
		g.fail(c.w, http.StatusNotFound, "Not Found")
		return
	}
	if !g.needSubject(c, r, n, "write") {
		return
	}
	var body struct {
		Labels []string `json:"labels"`
	}
	_ = json.NewDecoder(c.r.Body).Decode(&body)
	changed := false
	for _, l := range body.Labels {
		changed = g.changeLabel(r, is, g.bot(), l, true) || changed
	}
	if !changed {
		is.UpdatedAt = g.tick()
	}
	g.json(c.w, c.r, []any{})
}

// removeReviewRequest answers 200 with the pull request, also for a login
// that was not requested, as GitHub does.
func (g *GitHub) removeReviewRequest(c *ghCtx, r *ghRepo, n int) {
	pr := r.pulls[n]
	if pr == nil {
		g.fail(c.w, http.StatusNotFound, "Not Found")
		return
	}
	if !g.need(c, "pull_requests", "write") {
		return
	}
	var body struct {
		Reviewers []string `json:"reviewers"`
	}
	_ = json.NewDecoder(c.r.Body).Decode(&body)
	kept := slices.DeleteFunc(slices.Clone(pr.Reviewers), func(l string) bool {
		return slices.ContainsFunc(body.Reviewers, func(x string) bool { return strings.EqualFold(x, l) })
	})
	if len(kept) != len(pr.Reviewers) {
		pr.Reviewers = kept
		pr.UpdatedAt = g.tick()
	}
	g.json(c.w, c.r, g.pullJSON(r, pr))
}

func (g *GitHub) removeLabel(c *ghCtx, r *ghRepo, n int, label string) {
	is := r.issues[n]
	if is == nil {
		g.fail(c.w, http.StatusNotFound, "Not Found")
		return
	}
	if !g.needSubject(c, r, n, "write") {
		return
	}
	if !g.changeLabel(r, is, g.bot(), label, false) {
		g.fail(c.w, http.StatusNotFound, "Label does not exist")
		return
	}
	g.json(c.w, c.r, []any{})
}

func (g *GitHub) react(c *ghCtx, r *ghRepo, target string, n int) {
	if n == 0 {
		id, _ := strconv.ParseInt(strings.TrimPrefix(target, "comment-"), 10, 64)
		for _, x := range r.comments {
			if x.ID == id {
				n = x.Number
			}
		}
	}
	if r.issues[n] == nil {
		g.fail(c.w, http.StatusNotFound, "Not Found")
		return
	}
	if !g.needSubject(c, r, n, "write") {
		return
	}
	var body struct {
		Content string `json:"content"`
	}
	_ = json.NewDecoder(c.r.Body).Decode(&body)
	r.reactions = append(r.reactions, target+":"+body.Content)
	if strings.HasPrefix(target, "comment-") {
		g.addUserReaction(r, target, g.bot(), body.Content, g.current())
	}
	c.w.WriteHeader(http.StatusCreated)
}

func (g *GitHub) reviews(c *ghCtx, r *ghRepo, n int) {
	if r.pulls[n] == nil {
		g.fail(c.w, http.StatusNotFound, "Not Found")
		return
	}
	if c.r.Method == http.MethodGet {
		if !g.need(c, "pull_requests", "read") {
			return
		}
		items := []any{}
		for _, rv := range r.reviews[n] {
			items = append(items, map[string]any{"id": rv.ID, "user": map[string]string{"login": rv.User, "type": userType(rv.User)},
				"commit_id": rv.CommitID, "state": reviewState(rv.Event), "body": rv.Body, "submitted_at": rv.SubmittedAt,
				"html_url": fmt.Sprintf("https://github.test/%s/%s/pull/%d#review-%d", r.owner, r.name, n, rv.ID)})
		}
		g.paginate(c.w, c.r, items)
		return
	}
	if c.r.Method != http.MethodPost {
		g.fail(c.w, http.StatusNotFound, "Not Found")
		return
	}
	if !g.need(c, "pull_requests", "write") {
		return
	}
	var body struct {
		CommitID string            `json:"commit_id"`
		Body     string            `json:"body"`
		Event    string            `json:"event"`
		Comments []GHReviewComment `json:"comments"`
	}
	_ = json.NewDecoder(c.r.Body).Decode(&body)
	if body.Event != "COMMENT" && body.Event != "REQUEST_CHANGES" && body.Event != "APPROVE" {
		g.fail(c.w, http.StatusUnprocessableEntity, "Unprocessable Entity")
		return
	}
	ranges := slices.ContainsFunc(body.Comments, func(x GHReviewComment) bool { return x.StartLine > 0 })
	if (len(body.Comments) > 0 && g.RejectInline) || (ranges && g.RejectRanges) || !r.commentsOnDiff(n, body.Comments) {
		g.fail(c.w, http.StatusUnprocessableEntity, "Pull request review thread line must be part of the diff")
		return
	}
	g.next++
	rv := GHReview{ID: g.next, User: g.bot(), CommitID: body.CommitID, Event: body.Event, Body: body.Body, Comments: body.Comments,
		SubmittedAt: g.current()}
	r.reviews[n] = append(r.reviews[n], rv)
	// As on GitHub, a review's inline comments are review comments of the
	// pull request too.
	for _, x := range body.Comments {
		g.addReviewComment(r, GHPullComment{Number: n, User: rv.User, Body: x.Body, Path: x.Path, Line: x.Line,
			CommitID: rv.CommitID, ReviewID: rv.ID})
	}
	g.json(c.w, c.r, map[string]any{"id": rv.ID, "commit_id": rv.CommitID,
		"html_url": fmt.Sprintf("https://github.test/%s/%s/pull/%d#review-%d", r.owner, r.name, n, rv.ID)})
}

// commentsOnDiff checks review comments the way GitHub does: every line on
// the new side of the pull request's patches, a range inside one hunk. A
// pull request without SetFiles has nothing to check against and passes.
func (r *ghRepo) commentsOnDiff(n int, cs []GHReviewComment) bool {
	files, ok := r.files[n]
	if !ok {
		return true
	}
	lines := map[string]map[int]int{}
	for _, f := range files {
		forge.DiffLines(f.Patch, f.Filename, lines)
	}
	for _, x := range cs {
		if _, on := lines[x.Path][x.Line]; !on || x.Side != "RIGHT" {
			return false
		}
		if x.StartLine > 0 && (x.StartSide != "RIGHT" || !forge.RangeInHunk(lines, x.Path, x.StartLine, x.Line)) {
			return false
		}
	}
	return true
}

// slice cuts one page out of items and builds the Link header.
func (g *GitHub) slice(r *http.Request, items []any) (page []any, link string) {
	q := r.URL.Query()
	per, _ := strconv.Atoi(q.Get("per_page"))
	if per <= 0 {
		per = 30
	}
	if g.PageSize > 0 && per > g.PageSize {
		per = g.PageSize
	}
	pg, _ := strconv.Atoi(q.Get("page"))
	if pg < 1 {
		pg = 1
	}
	start := min((pg-1)*per, len(items))
	end := min(start+per, len(items))
	if end < len(items) {
		q.Set("page", strconv.Itoa(pg+1))
		link = fmt.Sprintf(`<http://%s%s?%s>; rel="next"`, r.Host, r.URL.Path, q.Encode())
	}
	return items[start:end], link
}

func (g *GitHub) paginate(w http.ResponseWriter, r *http.Request, items []any) {
	page, link := g.slice(r, items)
	if link != "" {
		w.Header().Set("Link", link)
	}
	g.json(w, r, page)
}

// json writes v with an ETag over the body and answers a matching
// If-None-Match with 304, as GitHub does for unchanged resources.
func (g *GitHub) json(w http.ResponseWriter, r *http.Request, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		g.fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	sum := sha256.Sum256(raw)
	etag := `"` + hex.EncodeToString(sum[:12]) + `"`
	w.Header().Set("ETag", etag)
	if r.Method == http.MethodGet && r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}
