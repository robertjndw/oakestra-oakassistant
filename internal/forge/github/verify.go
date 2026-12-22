package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// required lists the App permissions the step types need, in the order the
// checklist names them, as a new App is registered with them. core is the
// level pull request review, triage and bug enrichment get by with: Apps
// registered before fixing issues existed have contents read-only, and
// they keep working for everything else until the owner grants write.
var required = []struct {
	name, level, label, core string
}{
	{"issues", "write", "Issues: Read and write", "write"},
	{"pull_requests", "write", "Pull requests: Read and write", "write"},
	{"contents", "write", "Contents: Read and write", "read"},
	{"metadata", "read", "Metadata: Read-only", "read"},
}

// hintFixPermission says how an App gets the permission fixing issues
// needs on top of the others.
const hintFixPermission = "To use it, open " + appSettingsPath + " > Permissions and events > Repository permissions, set Contents to Read and write and save; " +
	"each account that installed the App must then accept the new permission (GitHub sends the owner a request to review it)."

// fixOnly lists the permissions p lacks that only fixing issues needs.
func fixOnly(p map[string]string) []string {
	var out []string
	for _, r := range required {
		if levelCovers(p[r.name], r.core) && !levelCovers(p[r.name], r.level) {
			out = append(out, r.label)
		}
	}
	return out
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
	return "This server could not reach GitHub.", "Check the account's base URL (https://api.github.com for github.com, https://<host>/api/v3 for GitHub Enterprise) and that this server can reach it through any proxy or firewall."
}

func skipped(id, why string) forge.Check {
	return forge.Check{ID: id, Message: "Not checked: " + why}
}

// VerifyConnection implements forge.Forge: the App JWT is accepted, the
// App has the permissions the step types need, and it is installed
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
		if !levelCovers(app.Permissions[r.name], r.core) {
			missing = append(missing, r.label)
		}
	}
	// A check is either passing or failing, and a failing permissions check
	// blocks the whole setup; a missing permission only fixing issues needs
	// must not take the other step types down, so it passes with a note.
	fix := fixOnly(app.Permissions)
	switch {
	case len(missing) == 0 && len(fix) == 0:
		out = append(out, forge.Check{ID: forge.CheckPermissions, OK: true, Message: "The App has every permission OakAssistant needs."})
	case len(missing) == 0:
		out = append(out, forge.Check{ID: forge.CheckPermissions, OK: true,
			Message: "The App has the permissions pull request review, issue triage and bug enrichment need. Fixing issues also needs " +
				strings.Join(fix, ", ") + ", which the App does not have, so it stays unavailable. " + hintFixPermission})
	default:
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
	installed := forge.Check{ID: forge.CheckRepoInstalled, OK: true, Message: "The App is installed with access to " + full + "."}
	if fix := c.installationFixOnly(ctx, id); len(fix) > 0 {
		installed.Message += " Fixing issues is not available on " + full + ": the installation on " + repo.Owner + " has not been granted " +
			strings.Join(fix, ", ") + ". " + hintFixPermission
	}
	out := []forge.Check{installed}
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

// installationFixOnly reads the permissions installation id has accepted
// and lists those it lacks that only fixing issues needs. They can trail
// the App's own permissions until the owner accepts a change. Any failure
// reads as nothing missing: the note is advice, the checks above decide.
func (c *Client) installationFixOnly(ctx context.Context, id int64) []string {
	var inst struct {
		Permissions map[string]string `json:"permissions"`
	}
	if err := c.appRequest(ctx, http.MethodGet, "/app/installations/"+strconv.FormatInt(id, 10), nil, &inst); err != nil {
		return nil
	}
	return fixOnly(inst.Permissions)
}
