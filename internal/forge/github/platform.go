package github

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// Kind is the connection kind of GitHub.com and GitHub Enterprise Server
// through a GitHub App.
const Kind forge.Kind = "github"

// configAppID is the Config key of the App's numeric id.
const configAppID = "app_id"

// secretKey is the field key of the App's private key; it matches the
// connections column the key is sealed in.
const secretKey = "private_key"

// Driver builds GitHub Forges for forge.NewFactory. Besides forge.Driver
// it implements forge.Registrar (the App manifest flow), forge.Installer
// (installing the App on accounts) and forge.Guide.
var Driver forge.Driver = driver{}

type driver struct{}

var (
	_ forge.Registrar = driver{}
	_ forge.Installer = driver{}
	_ forge.Guide     = driver{}
)

// Platform implements forge.Driver.
func (driver) Platform() forge.Platform {
	return forge.Platform{
		Kind:           Kind,
		Name:           "GitHub",
		Identity:       "GitHub App",
		DefaultBaseURL: DefaultBaseURL,
		BaseURLHelp:    "Leave empty for github.com. For Enterprise Server use https://your-host/api/v3.",
		Fields: []forge.Field{{
			Key: configAppID, Label: "App ID", Required: true, MaxLen: 100,
			Help: "The number at the top of the App's General settings page on GitHub.",
		}},
		Secret: forge.Field{
			Key: secretKey, Label: "Private key", Required: true, MaxLen: 64 << 10, Multiline: true,
			Help: "The .pem file GitHub generates under the App's settings > Credentials > Key pairs, including the BEGIN and END lines.",
		},
		Handle: true,
	}
}

// Validate checks the base URL, the numeric App id and the RSA key without
// calling GitHub.
func (driver) Validate(c forge.Connection, privateKey []byte) error {
	_, err := parseConnection(c, privateKey)
	return err
}

// New builds a Forge for c.
func (driver) New(c forge.Connection, privateKey []byte, s forge.Settings) (forge.Forge, error) {
	return New(c, privateKey, s)
}

// driverState is what the adapter caches in a connection's driver_state: the
// App's slug as GitHub reported it and the installation ids by account
// login. Either is empty until learned.
type driverState struct {
	Slug          string           `json:"slug,omitempty"`
	Installations map[string]int64 `json:"installations,omitempty"`
}

// parseState reads a connection's driver state. A state that does not
// parse is treated as empty: everything in it is learned again from
// GitHub.
func parseState(raw json.RawMessage) driverState {
	var st driverState
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &st)
	}
	return st
}

// InstallURL is where the App is installed on an account:
// <web base>/apps/<slug>/installations/new, with the web base derived from
// the API base like the registration link does. "" while the slug is
// unknown.
func (driver) InstallURL(c forge.Connection) string {
	slug := parseState(c.State).Slug
	if slug == "" {
		return ""
	}
	web, err := webBase(strings.TrimRight(cmp.Or(strings.TrimSpace(c.BaseURL), DefaultBaseURL), "/"))
	if err != nil {
		return ""
	}
	return web + "/apps/" + url.PathEscape(slug) + "/installations/new"
}

// Accounts are the logins the App was last seen installed on, sorted.
func (driver) Accounts(c forge.Connection) []string {
	return slices.Sorted(maps.Keys(parseState(c.State).Installations))
}

// RegistrationURL implements forge.Registrar with AppRegistrationURL.
func (driver) RegistrationURL(baseURL string, in forge.RegistrationInput) (string, error) {
	return AppRegistrationURL(baseURL, in.Org, in.Name, in.Public)
}

// StartRegistration implements forge.Registrar with AppManifest.
func (driver) StartRegistration(baseURL string, in forge.RegistrationInput, redirectURL, st string) (forge.RegistrationForm, error) {
	return AppManifest(baseURL, in.Org, in.Name, in.Public, redirectURL, st)
}

// CompleteRegistration implements forge.Registrar with ConvertManifest:
// the App id becomes the connection's config and the slug its state, so
// the install link works before the first call to GitHub.
func (driver) CompleteRegistration(ctx context.Context, hc *http.Client, baseURL, code string) (forge.Registered, error) {
	app, err := ConvertManifest(ctx, hc, baseURL, code)
	if err != nil {
		return forge.Registered{}, err
	}
	var st json.RawMessage
	if app.Slug != "" {
		if st, err = json.Marshal(driverState{Slug: app.Slug}); err != nil {
			return forge.Registered{}, err
		}
	}
	return forge.Registered{Config: map[string]string{configAppID: app.AppID}, State: st,
		Name: cmp.Or(strings.TrimSpace(app.Name), "GitHub App"), Secret: app.PrivateKey}, nil
}

// SetupText implements forge.Guide.
func (driver) SetupText() forge.SetupText {
	return forge.SetupText{
		Connection: forge.StepText{
			Title: "Create the GitHub App",
			Description: "OakAssistant works on GitHub as its own \"GitHub App\", so it never uses your personal account. " +
				"We recommend that the organization that holds your repositories owns the App: it stays private to that organization and needs no extra GitHub account. " +
				"App names are unique across GitHub, so the App gets a name of your own, which you can change below. " +
				"Choose the owner below and click the button: GitHub shows one page with everything filled in, press \"Create GitHub App\" there. " +
				"GitHub then brings you back here and OakAssistant fetches the App's ID and key by itself; there is nothing to copy.",
			Todo: "Press \"Create the GitHub App on GitHub\" and follow the steps above; OakAssistant then adds the account by itself. If you created the App by hand, add the account with the App ID and the private key.",
		},
		RegistrationLabel: "Create the GitHub App on GitHub",
		Access: forge.StepText{
			Title: "Install the App on your repositories",
			Description: "Creating the App does not give it access to anything yet. Install it on your account or organization and choose " +
				"which repositories it may see. On the App's page on GitHub choose \"Install App\" in the left menu, " +
				"pick the account that holds your repositories, select them and confirm. A private App can only be installed on the account " +
				"that owns it, a public one (the setup for an App that serves several accounts) on any account; installing it on an organization needs an owner of that organization.",
			Todo: "On the App's page on GitHub choose \"Install App\" in the left menu, pick your account or organization, " +
				"select the repositories OakAssistant should see (or \"All repositories\") and confirm. Then press Check again.",
		},
		InstallLabel:   "Install the App on GitHub",
		NoRepositories: "On GitHub open the App's installation and under \"Repository access\" select at least one repository.",
	}
}

// Hint implements forge.Guide: where on GitHub a connection problem is
// fixed.
func (driver) Hint(err error) string {
	switch {
	case errors.Is(err, forge.ErrUnauthorized), errors.Is(err, forge.ErrUnusable):
		return hintCredentials
	case errors.Is(err, forge.ErrSuspended):
		return "Unsuspend the App under " + appSettingsPath + " > Advanced, or the installation under the account's Settings > Applications."
	case errors.Is(err, forge.ErrForbidden):
		return "Check " + appSettingsPath + " > Permissions & events and accept any pending permission request on the installation."
	case errors.Is(err, forge.ErrNotInstalled):
		return hintInstall
	}
	return ""
}
