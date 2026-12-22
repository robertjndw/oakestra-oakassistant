import { Input, OptionSelect } from '@oakestra/ui';
import { useState } from 'react';

import { DEFAULT_CRON } from '../catalog';
import { FieldRow } from './controls';

const DAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];

type Preset = 'hourly' | 'daily' | 'weekly' | 'monthly' | 'custom';

interface Parts {
  preset: Preset;
  minute: number;
  hour: number;
  weekday: number;
  day: number;
}

const num = '(\\d{1,2})';
const HOURLY = new RegExp(`^${num} \\* \\* \\* \\*$`);
const DAILY = new RegExp(`^${num} ${num} \\* \\* \\*$`);
const WEEKLY = new RegExp(`^${num} ${num} \\* \\* ([0-6])$`);
const MONTHLY = new RegExp(`^${num} ${num} ${num} \\* \\*$`);

/** Which preset a cron expression is exactly, with its numbers; anything else is custom and left to the text field. */
export function partsOf(cron: string): Parts {
  const text = cron.trim().replace(/\s+/g, ' ');
  const base: Parts = { preset: 'custom', minute: 0, hour: 6, weekday: 1, day: 1 };
  let m = HOURLY.exec(text);
  if (m) return { ...base, preset: 'hourly', minute: Number(m[1]) };
  m = DAILY.exec(text);
  if (m) return { ...base, preset: 'daily', minute: Number(m[1]), hour: Number(m[2]) };
  m = WEEKLY.exec(text);
  if (m) return { ...base, preset: 'weekly', minute: Number(m[1]), hour: Number(m[2]), weekday: Number(m[3]) };
  m = MONTHLY.exec(text);
  if (m) return { ...base, preset: 'monthly', minute: Number(m[1]), hour: Number(m[2]), day: Number(m[3]) };
  return base;
}

export function cronOf(p: Parts): string {
  switch (p.preset) {
    case 'hourly':
      return `${p.minute} * * * *`;
    case 'daily':
      return `${p.minute} ${p.hour} * * *`;
    case 'weekly':
      return `${p.minute} ${p.hour} * * ${p.weekday}`;
    case 'monthly':
      return `${p.minute} ${p.hour} ${p.day} * *`;
    default:
      return DEFAULT_CRON;
  }
}

const two = (n: number) => String(n).padStart(2, '0');

/** The preset in words, or undefined for a custom expression, which only the server can judge. */
export function readingOf(cron: string, timezone: string): string | undefined {
  const p = partsOf(cron);
  const zone = timezone === '' ? 'UTC' : timezone;
  const at = `${two(p.hour)}:${two(p.minute)} (${zone})`;
  switch (p.preset) {
    case 'hourly':
      return `Every hour, at ${p.minute === 0 ? 'the full hour' : `${p.minute} minutes past`} (${zone}).`;
    case 'daily':
      return `Every day at ${at}.`;
    case 'weekly':
      return `Every ${DAYS[p.weekday]} at ${at}.`;
    case 'monthly':
      return `On day ${p.day} of every month at ${at}.`;
    default:
      return undefined;
  }
}

const PRESETS: { value: Preset; label: string }[] = [
  { value: 'hourly', label: 'Every hour' },
  { value: 'daily', label: 'Every day' },
  { value: 'weekly', label: 'Every week' },
  { value: 'monthly', label: 'Every month' },
  { value: 'custom', label: 'Custom (cron)' },
];

const clamp = (n: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, Number.isFinite(n) ? Math.trunc(n) : lo));

/** The two inputs of schedule.due: a cron expression, with presets for the usual ones, and the time zone it is read in. */
export function ScheduleForm({
  cron,
  timezone,
  readOnly,
  cronError,
  timezoneError,
  onCron,
  onTimezone,
}: {
  cron: string;
  timezone: string;
  readOnly: boolean;
  cronError?: string;
  timezoneError?: string;
  onCron: (next: string) => void;
  onTimezone: (next: string) => void;
}) {
  // Choosing Custom keeps the expression, which may still read as a preset; so the choice is held here, or the
  // select would jump straight back to that preset.
  const [custom, setCustom] = useState(false);
  const read = partsOf(cron);
  const parts: Parts = custom ? { ...read, preset: 'custom' } : read;
  const reading = readingOf(cron, timezone);
  const set = (change: Partial<Parts>) => onCron(cronOf({ ...parts, ...change }));
  return (
    <div className="oas:flex oas:flex-col oas:gap-4">
      <FieldRow label="Repeats" htmlFor="schedule-preset" error={parts.preset === 'custom' ? undefined : cronError}>
        <OptionSelect
          id="schedule-preset"
          disabled={readOnly}
          value={parts.preset}
          options={PRESETS}
          onValueChange={(v) => {
            setCustom(v === 'custom');
            if (v !== 'custom') onCron(cronOf({ ...read, preset: v as Preset }));
          }}
        />
      </FieldRow>
      {parts.preset === 'weekly' ? (
        <FieldRow label="On" htmlFor="schedule-weekday">
          <OptionSelect id="schedule-weekday" disabled={readOnly} value={String(parts.weekday)} options={DAYS.map((d, i) => ({ value: String(i), label: d }))} onValueChange={(v) => set({ weekday: Number(v) })} />
        </FieldRow>
      ) : null}
      {parts.preset === 'monthly' ? (
        <FieldRow label="On day of the month" htmlFor="schedule-day" description="Months that lack the day are skipped.">
          <Input id="schedule-day" type="number" min={1} max={31} value={parts.day} readOnly={readOnly} onChange={(e) => set({ day: clamp(Number(e.target.value), 1, 31) })} />
        </FieldRow>
      ) : null}
      {parts.preset === 'daily' || parts.preset === 'weekly' || parts.preset === 'monthly' ? (
        <FieldRow label="At" htmlFor="schedule-time">
          <Input
            id="schedule-time"
            type="time"
            value={`${two(parts.hour)}:${two(parts.minute)}`}
            readOnly={readOnly}
            onChange={(e) => {
              const [h, m] = e.target.value.split(':').map(Number);
              if (h !== undefined && m !== undefined && !Number.isNaN(h) && !Number.isNaN(m)) set({ hour: h, minute: m });
            }}
          />
        </FieldRow>
      ) : null}
      {parts.preset === 'hourly' ? (
        <FieldRow label="Minutes past the hour" htmlFor="schedule-minute">
          <Input id="schedule-minute" type="number" min={0} max={59} value={parts.minute} readOnly={readOnly} onChange={(e) => set({ minute: clamp(Number(e.target.value), 0, 59) })} />
        </FieldRow>
      ) : null}
      {parts.preset === 'custom' ? (
        <FieldRow
          label="Cron expression"
          htmlFor="schedule-cron"
          description='Five fields: minute, hour, day of month, month and day of week, such as "0 6 * * 1" for Mondays at 6:00. A schedule may not fire more often than every 5 minutes.'
          error={cronError}
        >
          <Input id="schedule-cron" className="oas:font-mono" value={cron} readOnly={readOnly} onChange={(e) => onCron(e.target.value)} spellCheck={false} />
        </FieldRow>
      ) : null}
      <FieldRow label="Time zone" htmlFor="schedule-timezone" description="Such as Europe/Berlin; daylight saving is followed. Empty means UTC." error={timezoneError}>
        <Input id="schedule-timezone" value={timezone} placeholder="UTC" readOnly={readOnly} onChange={(e) => onTimezone(e.target.value)} />
      </FieldRow>
      {reading ? (
        <p className="oas:text-sm" aria-live="polite">
          {reading}
        </p>
      ) : null}
    </div>
  );
}
