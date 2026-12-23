package config

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/caarlos0/env/v11"
)

// AdminAuthMode selects how the admin API authenticates.
type AdminAuthMode string

const (
	// AdminAuthIntrospect validates the dashboard token by calling
	// GET {OAS_AUTH_URL}/user/<sub> with it.
	AdminAuthIntrospect AdminAuthMode = "introspect"
	// AdminAuthNone treats every admin request as an Admin. Tests only.
	AdminAuthNone AdminAuthMode = "none"
)

// SecretKeyLen is the length of OAS_SECRET_KEY after base64 decoding: an
// AES-256 key.
const SecretKeyLen = 32

// Config is the server's configuration.
type Config struct {
	// Listen is the public listener: the job API for runners, the workflows'
	// webhooks (POST /hooks/{id}) and the probes.
	Listen string `env:"OAS_LISTEN" envDefault:":8080"`
	// AdminListen is the admin listener (/admin/v1). Only the UI container
	// should be able to reach it.
	AdminListen string `env:"OAS_ADMIN_LISTEN" envDefault:":8081"`
	// PublicURL is the base URL job containers on worker nodes use to reach
	// the public listener. It is not a Docker-internal name.
	PublicURL string `env:"OAS_PUBLIC_URL"`
	// WebhookURL is the base URL outside services call webhooks at
	// (POST <url>/hooks/<id>), when the public listener is reached there
	// under another address than the workers use; PublicURL when empty.
	WebhookURL string `env:"OAS_WEBHOOK_URL"`
	// DashboardURL is the base URL people open the Oakestra dashboard at;
	// without it run.url has no value in workflows.
	DashboardURL string `env:"OAS_DASHBOARD_URL"`
	// DataDir holds the SQLite database.
	DataDir string `env:"OAS_DATA_DIR" envDefault:"/data"`
	// LogLevel is debug, info, warn or error.
	LogLevel slog.Level `env:"OAS_LOG_LEVEL" envDefault:"info"`

	Oakestra Oakestra

	// ClusterAbstractorPort is the port of each cluster's resource
	// abstractor, reached at the cluster IP from /api/clusters/.
	ClusterAbstractorPort int `env:"OAS_CLUSTER_ABSTRACTOR_PORT" envDefault:"11012"`
	// ClusterAbstractorOverrides maps a cluster name (or id) to the base URL
	// of its resource abstractor, for clusters whose advertised IP is not
	// reachable from here. Format: "name=url,name2=url2".
	ClusterAbstractorOverrides map[string]string `env:"OAS_CLUSTER_ABSTRACTOR_OVERRIDES" envKeyValSeparator:"="`

	// AppName and AppNS name the single Oakestra application that owns every
	// job service. Both must match ^[a-zA-Z0-9]{1,32}$.
	AppName string `env:"OAS_APP_NAME" envDefault:"oakassistant"`
	AppNS   string `env:"OAS_APP_NS" envDefault:"oas"`

	// RunnerImage is the job container image. It seeds the runner image
	// setting; the Settings page wins after the first start.
	RunnerImage string `env:"OAS_RUNNER_IMAGE" envDefault:"ghcr.io/robertjndw/oakestra-oakassistant-runner:latest"`

	// SecretKey encrypts secrets stored in the database (account secrets such
	// as GitHub App private keys, model server API keys, services' credentials
	// and webhook secrets). Losing it makes them unreadable; changing it
	// requires entering them again.
	SecretKey SecretKey `env:"OAS_SECRET_KEY"`

	// AuthURL is the system-manager API base used to introspect dashboard
	// tokens (GET {AuthURL}/user/<sub>).
	AuthURL string `env:"OAS_AUTH_URL" envDefault:"http://system_manager:10000/api"`
	// AdminAuth is introspect (default) or none (tests only).
	AdminAuth AdminAuthMode `env:"OAS_ADMIN_AUTH" envDefault:"introspect"`
	// AdminAuthNoneAnyAddress lets AdminAuthNone run on an admin listener
	// that is not a loopback address. Containers need it: their listener
	// binds every interface and the host side publishes it on 127.0.0.1.
	AdminAuthNoneAnyAddress bool `env:"OAS_ADMIN_AUTH_NONE_ANY_ADDRESS"`
}

// Oakestra holds the service-account connection to the root orchestrator.
// It is a service account because jobs run without a user and dashboard
// tokens expire after 10 minutes.
type Oakestra struct {
	// API is the system-manager base URL.
	API      string `env:"OAS_OAKESTRA_API" envDefault:"http://system_manager:10000"`
	User     string `env:"OAS_OAKESTRA_USER"`
	Password string `env:"OAS_OAKESTRA_PASSWORD"`
	// Org is the organization name sent at login; empty means root.
	Org string `env:"OAS_OAKESTRA_ORGANIZATION"`
}

// Load parses the process environment and validates the result.
func Load() (Config, error) {
	return parse(env.Options{})
}

// LoadFrom is Load over an explicit environment, for tests and tools.
func LoadFrom(environ map[string]string) (Config, error) {
	return parse(env.Options{Environment: environ})
}

func parse(opts env.Options) (Config, error) {
	var c Config
	if err := env.ParseWithOptions(&c, opts); err != nil {
		return Config{}, fmt.Errorf("config: %w", explainParseError(err, reflect.TypeFor[Config]()))
	}
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Validate reports every problem at once, so an operator fixes the
// environment in one round.
func (c Config) Validate() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if c.Listen == "" {
		add("OAS_LISTEN is empty")
	}
	if c.AdminListen == "" {
		add("OAS_ADMIN_LISTEN is empty")
	}
	if c.Listen != "" && c.Listen == c.AdminListen {
		add("OAS_LISTEN and OAS_ADMIN_LISTEN must differ: the admin API must not be reachable on the public port")
	}
	if c.PublicURL != "" {
		if err := checkHTTPURL(c.PublicURL); err != nil {
			add("OAS_PUBLIC_URL: %v", err)
		}
	}
	if c.WebhookURL != "" {
		if err := checkHTTPURL(c.WebhookURL); err != nil {
			add("OAS_WEBHOOK_URL: %v", err)
		}
	}
	if c.DashboardURL != "" {
		if err := checkHTTPURL(c.DashboardURL); err != nil {
			add("OAS_DASHBOARD_URL: %v", err)
		}
	}
	if c.DataDir == "" {
		add("OAS_DATA_DIR is empty")
	}
	if err := checkHTTPURL(c.Oakestra.API); err != nil {
		add("OAS_OAKESTRA_API: %v", err)
	}
	if c.Oakestra.User == "" {
		add("OAS_OAKESTRA_USER is required")
	}
	if c.Oakestra.Password == "" {
		add("OAS_OAKESTRA_PASSWORD is required")
	}
	if c.ClusterAbstractorPort <= 0 || c.ClusterAbstractorPort > 65535 {
		add("OAS_CLUSTER_ABSTRACTOR_PORT %d is not a port", c.ClusterAbstractorPort)
	}
	for name, u := range c.ClusterAbstractorOverrides {
		if name == "" {
			add("OAS_CLUSTER_ABSTRACTOR_OVERRIDES: empty cluster name")
		}
		if err := checkHTTPURL(u); err != nil {
			add("OAS_CLUSTER_ABSTRACTOR_OVERRIDES[%s]: %v", name, err)
		}
	}
	if !validOakestraName(c.AppName) {
		add("OAS_APP_NAME %q must match ^[a-zA-Z0-9]{1,32}$", c.AppName)
	}
	if !validOakestraName(c.AppNS) {
		add("OAS_APP_NS %q must match ^[a-zA-Z0-9]{1,32}$", c.AppNS)
	}
	if strings.TrimSpace(c.RunnerImage) == "" {
		add("OAS_RUNNER_IMAGE is empty")
	}
	if !c.SecretKey.IsSet() {
		add("OAS_SECRET_KEY is required: base64 of %d random bytes (openssl rand -base64 %d)", SecretKeyLen, SecretKeyLen)
	}
	switch c.AdminAuth {
	case AdminAuthIntrospect:
		if err := checkHTTPURL(c.AuthURL); err != nil {
			add("OAS_AUTH_URL: %v", err)
		}
	case AdminAuthNone:
		// Without a login anyone who reaches the admin listener is an Admin
		// with the stored keys at hand, so the listener must be private.
		if !c.AdminAuthNoneAnyAddress && !isLoopbackListen(c.AdminListen) {
			add("OAS_ADMIN_AUTH=none needs OAS_ADMIN_LISTEN on a loopback address such as 127.0.0.1:8081 (got %q); "+
				"set OAS_ADMIN_AUTH_NONE_ANY_ADDRESS=true only if something else keeps the listener private, such as a container port published on 127.0.0.1",
				c.AdminListen)
		}
	default:
		add("OAS_ADMIN_AUTH must be introspect or none, got %q", c.AdminAuth)
	}

	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("config: %w", errors.Join(errs...))
}

// Warnings lists settings that are valid but risky, for logging at start.
func (c Config) Warnings() []string {
	var w []string
	if c.AdminAuth == AdminAuthNone {
		w = append(w, "OAS_ADMIN_AUTH=none: every admin request is treated as an Admin; use only for tests")
		if c.AdminAuthNoneAnyAddress {
			w = append(w, "OAS_ADMIN_AUTH_NONE_ANY_ADDRESS=true: the admin listener "+c.AdminListen+" has no login and may be reachable from other machines")
		}
	}
	if c.Oakestra.User == "Admin" && c.Oakestra.Password == "Admin" {
		w = append(w, "OAS_OAKESTRA_USER/PASSWORD are the Admin/Admin defaults; create a dedicated Oakestra user")
	}
	if c.PublicURL == "" {
		w = append(w, "OAS_PUBLIC_URL is empty: job containers on worker nodes cannot reach the server")
	}
	return w
}

// isLoopbackListen reports whether a listen address binds only the
// loopback interface. ":8081" binds every interface.
func isLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// RunURL is the dashboard's page of a workflow run, "" while DashboardURL
// is not set.
func (c Config) RunURL(runID string) string {
	if c.DashboardURL == "" {
		return ""
	}
	return strings.TrimRight(c.DashboardURL, "/") + "/addons/oakassistant/runs/" + url.PathEscape(runID)
}

// AbstractorURL returns the base URL of a cluster's resource abstractor:
// an override by cluster name or id if configured, else
// http://<clusterIP>:<OAS_CLUSTER_ABSTRACTOR_PORT>. The result has no
// trailing slash.
func (c Config) AbstractorURL(clusterName, clusterID, clusterIP string) string {
	for _, k := range []string{clusterName, clusterID} {
		if u, ok := c.ClusterAbstractorOverrides[k]; ok && k != "" {
			return strings.TrimRight(u, "/")
		}
	}
	return "http://" + net.JoinHostPort(clusterIP, strconv.Itoa(c.ClusterAbstractorPort))
}

// SecretKey is the decoded OAS_SECRET_KEY. Its String and LogValue never
// reveal the key, so logging a Config by accident does not leak it.
type SecretKey struct {
	key []byte
}

// UnmarshalText decodes standard or URL-safe base64, padded or not, and
// requires exactly SecretKeyLen bytes. An empty value leaves the key unset,
// which Validate reports with a hint on how to generate one.
func (k *SecretKey) UnmarshalText(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" {
		k.key = nil
		return nil
	}
	var raw []byte
	var err error
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if raw, err = enc.DecodeString(s); err == nil {
			break
		}
	}
	if err != nil {
		return errors.New("not valid base64")
	}
	if len(raw) != SecretKeyLen {
		return fmt.Errorf("decodes to %d bytes, want %d", len(raw), SecretKeyLen)
	}
	k.key = raw
	return nil
}

// IsSet reports whether a key was configured.
func (k SecretKey) IsSet() bool { return len(k.key) == SecretKeyLen }

// Bytes returns a copy of the raw key, nil when unset.
func (k SecretKey) Bytes() []byte { return bytes.Clone(k.key) }

// String hides the key.
func (k SecretKey) String() string {
	if !k.IsSet() {
		return "[unset]"
	}
	return "[redacted]"
}

// LogValue hides the key from slog.
func (k SecretKey) LogValue() slog.Value { return slog.StringValue(k.String()) }

func checkHTTPURL(s string) error {
	u, err := url.Parse(s)
	if err != nil {
		return err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%q must be an http(s) URL", s)
	}
	if u.Host == "" {
		return fmt.Errorf("%q has no host", s)
	}
	return nil
}

// validOakestraName mirrors the SLA schema pattern ^[a-zA-Z0-9]{1,32}$. It
// is duplicated here so config does not depend on the oakestra package.
func validOakestraName(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// explainParseError rewrites env's parse errors, which name the Go field
// ("SecretKey"), to name the variable the operator actually sets.
func explainParseError(err error, t reflect.Type) error {
	var agg env.AggregateError
	if !errors.As(err, &agg) {
		return err
	}
	keys := envKeys(t)
	out := make([]error, 0, len(agg.Errors))
	for _, e := range agg.Errors {
		if pe, ok := errors.AsType[env.ParseError](e); ok {
			if key, ok := keys[pe.Name]; ok {
				out = append(out, fmt.Errorf("%s: %w", key, pe.Err))
				continue
			}
		}
		out = append(out, e)
	}
	return errors.Join(out...)
}

// envKeys maps Go field names to their env variable names, descending into
// nested structs. Field names are unique across Config and its nested
// structs, which keeps this flat map unambiguous.
func envKeys(t reflect.Type) map[string]string {
	keys := make(map[string]string)
	for f := range t.Fields() {
		if f.Type.Kind() == reflect.Struct && f.Tag.Get("env") == "" {
			maps.Copy(keys, envKeys(f.Type))
			continue
		}
		if tag, _, _ := strings.Cut(f.Tag.Get("env"), ","); tag != "" {
			keys[f.Name] = tag
		}
	}
	return keys
}
