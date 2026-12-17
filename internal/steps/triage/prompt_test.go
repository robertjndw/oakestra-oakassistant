package triage

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

func TestPreparePrompt(t *testing.T) {
	in := Block("").Type.Inputs[0]
	if in.Name != "prompt" || in.Default != featurekit.TriagePrompt || !in.Fenced {
		t.Fatalf("first input = %+v", in)
	}
	f, repo := setup(t)
	is := f.AddIssue(repoA, "alice", "Crash in jobs", "panic in run.go")
	r := run{t: t, f: f, repo: repo, number: is.Number}
	for _, tt := range []struct {
		opts   string
		custom bool
	}{
		{`{}`, false},
		{`{"prompt":"Label only security reports."}`, true},
	} {
		p, err := New("").Prepare(t.Context(), r.env(inputs(t, tt.opts, false)))
		if err != nil {
			t.Fatal(err)
		}
		has := bytes.Contains(p.Inputs, []byte(`"prompt"`))
		if has != tt.custom || slices.Contains(p.Needs, jobapi.CapabilityCustomPrompt) != tt.custom {
			t.Errorf("%s: inputs %s needs %v", tt.opts, p.Inputs, p.Needs)
		}
		var got featurekit.TriageInputs
		if err := json.Unmarshal(p.Inputs, &got); err != nil {
			t.Fatal(err)
		}
		if tt.custom && (len(got.Prompt) != 1 || got.Prompt[0].Text != "Label only security reports.") {
			t.Errorf("prompt = %+v", got.Prompt)
		}
	}
}
