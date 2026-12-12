package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

func TestInstallURL(t *testing.T) {
	tests := []struct {
		name string
		c    forge.Connection
		want string
	}{
		{"slug unknown", conn("https://api.github.com", "1", driverState{}), ""},
		{"github.com", conn("https://api.github.com", "1", driverState{Slug: "oak"}), "https://github.com/apps/oak/installations/new"},
		{"default base", conn("", "1", driverState{Slug: "oak"}), "https://github.com/apps/oak/installations/new"},
		{"enterprise", conn("https://ghe.example.com/api/v3/", "1", driverState{Slug: "oak"}), "https://ghe.example.com/apps/oak/installations/new"},
		{"slug is escaped", conn("", "1", driverState{Slug: "a/b"}), "https://github.com/apps/a%2Fb/installations/new"},
		{"unusable base", conn("::", "1", driverState{Slug: "oak"}), ""},
		{"state unreadable", forge.Connection{State: []byte("[1]")}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (driver{}).InstallURL(tt.c); got != tt.want {
				t.Fatalf("InstallURL = %q, want %q", got, tt.want)
			}
		})
	}
}

// The UI shows driver messages at the field they name, so every one starts
// with the field's API name.
func TestValidateErrorsNameTheField(t *testing.T) {
	g := fakeWithRepo()
	good := g.PrivateKeyPEM()
	tests := []struct {
		name   string
		conn   forge.Connection
		key    []byte
		prefix string
	}{
		{"key not pem", conn("", "42", driverState{}), []byte("hello"), "private_key: "},
		{"key empty", conn("", "42", driverState{}), nil, "private_key: "},
		{"app id", conn("", "Iv1.abc", driverState{}), good, "app_id: "},
		{"base url", conn("ftp://x", "42", driverState{}), good, "base_url: "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Driver.Validate(tt.conn, tt.key)
			if err == nil || !strings.HasPrefix(err.Error(), tt.prefix) {
				t.Fatalf("Validate = %v, want prefix %q", err, tt.prefix)
			}
			if strings.Contains(err.Error(), "hello") && tt.prefix == "private_key: " && len(tt.key) > 0 {
				t.Fatalf("error echoes the key: %v", err)
			}
		})
	}
}

func TestAppSlugIsLearnedOnce(t *testing.T) {
	g := fakeWithRepo()
	e := newEnv(t, g)
	tests := []struct {
		name   string
		stored string
		use    func(c *Client) error
		want   []string
	}{
		{"self", "", func(c *Client) error { _, err := c.Self(t.Context()); return err }, []string{"oak"}},
		{"discover", "", func(c *Client) error { _, err := c.Discover(t.Context()); return err }, []string{"oak"}},
		{"verify", "", func(c *Client) error { _, err := c.VerifyConnection(t.Context()); return err }, []string{"oak"}},
		{"already stored", "oak", func(c *Client) error { _, err := c.Self(t.Context()); return err }, nil},
		{"renamed", "old", func(c *Client) error { _, err := c.Self(t.Context()); return err }, []string{"oak"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var saved []string
			// The stored state also has installations, which a slug save
			// must keep.
			st, _ := json.Marshal(driverState{Slug: tt.stored, Installations: map[string]int64{"acme": 7}})
			c, err := New(conn(e.url, "42", parseState(st)), g.PrivateKeyPEM(), forge.Settings{
				UpdateState: func(_ context.Context, fn func(json.RawMessage) (json.RawMessage, error)) error {
					raw, err := fn(st)
					if err != nil {
						return err
					}
					next := parseState(raw)
					if next.Slug != parseState(st).Slug {
						saved = append(saved, next.Slug)
					}
					if len(next.Installations) == 0 {
						t.Errorf("slug save dropped the installations: %s", raw)
					}
					st = raw
					return nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			c.now = func() time.Time { return e.now }
			if err := tt.use(c); err != nil {
				t.Fatal(err)
			}
			// A second use must not save again.
			if err := tt.use(c); err != nil {
				t.Fatal(err)
			}
			if strings.Join(saved, ",") != strings.Join(tt.want, ",") {
				t.Fatalf("saved = %v, want %v", saved, tt.want)
			}
		})
	}
}

func TestSuspendedIsAForbiddenKind(t *testing.T) {
	tests := []struct {
		name      string
		err       *apiError
		suspended bool
		forbidden bool
	}{
		{"app", &apiError{Status: http.StatusForbidden, Message: "This GitHub App has been suspended."}, true, true},
		{"installation", &apiError{Status: http.StatusForbidden, Message: "This installation has been suspended"}, true, true},
		{"plain forbidden", &apiError{Status: http.StatusForbidden, Message: "Resource not accessible by integration"}, false, true},
		{"unauthorized", &apiError{Status: http.StatusUnauthorized, Message: "suspended"}, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := errors.Is(tt.err, forge.ErrSuspended); got != tt.suspended {
				t.Errorf("Is ErrSuspended = %v", got)
			}
			if got := errors.Is(tt.err, forge.ErrForbidden); got != tt.forbidden {
				t.Errorf("Is ErrForbidden = %v", got)
			}
		})
	}
}
