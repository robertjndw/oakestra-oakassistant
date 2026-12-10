import { cn } from '@oakestra/ui';

import { formatPercent } from '../lib';

export interface Bar {
  label: string;
  /** 0 to 1. */
  value: number;
  /** Greyed, for an answer that was not used. */
  muted?: boolean;
  /** Replaces the percentage, such as "Left out (61%, below 70%)". */
  note?: string;
}

/** Small horizontal bars, one per answer, widest first as given. The text carries the number, the bar is only a picture of it. */
export function ProbabilityBars({ bars, label, className }: { bars: Bar[]; label: string; className?: string }) {
  if (bars.length === 0) return null;
  return (
    <ul className={cn('oas:space-y-1.5', className)} aria-label={label}>
      {bars.map((bar) => (
        <li key={bar.label} className={cn('oas:grid oas:grid-cols-[minmax(0,10rem)_1fr_auto] oas:items-center oas:gap-3 oas:text-sm', bar.muted && 'oas:text-muted-foreground')}>
          <span className="oas:truncate" title={bar.label}>
            {bar.label}
          </span>
          <span className="oas:h-1.5 oas:overflow-hidden oas:rounded-full oas:bg-muted" aria-hidden>
            <span
              className={cn('oas:block oas:h-full oas:rounded-full', bar.muted ? 'oas:bg-muted-foreground/40' : 'oas:bg-primary')}
              style={{ width: `${Math.round(Math.min(1, Math.max(0, bar.value)) * 100)}%` }}
            />
          </span>
          <span className="oas:text-xs oas:tabular-nums">{bar.note ?? formatPercent(bar.value)}</span>
        </li>
      ))}
    </ul>
  );
}

/** Highest first, so the answer that decided is on top. */
export const byProbability = (entries: Record<string, number> | undefined): [string, number][] =>
  Object.entries(entries ?? {}).sort(([, a], [, b]) => b - a);
