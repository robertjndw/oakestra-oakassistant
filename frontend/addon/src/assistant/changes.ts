import type { Trigger, WorkflowDefinition, WorkflowStep } from '../api/types';
import { sameJson } from '../designer/draft';
import { listSteps } from '../designer/model';

/** How a node of a proposal differs from the draft. */
export type Mark = 'added' | 'changed';

export interface Removed {
  kind: 'step' | 'trigger' | 'condition';
  name: string;
}

export interface Changes {
  /** Keyed like the canvas selects: a step path in the proposal, `triggers[i]` or `if`. */
  marks: ReadonlyMap<string, Mark>;
  /** What the draft has and the proposal does not; it has no node to mark. */
  removed: Removed[];
}

/**
 * A step's own fields. Its nested steps are left out, so a change deep inside a branch marks the step
 * that changed and not every container around it; a new case or lane still changes the container.
 */
function ownFields(step: WorkflowStep): WorkflowStep {
  const out: WorkflowStep = { ...step };
  if (step.repeat) out.repeat = { ...step.repeat, steps: [] };
  if (step.branch) out.branch = { cases: (step.branch.cases ?? []).map((c) => ({ ...c, steps: [] })) };
  if (step.parallel) out.parallel = { lanes: (step.parallel.lanes ?? []).map((l) => ({ ...l, steps: [] })) };
  return out;
}

const triggerName = (t: Trigger): string => t.id ?? (typeof t.event === 'string' ? t.event : 'repository');

/**
 * What the proposal changes against the draft. Steps are matched by id wherever they sit, so a step
 * that only moved is not marked; a step without an id is compared with the one at its place.
 * Triggers have no stable name, so one equal to any draft trigger is untouched.
 */
export function changesOf(draft: WorkflowDefinition, proposal: WorkflowDefinition): Changes {
  const marks = new Map<string, Mark>();
  const removed: Removed[] = [];

  const before = listSteps(draft);
  const byId = new Map(before.filter((v) => v.step.id).map((v) => [v.step.id!, v.step]));
  const byPath = new Map(before.map((v) => [v.path, v.step]));
  const after = listSteps(proposal);
  const ids = new Set(after.flatMap((v) => (v.step.id ? [v.step.id] : [])));
  for (const { step, path } of after) {
    const old = step.id ? byId.get(step.id) : byPath.get(path);
    if (!old || (!step.id && old.id)) marks.set(path, 'added');
    else if (!sameJson(ownFields(old), ownFields(step))) marks.set(path, 'changed');
  }
  const afterPaths = new Set(after.map((v) => v.path));
  for (const { step, path } of before) {
    const gone = step.id ? !ids.has(step.id) : !afterPaths.has(path);
    if (gone) removed.push({ kind: 'step', name: step.id ?? step.uses ?? 'step' });
  }

  const was = draft.triggers ?? [];
  const now = proposal.triggers ?? [];
  now.forEach((t, i) => {
    if (was.some((w) => sameJson(w, t))) return;
    marks.set(`triggers[${i}]`, i < was.length ? 'changed' : 'added');
  });
  was.forEach((w, i) => {
    if (i >= now.length && !now.some((t) => sameJson(w, t))) removed.push({ kind: 'trigger', name: triggerName(w) });
  });

  if (proposal.if !== undefined && !sameJson(draft.if, proposal.if)) marks.set('if', draft.if === undefined ? 'added' : 'changed');
  if (draft.if !== undefined && proposal.if === undefined) removed.push({ kind: 'condition', name: 'condition' });

  return { marks, removed };
}

const count = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;

/** "2 added, 1 changed, 1 removed", or "No changes". */
export function changeSummary({ marks, removed }: Changes): string {
  const values = [...marks.values()];
  const added = values.filter((m) => m === 'added').length;
  const changed = values.length - added;
  const parts = [added ? `${added} added` : '', changed ? `${changed} changed` : '', removed.length ? `${removed.length} removed` : ''].filter(Boolean);
  return parts.length > 0 ? parts.join(', ') : 'No changes';
}

/** "2 steps removed: triage, notify; the condition removed", or "" when nothing is. */
export function removedSummary({ removed }: Changes): string {
  const of = (kind: Removed['kind']) => removed.filter((r) => r.kind === kind).map((r) => r.name);
  const steps = of('step');
  const triggers = of('trigger');
  return [
    steps.length ? `${count(steps.length, 'step')} removed: ${steps.join(', ')}` : '',
    triggers.length ? `${count(triggers.length, 'trigger')} removed: ${triggers.join(', ')}` : '',
    of('condition').length ? 'the condition removed' : '',
  ]
    .filter(Boolean)
    .join('; ');
}
