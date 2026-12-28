import { cn, focusRingClassName, formatDateTime, formatRelativeTime, plural, StatusBadge, type StatusTone } from '@oakestra/ui';

import { type Cases, type Decisions, fieldOf, type Job, type JobState, type Match, type Preview, type RunState, type RunStepState, type StepUsage } from './api';
import { upperFirst } from './values';

export { fieldOf };

/**
 * A link inside running text (alerts, field help). It keeps the colour of the text around it,
 * because alerts tint their text, so the underline is what marks it as a link.
 */
export const inlineLinkClassName = cn('oas:rounded-sm oas:font-medium oas:underline oas:underline-offset-2', focusRingClassName);

type Subject = { number: number; title: string } | null | undefined;

/** A job of a run without an item has no subject; number 0 means the same. */
export const hasSubject = (subject: Subject): subject is { number: number; title: string } => !!subject && subject.number > 0;

/** What a run or job is about: the item's number and title, or the fallback (the workflow or kit) where nothing started it on an item. */
export function SubjectTitle({ subject, fallback }: { subject: Subject; fallback: string }) {
  if (!hasSubject(subject)) return <>{fallback}</>;
  return (
    <>
      <span className="oas:font-normal oas:text-muted-foreground oas:tabular-nums">#{subject.number}</span> {subject.title}
    </>
  );
}

export const subjectName = (subject: Subject, fallback: string): string => (hasSubject(subject) ? `#${subject.number} ${subject.title}` : fallback);

export function formatRelative(ms: number | null | undefined): string {
  return ms == null ? 'never' : formatRelativeTime(ms);
}

export function formatTime(ms: number | null | undefined): string {
  return ms == null ? 'never' : formatDateTime(new Date(ms));
}

/** "2 min 5 s". Milliseconds in, the two most significant units out. */
export function formatDuration(ms: number): string {
  const seconds = Math.max(0, Math.round(ms / 1000));
  if (seconds < 60) return `${seconds} s`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes} min ${seconds % 60} s`;
  return `${Math.floor(minutes / 60)} h ${minutes % 60} min`;
}

const compact = new Intl.NumberFormat('en', { notation: 'compact', maximumFractionDigits: 1 });
export const formatCount = (n: number): string => (n < 1000 ? String(n) : compact.format(n));

type UsageCounts = Pick<StepUsage, 'turns_used' | 'max_turns' | 'tokens_used' | 'token_ceiling'>;

/**
 * "39/80 turns, 706.8K/5.8M tokens". A turn is one model call of the agent. Null while nothing is known, so callers pick their own
 * placeholder. Turns stay 0 until the runner delivered a result, and a job that never launched has no
 * limits; each part is left out then rather than shown as "0/80".
 */
export function usageLine({ turns_used: turns, max_turns: maxTurns, tokens_used: tokens, token_ceiling: ceiling }: UsageCounts): string | null {
  const parts: string[] = [];
  if (turns > 0) parts.push(maxTurns ? `${turns}/${plural(maxTurns, 'turn')}` : plural(turns, 'turn'));
  if (tokens > 0) parts.push(ceiling ? `${formatCount(tokens)}/${formatCount(ceiling)} tokens` : `${formatCount(tokens)} tokens`);
  return parts.length > 0 ? parts.join(', ') : null;
}

/** A job's usage as a run's step rows carry it. */
export const jobUsage = ({ llm_usage: used, limits }: Pick<Job, 'llm_usage' | 'limits'>): UsageCounts => ({
  turns_used: used.steps,
  max_turns: limits?.max_steps ?? 0,
  tokens_used: used.prompt_tokens + used.completion_tokens,
  token_ceiling: limits?.token_ceiling ?? 0,
});

/**
 * The runner kits behind the agent step types, named by the step types that use them for the Models
 * and Settings pages. The kit ids are the keys of `job_max_steps` and `kit_models`;
 * `default_max_steps` is the turns a job of the kit may take unless the settings say otherwise
 * (internal/kit).
 */
export interface Kit {
  id: string;
  label: string;
  default_max_steps: number;
}

export const KITS: readonly Kit[] = [
  { id: 'review', label: 'Review steps', default_max_steps: 80 },
  { id: 'triage', label: 'Triage steps', default_max_steps: 25 },
  { id: 'enrich', label: 'Enrichment steps', default_max_steps: 60 },
  { id: 'fix', label: 'Fix steps (plan, implement, feedback)', default_max_steps: 100 },
  { id: 'agent', label: 'Agent steps', default_max_steps: 80 },
];

export const kitLabel = (id: string): string => KITS.find((k) => k.id === id)?.label ?? id;

/** The step of a fix job; other kits have no phase. */
export const JOB_PHASE_LABELS: Record<string, string> = {
  plan: 'Plan',
  implement: 'Implement',
  feedback: 'Feedback',
};

const JOB_STATE_LABELS: Record<JobState, string> = {
  queued: 'Waiting',
  launching: 'Starting',
  running: 'Running',
  done: 'Done',
  failed: 'Failed',
  cancelled: 'Cancelled',
};

const JOB_STATE_TONES: Record<JobState, StatusTone> = {
  queued: 'neutral',
  launching: 'info',
  running: 'info',
  done: 'success',
  failed: 'destructive',
  cancelled: 'neutral',
};

export function JobStateBadge({ state }: { state: JobState }) {
  const active = state === 'launching' || state === 'running';
  return (
    <StatusBadge tone={JOB_STATE_TONES[state] ?? 'neutral'} pulse={active}>
      {JOB_STATE_LABELS[state] ?? state}
    </StatusBadge>
  );
}

/** The error's message when it concerns `field`, else nothing. */
export function errorFor(error: unknown, ...fields: string[]): string | undefined {
  const f = fieldOf(error);
  return f && fields.includes(f.field) ? f.message : undefined;
}

/** The error text unless it is a message already shown at a field. */
export function formLevelError(error: unknown, ...fields: string[]): unknown {
  return error && !errorFor(error, ...fields) ? error : undefined;
}

/**
 * Leaves the page with a form POST to `url`. A forge's registration flow may take its settings only
 * this way, and in this tab, so that it can send the person back here afterwards.
 */
export function postForm(url: string, fields: Record<string, string>): void {
  const form = document.createElement('form');
  form.method = 'post';
  form.action = url;
  form.hidden = true;
  for (const [name, value] of Object.entries(fields)) {
    const input = document.createElement('input');
    input.type = 'hidden';
    input.name = name;
    input.value = value;
    form.append(input);
  }
  document.body.append(form);
  form.submit();
}

export function readFileText(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(typeof reader.result === 'string' ? reader.result : '');
    reader.onerror = () => reject(new Error('Could not read the file.'));
    reader.readAsText(file);
  });
}

/** Links come from the forge; only web addresses are used as a link target. */
export const safeHref = (url: string | undefined): string | undefined =>
  url && /^https?:\/\//i.test(url) ? url : undefined;

const GO_UNITS: Record<string, number> = { ns: 1e-9, us: 1e-6, 'µs': 1e-6, ms: 1e-3, s: 1, m: 60, h: 3600 };

/**
 * Seconds in a Go duration such as "90s", "1h30m" or "10m0s", the form the backend stores the
 * duration settings in. Null for anything Go would not parse either.
 */
export function parseGoDuration(text: string): number | null {
  const s = text.trim();
  if (s === '0') return 0;
  const parts = [...s.matchAll(/(\d+(?:\.\d*)?|\.\d+)(ns|us|µs|ms|s|m|h)/g)];
  if (parts.length === 0 || parts.map((p) => p[0]).join('') !== s) return null;
  return parts.reduce((sum, p) => sum + Number(p[1]) * (GO_UNITS[p[2] ?? ''] ?? 0), 0);
}

/** The shortest Go duration for whole seconds: 90 is "1m30s", 3600 is "1h". */
export function goDuration(seconds: number): string {
  const h = Math.floor(seconds / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  const s = Math.round(seconds % 60);
  const text = `${h ? `${h}h` : ''}${m ? `${m}m` : ''}${s ? `${s}s` : ''}`;
  return text || '0s';
}

/** "15 s", "2 min", "1 h 30 min", for a person reading a setting. */
export function formatSeconds(seconds: number): string {
  if (seconds < 60) return `${Math.round(seconds)} s`;
  const h = Math.floor(seconds / 3600);
  const m = Math.round((seconds % 3600) / 60);
  if (h === 0) return `${m} min`;
  return m === 0 ? `${h} h` : `${h} h ${m} min`;
}

export const formatPercent = (probability: number): string => `${Math.round(probability * 100)}%`;

/** The decisions block of a job's raw result, read defensively since the result is not typed. */
export function decisionsOf(result: unknown): Decisions | undefined {
  if (typeof result !== 'object' || result === null) return undefined;
  const d = (result as { decisions?: unknown }).decisions;
  if (typeof d !== 'object' || d === null) return undefined;
  const block = d as Partial<Decisions>;
  if (typeof block.model !== 'string' || !block.model) return undefined;
  return {
    ...block,
    model: block.model,
    depth: block.depth === 'fast' ? 'fast' : 'thorough',
    duration_ms: typeof block.duration_ms === 'number' ? block.duration_ms : 0,
    threshold: typeof block.threshold === 'number' ? block.threshold : 0,
  };
}

const DECIDED_FIELDS: [keyof Decisions, string][] = [
  ['type', 'type'],
  ['labels', 'labels'],
  ['duplicates', 'duplicates'],
  ['missing', 'missing information'],
  ['severity', 'severity'],
];

/**
 * What the decision model settled, as a sentence start ("Type and labels"). The backend only
 * puts a field into the block when the model answered all of it, so the keys are the list.
 */
export function decidedFields(decisions: Decisions): string {
  const names = DECIDED_FIELDS.filter(([key]) => decisions[key] !== undefined).map(([, name]) => name);
  if (names.length === 0) return 'Nothing';
  const text = names.length === 1 ? names[0]! : `${names.slice(0, -1).join(', ')} and ${names.at(-1)}`;
  return upperFirst(text);
}

/** A decision model often answers in milliseconds, which a seconds format would show as "0.0 s". */
export function decisionTime(ms: number): string {
  if (ms < 1) return 'under 1 ms';
  if (ms < 1000) return `${Math.round(ms)} ms`;
  return `${(ms / 1000).toFixed(1)} s`;
}

type EventSource = 'server' | 'runner';

/**
 * The server stores every job event with a "server: " or "runner: " prefix. The log shows the
 * source as a column instead; a message without one is shown whole.
 */
export function splitEvent(message: string): { source?: EventSource; text: string } {
  for (const source of ['server', 'runner'] as const) {
    if (message.startsWith(`${source}: `)) return { source, text: message.slice(source.length + 2) };
  }
  return { text: message };
}

/** "+1:05" or "+1:02:03": how long after the job was created a log line came in. */
export function formatOffset(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000));
  const s = String(total % 60).padStart(2, '0');
  const minutes = Math.floor(total / 60);
  if (minutes < 60) return `+${minutes}:${s}`;
  return `+${Math.floor(minutes / 60)}:${String(minutes % 60).padStart(2, '0')}:${s}`;
}

/** What a preview is called; a kind not listed here is a comment. */
export const PREVIEW_TITLES: Record<string, string> = {
  review: 'Review',
  plan: 'Plan',
  pull: 'Pull request',
  feedback: 'Feedback',
  issue: 'Issue',
  message: 'Message',
  request: 'Request',
};

/** Previews of what goes to an integration: the forge has no part in them. */
export const isSent = (preview: Pick<Preview, 'kind'>) => preview.kind === 'message' || preview.kind === 'request';

/** An agent step writes nothing itself: outside a dry run its preview is a draft, whether or not a later step posts it. */
export const isDraft = (preview: Preview, dryRun: boolean): boolean => !dryRun && !preview.posted && !preview.already_posted && !isSent(preview);

/** What a job wrote, in one line: "Review, 3 inline comments, posted". */
export function previewSummary(preview: Preview, dryRun: boolean, forge = 'the code host'): string {
  const parts = [PREVIEW_TITLES[preview.kind] ?? 'Comment'];
  if (preview.files?.length) parts.push(plural(preview.files.length, 'file'));
  if (preview.comments?.length) parts.push(plural(preview.comments.length, 'inline comment'));
  if (preview.labels?.length) parts.push(plural(preview.labels.length, 'label'));
  if (preview.assignees?.length) parts.push(plural(preview.assignees.length, 'assignee'));
  if (preview.posted && !dryRun) parts.push('posted');
  else if (preview.already_posted) parts.push(`already on ${forge} from an earlier run`);
  else parts.push(dryRun ? 'not posted (dry run)' : 'not posted');
  return parts.join(', ');
}

/** Run time, or time so far. The wait for a slot is listed apart since a long one means the concurrency limits are too low. */
export function jobDuration(job: Pick<Job, 'created_at' | 'started_at' | 'finished_at'>, now: number): string | undefined {
  const { created_at: created, started_at: started, finished_at: finished } = job;
  if (!started) return finished ? undefined : `Waiting for ${formatDuration(now - created)}`;
  const waited = started - created >= 1000 ? `, after waiting ${formatDuration(started - created)}` : '';
  if (!finished) return `Running for ${formatDuration(now - started)}${waited}`;
  return `${formatDuration(finished - started)}${waited}`;
}

export const RUN_STATE_LABELS: Record<RunState, string> = {
  running: 'Running',
  waiting: 'Waiting',
  done: 'Done',
  skipped: 'Skipped',
  failed: 'Failed',
  cancelled: 'Cancelled',
};

const RUN_STATE_TONES: Record<RunState, StatusTone> = {
  running: 'info',
  waiting: 'warning',
  done: 'success',
  skipped: 'neutral',
  failed: 'destructive',
  cancelled: 'neutral',
};

export function RunStateBadge({ state }: { state: RunState }) {
  return (
    <StatusBadge tone={RUN_STATE_TONES[state] ?? 'neutral'} pulse={state === 'running'}>
      {RUN_STATE_LABELS[state] ?? state}
    </StatusBadge>
  );
}

const STEP_STATE_TONES: Record<string, StatusTone> = {
  running: 'info',
  waiting: 'warning',
  done: 'success',
  failed: 'destructive',
};

export function StepStateBadge({ state }: { state: RunStepState }) {
  return (
    <StatusBadge tone={STEP_STATE_TONES[state] ?? 'neutral'} pulse={state === 'running'}>
      {upperFirst(state)}
    </StatusBadge>
  );
}

/** "14d" as the backend writes a wait's timeout, in words. */
export function formatTimeout(text: string): string {
  const m = /^(\d+)([mhd])$/.exec(text);
  if (!m) return text;
  const unit = { m: 'minute', h: 'hour', d: 'day' }[m[2] ?? ''] ?? '';
  return plural(Number(m[1]), unit);
}

/** What one matcher of a wait or a trigger means, for someone who never read the definition. `title` names the events not worded here. */
export function describeMatch(m: Match, title: (event: string) => string = (event) => event): string {
  const by = m.from && m.from.length > 0 ? ` by ${m.from.join(' or ')}` : '';
  // Commands and a thumbs-up only count from people who may write to the repository, named or not.
  const byWriter = by || ' by anyone with write access';
  if (m.command) return `the "/oak ${m.command}" command${m.of ? ` on the ${m.of === 'pr' ? 'pull request' : `result of ${m.of}`}` : ''}${byWriter}`;
  switch (m.event) {
    case 'comment.thumbs_up':
      return `a thumbs-up${m.of ? ` on the comment of the step ${m.of}` : ''}${byWriter}`;
    case 'pull.feedback':
      return `review feedback on the pull request${by}`;
    case 'pull.closed':
      return 'the pull request being closed or merged';
    case 'issue.closed':
      return 'the issue being closed';
    case 'dashboard.answered':
      return "an answer on the run's page";
    default:
      return `${m.event ? title(m.event) : 'an event'}${m.by === 'item_author' ? ' by the author of the issue or pull request' : by}`;
  }
}

/** Every case of an open wait on its own line: "approved: a thumbs-up or the approve command". */
export function describeCases(cases: Cases, title?: (event: string) => string): string[] {
  return Object.entries(cases).map(([name, matchers]) => `${name}: ${matchers.map((m) => describeMatch(m, title)).join(' or ')}`);
}

/**
 * How a run started, worded to follow "started": "by hand by dev", "by the command /oak review from
 * alice", "by a schedule (nightly)". `title` names an event the way the catalog does.
 */
export function startedByText(
  run: { started_by: { kind: string; name: string; trigger?: string }; author?: string },
  title: (event: string) => string = (event) => event,
): string {
  const { kind, name, trigger } = run.started_by;
  const from = run.author ? ` from ${run.author}` : '';
  const which = trigger || name ? ` (${trigger || name})` : '';
  switch (kind) {
    case 'manual':
      return run.author ? `by hand by ${run.author}` : 'by hand';
    case 'backfill':
      return run.author ? `by a backfill by ${run.author}` : 'by a backfill';
    case 'command':
      return `by the command /oak ${name}${from}`;
    case 'event':
      return name ? `by the event ${title(name)}${from}` : `by an event${from}`;
    case 'webhook':
      return `by a webhook${which}`;
    case 'schedule':
      return `by a schedule${which}`;
    case 'workflow':
      // The name is only the internal event. The run's page links the workflow.
      return 'by another workflow';
    default:
      return `by ${kind}${which}`;
  }
}
