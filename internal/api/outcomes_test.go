package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/prreview"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/triage"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

func TestRepositoryOutcomes(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := store.NewSecretBox(bytes.Repeat([]byte{7}, store.SecretKeyLen))
	if err != nil {
		t.Fatal(err)
	}
	fake := forgetest.New("oak-bot[bot]")
	r := forge.Repo{Owner: "oak", Name: "app"}
	fake.AddRepo(r)
	forges := forge.NewStore(db, box)
	factory := forge.NewFactory(forges, map[forge.Kind]forge.Driver{forge.KindGitHub: forgetest.Driver(fake)}, nil, nil)
	conn, err := forges.CreateConnection(t.Context(), forge.ConnectionInput{Name: "gh", Kind: forge.KindGitHub,
		BaseURL: "https://api.github.com", AppID: "1", PrivateKey: []byte(testKey)})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := forges.CreateRepository(t.Context(), forge.Repository{ConnectionID: conn.ID, Repo: r, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	reg := features.Builtin(prreview.New(), triage.New())
	m := jobs.New(jobs.Options{DB: db, Repos: forges, Forges: factory, Features: reg, Now: clock, OutcomeInterval: -1})
	h := New(Options{DB: db, Forges: forges, Factory: factory, AuthMode: config.AdminAuthNone, Features: reg, Jobs: m, Now: clock}).Handler()
	e := &testEnv{t: t, h: h, db: db, fake: fake, forges: forges, factory: factory}

	day := 24 * time.Hour
	keptBug, _ := json.Marshal(triage.Outcome{Depth: "fast", Mode: "apply", Labels: []triage.LabelOutcome{{Name: "bug", State: triage.LabelKept}},
		Missed: []string{}})
	insert := func(id string, published time.Duration, mode string, outcome string) {
		t.Helper()
		var check any
		checkedAt := int64(0)
		if outcome != "" {
			check, checkedAt = outcome, store.Millis(now)
		}
		ms := store.Millis(now.Add(-published))
		_, err := db.ExecContext(t.Context(), `INSERT INTO jobs (id, repository_id, feature, dedupe_key, number, state, published_mode,
				outcome_check, outcome_checked_at, state_since, created_at, finished_at, updated_at)
			VALUES (?, ?, 'issue_triage', ?, 1, 'done', ?, ?, ?, ?, ?, ?, ?)`,
			id, repo.ID, "k-"+id, mode, check, checkedAt, ms, ms, ms, ms)
		if err != nil {
			t.Fatal(err)
		}
	}
	path := Prefix + "/repositories/" + repo.ID + "/outcomes/issue_triage"

	var empty outcomesJSON
	e.call(http.MethodGet, path, "", http.StatusOK, &empty)
	if empty.Feature != "issue_triage" || empty.Days != 30 || empty.DelayDays != 7 || empty.Pending != 0 || string(empty.Summary) != "null" {
		t.Errorf("empty = %+v (summary %s)", empty, empty.Summary)
	}

	insert("kept", 10*day, "apply", string(keptBug))
	insert("gone", 9*day, "apply", `{"gone":true}`)
	insert("young", 2*day, "suggest", "")
	insert("dry", 2*day, "", "")
	insert("old", 40*day, "apply", string(keptBug))

	var got struct {
		outcomesJSON
		Summary *triage.Summary `json:"summary"`
	}
	e.call(http.MethodGet, path, "", http.StatusOK, &got)
	if got.Pending != 1 || got.Summary == nil || got.Summary.Jobs != 1 || got.Summary.Labels.Kept != 1 ||
		got.Summary.ByDepth.Fast.Jobs != 1 || len(got.Summary.PerLabel) != 1 {
		t.Errorf("30 days = %+v, summary %+v", got.outcomesJSON, got.Summary)
	}
	e.call(http.MethodGet, path+"?days=60", "", http.StatusOK, &got)
	if got.Days != 60 || got.Summary == nil || got.Summary.Jobs != 2 {
		t.Errorf("60 days = %+v, summary %+v", got.outcomesJSON, got.Summary)
	}
	e.call(http.MethodGet, path+"?days=1", "", http.StatusOK, &got)
	if got.Pending != 0 || got.Summary != nil {
		t.Errorf("1 day = %+v, summary %+v", got.outcomesJSON, got.Summary)
	}

	for _, tt := range []struct {
		path string
		code int
	}{
		{path + "?days=0", http.StatusUnprocessableEntity},
		{path + "?days=366", http.StatusUnprocessableEntity},
		{path + "?days=week", http.StatusUnprocessableEntity},
		{Prefix + "/repositories/" + repo.ID + "/outcomes/pr_review", http.StatusBadRequest},
		{Prefix + "/repositories/" + repo.ID + "/outcomes/nope", http.StatusBadRequest},
		{Prefix + "/repositories/rp_missing/outcomes/issue_triage", http.StatusNotFound},
	} {
		if code, raw := e.do(http.MethodGet, tt.path, "", ""); code != tt.code {
			t.Errorf("GET %s = %d %s, want %d", tt.path, code, raw, tt.code)
		}
	}
	for _, method := range []string{"GetIssue", "IssueLabelEvents", "ListSubjectComments", "ListLabels"} {
		if n := fake.Calls(method); n != 0 {
			t.Errorf("the route called the forge: %s %d times", method, n)
		}
	}
}
