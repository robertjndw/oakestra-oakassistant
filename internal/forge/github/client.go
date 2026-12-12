package github

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// DefaultBaseURL is the REST API of github.com. GitHub Enterprise Server
// serves it at https://<host>/api/v3.
const DefaultBaseURL = "https://api.github.com"

const (
	apiVersion = "2022-11-28"
	userAgent  = "oakassistant"
	// maxBody bounds a response; the largest ones are pages of 100 pull
	// request files with their patches. A larger answer is an error
	// (errTooLarge), never a truncated body.
	maxBody = 16 << 20
	// maxEchoed bounds how much of GitHub's error message ends up in our
	// errors, which reach logs and the dashboard.
	maxEchoed = 200
)

// Driver builds GitHub Forges for forge.NewFactory.
var Driver forge.Driver = driver{}

type driver struct{}

// Validate checks the base URL, the numeric App id and the RSA key without
// calling GitHub.
func (driver) Validate(c forge.Connection, privateKey []byte) error {
	_, err := parseConnection(c, privateKey)
	return err
}

// InstallURL is where the App is installed on an account:
// <web base>/apps/<slug>/installations/new, with the web base derived from
// the API base like the registration link does.
func (driver) InstallURL(c forge.Connection) string {
	if c.AppSlug == "" {
		return ""
	}
	web, err := webBase(strings.TrimRight(cmp.Or(strings.TrimSpace(c.BaseURL), DefaultBaseURL), "/"))
	if err != nil {
		return ""
	}
	return web + "/apps/" + url.PathEscape(c.AppSlug) + "/installations/new"
}

// New builds a Forge for c.
func (driver) New(c forge.Connection, privateKey []byte, s forge.Settings) (forge.Forge, error) {
	return New(c, privateKey, s)
}

type parsed struct {
	api    string
	appID  string
	key    *rsa.PrivateKey
	handle string
}

func parseConnection(c forge.Connection, privateKey []byte) (parsed, error) {
	base := strings.TrimRight(cmp.Or(strings.TrimSpace(c.BaseURL), DefaultBaseURL), "/")
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" {
		return parsed{}, fmt.Errorf("base_url: %q must be an http(s) URL such as %s", c.BaseURL, DefaultBaseURL)
	}
	appID := strings.TrimSpace(c.AppID)
	if n, err := strconv.ParseInt(appID, 10, 64); err != nil || n <= 0 {
		return parsed{}, errors.New("app_id: must be the numeric App ID from the App's settings page")
	}
	// The handle is only ever compared with logins GitHub reports, so one
	// that is no GitHub login matches nobody instead of making the
	// connection unusable.
	handle := strings.TrimSpace(c.Handle)
	key, err := parsePrivateKey(privateKey)
	if err != nil {
		return parsed{}, err
	}
	return parsed{api: base, appID: appID, key: key, handle: handle}, nil
}

// Client is the GitHub implementation of forge.Forge for one GitHub App
// connection.
type Client struct {
	connID string
	// slug is the App's slug as last seen or stored; guarded by mu.
	slug     string
	saveSlug func(context.Context, string) error
	api      string
	appID    string
	key      *rsa.PrivateKey
	handle   string
	hc       *http.Client
	save     func(context.Context, map[string]int64) error
	log      *slog.Logger
	now      func() time.Time

	// reqMu serializes round trips: GitHub asks integrations not to send
	// concurrent requests for one installation, and its secondary limits
	// punish bursts.
	reqMu sync.Mutex

	mu          sync.Mutex
	jwt         string
	jwtExpires  time.Time
	inst        map[string]int64 // lower-case account login
	instChecked time.Time
	tokens      map[string]cachedToken
	blocked     map[int64]*forge.RateLimitError // by installation, 0 is the App itself
	self        *forge.User

	// bodyCap is maxBody; tests lower it.
	bodyCap int
}

var _ forge.Forge = (*Client)(nil)

// New returns a Client for connection c.
func New(c forge.Connection, privateKey []byte, s forge.Settings) (*Client, error) {
	p, err := parseConnection(c, privateKey)
	if err != nil {
		return nil, err
	}
	hc := s.HTTPClient
	if hc == nil {
		hc = defaultHTTPClient()
	}
	log := s.Logger
	if log == nil {
		log = slog.Default()
	}
	inst := make(map[string]int64, len(c.Installations))
	for k, v := range c.Installations {
		inst[strings.ToLower(k)] = v
	}
	return &Client{connID: c.ID, slug: c.AppSlug, saveSlug: s.SaveAppSlug, api: p.api, appID: p.appID, key: p.key, handle: p.handle, hc: hc, save: s.SaveInstallations,
		log: log, now: time.Now, inst: inst, tokens: map[string]cachedToken{}, blocked: map[int64]*forge.RateLimitError{},
		bodyCap: maxBody}, nil
}

func defaultHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 60 * time.Second,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConns:          10,
		},
	}
}

// Kind implements forge.Forge.
func (c *Client) Kind() forge.Kind { return forge.KindGitHub }

// Capabilities implements forge.Forge. GitHub does not let anyone request
// a review from an App's bot account, so review requests only work through
// the handle, an ordinary account people can request.
func (c *Client) Capabilities() forge.Capabilities {
	return forge.Capabilities{InlineReviews: true, RequestChanges: true, HTMLMarkers: true,
		RepoScopedTokens: true, ConditionalRequests: true, Reactions: true, ReviewRequests: c.handle != ""}
}

// Handle implements forge.Forge.
func (c *Client) Handle() string { return c.handle }

// request is one REST call. url is absolute (pagination links) or a path
// below the API base.
type request struct {
	method string
	url    string
	auth   string // full Authorization value; never logged
	scope  int64  // installation id for rate limit bookkeeping, 0 for the App
	body   any
	accept string
	etag   string
}

type response struct {
	status int
	header http.Header
	body   []byte
}

// apiError is a non-2xx answer. It unwraps to the forge sentinel for its
// status so callers stay forge-neutral.
type apiError struct {
	Status  int
	Method  string
	Path    string
	Message string
}

func (e *apiError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("github: %s %s: HTTP %d: %s", e.Method, e.Path, e.Status, e.Message)
	}
	return fmt.Sprintf("github: %s %s: HTTP %d", e.Method, e.Path, e.Status)
}

func (e *apiError) Unwrap() error {
	switch e.Status {
	case http.StatusUnauthorized:
		return forge.ErrUnauthorized
	case http.StatusForbidden:
		// GitHub words this "This GitHub App has been suspended" and
		// "This installation has been suspended".
		if strings.Contains(strings.ToLower(e.Message), "suspended") {
			return forge.ErrSuspended
		}
		return forge.ErrForbidden
	case http.StatusNotFound:
		return forge.ErrNotFound
	case http.StatusUnprocessableEntity:
		return forge.ErrInvalid
	}
	if e.Status >= 500 {
		return forge.ErrUnavailable
	}
	return nil
}

func statusOf(err error) int {
	if e, ok := errors.AsType[*apiError](err); ok {
		return e.Status
	}
	return 0
}

func (c *Client) abs(u string) string {
	if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		return u
	}
	return c.api + u
}

// send makes one request. A 304 is returned as a response, not an error.
func (c *Client) send(ctx context.Context, r request) (*response, error) {
	if err := c.checkBlocked(r.scope); err != nil {
		return nil, err
	}
	var body io.Reader
	if r.body != nil {
		b, err := json.Marshal(r.body)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	full := c.abs(r.url)
	req, err := http.NewRequestWithContext(ctx, r.method, full, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", cmp.Or(r.accept, "application/vnd.github+json"))
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", userAgent)
	if r.auth != "" {
		req.Header.Set("Authorization", r.auth)
	}
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.etag != "" {
		req.Header.Set("If-None-Match", r.etag)
	}

	c.reqMu.Lock()
	resp, err := c.hc.Do(req)
	var data []byte
	if err == nil {
		data, err = io.ReadAll(io.LimitReader(resp.Body, int64(c.bodyCap)+1))
		_ = resp.Body.Close()
		if err == nil && len(data) > c.bodyCap {
			err = errTooLarge
		}
	}
	c.reqMu.Unlock()
	path := req.URL.Path
	if errors.Is(err, errTooLarge) {
		return nil, fmt.Errorf("github: %s %s: %w", r.method, path, err)
	}
	if err != nil {
		// url.Error repeats the URL, which carries no secret, but keep
		// only the cause so the message stays short.
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return nil, fmt.Errorf("github: %s %s: %w", r.method, path, err)
	}
	out := &response{status: resp.StatusCode, header: resp.Header, body: data}
	if rl := c.rateLimit(out); rl != nil {
		c.block(r.scope, rl)
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
			return nil, rl
		}
	}
	if out.status == http.StatusNotModified || (out.status >= 200 && out.status < 300) {
		return out, nil
	}
	e := &apiError{Status: out.status, Method: r.method, Path: path}
	var m struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &m) == nil {
		e.Message = truncate(m.Message, maxEchoed)
	}
	return nil, e
}

// rateLimit reads the limit headers. A 403 or 429 with Retry-After is a
// secondary limit; a 403 or 429 with no budget left, or any answer that
// spent the last request, is the primary limit until X-RateLimit-Reset.
func (c *Client) rateLimit(r *response) *forge.RateLimitError {
	now := c.now()
	limited := r.status == http.StatusForbidden || r.status == http.StatusTooManyRequests
	if limited {
		if s := r.header.Get("Retry-After"); s != "" {
			secs, err := strconv.Atoi(strings.TrimSpace(s))
			if err != nil || secs < 0 {
				secs = 60
			}
			return &forge.RateLimitError{RetryAt: now.Add(time.Duration(secs) * time.Second), Secondary: true}
		}
	}
	if r.header.Get("X-RateLimit-Remaining") == "0" {
		reset := now.Add(time.Minute)
		if n, err := strconv.ParseInt(r.header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			reset = time.Unix(n, 0)
		}
		return &forge.RateLimitError{RetryAt: reset}
	}
	// GitHub documents secondary limits that come without Retry-After;
	// the documented advice is to wait at least a minute.
	if limited && bytes.Contains(bytes.ToLower(r.body), []byte("secondary rate limit")) {
		return &forge.RateLimitError{RetryAt: now.Add(time.Minute), Secondary: true}
	}
	return nil
}

func (c *Client) block(scope int64, rl *forge.RateLimitError) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cur, ok := c.blocked[scope]; !ok || cur.RetryAt.Before(rl.RetryAt) {
		cp := *rl
		c.blocked[scope] = &cp
	}
}

// checkBlocked fails fast while a limit is in force, so a poll does not
// spend requests that GitHub would refuse (and count against secondary
// limits).
func (c *Client) checkBlocked(scope int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	rl, ok := c.blocked[scope]
	if !ok {
		return nil
	}
	if !c.now().Before(rl.RetryAt) {
		delete(c.blocked, scope)
		return nil
	}
	cp := *rl
	return &cp
}

// do sends r and decodes a JSON body into out.
func (c *Client) do(ctx context.Context, r request, out any) (*response, error) {
	resp, err := c.send(ctx, r)
	if err != nil {
		return nil, err
	}
	if out != nil && resp.status != http.StatusNotModified && len(resp.body) > 0 {
		if err := json.Unmarshal(resp.body, out); err != nil {
			return nil, fmt.Errorf("github: decode %s: %w", r.method, err)
		}
	}
	return resp, nil
}

var linkNextRe = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

// nextLink returns the rel="next" URL. The Authorization header goes with
// every page, so a link to another origin is an error, not a redirect to
// follow.
func (c *Client) nextLink(h http.Header) (string, error) {
	m := linkNextRe.FindStringSubmatch(h.Get("Link"))
	if m == nil {
		return "", nil
	}
	if !sameOrigin(m[1], c.api) {
		return "", errors.New("github: pagination link points to another host")
	}
	return m[1], nil
}

func sameOrigin(a, b string) bool {
	ua, err1 := url.Parse(a)
	ub, err2 := url.Parse(b)
	return err1 == nil && err2 == nil && ua.Scheme == ub.Scheme && strings.EqualFold(ua.Host, ub.Host)
}

// errTooLarge: an answer was larger than bodyCap. A cut body is never
// handed to the decoder: it would fail the same way on every poll.
var errTooLarge = errors.New("answer larger than the response cap")

// pageResult is what paginate learned besides the items.
type pageResult struct {
	notModified bool
	etag        string
	truncated   bool
	// skipped counts items left out because one alone was too large.
	skipped int
}

// paginate fetches up to maxPages pages starting at first. each decodes
// one page and returns false to stop early. Only the first page carries
// the ETag: GitHub's answer to it decides whether anything changed.
//
// A page larger than the response cap is fetched again from the same
// position in smaller pages (paginateSmaller), so one page full of huge
// comments never wedges a listing.
func (c *Client) paginate(ctx context.Context, first request, maxPages int, each func(body []byte) (more bool, err error)) (pageResult, error) {
	var res pageResult
	r := first
	for page := 0; ; page++ {
		resp, err := c.send(ctx, r)
		if errors.Is(err, errTooLarge) {
			return c.paginateSmaller(ctx, r, maxPages, res, each, err)
		}
		if err != nil {
			return res, err
		}
		if page == 0 {
			res.etag = resp.header.Get("ETag")
			if resp.status == http.StatusNotModified {
				res.notModified = true
				res.etag = cmp.Or(res.etag, first.etag)
				return res, nil
			}
		}
		more, err := each(resp.body)
		if err != nil {
			return res, err
		}
		next, err := c.nextLink(resp.header)
		if err != nil {
			return res, err
		}
		if !more || next == "" {
			return res, nil
		}
		if page+1 >= maxPages {
			res.truncated = true
			return res, nil
		}
		r.url, r.etag = next, ""
	}
}

// paginateSmaller continues a listing whose page r was too large: from the
// same position it halves per_page until a page fits, down to one item,
// and skips (and counts) an item that does not fit alone. It grows the
// page again once the position allows, and stops after maxPages pages'
// worth of items, like paginate. Listings without per_page and page
// numbers cannot be resumed this way and fail with tooLarge.
func (c *Client) paginateSmaller(ctx context.Context, r request, maxPages int, res pageResult, each func(body []byte) (bool, error), tooLarge error) (pageResult, error) {
	u, err := url.Parse(c.abs(r.url))
	if err != nil {
		return res, tooLarge
	}
	q := u.Query()
	per, _ := strconv.Atoi(q.Get("per_page"))
	if per <= 0 {
		return res, tooLarge
	}
	pg, _ := strconv.Atoi(q.Get("page"))
	offset := (max(pg, 1) - 1) * per
	// Page numbers only address offset when it is a multiple of the page
	// size, so sizes are powers of two that divide it: halving keeps that
	// true, and growing only happens once the offset allows it.
	top := 1
	for top*2 <= per {
		top *= 2
	}
	size := top
	if top == per {
		size = max(1, top/2)
	}
	for size > 1 && offset%size != 0 {
		size /= 2
	}
	limit := maxPages * per
	r.etag = ""
	for {
		if offset >= limit {
			res.truncated = true
			return res, nil
		}
		if size < 1 {
			c.log.Warn("github: skipping a listed item larger than the response cap", "path", u.Path, "position", offset)
			res.skipped++
			offset, size = offset+1, 1
			continue
		}
		q.Set("per_page", strconv.Itoa(size))
		q.Set("page", strconv.Itoa(offset/size+1))
		u.RawQuery = q.Encode()
		r.url = u.String()
		resp, err := c.send(ctx, r)
		if errors.Is(err, errTooLarge) {
			size /= 2
			continue
		}
		if err != nil {
			return res, err
		}
		var items []json.RawMessage
		if err := json.Unmarshal(resp.body, &items); err != nil {
			return res, fmt.Errorf("github: decode %s: %w", u.Path, err)
		}
		more, err := each(resp.body)
		if err != nil || !more || len(items) < size {
			return res, err
		}
		offset += len(items)
		if size < top && offset%(2*size) == 0 {
			size *= 2
		}
	}
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func repoPath(r forge.Repo) string {
	return "/repos/" + url.PathEscape(r.Owner) + "/" + url.PathEscape(r.Name)
}
