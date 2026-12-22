import { BanIcon, CircleCheckIcon, CircleDashedIcon, CircleSlashIcon, CircleXIcon, HourglassIcon, LoaderIcon, type LucideIcon } from 'lucide-react';

import type { RunStep } from '../api/types';

/** What a read-only canvas shows about a run: the row of each step in the round being looked at. */
export interface RunOverlay {
  rowOf: (path: string) => RunStep | undefined;
  /** How many rounds the repeat at `path` ran, in the round of its own container being shown. */
  roundsOf: (path: string) => number;
}

interface Mark {
  text: string;
  Icon: LucideIcon;
  className: string;
}

// Each state has its own icon and word, so none of them depends on colour alone.
const MARKS: Record<string, Mark> = {
  pending: { text: 'Not reached', Icon: CircleDashedIcon, className: 'oas:text-muted-foreground' },
  running: { text: 'Running', Icon: LoaderIcon, className: 'oas:text-info' },
  waiting: { text: 'Waiting', Icon: HourglassIcon, className: 'oas:text-warning' },
  done: { text: 'Done', Icon: CircleCheckIcon, className: 'oas:text-success' },
  skipped: { text: 'Skipped', Icon: CircleSlashIcon, className: 'oas:text-muted-foreground' },
  failed: { text: 'Failed', Icon: CircleXIcon, className: 'oas:text-destructive' },
  cancelled: { text: 'Cancelled', Icon: BanIcon, className: 'oas:text-muted-foreground' },
};

export const stateText = (state: string | undefined): string => MARKS[state ?? 'pending']?.text ?? state ?? 'Not reached';

export function StateMark({ state, extra }: { state: string | undefined; extra?: string }) {
  const mark = MARKS[state ?? 'pending'] ?? { text: state ?? 'Not reached', Icon: CircleDashedIcon, className: 'oas:text-muted-foreground' };
  return (
    <span className={`oas:flex oas:shrink-0 oas:items-center oas:gap-1 oas:text-xs oas:font-medium ${mark.className}`}>
      <mark.Icon className="oas:size-3.5" aria-hidden />
      {mark.text}
      {extra ? <span className="oas:font-normal oas:text-muted-foreground"> {extra}</span> : null}
    </span>
  );
}
