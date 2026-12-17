package fakeforge

import (
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
)

// RecorderPath is where the fake takes calls of an outside service: a
// workflow's http.request or chat integration points here, so a smoke run
// can see what was sent and how often.
const RecorderPath = FakePath + "/recorder/"

// maxRecordedBody bounds what one call keeps; the rest is dropped.
const maxRecordedBody = 64 << 10

// recordedCall is one call to RecorderPath as GET /__fake/calls lists it.
// The credential itself is never kept, only whether a bearer one came.
type recordedCall struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Query  string `json:"query"`
	Body   string `json:"body"`
	Bearer bool   `json:"bearer"`
}

// recorder keeps the calls in memory, like all the fake's state.
type recorder struct {
	mu    sync.Mutex
	calls []recordedCall
}

func (rc *recorder) add(c recordedCall) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.calls = append(rc.calls, c)
}

func (rc *recorder) list() []recordedCall {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return append([]recordedCall{}, rc.calls...)
}

func (rc *recorder) clear() {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.calls = nil
}

// record answers every method with 200 and a JSON object, which is what an
// HTTP integration and a Mattermost incoming webhook accept.
func (s *Server) record(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxRecordedBody))
	s.calls.add(recordedCall{Method: r.Method, Path: strings.TrimPrefix(r.URL.Path, FakePath), Query: r.URL.RawQuery,
		Body: string(body), Bearer: strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ")})
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) listCalls(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"calls": s.calls.list()})
}

func (s *Server) clearCalls(w http.ResponseWriter, _ *http.Request) {
	s.calls.clear()
	w.WriteHeader(http.StatusNoContent)
}

type issueListItem struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	User   string `json:"user"`
	Pull   bool   `json:"pull"`
}

// listIssues lists the repository's issues and pull requests by number, so
// a run can tell how many an action opened.
func (s *Server) listIssues(w http.ResponseWriter, _ *http.Request) {
	full := s.full()
	out := []issueListItem{}
	for n := 1; ; n++ {
		is := s.gh.Issue(full, n)
		if is.Number == 0 {
			break
		}
		out = append(out, issueListItem{Number: n, Title: is.Title, Body: is.Body, User: is.User, Pull: s.gh.Pull(full, n).Number != 0})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"issues": out})
}
