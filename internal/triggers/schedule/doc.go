// Package schedule is the trigger schedule.due: a five-field cron
// expression (github.com/robfig/cron/v3, parser only) in a named time zone
// (time/tzdata is embedded, so the server needs no zoneinfo). CheckInputs
// refuses expressions that do not parse, that never fire, and that fire
// twice within MinSpacing (5 minutes) anywhere in a year of the zone's
// real calendar, daylight saving changes included, and names the field that
// is wrong. Sunday may be 0 or 7. As usual in cron, a schedule with both a
// day of month and a day of week fires when either matches.
//
// Daylight saving: a schedule with fixed hours follows the wall clock. A time
// the clocks skip fires later by the length of the gap, and one they repeat
// fires the first time only. With * or a step in the hour field it follows
// real time.
//
// The engine keeps each schedule's next due time in workflow_triggers,
// computed on save and on enable (from now, so time spent disabled is not
// caught up) and cleared while the workflow is disabled. Runner.Tick asks
// the host for due schedules and starts one run per schedule, moving its
// due time from the time it found to the next one after now in the same
// transaction (triggers.Advance): after downtime the missed times give one
// run, and two ticks or a crash never give two runs for one due time. The
// clock is injectable (Runner.Now); Wake makes Run look at once after a
// save.
package schedule
