package integrations

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// Limits of a call.
const (
	// MaxResponseBytes caps an answer's body (after decompression). A
	// larger one is an error, never silently cut, since a cut JSON
	// document could still parse into something misleading.
	MaxResponseBytes = 1 << 20
	// MaxRequestBytes caps a request's JSON body.
	MaxRequestBytes = 1 << 20

	defaultTimeout = 30 * time.Second
	dialTimeout    = 10 * time.Second
	maxPathLen     = 2048
	maxURLBytes    = 8192
	maxHeaders     = 32
	maxHeaderBytes = 8192
	maxIdemKeyLen  = 255
)

// Request is one call to a KindHTTP integration. Everything in it may come
// from a workflow, so all of it is treated as hostile: Path is relative to
// the integration's base path and can never leave it.
type Request struct {
	// Method is GET, HEAD, POST, PUT, PATCH or DELETE; "" means GET.
	Method string
	// Path is appended to the base path: "" or starting with "/". It may
	// hold percent escapes, but none that decode to a slash, backslash,
	// percent sign or control character, and no "." or ".." segment.
	Path  string
	Query url.Values
	// Headers are extra request headers. Credentials, Host, framing and
	// hop-by-hop headers are the client's and cannot be set here.
	Headers map[string]string
	// JSON, when not nil, is encoded as the body with Content-Type
	// application/json. A json.RawMessage is sent as it is, if valid.
	JSON any
	// IdempotencyKey, when set, goes out as the Idempotency-Key header.
	IdempotencyKey string
}

// Response is a service's answer.
type Response struct {
	Status      int
	ContentType string
	Body        []byte
	// JSON is the decoded body when the content type is JSON and the body
	// parses, else nil.
	JSON any
}

// Client calls integrations. It is safe for concurrent use.
type Client struct {
	store   *Store
	resolve ResolveFunc
	dial    DialFunc
	timeout time.Duration
	http    *http.Client
	now     func() time.Time
}

// Option configures a Client.
type Option func(*Client)

// WithResolver replaces the DNS lookup. The guard still judges every
// address it returns.
func WithResolver(r ResolveFunc) Option { return func(c *Client) { c.resolve = r } }

// WithDialer replaces the connect step. It is only ever handed IP literals
// the guard approved, so tests can route an approved public address to a
// local server without the guard knowing.
func WithDialer(d DialFunc) Option { return func(c *Client) { c.dial = d } }

// WithTimeout sets how long one call may take in all; the default is 30
// seconds.
func WithTimeout(d time.Duration) Option { return func(c *Client) { c.timeout = d } }

// NewClient returns a client that reads integrations from s.
func NewClient(s *Store, opts ...Option) *Client {
	c := &Client{store: s, resolve: defaultResolve, timeout: defaultTimeout, now: time.Now}
	for _, o := range opts {
		o(c)
	}
	if c.dial == nil {
		c.dial = defaultDialer()
	}
	tr := &http.Transport{
		// Proxy stays nil: proxy variables in the server's environment
		// must not move requests (and credentials) through another host,
		// nor hide the real destination from the guard.
		Proxy:       nil,
		DialContext: c.dialGuarded,
		// A new connection per call keeps "nothing was sent" exact: any
		// failure before GotConn happened before a byte left.
		DisableKeepAlives:      true,
		TLSHandshakeTimeout:    dialTimeout,
		ResponseHeaderTimeout:  c.timeout,
		MaxResponseHeaderBytes: 64 << 10,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
	}
	c.http = &http.Client{
		Transport: tr,
		// A redirect could lead anywhere, the credential with it; the
		// answer is returned as it is instead.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return c
}

var allowedMethods = []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// Do sends req to the KindHTTP integration in.ID. Only the id of in is
// used: address, credential and policy are read afresh from the store in
// one statement, so a stale or altered Integration cannot send the secret
// anywhere else.
//
// A non-success status returns the Response together with an *Error whose
// Outcome is Answered. Every error is an *Error.
func (c *Client) Do(ctx context.Context, in Integration, req Request) (Response, error) {
	it, secret, err := c.store.open(ctx, in.ID)
	if err != nil {
		return Response{}, openError(in, err)
	}
	if it.Kind != KindHTTP {
		return Response{}, invalid(it, "is a %s service, which takes messages, not requests", it.Kind)
	}
	method := strings.ToUpper(cmp.Or(req.Method, http.MethodGet))
	if !slices.Contains(allowedMethods, method) {
		return Response{}, invalid(it, "cannot send %s requests; use GET, HEAD, POST, PUT, PATCH or DELETE", clip(method))
	}
	target, err := buildURL(it.BaseURL, req.Path, req.Query)
	if err != nil {
		return Response{}, invalid(it, "cannot send to that path: %s", err.Error())
	}
	var body []byte
	if req.JSON != nil {
		if method == http.MethodGet || method == http.MethodHead {
			return Response{}, invalid(it, "cannot send a body with %s", method)
		}
		if body, err = encodeJSON(req.JSON); err != nil {
			return Response{}, invalid(it, "cannot send that body: %s", err.Error())
		}
	}
	hreq, err := http.NewRequestWithContext(ctx, method, target.String(), bytes.NewReader(body))
	if err != nil {
		return Response{}, invalid(it, "cannot build the request")
	}
	if body == nil {
		hreq.Body, hreq.ContentLength = http.NoBody, 0
	}
	if err := setHeaders(hreq.Header, it, req.Headers); err != nil {
		return Response{}, invalid(it, "cannot send that header: %s", err.Error())
	}
	if req.IdempotencyKey != "" {
		if len(req.IdempotencyKey) > maxIdemKeyLen || hasControl(req.IdempotencyKey) {
			return Response{}, invalid(it, "cannot send that idempotency key: it must be at most %d characters without control characters", maxIdemKeyLen)
		}
		hreq.Header.Set("Idempotency-Key", req.IdempotencyKey)
	}
	if body != nil {
		hreq.Header.Set("Content-Type", "application/json")
	}
	if hreq.Header.Get("Accept") == "" {
		hreq.Header.Set("Accept", "application/json")
	}
	switch it.Auth {
	case AuthBearer:
		hreq.Header.Set("Authorization", "Bearer "+string(secret))
	case AuthBasic:
		hreq.SetBasicAuth(it.Username, string(secret))
	case AuthHeader:
		hreq.Header.Set(it.HeaderName, string(secret))
	case AuthNone:
	}
	resp, err := c.send(ctx, it, hreq)
	return resp, err
}

func openError(in Integration, err error) *Error {
	if errors.Is(err, ErrNotFound) {
		return newError(NotSent, ErrInvalidRequest, "The service %q does not exist any more.", in.Name)
	}
	return newError(NotSent, ErrNotRead, "The service %q could not be read; nothing was sent.", in.Name)
}

func invalid(it Integration, format string, args ...any) *Error {
	return newError(NotSent, ErrInvalidRequest, "The service %q "+format+".", append([]any{it.Name}, args...)...)
}

// clip keeps a caller's value short and printable inside a message.
func clip(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if len(s) > 20 {
		s = s[:20]
	}
	return strings.ToValidUTF8(s, "")
}

func encodeJSON(v any) ([]byte, error) {
	var raw []byte
	switch x := v.(type) {
	case json.RawMessage:
		if !json.Valid(x) {
			return nil, errors.New("it is not valid JSON")
		}
		raw = x
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil, errors.New("it cannot be written as JSON")
		}
		raw = b
	}
	if len(raw) > MaxRequestBytes {
		return nil, fmt.Errorf("it is over %d bytes", MaxRequestBytes)
	}
	return raw, nil
}

// buildURL places p beneath base. Each segment of p is decoded once and
// refused when the decoded form could change the path's structure, here or
// at a server that decodes again; the URL is then built from the decoded
// segments, so what is sent is exactly what was checked.
func buildURL(base, p string, q url.Values) (*url.URL, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, errors.New("the service's address is invalid")
	}
	if len(p) > maxPathLen {
		return nil, fmt.Errorf("it is longer than %d characters", maxPathLen)
	}
	var segs []string
	if p != "" {
		if p[0] != '/' {
			return nil, errors.New(`it must be empty or start with "/"`)
		}
		raw := strings.Split(p[1:], "/")
		for i, seg := range raw {
			if seg == "" {
				if i == len(raw)-1 {
					segs = append(segs, "")
					continue
				}
				return nil, errors.New("it has an empty segment")
			}
			if hasControl(seg) || strings.ContainsAny(seg, "\\?# ") {
				return nil, errors.New("it has a space, backslash, ?, # or control character; put query values in the query")
			}
			dec, err := url.PathUnescape(seg)
			if err != nil {
				return nil, errors.New("it has a broken percent escape")
			}
			if dec == "." || dec == ".." {
				return nil, errors.New("it has a . or .. segment")
			}
			if hasControl(dec) || strings.ContainsAny(dec, "/\\%") {
				return nil, errors.New("it has an escape for a slash, backslash, percent sign or control character")
			}
			segs = append(segs, dec)
		}
	}
	basePath := strings.TrimRight(u.Path, "/")
	path := basePath
	if len(segs) > 0 {
		path += "/" + strings.Join(segs, "/")
	}
	out := &url.URL{Scheme: u.Scheme, Host: u.Host, Path: path}
	if len(q) > 0 {
		out.RawQuery = q.Encode()
	}
	s := out.String()
	if len(s) > maxURLBytes {
		return nil, fmt.Errorf("the address would be over %d bytes", maxURLBytes)
	}
	// What leaves must parse back to the same origin beneath the base path,
	// whatever the escaping did.
	back, err := url.Parse(s)
	if err != nil || back.Scheme != u.Scheme || back.Host != u.Host || back.User != nil ||
		(back.Path != basePath && !strings.HasPrefix(back.Path, basePath+"/")) {
		return nil, errors.New("it would leave the service's base path")
	}
	return out, nil
}

// ReservedHeaders are the headers the client owns for every request: what
// frames the message, names the host or concerns only the next hop. An
// integration's auth header cannot be one of them either.
var ReservedHeaders = []string{"Host", "Content-Length", "Content-Type", "Transfer-Encoding", "Connection", "Keep-Alive",
	"Proxy-Connection", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Upgrade",
	"Expect", "Idempotency-Key", "Accept-Encoding"}

func reservedHeader(name string) bool {
	return slices.Contains(ReservedHeaders, http.CanonicalHeaderKey(name))
}

// setHeaders copies a request's own headers after refusing those it may
// not set: the reserved ones, any credential header and the integration's
// auth header, so a workflow can neither replace nor add a credential.
func setHeaders(h http.Header, it Integration, in map[string]string) error {
	if len(in) > maxHeaders {
		return fmt.Errorf("at most %d headers are allowed", maxHeaders)
	}
	total := 0
	for _, k := range slices.Sorted(maps.Keys(in)) {
		v := in[k]
		total += len(k) + len(v)
		switch ck := http.CanonicalHeaderKey(k); {
		case !isToken(k):
			return errors.New("a header name is not a valid HTTP header name")
		case hasControlExceptTab(v):
			return fmt.Errorf("the value of %s has a line break or control character", ck)
		case reservedHeader(k), ck == "Authorization", ck == "Cookie",
			it.Auth == AuthHeader && strings.EqualFold(k, it.HeaderName):
			return fmt.Errorf("%s is set by the client", ck)
		}
		h.Set(k, v)
	}
	if total > maxHeaderBytes {
		return fmt.Errorf("the headers are over %d bytes", maxHeaderBytes)
	}
	return nil
}

func hasControlExceptTab(s string) bool {
	for i := range len(s) {
		if (s[i] < 0x20 && s[i] != '\t') || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// send runs one request and sorts what went wrong into an Outcome.
func (c *Client) send(ctx context.Context, it Integration, req *http.Request) (Response, error) {
	callCtx, cancel := context.WithTimeout(withPolicy(ctx, it.AllowPrivateNetwork), c.timeout)
	defer cancel()
	var connected atomic.Bool
	callCtx = httptrace.WithClientTrace(callCtx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	req = req.WithContext(callCtx)
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "OakAssistant")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return Response{}, c.transportError(ctx, callCtx, it, err, connected.Load())
	}
	defer func() { _ = resp.Body.Close() }()

	out := Response{Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type")}
	if resp.ContentLength > MaxResponseBytes {
		e := newError(Unknown, ErrResponseTooLarge, "The service %q answered with status %d, but the answer is over the %d byte limit, so it was not read.",
			it.Name, resp.StatusCode, MaxResponseBytes)
		e.Status = resp.StatusCode
		return Response{}, e
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		e := c.transportError(ctx, callCtx, it, err, true)
		e.Status = resp.StatusCode
		return Response{}, e
	}
	if len(body) > MaxResponseBytes {
		e := newError(Unknown, ErrResponseTooLarge, "The service %q answered with status %d, but the answer is over the %d byte limit, so it was not read.",
			it.Name, resp.StatusCode, MaxResponseBytes)
		e.Status = resp.StatusCode
		return Response{}, e
	}
	out.Body = body
	if isJSON(out.ContentType) && len(body) > 0 {
		var v any
		if json.Unmarshal(body, &v) == nil {
			out.JSON = v
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		e := newError(Answered, ErrStatus, "The service %q answered with status %d%s.", it.Name, resp.StatusCode, statusText(resp.StatusCode))
		e.Status = resp.StatusCode
		e.RetryAfter = parseRetryAfter(resp.Header, c.now())
		return out, e
	}
	return out, nil
}

func statusText(code int) string {
	if t := http.StatusText(code); t != "" {
		return " (" + t + ")"
	}
	return ""
}

func isJSON(ct string) bool {
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return false
	}
	return mt == "application/json" || (strings.HasPrefix(mt, "application/") && strings.HasSuffix(mt, "+json"))
}

// transportError turns a failed call into an *Error. The transport's own
// error is dropped: it quotes the URL, which for a chat kind is the secret.
func (c *Client) transportError(parent, call context.Context, it Integration, err error, connected bool) *Error {
	switch {
	case isRefused(err):
		if it.AllowPrivateNetwork {
			return newError(NotSent, ErrAddressRefused, "The service %q points to a link-local or cloud metadata address, which is never allowed; nothing was sent.", it.Name)
		}
		return newError(NotSent, ErrAddressRefused, "The service %q points to a private, loopback or reserved address, which it does not allow; nothing was sent.", it.Name)
	case errors.As(err, new(resolveError)) && !connected:
		return newError(NotSent, ErrUnreachable, "The address of the service %q could not be looked up; nothing was sent.", it.Name)
	}
	if perr := parent.Err(); perr != nil {
		if connected {
			return newError(Unknown, perr, "The call to the service %q was stopped before it answered; the request may have been carried out.", it.Name)
		}
		return newError(NotSent, perr, "The call to the service %q was stopped before anything was sent.", it.Name)
	}
	timedOut := call.Err() != nil || isTimeout(err)
	switch {
	case connected && timedOut:
		return newError(Unknown, ErrTimeout, "The service %q did not answer within %s; the request may have been carried out.", it.Name, c.timeout)
	case connected:
		return newError(Unknown, ErrConnection, "The connection to the service %q broke before it answered; the request may have been carried out.", it.Name)
	case timedOut:
		return newError(NotSent, ErrTimeout, "The service %q could not be reached within %s; nothing was sent.", it.Name, c.timeout)
	default:
		return newError(NotSent, ErrUnreachable, "The service %q could not be reached; nothing was sent.", it.Name)
	}
}

func isTimeout(err error) bool {
	var t interface{ Timeout() bool }
	return errors.As(err, &t) && t.Timeout()
}
