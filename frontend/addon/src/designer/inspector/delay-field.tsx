import { Button, Input, OptionSelect } from '@oakestra/ui';

import { FieldRow } from './controls';

const UNITS = [
  { value: 'm', label: 'minutes' },
  { value: 'h', label: 'hours' },
  { value: 'd', label: 'days' },
];

const MINUTES: Record<string, number> = { m: 1, h: 60, d: 24 * 60 };

/** The server's bounds for a delay, the same as a wait's timeout: 1m to 365d. */
const MIN_MINUTES = 1;
const MAX_MINUTES = 365 * 24 * 60;

const DURATION = /^(\d+)([mhd])$/;

/** A delay as a number and a unit, or undefined for anything the two controls cannot show (a settings template). */
export function parseDelay(value: string): { amount: number; unit: string } | undefined {
  const m = DURATION.exec(value);
  return m ? { amount: Number(m[1]), unit: m[2]! } : undefined;
}

/** Why the server would refuse the delay, judged here only where the value is a plain duration. */
export function delayProblem(value: string): string | undefined {
  if (value.trim() === '') return 'Give the delay a duration such as 2h.';
  const parsed = parseDelay(value);
  if (!parsed) return undefined;
  const minutes = parsed.amount * MINUTES[parsed.unit]!;
  return minutes < MIN_MINUTES || minutes > MAX_MINUTES ? 'A delay must lie between 1 minute and 365 days.' : undefined;
}

/**
 * How long a delay pauses the run. A plain duration is a number and a unit; a value built from settings
 * (`{{ settings.hours }}h`) is kept as text, since the controls cannot show it and must not rewrite it.
 */
export function DelayField({ value, readOnly, problem, onChange }: { value: string; readOnly: boolean; problem?: string; onChange: (next: string) => void }) {
  const parsed = parseDelay(value);
  const error = delayProblem(value) ?? problem;
  const description = 'The run pauses this long, then goes on with the next step. From 1 minute to 365 days.';
  if (!parsed && value.trim() !== '') {
    return (
      <FieldRow
        label="Pause for"
        htmlFor="delay-text"
        description={`${description} Written as a number and m, h or d, or with a setting such as {{ settings.hours }}h.`}
        error={error}
        action={
          readOnly || value.includes('{{') ? null : (
            <Button type="button" variant="ghost" size="sm" onClick={() => onChange('1h')}>
              Reset to 1 hour
            </Button>
          )
        }
      >
        <Input id="delay-text" value={value} readOnly={readOnly} onChange={(e) => onChange(e.target.value)} autoComplete="off" />
      </FieldRow>
    );
  }
  const amount = parsed?.amount;
  const unit = parsed?.unit ?? 'h';
  return (
    <FieldRow label="Pause for" htmlFor="delay-amount" description={description} error={error}>
      <div className="oas:flex oas:gap-1.5">
        <Input
          id="delay-amount"
          type="number"
          min={1}
          step={1}
          inputMode="numeric"
          className="oas:w-28"
          value={amount ?? ''}
          readOnly={readOnly}
          aria-invalid={error ? true : undefined}
          onChange={(e) => {
            const n = e.target.value === '' ? undefined : Math.trunc(Number(e.target.value));
            // An emptied number leaves an empty delay, which the field reports, rather than a made-up one.
            onChange(n === undefined || !Number.isFinite(n) || n < 0 ? '' : `${n}${unit}`);
          }}
        />
        <OptionSelect aria-label="Unit" disabled={readOnly} value={unit} options={UNITS} onValueChange={(u) => onChange(`${amount ?? 1}${u}`)} />
      </div>
    </FieldRow>
  );
}
