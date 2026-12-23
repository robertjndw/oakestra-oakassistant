import type { Run, RunDetail, RunStep } from '../api/types';
import type { Samples } from './data';

/** The run whose values the designer shows next to the fields: the newest that finished well and has rows of its own. */
export function newestDoneRun(runs: readonly Run[] | undefined): Run | undefined {
  return newest((runs ?? []).filter((r) => r.state === 'done'));
}

const newest = (runs: readonly Run[]): Run | undefined => runs.reduce<Run | undefined>((best, r) => (!best || (r.ended_at ?? r.updated_at) > (best.ended_at ?? best.updated_at) ? r : best), undefined);

/**
 * The run whose values the designer shows next to the fields: the newest that finished well, else the newest
 * that failed, which still holds the event that started it.
 */
export function sampleRun(runs: readonly Run[] | undefined): Run | undefined {
  return newestDoneRun(runs) ?? newest((runs ?? []).filter((r) => r.state === 'failed'));
}

/** Orders `2.10` after `2.9`: an iteration is dot-separated round numbers, outermost first. */
function compareIterations(a: string | undefined, b: string | undefined): number {
  const pa = (a ?? '').split('.').filter(Boolean).map(Number);
  const pb = (b ?? '').split('.').filter(Boolean).map(Number);
  for (let i = 0; i < Math.max(pa.length, pb.length); i++) {
    const d = (pa[i] ?? -1) - (pb[i] ?? -1);
    if (d !== 0) return d;
  }
  return 0;
}

const defaultLabel = (ms: number): string => `run of ${new Date(ms).toLocaleString(undefined, { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })}`;

/**
 * What a finished run held, by the paths templates read: every main step's outputs, state, outcome
 * and the event it took under `steps.<id>`, the run's item, and the event that started it, which only
 * admins get. A repeat's later rounds overwrite earlier ones, as `steps.<id>` reads the last round after
 * the repeat; rows never reached add nothing.
 */
export function samplesOfRun(run: RunDetail, label: (ms: number) => string = defaultLabel): Samples {
  const values: Record<string, unknown> = {};
  if (run.item) {
    values['item.number'] = run.item.number;
    values['item.title'] = run.item.title;
    values['item.url'] = run.item.url;
  }
  if (run.trigger_event) values['event.name'] = run.trigger_event;
  for (const [name, value] of Object.entries(run.event?.data ?? {})) values[`event.${name}`] = value;
  return { label: label(run.ended_at ?? run.updated_at), values: { ...values, ...stepValues(run.steps) } };
}

/** The values the rows of a run gave, under `steps.<id>`. */
export function stepValues(steps: readonly RunStep[]): Record<string, unknown> {
  const values: Record<string, unknown> = {};
  const rows = steps.filter((s) => s.step_id && !s.path.startsWith('finally') && s.state !== 'pending').sort((a, b) => compareIterations(a.iteration, b.iteration));
  for (const row of rows) {
    const base = `steps.${row.step_id}`;
    for (const [name, value] of Object.entries(row.outputs ?? {})) values[`${base}.${name}`] = value;
    values[`${base}.state`] = row.state;
    if (row.outcome) values[`${base}.outcome`] = row.outcome;
    if (row.event) values[`${base}.event`] = row.event;
  }
  return values;
}
