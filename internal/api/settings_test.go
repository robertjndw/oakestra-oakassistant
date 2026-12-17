package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

func TestSettings(t *testing.T) {
	e := newFullEnv(t, envConfig{})
	var got map[string]string
	e.call(http.MethodGet, Prefix+"/settings", "", http.StatusOK, &got)
	want := map[string]string{
		"max_concurrent_jobs": "2", "default_poll_interval": "1m0s", "runner_image": "", "job_timeout": "30m", "job_token_budget": "",
		"job_max_steps": "{}", "max_concurrent_jobs_per_repo": "2", "job_launch_timeout": "10m", "job_memory_mb": "2048",
		"runner_image_overrides": "{}", "max_auto_jobs_per_repo": "20", "max_auto_jobs_per_author_hour": "10", "max_auto_runs_per_workflow": "10",
	}
	if len(got) != len(want) {
		t.Fatalf("defaults = %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("default %s = %q, want %q", k, got[k], v)
		}
	}

	e.call(http.MethodPatch, Prefix+"/settings",
		`{"max_concurrent_jobs":"4","default_poll_interval":"90s","runner_image":"ghcr.io/o/runner:1","job_timeout":"45m","job_token_budget":250000}`, http.StatusOK, &got)
	if got["max_concurrent_jobs"] != "4" || got["default_poll_interval"] != "90s" || got["runner_image"] != "ghcr.io/o/runner:1" ||
		got["job_timeout"] != "45m" || got["job_token_budget"] != "250000" {
		t.Fatalf("patched = %v", got)
	}

	e.call(http.MethodPatch, Prefix+"/settings", `{"max_concurrent_jobs_per_repo":"3","job_launch_timeout":"15m",
		"job_max_steps":"{\"pr_review\":120}","job_memory_mb":"4096","runner_image_overrides":"{\"acme/app\":\"ghcr.io/acme/runner:2\"}"}`,
		http.StatusOK, &got)
	if got["max_concurrent_jobs_per_repo"] != "3" || got["job_launch_timeout"] != "15m" || got["job_max_steps"] != `{"pr_review":120}` ||
		got["job_memory_mb"] != "4096" || got["runner_image_overrides"] != `{"acme/app":"ghcr.io/acme/runner:2"}` {
		t.Fatalf("patched job settings = %v", got)
	}
	// An object is accepted too, and owner/name is normalised.
	e.call(http.MethodPatch, Prefix+"/settings", `{"runner_image_overrides":{"/acme/web/":" ghcr.io/acme/web:1 "}}`, http.StatusOK, &got)
	if got["runner_image_overrides"] != `{"acme/web":"ghcr.io/acme/web:1"}` {
		t.Fatalf("overrides as object = %v", got["runner_image_overrides"])
	}

	// The stored values keep the Go types their keys document, because
	// other packages read them with GetSettingAs.
	if n, ok, err := store.GetSettingAs[int](t.Context(), e.db, store.SettingMaxConcurrentJobs); err != nil || !ok || n != 4 {
		t.Fatalf("max_concurrent_jobs = %d %v %v", n, ok, err)
	}
	if s, ok, err := store.GetSettingAs[string](t.Context(), e.db, store.SettingDefaultPollInterval); err != nil || !ok || s != "90s" {
		t.Fatalf("default_poll_interval = %q %v %v", s, ok, err)
	}
	for key, want := range map[string]int{store.SettingMaxConcurrentJobsPerRepo: 3, store.SettingJobTokenBudget: 250000, store.SettingJobMemoryMB: 4096} {
		if n, ok, err := store.GetSettingAs[int](t.Context(), e.db, key); err != nil || !ok || n != want {
			t.Fatalf("%s = %d %v %v", key, n, ok, err)
		}
	}
	if s, ok, err := store.GetSettingAs[string](t.Context(), e.db, store.SettingJobLaunchTimeout); err != nil || !ok || s != "15m" {
		t.Fatalf("job_launch_timeout = %q %v %v", s, ok, err)
	}
	m, ok, err := store.GetSettingAs[map[string]string](t.Context(), e.db, store.SettingRunnerImageOverrides)
	if err != nil || !ok || len(m) != 1 || m["acme/web"] != "ghcr.io/acme/web:1" {
		t.Fatalf("runner_image_overrides = %v %v %v", m, ok, err)
	}

	// job_max_steps as an object; package jobs reads it as map[string]int.
	e.call(http.MethodPatch, Prefix+"/settings", `{"job_max_steps":{"issue_triage":5,"bug_enrichment":500}}`, http.StatusOK, &got)
	steps, ok, err := store.GetSettingAs[map[string]int](t.Context(), e.db, store.SettingJobMaxSteps)
	if err != nil || !ok || len(steps) != 2 || steps["issue_triage"] != 5 || steps["bug_enrichment"] != 500 {
		t.Fatalf("job_max_steps = %v %v %v", steps, ok, err)
	}

	// The token ceiling goes back to automatic with "" or null.
	for _, reset := range []string{`""`, `null`} {
		e.call(http.MethodPatch, Prefix+"/settings", `{"job_token_budget":250000}`, http.StatusOK, &got)
		e.call(http.MethodPatch, Prefix+"/settings", `{"job_token_budget":`+reset+`}`, http.StatusOK, &got)
		if got["job_token_budget"] != "" {
			t.Fatalf("job_token_budget after %s = %q, want automatic", reset, got["job_token_budget"])
		}
		if _, ok, err := store.GetSettingAs[int](t.Context(), e.db, store.SettingJobTokenBudget); err != nil || ok {
			t.Fatalf("job_token_budget still stored after %s: %v %v", reset, ok, err)
		}
	}
}

func TestSettingsValidation(t *testing.T) {
	e := newFullEnv(t, envConfig{})
	tests := []struct {
		name, body, field string
	}{
		{"unknown key", `{"nope":"1"}`, "nope"},
		{"jobs not a number", `{"max_concurrent_jobs":"many"}`, "max_concurrent_jobs"},
		{"jobs zero", `{"max_concurrent_jobs":"0"}`, "max_concurrent_jobs"},
		{"jobs too many", `{"max_concurrent_jobs":"1000"}`, "max_concurrent_jobs"},
		{"interval not a duration", `{"default_poll_interval":"often"}`, "default_poll_interval"},
		{"interval too short", `{"default_poll_interval":"5s"}`, "default_poll_interval"},
		{"image empty", `{"runner_image":""}`, "runner_image"},
		{"image with space", `{"runner_image":"a b"}`, "runner_image"},
		{"timeout too short", `{"job_timeout":"10s"}`, "job_timeout"},
		{"timeout too long", `{"job_timeout":"100h"}`, "job_timeout"},
		{"budget too small", `{"job_token_budget":"5"}`, "job_token_budget"},
		{"budget negative", `{"job_token_budget":-4}`, "job_token_budget"},
		{"wrong type", `{"job_timeout":true}`, "job_timeout"},
		{"per repo zero", `{"max_concurrent_jobs_per_repo":"0"}`, "max_concurrent_jobs_per_repo"},
		{"per repo too many", `{"max_concurrent_jobs_per_repo":"65"}`, "max_concurrent_jobs_per_repo"},
		{"launch timeout too short", `{"job_launch_timeout":"30s"}`, "job_launch_timeout"},
		{"launch timeout too long", `{"job_launch_timeout":"3h"}`, "job_launch_timeout"},
		{"launch timeout not a duration", `{"job_launch_timeout":"soon"}`, "job_launch_timeout"},
		{"budget too large", `{"job_token_budget":"50000001"}`, "job_token_budget"},
		{"request budget removed", `{"job_request_budget":80}`, "job_request_budget"},
		{"steps not JSON", `{"job_max_steps":"pr_review=80"}`, "job_max_steps"},
		{"steps not an object", `{"job_max_steps":"[80]"}`, "job_max_steps"},
		{"steps unknown feature", `{"job_max_steps":{"pr_reviews":80}}`, "job_max_steps"},
		{"steps too few", `{"job_max_steps":{"pr_review":4}}`, "job_max_steps"},
		{"steps too many", `{"job_max_steps":{"pr_review":501}}`, "job_max_steps"},
		{"steps fraction", `{"job_max_steps":{"pr_review":80.5}}`, "job_max_steps"},
		{"steps reset with null", `{"job_max_steps":null}`, "job_max_steps"},
		{"memory too small", `{"job_memory_mb":"64"}`, "job_memory_mb"},
		{"memory fraction", `{"job_memory_mb":"512.5"}`, "job_memory_mb"},
		{"overrides not JSON", `{"runner_image_overrides":"acme/app=img"}`, "runner_image_overrides"},
		{"overrides not an object", `{"runner_image_overrides":"[\"img\"]"}`, "runner_image_overrides"},
		{"overrides bad repository", `{"runner_image_overrides":{"no-slash":"img:1"}}`, "runner_image_overrides"},
		{"overrides image with space", `{"runner_image_overrides":{"acme/app":"img 1"}}`, "runner_image_overrides"},
		{"overrides image empty", `{"runner_image_overrides":{"acme/app":""}}`, "runner_image_overrides"},
		{"overrides value not a string", `{"runner_image_overrides":{"acme/app":3}}`, "runner_image_overrides"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, raw := e.do(http.MethodPatch, Prefix+"/settings", tc.body, "")
			if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), tc.field) {
				t.Fatalf("status = %d: %s", code, raw)
			}
			errCode(t, raw)
		})
	}
	// One bad key rejects the whole patch.
	code, _ := e.do(http.MethodPatch, Prefix+"/settings", `{"max_concurrent_jobs":"8","job_timeout":"1s"}`, "")
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("mixed patch = %d", code)
	}
	var got map[string]string
	e.call(http.MethodGet, Prefix+"/settings", "", http.StatusOK, &got)
	if got["max_concurrent_jobs"] != "2" {
		t.Fatalf("half-applied patch: %v", got)
	}
}
