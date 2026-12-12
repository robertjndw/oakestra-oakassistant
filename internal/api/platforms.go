package api

import (
	"net/http"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
)

// fieldJSON is a forge.Field as the connection form renders it.
type fieldJSON struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Help     string `json:"help"`
	Required bool   `json:"required"`
	MaxLen   int    `json:"max_len"`
}

type secretJSON struct {
	fieldJSON
	Multiline bool `json:"multiline"`
}

// platformJSON describes a registered adapter, from which the UI builds the
// connection form without knowing the platform.
type platformJSON struct {
	Kind           forge.Kind  `json:"kind"`
	Name           string      `json:"name"`
	Identity       string      `json:"identity"`
	DefaultBaseURL string      `json:"default_base_url"`
	BaseURLHelp    string      `json:"base_url_help"`
	Fields         []fieldJSON `json:"fields"`
	Secret         secretJSON  `json:"secret"`
	Handle         bool        `json:"handle"`
	// Registration says whether the registration routes work for Kind.
	Registration bool `json:"registration"`
}

func toFieldJSON(f forge.Field, defaultMax int) fieldJSON {
	if f.MaxLen <= 0 {
		f.MaxLen = defaultMax
	}
	return fieldJSON{Key: f.Key, Label: f.Label, Help: f.Help, Required: f.Required, MaxLen: f.MaxLen}
}

func (a *API) listPlatforms(w http.ResponseWriter, _ *http.Request) {
	ps := a.opts.Factory.Platforms()
	out := make([]platformJSON, 0, len(ps))
	for _, p := range ps {
		fields := make([]fieldJSON, 0, len(p.Fields))
		for _, f := range p.Fields {
			fields = append(fields, toFieldJSON(f, maxFieldLen))
		}
		sec := p.Secret
		sec.Key = secretKey(p)
		_, reg := a.opts.Factory.Registrar(p.Kind)
		out = append(out, platformJSON{Kind: p.Kind, Name: p.Name, Identity: p.Identity, DefaultBaseURL: p.DefaultBaseURL,
			BaseURLHelp: p.BaseURLHelp, Fields: fields, Secret: secretJSON{fieldJSON: toFieldJSON(sec, maxSecretLen), Multiline: sec.Multiline},
			Handle: p.Handle, Registration: reg})
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
