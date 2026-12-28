package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// publicIP stands for a server on the Internet. The resolver hands it out
// for every name and the dialer routes it to the test server, so the guard
// judges a public address while the bytes go to httptest.
var publicIP = netip.MustParseAddr("93.184.215.14")

type fakeNet struct {
	mu     sync.Mutex
	addrs  []netip.Addr
	dialed []string
	target string // host:port of the test server
}

func (f *fakeNet) resolve(_ context.Context, _ string) ([]netip.Addr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.addrs == nil {
		return []netip.Addr{publicIP}, nil
	}
	return f.addrs, nil
}

func (f *fakeNet) dial(ctx context.Context, network, address string) (net.Conn, error) {
	f.mu.Lock()
	f.dialed = append(f.dialed, address)
	target := f.target
	f.mu.Unlock()
	var d net.Dialer
	return d.DialContext(ctx, network, target)
}

func (f *fakeNet) dials() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.dialed...)
}

// recorder is a test server that remembers what reached it.
type recorder struct {
	srv  *httptest.Server
	hits atomic.Int32
	mu   sync.Mutex
	last *http.Request
	body []byte
}

func newRecorder(t *testing.T, h http.HandlerFunc) *recorder {
	t.Helper()
	r := &recorder{}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.hits.Add(1)
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.last, r.body = req, b
		r.mu.Unlock()
		if h != nil {
			h(w, req)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"n":1}`))
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *recorder) request() (req *http.Request, body []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last, r.body
}

func field(v any, k string) any {
	m, _ := v.(map[string]any)
	return m[k]
}

// hangUp closes the connection without an answer.
func hangUp(w http.ResponseWriter) {
	if h, ok := w.(http.Hijacker); ok {
		if conn, _, err := h.Hijack(); err == nil {
			_ = conn.Close()
		}
	}
}

func setup(t *testing.T, h http.HandlerFunc, opts ...Option) (*Store, *Client, *recorder, *fakeNet) {
	t.Helper()
	s, _, _ := newStore(t)
	rec := newRecorder(t, h)
	fn := &fakeNet{target: rec.srv.Listener.Addr().String()}
	c := NewClient(s, append([]Option{WithResolver(fn.resolve), WithDialer(fn.dial)}, opts...)...)
	return s, c, rec, fn
}

// wantErr returns a copy, not the *Error, so a call that ignores it is not
// an unchecked error.
func wantErr(t *testing.T, err error, outcome Outcome, cause error) Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("err = %v (%T), want *Error", err, err)
	}
	if e.Outcome != outcome || !errors.Is(err, cause) {
		t.Fatalf("err = %q outcome %v cause %v, want outcome %v cause %v", e.Error(), e.Outcome, e.cause, outcome, cause)
	}
	return *e
}

func TestDoSendsWithinOrigin(t *testing.T) {
	s, c, rec, fn := setup(t, nil)
	ctx := t.Context()
	bearer := mustCreate(t, s, Input{Name: "bearer", Kind: KindHTTP, BaseURL: "http://api.example.test/v1", Auth: AuthBearer, Secret: "tok-1"})
	basic := mustCreate(t, s, Input{Name: "basic", Kind: KindHTTP, BaseURL: "http://api.example.test", Auth: AuthBasic, Username: "bot", Secret: "pw"})
	header := mustCreate(t, s, Input{Name: "header", Kind: KindHTTP, BaseURL: "http://api.example.test", Auth: AuthHeader, HeaderName: "X-API-Key", Secret: "k-1"})

	resp, err := c.Do(ctx, Integration{ID: bearer.ID}, Request{
		Method: "post", Path: "/items/a%20b/@me", Query: url.Values{"q": {"x y&z=1"}},
		Headers: map[string]string{"X-Trace": "abc", "Accept": "application/vnd.x+json"},
		JSON:    map[string]any{"title": "hi"}, IdempotencyKey: "run-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != 200 || field(resp.JSON, "n") != float64(1) || resp.ContentType != "application/json" {
		t.Fatalf("resp %+v", resp)
	}
	req, body := rec.request()
	switch {
	case req.Method != http.MethodPost, req.URL.Path != "/v1/items/a b/@me", req.URL.Query().Get("q") != "x y&z=1":
		t.Fatalf("request %s %s?%s", req.Method, req.URL.Path, req.URL.RawQuery)
	case req.Host != "api.example.test":
		t.Fatalf("Host = %q", req.Host)
	case req.Header.Get("Authorization") != "Bearer tok-1", req.Header.Get("X-Trace") != "abc",
		req.Header.Get("Idempotency-Key") != "run-1", req.Header.Get("Content-Type") != "application/json",
		req.Header.Get("Accept") != "application/vnd.x+json", req.Header.Get("User-Agent") != "OakAssistant":
		t.Fatalf("headers %v", req.Header)
	case string(body) != `{"title":"hi"}`:
		t.Fatalf("body %s", body)
	}
	if got := fn.dials(); len(got) != 1 || got[0] != "93.184.215.14:80" {
		t.Fatalf("dialed %v", got)
	}

	if _, err := c.Do(ctx, basic, Request{}); err != nil {
		t.Fatal(err)
	}
	req, body = rec.request()
	if u, p, ok := req.BasicAuth(); !ok || u != "bot" || p != "pw" || req.Method != http.MethodGet || req.URL.Path != "/" || len(body) != 0 {
		t.Fatalf("basic: %s %s %v", req.Method, req.URL.Path, req.Header)
	}
	if _, err := c.Do(ctx, header, Request{Method: http.MethodDelete, Path: "/x/"}); err != nil {
		t.Fatal(err)
	}
	req, _ = rec.request()
	if req.Header.Get("X-API-Key") != "k-1" || req.Header.Get("Authorization") != "" || req.URL.Path != "/x/" {
		t.Fatalf("header auth: %s %v", req.URL.Path, req.Header)
	}
	if _, err := c.Do(ctx, bearer, Request{Method: http.MethodPut, JSON: json.RawMessage(`[1,2]`)}); err != nil {
		t.Fatal(err)
	}
	if _, body = rec.request(); string(body) != `[1,2]` {
		t.Fatalf("raw body %s", body)
	}
}

func TestDoRefusesHostilePaths(t *testing.T) {
	s, c, rec, _ := setup(t, nil)
	it := mustCreate(t, s, Input{Name: "api", Kind: KindHTTP, BaseURL: "http://api.example.test/v1", Auth: AuthBearer, Secret: "tok"})
	for _, p := range []string{
		"http://evil.example/x", "https://evil.example", "//evil.example/x", "///evil.example", "evil.example",
		"@evil.example", "x", "/../admin", "/a/../../admin", "/..", "/.", "/./x", "/%2e%2e/admin", "/%2E%2e/admin",
		"/%2e/x", "/.%2e/admin", "/a%2fb", "/a%2F..%2Fb", "/a%5cb", "/a%5C..", "/%252e%252e/admin", "/a%25b",
		`\evil.example`, `/a\b`, `/\\evil.example`, "/a?x=1", "/a#frag", "/a b", "/a\x00", "/a\r\nHost: evil.example",
		"/a%0d%0aX: y", "/a%00", "/a//b", "//", "/a%zz", "/a%", "/" + strings.Repeat("a", maxPathLen),
	} {
		_, err := c.Do(t.Context(), it, Request{Path: p})
		e := wantErr(t, err, NotSent, ErrInvalidRequest)
		if strings.Contains(e.Error(), "tok") {
			t.Fatalf("%q: error quotes the token: %v", p, e)
		}
	}
	if n := rec.hits.Load(); n != 0 {
		t.Fatalf("%d hostile requests reached the server", n)
	}
	for p, want := range map[string]string{"": "/v1", "/": "/v1/", "/@evil.example/x": "/v1/@evil.example/x", "/a:b": "/v1/a:b", "/%C3%BC": "/v1/ü"} {
		if _, err := c.Do(t.Context(), it, Request{Path: p}); err != nil {
			t.Fatalf("%q: %v", p, err)
		}
		req, _ := rec.request()
		if req.URL.Path != want || req.Host != "api.example.test" {
			t.Fatalf("%q reached %s%s, want %s", p, req.Host, req.URL.Path, want)
		}
	}
}

func TestDoRefusesHeadersAndRequests(t *testing.T) {
	s, c, rec, _ := setup(t, nil)
	it := mustCreate(t, s, Input{Name: "api", Kind: KindHTTP, BaseURL: "http://api.example.test", Auth: AuthHeader, HeaderName: "X-API-Key", Secret: "k"})
	chat := mustCreate(t, s, Input{Name: "chat", Kind: KindSlack, Secret: "http://hooks.example.test/services/x"})
	many := map[string]string{}
	for i := range maxHeaders + 1 {
		many[fmt.Sprintf("X-H%d", i)] = "v"
	}
	tests := []struct {
		name string
		in   Integration
		req  Request
	}{
		{"authorization", it, Request{Headers: map[string]string{"authorization": "Bearer other"}}},
		{"auth header", it, Request{Headers: map[string]string{"x-api-key": "other"}}},
		{"proxy authorization", it, Request{Headers: map[string]string{"Proxy-Authorization": "x"}}},
		{"cookie", it, Request{Headers: map[string]string{"Cookie": "a=b"}}},
		{"host", it, Request{Headers: map[string]string{"Host": "evil.example"}}},
		{"content length", it, Request{Headers: map[string]string{"Content-Length": "0"}}},
		{"transfer encoding", it, Request{Headers: map[string]string{"Transfer-Encoding": "chunked"}}},
		{"connection", it, Request{Headers: map[string]string{"Connection": "close"}}},
		{"upgrade", it, Request{Headers: map[string]string{"Upgrade": "websocket"}}},
		{"content type", it, Request{Headers: map[string]string{"Content-Type": "text/plain"}}},
		{"bad name", it, Request{Headers: map[string]string{"X Bad": "v"}}},
		{"name with colon", it, Request{Headers: map[string]string{"X-A:": "v"}}},
		{"value with line break", it, Request{Headers: map[string]string{"X-A": "v\r\nX-Evil: 1"}}},
		{"too many headers", it, Request{Headers: many}},
		{"method", it, Request{Method: "CONNECT"}},
		{"method trace", it, Request{Method: "TRACE"}},
		{"get with body", it, Request{JSON: map[string]any{}}},
		{"invalid raw json", it, Request{Method: http.MethodPost, JSON: json.RawMessage(`{`)}},
		{"unencodable json", it, Request{Method: http.MethodPost, JSON: func() {}}},
		{"body too large", it, Request{Method: http.MethodPost, JSON: strings.Repeat("a", MaxRequestBytes)}},
		{"idempotency key with line break", it, Request{Method: http.MethodPost, IdempotencyKey: "a\nb"}},
		{"chat kind", chat, Request{}},
		{"unknown integration", Integration{ID: "i_missing", Name: "gone"}, Request{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := c.Do(t.Context(), tt.in, tt.req)
			wantErr(t, err, NotSent, ErrInvalidRequest)
		})
	}
	if e := openError(it, errors.New("disk I/O error")); !errors.Is(e, ErrNotRead) || errors.Is(e, ErrInvalidRequest) {
		t.Errorf("storage trouble: %v", e.Unwrap())
	}
	if err := c.SendMessage(t.Context(), it, "hi"); outcomeOf(err) != NotSent {
		t.Fatalf("SendMessage to an http integration: %v", err)
	}
	if n := rec.hits.Load(); n != 0 {
		t.Fatalf("%d refused requests reached the server", n)
	}
}

func TestDoUsesStoredRowNotCaller(t *testing.T) {
	s, c, rec, _ := setup(t, nil)
	it := mustCreate(t, s, Input{Name: "api", Kind: KindHTTP, BaseURL: "http://api.example.test/v1", Auth: AuthBearer, Secret: "tok"})
	forged := it
	forged.BaseURL = "http://evil.example/steal"
	forged.AllowPrivateNetwork = true
	if _, err := c.Do(t.Context(), forged, Request{Path: "/x"}); err != nil {
		t.Fatal(err)
	}
	req, _ := rec.request()
	if req.Host != "api.example.test" || req.URL.Path != "/v1/x" {
		t.Fatalf("sent to %s%s", req.Host, req.URL.Path)
	}
}

func TestDoDoesNotFollowRedirects(t *testing.T) {
	var other atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { other.Add(1) }))
	defer elsewhere.Close()
	s, c, _, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/x", http.StatusFound)
	})
	it := mustCreate(t, s, Input{Name: "api", Kind: KindHTTP, BaseURL: "http://api.example.test", Auth: AuthBearer, Secret: "tok"})
	resp, err := c.Do(t.Context(), it, Request{})
	e := wantErr(t, err, Answered, ErrStatus)
	if e.Status != http.StatusFound || resp.Status != http.StatusFound || other.Load() != 0 {
		t.Fatalf("status %d, resp %d, followed %d", e.Status, resp.Status, other.Load())
	}
}

func TestDoIgnoresProxyEnvironment(t *testing.T) {
	var proxied atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { proxied.Add(1) }))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("http_proxy", proxy.URL)
	t.Setenv("NO_PROXY", "")
	s, c, rec, _ := setup(t, nil)
	it := mustCreate(t, s, Input{Name: "api", Kind: KindHTTP, BaseURL: "http://api.example.test"})
	if _, err := c.Do(t.Context(), it, Request{}); err != nil {
		t.Fatal(err)
	}
	if proxied.Load() != 0 || rec.hits.Load() != 1 {
		t.Fatalf("proxy saw %d, server saw %d", proxied.Load(), rec.hits.Load())
	}
}

func TestDoStatusAndRetryAfter(t *testing.T) {
	status, retry := http.StatusTooManyRequests, "7"
	s, c, _, _ := setup(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", retry)
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"detail":"slow down"}`))
	})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }
	it := mustCreate(t, s, Input{Name: "api", Kind: KindHTTP, BaseURL: "http://api.example.test"})

	resp, err := c.Do(t.Context(), it, Request{})
	e := wantErr(t, err, Answered, ErrStatus)
	if e.Status != 429 || e.RetryAfter != 7*time.Second || field(resp.JSON, "detail") != "slow down" {
		t.Fatalf("err %+v resp %+v", e, resp)
	}
	if !strings.Contains(e.Error(), `"api"`) || !strings.Contains(e.Error(), "429") {
		t.Fatalf("message %q", e.Error())
	}
	for in, want := range map[string]time.Duration{
		now.Add(90 * time.Second).Format(http.TimeFormat): 90 * time.Second,
		"999999": time.Hour, "-1": 0, "soon": 0, "": 0, "NaN": 0,
	} {
		status, retry = http.StatusServiceUnavailable, in
		_, err := c.Do(t.Context(), it, Request{})
		if e := wantErr(t, err, Answered, ErrStatus); e.RetryAfter != want {
			t.Errorf("Retry-After %q = %v, want %v", in, e.RetryAfter, want)
		}
	}
}

func TestDoResponseCap(t *testing.T) {
	size, chunked := MaxResponseBytes, false
	s, c, _, _ := setup(t, func(w http.ResponseWriter, _ *http.Request) {
		body := strings.Repeat("a", size)
		if chunked {
			_, _ = w.Write([]byte(body[:10]))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			_, _ = w.Write([]byte(body[10:]))
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		_, _ = w.Write([]byte(body))
	})
	it := mustCreate(t, s, Input{Name: "api", Kind: KindHTTP, BaseURL: "http://api.example.test"})
	for _, ch := range []bool{false, true} {
		chunked = ch
		size = MaxResponseBytes
		resp, err := c.Do(t.Context(), it, Request{})
		if err != nil || len(resp.Body) != MaxResponseBytes {
			t.Fatalf("chunked=%v at the cap: %d bytes, %v", ch, len(resp.Body), err)
		}
		size = MaxResponseBytes + 1
		_, err = c.Do(t.Context(), it, Request{})
		if e := wantErr(t, err, Unknown, ErrResponseTooLarge); e.Status != 200 {
			t.Fatalf("chunked=%v: status %d", ch, e.Status)
		}
	}
}

func TestDoTransportOutcomes(t *testing.T) {
	t.Run("timeout after connecting is unknown", func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		s, c, _, _ := setup(t, func(http.ResponseWriter, *http.Request) { <-release }, WithTimeout(150*time.Millisecond))
		it := mustCreate(t, s, Input{Name: "api", Kind: KindHTTP, BaseURL: "http://api.example.test"})
		_, err := c.Do(t.Context(), it, Request{Method: http.MethodPost})
		wantErr(t, err, Unknown, ErrTimeout)
	})
	t.Run("connection dropped is unknown", func(t *testing.T) {
		s, c, _, _ := setup(t, func(w http.ResponseWriter, _ *http.Request) {
			hangUp(w)
		})
		it := mustCreate(t, s, Input{Name: "api", Kind: KindHTTP, BaseURL: "http://api.example.test"})
		_, err := c.Do(t.Context(), it, Request{Method: http.MethodPost})
		wantErr(t, err, Unknown, ErrConnection)
	})
	t.Run("connect refused is not sent", func(t *testing.T) {
		s, _, _ := newStore(t)
		c := NewClient(s, WithResolver((&fakeNet{}).resolve), WithDialer(func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("dial tcp 93.184.215.14:80: connect: connection refused")
		}))
		it := mustCreate(t, s, Input{Name: "api", Kind: KindHTTP, BaseURL: "http://api.example.test"})
		_, err := c.Do(t.Context(), it, Request{Method: http.MethodPost})
		e := wantErr(t, err, NotSent, ErrUnreachable)
		if strings.Contains(e.Error(), "93.184") || strings.Contains(e.Error(), "refused") {
			t.Fatalf("message quotes the transport: %q", e.Error())
		}
	})
	t.Run("lookup failure is not sent", func(t *testing.T) {
		s, _, _ := newStore(t)
		c := NewClient(s, WithResolver(func(context.Context, string) ([]netip.Addr, error) {
			return nil, errors.New("lookup api.example.test: no such host")
		}))
		it := mustCreate(t, s, Input{Name: "api", Kind: KindHTTP, BaseURL: "http://api.example.test"})
		_, err := c.Do(t.Context(), it, Request{Method: http.MethodPost})
		wantErr(t, err, NotSent, ErrUnreachable)
	})
	t.Run("cancelled before sending is not sent", func(t *testing.T) {
		s, c, rec, _ := setup(t, nil)
		it := mustCreate(t, s, Input{Name: "api", Kind: KindHTTP, BaseURL: "http://api.example.test"})
		cctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := c.Do(cctx, it, Request{Method: http.MethodPost})
		if outcomeOf(err) != NotSent || rec.hits.Load() != 0 {
			t.Fatalf("err %v, hits %d", err, rec.hits.Load())
		}
	})
}

func TestGuardAtDialTime(t *testing.T) {
	t.Run("loopback needs allow_private_network", func(t *testing.T) {
		rec := newRecorder(t, nil)
		s, _, _ := newStore(t)
		c := NewClient(s) // the real resolver and dialer
		strict := mustCreate(t, s, Input{Name: "strict", Kind: KindHTTP, BaseURL: rec.srv.URL})
		_, err := c.Do(t.Context(), strict, Request{})
		wantErr(t, err, NotSent, ErrAddressRefused)
		local := mustCreate(t, s, Input{Name: "local", Kind: KindHTTP, BaseURL: strings.Replace(rec.srv.URL, "127.0.0.1", "localhost", 1)})
		_, err = c.Do(t.Context(), local, Request{})
		wantErr(t, err, NotSent, ErrAddressRefused)
		if rec.hits.Load() != 0 {
			t.Fatal("a refused request reached the server")
		}
		allowed := mustCreate(t, s, Input{Name: "allowed", Kind: KindHTTP, BaseURL: rec.srv.URL, AllowPrivateNetwork: true})
		if _, err := c.Do(t.Context(), allowed, Request{}); err != nil || rec.hits.Load() != 1 {
			t.Fatalf("allowed loopback: %v, hits %d", err, rec.hits.Load())
		}
	})

	tests := []struct {
		name         string
		addrs        []string
		allowPrivate bool
		wantDial     string // "" means refused
	}{
		{"private refused", []string{"10.0.0.5"}, false, ""},
		{"private allowed", []string{"10.0.0.5"}, true, "10.0.0.5:80"},
		{"metadata refused even when allowed", []string{"169.254.169.254"}, true, ""},
		{"mapped metadata refused", []string{"::ffff:169.254.169.254"}, true, ""},
		{"nat64 loopback refused", []string{"64:ff9b::7f00:1"}, false, ""},
		{"6to4 private refused", []string{"2002:c0a8:0101::1"}, false, ""},
		{"ipv6 metadata refused when allowed", []string{"fd00:ec2::254"}, true, ""},
		{"rebinding mix dials only the public address", []string{"127.0.0.1", "93.184.215.14"}, false, "93.184.215.14:80"},
		{"mapped public dials the IPv4 form", []string{"::ffff:93.184.215.14"}, false, "93.184.215.14:80"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := newRecorder(t, nil)
			fn := &fakeNet{target: rec.srv.Listener.Addr().String()}
			for _, a := range tt.addrs {
				fn.addrs = append(fn.addrs, netip.MustParseAddr(a))
			}
			s, _, _ := newStore(t)
			c := NewClient(s, WithResolver(fn.resolve), WithDialer(fn.dial))
			it := mustCreate(t, s, Input{Name: "api", Kind: KindHTTP, BaseURL: "http://api.example.test", AllowPrivateNetwork: tt.allowPrivate})
			_, err := c.Do(t.Context(), it, Request{})
			dials := fn.dials()
			if tt.wantDial == "" {
				wantErr(t, err, NotSent, ErrAddressRefused)
				if len(dials) != 0 {
					t.Fatalf("dialed %v", dials)
				}
				return
			}
			if err != nil || len(dials) != 1 || dials[0] != tt.wantDial {
				t.Fatalf("err %v, dialed %v, want %s", err, dials, tt.wantDial)
			}
		})
	}

	t.Run("IP literal in base url", func(t *testing.T) {
		s, _, _ := newStore(t)
		called := false
		c := NewClient(s, WithDialer(func(context.Context, string, string) (net.Conn, error) {
			called = true
			return nil, errors.New("unreachable")
		}))
		for i, u := range []string{"http://169.254.169.254/latest", "http://[::ffff:a9fe:a9fe]/", "http://[fe80::1]/", "http://0.0.0.0/"} {
			it := mustCreate(t, s, Input{Name: fmt.Sprintf("m%d", i), Kind: KindHTTP, BaseURL: u, AllowPrivateNetwork: true})
			_, err := c.Do(t.Context(), it, Request{})
			wantErr(t, err, NotSent, ErrAddressRefused)
		}
		if called {
			t.Fatal("the dialer was asked to connect to a forbidden address")
		}
	})
}

func TestClassify(t *testing.T) {
	tests := []struct {
		addr string
		want addrClass
	}{
		{"93.184.215.14", classPublic},
		{"8.8.8.8", classPublic},
		{"2606:4700:4700::1111", classPublic},
		{"127.0.0.1", classPrivate},
		{"127.255.0.1", classPrivate},
		{"10.1.2.3", classPrivate},
		{"172.16.0.1", classPrivate},
		{"172.31.255.255", classPrivate},
		{"172.32.0.1", classPublic},
		{"192.168.1.1", classPrivate},
		{"100.64.0.1", classPrivate},
		{"100.127.255.255", classPrivate},
		{"192.0.2.1", classPrivate},
		{"198.18.0.1", classPrivate},
		{"240.0.0.1", classPrivate},
		{"::1", classPrivate},
		{"fc00::1", classPrivate},
		{"fd12:3456::1", classPrivate},
		{"2001:db8::1", classPrivate},
		{"::7f00:1", classPrivate},
		{"64:ff9b:1::1", classPrivate},
		{"::ffff:127.0.0.1", classPrivate},
		{"::ffff:10.0.0.1", classPrivate},
		{"64:ff9b::10.0.0.1", classPrivate},
		{"64:ff9b::8.8.8.8", classPublic},
		{"2002:0a00:0001::1", classPrivate},
		{"2002:0808:0808::1", classPublic},
		{"2001:0:4136:e378:8000:63bf:80ff:fffe", classPrivate}, // Teredo client 127.0.0.1
		{"0.0.0.0", classForbidden},
		{"0.1.2.3", classForbidden},
		{"::", classForbidden},
		{"169.254.169.254", classForbidden},
		{"169.254.1.1", classForbidden},
		{"100.100.100.200", classForbidden},
		{"168.63.129.16", classForbidden},
		{"fe80::1", classForbidden},
		{"fe80::1%eth0", classForbidden},
		{"fd00:ec2::254", classForbidden},
		{"224.0.0.1", classForbidden},
		{"255.255.255.255", classForbidden},
		{"ff02::1", classForbidden},
		{"::ffff:169.254.169.254", classForbidden},
		{"64:ff9b::169.254.169.254", classForbidden},
		{"2002:a9fe:a9fe::1", classForbidden},
		{"2001:0:4136:e378:8000:63bf:5601:5601", classForbidden}, // Teredo client 169.254.169.254
	}
	for _, tt := range tests {
		if got := classify(netip.MustParseAddr(tt.addr)); got != tt.want {
			t.Errorf("classify(%s) = %d, want %d", tt.addr, got, tt.want)
		}
	}
	if allowed(netip.MustParseAddr("169.254.169.254"), true) || !allowed(netip.MustParseAddr("10.0.0.1"), true) || allowed(netip.MustParseAddr("10.0.0.1"), false) {
		t.Fatal("allowed disagrees with classify")
	}
}

func TestDefaultDialerControlRefuses(t *testing.T) {
	// The second check sits in the socket's Control hook; dialing a
	// loopback literal through it directly must fail without the policy.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	if _, err := defaultDialer()(t.Context(), "tcp", ln.Addr().String()); !isRefused(err) {
		t.Fatalf("strict dial = %v", err)
	}
	conn, err := defaultDialer()(withPolicy(t.Context(), true), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("allowed dial = %v", err)
	}
	_ = conn.Close()
}

// outcomeOf is the outcome of an error from this package, Unknown for any
// other error.
func outcomeOf(err error) Outcome {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Outcome
	}
	return Unknown
}
