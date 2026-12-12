package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
)

type labelJSON struct {
	Name string `json:"name"`
	// Color is six hex digits without '#', or empty.
	Color       string `json:"color"`
	Description string `json:"description"`
}

type labelsJSON struct {
	Labels []labelJSON `json:"labels"`
}

// labelColorRe is the only shape of a colour that is passed on: the UI
// puts it into a style, so anything else a forge sends is dropped.
var labelColorRe = regexp.MustCompile(`^[0-9a-fA-F]{6}$`)

// repositoryLabels lists the repository's labels as the forge has them
// now, for the label pickers of the feature options. It stores nothing.
func (a *API) repositoryLabels(w http.ResponseWriter, r *http.Request) {
	repo, err := a.opts.Forges.GetRepository(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	f, err := a.opts.Factory.ForConnection(ctx, repo.ConnectionID)
	if err != nil {
		httpx.WriteError(w, r, a.connForgeError(ctx, repo.ConnectionID, err))
		return
	}
	labels, err := f.ListLabels(ctx, repo.Repo)
	switch {
	case errors.Is(err, forge.ErrNotFound):
		httpx.WriteError(w, r, badGateway(err, "The forge does not show this repository to the connection. Check that the connection can access it."))
		return
	case err != nil:
		httpx.WriteError(w, r, a.connForgeError(ctx, repo.ConnectionID, err))
		return
	}
	out := labelsJSON{Labels: make([]labelJSON, 0, len(labels))}
	for _, l := range labels {
		color := strings.TrimPrefix(l.Color, "#")
		if !labelColorRe.MatchString(color) {
			color = ""
		}
		out.Labels = append(out.Labels, labelJSON{Name: l.Name, Color: strings.ToLower(color), Description: l.Description})
	}
	slices.SortStableFunc(out.Labels, func(x, y labelJSON) int {
		return cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
	})
	httpx.WriteJSON(w, http.StatusOK, out)
}
