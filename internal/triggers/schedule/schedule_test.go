package schedule

import (
	"context"
	"slices"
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
		{"four fields", map[string]any{"cron": "0 6 * *"}, "cron", "it has 4"},
		{"bad day of week", map[string]any{"cron": "0 6 * * 8"}, "cron", `The day of week "8"`},
		{"bad hour", map[string]any{"cron": "0 25 * * *"}, "cron", `The hour "25"`},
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

func times(t *testing.T, cron, from string, n int) []string {
	t.Helper()
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.ParseInLocation("2006-01-02 15:04", from, berlin)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for range n {
		if at, err = (Schedule{}).Next(map[string]any{"cron": cron, "timezone": "Europe/Berlin"}, at); err != nil {
			t.Fatal(err)
		}
		out = append(out, at.In(berlin).Format("01-02 15:04 MST"))
	}
	return out
}

// TestClockChanges: clocks in Berlin go from 2:00 to 3:00 on 2026-03-29 and
// from 3:00 back to 2:00 on 2026-10-25, both Sundays.
func TestClockChanges(t *testing.T) {
	for _, tc := range []struct {
		name, cron, from string
		want             []string
	}{
		{"daily in spring", "30 2 * * *", "2026-03-28 12:00", []string{"03-29 03:30 CEST", "03-30 02:30 CEST"}},
		{"weekly in spring", "0 2 * * 0", "2026-03-28 12:00", []string{"03-29 03:00 CEST", "04-05 02:00 CEST"}},
		{"daily in autumn", "30 2 * * *", "2026-10-24 12:00", []string{"10-25 02:30 CEST", "10-26 02:30 CET"}},
		{"weekly in autumn", "0 2 * * 7", "2026-10-24 12:00", []string{"10-25 02:00 CEST", "11-01 02:00 CET"}},
		{"moved onto a regular time", "3 2,3 * * *", "2026-03-28 12:00", []string{"03-29 03:03 CEST", "03-30 02:03 CEST"}},
		{"hourly in spring", "0 * * * *", "2026-03-29 00:30", []string{"03-29 01:00 CET", "03-29 03:00 CEST"}},
		{"hourly in autumn", "0 * * * *", "2026-10-25 01:30", []string{"10-25 02:00 CEST", "10-25 02:00 CET", "10-25 03:00 CET"}},
		{"stepped in autumn", "0 */2 * * *", "2026-10-25 01:30", []string{"10-25 02:00 CEST", "10-25 02:00 CET", "10-25 04:00 CET"}},
	} {
		if got := times(t, tc.cron, tc.from, len(tc.want)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	// Asked in the second pass of the repeated hour.
	second := time.Date(2026, 10, 25, 1, 10, 0, 0, time.UTC)
	if got, err := (Schedule{}).Next(map[string]any{"cron": "30 2 * * *", "timezone": "Europe/Berlin"}, second); err != nil || got.Day() != 26 {
		t.Errorf("after %v: %v, %v", second, got, err)
	}
	// The clock change must not trip the MinSpacing check.
	for _, cron := range []string{"3 2,3 * * *", "57 1,2 * * *"} {
		if ps := (Schedule{}).CheckInputs(map[string]any{"cron": cron, "timezone": "Europe/Berlin"}); len(ps) != 0 {
			t.Errorf("%s: %v", cron, ps)
		}
	}
}

// TestSeveralTimesInTheGap follows each due time to the next, as the runner
// does; no time in the skipped hour may be lost.
func TestSeveralTimesInTheGap(t *testing.T) {
	for _, tc := range []struct {
		cron, zone, from string
		want             []string
	}{
		{"0,30 2 * * *", "Europe/Berlin", "2027-03-27T12:00:00Z", []string{"28 03:00", "28 03:30", "29 02:00", "29 02:30"}},
		{"*/15 2 * * *", "Europe/Berlin", "2027-03-27T12:00:00Z", []string{"28 03:00", "28 03:15", "28 03:30", "28 03:45", "29 02:00"}},
		{"0,30 2,3 * * *", "Europe/Berlin", "2027-03-27T12:00:00Z", []string{"28 03:00", "28 03:30", "29 02:00"}},
		{"30 2,4 * * *", "Europe/Berlin", "2027-03-27T12:00:00Z", []string{"28 03:30", "28 04:30", "29 02:30"}},
		{"0,30 2 * * *", "Australia/Sydney", "2027-10-02T02:00:00Z", []string{"03 03:00", "03 03:30", "04 02:00"}},
		{"*/15 2 * * *", "Australia/Sydney", "2027-10-02T02:00:00Z", []string{"03 03:00", "03 03:15", "03 03:30", "03 03:45", "04 02:00"}},
		{"0,30 2,3 * * *", "Australia/Sydney", "2027-10-02T02:00:00Z", []string{"03 03:00", "03 03:30", "04 02:00"}},
		{"0,30 0 * * *", "America/Santiago", "2027-09-04T12:00:00Z", []string{"05 01:00", "05 01:30", "06 00:00"}},
		// Lord Howe moves by half an hour: 2:20 is 2:50, past the regular 2:40.
		{"20,40 2 * * *", "Australia/Lord_Howe", "2027-10-02T02:00:00Z", []string{"03 02:40", "03 02:50", "04 02:20"}},
	} {
		loc, err := time.LoadLocation(tc.zone)
		if err != nil {
			t.Fatal(err)
		}
		at, err := time.Parse(time.RFC3339, tc.from)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for range tc.want {
			if at, err = (Schedule{}).Next(map[string]any{"cron": tc.cron, "timezone": tc.zone}, at); err != nil {
				t.Fatal(err)
			}
			got = append(got, at.In(loc).Format("02 15:04"))
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s in %s: %v, want %v", tc.cron, tc.zone, got, tc.want)
		}
	}
}

func TestSundayAsSeven(t *testing.T) {
	for in, want := range map[string]string{"7": "0", "1,7": "1,0", "5-7": "5,6,0", "1-7/2": "1,3,5,0", "0-7": "0,1,2,3,4,5,6,0", "1-5": "1-5", "sun": "sun", "*/7": "*/7", "8": "8"} {
		if got := sundayAsZero(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
	if got := times(t, "0 9 * * 6-7", "2026-05-01 12:00", 3); !slices.Equal(got, []string{"05-02 09:00 CEST", "05-03 09:00 CEST", "05-09 09:00 CEST"}) {
		t.Errorf("weekend: %v", got)
	}
}
