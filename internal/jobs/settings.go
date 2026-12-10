package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// runtime are the settings the loop and the job API read, with defaults
// filled in. They are read per tick, so a change on the Settings page
// takes effect without a restart; limits only reach jobs launched after
// the change, since a job keeps the limits it was launched with.
type runtime struct {
	maxJobs        int
	maxJobsPerRepo int
	jobTimeout     time.Duration
	launchTimeout  time.Duration
	limits         limitSettings
	memoryMB       int
	runnerImage    string
	imageOverrides map[string]string
	// maxAutoJobs and maxAutoPerAuthor are the flood caps on automatic
	// jobs from public input.
	maxAutoJobs      int
	maxAutoPerAuthor int
}

// runtimeKeys are the settings runtime reads, fetched in one query.
var runtimeKeys = []string{
	store.SettingMaxConcurrentJobs, store.SettingMaxConcurrentJobsPerRepo, store.SettingJobTimeout,
	store.SettingJobLaunchTimeout, store.SettingJobTokenBudget, store.SettingJobMaxSteps,
	store.SettingJobMemoryMB, store.SettingMaxAutoJobsPerRepo, store.SettingMaxAutoJobsPerAuthorHour,
	store.SettingRunnerImage, store.SettingRunnerImageOverrides,
}

var runtimeQuery = `SELECT key, value FROM settings WHERE key IN (?` + strings.Repeat(", ?", len(runtimeKeys)-1) + `)`

func (m *Manager) runtime(ctx context.Context) runtime {
	s := m.loadSettings(ctx)
	rt := runtime{
		maxJobs:          intSetting(m, s, store.SettingMaxConcurrentJobs, store.DefaultMaxConcurrentJobs),
		maxJobsPerRepo:   intSetting(m, s, store.SettingMaxConcurrentJobsPerRepo, store.DefaultMaxConcurrentJobsPerRepo),
		jobTimeout:       durationSetting(m, s, store.SettingJobTimeout, store.DefaultJobTimeout),
		launchTimeout:    durationSetting(m, s, store.SettingJobLaunchTimeout, store.DefaultJobLaunchTimeout),
		memoryMB:         intSetting(m, s, store.SettingJobMemoryMB, store.DefaultJobMemoryMB),
		maxAutoJobs:      intSetting(m, s, store.SettingMaxAutoJobsPerRepo, store.DefaultMaxAutoJobsPerRepo),
		maxAutoPerAuthor: intSetting(m, s, store.SettingMaxAutoJobsPerAuthorHour, store.DefaultMaxAutoJobsPerAuthorHour),
	}
	rt.runnerImage, _, _ = settingAs[string](s, store.SettingRunnerImage)
	if rt.runnerImage == "" {
		rt.runnerImage = m.o.DefaultRunnerImage
	}
	rt.imageOverrides, _, _ = settingAs[map[string]string](s, store.SettingRunnerImageOverrides)
	// Unset or unreadable means automatic: the ceiling is derived from the
	// steps, which is what a broken value should fall back to.
	rt.limits.tokenBudget = int64(intSetting(m, s, store.SettingJobTokenBudget, 0))
	rt.limits.maxSteps, _, _ = settingAs[map[string]int](s, store.SettingJobMaxSteps)
	return rt
}

// settingValues are the raw JSON values of runtimeKeys. When the query
// failed, err makes every key read as unreadable, as a failed read of
// that key alone would.
type settingValues struct {
	raw map[string]string
	err error
}

func (m *Manager) loadSettings(ctx context.Context) settingValues {
	args := make([]any, len(runtimeKeys))
	for i, k := range runtimeKeys {
		args[i] = k
	}
	rows, err := m.o.DB.QueryContext(ctx, runtimeQuery, args...)
	if err != nil {
		return settingValues{err: fmt.Errorf("store: get settings: %w", err)}
	}
	defer func() { _ = rows.Close() }()
	s := settingValues{raw: make(map[string]string, len(runtimeKeys))}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return settingValues{err: fmt.Errorf("store: get settings: %w", err)}
		}
		s.raw[k] = v
	}
	if err := rows.Err(); err != nil {
		return settingValues{err: fmt.Errorf("store: get settings: %w", err)}
	}
	return s
}

// settingAs decodes one value the way store.GetSettingAs does: the zero T
// and false when the key is missing or does not decode.
func settingAs[T any](s settingValues, key string) (value T, ok bool, err error) {
	if s.err != nil {
		return value, false, s.err
	}
	raw, ok := s.raw[key]
	if !ok {
		return value, false, nil
	}
	var v T
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return value, false, fmt.Errorf("store: decode setting %q: %w", key, err)
	}
	return v, true, nil
}

// intSetting falls back to def on a missing, unreadable or non-positive
// value: a broken setting must not stop every job.
func intSetting(m *Manager, s settingValues, key string, def int) int {
	v, ok, err := settingAs[int](s, key)
	if err != nil || !ok || v <= 0 {
		if err != nil {
			m.log.Warn("jobs: setting unreadable, using the default", "key", key, "err", err)
		}
		return def
	}
	return v
}

func durationSetting(m *Manager, s settingValues, key, def string) time.Duration {
	fallback, _ := time.ParseDuration(def)
	str, ok, err := settingAs[string](s, key)
	if err != nil || !ok {
		return fallback
	}
	d, err := time.ParseDuration(str)
	if err != nil || d <= 0 {
		m.log.Warn("jobs: setting is not a duration, using the default", "key", key, "value", str)
		return fallback
	}
	return d
}
