package schedule

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	// Time zones are named in workflows, so their rules ship with the
	// binary: the server image has no zoneinfo of its own.
	_ "time/tzdata"

	"github.com/robfig/cron/v3"

	"github.com/robertjndw/oakestra-oakassistant/internal/triggers"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Event is the name of the trigger's event.
const Event = workflow.EventScheduleDue

// MinSpacing is the least time between two due times of one schedule. A
// schedule is judged over a whole year in its time zone, daylight saving
// changes included, not only by its first two times.
const MinSpacing = 5 * time.Minute

// DefaultInterval is how often the runner looks for due schedules when
// nothing wakes it.
const DefaultInterval = 15 * time.Second

// parser reads the five standard fields only: no seconds, no descriptors
// such as @hourly, no time zone prefix (the zone is an input of its own).
var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// Schedule is the trigger that fires at the times of a cron expression in
// a time zone.
type Schedule struct{}

var (
	_ triggers.Trigger   = Schedule{}
	_ triggers.Scheduled = Schedule{}
)

// spec is a schedule as its with says.
type spec struct {
	sched cron.Schedule
	loc   *time.Location
	// fixed is true when the hour field names hours (no * or step). Such a
	// schedule must not lose or repeat a time over a clock change.
	fixed bool
}

// next is the first time after after, in the schedule's zone; zero when
// there is none. An hourly or stepped schedule follows real time. One with
// fixed hours follows the wall clock: a time skipped in spring moves by the
// length of the gap (2:30 becomes 3:30 that day), which keeps its distance
// to the schedule's other times, and one repeated in autumn fires the first
// time only.
func (s spec) next(after time.Time) time.Time {
	local := after.In(s.loc)
	if !s.fixed {
		return s.sched.Next(local)
	}
	wall := shown(local)
	// Right after a gap, moved times that are not yet due are behind wall,
	// so look back by the gap.
	_, now := local.Zone()
	_, before := local.Add(-maxGap).Zone()
	if now > before {
		wall = wall.Add(-time.Duration(now-before) * time.Second)
	}
	var best time.Time
	for {
		wall = s.sched.Next(wall)
		// A moved time can fire after a regular one that is later on the
		// wall clock (2:30 becomes 3:30, 3:00 stays), so keep looking until
		// wall has passed best.
		if wall.IsZero() || (!best.IsZero() && !wall.Before(shown(best))) {
			return best
		}
		// at can be past in the second pass of a repeated hour, or when a
		// moved time falls on a regular one.
		if at := instant(wall, s.loc); at.After(after) && (best.IsZero() || at.Before(best)) {
			best = at
		}
	}
}

// maxGap is longer than any daylight saving change.
const maxGap = 3 * time.Hour

// shown is the wall clock time of t in its zone, as a UTC value.
func shown(t time.Time) time.Time {
	_, offset := t.Zone()
	return t.Add(time.Duration(offset) * time.Second).UTC()
}

// instant is when the clocks of loc show wall (a UTC value): the first time
// if they do so twice, and by the offset before the change if they never do.
func instant(wall time.Time, loc *time.Location) time.Time {
	_, before := wall.Add(-24 * time.Hour).In(loc).Zone()
	_, later := wall.Add(24 * time.Hour).In(loc).Zone()
	first := wall.Add(-time.Duration(before) * time.Second).In(loc)
	for _, offset := range []int{before, later} {
		at := wall.Add(-time.Duration(offset) * time.Second).In(loc)
		if at.Hour() == wall.Hour() && at.Minute() == wall.Minute() {
			return at
		}
	}
	return first
}

var cronFields = [5]struct{ name, takes string }{
	{"minute", "0 to 59"}, {"hour", "0 to 23"}, {"day of month", "1 to 31"}, {"month", "1 to 12 or jan to dec"},
	{"day of week", "0 to 7 (0 and 7 are Sunday) or sun to sat"},
}

// parseCron reads the five fields; problem says which one is wrong.
func parseCron(expr string) (sched cron.Schedule, fixed bool, problem string) {
	fields := strings.Fields(expr)
	if len(fields) != len(cronFields) {
		return nil, false, fmt.Sprintf("%q is not a cron expression of five fields (minute, hour, day of month, month, day of week), such as \"0 6 * * 1\"; it has %d.", clip(expr), len(fields))
	}
	fields[4] = sundayAsZero(fields[4])
	for i, f := range fields {
		alone := []string{"*", "*", "*", "*", "*"}
		alone[i] = f
		if _, err := parser.Parse(strings.Join(alone, " ")); err != nil {
			return nil, false, fmt.Sprintf("The %s %q of the cron expression cannot be read; it takes * or %s, also as lists (1,3), ranges (1-5) and steps (*/2).",
				cronFields[i].name, clip(f), cronFields[i].takes)
		}
	}
	sched, err := parser.Parse(strings.Join(fields, " "))
	if err != nil {
		return nil, false, fmt.Sprintf("%q is not a cron expression of five fields (minute, hour, day of month, month, day of week), such as \"0 6 * * 1\".", clip(expr))
	}
	return sched, !strings.ContainsAny(fields[1], "*/?"), ""
}

// sundayAsZero rewrites Sunday as 7 to 0 in a day of week field, since the
// parser does not accept 7.
func sundayAsZero(field string) string {
	parts := strings.Split(field, ",")
	for i, p := range parts {
		if p == "7" {
			parts[i] = "0"
			continue
		}
		days, step, stepped := strings.Cut(p, "/")
		from, ok := strings.CutSuffix(days, "-7")
		lo, err := strconv.Atoi(from)
		if !ok || err != nil || lo < 0 || lo > 7 {
			continue
		}
		by := 1
		if stepped {
			if by, err = strconv.Atoi(step); err != nil || by < 1 {
				continue
			}
		}
		var list []string
		for d := lo; d <= 7; d += by {
			list = append(list, strconv.Itoa(d%7))
		}
		parts[i] = strings.Join(list, ",")
	}
	return strings.Join(parts, ",")
}

func parse(with map[string]any) (spec, []triggers.Problem) {
	expr, _ := with["cron"].(string)
	expr = strings.TrimSpace(expr)
	zone, _ := with["timezone"].(string)
	if zone == "" {
		zone = "UTC"
	}
	var ps []triggers.Problem
	var s spec
	switch {
	case expr == "":
		ps = append(ps, triggers.Problem{Field: "cron", Message: "Give the schedule its times as five cron fields, such as \"0 6 * * 1\" for Mondays at 6:00."})
	case strings.HasPrefix(expr, "@") || strings.Contains(expr, "TZ="):
		ps = append(ps, triggers.Problem{Field: "cron", Message: "Write the five cron fields (minute, hour, day of month, month, day of week); the time zone goes under timezone."})
	default:
		var problem string
		if s.sched, s.fixed, problem = parseCron(expr); problem != "" {
			ps = append(ps, triggers.Problem{Field: "cron", Message: problem})
		}
	}
	if zone == "Local" {
		ps = append(ps, triggers.Problem{Field: "timezone", Message: "Name the time zone, such as Europe/Berlin or UTC: the server's own zone is not part of the workflow."})
	} else if loc, err := time.LoadLocation(zone); err != nil {
		ps = append(ps, triggers.Problem{Field: "timezone", Message: fmt.Sprintf("%q is not a time zone such as Europe/Berlin or UTC.", clip(zone))})
	} else {
		s.loc = loc
	}
	return s, ps
}

func clip(s string) string {
	if len(s) > 60 {
		return s[:60]
	}
	return s
}

// CheckInputs implements triggers.Trigger: the expression parses, the zone
// exists, the schedule fires at all and never twice within MinSpacing.
func (Schedule) CheckInputs(with map[string]any) []triggers.Problem {
	s, ps := parse(with)
	if len(ps) > 0 {
		return ps
	}
	if msg := spacing(s); msg != "" {
		return []triggers.Problem{{Field: "cron", Message: msg}}
	}
	return nil
}

// maxPerYear bounds the walk over a year: a schedule whose times are at
// least MinSpacing apart has at most this many, so one with more fails the
// check anyway.
var maxPerYear = int((366*24*time.Hour)/MinSpacing) + 2

// spacing walks a year of the schedule's times, from a fixed start in its
// zone so both daylight saving changes are on the way, and says what is
// wrong: no time at all, or two closer than MinSpacing.
func spacing(s spec) string {
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, s.loc)
	end := start.AddDate(1, 0, 1)
	prev := s.next(start)
	if prev.IsZero() || prev.After(start.AddDate(4, 0, 0)) {
		return "The schedule never fires; check the day of month and the month."
	}
	for range maxPerYear {
		next := s.next(prev)
		if next.IsZero() || next.After(end) {
			return ""
		}
		if next.Sub(prev) < MinSpacing {
			return fmt.Sprintf("The schedule fires at %s and again at %s; its times must be at least %d minutes apart.",
				prev.Format("2006-01-02 15:04 MST"), next.Format("15:04 MST"), int(MinSpacing/time.Minute))
		}
		prev = next
	}
	return fmt.Sprintf("The schedule fires more often than every %d minutes.", int(MinSpacing/time.Minute))
}

// Next implements triggers.Scheduled.
func (Schedule) Next(with map[string]any, after time.Time) (time.Time, error) {
	s, ps := parse(with)
	if len(ps) > 0 {
		return time.Time{}, errors.New(ps[0].Message)
	}
	next := s.next(after)
	if next.IsZero() {
		return time.Time{}, errors.New("the schedule never fires")
	}
	return next.UTC(), nil
}

// Manual implements triggers.Trigger: a run started by hand is due now.
func (Schedule) Manual(m triggers.ManualStart) (map[string]any, []triggers.Problem) {
	return fields(m.Now), nil
}

func fields(at time.Time) map[string]any {
	return map[string]any{"scheduled_at": at.UTC().Format(time.RFC3339)}
}

// Runner fires due schedules: it asks the host for the triggers whose time
// came and starts one run for each, moving the due time on in the same
// transaction. After downtime a schedule gets one run for all the times it
// missed, never one per time.
type Runner struct {
	Host     triggers.Host
	Now      func() time.Time
	Interval time.Duration
	Logger   *slog.Logger
	wake     chan struct{}
}

// NewRunner returns a Runner over host.
func NewRunner(host triggers.Host, logger *slog.Logger) *Runner {
	if logger == nil {
		logger = slog.Default()
	}
	return &Runner{Host: host, Now: time.Now, Interval: DefaultInterval, Logger: logger, wake: make(chan struct{}, 1)}
}

// Wake makes Run look at once, after a save moved a due time.
func (r *Runner) Wake() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Run fires due schedules until ctx ends.
func (r *Runner) Run(ctx context.Context) error {
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		case <-r.wake:
		}
		if err := r.Tick(ctx); err != nil && ctx.Err() == nil {
			r.Logger.Warn("schedule: cannot fire due schedules", "err", err)
		}
		t.Reset(r.Interval)
	}
}

// Tick starts a run for every schedule due now.
func (r *Runner) Tick(ctx context.Context) error {
	now := r.Now()
	due, err := r.Host.Due(ctx, Event, now)
	if err != nil {
		return err
	}
	var errs []error
	for _, d := range due {
		// The next time after now, not after the missed one: whatever was
		// missed while the server was down is this one run.
		next, nerr := Schedule{}.Next(d.With, now)
		if nerr != nil {
			next = time.Time{}
		}
		res, err := r.Host.Start(ctx, triggers.Start{
			WorkflowID: d.WorkflowID, TriggerKey: d.TriggerKey, Event: Event,
			Scope:     "due:" + strconv.FormatInt(d.At.UnixMilli(), 10),
			Fields:    fields(d.At),
			Automatic: true,
			Advance:   &triggers.Advance{From: d.At, To: next},
		})
		if capped, ok := errors.AsType[*triggers.CappedError](err); ok {
			r.Logger.Warn("schedule: run skipped by the flood cap", "workflow", d.WorkflowID, "trigger", d.TriggerKey, "reason", capped.Reason)
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if res.Status == triggers.StatusStarted {
			r.Logger.Info("schedule: run started", "workflow", d.WorkflowID, "trigger", d.TriggerKey, "due", d.At)
		}
	}
	return errors.Join(errs...)
}

// Block is the catalog entry and implementation of schedule.due.
func Block() triggers.Block {
	return triggers.Block{Impl: Schedule{}, Event: workflow.EventType{
		Name: Event, Title: "Schedule", Category: workflow.CategoryGeneral, Icon: "calendar-clock", Source: workflow.SourceSchedule,
		TriggerSummary: "Starts at set times, such as every Monday at 9.",
		Description: "Starts a run at the times of a cron expression in a time zone, at least 5 minutes apart. " +
			"After the server was down, the times it missed give one run, not one each.",
		Inputs: []workflow.Input{
			{Name: "cron", Type: workflow.TypeString, Literal: true, Required: true, MaxLength: 100,
				Description: "Five cron fields: minute, hour, day of month, month and day of week, such as \"0 6 * * 1\" for Mondays at 6:00. Sunday is 0 or 7. When both the day of month and the day of week are set, it fires on days that match either one."},
			{Name: "timezone", Type: workflow.TypeString, Literal: true, Default: "UTC", MaxLength: 64,
				Description: "The time zone of the schedule, such as Europe/Berlin. With fixed hours, a time skipped when the clocks change fires an hour later that day, and a repeated one fires once."},
		},
		Fields: []workflow.Output{
			{Name: "scheduled_at", Type: workflow.TypeString, Description: "The due time the run is for, in RFC 3339 (UTC)."},
		},
	}}
}
