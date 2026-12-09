package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/poller"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// setting describes one editable runtime setting. The wire value is always
// a string (the UI's Settings type); parse validates it and returns the
// value to store, so a typed reader such as the poller sees the Go type its
// key documents.
type setting struct {
	key   string
	parse func(raw string) (any, error)
	// def is shown while nothing is stored.
	def string
}

func intSetting(key string, lo, hi, def int) setting {
	return setting{key: key, def: strconv.Itoa(def), parse: func(raw string) (any, error) {
		n, err := strconv.Atoi(raw)
		if err != nil || n < lo || n > hi {
			return nil, fmt.Errorf("must be a whole number between %d and %d", lo, hi)
		}
		return n, nil
	}}
}

func durationSetting(key string, lo, hi time.Duration, def string) setting {
	return setting{key: key, def: def, parse: func(raw string) (any, error) {
		d, err := time.ParseDuration(raw)
		if err != nil || d < lo || d > hi {
			return nil, fmt.Errorf("must be a duration such as 90s or 30m, between %s and %s", lo, hi)
		}
		return raw, nil
	}}
}

// settingDefs is the fixed set of keys the Settings page may change.
var settingDefs = []setting{
	intSetting(store.SettingMaxConcurrentJobs, 1, 64, store.DefaultMaxConcurrentJobs),
	durationSetting(store.SettingDefaultPollInterval, minPollSeconds*time.Second, maxPollSeconds*time.Second, poller.DefaultInterval.String()),
	{key: store.SettingRunnerImage, parse: func(raw string) (any, error) {
		if err := validImage(raw); err != nil {
			return nil, err
		}
		return raw, nil
	}},
	durationSetting(store.SettingJobTimeout, time.Minute, 24*time.Hour, store.DefaultJobTimeout),
	intSetting(store.SettingJobTokenBudget, 1000, 50_000_000, store.DefaultJobTokenBudget),
	intSetting(store.SettingMaxConcurrentJobsPerRepo, 1, 64, store.DefaultMaxConcurrentJobsPerRepo),
	durationSetting(store.SettingJobLaunchTimeout, time.Minute, 2*time.Hour, store.DefaultJobLaunchTimeout),
	intSetting(store.SettingJobRequestBudget, 1, 10_000, store.DefaultJobRequestBudget),
	// Oakestra only filters scheduling by it; below 128 MB no runner fits.
	intSetting(store.SettingJobMemoryMB, 128, 1<<20, store.DefaultJobMemoryMB),
	{key: store.SettingRunnerImageOverrides, def: "{}", parse: parseImageOverrides},
	intSetting(store.SettingMaxAutoJobsPerRepo, 1, 1000, store.DefaultMaxAutoJobsPerRepo),
	intSetting(store.SettingMaxAutoJobsPerAuthorHour, 1, 1000, store.DefaultMaxAutoJobsPerAuthorHour),
}

// maxImageOverrides bounds runner_image_overrides; it maps repositories,
// and nobody configures hundreds of custom images.
const maxImageOverrides = 200

// parseImageOverrides validates runner_image_overrides, which travels as
// a JSON object in a string (every setting is a string on the wire) and is
// stored as the map package jobs reads.
func parseImageOverrides(raw string) (any, error) {
	const want = `must be a JSON object mapping "owner/name" to a container image, such as {"acme/app":"ghcr.io/acme/runner:1"}`
	m := map[string]string{}
	if err := json.Unmarshal([]byte(raw), &m); err != nil || m == nil {
		return nil, errors.New(want)
	}
	if len(m) > maxImageOverrides {
		return nil, fmt.Errorf("may hold at most %d repositories", maxImageOverrides)
	}
	out := make(map[string]string, len(m))
	for repo, image := range m {
		r, err := forge.ParseRepo(repo)
		if err != nil {
			return nil, fmt.Errorf("%q is not a repository name; %s", repo, want)
		}
		if err := validImage(strings.TrimSpace(image)); err != nil {
			return nil, fmt.Errorf("the image of %s %w", r.FullName(), err)
		}
		out[r.FullName()] = strings.TrimSpace(image)
	}
	return out, nil
}

func validImage(raw string) error {
	if raw == "" || utf8.RuneCountInString(raw) > 300 || strings.ContainsAny(raw, " \t\r\n") {
		return fmt.Errorf("must be a container image reference without spaces, such as ghcr.io/org/runner:1.0")
	}
	return nil
}

func (a *API) settingsValues(r *http.Request) (map[string]string, error) {
	out := make(map[string]string, len(settingDefs))
	for _, s := range settingDefs {
		var v any
		ok, err := store.GetSetting(r.Context(), a.opts.DB, s.key, &v)
		if err != nil {
			return nil, err
		}
		switch {
		case !ok:
			out[s.key] = s.def
		default:
			// Numbers come back from JSON as float64; every one stored here
			// is a whole number. Objects go back to the JSON they came in as.
			switch t := v.(type) {
			case float64:
				out[s.key] = strconv.FormatInt(int64(t), 10)
			case map[string]any:
				raw, err := json.Marshal(t)
				if err != nil {
					return nil, err
				}
				out[s.key] = string(raw)
			default:
				out[s.key] = fmt.Sprint(v)
			}
		}
	}
	return out, nil
}

func (a *API) getSettings(w http.ResponseWriter, r *http.Request) {
	m, err := a.settingsValues(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m)
}

func (a *API) patchSettings(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := httpx.ReadJSON(r, &body); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	type change struct {
		key string
		val any
	}
	var changes []change
	for key, v := range body {
		var def *setting
		for i := range settingDefs {
			if settingDefs[i].key == key {
				def = &settingDefs[i]
			}
		}
		if def == nil {
			httpx.WriteError(w, r, fieldError(key, "is not a setting"))
			return
		}
		var raw string
		switch t := v.(type) {
		case string:
			raw = strings.TrimSpace(t)
		case float64:
			raw = strconv.FormatFloat(t, 'f', -1, 64)
		case map[string]any:
			// runner_image_overrides may also be sent as an object.
			b, _ := json.Marshal(t)
			raw = string(b)
		default:
			httpx.WriteError(w, r, fieldError(key, "must be a string"))
			return
		}
		val, err := def.parse(raw)
		if err != nil {
			httpx.WriteError(w, r, fieldError(key, "%v", err))
			return
		}
		changes = append(changes, change{key, val})
	}
	// One transaction, so a rejected write leaves no half-applied page.
	ctx := r.Context()
	err := a.opts.DB.Tx(ctx, func(tx *sql.Tx) error {
		for _, c := range changes {
			if err := store.PutSetting(ctx, tx, c.key, c.val); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	a.getSettings(w, r)
}
