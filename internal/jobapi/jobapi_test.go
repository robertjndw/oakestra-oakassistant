package jobapi

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRepoStringRedactsToken(t *testing.T) {
	r := Repo{FullName: "oak/app", CloneURL: "https://forge.test/oak/app.git", CloneToken: "ghs_secret"}
	for _, s := range []string{r.String(), fmt.Sprintf("%v", []Repo{r}), fmt.Sprintf("%+v", Spec{Repo: r})} {
		if strings.Contains(s, "ghs_secret") {
			t.Errorf("token in %q", s)
		}
	}
}

func TestJobURL(t *testing.T) {
	if got := JobURL("http://oas:8080/", "j_1"); got != "http://oas:8080/internal/v1/jobs/j_1" {
		t.Errorf("JobURL = %q", got)
	}
}

func TestClient(t *testing.T) {
	var fails atomic.Int32
	fails.Store(1)
	var gotAuth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store(r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/internal/v1/jobs/j_1/spec":
			_, _ = io.WriteString(w, `{"job_id":"j_1","feature":"pr_review","model":"m","session_token":"sess"}`)
		case "/internal/v1/jobs/j_1/result":
			if fails.Add(-1) >= 0 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case "/internal/v1/jobs/j_1/events":
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":{"code":"conflict","message":"too many events"}}`)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "j_1", "tok", nil)
	if c.LLMBaseURL() != srv.URL+"/internal/v1/jobs/j_1/llm/v1" {
		t.Errorf("LLMBaseURL = %q", c.LLMBaseURL())
	}
	spec, err := c.Spec(t.Context())
	if err != nil || spec.JobID != "j_1" || gotAuth.Load() != "Bearer tok" {
		t.Fatalf("spec = %+v, %v, auth %v", spec, err, gotAuth.Load())
	}
	if spec.SessionToken != "" || c.Token() != "sess" {
		t.Errorf("session token: in spec %q, client %q", spec.SessionToken, c.Token())
	}
	if err := c.PostResult(t.Context(), ResultEnvelope{Status: StatusCompleted}); err != nil {
		t.Errorf("result after one 502: %v", err)
	}
	if gotAuth.Load() != "Bearer sess" {
		t.Errorf("calls after the spec use %v, want the session token", gotAuth.Load())
	}
	err = c.PostEvent(t.Context(), "x")
	se, ok := errors.AsType[*StatusError](err)
	if !ok || se.Status != http.StatusConflict || se.Message != "too many events" {
		t.Errorf("event error = %v", err)
	}
}

func TestClientSpecWithoutSessionTokenFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"job_id":"j_1"}`)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "j_1", "tok", nil)
	if _, err := c.Spec(t.Context()); err == nil {
		t.Fatal("a spec without a session token was accepted")
	}
	if c.Token() != "tok" {
		t.Errorf("token = %q", c.Token())
	}
}
