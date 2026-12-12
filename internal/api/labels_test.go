package api

import (
	"net/http"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/features/triage"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

func TestRepositoryLabels(t *testing.T) {
	e, repo, _ := newJobsEnv(t, triage.New())
	e.fake.SetLabels(repo.Repo,
		forge.Label{Name: "enhancement", Color: "A2EEEF", Description: "New feature or request"},
		forge.Label{Name: "Bug", Color: "#d73a4a"},
		forge.Label{Name: "area/api", Color: "red;background:url(x)"},
	)
	path := Prefix + "/repositories/" + repo.ID + "/labels"

	var got labelsJSON
	e.call(http.MethodGet, path, "", http.StatusOK, &got)
	want := []labelJSON{
		{Name: "area/api"},
		{Name: "Bug", Color: "d73a4a"},
		{Name: "enhancement", Color: "a2eeef", Description: "New feature or request"},
	}
	if len(got.Labels) != len(want) {
		t.Fatalf("labels = %+v, want %+v", got.Labels, want)
	}
	for i := range want {
		if got.Labels[i] != want[i] {
			t.Errorf("label %d = %+v, want %+v", i, got.Labels[i], want[i])
		}
	}

	// The picker reads the list's length, so it must not be null.
	e.fake.SetLabels(repo.Repo)
	got = labelsJSON{}
	e.call(http.MethodGet, path, "", http.StatusOK, &got)
	if got.Labels == nil || len(got.Labels) != 0 {
		t.Errorf("no labels = %#v, want an empty list", got.Labels)
	}

	e.fake.FailNext("ListLabels", forge.ErrForbidden)
	code, raw := e.do(http.MethodGet, path, "", "")
	if code != http.StatusBadGateway || errCode(t, raw) != "unavailable" {
		t.Errorf("forbidden forge = %d %s", code, raw)
	}

	code, raw = e.do(http.MethodGet, Prefix+"/repositories/r_missing/labels", "", "")
	if code != http.StatusNotFound {
		t.Errorf("unknown repository = %d %s", code, raw)
	}
}
