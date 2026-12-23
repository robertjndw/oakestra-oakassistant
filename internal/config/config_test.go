package config

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"testing"
)

// testKey is 32 bytes 0x00..0x1f.
var testKey = func() []byte {
	b := make([]byte, SecretKeyLen)
	for i := range b {
		b[i] = byte(i)
	}
	return b
}()

func base() map[string]string {
	return map[string]string{
		"OAS_OAKESTRA_USER":     "oas",
		"OAS_OAKESTRA_PASSWORD": "secret",
		"OAS_PUBLIC_URL":        "http://203.0.113.10:8080",
		"OAS_SECRET_KEY":        base64.StdEncoding.EncodeToString(testKey),
	}
}

func with(m map[string]string, kv ...string) map[string]string {
	out := maps.Clone(m)
	for i := 0; i < len(kv); i += 2 {
		out[kv[i]] = kv[i+1]
	}
	return out
}

func TestLoadDefaults(t *testing.T) {
	c, err := LoadFrom(base())
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	checks := []struct {
		name      string
		got, want any
	}{
		{"Listen", c.Listen, ":8080"},
		{"AdminListen", c.AdminListen, ":8081"},
		{"PublicURL", c.PublicURL, "http://203.0.113.10:8080"},
		{"DataDir", c.DataDir, "/data"},
		{"LogLevel", c.LogLevel, slog.LevelInfo},
		{"Oakestra.API", c.Oakestra.API, "http://system_manager:10000"},
		{"Oakestra.Org", c.Oakestra.Org, ""},
		{"ClusterAbstractorPort", c.ClusterAbstractorPort, 11012},
		{"AppName", c.AppName, "oakassistant"},
		{"AppNS", c.AppNS, "oas"},
		{"RunnerImage", c.RunnerImage, "ghcr.io/robertjndw/oakestra-oakassistant-runner:latest"},
		{"AuthURL", c.AuthURL, "http://system_manager:10000/api"},
		{"AdminAuth", c.AdminAuth, AdminAuthIntrospect},
	}
	for _, ch := range checks {
		if ch.got != ch.want {
			t.Errorf("%s = %v, want %v", ch.name, ch.got, ch.want)
		}
	}
	if !bytes.Equal(c.SecretKey.Bytes(), testKey) {
		t.Errorf("SecretKey = %x, want %x", c.SecretKey.Bytes(), testKey)
	}
	if len(c.Warnings()) != 0 {
		t.Errorf("default warnings %q", c.Warnings())
	}
}

func TestLoadParsesEverything(t *testing.T) {
	c, err := LoadFrom(with(base(),
		"OAS_LOG_LEVEL", "debug",
		"OAS_PUBLIC_URL", "",
		"OAS_OAKESTRA_ORGANIZATION", "lab",
		"OAS_CLUSTER_ABSTRACTOR_OVERRIDES", "c1=http://10.0.0.1:11012,c2=https://ra.example/base/",
		"OAS_ADMIN_AUTH", "none",
		"OAS_ADMIN_LISTEN", "127.0.0.1:8081",
		"OAS_OAKESTRA_USER", "Admin",
		"OAS_OAKESTRA_PASSWORD", "Admin",
	))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if c.LogLevel != slog.LevelDebug || c.Oakestra.Org != "lab" || c.AdminAuth != AdminAuthNone {
		t.Errorf("config = %+v", c)
	}
	tests := []struct {
		name, cluster, id, ip, want string
	}{
		{"override by name", "c2", "id2", "1.2.3.4", "https://ra.example/base"},
		{"override by id", "other", "c1", "1.2.3.4", "http://10.0.0.1:11012"},
		{"default", "other", "id", "1.2.3.4", "http://1.2.3.4:11012"},
		{"ipv6", "x", "y", "fd00::1", "http://[fd00::1]:11012"},
	}
	for _, tt := range tests {
		if got := c.AbstractorURL(tt.cluster, tt.id, tt.ip); got != tt.want {
			t.Errorf("%s: AbstractorURL = %q, want %q", tt.name, got, tt.want)
		}
	}
	joined := strings.Join(c.Warnings(), "\n")
	for _, want := range []string{"OAS_ADMIN_AUTH=none", "Admin/Admin", "OAS_PUBLIC_URL"} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings %q lack %q", joined, want)
		}
	}
}

func TestSecretKeyEncodings(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{"std", base64.StdEncoding.EncodeToString(testKey)},
		{"raw std", base64.RawStdEncoding.EncodeToString(testKey)},
		{"url", base64.URLEncoding.EncodeToString(testKey)},
		{"raw url", base64.RawURLEncoding.EncodeToString(testKey)},
		{"surrounding space", " " + base64.StdEncoding.EncodeToString(testKey) + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var k SecretKey
			if err := k.UnmarshalText([]byte(tt.value)); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(k.Bytes(), testKey) {
				t.Fatalf("key = %x", k.Bytes())
			}
		})
	}
}

func TestSecretKeyNeverPrinted(t *testing.T) {
	c, err := LoadFrom(base())
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(testKey)
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("config", "key", c.SecretKey)
	for name, s := range map[string]string{
		"String":   c.SecretKey.String(),
		"%v slice": fmt.Sprintf("%v", []SecretKey{c.SecretKey}),
		"%+v cfg":  fmt.Sprintf("%+v", c),
		"slog":     buf.String(),
	} {
		if strings.Contains(s, encoded) || strings.Contains(s, fmt.Sprintf("%x", testKey)) {
			t.Errorf("%s reveals the key: %s", name, s)
		}
	}
}

func TestValidateErrors(t *testing.T) {
	short := base64.StdEncoding.EncodeToString(testKey[:16])
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"public url bad scheme", with(base(), "OAS_PUBLIC_URL", "ftp://x"), "OAS_PUBLIC_URL"},
		{"no user", with(base(), "OAS_OAKESTRA_USER", ""), "OAS_OAKESTRA_USER"},
		{"no password", with(base(), "OAS_OAKESTRA_PASSWORD", ""), "OAS_OAKESTRA_PASSWORD"},
		{"bad oakestra api", with(base(), "OAS_OAKESTRA_API", "system_manager:10000"), "OAS_OAKESTRA_API"},
		{"same listeners", with(base(), "OAS_ADMIN_LISTEN", ":8080"), "must differ"},
		{"bad admin auth", with(base(), "OAS_ADMIN_AUTH", "jwt"), "OAS_ADMIN_AUTH"},
		{"auth none on every interface", with(base(), "OAS_ADMIN_AUTH", "none"), "loopback"},
		{"auth none on a LAN address", with(with(base(), "OAS_ADMIN_AUTH", "none"), "OAS_ADMIN_LISTEN", "10.0.0.5:8081"), "loopback"},
		{"bad auth url", with(base(), "OAS_AUTH_URL", "system_manager"), "OAS_AUTH_URL"},
		{"bad app name", with(base(), "OAS_APP_NAME", "oak-assistant"), "OAS_APP_NAME"},
		{"bad app ns", with(base(), "OAS_APP_NS", "o.a.s"), "OAS_APP_NS"},
		{"bad override", with(base(), "OAS_CLUSTER_ABSTRACTOR_OVERRIDES", "c1=10.0.0.1"), "OAS_CLUSTER_ABSTRACTOR_OVERRIDES"},
		{"bad abstractor port", with(base(), "OAS_CLUSTER_ABSTRACTOR_PORT", "70000"), "OAS_CLUSTER_ABSTRACTOR_PORT"},
		{"empty runner image", with(base(), "OAS_RUNNER_IMAGE", " "), "OAS_RUNNER_IMAGE"},
		{"no secret key", with(base(), "OAS_SECRET_KEY", ""), "OAS_SECRET_KEY is required"},
		{"secret key not base64", with(base(), "OAS_SECRET_KEY", "not base64!"), "OAS_SECRET_KEY"},
		{"secret key too short", with(base(), "OAS_SECRET_KEY", short), "16 bytes"},
		{"bad log level", with(base(), "OAS_LOG_LEVEL", "loud"), "OAS_LOG_LEVEL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := LoadFrom(tt.env)
			if err == nil {
				t.Fatal("LoadFrom succeeded")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error %q does not mention %q", err, tt.want)
			}
		})
	}
}

func TestAdminAuthNoneListeners(t *testing.T) {
	tests := []struct {
		name, listen, anyAddress string
		extraWarning             bool
	}{
		{"ipv4 loopback", "127.0.0.1:8081", "", false},
		{"ipv6 loopback", "[::1]:8081", "", false},
		{"localhost", "localhost:8081", "", false},
		{"container override", ":8081", "true", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := with(with(base(), "OAS_ADMIN_AUTH", "none"), "OAS_ADMIN_LISTEN", tt.listen)
			if tt.anyAddress != "" {
				env = with(env, "OAS_ADMIN_AUTH_NONE_ANY_ADDRESS", tt.anyAddress)
			}
			c, err := LoadFrom(env)
			if err != nil {
				t.Fatalf("LoadFrom: %v", err)
			}
			joined := strings.Join(c.Warnings(), "\n")
			if !strings.Contains(joined, "OAS_ADMIN_AUTH=none") {
				t.Errorf("warnings %q lack the none warning", joined)
			}
			if got := strings.Contains(joined, "OAS_ADMIN_AUTH_NONE_ANY_ADDRESS"); got != tt.extraWarning {
				t.Errorf("override warning = %v, want %v: %q", got, tt.extraWarning, joined)
			}
		})
	}
}

func TestValidateReportsAllProblems(t *testing.T) {
	_, err := LoadFrom(map[string]string{
		"OAS_APP_NS":       "a.b",
		"OAS_ADMIN_LISTEN": ":8080",
	})
	if err == nil {
		t.Fatal("LoadFrom succeeded")
	}
	for _, want := range []string{"OAS_OAKESTRA_USER", "OAS_OAKESTRA_PASSWORD", "OAS_APP_NS", "OAS_SECRET_KEY", "must differ"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %s", err, want)
		}
	}
}

func TestDashboardURL(t *testing.T) {
	c, err := LoadFrom(base())
	if err != nil {
		t.Fatal(err)
	}
	if got := c.RunURL("u_1"); got != "" {
		t.Errorf("RunURL without OAS_DASHBOARD_URL = %q", got)
	}
	if c, err = LoadFrom(with(base(), "OAS_DASHBOARD_URL", "https://dash.example.org/ui/")); err != nil {
		t.Fatal(err)
	}
	if got := c.RunURL("u_1"); got != "https://dash.example.org/ui/addons/oakassistant/runs/u_1" {
		t.Errorf("RunURL = %q", got)
	}
	if _, err := LoadFrom(with(base(), "OAS_DASHBOARD_URL", "dash.example.org")); err == nil || !strings.Contains(err.Error(), "OAS_DASHBOARD_URL") {
		t.Errorf("an address without a scheme = %v", err)
	}
}
