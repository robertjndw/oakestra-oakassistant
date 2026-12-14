// Package poller is the reconciliation loop that turns forge state into
// events. It owns repositories.poll_state, last_polled_at and last_error.
//
// Run wakes every Tick, lists the enabled repositories and polls each one
// that is due (its poll_interval, else the default_poll_interval setting,
// else 60s since last_polled_at), one after the other. Per repository it
// polls three streams through the Forge: changed issues, changed pull
// requests and new comments, each from its own cursor with the ETag of the
// previous answer, so an unchanged repository costs three not-modified
// answers.
//
// The first poll of a repository (empty or unknown poll_state) is a
// baseline: it records the time, sets every cursor to it (minus two
// minutes of clock skew) and remembers the head SHA of each open pull
// request. It emits nothing, so adding a repository never triages its
// backlog. Items stamped at or before the baseline are history: they are
// recorded silently when they show up and never produce "opened" events.
//
// Each listed item is diffed against the state: issues by updated_at and
// open/closed, pull requests by updated_at, head SHA, draft and whether
// the bot or its handle (forge.Forge.Handle) is a requested reviewer, comments by id (ids grow with creation
// time, so an id at or below the highest seen before this poll is an
// edit; the highest id is raised only after the whole listing was
// delivered, since an edited older comment is listed after newer ones).
// The bot's own comments are skipped. Events go to the Sink in order; the
// cursor moves past an item only after the Sink accepted all of its
// events, and a Sink error stores the progress made so far and clears
// that stream's ETag. An event the Sink keeps failing on is skipped after
// MaxRedeliveries attempts (rate limits do not count) with a warning, and
// a *forge.SkippedEvent from the Sink (a flood cap) is accepted with its
// reason as a warning, so no single item wedges a stream. Polls of one
// repository never overlap: PollRepository (the setup checklist) waits
// for a running scheduled poll and the other way round.
// The state is written after every poll, also when it failed, so a
// restart resumes where the last poll ended and a normal run never emits
// the same change twice. A crash between Handle and the write can repeat
// events; the Sink dedupes by Event.TriggerID.
//
// Failures back off per repository (the interval, doubled per failure,
// capped at MaxBackoff) and are stored in last_error; a success clears
// both. last_error is shown to people, so it holds forge.PlainError's
// sentence, never the raw error (that goes to the log); each poll also
// tells the Forges (Observe) how the connection fared, so a rejected
// credential shows on the connection too. A *forge.RateLimitError holds every repository of that connection
// until RetryAt, since they share one budget. Back-off state is in memory,
// so a restart retries at once. Other repositories keep being polled.
//
// Page caps: a truncated issue or comment listing is continued at the next
// tick from the advanced cursor. Pull requests are listed newest first, so
// a truncated listing loses the oldest changes; that is recorded in
// last_error as a warning without backing off. Items a Forge left out of a
// page because one alone was too large to read (Page.Skipped) are named
// in the warning too.
//
// Known limits: a repository that was disabled catches up on changes from
// while it was off when it is enabled again; a pull request beyond the
// open-pull cap at baseline reports its first later push as an update.
// Closed items are forgotten 30 days after their last change.
package poller
