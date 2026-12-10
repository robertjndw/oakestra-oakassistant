package auth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/config"
)

func jwt(sub string) string {
	p, _ := json.Marshal(map[string]any{"sub": sub})
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none"}`)) + "." + enc(p) + ".sig"
}

// systemManager mimics GET /api/user/<name>.
func systemManager(t *testing.T, status int, body string, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !strings.HasPrefix(r.URL.Path, "/api/user/") || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestIntrospect(t *testing.T) {
	tests := []struct {
		name   string
		token  string
		status int
		body   string
		admin  bool
		want   error
	}{
		{"admin", jwt("alice"), 200, `{"name":"alice","roles":["Admin"]}`, true, nil},
		{"object roles", jwt("alice"), 200, `{"name":"alice","roles":[{"name":"Admin"}]}`, true, nil},
		{"non-admin", jwt("bob"), 200, `{"name":"bob","roles":["Organization_Admin"]}`, false, nil},
		{"sub mismatch", jwt("alice"), 200, `{"name":"mallory","roles":["Admin"]}`, false, ErrInvalidToken},
		{"expired", jwt("alice"), 401, `{}`, false, ErrInvalidToken},
		{"not a jwt", "abc", 200, `{"name":"abc"}`, false, ErrInvalidToken},
		{"unavailable", jwt("alice"), 502, `{}`, false, ErrIntrospectUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := systemManager(t, tt.status, tt.body, &calls)
			u, err := NewIntrospector(srv.URL+"/api/", srv.Client()).Introspect(t.Context(), tt.token)
			if tt.want != nil {
				if !errors.Is(err, tt.want) {
					t.Fatalf("err = %v, want %v", err, tt.want)
				}
				return
			}
			if err != nil || u.Admin != tt.admin || u.Roles == nil {
				t.Fatalf("user = %+v, err = %v", u, err)
			}
		})
	}
}

func TestIntrospectCaches(t *testing.T) {
	var calls atomic.Int32
	srv := systemManager(t, 200, `{"name":"alice","roles":["Admin"]}`, &calls)
	in := NewIntrospector(srv.URL+"/api", srv.Client())
	now := time.Unix(1_700_000_000, 0)
	in.now = func() time.Time { return now }
	for range 3 {
		if _, err := in.Introspect(t.Context(), jwt("alice")); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
	now = now.Add(introspectTTL + time.Second)
	if _, err := in.Introspect(t.Context(), jwt("alice")); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls after expiry = %d, want 2", calls.Load())
	}
}

func TestRequire(t *testing.T) {
	var calls atomic.Int32
	admin := systemManager(t, 200, `{"name":"alice","roles":["Admin"]}`, &calls)
	user := systemManager(t, 200, `{"name":"bob","roles":[]}`, &calls)
	down := systemManager(t, 503, `{}`, &calls)

	tests := []struct {
		name       string
		mode       config.AdminAuthMode
		srv        *httptest.Server
		token      string
		write      bool
		wantStatus int
	}{
		{"none mode is admin", config.AdminAuthNone, nil, "", true, 200},
		{"missing token", config.AdminAuthIntrospect, admin, "", false, 401},
		{"admin read", config.AdminAuthIntrospect, admin, jwt("alice"), false, 200},
		{"admin write", config.AdminAuthIntrospect, admin, jwt("alice"), true, 200},
		{"user read", config.AdminAuthIntrospect, user, jwt("bob"), false, 200},
		{"user write", config.AdminAuthIntrospect, user, jwt("bob"), true, 403},
		{"invalid", config.AdminAuthIntrospect, admin, jwt("bob"), false, 401},
		{"unavailable", config.AdminAuthIntrospect, down, jwt("alice"), false, 503},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var in *Introspector
			if tt.srv != nil {
				in = NewIntrospector(tt.srv.URL+"/api", tt.srv.Client())
			}
			var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, ok := UserFrom(r.Context()); !ok {
					t.Error("no user in context")
				}
				w.WriteHeader(http.StatusOK)
			})
			if tt.write {
				h = RequireAdmin(h)
			}
			h = Require(tt.mode, in)(h)
			req := httptest.NewRequest(http.MethodGet, "/admin/v1/me", http.NoBody)
			if tt.token != "" {
				req.Header.Set("Authorization", "Bearer "+tt.token)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.wantStatus, rec.Body)
			}
			if tt.token != "" && strings.Contains(rec.Body.String(), tt.token) {
				t.Fatal("token echoed in the response")
			}
		})
	}
}
