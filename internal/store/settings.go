package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// Setting keys. Every key lives here so two packages can never pick the same
// name for different things. Values are JSON; the comment names the Go type.
const (
	// SettingOakestraAppID (string) caches the Oakestra application id of
	// OAS_APP_NAME so restarts do not need to look it up by name.
	SettingOakestraAppID = "oakestra_app_id"
	// SettingRunnerImage (string) is the job container image. Seeded from
	// OAS_RUNNER_IMAGE when unset.
	SettingRunnerImage = "runner_image"
	// SettingMaxConcurrentJobs (int) caps the jobs running on Oakestra at
	// once, across all repositories.
	SettingMaxConcurrentJobs = "max_concurrent_jobs"
	// SettingDefaultPollInterval (string, a Go duration such as "60s") is
	// the poll interval of repositories without their own.
	SettingDefaultPollInterval = "default_poll_interval"
	// SettingJobTimeout (string, a Go duration such as "30m") is the
	// wall-clock limit of one job; the server cancels jobs that run longer.
	SettingJobTimeout = "job_timeout"
	// SettingJobTokenBudget (int) is the token ceiling of one job, a
	// safety net against a model that goes in circles. Unset means
	// automatic: derived from the job's steps and context size.
	SettingJobTokenBudget = "job_token_budget"
	// SettingJobMaxSteps (map[string]int) maps a feature id to the model
	// requests one job of it may make; features not in it use their kit's
	// default.
	SettingJobMaxSteps = "job_max_steps"

	// SettingMaxConcurrentJobsPerRepo (int) caps the jobs of one
	// repository running on Oakestra at once.
	SettingMaxConcurrentJobsPerRepo = "max_concurrent_jobs_per_repo"
	// SettingJobLaunchTimeout (string, a Go duration) is how long a job may
	// wait for Oakestra to start its container before the attempt fails.
	SettingJobLaunchTimeout = "job_launch_timeout"
	// SettingJobMemoryMB (int) is the memory a job service asks Oakestra
	// for; it only filters scheduling.
	SettingJobMemoryMB = "job_memory_mb"
	// SettingRunnerImageOverrides (map[string]string) maps a repository's
	// "owner/name" to a runner image for its jobs, for repositories whose
	// reproduction needs toolchains the default image lacks.
	SettingRunnerImageOverrides = "runner_image_overrides"
	// SettingMaxAutoJobsPerRepo (int) caps the automatic jobs of one
	// repository that are queued, launching or running at once. Triggers
	// over it are skipped with a warning on the repository.
	SettingMaxAutoJobsPerRepo = "max_auto_jobs_per_repo"
	// SettingMaxAutoJobsPerAuthorHour (int) caps the automatic jobs one
	// author's issues, pull requests and comments may start on one
	// repository within an hour.
	SettingMaxAutoJobsPerAuthorHour = "max_auto_jobs_per_author_hour"
	// SettingMaxAutoRunsPerWorkflow (int) caps the automatic runs without a
	// repository (webhook and schedule triggers) of one workflow that are
	// running at once. A trigger over it is refused: a webhook answers 429.
	SettingMaxAutoRunsPerWorkflow = "max_auto_runs_per_workflow"

	// SettingLegacyImport (legacyimport.Report) marks the one-off import of
	// the fixed features' modes, options and fix runs into workflows as
	// done, with what it created and what it could not import. Written in
	// the import's transaction, so its presence means everything else of
	// the import is committed too.
	SettingLegacyImport = "legacy_import"
)

// Defaults of the job settings above, read by package jobs.
const (
	DefaultMaxConcurrentJobsPerRepo = 2
	DefaultJobLaunchTimeout         = "10m"
	DefaultJobMemoryMB              = 2048
	DefaultMaxAutoJobsPerRepo       = 20
	DefaultMaxAutoJobsPerAuthorHour = 10
	DefaultMaxAutoRunsPerWorkflow   = 10
)

// Defaults for the settings above when nothing is stored. The Settings page
// shows them, and the code that reads a setting falls back to the same
// values, so what the page shows is what runs.
const (
	DefaultMaxConcurrentJobs = 2
	DefaultJobTimeout        = "30m"
)

// GetSetting decodes the JSON value stored under key into dst. It reports
// false, with a nil error, when the key is not set.
func GetSetting(ctx context.Context, q Querier, key string, dst any) (bool, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: get setting %q: %w", key, err)
	}
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		return false, fmt.Errorf("store: decode setting %q: %w", key, err)
	}
	return true, nil
}

// GetSettingAs is GetSetting for callers that prefer a typed result. It
// returns the zero T and false when the key is not set.
func GetSettingAs[T any](ctx context.Context, q Querier, key string) (value T, ok bool, err error) {
	var v T
	ok, err = GetSetting(ctx, q, key, &v)
	if err != nil || !ok {
		return value, false, err
	}
	return v, true, nil
}

// PutSetting stores v as JSON under key, replacing any previous value.
func PutSetting(ctx context.Context, q Querier, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("store: encode setting %q: %w", key, err)
	}
	_, err = q.ExecContext(ctx,
		`INSERT INTO settings (key, value) VALUES (?, ?)
		 ON CONFLICT (key) DO UPDATE SET value = excluded.value`,
		key, string(raw))
	if err != nil {
		return fmt.Errorf("store: put setting %q: %w", key, err)
	}
	return nil
}

// DeleteSetting removes key. Deleting a missing key is not an error.
func DeleteSetting(ctx context.Context, q Querier, key string) error {
	if _, err := q.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, key); err != nil {
		return fmt.Errorf("store: delete setting %q: %w", key, err)
	}
	return nil
}
