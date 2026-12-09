package jobs

import (
	"context"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// runtime are the settings the loop and the job API read, with defaults
// filled in. They are read per tick, so a change on the Settings page
// takes effect without a restart.
type runtime struct {
	maxJobs        int
	maxJobsPerRepo int
	jobTimeout     time.Duration
	launchTimeout  time.Duration
	tokenBudget    int64
	requestBudget  int
	memoryMB       int
	runnerImage    string
	imageOverrides map[string]string
	// maxAutoJobs and maxAutoPerAuthor are the flood caps on automatic
	// jobs from public input.
	maxAutoJobs      int
	maxAutoPerAuthor int
}

func (m *Manager) runtime(ctx context.Context) runtime {
	rt := runtime{
		maxJobs:        intSetting(ctx, m, store.SettingMaxConcurrentJobs, store.DefaultMaxConcurrentJobs),
		maxJobsPerRepo: intSetting(ctx, m, store.SettingMaxConcurrentJobsPerRepo, store.DefaultMaxConcurrentJobsPerRepo),
		jobTimeout:     durationSetting(ctx, m, store.SettingJobTimeout, store.DefaultJobTimeout),
		launchTimeout:  durationSetting(ctx, m, store.SettingJobLaunchTimeout, store.DefaultJobLaunchTimeout),
		tokenBudget:    int64(intSetting(ctx, m, store.SettingJobTokenBudget, store.DefaultJobTokenBudget)),
		requestBudget:  intSetting(ctx, m, store.SettingJobRequestBudget, store.DefaultJobRequestBudget),
		memoryMB:       intSetting(ctx, m, store.SettingJobMemoryMB, store.DefaultJobMemoryMB),
		maxAutoJobs:    intSetting(ctx, m, store.SettingMaxAutoJobsPerRepo, store.DefaultMaxAutoJobsPerRepo),
		maxAutoPerAuthor: intSetting(ctx, m, store.SettingMaxAutoJobsPerAuthorHour,
			store.DefaultMaxAutoJobsPerAuthorHour),
	}
	rt.runnerImage, _, _ = store.GetSettingAs[string](ctx, m.o.DB, store.SettingRunnerImage)
	if rt.runnerImage == "" {
		rt.runnerImage = m.o.DefaultRunnerImage
	}
	rt.imageOverrides, _, _ = store.GetSettingAs[map[string]string](ctx, m.o.DB, store.SettingRunnerImageOverrides)
	return rt
}

// intSetting falls back to def on a missing, unreadable or non-positive
// value: a broken setting must not stop every job.
func intSetting(ctx context.Context, m *Manager, key string, def int) int {
	v, ok, err := store.GetSettingAs[int](ctx, m.o.DB, key)
	if err != nil || !ok || v <= 0 {
		if err != nil {
			m.log.Warn("jobs: setting unreadable, using the default", "key", key, "err", err)
		}
		return def
	}
	return v
}

func durationSetting(ctx context.Context, m *Manager, key, def string) time.Duration {
	fallback, _ := time.ParseDuration(def)
	s, ok, err := store.GetSettingAs[string](ctx, m.o.DB, key)
	if err != nil || !ok {
		return fallback
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		m.log.Warn("jobs: setting is not a duration, using the default", "key", key, "value", s)
		return fallback
	}
	return d
}
