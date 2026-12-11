package api

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/triage"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
)

func TestBackfillRoutes(t *testing.T) {
	e, repo, reg := newJobsEnv(t, triage.New())
	old := e.fake.AddIssue(repo.Repo, "alice", "Old crash", "It crashes.")
	e.fake.UpdateIssue(repo.Repo, old.Number, func(is *forge.Issue) { is.Labels = []string{"bug"} })
	e.fake.AddIssue(repo.Repo, "oak-bot[bot]", "Opened by the bot", "")
	busy := e.fake.AddIssue(repo.Repo, "bob", "Slow start", "")
	closed := e.fake.AddIssue(repo.Repo, "carol", "Fixed already", "")
	e.fake.UpdateIssue(repo.Repo, closed.Number, func(is *forge.Issue) { is.State = forge.StateClosed })
	e.fake.AddPull(repo.Repo, forge.PullRequest{Title: "A change", Author: forge.User{Login: "dave"}})

	path := Prefix + "/repositories/" + repo.ID + "/backfill/" + features.IssueTriage
	var manual jobJSON
	e.call(http.MethodPost, Prefix+"/jobs", fmt.Sprintf(`{"repository_id":%q,"feature":"issue_triage","number":%d}`, repo.ID, busy.Number),
		http.StatusCreated, &manual)

	var plan backfillPlanJSON
	e.call(http.MethodGet, path, "", http.StatusOK, &plan)
	got := []string{}
	for _, it := range plan.Items {
		got = append(got, fmt.Sprintf("#%d %s %s", it.Number, it.Status, strings.Join(it.Labels, ",")))
	}
	want := []string{fmt.Sprintf("#%d active ", busy.Number), fmt.Sprintf("#%d new bug", old.Number)}
	if !slices.Equal(got, want) || plan.Truncated || plan.MaxBatch != jobs.MaxBackfill || plan.Mode != features.ModeSuggest {
		t.Fatalf("plan = %v (truncated %v, max %d, mode %s), want %v", got, plan.Truncated, plan.MaxBatch, plan.Mode, want)
	}
	if plan.Items[0].JobID != manual.ID || plan.Items[1].Author != "alice" || plan.Items[1].CreatedAt == 0 {
		t.Errorf("plan items = %+v", plan.Items)
	}

	body := func(dry bool, numbers ...int) string {
		ns := make([]string, len(numbers))
		for i, n := range numbers {
			ns[i] = fmt.Sprint(n)
		}
		return fmt.Sprintf(`{"numbers":[%s],"dry_run":%v}`, strings.Join(ns, ","), dry)
	}
	var res backfillResultJSON
	e.call(http.MethodPost, path, body(false, old.Number, busy.Number, closed.Number, old.Number), http.StatusCreated, &res)
	if len(res.Queued) != 1 || res.Queued[0].Subject.Number != old.Number || res.Queued[0].DryRun {
		t.Fatalf("queued = %+v", res.Queued)
	}
	if skipped := skippedNumbers(res); !slices.Equal(skipped, []int{busy.Number, closed.Number}) {
		t.Errorf("skipped = %v, want #%d and #%d", res.Skipped, busy.Number, closed.Number)
	}
	first := res.Queued[0].ID

	// A second click while the job waits queues nothing.
	e.call(http.MethodPost, path, body(false, old.Number), http.StatusOK, &res)
	if len(res.Queued) != 0 || len(res.Skipped) != 1 {
		t.Errorf("second backfill = %+v", res)
	}

	// A cancelled run may be backfilled again, as the same job.
	e.call(http.MethodPost, Prefix+"/jobs/"+first+"/cancel", "", http.StatusOK, nil)
	e.call(http.MethodGet, path, "", http.StatusOK, &plan)
	if plan.Items[1].Status != jobs.BackfillFailed || plan.Items[1].JobID != first {
		t.Errorf("after cancel = %+v", plan.Items[1])
	}
	e.call(http.MethodPost, path, body(false, old.Number), http.StatusCreated, &res)
	if len(res.Queued) != 1 || res.Queued[0].ID != first || res.Queued[0].State != jobs.StateQueued {
		t.Errorf("backfill after cancel = %+v", res)
	}

	if err := reg.SetModes(t.Context(), e.db, repo.ID, map[string]features.Mode{features.IssueTriage: features.ModeOff}); err != nil {
		t.Fatal(err)
	}
	code, raw := e.do(http.MethodPost, path, body(false, old.Number), "")
	if code != http.StatusConflict || errCode(t, raw) != "invalid_state" {
		t.Errorf("real backfill of an off feature = %d %s", code, raw)
	}
	e.call(http.MethodGet, path, "", http.StatusOK, &plan)
	if plan.Mode != features.ModeOff {
		t.Errorf("plan mode = %s", plan.Mode)
	}

	many := make([]int, jobs.MaxBackfill+1)
	for i := range many {
		many[i] = i + 1
	}
	tests := []struct {
		name, method, path, body string
		want                     int
	}{
		{"no numbers", http.MethodPost, path, `{"numbers":[]}`, http.StatusUnprocessableEntity},
		{"too many", http.MethodPost, path, body(true, many...), http.StatusUnprocessableEntity},
		{"bad number", http.MethodPost, path, body(true, 0), http.StatusUnprocessableEntity},
		{"no backfill", http.MethodGet, Prefix + "/repositories/" + repo.ID + "/backfill/pr_review", "", http.StatusUnprocessableEntity},
		{"planned feature", http.MethodGet, Prefix + "/repositories/" + repo.ID + "/backfill/bug_enrichment", "", http.StatusUnprocessableEntity},
		{"unknown repository", http.MethodGet, Prefix + "/repositories/r_x/backfill/issue_triage", "", http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if code, raw := e.do(tt.method, tt.path, tt.body, ""); code != tt.want {
				t.Errorf("%s %s = %d, want %d: %s", tt.method, tt.path, code, tt.want, raw)
			}
		})
	}

	// A dry run works while the feature is off and never stands in for
	// the real job.
	e.call(http.MethodPost, Prefix+"/jobs/"+first+"/cancel", "", http.StatusOK, nil)
	e.call(http.MethodPost, path, body(true, old.Number), http.StatusCreated, &res)
	if len(res.Queued) != 1 || !res.Queued[0].DryRun || res.Queued[0].ID == first {
		t.Errorf("dry backfill = %+v", res)
	}
	e.call(http.MethodGet, path, "", http.StatusOK, &plan)
	if plan.Items[1].Status != jobs.BackfillFailed {
		t.Errorf("after a dry run = %+v", plan.Items[1])
	}
}

func skippedNumbers(res backfillResultJSON) []int {
	out := []int{}
	for _, s := range res.Skipped {
		out = append(out, s.Number)
	}
	return out
}

func TestFeaturesListBackfill(t *testing.T) {
	e, _, _ := newJobsEnv(t, triage.New())
	var list []features.Info
	e.call(http.MethodGet, Prefix+"/features", "", http.StatusOK, &list)
	for _, f := range list {
		if want := f.ID == features.IssueTriage; f.Backfill != want {
			t.Errorf("%s backfill = %v, want %v", f.ID, f.Backfill, want)
		}
	}
}
