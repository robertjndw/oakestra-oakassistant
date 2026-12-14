// Package features owns the repo_features table and the feature registry.
//
// A Feature is the server side of one thing the addon does (pr_review,
// issue_triage, bug_enrichment, fix_issue): which jobs an event creates (Triggers,
// ManualTrigger), what the runner's spec contains (Prepare), the result
// schema, and how a result reaches the forge (Publish, also as a dry run
// that only renders a Preview). The runner side of each feature (prompt
// assembly, result type and schema) lives in package featurekit, which
// the runner binary can import; implementations here reuse its schema.
//
// Registry is the ordered set the UI renders at GET /admin/v1/features
// and the admin API validates modes and options against. Builtin lists the four known
// features as Planned placeholders (listed, modes storable, no jobs) and
// lets cmd replace them with implementations, so the ids, which
// repo_features and jobs rows refer to, never change.
//
// A repository without a row for a feature uses DefaultMode (suggest), as
// the schema's column default says. Rows for ids that are no longer known
// are ignored rather than deleted, so a downgrade does not lose settings.
// Options are a per repository JSON object the feature interprets and
// validates (ValidateOptions; Info.DefaultOptions documents the defaults
// for the UI). An absent key means its default, so {} is always valid.
// List also fills Info.DefaultMaxSteps from the feature's kit, so the
// Settings page shows the steps a job gets without repeating them.
//
// A Trigger is Manual when a person with the right to it asked (a comment
// command, the admin API): it is not capped and may rerun a failed or
// cancelled job of the same key. Rerun gives only the second half to a
// trigger that stays capped. A Feature may implement ExistingJobObserver
// to hear about a trigger of its own that started nothing because its job
// exists, and QueuedObserver to hear when one did become a job, which is
// the first point where an acknowledgement on the forge is true.
//
// A feature whose jobs come in kinds (fix_issue: plan, implement,
// feedback) names the kind in Trigger.Phase; it is stored on the job and
// comes back in Job.Phase, and the runner gets it in the spec. A
// Trigger.Author names who asked when the event does not (the person who
// approved a plan), for the flood caps and the job list. An editing job's
// uploaded files reach Publish as Job.Changes, untrusted: the publisher
// validates paths and sizes again. Prepared.ToolSet asks for the tools
// (package jobs decides what is granted) and Prepared.MaxChangedFiles caps
// an editing job's files.
//
// A Feature may implement Watcher for what the forge reports through no
// event (reactions on a comment, feedback on a pull request): package jobs
// calls Watch after every poll of a repository where the feature is not
// off and enqueues the triggers it returns like those of an event.
//
// A Feature that keeps state of its own across jobs may implement
// JobEndObserver: Publish never runs for a job that failed or was
// cancelled, so package jobs calls JobEnded once when a real job moves into
// failed or cancelled (not on a retry, not for a dry run, not while the
// feature is off or another of its jobs on the subject is live), with the
// job's stored error as a plain sentence. It is a courtesy beside the job's
// state change, bounded by a timeout, and a reason may be the feature's
// own Skip, so it must only act on state the job itself left behind.
//
// Preview.Title is a pull request's title (Kind "pull"); Body is then its
// description alone.
//
// A Feature may implement Backfiller to run on what a repository already
// had before it was watched; List sets Info.Backfill for those, which is
// what makes the UI offer it. Package jobs filters the candidates and
// queues the jobs.
//
// # Follow-ups
//
// Publish may ask for follow-up jobs (Preview.FollowUps: a feature and a
// dedupe key on the same subject). Package jobs queues them after a real
// publish, never after a dry run, and only when the target feature is
// implemented and not off; a publish that left out its comment
// (Preview.NoComment) still queues them. A follow-up job never queues follow-ups of its
// own and a feature cannot follow up on itself, so chains end after one
// step; the dedupe key makes a follow-up and the target's own trigger for
// the same subject collapse into one job (triage and the bug label
// trigger of bug_enrichment both use KeyBugReport).
//
// # Outcomes
//
// A Feature may also implement OutcomeChecker. Package jobs then calls
// CheckOutcome once per job that published for real (Preview.Posted: the
// publish wrote a comment, labels, assignees or an issue type, so a
// triage that only set labels counts and one that changed nothing does
// not), a week after the publish (Job.PublishedAt is set for that call only), stores the answer on
// the job, and the admin API hands a repository's stored answers to
// SummarizeOutcomes. CheckOutcome only reads the forge.
//
// # Issue features and model text
//
// issues.go holds what issue_triage and bug_enrichment share: reading an
// issue with its comments (the bot's own excluded) and the default
// branch head, which pins the checkout as a SHA; eligibility (open, not a
// pull request, not the bot's own); and the /oak command check (write
// access, an open issue). text.go defuses model text before it reaches a
// comment: SafeText breaks every @mention, code included, and @ written as
// an HTML character reference, so nobody is notified,
// NoMarkers breaks HTML comment openers so model text can never carry
// another feature's upsert marker, Code renders logins and labels as code
// spans. CapComment cuts a rendered comment to the forge's limit
// (CommentLimit: Capabilities.MaxCommentRunes, or MaxCommentRunes when the
// forge names none).
package features
