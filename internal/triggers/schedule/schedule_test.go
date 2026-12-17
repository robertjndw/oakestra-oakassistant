package schedule

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/triggers"
)

func TestCheckInputs(t *testing.T) {
	for _, tc := range []struct {
		name  string
		with  map[string]any
		field string
		msg   string
	}{
		{"fine", map[string]any{"cron": "0 6 * * 1", "timezone": "Europe/Berlin"}, "", ""},
		{"every five minutes", map[string]any{"cron": "*/5 * * * *"}, "", ""},
		{"too often", map[string]any{"cron": "*/2 * * * *"}, "cron", "at least 5 minutes apart"},
		{"close pair", map[string]any{"cron": "0,3 6 * * *"}, "cron", "at least 5 minutes apart"},
		{"no expression", map[string]any{}, "cron", "five cron fields"},
		{"descriptor", map[string]any{"cron": "@hourly"}, "cron", "five cron fields"},
		{"seconds", map[string]any{"cron": "0 0 6 * * *"}, "cron", "not a cron expression"},
		{"zone in the expression", map[string]any{"cron": "TZ=UTC 0 6 * * *"}, "cron", "timezone"},
		{"unknown zone", map[string]any{"cron": "0 6 * * *", "timezone": "Mars/Olympus"}, "timezone", "not a time zone"},
		{"local zone", map[string]any{"cron": "0 6 * * *", "timezone": "Local"}, "timezone", "Name the time zone"},
		{"never", map[string]any{"cron": "0 6 30 2 *"}, "cron", "never fires"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ps := Schedule{}.CheckInputs(tc.with)
			if tc.field == "" {
				if len(ps) > 0 {
					t.Fatalf("problems = %v", ps)
				}
				return
			}
			if len(ps) == 0 || ps[0].Field != tc.field || !strings.Contains(ps[0].Message, tc.msg) {
				t.Fatalf("problems = %v, want %s: %q", ps, tc.field, tc.msg)
			}
		})
	}
}

func TestNextFollowsTheZone(t *testing.T) {
	with := map[string]any{"cron": "30 2 * * *", "timezone": "Europe/Berlin"}
	// 2:30 does not exist on 2026-03-29 in Berlin (clocks go from 2:00 to
	// 3:00): the schedule moves on, and never fires twice.
	got, err := Schedule{}.Next(with, time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if got.Location() != time.UTC {
		t.Errorf("Next is in %v, want UTC", got.Location())
	}
	berlin, _ := time.LoadLocation("Europe/Berlin")
	if l := got.In(berlin); l.Hour() < 2 || l.Day() < 29 {
		t.Errorf("next after the spring change = %v", l)
	}
	// In winter, 6:00 Berlin is 5:00 UTC; in summer 4:00 UTC.
	six := map[string]any{"cron": "0 6 * * *", "timezone": "Europe/Berlin"}
	w, _ := Schedule{}.Next(six, time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC))
	s, _ := Schedule{}.Next(six, time.Date(2026, 7, 10, 0, 0, 0, 0, time.UTC))
	if w.Hour() != 5 || s.Hour() != 4 {
		t.Errorf("winter %v, summer %v", w, s)
	}
	// An hourly schedule over the autumn change keeps an hour between runs.
	hourly := map[string]any{"cron": "0 * * * *", "timezone": "Europe/Berlin"}
	at := time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC)
	for range 4 {
		next, err := Schedule{}.Next(hourly, at)
		if err != nil {
			t.Fatal(err)
		}
		if d := next.Sub(at); d < 30*time.Minute || d > time.Hour {
			t.Errorf("gap %v after %v", d, at)
		}
		at = next
	}
}

type fakeHost struct {
	due    []triggers.Due
	starts []triggers.Start
}

func (f *fakeHost) Start(_ context.Context, s triggers.Start) (triggers.Started, error) {
	f.starts = append(f.starts, s)
	return triggers.Started{Status: triggers.StatusStarted}, nil
}
func (f *fakeHost) Hook(context.Context, string) (triggers.Hook, error) {
	return triggers.Hook{}, triggers.ErrNotFound
}
func (f *fakeHost) Due(context.Context, string, time.Time) ([]triggers.Due, error) {
	return f.due, nil
}

func TestTickStartsOneRunAfterDowntime(t *testing.T) {
	missed := time.Date(2026, 3, 2, 6, 0, 0, 0, time.UTC)
	now := time.Date(2026, 3, 5, 12, 0, 0, 0, time.UTC)
	host := &fakeHost{due: []triggers.Due{{WorkflowID: "w_1", TriggerKey: "nightly", Event: Event, At: missed,
		With: map[string]any{"cron": "0 6 * * *"}}}}
	r := NewRunner(host, nil)
	r.Now = func() time.Time { return now }
	if err := r.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(host.starts) != 1 {
		t.Fatalf("%d starts", len(host.starts))
	}
	s := host.starts[0]
	if s.Advance == nil || !s.Advance.From.Equal(missed) || !s.Advance.To.Equal(time.Date(2026, 3, 6, 6, 0, 0, 0, time.UTC)) {
		t.Errorf("advance = %+v", s.Advance)
	}
	if s.Fields["scheduled_at"] != "2026-03-02T06:00:00Z" || !s.Automatic || s.Scope == "" {
		t.Errorf("start = %+v", s)
	}
}
