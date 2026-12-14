package forge

import (
	"context"
	"encoding/json"
	"net/http"
)

// Platform describes an adapter (a Driver and the Forge it builds) to the
// core, the admin API and the UI. Everything a person sees about a
// platform's connections comes from here, so the core needs no word of any
// one platform.
type Platform struct {
	Kind Kind
	// Name is the platform as people know it ("GitHub").
	Name string
	// Identity is what a connection is on the platform ("GitHub App",
	// "access token").
	Identity string
	// DefaultBaseURL is the API base used when the admin leaves it empty,
	// "" when every connection has to name its own.
	DefaultBaseURL string
	BaseURLHelp    string
	// Fields are the non-secret values an admin enters for a connection,
	// kept in Connection.Config under their Key.
	Fields []Field
	// Secret is the one credential, sealed in the connection's row.
	Secret Field
	// Handle says whether a stand-in account (Connection.Handle) makes
	// sense on the platform.
	Handle bool
}

// Field is one value an admin enters for a connection.
type Field struct {
	// Key names the value in Connection.Config and in field errors.
	Key      string
	Label    string
	Help     string
	Required bool
	// MaxLen bounds the value in bytes; 0 means the admin API's default.
	MaxLen int
	// Multiline is for the secret: a file or block of text (a PEM key)
	// rather than a one-line token.
	Multiline bool
}

// RegistrationInput is what an admin chooses for a registration made from
// the setup page.
type RegistrationInput struct {
	// Org is the account that will own what is registered, "" for the
	// signed-in user.
	Org string
	// Name is "" for the platform's suggestion.
	Name string
	// Public lets other accounts use what is registered.
	Public bool
}

// RegistrationForm is a form the admin's browser posts to a platform to
// register the addon there: the platform shows one confirm page and sends
// the browser back with a one-time code. The server never posts it itself,
// since what is registered belongs to whoever is signed in there.
type RegistrationForm struct {
	// URL is the form's action, carrying the state the platform echoes
	// back.
	URL string `json:"url"`
	// Manifest is the value of the form's one field, "manifest".
	Manifest string `json:"manifest"`
}

// Registered is what a platform hands out for the code of a finished
// registration: a connection's Config and State, a name to suggest and the
// Secret, which goes to the connection store and nowhere else.
type Registered struct {
	Config map[string]string
	State  json.RawMessage
	Name   string
	Secret []byte
}

// Registrar is implemented by a Driver whose platform can register the
// addon from the setup page. A platform without such a flow omits it and
// the admin enters the connection's fields by hand.
type Registrar interface {
	// RegistrationURL is the platform's page that registers the addon by
	// hand, with its settings filled in.
	RegistrationURL(baseURL string, in RegistrationInput) (string, error)
	// StartRegistration returns the form whose confirmation sends the
	// browser to redirectURL with a code and state.
	StartRegistration(baseURL string, in RegistrationInput, redirectURL, state string) (RegistrationForm, error)
	// CompleteRegistration exchanges that code. A code the platform does
	// not take (used, expired, made up) is ErrNotFound. hc is nil for the
	// driver's default client.
	CompleteRegistration(ctx context.Context, hc *http.Client, baseURL, code string) (Registered, error)
}

// Installer is implemented by a Driver whose connections are installed on
// accounts separately from being created.
type Installer interface {
	// InstallURL is the page where c is installed on an account, "" while
	// unknown.
	InstallURL(c Connection) string
	// Accounts are the accounts c is installed on as last seen, sorted.
	Accounts(c Connection) []string
}

// StepText is a setup step in a platform's words.
type StepText struct {
	Title       string
	Description string
	// Todo is the hint while nothing is done yet.
	Todo string
}

// SetupText is a platform's prose for the two connection steps of the
// setup checklist.
type SetupText struct {
	// Connection is the step that creates a working connection.
	Connection StepText
	// RegistrationLabel is the button that starts a Registrar's flow.
	RegistrationLabel string
	// Access is the step that gives the connection repositories.
	Access StepText
	// InstallLabel is the button that opens an Installer's InstallURL.
	InstallLabel string
	// NoRepositories is the hint when the connection works but sees no
	// repository.
	NoRepositories string
}

// Guide is implemented by a Driver that explains its platform: the setup
// steps' text and where on the platform an error is fixed. The core has
// neutral text for a Driver without one.
type Guide interface {
	SetupText() SetupText
	// Hint says where on the platform to fix err (ErrUnauthorized,
	// ErrForbidden, ErrNotInstalled, ErrUnusable), "" when there is
	// nothing specific to say.
	Hint(err error) string
}
