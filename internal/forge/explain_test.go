package forge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

const rawUpstream = "GET https://api.github.com/repos/o/r/issues?token=ghs_SECRET: HTTP 500: boom"

func TestPlainError(t *testing.T) {
	retry := time.Date(2030, 1, 2, 15, 4, 0, 0, time.UTC)
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"credentials", fmt.Errorf("issues: %s: %w", rawUpstream, ErrUnauthorized), "rejected the connection's credentials"},
		{"suspended", fmt.Errorf("%s: %w", rawUpstream, ErrSuspended), "suspended"},
		{"not installed", fmt.Errorf("%s: %w", rawUpstream, ErrNotInstalled), "not installed on the owner"},
		{"not found", fmt.Errorf("%s: %w", rawUpstream, ErrNotFound), "not found or the connection cannot access"},
		{"forbidden", fmt.Errorf("%s: %w", rawUpstream, ErrForbidden), "lacks a permission"},
		{"conflict", fmt.Errorf("%s: %w", rawUpstream, ErrConflict), "branch changed"},
		{"rate limit", fmt.Errorf("pull requests: %w", &RateLimitError{RetryAt: retry}), "rate limiting this server until 2030-01-02 15:04 UTC"},
		{"deadline", fmt.Errorf("%s: %w", rawUpstream, context.DeadlineExceeded), "did not answer in time"},
		{"canceled", context.Canceled, "interrupted"},
		{"unreachable", &url.Error{Op: "Get", URL: "https://api.github.com/x?token=ghs_SECRET", Err: errors.New("dial tcp: no such host")}, "could not be reached"},
		{"eof", fmt.Errorf("%s: %w", rawUpstream, io.ErrUnexpectedEOF), "could not be reached"},
		{"sealed key", fmt.Errorf("connection: %w", fmt.Errorf("%w: %w", ErrUnusable, store.ErrUnseal)), "cannot be decrypted"},
		{"unusable", fmt.Errorf("connection: %w: %s", ErrUnusable, rawUpstream), "cannot be used"},
		{"anything else", errors.New(rawUpstream), "unexpected reason"},
		{"sink", fmt.Errorf("sink rejected issue_opened #3: %s", rawUpstream), "unexpected reason"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := PlainError(tt.err)
			if !strings.Contains(got, tt.want) {
				t.Fatalf("PlainError = %q, want it to contain %q", got, tt.want)
			}
			for _, raw := range []string{"ghs_SECRET", "https://", "HTTP 500", "boom", "forge:", "dial tcp", "token"} {
				if strings.Contains(got, raw) {
					t.Fatalf("PlainError leaks %q: %q", raw, got)
				}
			}
			if strings.ContainsAny(got, "\u2013\u2014") {
				t.Fatalf("dash in %q", got)
			}
		})
	}
}

func TestConnectionProblem(t *testing.T) {
	tests := []struct {
		name string
		err  error
		ok   bool
	}{
		{"credentials", ErrUnauthorized, true},
		{"suspended", ErrSuspended, true},
		{"key", store.ErrUnseal, true},
		{"unusable", ErrUnusable, true},
		{"permission", ErrForbidden, false},
		{"not found", ErrNotFound, false},
		{"rate limit", &RateLimitError{}, false},
		{"network", io.EOF, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if msg, ok := ConnectionProblem(fmt.Errorf("wrapped: %w", tt.err)); ok != tt.ok || (ok && msg == "") {
				t.Fatalf("ConnectionProblem = %q, %v; want %v", msg, ok, tt.ok)
			}
		})
	}
}

func TestObserve(t *testing.T) {
	f := NewFactory(nil, nil, nil)
	steps := []struct {
		name string
		err  error
		want string // substring of the recorded error; "" means none
	}{
		{"credentials rejected", fmt.Errorf("poll: %s: %w", rawUpstream, ErrUnauthorized), "rejected the connection's credentials"},
		{"repository problem keeps it", fmt.Errorf("poll: %w", ErrNotFound), "rejected the connection's credentials"},
		{"rate limit keeps it", &RateLimitError{}, "rejected the connection's credentials"},
		{"suspended replaces it", ErrSuspended, "suspended"},
		{"success clears it", nil, ""},
		{"repository problem alone records nothing", ErrNotFound, ""},
	}
	for _, s := range steps {
		f.Observe("c_1", s.err)
		got := f.LastError("c_1")
		if (s.want == "") != (got == "") || !strings.Contains(got, s.want) {
			t.Fatalf("%s: last error = %q, want %q", s.name, got, s.want)
		}
		for _, raw := range []string{"ghs_SECRET", "https://", "forge:"} {
			if strings.Contains(got, raw) {
				t.Fatalf("%s: last error leaks %q: %q", s.name, raw, got)
			}
		}
	}
}
