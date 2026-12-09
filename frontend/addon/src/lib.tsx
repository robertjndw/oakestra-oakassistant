import { formatDateTime, formatRelativeTime, StatusBadge, type StatusTone } from '@oakestra/ui';

import { BackendError, type JobState, type Mode } from './api';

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

/**
 * Validation answers read "field: message" (and the field may be nested, `features.pr_review`).
 * The part before the colon is the form field the text is about; returns undefined for any other
 * error so those stay with the form as a whole.
 */
export function fieldOf(error: unknown): { field: string; message: string } | undefined {
  if (!(error instanceof BackendError) || error.status !== 422) return undefined;
  const match = /^([a-z][a-z0-9_.]*): (.+)$/s.exec(error.message);
  return match ? { field: match[1] as string, message: match[2] as string } : undefined;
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

export function readFileText(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result ?? ''));
    reader.onerror = () => reject(new Error('The file could not be read.'));
    reader.readAsText(file);
  });
}

/** Links come from the forge; only web addresses are used as a link target. */
export const safeHref = (url: string | undefined): string | undefined =>
  url && /^https?:\/\//i.test(url) ? url : undefined;
