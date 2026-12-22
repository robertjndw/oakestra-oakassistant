package forgetest

import (
	"cmp"
	"crypto/sha1" //nolint:gosec // object ids are hashed the way git does; nothing relies on SHA-1's strength
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

type ghTreeEntry struct {
	mode, sha string
}

type ghCommit struct {
	tree    string
	parents []string
	message string
}

type ghUserReaction struct {
	id            int64
	user, content string
	at            time.Time
}

// GHPullComment is an inline review comment of a pull request in the
// fake: one AddReviewComment seeded, one of a review the client posted,
// or a reply. InReplyTo is the thread's first comment for a reply.
type GHPullComment struct {
	ID        int64
	Number    int
	User      string
	Body      string
	Path      string
	Line      int
	DiffHunk  string
	InReplyTo int64
	CommitID  string
	ReviewID  int64
	CreatedAt time.Time
}

// GHCommit is a commit of the fake's Git Data API with its tree resolved:
// Files maps each path to its content and Modes to its mode.
type GHCommit struct {
	SHA     string
	Parents []string
	Message string
	Files   map[string]string
	Modes   map[string]string
}

// ---- test API ----

// SetInstallationPermissions sets what installation id has accepted, which
// its tokens are then limited to; until it is called an installation has
// the App's Permissions. It models an owner who has not yet accepted a
// permission the App gained.
func (g *GitHub) SetInstallationPermissions(id int64, perms map[string]string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, in := range g.inst {
		if in.id == id {
			in.perms = maps.Clone(perms)
			return
		}
	}
	panic(fmt.Sprintf("forgetest: no installation %d", id))
}

// AddReviewAs submits a review of pull request n as user with event
// COMMENT, REQUEST_CHANGES or APPROVE, on the pull request's head, and
// returns its id.
func (g *GitHub) AddReviewAs(full string, n int, user, event, body string) int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := g.repo(full)
	p := r.pulls[n]
	if p == nil {
		panic(fmt.Sprintf("forgetest: no pull request %d in %s", n, full))
	}
	g.next++
	r.reviews[n] = append(r.reviews[n], GHReview{ID: g.next, User: user, CommitID: p.HeadSHA, Event: event, Body: body, SubmittedAt: g.tick()})
	return g.next
}

// AddReviewComment adds an inline review comment on pull request n and
// returns its id; ID and CreatedAt are assigned and CommitID defaults to
// the pull request's head.
func (g *GitHub) AddReviewComment(full string, n int, c GHPullComment) int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := g.repo(full)
	p := r.pulls[n]
	if p == nil {
		panic(fmt.Sprintf("forgetest: no pull request %d in %s", n, full))
	}
	c.Number = n
	c.CommitID = cmp.Or(c.CommitID, p.HeadSHA)
	c.CreatedAt = g.tick()
	return g.addReviewComment(r, c).ID
}

// ReviewComments returns the inline review comments of pull request n,
// oldest first.
func (g *GitHub) ReviewComments(full string, n int) []GHPullComment {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []GHPullComment
	for _, c := range g.repo(full).reviewComments {
		if c.Number == n {
			out = append(out, *c)
		}
	}
	return out
}

// ReactAs adds user's reaction content ("+1", "eyes", ...) to
// conversation comment id.
func (g *GitHub) ReactAs(full string, commentID int64, user, content string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := g.repo(full)
	if !slices.ContainsFunc(r.comments, func(c *GHComment) bool { return c.ID == commentID }) {
		panic(fmt.Sprintf("forgetest: no comment %d in %s", commentID, full))
	}
	g.addUserReaction(r, "comment-"+strconv.FormatInt(commentID, 10), user, content, g.tick())
}

// Branch returns the head of branch name.
func (g *GitHub) Branch(full, name string) (string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	sha, ok := g.repo(full).branches[name]
	return sha, ok
}

// GitCommit returns commit sha with its files, for a commit made through
// the Git Data API or a seeded branch head.
func (g *GitHub) GitCommit(full, sha string) (GHCommit, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := g.repo(full)
	c, ok := g.commitOf(r, sha)
	if !ok {
		return GHCommit{}, false
	}
	out := GHCommit{SHA: sha, Parents: slices.Clone(c.parents), Message: c.message, Files: map[string]string{}, Modes: map[string]string{}}
	for path, e := range r.trees[c.tree] {
		out.Files[path] = string(r.blobs[e.sha])
		out.Modes[path] = e.mode
	}
	return out, true
}

// ---- helpers ----

func (g *GitHub) addReviewComment(r *ghRepo, c GHPullComment) *GHPullComment {
	g.nextSub++
	c.ID = g.nextSub
	if c.CreatedAt.IsZero() {
		c.CreatedAt = g.current()
	}
	r.reviewComments = append(r.reviewComments, &c)
	return &c
}

func (g *GitHub) addUserReaction(r *ghRepo, target, user, content string, at time.Time) {
	g.nextSub++
	r.userReactions[target] = append(r.userReactions[target], ghUserReaction{id: g.nextSub, user: user, content: content, at: at})
}

// objectID hashes an object the way git names it.
func objectID(kind string, data []byte) string {
	h := sha1.New() //nolint:gosec // see the import
	fmt.Fprintf(h, "%s %d\x00", kind, len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

func (r *ghRepo) putBlob(data []byte) string {
	sha := objectID("blob", data)
	r.blobs[sha] = slices.Clone(data)
	return sha
}

func (r *ghRepo) putTree(t map[string]ghTreeEntry) string {
	var b strings.Builder
	for _, p := range slices.Sorted(maps.Keys(t)) {
		fmt.Fprintf(&b, "%s %s\x00%s\n", t[p].mode, p, t[p].sha)
	}
	sha := objectID("tree", []byte(b.String()))
	r.trees[sha] = t
	return sha
}

// commitOf returns commit sha. A branch head that was seeded with
// SetBranch rather than made through the API becomes a root commit on the
// spot: the default branch's holds the files given to SetContent, any
// other an empty tree.
func (g *GitHub) commitOf(r *ghRepo, sha string) (*ghCommit, bool) {
	if c, ok := r.commits[sha]; ok {
		return c, true
	}
	def := cmp.Or(r.defaultBranch, "main")
	isHead := false
	for name, head := range r.branches {
		if head == sha {
			isHead = true
			if name == def {
				tree := map[string]ghTreeEntry{}
				for path, content := range r.contents {
					tree[path] = ghTreeEntry{mode: "100644", sha: r.putBlob([]byte(content))}
				}
				c := &ghCommit{tree: r.putTree(tree), message: "seeded"}
				r.commits[sha] = c
				return c, true
			}
		}
	}
	if !isHead {
		return nil, false
	}
	c := &ghCommit{tree: r.putTree(map[string]ghTreeEntry{}), message: "seeded"}
	r.commits[sha] = c
	return c, true
}

func (g *GitHub) isAncestor(r *ghRepo, anc, sha string) bool {
	seen := map[string]bool{}
	todo := []string{sha}
	for len(todo) > 0 {
		cur := todo[0]
		todo = todo[1:]
		if cur == anc {
			return true
		}
		if seen[cur] {
			continue
		}
		seen[cur] = true
		if c, ok := r.commits[cur]; ok {
			todo = append(todo, c.parents...)
		}
	}
	return false
}

// branchHook tells OnBranch about a branch the API is about to move and
// reports whether to go on; it has answered 500 when not.
func (g *GitHub) branchHook(c *ghCtx, r *ghRepo, name, sha string) bool {
	if g.OnBranch == nil {
		return true
	}
	if err := g.OnBranch(r.owner+"/"+r.name, name, sha); err != nil {
		g.fail(c.w, http.StatusInternalServerError, "The reference could not be updated")
		return false
	}
	return true
}

// moveBranch points name at sha and moves the open pull requests from it,
// as a push does.
func (g *GitHub) moveBranch(r *ghRepo, name, sha string) {
	r.branches[name] = sha
	for _, p := range r.pulls {
		if p.State == "open" && !p.Fork && cmp.Or(p.HeadRef, "feature") == name {
			p.HeadSHA = sha
			p.UpdatedAt = g.tick()
			r.issues[p.Number].UpdatedAt = p.UpdatedAt
		}
	}
}

func reviewState(event string) string {
	switch event {
	case "COMMENT":
		return "COMMENTED"
	case "REQUEST_CHANGES":
		return "CHANGES_REQUESTED"
	case "APPROVE":
		return "APPROVED"
	}
	return event
}

func (g *GitHub) created(c *ghCtx, v any) {
	c.w.Header().Set("Content-Type", "application/json")
	c.w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(c.w).Encode(v)
}

// ---- HTTP ----

// serveGit answers the Git Data API: GET git/commits/{sha}, POST
// git/blobs, git/trees (flat, with base_tree and sha null for deletions),
// git/commits and git/refs, and PATCH git/refs/heads/{branch} with
// GitHub's fast-forward check unless force is set.
func (g *GitHub) serveGit(c *ghCtx, r *ghRepo, p []string) {
	m := c.r.Method
	switch {
	case len(p) == 2 && p[0] == "commits" && m == http.MethodGet:
		if !g.need(c, "contents", "read") {
			return
		}
		cm, ok := g.commitOf(r, p[1])
		if !ok {
			g.fail(c.w, http.StatusNotFound, "Not Found")
			return
		}
		parents := []map[string]string{}
		for _, ps := range cm.parents {
			parents = append(parents, map[string]string{"sha": ps})
		}
		g.json(c.w, c.r, map[string]any{"sha": p[1], "tree": map[string]string{"sha": cm.tree}, "parents": parents, "message": cm.message})
	case len(p) == 1 && p[0] == "blobs" && m == http.MethodPost:
		if !g.need(c, "contents", "write") {
			return
		}
		var body struct {
			Content  string `json:"content"`
			Encoding string `json:"encoding"`
		}
		_ = json.NewDecoder(c.r.Body).Decode(&body)
		data := []byte(body.Content)
		if body.Encoding == "base64" {
			var err error
			if data, err = base64.StdEncoding.DecodeString(body.Content); err != nil {
				g.fail(c.w, http.StatusUnprocessableEntity, "Invalid base64")
				return
			}
		}
		g.created(c, map[string]string{"sha": r.putBlob(data)})
	case len(p) == 1 && p[0] == "trees" && m == http.MethodPost:
		if g.need(c, "contents", "write") {
			g.createTree(c, r)
		}
	case len(p) == 1 && p[0] == "commits" && m == http.MethodPost:
		if !g.need(c, "contents", "write") {
			return
		}
		var body struct {
			Message string   `json:"message"`
			Tree    string   `json:"tree"`
			Parents []string `json:"parents"`
		}
		_ = json.NewDecoder(c.r.Body).Decode(&body)
		if _, ok := r.trees[body.Tree]; !ok || body.Message == "" {
			g.fail(c.w, http.StatusUnprocessableEntity, "Tree SHA does not exist")
			return
		}
		for _, ps := range body.Parents {
			if _, ok := g.commitOf(r, ps); !ok {
				g.fail(c.w, http.StatusUnprocessableEntity, "Parent SHA does not exist")
				return
			}
		}
		g.nextSub++
		sha := objectID("commit", fmt.Appendf(nil, "tree %s\nparents %s\nn %d\n\n%s", body.Tree, strings.Join(body.Parents, " "), g.nextSub, body.Message))
		if g.OnCommit != nil {
			gc := GHCommit{Parents: slices.Clone(body.Parents), Message: body.Message, Files: map[string]string{}, Modes: map[string]string{}}
			for path, e := range r.trees[body.Tree] {
				gc.Files[path] = string(r.blobs[e.sha])
				gc.Modes[path] = e.mode
			}
			var err error
			if sha, err = g.OnCommit(r.owner+"/"+r.name, gc); err != nil {
				g.fail(c.w, http.StatusInternalServerError, "The commit could not be stored")
				return
			}
		}
		r.commits[sha] = &ghCommit{tree: body.Tree, parents: slices.Clone(body.Parents), message: body.Message}
		g.created(c, map[string]any{"sha": sha, "tree": map[string]string{"sha": body.Tree}})
	case len(p) == 1 && p[0] == "refs" && m == http.MethodPost:
		if !g.need(c, "contents", "write") {
			return
		}
		var body struct {
			Ref string `json:"ref"`
			SHA string `json:"sha"`
		}
		_ = json.NewDecoder(c.r.Body).Decode(&body)
		name, ok := strings.CutPrefix(body.Ref, "refs/heads/")
		if !ok || name == "" {
			g.fail(c.w, http.StatusUnprocessableEntity, "Reference name is not valid")
			return
		}
		if _, exists := r.branches[name]; exists {
			g.fail(c.w, http.StatusUnprocessableEntity, "Reference already exists")
			return
		}
		if _, ok := g.commitOf(r, body.SHA); !ok {
			g.fail(c.w, http.StatusUnprocessableEntity, "Object does not exist")
			return
		}
		if !g.branchHook(c, r, name, body.SHA) {
			return
		}
		g.moveBranch(r, name, body.SHA)
		g.created(c, map[string]any{"ref": body.Ref, "object": map[string]string{"sha": body.SHA, "type": "commit"}})
	case len(p) >= 3 && p[0] == "refs" && p[1] == "heads" && m == http.MethodPatch:
		if !g.need(c, "contents", "write") {
			return
		}
		name := strings.Join(p[2:], "/")
		cur, exists := r.branches[name]
		if !exists {
			g.fail(c.w, http.StatusUnprocessableEntity, "Reference does not exist")
			return
		}
		var body struct {
			SHA   string `json:"sha"`
			Force bool   `json:"force"`
		}
		_ = json.NewDecoder(c.r.Body).Decode(&body)
		if _, ok := g.commitOf(r, body.SHA); !ok {
			g.fail(c.w, http.StatusUnprocessableEntity, "Object does not exist")
			return
		}
		if !body.Force && !g.isAncestor(r, cur, body.SHA) {
			g.fail(c.w, http.StatusUnprocessableEntity, "Update is not a fast forward")
			return
		}
		if !g.branchHook(c, r, name, body.SHA) {
			return
		}
		g.moveBranch(r, name, body.SHA)
		g.json(c.w, c.r, map[string]any{"ref": "refs/heads/" + name, "object": map[string]string{"sha": body.SHA, "type": "commit"}})
	default:
		g.fail(c.w, http.StatusNotFound, "Not Found")
	}
}

func (g *GitHub) createTree(c *ghCtx, r *ghRepo) {
	var body struct {
		BaseTree string `json:"base_tree"`
		Tree     []struct {
			Path string  `json:"path"`
			Mode string  `json:"mode"`
			Type string  `json:"type"`
			SHA  *string `json:"sha"`
		} `json:"tree"`
	}
	_ = json.NewDecoder(c.r.Body).Decode(&body)
	t := map[string]ghTreeEntry{}
	if body.BaseTree != "" {
		base, ok := r.trees[body.BaseTree]
		if !ok {
			g.fail(c.w, http.StatusUnprocessableEntity, "base_tree is not a valid tree")
			return
		}
		t = maps.Clone(base)
	}
	for _, e := range body.Tree {
		if e.Type != "blob" || (e.Mode != "100644" && e.Mode != "100755") || e.Path == "" {
			g.fail(c.w, http.StatusUnprocessableEntity, "tree.mode or tree.type is not valid")
			return
		}
		if e.SHA == nil {
			if _, ok := t[e.Path]; !ok {
				g.fail(c.w, http.StatusUnprocessableEntity, "GitRPC::BadObjectState")
				return
			}
			delete(t, e.Path)
			continue
		}
		if _, ok := r.blobs[*e.SHA]; !ok {
			g.fail(c.w, http.StatusUnprocessableEntity, "tree.sha is not a valid blob")
			return
		}
		t[e.Path] = ghTreeEntry{mode: e.Mode, sha: *e.SHA}
	}
	g.created(c, map[string]string{"sha": r.putTree(t)})
}

func (g *GitHub) findComment(r *ghRepo, id int64) *GHComment {
	for _, x := range r.comments {
		if x.ID == id {
			return x
		}
	}
	return nil
}

func (g *GitHub) findReviewComment(r *ghRepo, id int64) *GHPullComment {
	for _, x := range r.reviewComments {
		if x.ID == id {
			return x
		}
	}
	return nil
}

// listReactions serves who reacted on conversation comment id.
func (g *GitHub) listReactions(c *ghCtx, r *ghRepo, id int64) {
	cm := g.findComment(r, id)
	if cm == nil {
		g.fail(c.w, http.StatusNotFound, "Not Found")
		return
	}
	if !g.needSubject(c, r, cm.Number, "read") {
		return
	}
	items := []any{}
	for _, x := range r.userReactions["comment-"+strconv.FormatInt(id, 10)] {
		items = append(items, map[string]any{"id": x.id, "content": x.content, "created_at": x.at,
			"user": map[string]string{"login": x.user, "type": userType(x.user)}})
	}
	g.paginate(c.w, c.r, items)
}

func (g *GitHub) reactInline(c *ghCtx, r *ghRepo, id int64) {
	if g.findReviewComment(r, id) == nil {
		g.fail(c.w, http.StatusNotFound, "Not Found")
		return
	}
	if !g.need(c, "pull_requests", "write") {
		return
	}
	var body struct {
		Content string `json:"content"`
	}
	_ = json.NewDecoder(c.r.Body).Decode(&body)
	target := "review-comment-" + strconv.FormatInt(id, 10)
	r.reactions = append(r.reactions, target+":"+body.Content)
	g.addUserReaction(r, target, g.bot(), body.Content, g.current())
	c.w.WriteHeader(http.StatusCreated)
}

func (g *GitHub) reviewCommentJSON(r *ghRepo, x *GHPullComment) map[string]any {
	out := map[string]any{"id": x.ID, "body": x.Body, "path": x.Path, "line": nil, "diff_hunk": x.DiffHunk,
		"commit_id": x.CommitID, "pull_request_review_id": x.ReviewID, "created_at": x.CreatedAt, "updated_at": x.CreatedAt,
		"user":     map[string]string{"login": x.User, "type": userType(x.User)},
		"html_url": fmt.Sprintf("https://github.test/%s/%s/pull/%d#discussion_r%d", r.owner, r.name, x.Number, x.ID)}
	if x.Line > 0 {
		out["line"] = x.Line
	}
	if x.InReplyTo != 0 {
		out["in_reply_to_id"] = x.InReplyTo
	}
	return out
}

// listReviewComments serves the inline comments of pull request n, oldest
// first, as GitHub does with sort=created&direction=asc.
func (g *GitHub) listReviewComments(c *ghCtx, r *ghRepo, n int) {
	if r.pulls[n] == nil {
		g.fail(c.w, http.StatusNotFound, "Not Found")
		return
	}
	if !g.need(c, "pull_requests", "read") {
		return
	}
	var all []*GHPullComment
	for _, x := range r.reviewComments {
		if x.Number == n {
			all = append(all, x)
		}
	}
	slices.SortStableFunc(all, func(a, b *GHPullComment) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	items := []any{}
	for _, x := range all {
		items = append(items, g.reviewCommentJSON(r, x))
	}
	g.paginate(c.w, c.r, items)
}

// replyReviewComment answers 422 to a reply to a reply: the client must
// name the thread's first comment.
func (g *GitHub) replyReviewComment(c *ghCtx, r *ghRepo, n int, id int64) {
	root := g.findReviewComment(r, id)
	if r.pulls[n] == nil || root == nil || root.Number != n {
		g.fail(c.w, http.StatusNotFound, "Not Found")
		return
	}
	if !g.need(c, "pull_requests", "write") {
		return
	}
	if root.InReplyTo != 0 {
		g.fail(c.w, http.StatusUnprocessableEntity, "in_reply_to must be the first comment of a thread")
		return
	}
	var body struct {
		Body string `json:"body"`
	}
	_ = json.NewDecoder(c.r.Body).Decode(&body)
	x := g.addReviewComment(r, GHPullComment{Number: n, User: g.bot(), Body: body.Body, Path: root.Path, Line: root.Line,
		DiffHunk: root.DiffHunk, InReplyTo: root.ID, CommitID: r.pulls[n].HeadSHA, CreatedAt: g.tick()})
	g.created(c, g.reviewCommentJSON(r, x))
}

// createPull opens a pull request as the App. head may carry an "owner:"
// prefix; both branches must exist, and a second open pull request for
// the same branches is a 422, as on GitHub.
func (g *GitHub) createPull(c *ghCtx, r *ghRepo) {
	if !g.need(c, "pull_requests", "write") {
		return
	}
	var body struct {
		Title string `json:"title"`
		Body  string `json:"body"`
		Head  string `json:"head"`
		Base  string `json:"base"`
		Draft bool   `json:"draft"`
	}
	_ = json.NewDecoder(c.r.Body).Decode(&body)
	head := body.Head
	if owner, ref, ok := strings.Cut(head, ":"); ok && strings.EqualFold(owner, r.owner) {
		head = ref
	}
	headSHA, okHead := r.branches[head]
	baseSHA, okBase := r.branches[body.Base]
	if body.Base == cmp.Or(r.defaultBranch, "main") {
		okBase = true
	}
	if !okHead || !okBase || body.Title == "" || head == body.Base {
		g.fail(c.w, http.StatusUnprocessableEntity, "Validation Failed")
		return
	}
	for _, p := range r.pulls {
		if p.State == "open" && !p.Fork && cmp.Or(p.HeadRef, "feature") == head && cmp.Or(p.BaseRef, "main") == body.Base {
			g.fail(c.w, http.StatusUnprocessableEntity, "A pull request already exists for "+r.owner+":"+head+".")
			return
		}
	}
	r.number++
	now := g.tick()
	p := &GHPull{Number: r.number, Title: body.Title, Body: body.Body, User: g.bot(), State: "open", HeadSHA: headSHA, BaseSHA: baseSHA,
		HeadRef: head, BaseRef: body.Base, Draft: body.Draft, CreatedAt: now, UpdatedAt: now}
	r.pulls[p.Number] = p
	r.issues[p.Number] = &GHIssue{Number: p.Number, Title: p.Title, Body: p.Body, State: "open", User: p.User, CreatedAt: now, UpdatedAt: now}
	g.created(c, g.pullJSON(r, p))
}

// requestReviewers refuses the whole request when one login is not a
// collaborator or is the author, as GitHub does.
func (g *GitHub) requestReviewers(c *ghCtx, r *ghRepo, n int) {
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
	for _, l := range body.Reviewers {
		if _, ok := r.collabs[strings.ToLower(l)]; !ok || strings.EqualFold(l, pr.User) {
			g.fail(c.w, http.StatusUnprocessableEntity, "Reviews may only be requested from collaborators. "+
				"One or more of the users or teams you specified is not a collaborator of the "+r.owner+"/"+r.name+" repository.")
			return
		}
	}
	changed := false
	for _, l := range body.Reviewers {
		if !slices.ContainsFunc(pr.Reviewers, func(x string) bool { return strings.EqualFold(x, l) }) {
			pr.Reviewers = append(pr.Reviewers, l)
			changed = true
		}
	}
	if changed {
		pr.UpdatedAt = g.tick()
		r.issues[n].UpdatedAt = pr.UpdatedAt
	}
	g.created(c, g.pullJSON(r, pr))
}
