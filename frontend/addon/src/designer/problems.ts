import type { Catalog, Problem, WorkflowDefinition } from '../api/types';
import { wordsOf } from '../workflows/settings';
import { titleOf, triggerTitle } from './catalog';
import { formatPath, parsePathStart, stepAt, triggerIndexOf } from './model';

export interface Placed {
  /** The node the problem belongs to: a step path, `triggers[0]`, `if`; empty for the workflow as a whole. */
  key: string;
  /** What is left of the path below that node (`with.prompt`), empty when it is about the node itself. */
  field: string;
  message: string;
}

/** Puts a problem on the node whose path is its longest prefix. */
export function placeProblem(def: WorkflowDefinition, problem: Problem): Placed {
  const segs = parsePathStart(problem.path) ?? [];
  // Cut the field from the text: a map's key such as "per-page" is not a path segment.
  const at = (key: string): Placed => ({ key, field: problem.path.slice(key.length).replace(/^\./, ''), message: problem.message });
  if (segs[0] === 'triggers' && typeof segs[1] === 'number') return at(formatPath(segs.slice(0, 2)));
  if (segs[0] === 'if') return at('if');
  for (let n = segs.length; n >= 2; n--) {
    if (typeof segs[n - 1] !== 'number') continue;
    const path = formatPath(segs.slice(0, n));
    if (stepAt(def, path)) return at(path);
  }
  return at('');
}

export interface ProblemMap {
  byNode: Map<string, Placed[]>;
  /** Problems about the workflow as a whole, or about something that is not on the canvas. */
  general: Placed[];
}

export function mapProblems(def: WorkflowDefinition, problems: readonly Problem[]): ProblemMap {
  const byNode = new Map<string, Placed[]>();
  const general: Placed[] = [];
  for (const p of problems) {
    const placed = placeProblem(def, p);
    if (placed.key === '') general.push(placed);
    else byNode.set(placed.key, [...(byNode.get(placed.key) ?? []), placed]);
  }
  return { byNode, general };
}

const isAt = (p: Placed, field: string) => field === '' || p.field === field || p.field.startsWith(`${field}.`) || p.field.startsWith(`${field}[`);

/** The sentences for one field of a node: problems whose field is it or lies below it; an empty field is the whole node. */
export function fieldProblem(placed: readonly Placed[] | undefined, field: string): string | undefined {
  return placed?.filter((p) => isAt(p, field)).map((p) => p.message).join(' ') || undefined;
}

/** The problems none of these fields shows, so a form can list what no control of its own would. */
export function unclaimed(placed: readonly Placed[] | undefined, fields: readonly string[]): Placed[] {
  return (placed ?? []).filter((p) => !fields.some((f) => isAt(p, f)));
}

/**
 * Where a problem is, in the words the designer shows: the node's title and id, then the field below it
 * ("Agent look, Prompt"). Raw paths stay in the YAML view, where they match the text.
 */
export function whereText(def: WorkflowDefinition, catalog: Catalog, placed: Placed): string {
  const segs = parsePathStart(placed.field) ?? [];
  const names = segs.filter((s): s is string => typeof s === 'string' && s !== 'with');
  const field = names.length > 0 ? wordsOf(names[names.length - 1]!) : '';
  const step = placed.key.startsWith('steps') || placed.key.startsWith('finally') ? stepAt(def, placed.key) : undefined;
  const index = triggerIndexOf(placed.key);
  const trigger = index !== undefined ? def.triggers?.[index] : undefined;
  const node = step
    ? `${titleOf(catalog, step).title}${step.id ? ` ${step.id}` : ''}`
    : trigger
      ? `${triggerTitle(catalog, trigger)} trigger`
      : placed.key === 'if'
        ? 'Only when'
        : 'Workflow';
  return field ? `${node}, ${field}` : node;
}
