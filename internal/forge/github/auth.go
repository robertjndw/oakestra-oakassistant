package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

const (
	// GitHub rejects App JWTs that live longer than ten minutes. iat is
	// backdated a minute against clock drift.
	jwtBackdate = time.Minute
	jwtLifetime = 9 * time.Minute
	// jwtReuse leaves the cached JWT a minute of headroom before exp.
	jwtReuse = 8 * time.Minute
	// tokenMargin retires an installation token this long before it
	// expires, so a clone or a long poll never starts with a token that
	// dies halfway.
	tokenMargin = 5 * time.Minute
	// rediscoverEvery limits installation lookups for an owner the App is
	// not installed on, which would otherwise cost one request per poll.
	rediscoverEvery = time.Minute
	maxInstallPages = 10
)

// parsePrivateKey accepts the PKCS#1 PEM GitHub hands out and PKCS#8,
// which some key tooling converts it to.
func parsePrivateKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	invalid := errors.New("private_key: must be the RSA .pem file GitHub generated for the App")
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, invalid
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, invalid
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, invalid
	}
	return rk, nil
}

// signJWT builds the RS256 App JWT by hand; the three claims GitHub reads
// do not justify a JWT dependency.
func signJWT(key *rsa.PrivateKey, appID string, now time.Time) (string, error) {
	header := `{"alg":"RS256","typ":"JWT"}`
	claims, err := json.Marshal(map[string]any{
		"iat": now.Add(-jwtBackdate).Unix(),
		"exp": now.Add(jwtLifetime).Unix(),
		"iss": appID,
	})
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString([]byte(header)) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("github: sign App JWT: %w", err)
	}
	return signing + "." + enc.EncodeToString(sig), nil
}

func (c *Client) appJWT() (string, error) {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.jwt != "" && now.Before(c.jwtExpires) {
		return c.jwt, nil
	}
	tok, err := signJWT(c.key, c.appID, now)
	if err != nil {
		return "", err
	}
	c.jwt, c.jwtExpires = tok, now.Add(jwtReuse)
	return tok, nil
}

// appRequest is a request authenticated as the App itself.
func (c *Client) appRequest(ctx context.Context, method, path string, body, out any) (*response, error) {
	tok, err := c.appJWT()
	if err != nil {
		return nil, err
	}
	return c.do(ctx, request{method: method, url: path, auth: "Bearer " + tok, body: body}, out)
}

type appInfo struct {
	Slug        string            `json:"slug"`
	Name        string            `json:"name"`
	Permissions map[string]string `json:"permissions"`
}

func (c *Client) getApp(ctx context.Context) (appInfo, error) {
	var a appInfo
	if _, err := c.appRequest(ctx, http.MethodGet, "/app", nil, &a); err != nil {
		return appInfo{}, err
	}
	if a.Slug != "" {
		c.mu.Lock()
		c.self = &forge.User{Login: a.Slug + "[bot]", Bot: true}
		changed := c.slug != a.Slug
		c.slug = a.Slug
		c.mu.Unlock()
		if changed && c.saveSlug != nil {
			if err := c.saveSlug(ctx, a.Slug); err != nil {
				c.log.Warn("github: cannot save app slug", "err", err)
			}
		}
	}
	return a, nil
}

// Self implements forge.Forge. An App acts as "<slug>[bot]", which is
// the login on its comments and reviews.
func (c *Client) Self(ctx context.Context) (forge.User, error) {
	c.mu.Lock()
	s := c.self
	c.mu.Unlock()
	if s != nil {
		return *s, nil
	}
	a, err := c.getApp(ctx)
	if err != nil {
		return forge.User{}, err
	}
	if a.Slug == "" {
		return forge.User{}, errors.New("github: GET /app returned no slug")
	}
	return forge.User{Login: a.Slug + "[bot]", Bot: true}, nil
}

type installation struct {
	ID      int64 `json:"id"`
	Account struct {
		Login string `json:"login"`
	} `json:"account"`
}

// discoverInstallations lists every installation of the App, replaces the
// cache and persists it.
func (c *Client) discoverInstallations(ctx context.Context) (map[string]int64, error) {
	tok, err := c.appJWT()
	if err != nil {
		return nil, err
	}
	found := map[string]int64{}
	_, err = c.paginate(ctx, request{method: http.MethodGet, url: "/app/installations?per_page=100", auth: "Bearer " + tok},
		maxInstallPages, func(body []byte) (bool, error) {
			var items []installation
			if err := json.Unmarshal(body, &items); err != nil {
				return false, err
			}
			for _, it := range items {
				if it.Account.Login != "" {
					found[it.Account.Login] = it.ID
				}
			}
			return true, nil
		})
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.inst = make(map[string]int64, len(found))
	for k, v := range found {
		c.inst[strings.ToLower(k)] = v
	}
	c.instChecked = c.now()
	c.mu.Unlock()
	if c.save != nil {
		if err := c.save(ctx, maps.Clone(found)); err != nil {
			c.log.Warn("github: cannot save installation ids", "err", err)
		}
	}
	return found, nil
}

// installationFor returns the installation on owner, rediscovering once a
// minute at most when the cache does not know the owner.
func (c *Client) installationFor(ctx context.Context, owner string) (int64, error) {
	key := strings.ToLower(owner)
	c.mu.Lock()
	id, ok := c.inst[key]
	recent := !c.instChecked.IsZero() && c.now().Sub(c.instChecked) < rediscoverEvery
	c.mu.Unlock()
	if ok {
		return id, nil
	}
	if !recent {
		if _, err := c.discoverInstallations(ctx); err != nil {
			return 0, err
		}
		c.mu.Lock()
		id, ok = c.inst[key]
		c.mu.Unlock()
		if ok {
			return id, nil
		}
	}
	return 0, fmt.Errorf("github: App has no installation on %q: %w", owner, forge.ErrNotInstalled)
}

type cachedToken struct {
	token   string
	expires time.Time
}

// perms is a GitHub App permission set, name to "read" or "write".
type perms map[string]string

func (p perms) key() string {
	names := slices.Sorted(maps.Keys(p))
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = n + ":" + p[n]
	}
	return strings.Join(parts, ",")
}

// mintToken returns an installation token narrowed to repoName (all of the
// installation's repositories when "") and p, minting one when the cache
// has none that lives long enough.
func (c *Client) mintToken(ctx context.Context, instID int64, repoName string, p perms) (string, error) {
	key := strconv.FormatInt(instID, 10) + "|" + strings.ToLower(repoName) + "|" + p.key()
	now := c.now()
	c.mu.Lock()
	ct, ok := c.tokens[key]
	c.mu.Unlock()
	if ok && now.Add(tokenMargin).Before(ct.expires) {
		return ct.token, nil
	}
	body := map[string]any{"permissions": p}
	if repoName != "" {
		body["repositories"] = []string{repoName}
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if _, err := c.appRequest(ctx, http.MethodPost, "/app/installations/"+strconv.FormatInt(instID, 10)+"/access_tokens", body, &out); err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", errors.New("github: installation token response carried no token")
	}
	c.mu.Lock()
	for k, v := range c.tokens {
		if !now.Before(v.expires) {
			delete(c.tokens, k)
		}
	}
	c.tokens[key] = cachedToken{token: out.Token, expires: out.ExpiresAt}
	c.mu.Unlock()
	return out.Token, nil
}

// repoToken is the token for one repository with p.
func (c *Client) repoToken(ctx context.Context, repo forge.Repo, p perms) (token string, installationID int64, err error) {
	id, err := c.installationFor(ctx, repo.Owner)
	if err != nil {
		return "", 0, err
	}
	tok, err := c.mintToken(ctx, id, repo.Name, p)
	if err != nil {
		return "", 0, err
	}
	return tok, id, nil
}

// repoRequest builds a request authenticated with a token for repo and p.
func (c *Client) repoRequest(ctx context.Context, repo forge.Repo, p perms, method, path string, body any) (request, error) {
	tok, id, err := c.repoToken(ctx, repo, p)
	if err != nil {
		return request{}, err
	}
	return request{method: method, url: path, auth: "Bearer " + tok, scope: id, body: body}, nil
}

// repoDo is repoRequest plus do.
func (c *Client) repoDo(ctx context.Context, repo forge.Repo, p perms, method, path string, body, out any) (*response, error) {
	r, err := c.repoRequest(ctx, repo, p, method, path, body)
	if err != nil {
		return nil, err
	}
	return c.do(ctx, r, out)
}

// Permission sets per kind of call. Metadata read comes with every
// installation token, so it is only named where nothing else is needed.
var (
	permIssuesRead    = perms{"issues": "read"}
	permPullsRead     = perms{"pull_requests": "read"}
	permCommentsRead  = perms{"issues": "read", "pull_requests": "read"}
	permMetadataRead  = perms{"metadata": "read"}
	permContentsRead  = perms{"contents": "read"}
	permContentsWrite = perms{"contents": "write"}
	permPullsWrite    = perms{"pull_requests": "write"}
	permIssuesWrite   = perms{"issues": "write"}
	permSubjectWrite  = func(s forge.Subject) perms {
		if s.Pull {
			return permPullsWrite
		}
		return permIssuesWrite
	}
)
