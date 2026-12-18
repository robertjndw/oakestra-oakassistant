import type { PresetOption } from '@oakestra/ui/form';
import { z } from 'zod';

import type { Settings } from '../../api';
import { formatSeconds, goDuration, type Kit, parseGoDuration } from '../../lib';

/**
 * How a stored setting is edited. The backend keeps every value as text; durations are Go
 * durations ("1m0s"), edited here as seconds or minutes, and the token budget is empty for
 * "work it out yourself".
 */
export type Kind = 'count' | 'seconds' | 'minutes' | 'budget' | 'text' | 'json';

export interface Spec {
  label: string;
  help: string;
  kind: Kind;
  unit?: string;
  min?: number;
  max?: number;
  /** The backend's default (internal/store/settings.go), in the unit of the field. */
  def?: number;
  /**
   * The few values people usually pick, as segments with a Custom one for any other. They include
   * the default, which is why these fields offer no "Reset to default": it is one segment away.
   * `def` stays unset when the default is the `null` preset.
   */
  presets?: readonly PresetOption[];
  /**
   * For a value where the order of magnitude matters more than the exact number: a slider over
   * these stops only, which include the default (so again no reset button).
   */
  scale?: Scale;
}

interface Scale {
  steps: readonly number[];
  /** The value in the unit of the field as a person reads it: "2 GB", "30 min". */
  format: (value: number) => string;
  /** The label under each stop, when `format` is too long for it. */
  tick?: (value: number) => string;
}

export const megabytes = (mb: number) => (mb >= 1024 && mb % 1024 === 0 ? `${mb / 1024} GB` : `${mb.toLocaleString('en')} MB`);
const runCount = (n: number) => `${n.toLocaleString('en')} ${n === 1 ? 'run' : 'runs'}`;
const minutes = (m: number) => formatSeconds(m * 60);

// Bounds repeat the backend's (internal/api/settings.go); keep them in step.
export const SPECS: Record<string, Spec> = {
  max_concurrent_jobs: {
    label: 'Jobs at the same time',
    help: 'How many job containers may run on Oakestra at once. Raise it if work waits too long, lower it to spare your worker nodes.',
    kind: 'count', unit: 'jobs', min: 1, max: 64, def: 2,
  },
  max_concurrent_jobs_per_repo: {
    label: 'Jobs at the same time per repository',
    help: 'How many of those may belong to one repository, so a busy repository cannot hold every slot.',
    kind: 'count', unit: 'jobs', min: 1, max: 64, def: 2,
  },
  job_memory_mb: {
    label: 'Memory per job',
    help: 'The memory each job container asks Oakestra for. Oakestra only uses it to pick a node with enough free memory.',
    kind: 'count', unit: 'MB', min: 128, def: 2048,
    scale: { steps: [512, 1024, 2048, 4096, 8192, 16384], format: megabytes },
  },
  default_poll_interval: {
    label: 'Default time between checks',
    help: 'How often each repository is asked for news. A repository can set its own.',
    kind: 'seconds', unit: 'seconds', min: 15, def: 60,
    scale: { steps: [15, 30, 60, 120, 300, 900, 3600], format: formatSeconds },
  },
  // The two keys still say jobs; the engine counts runs with them.
  max_auto_runs_per_repo: {
    label: 'Automatic runs at once per repository',
    help: 'How many runs that issues, pull requests and comments started by themselves may be running on one repository at the same time. Runs waiting for something do not count. Further triggers are skipped and the repository shows a warning.',
    kind: 'count', unit: 'runs', min: 1, max: 1000, def: 20,
    scale: { steps: [5, 10, 20, 50, 100, 250], format: runCount, tick: String },
  },
  max_auto_runs_per_author_hour: {
    label: 'Automatic runs per person and hour',
    help: "How many runs one person's issues, pull requests and comments may start by themselves on a repository within an hour.",
    kind: 'count', unit: 'runs', min: 1, max: 1000, def: 10,
  },
  max_auto_runs_per_workflow: {
    label: 'Automatic runs at once per workflow',
    help: 'How many runs started by a webhook or a schedule one workflow may have running at the same time. Further calls are refused or skipped.',
    kind: 'count', unit: 'runs', min: 1, max: 1000, def: 10,
  },
  job_launch_timeout: {
    label: 'Longest a job may take to start',
    help: 'If Oakestra has not started the job container by then, the job fails. This usually means no node has room for it.',
    kind: 'minutes', unit: 'minutes', def: 10,
    scale: { steps: [2, 5, 10, 20, 30, 60, 120], format: minutes },
  },
  job_timeout: {
    label: 'Longest a job may run',
    help: 'A job that takes longer is stopped and counted as failed.',
    kind: 'minutes', unit: 'minutes', def: 30,
    scale: { steps: [10, 15, 30, 60, 120, 240, 480], format: minutes },
  },
  job_token_budget: {
    label: 'Token ceiling',
    help: 'A safety net against a model going in circles. Automatic sizes it from the turns above, so it cannot run out first. Set a value (1,000 to 50,000,000) only for a hard cost limit.',
    kind: 'budget', unit: 'tokens', min: 1000, max: 50_000_000,
    presets: [
      { value: null, label: 'Automatic' },
      { value: 1_000_000, label: '1M' },
      { value: 10_000_000, label: '10M' },
    ],
  },
  runner_image: {
    label: 'Job container image',
    help: 'The container image every job runs in. Only change it to use your own build of the runner.',
    kind: 'text',
  },
  runner_image_overrides: {
    label: 'Images for single repositories',
    help: 'A JSON object from "owner/name" to an image, for repositories whose jobs need extra tools. Every other repository uses the image above.',
    kind: 'json',
  },
};

/**
 * The backend keeps the turns of every step type in this one JSON setting (by runner kit id, under
 * the old name "steps"), only the ones off their default.
 */
export const STEPS_KEY = 'job_max_steps';
export const STEPS_HELP = 'A turn is one round of the model in a job: it reads some files, runs a command or writes its result. A job that runs out of turns fails.';

/** Keys some tab edits with a field of its own; every other stored key lands in the Other section. */
const DESCRIBED = new Set([...Object.keys(SPECS), STEPS_KEY]);

/** What one tab edits. Each tab saves on its own, so its keys are the only ones it can send. */
export interface Scope {
  known: readonly string[];
  steps: boolean;
  other: boolean;
}

const whole = (text: string) => (/^\s*\d+\s*$/.test(text) ? Number(text) : null);

function parseSteps(text: string | undefined): Record<string, unknown> {
  try {
    const parsed: unknown = JSON.parse(text || '{}');
    return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? (parsed as Record<string, unknown>) : {};
  } catch {
    return {};
  }
}

// Compact JSON from the backend is indented for reading; the backend accepts either form back.
function pretty(text: string): string {
  try {
    return JSON.stringify(JSON.parse(text), null, 2);
  } catch {
    return text;
  }
}

type Value = number | string | null;
export interface Values {
  known: Record<string, Value>;
  steps: Record<string, number | null>;
  other: Record<string, string>;
}

function toField(kind: Kind, text: string): Value {
  if (kind === 'count') return whole(text);
  if (kind === 'budget') return text.trim() === '' ? null : whole(text);
  if (kind === 'seconds') return parseGoDuration(text);
  if (kind === 'minutes') {
    const seconds = parseGoDuration(text);
    return seconds === null ? null : seconds / 60;
  }
  return kind === 'json' ? pretty(text) : text;
}

function toText(kind: Kind, value: Value): string {
  if (kind === 'budget') return value === null ? '' : String(value);
  if (kind === 'seconds') return goDuration(Number(value));
  if (kind === 'minutes') return goDuration(Math.round(Number(value) * 60));
  return String(value ?? '');
}

/** The keys of the scope the backend actually has; an older backend may lack some. */
export const storedKnown = (scope: Scope, saved: Settings) => scope.known.filter((key) => key in saved && key in SPECS);

export const otherKeys = (saved: Settings) => Object.keys(saved).filter((key) => !DESCRIBED.has(key)).sort();

export function toValues(saved: Settings, kits: readonly Kit[], scope: Scope): Values {
  const stored = parseSteps(saved[STEPS_KEY]);
  return {
    known: Object.fromEntries(storedKnown(scope, saved).map((key) => [key, toField((SPECS[key] as Spec).kind, saved[key] ?? '')])),
    steps: scope.steps
      ? Object.fromEntries(
          kits.map((f) => {
            const value = stored[f.id];
            return [f.id, typeof value === 'number' ? value : typeof value === 'string' ? whole(value) : f.default_max_steps];
          }),
        )
      : {},
    other: scope.other ? Object.fromEntries(otherKeys(saved).map((key) => [key, saved[key] ?? ''])) : {},
  };
}

const NUMBER = { error: 'Enter a number.' } as const;
// A Custom token ceiling left empty or unreadable is NaN, which z.number() reports with this.
const TOKENS = { error: 'Enter a number of tokens, such as 2M.' } as const;

/** "2,000,000", "2M" or "500k": token counts are long enough that people type the short form. */
export function parseTokens(text: string): number | null {
  const match = /^(\d+(?:\.\d+)?)\s*([km]?)$/i.exec(text.replaceAll(',', '').trim());
  if (!match) return null;
  const scale = { '': 1, k: 1_000, m: 1_000_000 }[(match[2] ?? '').toLowerCase()] ?? 1;
  return Math.round(Number(match[1]) * scale);
}

// "1 job", "15 seconds": units are written in the plural.
const amount = (n: number, unit = '') => `${n.toLocaleString('en')}${unit ? ` ${n === 1 ? unit.replace(/s$/, '') : unit}` : ''}`;

function numberSchema(spec: Pick<Spec, 'kind' | 'min' | 'max' | 'unit'>) {
  let n = z.number(spec.kind === 'budget' ? TOKENS : NUMBER);
  n = spec.kind === 'minutes' ? n.positive('Enter a time above 0.') : n.int('Enter a whole number.');
  if (spec.min !== undefined) n = n.min(spec.min, `At least ${amount(spec.min, spec.unit)}.`);
  if (spec.max !== undefined) n = n.max(spec.max, `At most ${amount(spec.max, spec.unit)}.`);
  return n;
}

const jsonObject = z.string().refine((text) => {
  if (text.trim() === '') return true;
  try {
    const parsed: unknown = JSON.parse(text);
    return typeof parsed === 'object' && parsed !== null && !Array.isArray(parsed);
  } catch {
    return false;
  }
}, 'Enter a JSON object, such as {"acme/app": "ghcr.io/acme/runner:1"}.');

export function schemaFor(saved: Settings, kits: readonly Kit[], scope: Scope) {
  const known = Object.fromEntries(
    storedKnown(scope, saved).map((key) => {
      const spec = SPECS[key] as Spec;
      return [
        key,
        spec.kind === 'text' ? z.string() : spec.kind === 'json' ? jsonObject : spec.kind === 'budget' ? numberSchema(spec).nullable() : numberSchema(spec),
      ];
    }),
  );
  const steps = scope.steps ? Object.fromEntries(kits.map((f) => [f.id, numberSchema({ kind: 'count', min: 5, max: 500, unit: 'turns' })])) : {};
  return z.object({
    known: z.object(known),
    steps: z.object(steps),
    other: z.record(z.string(), z.string()),
  }) as unknown as z.ZodType<Values, Values>;
}

/** Only what differs from what is stored, as the backend's texts; durations compare by length, so "1m" equals "1m0s". */
export function changes(values: Values, saved: Settings, kits: readonly Kit[], scope: Scope): Settings {
  const base = toValues(saved, kits, scope);
  const body: Settings = {};
  for (const [key, value] of Object.entries(values.known)) {
    const spec = SPECS[key];
    if (spec && value !== base.known[key]) body[key] = toText(spec.kind, value);
  }
  for (const [key, value] of Object.entries(values.other)) if (value !== saved[key]) body[key] = value;
  if (scope.steps && kits.some((f) => values.steps[f.id] !== base.steps[f.id])) {
    // Kits at their default leave the map; ones this page does not know stay as stored.
    const map = parseSteps(saved[STEPS_KEY]);
    for (const f of kits) {
      if (values.steps[f.id] === f.default_max_steps) delete map[f.id];
      else map[f.id] = values.steps[f.id];
    }
    body[STEPS_KEY] = JSON.stringify(map);
  }
  return body;
}
