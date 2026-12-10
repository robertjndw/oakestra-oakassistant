import {
  Alert,
  AlertDescription,
  Badge,
  Button,
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
  Input,
  PageHeader,
  QueryErrorAlert,
  SectionCard,
  Skeleton,
  Textarea,
  cn,
} from '@oakestra/ui';
import { LoaderCircleIcon, MinusIcon, PencilIcon, PlusIcon, RotateCcwIcon, SlidersHorizontalIcon } from 'lucide-react';
import { useState } from 'react';

import { type Settings, useIsAdmin, useSaveSettings, useSettings } from '../api';
import { BackendErrorAlert } from '../components/backend-error';
import { SetupBanner } from '../components/setup-banner';
import { StepSlider } from '../components/step-slider';
import { fieldOf, formatCount, formatSeconds, goDuration, parseGoDuration } from '../lib';

/**
 * How a numeric setting maps to the slider: the steps to offer, and how the stored text (a whole
 * number, or a Go duration) turns into a number and back.
 */
type Scale = {
  steps: readonly number[];
  parse: (text: string) => number | null;
  text: (value: number) => string;
  /** The value as a person reads it, next to the label. */
  format: (value: number) => string;
  /** The short form under a step. */
  tick: (value: number) => string;
};

type Meta = {
  label: string;
  help: string;
  /** How the input is drawn: a short number, a text as wide as the card, or a JSON block. */
  kind?: 'number' | 'duration' | 'text' | 'json';
  /** Shown inside the exact-value input, after the value. */
  unit?: string;
  placeholder?: string;
  /** The backend's default (internal/store/settings.go), offered as a reset. */
  def?: string;
  /**
   * A slider, for values where the order of magnitude matters more than the exact number and the
   * scale has natural stops (memory sizes, durations, budgets).
   */
  scale?: Scale;
  /**
   * Minus and plus buttons within the backend's bounds, for small counts where every unit
   * matters: a slider's stops would skip values people really use, such as 3 jobs.
   */
  range?: { min: number; max: number };
  /** A hint from the current values, such as how two limits interact. */
  note?: (values: Settings) => string | undefined;
};

type Group = { id: string; title: string; description: string; keys: string[] };

const whole = (text: string) => (/^\s*\d+\s*$/.test(text) ? Number(text) : null);

const count = (steps: readonly number[], one: string, many: string): Scale => ({
  steps,
  parse: whole,
  text: String,
  format: (n) => `${n.toLocaleString('en')} ${n === 1 ? one : many}`,
  tick: formatCount,
});

const megabytes = (mb: number) => (mb >= 1024 && mb % 1024 === 0 ? `${mb / 1024} GB` : `${mb.toLocaleString('en')} MB`);

const memory: Scale = {
  steps: [512, 1024, 2048, 4096, 8192, 16384],
  parse: whole,
  text: String,
  format: megabytes,
  tick: megabytes,
};

const duration = (minutes: readonly number[]): Scale => ({
  steps: minutes.map((m) => Math.round(m * 60)),
  parse: parseGoDuration,
  text: goDuration,
  format: formatSeconds,
  tick: goDuration,
});

/** The number in a setting's text, for number and duration settings; null for anything else. */
const numberOf = (key: string, text: string) => {
  const kind = KNOWN[key]?.kind;
  return kind === 'number' ? whole(text) : kind === 'duration' ? parseGoDuration(text) : null;
};

const valueOf = (values: Settings, key: string) => numberOf(key, values[key] ?? '');

const KNOWN: Record<string, Meta> = {
  max_concurrent_jobs: {
    label: 'Jobs at the same time',
    help: 'How many job containers may run on Oakestra at once. Raise it if work waits too long, lower it to spare your worker nodes.',
    unit: 'jobs',
    kind: 'number',
    def: '2',
    range: { min: 1, max: 64 },
    note: (values) => {
      const jobs = valueOf(values, 'max_concurrent_jobs');
      const mb = valueOf(values, 'job_memory_mb');
      if (jobs === null || mb === null || jobs < 2) return undefined;
      return `When all of them run, they ask Oakestra for ${megabytes(jobs * mb)} of memory together.`;
    },
  },
  max_concurrent_jobs_per_repo: {
    label: 'Jobs at the same time per repository',
    help: 'How many of those may belong to one repository, so a busy repository cannot hold every slot.',
    unit: 'jobs',
    kind: 'number',
    def: '2',
    range: { min: 1, max: 64 },
    note: (values) => {
      const total = valueOf(values, 'max_concurrent_jobs');
      const per = valueOf(values, 'max_concurrent_jobs_per_repo');
      if (total === null || per === null || per < total) return undefined;
      return per === total
        ? 'This equals the limit for all repositories, so one busy repository can hold every slot.'
        : `Only ${total} ${total === 1 ? 'job runs' : 'jobs run'} at once in total, so a repository never gets more than that.`;
    },
  },
  job_memory_mb: {
    label: 'Memory per job',
    help: 'The memory each job container asks Oakestra for. Oakestra only uses it to pick a node with enough free memory. At least 128 MB.',
    unit: 'MB',
    kind: 'number',
    def: '2048',
    scale: memory,
  },
  default_poll_interval: {
    label: 'Default time between checks',
    help: 'How often each repository is asked for news. A repository can set its own. At least 15s.',
    kind: 'duration',
    placeholder: '60s',
    def: '1m0s',
    scale: duration([0.25, 0.5, 1, 2, 5, 15, 60]),
  },
  max_auto_jobs_per_repo: {
    label: 'Automatic jobs waiting per repository',
    help: 'How many automatic jobs one repository may have waiting or running. Further triggers are skipped and the repository shows a warning, so a flood of issues or pull requests cannot queue work forever. Comment commands and manual runs do not count.',
    unit: 'jobs',
    kind: 'number',
    def: '20',
    scale: count([5, 10, 20, 50, 100, 250], 'job', 'jobs'),
  },
  max_auto_jobs_per_author_hour: {
    label: 'Automatic jobs per person and hour',
    help: "How many automatic jobs one person's issues, pull requests and comments may start on a repository within an hour. Comment commands from people with write access and manual runs are not limited.",
    unit: 'jobs',
    kind: 'number',
    def: '10',
    range: { min: 1, max: 1000 },
  },
  job_launch_timeout: {
    label: 'Longest a job may take to start',
    help: 'If Oakestra has not started the job container by then, the job fails. This usually means no node has room for it.',
    kind: 'duration',
    placeholder: '10m',
    def: '10m',
    scale: duration([2, 5, 10, 20, 30, 60, 120]),
  },
  job_timeout: {
    label: 'Longest a job may run',
    help: 'A job that takes longer is stopped and counted as failed.',
    kind: 'duration',
    placeholder: '30m',
    def: '30m',
    scale: duration([10, 15, 30, 60, 120, 240, 480]),
  },
  job_token_budget: {
    label: 'Tokens per job',
    help: 'The most tokens (pieces of text) one job may use. The job stops when it is used up, so a confused model cannot run up costs.',
    unit: 'tokens',
    kind: 'number',
    def: '400000',
    scale: count([100_000, 200_000, 400_000, 1_000_000, 2_000_000, 5_000_000, 10_000_000], 'token', 'tokens'),
  },
  job_request_budget: {
    label: 'Model requests per job',
    help: 'The most calls one job may make to the language model, no matter how small.',
    unit: 'requests',
    kind: 'number',
    def: '80',
    scale: count([20, 40, 80, 150, 300, 500, 1000], 'request', 'requests'),
  },
  runner_image: {
    label: 'Job container image',
    help: 'The container image every job runs in. Only change it to use your own build of the runner.',
    kind: 'text',
    placeholder: 'ghcr.io/org/runner:1.0',
  },
  runner_image_overrides: {
    label: 'Images for single repositories',
    help: 'A JSON object from "owner/name" to an image, for repositories whose jobs need extra tools. Every other repository uses the image above.',
    kind: 'json',
    placeholder: '{"acme/app": "ghcr.io/acme/runner:1"}',
  },
};

const GROUPS: Group[] = [
  {
    id: 'capacity',
    title: 'Capacity',
    description: 'How much of your Oakestra cluster the addon may use at once.',
    keys: ['max_concurrent_jobs', 'max_concurrent_jobs_per_repo', 'job_memory_mb'],
  },
  {
    id: 'triggers',
    title: 'Polling and automatic jobs',
    description: 'How often repositories are checked, and how many jobs other people can start by opening issues and pull requests.',
    keys: ['default_poll_interval', 'max_auto_jobs_per_repo', 'max_auto_jobs_per_author_hour'],
  },
  {
    id: 'limits',
    title: 'Limits per job',
    description: 'A job stops as soon as it hits one of these.',
    keys: ['job_launch_timeout', 'job_timeout', 'job_token_budget', 'job_request_budget'],
  },
  {
    id: 'image',
    title: 'Job container',
    description: 'Which container image jobs run in.',
    keys: ['runner_image', 'runner_image_overrides'],
  },
];

const humanize = (key: string) => {
  const text = key.replaceAll('_', ' ');
  return text.charAt(0).toUpperCase() + text.slice(1);
};

// The backend sends the overrides as compact JSON; indented, a list of repositories stays
// readable. The backend accepts either form, so the indented text can go back as it is.
const pretty = (key: string, value: string) => {
  if (KNOWN[key]?.kind !== 'json') return value;
  try {
    return JSON.stringify(JSON.parse(value), null, 2);
  } catch {
    return value;
  }
};

/**
 * Whether two texts of a setting mean the same. The backend stores durations as typed and
 * answers the default as Go prints it ("1m0s"), so the slider's "1m" must not count as a change.
 */
function same(key: string, a: string, b: string): boolean {
  if (a === b) return true;
  const x = numberOf(key, a);
  return x !== null && x === numberOf(key, b);
}

/**
 * The groups to draw for the keys the backend sent. Keys this UI has never heard of land in a last
 * group, so a new backend setting is editable without a UI release.
 */
function groupsOf(values: Settings): Group[] {
  const groups = GROUPS.map((g) => ({ ...g, keys: g.keys.filter((k) => k in values) })).filter((g) => g.keys.length > 0);
  const known = new Set(GROUPS.flatMap((g) => g.keys));
  const rest = Object.keys(values)
    .filter((k) => !known.has(k))
    .sort();
  if (rest.length > 0) {
    groups.push({ id: 'other', title: 'Other', description: 'Settings without a description on this page yet.', keys: rest });
  }
  return groups;
}

/** The step closest to `value` by ratio, since the steps grow roughly geometrically. */
function nearest(steps: readonly number[], value: number): number {
  return steps.reduce((best, s) => (Math.abs(Math.log(s / value)) < Math.abs(Math.log(best / value)) ? s : best));
}

function ExactInput({
  id,
  label,
  meta,
  value,
  error,
  autoFocus,
  onChange,
}: {
  id: string;
  label: string;
  meta?: Meta;
  value: string;
  error?: string;
  autoFocus?: boolean;
  onChange: (value: string) => void;
}) {
  const kind = meta?.kind ?? 'text';
  const common = {
    id,
    value,
    autoFocus,
    autoComplete: 'off',
    spellCheck: false,
    placeholder: meta?.placeholder,
    'aria-invalid': !!error,
    'aria-describedby': `${id}-help`,
  } as const;
  if (meta?.range) {
    const { min, max } = meta.range;
    const n = whole(value);
    const set = (next: number) => onChange(String(Math.min(max, Math.max(min, next))));
    return (
      <div className="oas:flex oas:items-center oas:gap-2">
        <Button type="button" variant="outline" size="icon-sm" aria-label={`One less: ${label}`} disabled={n !== null && n <= min} onClick={() => set((n ?? min + 1) - 1)}>
          <MinusIcon aria-hidden />
        </Button>
        <Input
          {...common}
          inputMode="numeric"
          className="oas:w-20 oas:text-center oas:tabular-nums"
          onKeyDown={(e) => {
            if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return;
            e.preventDefault();
            set((n ?? min) + (e.key === 'ArrowUp' ? 1 : -1));
          }}
          onChange={(e) => onChange(e.target.value)}
        />
        <Button type="button" variant="outline" size="icon-sm" aria-label={`One more: ${label}`} disabled={n !== null && n >= max} onClick={() => set((n ?? min - 1) + 1)}>
          <PlusIcon aria-hidden />
        </Button>
        {meta.unit ? <span className="oas:text-sm oas:text-muted-foreground">{meta.unit}</span> : null}
      </div>
    );
  }
  if (kind === 'json') {
    return <Textarea {...common} rows={Math.min(10, Math.max(3, value.split('\n').length))} className="oas:font-mono oas:text-xs" onChange={(e) => onChange(e.target.value)} />;
  }
  return (
    <div className={cn('oas:relative', (kind === 'number' || kind === 'duration') && 'oas:sm:max-w-56')}>
      <Input
        {...common}
        inputMode={kind === 'number' ? 'numeric' : undefined}
        className={cn(kind !== 'text' && 'oas:tabular-nums', kind === 'text' && 'oas:font-mono oas:text-xs', meta?.unit && 'oas:pr-20')}
        onChange={(e) => onChange(e.target.value)}
      />
      {meta?.unit ? (
        <span aria-hidden className="oas:pointer-events-none oas:absolute oas:inset-y-0 oas:right-3 oas:flex oas:items-center oas:text-xs oas:text-muted-foreground">
          {meta.unit}
        </span>
      ) : null}
    </div>
  );
}

function SettingRow({
  name,
  meta,
  label,
  value,
  values,
  changed,
  error,
  onChange,
}: {
  name: string;
  meta?: Meta;
  label: string;
  value: string;
  /** Every setting with the unsaved edits applied, for notes that compare two of them. */
  values: Settings;
  changed: boolean;
  error?: string;
  onChange: (value: string) => void;
}) {
  const id = `setting-${name}`;
  const scale = meta?.scale;
  const parsed = scale?.parse(value) ?? null;
  const onStep = parsed !== null && !!scale?.steps.includes(parsed);
  // Set only when the person asks for the input, which is when it should take the focus. A value
  // between steps (or not a value at all) shows the input whatever this says.
  const [typing, setTyping] = useState(false);
  const slider = scale && !typing && onStep ? { scale, value: parsed } : null;
  const isDefault = meta?.def === undefined || same(name, value, meta.def);
  const note = meta?.note?.(values);

  const snapToStep = () => {
    if (!scale) return;
    const fallback = (meta?.def !== undefined ? scale.parse(meta.def) : null) ?? scale.steps[0] ?? 0;
    const next = parsed !== null && parsed > 0 ? nearest(scale.steps, parsed) : fallback;
    if (!onStep) onChange(scale.text(next));
    setTyping(false);
  };

  return (
    <Field data-invalid={!!error} className="oas:gap-2 oas:py-5 oas:first:pt-0 oas:last:pb-0">
      <div className="oas:flex oas:items-baseline oas:justify-between oas:gap-4">
        <div className="oas:flex oas:items-center oas:gap-2">
          <FieldLabel htmlFor={slider ? undefined : id}>{label}</FieldLabel>
          {changed ? (
            <Badge variant="secondary" className="oas:text-[10px]">
              Unsaved
            </Badge>
          ) : null}
        </div>
        {scale && parsed !== null ? (
          <output htmlFor={id} className="oas:shrink-0 oas:text-sm oas:font-semibold oas:tabular-nums">
            {scale.format(parsed)}
          </output>
        ) : null}
      </div>
      <FieldDescription id={`${id}-help`}>{meta?.help ?? `The setting "${label}".`}</FieldDescription>
      {slider ? (
        <StepSlider
          label={label}
          steps={slider.scale.steps}
          value={slider.value}
          onChange={(n) => onChange(slider.scale.text(n))}
          format={slider.scale.format}
          tick={slider.scale.tick}
        />
      ) : (
        <ExactInput id={id} label={label} meta={meta} value={value} error={error} autoFocus={typing} onChange={onChange} />
      )}
      <FieldError>{error}</FieldError>
      {note ? <p className="oas:text-xs oas:text-muted-foreground">{note}</p> : null}
      {scale || !isDefault ? (
        <div className="oas:-ml-2 oas:flex oas:flex-wrap oas:gap-1">
          {scale ? (
            !slider ? (
              <Button type="button" variant="ghost" size="xs" onClick={snapToStep} aria-label={`Pick a step: ${label}`}>
                <SlidersHorizontalIcon aria-hidden />
                Pick a step
              </Button>
            ) : (
              <Button type="button" variant="ghost" size="xs" onClick={() => setTyping(true)} aria-label={`Exact value: ${label}`}>
                <PencilIcon aria-hidden />
                Exact value
              </Button>
            )
          ) : null}
          {!isDefault && meta?.def !== undefined ? (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              onClick={() => onChange(meta.def ?? '')}
              aria-label={`Reset to default: ${label}`}
            >
              <RotateCcwIcon aria-hidden />
              Reset to default ({shown(name, meta.def)})
            </Button>
          ) : null}
        </div>
      ) : null}
    </Field>
  );
}

function SettingsForm({ values }: { values: Settings }) {
  const save = useSaveSettings();
  const [draft, setDraft] = useState<Settings>({});
  const failed = fieldOf(save.error);
  const groups = groupsOf(values);
  const keys = groups.flatMap((g) => g.keys);
  const base = (key: string) => pretty(key, values[key] ?? '');
  const changed = Object.fromEntries(Object.entries(draft).filter(([k, v]) => !same(k, v, base(k))));
  const count = Object.keys(changed).length;
  const current = { ...values, ...draft };

  return (
    <form
      noValidate
      className="oas:max-w-3xl oas:space-y-6"
      onSubmit={(e) => {
        e.preventDefault();
        if (count > 0) save.mutate(changed, { onSuccess: () => setDraft({}) });
      }}
    >
      <BackendErrorAlert title="Could not save the settings" error={failed && keys.includes(failed.field) ? undefined : save.error} />
      {groups.map((group) => (
        <SectionCard key={group.id} title={group.title} description={group.description}>
          <div className="oas:divide-y">
            {group.keys.map((key) => (
              <SettingRow
                key={key}
                name={key}
                meta={KNOWN[key]}
                label={KNOWN[key]?.label ?? humanize(key)}
                value={draft[key] ?? base(key)}
                values={current}
                changed={key in changed}
                error={failed?.field === key ? failed.message : undefined}
                onChange={(v) => setDraft((d) => ({ ...d, [key]: v }))}
              />
            ))}
          </div>
        </SectionCard>
      ))}
      <div className="oas:sticky oas:bottom-0 oas:z-10 oas:-mx-1 oas:flex oas:items-center oas:justify-end oas:gap-3 oas:border-t oas:bg-background/95 oas:px-1 oas:py-3 oas:backdrop-blur">
        <p className="oas:mr-auto oas:text-sm oas:text-muted-foreground" aria-live="polite">
          {count === 0 ? 'No unsaved changes' : count === 1 ? '1 unsaved change' : `${count} unsaved changes`}
        </p>
        <Button type="button" variant="ghost" disabled={count === 0 || save.isPending} onClick={() => setDraft({})}>
          Discard
        </Button>
        <Button type="submit" disabled={count === 0 || save.isPending}>
          {save.isPending ? <LoaderCircleIcon className="oas:animate-spin" aria-hidden /> : null}
          {save.isPending ? 'Saving...' : 'Save settings'}
        </Button>
      </div>
    </form>
  );
}

/** The value as the form's readout shows it, or the stored text when it is not a number. */
function shown(key: string, text: string): string {
  const meta = KNOWN[key];
  const n = meta?.scale?.parse(text);
  if (meta?.scale && n !== null && n !== undefined) return meta.scale.format(n);
  return meta?.unit ? `${text} ${meta.unit}` : text;
}

function SettingsView({ values }: { values: Settings }) {
  return (
    <div className="oas:max-w-3xl oas:space-y-6">
      {groupsOf(values).map((group) => (
        <SectionCard key={group.id} title={group.title} description={group.description}>
          <dl className="oas:divide-y oas:text-sm">
            {group.keys.map((key) => {
              const meta = KNOWN[key];
              return (
                <div key={key} className="oas:grid oas:gap-1 oas:py-3 oas:first:pt-0 oas:last:pb-0 oas:sm:grid-cols-[minmax(0,1fr)_auto] oas:sm:gap-6">
                  <dt className="oas:font-medium">{meta?.label ?? humanize(key)}</dt>
                  <dd className={cn('oas:min-w-0 oas:text-muted-foreground oas:tabular-nums oas:sm:text-right', (meta?.kind === 'text' || meta?.kind === 'json') && 'oas:font-mono oas:text-xs oas:break-all')}>
                    {shown(key, values[key] ?? '')}
                  </dd>
                </div>
              );
            })}
          </dl>
        </SectionCard>
      ))}
    </div>
  );
}

export function SettingsPage() {
  const query = useSettings();
  const admin = useIsAdmin();
  return (
    <div className="oas:space-y-6">
      <PageHeader title="Settings" description="Limits and defaults for the whole addon." />
      <SetupBanner />
      {!admin ? (
        <Alert variant="info">
          <AlertDescription>Only an administrator can change the settings.</AlertDescription>
        </Alert>
      ) : null}
      {query.isError ? (
        <QueryErrorAlert title="Could not load the settings" error={query.error} onRetry={() => void query.refetch()} />
      ) : !query.data ? (
        <div className="oas:max-w-3xl oas:space-y-6">
          <Skeleton className="oas:h-48 oas:w-full" />
          <Skeleton className="oas:h-48 oas:w-full" />
        </div>
      ) : admin ? (
        <SettingsForm values={query.data} />
      ) : (
        <SettingsView values={query.data} />
      )}
    </div>
  );
}
