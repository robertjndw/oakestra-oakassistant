package integrations

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Limits of the stored fields.
const (
	maxNameLen       = 100
	maxURLLen        = 2048
	maxSecretLen     = 8192
	maxUsernameLen   = 256
	maxHeaderNameLen = 100
)

// FieldError is a validation problem: the field it is about (as the admin
// API names it) and a plain sentence fragment, such as "must be an http(s)
// URL". It never quotes a secret.
type FieldError struct {
	Field   string
	Message string
}

func (e *FieldError) Error() string { return e.Field + ": " + e.Message }

func fieldErrorf(field, format string, args ...any) *FieldError {
	return &FieldError{Field: field, Message: fmt.Sprintf(format, args...)}
}

// nameRe keeps names easy to write into a workflow: a template names an
// integration, so spaces and markup would only invite quoting trouble.
var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// values is an integration's state while it is being validated.
type values struct {
	Name, BaseURL, Username, HeaderName, Secret string
	Kind                                        Kind
	Auth                                        Auth
	AllowPrivate                                bool
}

// normalize checks v and brings it into its stored shape. withSecret says
// whether v.Secret was given; without it the secret's own checks are left
// to the caller, which knows what is stored. For a chat kind with the
// secret, BaseURL becomes the webhook's scheme and host.
func (v *values) normalize(withSecret bool) error {
	if !nameRe.MatchString(v.Name) {
		return fieldErrorf("name", "must be 1 to %d letters, digits, dots, hyphens or underscores, starting with a letter or digit", maxNameLen)
	}
	if !v.Kind.valid() {
		return fieldErrorf("kind", "must be http, slack, mattermost or discord")
	}
	if v.Auth == "" {
		v.Auth = AuthNone
	}
	if !v.Auth.valid() {
		return fieldErrorf("auth", "must be none, bearer, basic or header")
	}
	if v.Kind.IsChat() {
		return v.normalizeChat(withSecret)
	}

	base, err := checkBaseURL(v.BaseURL)
	if err != nil {
		return err
	}
	v.BaseURL = base
	switch v.Auth {
	case AuthBasic:
		if v.Username == "" || len(v.Username) > maxUsernameLen || strings.ContainsRune(v.Username, ':') || hasControl(v.Username) {
			return fieldErrorf("username", "is required for basic authentication: up to %d characters, without a colon or control characters", maxUsernameLen)
		}
	case AuthNone, AuthBearer, AuthHeader:
		if v.Username != "" {
			return fieldErrorf("username", "is only used for basic authentication")
		}
	}
	switch v.Auth {
	case AuthHeader:
		if len(v.HeaderName) > maxHeaderNameLen || !isToken(v.HeaderName) {
			return fieldErrorf("header_name", "is required for header authentication: the name of one HTTP header, such as X-API-Key")
		}
		if reservedHeader(v.HeaderName) {
			return fieldErrorf("header_name", "cannot be %s, which the client sets itself", v.HeaderName)
		}
	case AuthNone, AuthBearer, AuthBasic:
		if v.HeaderName != "" {
			return fieldErrorf("header_name", "is only used for header authentication")
		}
	}
	if !withSecret {
		return nil
	}
	switch {
	case v.Auth == AuthNone && v.Secret != "":
		return fieldErrorf("secret", "is not used without authentication")
	case v.Auth != AuthNone && v.Secret == "":
		return fieldErrorf("secret", "is required for %s authentication", v.Auth)
	case len(v.Secret) > maxSecretLen:
		return fieldErrorf("secret", "must be at most %d bytes", maxSecretLen)
	case v.Auth != AuthBasic && hasControl(v.Secret):
		// It goes into a header as it is; a line break there would end the
		// header and start another.
		return fieldErrorf("secret", "cannot contain line breaks or other control characters")
	}
	return nil
}

func (v *values) normalizeChat(withSecret bool) error {
	if v.Auth != AuthNone {
		return fieldErrorf("auth", "must be none for %s integrations: the webhook URL is the credential", v.Kind)
	}
	if v.Username != "" {
		return fieldErrorf("username", "is not used for %s integrations", v.Kind)
	}
	if v.HeaderName != "" {
		return fieldErrorf("header_name", "is not used for %s integrations", v.Kind)
	}
	if !withSecret {
		return nil
	}
	u, err := checkWebhookURL(v.Secret)
	if err != nil {
		return err
	}
	v.BaseURL = u.Scheme + "://" + u.Host
	return nil
}

// checkBaseURL accepts an http(s) origin with an optional base path and
// returns it without a trailing slash. The path is restricted to plain
// characters, so the prefix check in the client cannot be fooled by an
// encoding of the base path itself.
func checkBaseURL(s string) (string, error) {
	const msg = "must be an http(s) URL such as https://api.example.com/v1, without user name, query or fragment"
	if s == "" || len(s) > maxURLLen || hasControl(s) || strings.ContainsAny(s, "\\ ") {
		return "", fieldErrorf("base_url", msg)
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" ||
		u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(s, "#") {
		return "", fieldErrorf("base_url", msg)
	}
	if !basePathRe.MatchString(u.EscapedPath()) || u.RawPath != "" {
		return "", fieldErrorf("base_url", "has a path with characters or segments that are not allowed; use plain path segments such as /api/v1")
	}
	for seg := range strings.SplitSeq(strings.Trim(u.Path, "/"), "/") {
		if seg == "." || seg == ".." {
			return "", fieldErrorf("base_url", "cannot contain . or .. segments")
		}
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	return strings.TrimRight(u.String(), "/"), nil
}

var basePathRe = regexp.MustCompile(`^(/[A-Za-z0-9._~!$&'()*+,;=:@-]+)*/?$`)

// checkWebhookURL accepts a chat service's incoming webhook URL. It is
// sealed as it is; the checks only make sure the client can send to it
// without leaving the host it names.
func checkWebhookURL(s string) (*url.URL, error) {
	const msg = "must be the incoming webhook URL the chat service gave you, an http(s) URL without user name or fragment"
	if s == "" {
		return nil, fieldErrorf("secret", "is required: the incoming webhook URL")
	}
	if len(s) > maxURLLen || hasControl(s) || strings.ContainsAny(s, "\\ #") {
		return nil, fieldErrorf("secret", msg)
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" ||
		u.User != nil || u.Opaque != "" || u.Fragment != "" {
		return nil, fieldErrorf("secret", msg)
	}
	for seg := range strings.SplitSeq(u.Path, "/") {
		if seg == "." || seg == ".." {
			return nil, fieldErrorf("secret", msg)
		}
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	return u, nil
}

// sameOrigin reports whether two URLs share scheme, host and port, the
// unit a stored secret is bound to. A missing port is the scheme's default.
func sameOrigin(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Hostname(), ub.Hostname()) && port(ua) == port(ub)
}

func port(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

// hasControl reports ASCII control characters and DEL, tab included.
func hasControl(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// isToken reports whether s is an HTTP token (RFC 9110), the shape of a
// header name.
func isToken(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0:
		default:
			return false
		}
	}
	return true
}
