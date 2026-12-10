import { FormSection, Page, QueryState } from '@oakestra/ui';
import { PresetField, type PresetOption, SettingsForm, SliderField, TextField, TextareaField, useSchemaForm } from '@oakestra/ui/form';
import { useMemo } from 'react';
import { useWatch } from 'react-hook-form';
import { z } from 'zod';

import { type Feature, type Settings, useFeatures, useIsAdmin, useSaveSettings, useSettings } from '../api';
import { DefaultNumberField } from '../components/default-field';
import { SetupBanner } from '../components/setup-banner';
import { formatSeconds, goDuration, parseGoDuration } from '../lib';

/**
 * How a stored setting is edited. The backend keeps every value as text; durations are Go
 * durations ("1m0s"), edited here as seconds or minutes, and the token budget is empty for
 * "work it out yourself".
 */
type Kind = 'count' | 'seconds' | 'minutes' | 'budget' | 'text' | 'json';

interface Spec {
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

const megabytes = (mb: number) => (mb >= 1024 && mb % 1024 === 0 ? `${mb / 1024} GB` : `${mb.toLocaleString('en')} MB`);
const jobCount = (n: number) => `${n.toLocaleString('en')} ${n === 1 ? 'job' : 'jobs'}`;
const minutes = (m: number) => formatSeconds(m * 60);

// Bounds repeat the backend's (internal/api/settings.go); keep them in step.
const SPECS: Record<string, Spec> = {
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
  max_auto_jobs_per_repo: {
    label: 'Automatic jobs waiting per repository',
    help: 'How many automatic jobs one repository may have waiting or running. Further triggers are skipped and the repository shows a warning. Comment commands and manual runs do not count.',
    kind: 'count', unit: 'jobs', min: 1, def: 20,
    scale: { steps: [5, 10, 20, 50, 100, 250], format: jobCount, tick: String },
  },
  max_auto_jobs_per_author_hour: {
    label: 'Automatic jobs per person and hour',
    help: "How many automatic jobs one person's issues, pull requests and comments may start on a repository within an hour. Comment commands from people with write access and manual runs are not limited.",
    kind: 'count', unit: 'jobs', min: 1, max: 1000, def: 10,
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
    help: 'A safety net against a model going in circles. Automatic sizes it from the steps above, so it cannot run out first. Set a value (1,000 to 50,000,000) only for a hard cost limit.',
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

/** The backend keeps the steps of every feature in this one JSON setting, only the features off their default. */
const STEPS_KEY = 'job_max_steps';
const STEPS_HELP = 'A step is one turn of the model: it reads some files or writes its result. A job that runs out of steps fails.';

const SECTIONS = [
  { id: 'capacity', title: 'Capacity', description: 'How much of your Oakestra cluster the addon may use at once.', keys: ['max_concurrent_jobs', 'max_concurrent_jobs_per_repo', 'job_memory_mb'] },
  { id: 'triggers', title: 'Polling and automatic jobs', description: 'How often repositories are checked, and how many jobs other people can start.', keys: ['default_poll_interval', 'max_auto_jobs_per_repo', 'max_auto_jobs_per_author_hour'] },
  { id: 'limits', title: 'Limits per job', description: 'A job fails as soon as it hits one of these.', keys: ['job_launch_timeout', 'job_timeout', STEPS_KEY, 'job_token_budget'] },
];
const IMAGE_KEYS = ['runner_image', 'runner_image_overrides'];
const KNOWN = new Set([...SECTIONS.flatMap((s) => s.keys), ...IMAGE_KEYS]);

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
interface Values {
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

function toValues(saved: Settings, features: readonly Feature[]): Values {
  const stored = parseSteps(saved[STEPS_KEY]);
  return {
    known: Object.fromEntries(
      Object.entries(SPECS).filter(([key]) => key in saved).map(([key, spec]) => [key, toField(spec.kind, saved[key] ?? '')]),
    ),
    steps: Object.fromEntries(
      features.map((f) => {
        const value = stored[f.id];
        return [f.id, typeof value === 'number' ? value : typeof value === 'string' ? whole(value) : f.default_max_steps];
      }),
    ),
    other: Object.fromEntries(Object.entries(saved).filter(([key]) => !KNOWN.has(key))),
  };
}

const NUMBER = { error: 'Enter a number.' } as const;
// A Custom token ceiling left empty or unreadable is NaN, which z.number() reports with this.
const TOKENS = { error: 'Enter a number of tokens, such as 2M.' } as const;

/** "2,000,000", "2M" or "500k": token counts are long enough that people type the short form. */
function parseTokens(text: string): number | null {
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

function schemaFor(saved: Settings, features: readonly Feature[]) {
  const known = Object.fromEntries(
    Object.entries(SPECS)
      .filter(([key]) => key in saved)
      .map(([key, spec]) => [
        key,
        spec.kind === 'text' ? z.string() : spec.kind === 'json' ? jsonObject : spec.kind === 'budget' ? numberSchema(spec).nullable() : numberSchema(spec),
      ]),
  );
  const steps = Object.fromEntries(features.map((f) => [f.id, numberSchema({ kind: 'count', min: 5, max: 500, unit: 'steps' })]));
  return z.object({
    known: z.object(known),
    steps: z.object(steps),
    other: z.record(z.string(), z.string()),
  }) as unknown as z.ZodType<Values, Values>;
}

/** Only what differs from what is stored, as the backend's texts; durations compare by length, so "1m" equals "1m0s". */
function changes(values: Values, saved: Settings, features: readonly Feature[]): Settings {
  const base = toValues(saved, features);
  const body: Settings = {};
  for (const [key, value] of Object.entries(values.known)) {
    const spec = SPECS[key];
    if (spec && value !== base.known[key]) body[key] = toText(spec.kind, value);
  }
  for (const [key, value] of Object.entries(values.other)) if (value !== saved[key]) body[key] = value;
  if (features.some((f) => values.steps[f.id] !== base.steps[f.id])) {
    // Features at their default leave the map; ones this page does not know stay as stored.
    const map = parseSteps(saved[STEPS_KEY]);
    for (const f of features) {
      if (values.steps[f.id] === f.default_max_steps) delete map[f.id];
      else map[f.id] = values.steps[f.id];
    }
    body[STEPS_KEY] = JSON.stringify(map);
  }
  return body;
}

function MemoryNote() {
  const [jobs, mb] = useWatch({ name: ['known.max_concurrent_jobs', 'known.job_memory_mb'] }) as [unknown, unknown];
  if (typeof jobs !== 'number' || typeof mb !== 'number' || jobs < 2) return null;
  return <> When all of them run, they ask Oakestra for {megabytes(jobs * mb)} of memory together.</>;
}

function KnownField({ name, spec }: { name: string; spec: Spec }) {
  const path = `known.${name}`;
  if (spec.kind === 'text') return <TextField name={path} label={spec.label} description={spec.help} mono controlWidth="lg" />;
  if (spec.kind === 'json') return <TextareaField name={path} label={spec.label} description={spec.help} mono rows={4} />;
  if (spec.scale) {
    // The stops do not mark the default, so the help names it.
    const { steps, format, tick } = spec.scale;
    const description = spec.def === undefined ? spec.help : `${spec.help} The default is ${format(spec.def)}.`;
    return <SliderField name={path} label={spec.label} description={description} steps={steps} format={format} tick={tick} />;
  }
  if (spec.presets) {
    // Only the token ceiling has presets, and its default, Automatic, is the first of them.
    return (
      <PresetField
        name={path}
        label={spec.label}
        description={spec.help}
        unit={spec.unit}
        presets={spec.presets}
        parse={spec.kind === 'budget' ? parseTokens : undefined}
        format={(n) => n.toLocaleString('en')}
        placeholder={spec.kind === 'budget' ? '2M' : undefined}
      />
    );
  }
  const description = name === 'max_concurrent_jobs' ? <>{spec.help}<MemoryNote /></> : spec.help;
  return <DefaultNumberField name={path} label={spec.label} description={description} unit={spec.unit} def={spec.def} />;
}

const humanize = (key: string) => {
  const text = key.replaceAll('_', ' ');
  return text.charAt(0).toUpperCase() + text.slice(1);
};

function SettingsEditor({ saved, features, admin }: { saved: Settings; features: Feature[]; admin: boolean }) {
  const save = useSaveSettings();
  const values = useMemo(() => toValues(saved, features), [saved, features]);
  const schema = useMemo(() => schemaFor(saved, features), [saved, features]);
  const form = useSchemaForm({
    schema,
    values,
    onSubmit: async (next: Values) => {
      const body = changes(next, saved, features);
      if (Object.keys(body).length > 0) await save.mutateAsync(body);
    },
    // The backend names its keys; the form nests them.
    mapServerField: (path) =>
      path === STEPS_KEY ? (features[0] ? `steps.${features[0].id}` : undefined) : path in SPECS ? `known.${path}` : `other.${path}`,
  });
  const images = IMAGE_KEYS.filter((key) => key in saved);
  const customImage = images.some((key) => (saved[key] ?? '').trim() !== '' && saved[key] !== '{}');
  const other = Object.keys(values.other).sort();

  return (
    <SettingsForm form={form} errorTitle="Could not save the settings" readOnly={!admin} readOnlyNotice="Only an administrator can change the settings.">
      {SECTIONS.map((section) => {
        const keys = section.keys.filter((key) => key in saved);
        if (keys.length === 0) return null;
        return (
          <FormSection key={section.id} id={section.id} title={section.title} description={section.description}>
            {keys.map((key) =>
              key === STEPS_KEY ? (
                features.map((f) => (
                  <DefaultNumberField key={f.id} name={`steps.${f.id}`} label={`Steps for ${f.label.toLowerCase()}`} description={STEPS_HELP} unit="steps" def={f.default_max_steps} />
                ))
              ) : (
                <KnownField key={key} name={key} spec={SPECS[key] as Spec} />
              ),
            )}
          </FormSection>
        );
      })}
      {images.length > 0 ? (
        <FormSection id="image" title="Job container" description="Which container image jobs run in." collapsible summary={customImage ? 'Custom image' : 'Built-in image'}>
          {images.map((key) => <KnownField key={key} name={key} spec={SPECS[key] as Spec} />)}
        </FormSection>
      ) : null}
      {other.length > 0 ? (
        <FormSection id="other" title="Other" description="Settings without a description on this page yet.">
          {other.map((key) => <TextField key={key} name={`other.${key}`} label={humanize(key)} mono />)}
        </FormSection>
      ) : null}
    </SettingsForm>
  );
}

export function SettingsPage() {
  const settings = useSettings();
  const features = useFeatures();
  const admin = useIsAdmin();
  return (
    <Page title="Settings" description="Limits and defaults for the whole addon." width="readable">
      <SetupBanner />
      <QueryState queries={[settings, features]} skeleton="form" errorTitle="Could not load the settings">
        {(saved, list) => <SettingsEditor saved={saved} features={list} admin={admin} />}
      </QueryState>
    </Page>
  );
}
