package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

const (
	// defaultAppName is only right for whoever holds that name on GitHub:
	// App names are unique across GitHub, so everyone else needs their own.
	defaultAppName = "OakAssistant"
	// appNameSuffix follows the organization in the name suggested for an
	// App an organization owns.
	appNameSuffix = "-oakassistant"
	// maxAppNameLen is GitHub's limit for an App's name.
	maxAppNameLen  = 34
	appDescription = "AI-assisted pull request review, issue triage, bug enrichment and fixing issues through pull requests, run on Oakestra."
	appHomepage    = "https://github.com/robertjndw/oakestra-oakassistant"
)

// maxConversionBody bounds the answer to a manifest conversion, which is
// one App with a PEM key of a few KB.
const maxConversionBody = 1 << 20

var (
	orgRe = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	// The code and the state end up in a URL path and a query, so anything
	// that is not a plain token is refused instead of escaped.
	manifestCodeRe  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)
	manifestStateRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,200}$`)
)

// AppName is the name an App is registered under: name when one is given,
// else "<org>-oakassistant" for an App an organization owns (the
// organization cut so the whole fits GitHub's 34 characters) and
// "OakAssistant" otherwise. The person can still change it on GitHub's
// page, which is where GitHub says whether the name is free.
func AppName(org, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		org = strings.TrimSpace(org)
		if org == "" {
			return defaultAppName, nil
		}
		if keep := maxAppNameLen - len(appNameSuffix); len(org) > keep {
			org = strings.TrimRight(org[:keep], "-")
		}
		return org + appNameSuffix, nil
	}
	if utf8.RuneCountInString(name) > maxAppNameLen {
		return "", fmt.Errorf("name: GitHub allows at most %d characters for an App's name", maxAppNameLen)
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return "", errors.New("name: must not contain line breaks or other control characters")
	}
	return name, nil
}

// registrationPage is the GitHub page that registers a new App, under the
// signed-in user or, with org, under that organization. baseURL is the
// connection's API base ("" for github.com).
func registrationPage(baseURL, org string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	if u, err := url.Parse(base); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("base URL %q must be an http(s) URL such as %s", baseURL, DefaultBaseURL)
	}
	web, err := webBase(base)
	if err != nil {
		return "", err
	}
	path := "/settings/apps/new"
	if org = strings.TrimSpace(org); org != "" {
		if !orgRe.MatchString(org) {
			return "", fmt.Errorf("organization %q is not a valid GitHub account name", org)
		}
		path = "/organizations/" + url.PathEscape(org) + "/settings/apps/new"
	}
	return web + path, nil
}

// AppRegistrationURL returns the GitHub page that registers a new App with
// OakAssistant's settings filled in: no webhook (the addon polls) and the
// permissions VerifyConnection checks for. With org it registers the App
// under that organization instead of the signed-in user. public lets other
// accounts install it: GitHub installs a private App only on the account
// that owns it, so an App owned by an account made for the assistant needs
// it to reach an organization's repositories. baseURL is the connection's
// API base ("" for github.com) and name goes through AppName. It is the
// by-hand path: the person copies
// the App ID and a key themselves, where AppManifest gets both back.
func AppRegistrationURL(baseURL, org, name string, public bool) (string, error) {
	page, err := registrationPage(baseURL, org)
	if err != nil {
		return "", err
	}
	if name, err = AppName(org, name); err != nil {
		return "", err
	}
	q := url.Values{
		"name":           {name},
		"description":    {appDescription},
		"url":            {appHomepage},
		"public":         {strconv.FormatBool(public)},
		"webhook_active": {"false"},
	}
	for _, r := range required {
		q.Set(r.name, r.level)
	}
	return page + "?" + q.Encode(), nil
}

type hookAttributes struct {
	URL    string `json:"url"`
	Active bool   `json:"active"`
}

type appManifest struct {
	Name               string            `json:"name"`
	URL                string            `json:"url"`
	Description        string            `json:"description"`
	HookAttributes     hookAttributes    `json:"hook_attributes"`
	RedirectURL        string            `json:"redirect_url"`
	Public             bool              `json:"public"`
	DefaultPermissions map[string]string `json:"default_permissions"`
	DefaultEvents      []string          `json:"default_events"`
}

// AppManifest returns the form of GitHub's App manifest flow: posted from
// a browser it shows one page with a "Create GitHub App" button and then
// sends the browser to redirectURL with ?code=...&state=..., and
// ConvertManifest turns that code into the App's id and private key. The
// App gets the same settings as AppRegistrationURL gives it; org, name,
// public and baseURL mean the same. redirectURL only has to work in the admin's
// browser, GitHub never calls it, so the addon needs no inbound address.
func AppManifest(baseURL, org, name string, public bool, redirectURL, state string) (forge.RegistrationForm, error) {
	page, err := registrationPage(baseURL, org)
	if err != nil {
		return forge.RegistrationForm{}, err
	}
	if name, err = AppName(org, name); err != nil {
		return forge.RegistrationForm{}, err
	}
	// GitHub appends its own query to the redirect URL; one that has a
	// query or a fragment already is not worth finding out about.
	if u, err := url.Parse(redirectURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return forge.RegistrationForm{}, errors.New("redirect URL must be an http(s) URL without query or fragment")
	}
	if !manifestStateRe.MatchString(state) {
		return forge.RegistrationForm{}, errors.New("state must be 16 to 200 letters, digits, '-' or '_'")
	}
	perms := make(map[string]string, len(required))
	for _, r := range required {
		perms[r.name] = r.level
	}
	m, err := json.Marshal(appManifest{
		Name: name, URL: appHomepage, Description: appDescription,
		// The addon polls, so the webhook is off. GitHub's default for
		// "active" is on and an active webhook needs a URL, so the object
		// is sent in full; nothing is ever delivered to its URL.
		HookAttributes:     hookAttributes{URL: appHomepage, Active: false},
		RedirectURL:        redirectURL,
		Public:             public,
		DefaultPermissions: perms,
		DefaultEvents:      []string{},
	})
	if err != nil {
		return forge.RegistrationForm{}, err
	}
	return forge.RegistrationForm{URL: page + "?state=" + url.QueryEscape(state), Manifest: string(m)}, nil
}

// RegisteredApp is what GitHub hands out for the code of a finished
// manifest flow. PrivateKey is a secret: it goes to the connection store
// and nowhere else.
type RegisteredApp struct {
	AppID      string
	Slug       string
	Name       string
	PrivateKey []byte
}

// ConvertManifest exchanges the code GitHub appended to the redirect URL
// of an AppManifest for the App it created. GitHub accepts a code once and
// for an hour, without any credentials: the code is the secret. A code
// GitHub does not accept (used, expired, made up) is forge.ErrNotFound.
// hc is nil for the driver's default client. No error carries the code or
// anything from the answer's body.
func ConvertManifest(ctx context.Context, hc *http.Client, baseURL, code string) (RegisteredApp, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	if u, err := url.Parse(base); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return RegisteredApp{}, fmt.Errorf("base URL %q must be an http(s) URL such as %s", baseURL, DefaultBaseURL)
	}
	const path = "/app-manifests/{code}/conversions"
	if !manifestCodeRe.MatchString(code) {
		return RegisteredApp{}, &apiError{Status: http.StatusNotFound, Method: http.MethodPost, Path: path}
	}
	if hc == nil {
		hc = defaultHTTPClient()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/app-manifests/"+code+"/conversions", http.NoBody)
	if err != nil {
		return RegisteredApp{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", userAgent)
	resp, err := hc.Do(req)
	if err != nil {
		// url.Error repeats the URL, and this one holds the code.
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return RegisteredApp{}, fmt.Errorf("github: POST %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxConversionBody+1))
	if err != nil {
		return RegisteredApp{}, fmt.Errorf("github: POST %s: %w", path, err)
	}
	if len(data) > maxConversionBody {
		return RegisteredApp{}, fmt.Errorf("github: POST %s: %w", path, errTooLarge)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		status := resp.StatusCode
		// GitHub answers 422 as well as 404 for a code it does not take;
		// callers only need to know the code is spent.
		if status == http.StatusUnprocessableEntity {
			status = http.StatusNotFound
		}
		return RegisteredApp{}, &apiError{Status: status, Method: http.MethodPost, Path: path}
	}
	var out struct {
		ID   int64  `json:"id"`
		Slug string `json:"slug"`
		Name string `json:"name"`
		PEM  string `json:"pem"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.ID <= 0 || strings.TrimSpace(out.PEM) == "" {
		return RegisteredApp{}, fmt.Errorf("github: POST %s: the answer holds no App id and key", path)
	}
	return RegisteredApp{AppID: strconv.FormatInt(out.ID, 10), Slug: out.Slug, Name: out.Name,
		PrivateKey: []byte(strings.TrimSpace(out.PEM))}, nil
}
