import type { Problem, WorkflowDefinition } from '../api/types';
import { formatPath, parsePath, stepAt } from './model';

export interface Placed {
  /** The node the problem belongs to: a step path, `triggers[0]`, `if`; empty for the workflow as a whole. */
  key: string;
  /** What is left of the path below that node (`with.prompt`), empty when it is about the node itself. */
  field: string;
  message: string;
}

/** Puts a problem on the node whose path is its longest prefix. */
export function placeProblem(def: WorkflowDefinition, problem: Problem): Placed {
  const segs = parsePath(problem.path);
  const whole = (): Placed => ({ key: '', field: problem.path, message: problem.message });
  if (!segs) return whole();
  if (segs[0] === 'triggers' && typeof segs[1] === 'number') return { key: formatPath(segs.slice(0, 2)), field: formatPath(segs.slice(2)).replace(/^\./, ''), message: problem.message };
  if (segs[0] === 'if') return { key: 'if', field: formatPath(segs.slice(1)).replace(/^\./, ''), message: problem.message };
  for (let n = segs.length; n >= 2; n--) {
    if (typeof segs[n - 1] !== 'number') continue;
    const path = formatPath(segs.slice(0, n));
    if (stepAt(def, path)) return { key: path, field: formatPath(segs.slice(n)).replace(/^\./, ''), message: problem.message };
  }
  return whole();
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

/** The sentence for one field of a node: problems whose field is it or lies below it. */
export function fieldProblem(placed: readonly Placed[] | undefined, field: string): string | undefined {
  return placed?.find((p) => p.field === field || p.field.startsWith(`${field}.`) || p.field.startsWith(`${field}[`))?.message;
}
