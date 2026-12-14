package fakeforge

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
)

func (s *Server) controlRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+FakePath+"/app", s.getApp)
	mux.HandleFunc("POST "+FakePath+"/issues", s.createIssue)
	mux.HandleFunc("GET "+FakePath+"/issues/{n}", s.getSubject)
	mux.HandleFunc("POST "+FakePath+"/pulls", s.openPull)
	mux.HandleFunc("GET "+FakePath+"/pulls/{n}", s.getSubject)
	mux.HandleFunc("POST "+FakePath+"/pulls/{n}/commits", s.pushPull)
	mux.HandleFunc("POST "+FakePath+"/comments", s.addComment)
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
}

// getApp hands out the App's private key and the model key: they are what
// a person would copy from GitHub and the model provider into the
// dashboard, and the control API is only published on loopback.
func (s *Server) getApp(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, appJSON{AppID: AppID, AppSlug: AppSlug, PrivateKey: string(s.PrivateKeyPEM()),
		Owner: s.o.Owner, Repo: s.o.Name, FullName: s.full(), APIPath: APIPath,
		Model: s.o.Model, ModelAPIKey: s.modelKey, ModelPath: ModelPath, DecisionModel: s.o.DecisionModel})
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

type commentJSON struct {
	ID   int64  `json:"id"`
	User string `json:"user"`
	Body string `json:"body"`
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
		out.Reviews = []reviewJSON{}
		for _, rv := range s.gh.Reviews(full, n) {
			out.Reviews = append(out.Reviews, reviewJSON{ID: rv.ID, User: rv.User, CommitID: rv.CommitID,
				Event: rv.Event, Body: rv.Body, Comments: append([]forgetest.GHReviewComment{}, rv.Comments...)})
		}
	}
	// Reactions are recorded as "issue-N:content" and "comment-ID:content"
	// for the whole repository; keep those on this subject.
	ids := map[string]bool{"issue-" + strconv.Itoa(n): true}
	for _, c := range out.Comments {
		ids["comment-"+strconv.FormatInt(c.ID, 10)] = true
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
