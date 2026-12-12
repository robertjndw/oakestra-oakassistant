import { cn, focusRingClassName, formatDateTime, formatRelativeTime, StatusBadge, type StatusTone } from '@oakestra/ui';

import { type Decisions, fieldOf, type Job, type JobState, type Mode, type Preview } from './api';

export { fieldOf };

/**
 * A link inside running text (alerts, field help). It keeps the colour of the text around it,
 * because alerts tint their text, so the underline is what marks it as a link.
 */
export const inlineLinkClassName = cn('oas:rounded-sm oas:font-medium oas:underline oas:underline-offset-2', focusRingClassName);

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

/**
 * "39/80 steps, 706.8K tokens", or with `ceiling` "706.8K/5.8M tokens". Null while nothing is
 * known, so callers pick their own placeholder. Steps stay 0 until the runner delivered a result, and
 * a job that never launched has no limits; each part is left out then rather than shown as "0/80".
 */
export function usageLine(job: Pick<Job, 'llm_usage' | 'limits'>, ceiling = false): string | null {
  const { steps, prompt_tokens, completion_tokens } = job.llm_usage;
  const tokens = prompt_tokens + completion_tokens;
  const parts: string[] = [];
  if (steps > 0) {
    const limit = job.limits?.max_steps;
    parts.push(limit ? `${steps}/${limit} ${limit === 1 ? 'step' : 'steps'}` : `${steps} ${steps === 1 ? 'step' : 'steps'}`);
  }
  if (tokens > 0) {
    const max = job.limits?.token_ceiling;
    parts.push(ceiling && max ? `${formatCount(tokens)}/${formatCount(max)} tokens` : `${formatCount(tokens)} tokens`);
  }
  return parts.length > 0 ? parts.join(', ') : null;
}

export const MODE_LABELS: Record<Mode, string> = {
  off: 'Off',
  suggest: 'Suggest',
  apply: 'Apply',
};

/** One line per mode, in words a maintainer who never read the docs understands. */
export const MODE_HELP: Record<Mode, string> = {
  off: 'Does nothing for this repository.',
  suggest: 'Posts its findings as a comment or review. Changes nothing else.',
  apply: 'Posts its findings and also makes the changes it suggests, such as setting labels or an assignee.',
};

export const JOB_STATE_LABELS: Record<JobState, string> = {
  queued: 'Waiting',
  launching: 'Starting',
  running: 'Running',
  publishing: 'Posting the result',
  done: 'Done',
  failed: 'Failed',
  cancelled: 'Cancelled',
};

const JOB_STATE_TONES: Record<JobState, StatusTone> = {
  queued: 'neutral',
  launching: 'info',
  running: 'info',
  publishing: 'info',
  done: 'success',
  failed: 'destructive',
  cancelled: 'neutral',
};

export function JobStateBadge({ state }: { state: JobState }) {
  const active = state === 'launching' || state === 'running' || state === 'publishing';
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
 * The web address of a forge's settings pages, derived from the API address: GitHub.com's API
 * lives on its own host, Enterprise Server serves it below /api/v3 on the same host.
 */
export function forgeWebUrl(apiBaseUrl: string): string {
  try {
    const url = new URL(apiBaseUrl);
    if (url.hostname === 'api.github.com') return 'https://github.com';
    return `${url.origin}`;
  } catch {
    return 'https://github.com';
  }
}

/** Settings page of the user's GitHub Apps, the closest page to "Install App" without the App's slug. */
export const githubAppsUrl = (apiBaseUrl: string): string => `${forgeWebUrl(apiBaseUrl)}/settings/apps`;

/** GitHub's limit for the name of an App. */
export const MAX_APP_NAME = 34;

/**
 * The App name suggested for an organization, as the backend derives it when none is sent:
 * App names are unique across GitHub, and the organization's own name in front makes one that
 * is most likely free.
 */
export function suggestedAppName(org: string): string {
  const suffix = '-oakassistant';
  const login = org.trim();
  if (!login) return '';
  return `${login.slice(0, MAX_APP_NAME - suffix.length).replace(/-+$/, '')}${suffix}`;
}

/**
 * Leaves the page with a form POST to `url`. GitHub's App registration takes its settings only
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
  return text.charAt(0).toUpperCase() + text.slice(1);
}

/** A decision model often answers in milliseconds, which a seconds format would show as "0.0 s". */
export function decisionTime(ms: number): string {
  if (ms < 1) return 'under 1 ms';
  if (ms < 1000) return `${Math.round(ms)} ms`;
  return `${(ms / 1000).toFixed(1)} s`;
}

export type EventSource = 'server' | 'runner';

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

export const plural = (n: number, one: string, many = `${one}s`): string => `${n} ${n === 1 ? one : many}`;

/** What a job wrote, in one line: "Review, 3 inline comments, posted". */
export function previewSummary(preview: Preview, dryRun: boolean): string {
  const parts = [preview.kind === 'review' ? 'Review' : 'Comment'];
  if (preview.comments?.length) parts.push(plural(preview.comments.length, 'inline comment'));
  if (preview.labels?.length) parts.push(plural(preview.labels.length, 'label'));
  if (preview.assignees?.length) parts.push(plural(preview.assignees.length, 'assignee'));
  if (preview.posted && !dryRun) parts.push('posted');
  else if (preview.already_posted) parts.push('already on GitHub from an earlier run');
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
