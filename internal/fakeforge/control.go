package fakeforge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
)

func (s *Server) controlRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+FakePath+"/app", s.getApp)
	mux.HandleFunc("POST "+FakePath+"/issues", s.createIssue)
	mux.HandleFunc("GET "+FakePath+"/issues", s.listIssues)
	mux.HandleFunc(RecorderPath, s.record)
	mux.HandleFunc("GET "+FakePath+"/calls", s.listCalls)
	mux.HandleFunc("DELETE "+FakePath+"/calls", s.clearCalls)
	mux.HandleFunc("GET "+FakePath+"/issues/{n}", s.getSubject)
	mux.HandleFunc("POST "+FakePath+"/pulls", s.openPull)
	mux.HandleFunc("GET "+FakePath+"/pulls/{n}", s.getSubject)
	mux.HandleFunc("POST "+FakePath+"/pulls/{n}/commits", s.pushPull)
	mux.HandleFunc("POST "+FakePath+"/comments", s.addComment)
	mux.HandleFunc("POST "+FakePath+"/issues/{n}/assignees", s.assign)
	mux.HandleFunc("DELETE "+FakePath+"/issues/{n}/assignees", s.assign)
	mux.HandleFunc("POST "+FakePath+"/comments/{id}/reactions", s.react)
	mux.HandleFunc("POST "+FakePath+"/pulls/{n}/review-comments", s.addReviewComment)
	mux.HandleFunc("POST "+FakePath+"/pulls/{n}/reviews", s.addReview)
	mux.HandleFunc("POST "+FakePath+"/pulls/{n}/merge", s.closePull)
	mux.HandleFunc("POST "+FakePath+"/pulls/{n}/close", s.closePull)
	mux.HandleFunc("GET "+FakePath+"/files", s.getFile)
	mux.HandleFunc("POST "+FakePath+"/decisions", s.setDecisions)
	mux.HandleFunc("POST /settings/apps/new", s.registerApp)
	mux.HandleFunc("POST /organizations/{org}/settings/apps/new", s.registerApp)
	mux.HandleFunc(FakePath+"/", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteError(w, r, httpx.NotFound("no route %s %s", r.Method, r.URL.Path))
	})
}

type appJSON struct {
	AppID       int64  `json:"app_id"`
	AppSlug     string `json:"app_slug"`
	PrivateKey  string `json:"private_key"`
	Owner       string `json:"owner"`
	Repo        string `json:"repo"`
	FullName    string `json:"full_name"`
	APIPath     string `json:"api_path"`
	Model       string `json:"model"`
	ModelAPIKey string `json:"model_api_key"`
	ModelPath   string `json:"model_path"`
	// DecisionModel is "" when the fake serves no decision model.
	DecisionModel string `json:"decision_model"`
	// Handle is the seeded account to name as the connection's handle.
	Handle string `json:"handle"`
}

// getApp hands out the App's private key and the model key: they are what
// a person would copy from GitHub and the model provider into the
// dashboard, and the control API is only published on loopback.
func (s *Server) getApp(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, appJSON{AppID: AppID, AppSlug: AppSlug, PrivateKey: string(s.PrivateKeyPEM()),
		Owner: s.o.Owner, Repo: s.o.Name, FullName: s.full(), APIPath: APIPath,
		Model: s.o.Model, ModelAPIKey: s.modelKey, ModelPath: ModelPath, DecisionModel: s.o.DecisionModel, Handle: Handle})
}

type decisionsBody struct {
	Enabled *bool `json:"enabled"`
}

// setDecisions switches the scripted decision model on or off, so a smoke
// run can show the fallback to the language model.
func (s *Server) setDecisions(w http.ResponseWriter, r *http.Request) {
	var b decisionsBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if b.Enabled == nil {
		httpx.WriteError(w, r, httpx.Unprocessable("enabled is required"))
		return
	}
	if s.o.DecisionModel == "" {
		httpx.WriteError(w, r, httpx.Unprocessable("this fake serves no decision model"))
		return
	}
	s.SetDecisions(*b.Enabled)
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"enabled": *b.Enabled})
}

type issueBody struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	User  string `json:"user"`
}

func (s *Server) createIssue(w http.ResponseWriter, r *http.Request) {
	var b issueBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if b.Title == "" || b.User == "" {
		httpx.WriteError(w, r, httpx.Unprocessable("title and user are required"))
		return
	}
	n := s.gh.AddIssue(s.full(), forgetest.GHIssue{Title: b.Title, Body: b.Body, User: b.User})
	httpx.WriteJSON(w, http.StatusCreated, map[string]int{"number": n})
}

type pullBody struct {
	Title string            `json:"title"`
	User  string            `json:"user"`
	Files map[string]string `json:"files"`
}

func (s *Server) openPull(w http.ResponseWriter, r *http.Request) {
	var b pullBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if b.Title == "" || b.User == "" {
		httpx.WriteError(w, r, httpx.Unprocessable("title and user are required"))
		return
	}
	n, head, err := s.OpenPull(r.Context(), b.Title, b.User, b.Files)
	if err != nil {
		httpx.WriteError(w, r, httpx.Unprocessable("%s", err.Error()))
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"number": n, "head_sha": head})
}

type commitBody struct {
	Message string            `json:"message"`
	Files   map[string]string `json:"files"`
}

func (s *Server) pushPull(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		httpx.WriteError(w, r, httpx.NotFound("no pull request %q", r.PathValue("n")))
		return
	}
	var b commitBody
	if r.ContentLength != 0 {
		if err := httpx.ReadJSON(r, &b); err != nil {
			httpx.WriteError(w, r, err)
			return
		}
	}
	head, err := s.PushPull(r.Context(), n, b.Message, b.Files)
	if err != nil {
		httpx.WriteError(w, r, httpx.Unprocessable("%s", err.Error()))
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]string{"head_sha": head})
}

type commentBody struct {
	Number     int    `json:"number"`
	User       string `json:"user"`
	Permission string `json:"permission"`
	Body       string `json:"body"`
}

func (s *Server) addComment(w http.ResponseWriter, r *http.Request) {
	var b commentBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if b.User == "" || b.Body == "" {
		httpx.WriteError(w, r, httpx.Unprocessable("user and body are required"))
		return
	}
	id, err := s.Comment(b.Number, b.User, b.Permission, b.Body)
	if err != nil {
		httpx.WriteError(w, r, httpx.Unprocessable("%s", err.Error()))
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

// number reads the path value n as the number of an existing issue or
// pull request (pull request only when pull is set), or answers 404.
func (s *Server) number(w http.ResponseWriter, r *http.Request, pull bool) (int, bool) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err == nil && (pull && s.gh.Pull(s.full(), n).Number != 0 || !pull && s.gh.Issue(s.full(), n).Number != 0) {
		return n, true
	}
	what := "issue or pull request"
	if pull {
		what = "pull request"
	}
	httpx.WriteError(w, r, httpx.NotFound("no %s #%s", what, r.PathValue("n")))
	return 0, false
}

// asUser gives login role on the repository first, as /__fake/comments
// does: "" and "none" leave the collaborators alone.
func (s *Server) asUser(login, role string) error {
	if role == "" || role == "none" {
		return nil
	}
	if !slices.Contains([]string{"admin", "maintain", "write", "triage", "read"}, role) {
		return fmt.Errorf("permission %q is not one of admin, maintain, write, triage, read, none", role)
	}
	s.gh.SetCollaborator(s.full(), strings.ToLower(login), role)
	return nil
}

type assigneesBody struct {
	Logins []string `json:"logins"`
}

// assign adds (POST) or removes (DELETE) assignees of issue n, as a person
// would on GitHub; it does not check that they could be assigned.
func (s *Server) assign(w http.ResponseWriter, r *http.Request) {
	n, ok := s.number(w, r, false)
	if !ok {
		return
	}
	var b assigneesBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if len(b.Logins) == 0 {
		httpx.WriteError(w, r, httpx.Unprocessable("logins are required"))
		return
	}
	var out []string
	s.gh.UpdateIssue(s.full(), n, func(is *forgetest.GHIssue) {
		for _, l := range b.Logins {
			has := slices.ContainsFunc(is.Assignees, func(a string) bool { return strings.EqualFold(a, l) })
			switch {
			case r.Method == http.MethodPost && !has:
				is.Assignees = append(is.Assignees, l)
			case r.Method == http.MethodDelete && has:
				is.Assignees = slices.DeleteFunc(is.Assignees, func(a string) bool { return strings.EqualFold(a, l) })
			}
		}
		out = slices.Clone(is.Assignees)
	})
	httpx.WriteJSON(w, http.StatusOK, map[string][]string{"assignees": nonNil(out)})
}

type reactionBody struct {
	User       string `json:"user"`
	Permission string `json:"permission"`
	Content    string `json:"content"`
}

// react adds user's reaction to a conversation comment.
func (s *Server) react(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if _, ok := s.gh.Comment(s.full(), id); err != nil || !ok {
		httpx.WriteError(w, r, httpx.NotFound("no comment %s", r.PathValue("id")))
		return
	}
	var b reactionBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if b.Content == "" {
		b.Content = "+1"
	}
	if b.User == "" || !slices.Contains([]string{"+1", "-1", "laugh", "confused", "heart", "hooray", "rocket", "eyes"}, b.Content) {
		httpx.WriteError(w, r, httpx.Unprocessable("user is required and content must be one of GitHub's reactions"))
		return
	}
	if err := s.asUser(b.User, b.Permission); err != nil {
		httpx.WriteError(w, r, httpx.Unprocessable("%s", err.Error()))
		return
	}
	s.gh.ReactAs(s.full(), id, b.User, b.Content)
	httpx.WriteJSON(w, http.StatusCreated, map[string]string{"content": b.Content})
}

type reviewCommentBody struct {
	User       string `json:"user"`
	Permission string `json:"permission"`
	Path       string `json:"path"`
	Line       int    `json:"line"`
	DiffHunk   string `json:"diff_hunk"`
	Body       string `json:"body"`
}

// addReviewComment adds an inline review comment on pull request n as
// user, on its head.
func (s *Server) addReviewComment(w http.ResponseWriter, r *http.Request) {
	n, ok := s.number(w, r, true)
	if !ok {
		return
	}
	var b reviewCommentBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if b.User == "" || b.Body == "" || safeRelPath(b.Path) != nil || b.Line < 1 {
		httpx.WriteError(w, r, httpx.Unprocessable("user, body, a relative path and a line from 1 are required"))
		return
	}
	if err := s.asUser(b.User, b.Permission); err != nil {
		httpx.WriteError(w, r, httpx.Unprocessable("%s", err.Error()))
		return
	}
	if b.DiffHunk == "" {
		b.DiffHunk = fmt.Sprintf("@@ -%d +%d @@", b.Line, b.Line)
	}
	id := s.gh.AddReviewComment(s.full(), n, forgetest.GHPullComment{User: b.User, Body: b.Body, Path: b.Path, Line: b.Line, DiffHunk: b.DiffHunk})
	httpx.WriteJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

type reviewBody struct {
	User       string `json:"user"`
	Permission string `json:"permission"`
	Event      string `json:"event"`
	Body       string `json:"body"`
}

// addReview submits a review of pull request n as user.
func (s *Server) addReview(w http.ResponseWriter, r *http.Request) {
	n, ok := s.number(w, r, true)
	if !ok {
		return
	}
	var b reviewBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if b.Event == "" {
		b.Event = "COMMENT"
	}
	if b.User == "" || !slices.Contains([]string{"COMMENT", "REQUEST_CHANGES", "APPROVE"}, b.Event) {
		httpx.WriteError(w, r, httpx.Unprocessable("user is required and event must be COMMENT, REQUEST_CHANGES or APPROVE"))
		return
	}
	if err := s.asUser(b.User, b.Permission); err != nil {
		httpx.WriteError(w, r, httpx.Unprocessable("%s", err.Error()))
		return
	}
	id := s.gh.AddReviewAs(s.full(), n, b.User, b.Event, b.Body)
	httpx.WriteJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

// closePull closes pull request n, merged when the path ends in /merge.
// Nothing reaches main: the fake records the merge, it does not make one.
func (s *Server) closePull(w http.ResponseWriter, r *http.Request) {
	n, ok := s.number(w, r, true)
	if !ok {
		return
	}
	merged := strings.HasSuffix(r.URL.Path, "/merge")
	if p := s.gh.Pull(s.full(), n); p.State != "open" {
		httpx.WriteError(w, r, httpx.Conflict("pull request #%d is %s already", n, p.State))
		return
	}
	s.gh.UpdatePull(s.full(), n, func(p *forgetest.GHPull) { p.State, p.Merged = "closed", merged })
	reason := "not_planned"
	if merged {
		reason = "completed"
	}
	s.gh.CloseIssue(s.full(), n, reason)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"number": n, "state": "closed", "merged": merged})
}

// getFile serves path at ref (a branch or commit) of the bare repository,
// so a script can check what the bot committed.
func (s *Server) getFile(w http.ResponseWriter, r *http.Request) {
	ref, path := r.URL.Query().Get("ref"), r.URL.Query().Get("path")
	if !refRe.MatchString(ref) || safeRelPath(path) != nil {
		httpx.WriteError(w, r, httpx.Unprocessable("ref must be a branch or commit and path a relative path"))
		return
	}
	content, err := runGitRaw(r.Context(), s.git.bin, s.git.bare, "show", ref+":"+path)
	if err != nil {
		httpx.WriteError(w, r, httpx.NotFound("no %s at %s", path, ref))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"ref": ref, "path": path, "content": content})
}

var refRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)

type commentJSON struct {
	ID   int64  `json:"id"`
	User string `json:"user"`
	Body string `json:"body"`
}

type reviewCommentJSON struct {
	ID        int64  `json:"id"`
	User      string `json:"user"`
	Body      string `json:"body"`
	Path      string `json:"path"`
	Line      int    `json:"line"`
	InReplyTo int64  `json:"in_reply_to,omitempty"`
}

type reviewJSON struct {
	ID       int64                       `json:"id"`
	User     string                      `json:"user"`
	CommitID string                      `json:"commit_id"`
	Event    string                      `json:"event"`
	Body     string                      `json:"body"`
	Comments []forgetest.GHReviewComment `json:"comments"`
}

type subjectJSON struct {
	Number    int           `json:"number"`
	Title     string        `json:"title"`
	State     string        `json:"state"`
	HeadSHA   string        `json:"head_sha,omitempty"`
	Labels    []string      `json:"labels"`
	Assignees []string      `json:"assignees"`
	Type      string        `json:"type,omitempty"`
	Comments  []commentJSON `json:"comments"`
	Reviews   []reviewJSON  `json:"reviews,omitempty"`
	Reactions []string      `json:"reactions"`

	// Pull requests only.
	Body               string              `json:"body,omitempty"`
	User               string              `json:"user,omitempty"`
	HeadRef            string              `json:"head_ref,omitempty"`
	Draft              bool                `json:"draft,omitempty"`
	Merged             bool                `json:"merged,omitempty"`
	RequestedReviewers []string            `json:"requested_reviewers,omitempty"`
	ReviewComments     []reviewCommentJSON `json:"review_comments,omitempty"`
}

// getSubject shows an issue or pull request with everything the bot may
// have written on it.
func (s *Server) getSubject(w http.ResponseWriter, r *http.Request) {
	full := s.full()
	n, _ := strconv.Atoi(r.PathValue("n"))
	is := s.gh.Issue(full, n)
	if is.Number == 0 {
		httpx.WriteError(w, r, httpx.NotFound("no issue or pull request #%s", r.PathValue("n")))
		return
	}
	out := subjectJSON{Number: n, Title: is.Title, State: is.State, Labels: nonNil(is.Labels),
		Assignees: nonNil(is.Assignees), Type: is.Type, Comments: []commentJSON{}, Reactions: []string{}}
	for _, c := range s.gh.Comments(full, n) {
		out.Comments = append(out.Comments, commentJSON{ID: c.ID, User: c.User, Body: c.Body})
	}
	if p := s.gh.Pull(full, n); p.Number != 0 {
		out.HeadSHA = p.HeadSHA
		out.Body, out.User, out.HeadRef, out.Draft, out.Merged = p.Body, p.User, p.HeadRef, p.Draft, p.Merged
		out.RequestedReviewers = nonNil(p.Reviewers)
		out.ReviewComments = []reviewCommentJSON{}
		for _, c := range s.gh.ReviewComments(full, n) {
			out.ReviewComments = append(out.ReviewComments, reviewCommentJSON{ID: c.ID, User: c.User, Body: c.Body,
				Path: c.Path, Line: c.Line, InReplyTo: c.InReplyTo})
		}
		out.Reviews = []reviewJSON{}
		for _, rv := range s.gh.Reviews(full, n) {
			out.Reviews = append(out.Reviews, reviewJSON{ID: rv.ID, User: rv.User, CommitID: rv.CommitID,
				Event: rv.Event, Body: rv.Body, Comments: append([]forgetest.GHReviewComment{}, rv.Comments...)})
		}
	}
	// Reactions are recorded as "issue-N:content", "comment-ID:content" and
	// "review-comment-ID:content" for the whole repository; keep those on
	// this subject.
	ids := map[string]bool{"issue-" + strconv.Itoa(n): true}
	for _, c := range out.Comments {
		ids["comment-"+strconv.FormatInt(c.ID, 10)] = true
	}
	for _, c := range out.ReviewComments {
		ids["review-comment-"+strconv.FormatInt(c.ID, 10)] = true
	}
	for _, x := range s.gh.Reactions(full) {
		if target, _, ok := strings.Cut(x, ":"); ok && ids[target] {
			out.Reactions = append(out.Reactions, x)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// registerApp stands in for GitHub's App manifest page. The real page
// waits for a person to press "Create GitHub App"; this one creates
// nothing (the fake has its one App) and sends the browser straight to
// the manifest's redirect_url with a code the API converts once.
func (s *Server) registerApp(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var m struct {
		RedirectURL string `json:"redirect_url"`
	}
	if err := json.Unmarshal([]byte(r.PostFormValue("manifest")), &m); err != nil {
		httpx.WriteError(w, r, httpx.BadRequest("the manifest field is not JSON"))
		return
	}
	u, err := url.Parse(m.RedirectURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		httpx.WriteError(w, r, httpx.BadRequest("the manifest has no http(s) redirect_url"))
		return
	}
	u.RawQuery = url.Values{"code": {s.gh.ManifestCode()}, "state": {r.URL.Query().Get("state")}}.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}
