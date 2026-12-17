package enrich

import (
	"bytes"
	"slices"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

func TestPreparePrompt(t *testing.T) {
	in := Block().Type.Inputs[0]
	if in.Name != "prompt" || in.Default != featurekit.EnrichPrompt || !in.Fenced {
		t.Fatalf("first input = %+v", in)
	}
	f, repo := setup(t)
	is := f.AddIssue(repoA, "alice", "Crash", "boom")
	for _, tt := range []struct {
		opts   string
		custom bool
	}{
		{``, false},
		{`{"prompt":"Only look at the database layer."}`, true},
	} {
		p, err := New().Prepare(t.Context(), envFor(f, repo, is.Number, inputs(t, tt.opts)))
		if err != nil {
			t.Fatal(err)
		}
		has := bytes.Contains(p.Inputs, []byte(`"prompt"`))
		if has != tt.custom || slices.Contains(p.Needs, jobapi.CapabilityCustomPrompt) != tt.custom {
			t.Errorf("%q: inputs %s needs %v", tt.opts, p.Inputs, p.Needs)
		}
	}
}
