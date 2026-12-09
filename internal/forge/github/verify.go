package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// required lists the App permissions the features need, in the order the
// checklist names them.
var required = []struct {
	name, level, label string
}{
	{"issues", "write", "Issues: Read and write"},
	{"pull_requests", "write", "Pull requests: Read and write"},
	{"contents", "read", "Contents: Read-only"},
	{"metadata", "read", "Metadata: Read-only"},
}

const (
	// For an App an organization owns, the same path starts at the
	// organization's Settings; hintCredentials says so once.
	appSettingsPath = "Settings > Developer settings > GitHub Apps > your app"
	hintCredentials = "Open " + appSettingsPath + " (the organization's Settings for an App it owns). The App ID is shown at the top of the General page. " +
		"Under Credentials > Key pairs, press New key and paste the whole downloaded .pem file, including the BEGIN and END lines."
	hintInstall = "Open " + appSettingsPath + " > Install App and install it on the user or organization that owns your repositories."
)

func levelCovers(have, want string) bool {
	rank := map[string]int{"read": 1, "write": 2, "admin": 3}
	return rank[have] >= rank[want]
}

// problem turns an error into words for the checklist. Raw API messages
// stay out: they are written for developers and may name internals.
func problem(err error) (msg, hint string) {
	if rl, ok := forge.AsRateLimit(err); ok {
		return "GitHub asked this server to slow down.", "Wait until " + rl.RetryAt.UTC().Format("15:04 UTC") + " and run the check again."
	}
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "The check took too long and was stopped.", "Run the check again. If it keeps failing, check this server's network access to GitHub."
	case errors.Is(err, forge.ErrUnauthorized):
		return "GitHub did not accept the App ID and private key.", hintCredentials
	case errors.Is(err, forge.ErrForbidden):
		return "GitHub refused the request: the App lacks a permission.", "Open " + appSettingsPath + " > Permissions and events and compare them with the permissions check."
	}
	if s := statusOf(err); s != 0 {
		return fmt.Sprintf("GitHub answered with an unexpected error (HTTP %d).", s), "Run the check again later. If it persists, check GitHub's status page."
	}
	return "This server could not reach GitHub.", "Check the connection's base URL (https://api.github.com for github.com, https://<host>/api/v3 for GitHub Enterprise) and that this server can reach it through any proxy or firewall."
}

func skipped(id, why string) forge.Check {
	return forge.Check{ID: id, Message: "Not checked: " + why}
}

// VerifyConnection implements forge.Forge: the App JWT is accepted, the
// App has the permissions the features need, and it is installed
// somewhere.
func (c *Client) VerifyConnection(ctx context.Context) ([]forge.Check, error) {
	out := make([]forge.Check, 0, 3)
	app, err := c.getApp(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		msg, hint := problem(err)
		if statusOf(err) == http.StatusNotFound {
			msg, hint = "GitHub does not know an App with this App ID.", hintCredentials
		}
		return append(out, forge.Check{ID: forge.CheckCredentials, Message: msg, Hint: hint},
			skipped(forge.CheckPermissions, "the App could not sign in."),
			skipped(forge.CheckInstallations, "the App could not sign in.")), nil
	}
	name := app.Name
	if name == "" {
		name = app.Slug
	}
	out = append(out, forge.Check{ID: forge.CheckCredentials, OK: true,
		Message: fmt.Sprintf("Signed in to GitHub as the App %q.", name)})

	var missing []string
	for _, r := range required {
		if !levelCovers(app.Permissions[r.name], r.level) {
			missing = append(missing, r.label)
		}
	}
	if len(missing) == 0 {
		out = append(out, forge.Check{ID: forge.CheckPermissions, OK: true, Message: "The App has every permission OakAssistant needs."})
	} else {
		out = append(out, forge.Check{ID: forge.CheckPermissions,
			Message: "The App is missing these repository permissions: " + strings.Join(missing, ", ") + ".",
			Hint: "Open " + appSettingsPath + " > Permissions and events > Repository permissions, set them as listed and save. " +
				"Each account that installed the App must then accept the new permissions (GitHub sends the owner a request to review them)."})
	}

	inst, err := c.discoverInstallations(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	switch {
	case err != nil:
		msg, hint := problem(err)
		out = append(out, forge.Check{ID: forge.CheckInstallations, Message: msg, Hint: hint})
	case len(inst) == 0:
		out = append(out, forge.Check{ID: forge.CheckInstallations, Message: "The App is not installed on any account yet.", Hint: hintInstall})
	default:
		accounts := make([]string, 0, len(inst))
		for a := range inst {
			accounts = append(accounts, a)
		}
		slices.Sort(accounts)
		out = append(out, forge.Check{ID: forge.CheckInstallations, OK: true,
			Message: "The App is installed on: " + strings.Join(accounts, ", ") + "."})
	}
	return out, nil
}

// VerifyRepository implements forge.Forge: the App is installed on the
// owner with access to this repository, and a token narrowed to it can
// read it.
func (c *Client) VerifyRepository(ctx context.Context, repo forge.Repo) ([]forge.Check, error) {
	full := repo.FullName()
	configure := "Open " + appSettingsPath + " > Install App, click Configure next to " + repo.Owner +
		", and under Repository access choose All repositories or add " + full + "."
	id, err := c.installationFor(ctx, repo.Owner)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		msg, hint := problem(err)
		if errors.Is(err, forge.ErrNotInstalled) {
			msg, hint = "The App is not installed on "+repo.Owner+", the owner of "+full+".",
				"Open "+appSettingsPath+" > Install App and install it on "+repo.Owner+"."
		}
		return []forge.Check{{ID: forge.CheckRepoInstalled, Message: msg, Hint: hint},
			skipped(forge.CheckRepoReadable, "the App has no access to "+full+".")}, nil
	}
	tok, err := c.mintToken(ctx, id, repo.Name, permMetadataRead)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		msg, hint := problem(err)
		// GitHub refuses to narrow a token to a repository the
		// installation cannot access.
		if s := statusOf(err); s == http.StatusUnprocessableEntity || s == http.StatusNotFound {
			msg, hint = "The App is installed on "+repo.Owner+" but has no access to "+full+" (or the repository does not exist).", configure
		}
		return []forge.Check{{ID: forge.CheckRepoInstalled, Message: msg, Hint: hint},
			skipped(forge.CheckRepoReadable, "the App has no access to "+full+".")}, nil
	}
	out := []forge.Check{{ID: forge.CheckRepoInstalled, OK: true, Message: "The App is installed with access to " + full + "."}}
	_, err = c.do(ctx, request{method: http.MethodGet, url: repoPath(repo), auth: "Bearer " + tok, scope: id}, nil)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		msg, hint := problem(err)
		if errors.Is(err, forge.ErrNotFound) {
			msg, hint = "GitHub says "+full+" does not exist or the App cannot see it.", "Check the spelling of the repository name. "+configure
		}
		return append(out, forge.Check{ID: forge.CheckRepoReadable, Message: msg, Hint: hint}), nil
	}
	return append(out, forge.Check{ID: forge.CheckRepoReadable, OK: true, Message: "A read-only token for " + full + " works."}), nil
}

var orgRe = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)

// AppRegistrationURL returns the GitHub page that registers a new App with
// OakAssistant's settings filled in: no webhook (the addon polls) and the
// permissions VerifyConnection checks for. With org it registers the App
// under that organization instead of the signed-in user. baseURL is the
// connection's API base ("" for github.com).
func AppRegistrationURL(baseURL, org string) (string, error) {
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
	q := url.Values{
		"name":           {"OakAssistant"},
		"description":    {"AI-assisted pull request review, issue triage and bug enrichment, run on Oakestra."},
		"url":            {"https://github.com/robertjndw/oakestra-oakassistant"},
		"public":         {"false"},
		"webhook_active": {"false"},
	}
	for _, r := range required {
		q.Set(r.name, r.level)
	}
	return web + path + "?" + q.Encode(), nil
}
