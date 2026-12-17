package api

import (
	"net/http"

	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/legacyimport"
)

// importJSON says whether the one-off import of the fixed features'
// settings into workflows ran, and what it did and left out.
type importJSON struct {
	Done   bool                 `json:"done"`
	Report *legacyimport.Report `json:"report"`
}

// importReport is readable by everyone: it names repositories and
// workflows, which every user can list anyway, and never a secret.
func (a *API) importReport(w http.ResponseWriter, r *http.Request) {
	out := importJSON{}
	if a.opts.DB != nil {
		rep, ok, err := legacyimport.Load(r.Context(), a.opts.DB)
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		if ok {
			if rep.Workflows == nil {
				rep.Workflows = []legacyimport.ReportWorkflow{}
			}
			if rep.Problems == nil {
				rep.Problems = []legacyimport.Problem{}
			}
			out.Done, out.Report = true, &rep
		}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
