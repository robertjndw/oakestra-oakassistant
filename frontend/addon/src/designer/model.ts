import type { Json, Match, RepositoryTrigger, Trigger, WorkflowDefinition, WorkflowStep } from '../api/types';
import type { FlowEdge, Slot } from './layout';
import { definitionReads, outputField, rewriteDefinition, rewriteStep, stepIds, stepReads } from './refs';
import { isRecord } from '../values';

// Every function here is pure: it returns a new definition that shares what it did not touch, and
// `undefined` when the request does not make sense (a path that is not there, a move into itself, an
// id that is taken). Keys the types do not name travel along, because only the spine to the changed
// step is copied.
//
// Paths are the backend's, as they appear in a problem: `steps[1]`, `finally[0]`,
// `steps[0].repeat.steps[2]`, `steps[1].branch.cases[0].steps[0]`, `steps[1].branch.else[0]`,
// `steps[2].parallel.lanes[1].steps[0]`. A list path is a step path without its last index.

type Seg = string | number;

interface StepRef {
  id: string;
  path: string;
}

type StepKind = 'step' | 'repeat' | 'branch' | 'parallel' | 'wait' | 'delay' | 'end';

/** The ids steps may have, as the backend checks them. */
export const ID_PATTERN = /^[a-z][a-z0-9_]{0,63}$/;

type Obj = Record<string, unknown>;

export function parsePath(path: string): Seg[] | undefined {
  const segs: Seg[] = [];
  for (const m of path.matchAll(/([A-Za-z_][A-Za-z0-9_]*)|\[(\d+)\]/g)) {
    if (m[2] !== undefined) segs.push(Number(m[2]));
    else segs.push(m[1]!);
  }
  return segs.length > 0 && formatPath(segs) === path ? segs : undefined;
}

/** The longest start of a problem's path that reads as one: keys of a map or a JSON value may hold any character. */
export function parsePathStart(path: string): Seg[] | undefined {
  let end = path.length;
  while (end > 0) {
    const segs = parsePath(path.slice(0, end));
    if (segs) return segs;
    end = Math.max(path.lastIndexOf('.', end - 1), path.lastIndexOf('[', end - 1));
  }
  return undefined;
}

export function formatPath(segs: readonly Seg[]): string {
  return segs.map((s, i) => (typeof s === 'number' ? `[${s}]` : i === 0 ? s : `.${s}`)).join('');
}

/** `obj` with `key` set to `value` in its place (appended when new), or without it for undefined, so the written key order is kept. */
export function withKey<T extends object>(obj: T, key: string, value: unknown): T {
  if (value === undefined) return Object.fromEntries(Object.entries(obj).filter(([k]) => k !== key)) as T;
  return (key in obj ? Object.fromEntries(Object.entries(obj).map(([k, v]) => [k, k === key ? value : v])) : { ...obj, [key]: value }) as T;
}

/** The index of the trigger a key such as `triggers[2]` or `triggers[2].repository` is about. */
export function triggerIndexOf(key: string | undefined): number | undefined {
  const m = key ? /^triggers\[(\d+)\]/.exec(key) : null;
  return m ? Number(m[1]) : undefined;
}

const startsWith = (segs: readonly Seg[], prefix: readonly Seg[]) => prefix.length <= segs.length && prefix.every((p, i) => segs[i] === p);

class PathError extends Error {}

function replaceAt(node: unknown, segs: readonly Seg[], fn: (old: unknown) => unknown): unknown {
  if (segs.length === 0) return fn(node);
  const [head, ...rest] = segs as [Seg, ...Seg[]];
  if (typeof head === 'number') {
    if (!Array.isArray(node) || head < 0 || head >= node.length) throw new PathError();
    const copy = [...(node as unknown[])];
    copy[head] = replaceAt(copy[head], rest, fn);
    return copy;
  }
  if (!isRecord(node)) throw new PathError();
  return { ...node, [head]: replaceAt(node[head], rest, fn) };
}

function valueAt(node: unknown, segs: readonly Seg[]): unknown {
  let cur = node;
  for (const s of segs) {
    if (typeof s === 'number') cur = Array.isArray(cur) ? (cur as unknown[])[s] : undefined;
    else cur = isRecord(cur) ? cur[s] : undefined;
  }
  return cur;
}

function edit(def: WorkflowDefinition, segs: readonly Seg[], fn: (old: unknown) => unknown): WorkflowDefinition | undefined {
  try {
    return replaceAt(def, segs, fn) as WorkflowDefinition;
  } catch (e) {
    if (e instanceof PathError) return undefined;
    throw e;
  }
}

function stepSegs(path: string): Seg[] | undefined {
  const segs = parsePath(path);
  // `cases[0]` and `lanes[0]` end in an index too but are not steps.
  const parent = segs?.[segs.length - 2];
  return segs && typeof segs[segs.length - 1] === 'number' && (parent === 'steps' || parent === 'finally' || parent === 'else') ? segs : undefined;
}

function listSegs(path: string): Seg[] | undefined {
  const segs = parsePath(path);
  return segs && typeof segs[segs.length - 1] === 'string' ? segs : undefined;
}

export function stepAt(def: WorkflowDefinition, path: string): WorkflowStep | undefined {
  const segs = stepSegs(path);
  const v = segs && valueAt(def, segs);
  return isRecord(v) ? (v) : undefined;
}

/** The steps of a list, `[]` for a top-level `finally` that is not there, undefined for a path that names no list. */
export function listAt(def: WorkflowDefinition, listPath: string): WorkflowStep[] | undefined {
  const segs = listSegs(listPath);
  if (!segs) return undefined;
  const v = valueAt(def, segs);
  if (Array.isArray(v)) return v as WorkflowStep[];
  return v === undefined && isOptionalList(segs) ? [] : undefined;
}

export function stepKind(step: WorkflowStep): StepKind {
  if (step.repeat) return 'repeat';
  if (step.branch) return 'branch';
  if (step.parallel) return 'parallel';
  if (step.wait) return 'wait';
  // A delay is a bare string, which an author may have emptied while editing it.
  if (step.delay !== undefined) return 'delay';
  if (step.end) return 'end';
  return 'step';
}

interface ChildList {
  /** Absolute list path, the first argument of insertStep. */
  path: string;
  /** What names the list in the flow: a case, a lane, `else`; empty for a repeat's body. */
  name: string;
  steps: WorkflowStep[];
}

/** The lists of steps inside a container, in the order they run or are drawn. */
export function childLists(step: WorkflowStep, path: string): ChildList[] {
  if (step.repeat) return [{ path: `${path}.repeat.steps`, name: '', steps: step.repeat.steps ?? [] }];
  if (step.branch) {
    const out = (step.branch.cases ?? []).map((c, j) => ({ path: `${path}.branch.cases[${j}].steps`, name: c.name ?? '', steps: c.steps ?? [] }));
    // Always offered, because the backend may leave an empty else out and there must be a slot to add to.
    out.push({ path: `${path}.branch.else`, name: 'else', steps: step.branch.else ?? [] });
    return out;
  }
  if (step.parallel) return (step.parallel.lanes ?? []).map((l, j) => ({ path: `${path}.parallel.lanes[${j}].steps`, name: l.name ?? '', steps: l.steps ?? [] }));
  return [];
}

interface Visited {
  step: WorkflowStep;
  path: string;
}

/** Every step, containers before what is inside them, main steps then finally: the document order. */
export function listSteps(def: WorkflowDefinition): Visited[] {
  const out: Visited[] = [];
  const walk = (steps: WorkflowStep[], list: string) =>
    steps.forEach((step, i) => {
      const path = `${list}[${i}]`;
      out.push({ step, path });
      for (const c of childLists(step, path)) walk(c.steps, c.path);
    });
  walk(def.steps ?? [], 'steps');
  walk(def.finally ?? [], 'finally');
  return out;
}

export function updateStep(def: WorkflowDefinition, path: string, fn: (step: WorkflowStep) => WorkflowStep): WorkflowDefinition | undefined {
  const segs = stepSegs(path);
  return segs && edit(def, segs, (old) => (isRecord(old) ? fn(old) : fail()));
}

function fail(): never {
  throw new PathError();
}

// An empty top-level finally and an empty else are written as no key, the way the backend writes them.
const isOptionalList = (segs: readonly Seg[]) => segs.length === 1 ? segs[0] === 'finally' : segs.length >= 2 && segs[segs.length - 2] === 'branch' && segs[segs.length - 1] === 'else';

function updateList(def: WorkflowDefinition, listPath: string, fn: (list: WorkflowStep[]) => WorkflowStep[]): WorkflowDefinition | undefined {
  const segs = listSegs(listPath);
  if (!segs) return undefined;
  const optional = isOptionalList(segs);
  const out = edit(def, segs, (old) => {
    if (old === undefined && optional) return fn([]);
    return Array.isArray(old) ? fn(old as WorkflowStep[]) : fail();
  });
  if (out && optional && (valueAt(out, segs) as unknown[]).length === 0) {
    return edit(out, segs.slice(0, -1), (parent) => {
      const { [segs[segs.length - 1] as string]: _empty, ...rest } = parent as Obj;
      return rest;
    });
  }
  return out;
}

/** Puts `step` into the list at `index` (0 is before the first step, the length is after the last). */
export function insertStep(def: WorkflowDefinition, listPath: string, index: number, step: WorkflowStep): WorkflowDefinition | undefined {
  return updateList(def, listPath, (list) => {
    if (!Number.isInteger(index) || index < 0 || index > list.length) fail();
    return [...list.slice(0, index), step, ...list.slice(index)];
  });
}

export function removeStep(def: WorkflowDefinition, path: string): WorkflowDefinition | undefined {
  const segs = stepSegs(path);
  if (!segs) return undefined;
  const at = segs[segs.length - 1] as number;
  return updateList(def, formatPath(segs.slice(0, -1)), (list) => {
    if (at >= list.length) fail();
    return list.filter((_s, i) => i !== at);
  });
}

const inLaneList = (list: string) => /\.parallel\.lanes\[\d+\]\.steps/.test(list);
const inFinallyList = (list: string) => list === 'finally' || list.startsWith('finally[');

/** What the server refuses inside a lane or in finally, whatever the depth, with `step` and everything in it. */
function kindsIn(step: WorkflowStep): Set<StepKind> {
  const out = new Set<StepKind>([stepKind(step)]);
  for (const c of childLists(step, '')) for (const s of c.steps) for (const k of kindsIn(s)) out.add(k);
  return out;
}

/**
 * Why `step` may not go into the list `toList`, if it may not: a lane of a parallel holds no wait, delay,
 * end or parallel at any depth (so a repeat or branch only when none of them is inside it), and finally
 * holds no wait, delay, repeat or end. The server refuses these on save; saying so at the drop is kinder.
 */
export function placementRefusal(step: WorkflowStep, toList: string): string | undefined {
  const kinds = kindsIn(step);
  if (inLaneList(toList)) {
    const bad = (['wait', 'delay', 'end', 'parallel'] as const).find((k) => kinds.has(k));
    if (bad) return `A parallel lane cannot hold a wait, a delay, an end or another parallel, at any depth, so ${stepKind(step) === bad ? 'this' : 'what is inside this'} ${bad} cannot go there.`;
  }
  if (inFinallyList(toList)) {
    const bad = (['wait', 'delay', 'repeat', 'end'] as const).find((k) => kinds.has(k));
    if (bad) return `The finally steps hold only step types, branches and parallels, so ${stepKind(step) === bad ? 'this' : 'what is inside this'} ${bad} cannot go there.`;
  }
  return undefined;
}

/**
 * Moves the step at `from` into the slot `index` of the list `toList`. A slot is a gap between
 * steps counted before the move, the way the editor's plus buttons number them, so dropping a step
 * on the slot right after itself changes nothing. A container cannot go into itself.
 */
export function moveStep(def: WorkflowDefinition, from: string, toList: string, index: number): WorkflowDefinition | undefined {
  const f = stepSegs(from);
  const l = listSegs(toList);
  const step = stepAt(def, from);
  const target = listAt(def, toList);
  if (!f || !l || !step || !target || !Number.isInteger(index) || index < 0 || index > target.length) return undefined;
  if (startsWith(l, f)) return undefined;
  if (placementRefusal(step, toList)) return undefined;
  const fromList = f.slice(0, -1);
  const fromIndex = f[f.length - 1] as number;
  const dest = [...l];
  let at = index;
  if (dest.length === fromList.length && startsWith(dest, fromList)) {
    if (index === fromIndex || index === fromIndex + 1) return def;
    if (index > fromIndex) at = index - 1;
  } else if (startsWith(dest, fromList)) {
    // The list lies inside a later sibling of the moved step, whose index drops by one.
    const sibling = dest[fromList.length];
    if (typeof sibling === 'number' && sibling > fromIndex) dest[fromList.length] = sibling - 1;
  }
  const removed = removeStep(def, from);
  return removed && insertStep(removed, formatPath(dest), at, step);
}

/**
 * The slot right after the node a key selects (a step path, `triggers[i]` or `if`): where the plus on its
 * outgoing edge puts a step, read off the layout's edges so the gesture and the picture cannot disagree. A
 * branch, parallel or repeat is left from its join, below everything inside it, so the slot follows the
 * whole construct. Triggers and the condition reach the first step through edges without a slot (to the
 * condition, or to the point several triggers meet in). An end step, which nothing may follow, has none.
 */
export function slotAfter(def: WorkflowDefinition, edges: readonly FlowEdge[], key: string): Slot | undefined {
  let from: string;
  if (key === 'if') from = 'condition';
  else if (/^triggers\[\d+\]$/.test(key)) from = `trigger:${/\d+/.exec(key)![0]}`;
  else {
    const step = stepAt(def, key);
    if (!step || step.end) return undefined;
    from = step.repeat || step.branch || step.parallel ? `join:${key}` : `step:${key}`;
  }
  for (let hops = 0; hops < 3; hops++) {
    const out = edges.filter((e) => e.source === from);
    const slot = out.find((e) => e.data?.slot)?.data?.slot;
    if (slot) return slot;
    if (out.length !== 1) return undefined;
    from = out[0]!.target;
  }
  return undefined;
}

/**
 * What pulling a line onto the step at `path` does with the slot the line came from: moves the step there,
 * is refused (lanes and finally hold only some kinds), or nothing, when the step is already there or the slot
 * lies inside it.
 */
export function moveOnto(def: WorkflowDefinition, path: string, slot: Slot): 'move' | 'refused' | undefined {
  const step = stepAt(def, path);
  if (!step || slot.list === path || slot.list.startsWith(`${path}.`)) return undefined;
  if (placementRefusal(step, slot.list)) return 'refused';
  const next = moveStep(def, path, slot.list, slot.index);
  return next && next !== def ? 'move' : undefined;
}

/** Every id in use: steps at any depth and triggers, so a new one never collides with either. */
function usedIds(def: WorkflowDefinition): Set<string> {
  const ids = new Set<string>();
  for (const { step } of listSteps(def)) if (step.id) ids.add(step.id);
  for (const t of def.triggers ?? []) if (t.id) ids.add(t.id);
  return ids;
}

/** `base` if free, else `base_2`, `base_3` ...; `base` is made a valid id first. `extra` are ids to avoid besides the definition's. */
export function uniqueId(def: WorkflowDefinition, base = 'step', extra: Iterable<string> = []): string {
  const taken = usedIds(def);
  for (const e of extra) taken.add(e);
  let stem = base.toLowerCase().replace(/[^a-z0-9_]+/g, '_').replace(/^[^a-z]+/, '');
  stem = (stem || 'step').slice(0, 56);
  if (!taken.has(stem)) return stem;
  for (let n = 2; ; n++) if (!taken.has(`${stem}_${n}`)) return `${stem}_${n}`;
}

/** Copies the step and everything inside it right after the original; ids are fresh and references inside the copy follow them. */
export function duplicateStep(def: WorkflowDefinition, path: string): { definition: WorkflowDefinition; path: string } | undefined {
  const segs = stepSegs(path);
  const original = stepAt(def, path);
  if (!segs || !original) return undefined;
  const copy = structuredClone(original);
  const renamed = new Map<string, string>();
  const reserved = new Set<string>();
  const visit = (step: WorkflowStep, at: string) => {
    if (step.id) {
      const fresh = uniqueId(def, `${step.id}_copy`, reserved);
      reserved.add(fresh);
      renamed.set(step.id, fresh);
      step.id = fresh;
    }
    for (const c of childLists(step, at)) c.steps.forEach((s, i) => visit(s, `${c.path}[${i}]`));
  };
  visit(copy, path);
  const fixed = rewriteStep(copy, stepIds((id) => renamed.get(id)));
  const list = formatPath(segs.slice(0, -1));
  const index = (segs[segs.length - 1] as number) + 1;
  const definition = insertStep(def, list, index, fixed);
  return definition && { definition, path: formatPath([...segs.slice(0, -1), index]) };
}

/** Gives the step a new id and rewrites what read the old one; undefined when the id is invalid or taken. */
export function renameStep(def: WorkflowDefinition, path: string, to: string): WorkflowDefinition | undefined {
  const from = stepAt(def, path)?.id;
  if (!ID_PATTERN.test(to)) return undefined;
  if (from === to) return def;
  if (usedIds(def).has(to)) return undefined;
  const named = updateStep(def, path, (s) => ({ ...s, id: to }));
  return named && (from === undefined ? named : rewriteDefinition(named, stepIds((id) => (id === from ? to : undefined))));
}

/** Renames a field of an agent's output (a key of its `input`) in place, along with every reference to it. */
export function renameOutputField(def: WorkflowDefinition, path: string, input: string, from: string, to: string): WorkflowDefinition | undefined {
  const step = stepAt(def, path);
  const fields = step?.with?.[input];
  if (!isRecord(fields) || !(from in fields) || to in fields) return undefined;
  const renamed = Object.fromEntries(Object.entries(fields).map(([k, v]) => [k === from ? to : k, v]));
  const next = updateStep(def, path, (s) => ({ ...s, with: { ...s.with, [input]: renamed as Json } }));
  return next && (step?.id ? rewriteDefinition(next, outputField(step.id, from, to)) : next);
}

const isAncestor = (ancestor: readonly Seg[], of: readonly Seg[]) => ancestor.length < of.length && startsWith(of, ancestor);

// The arm of a branch or lane of a parallel that a path runs through below the container at `at`.
function armBelow(segs: readonly Seg[], at: number): string {
  const kind = segs[at];
  if (kind === 'branch') return formatPath(segs.slice(at, at + (segs[at + 1] === 'cases' ? 3 : 2)));
  if (kind === 'parallel') return formatPath(segs.slice(at, at + 3));
  return '';
}

/**
 * The steps the step at `path` may read as `steps.<id>`: those before it in document order, except
 * the containers it sits in (still running) and the other cases of a branch or lanes of a parallel
 * it sits in, which never ran or cannot be waited for. Steps in finally may read every main step,
 * taken or not, and the finally steps before them. `path` may also name the end of a list, where a
 * step would be added.
 */
export function stepsBefore(def: WorkflowDefinition, path: string): StepRef[] {
  const target = stepSegs(path);
  const all = listSteps(def);
  if (!target) return [];
  const exact = all.findIndex((e) => e.path === path);
  // The end of a list holds no step yet: it comes after all of the list, or after the container of an empty one.
  const inList = target.slice(0, -1);
  const here = exact >= 0 ? exact : Math.max(-1, ...all.map((e, i) => (isAncestor(inList, parsePath(e.path)!) || isAncestor(parsePath(e.path)!, target) ? i : -1))) + 0.5;
  const inFinally = target[0] === 'finally';
  const out: StepRef[] = [];
  all.forEach(({ step, path: p }, i) => {
    const segs = parsePath(p)!;
    if (!step.id || i === here) return;
    if (inFinally && segs[0] === 'steps') return void out.push({ id: step.id, path: p });
    if (inFinally !== (segs[0] === 'finally') || i > here || isAncestor(segs, target)) return;
    for (let a = 1; a < target.length; a++) {
      const container = target.slice(0, a);
      if (typeof container[a - 1] !== 'number' || !isAncestor(container, segs)) continue;
      if (armBelow(segs, a) !== armBelow(target, a)) return;
    }
    out.push({ id: step.id, path: p });
  });
  return out;
}

/** The steps loop.previous.<id> may name at `path`: all of the innermost repeat it sits in, which ran in the iteration before. */
export function previousIterationSteps(def: WorkflowDefinition, path: string): StepRef[] {
  const target = stepSegs(path);
  if (!target) return [];
  for (let a = target.length - 1; a >= 1; a--) {
    const container = target.slice(0, a);
    if (typeof container[a - 1] !== 'number') continue;
    const step = stepAt(def, formatPath(container));
    if (!step?.repeat) continue;
    return listSteps(def)
      .filter((e) => e.step.id && isAncestor(container, parsePath(e.path)!))
      .map((e) => ({ id: e.step.id!, path: e.path }));
  }
  return [];
}

/** Where something reads the step `id`: step paths, plus `if` and `cancel_on` for the definition's own. */
export function referencesTo(def: WorkflowDefinition, id: string): string[] {
  const out = listSteps(def)
    .filter((e) => e.step.id !== id && stepReads(e.step).has(id))
    .map((e) => e.path);
  return [...out, ...definitionReads(def).filter((r) => r.ids.has(id)).map((r) => r.site)];
}

interface Impact {
  id: string;
  /** Paths of the steps outside the removed one that read it. */
  readBy: string[];
}

/** What removing the step at `path` (and everything inside it) would leave dangling. */
export function removalImpact(def: WorkflowDefinition, path: string): Impact[] {
  const segs = stepSegs(path);
  const root = stepAt(def, path);
  if (!segs || !root) return [];
  const inside = listSteps(def).filter((e) => e.path === path || isAncestor(segs, parsePath(e.path)!));
  const gone = new Set(inside.map((e) => e.step.id).filter((id): id is string => !!id));
  const outside = (p: string) => p !== path && !isAncestor(segs, parsePath(p) ?? []);
  return [...gone]
    .map((id) => ({ id, readBy: referencesTo(def, id).filter(outside) }))
    .filter((i) => i.readBy.length > 0);
}

type RunKind = 'item' | 'itemless';

/** What the server fills in for each kind of workflow; it writes them into every definition it returns. */
const RUN_DEFAULTS: Record<RunKind, { once_per: string; if_running: string }> = {
  item: { once_per: 'item', if_running: 'skip' },
  itemless: { once_per: 'event', if_running: 'allow' },
};

/**
 * Whether runs are about an issue or pull request. Without triggers this is read from the defaults the
 * last ones left: a once_per that needs an item, or both defaults of a workflow without one.
 */
function runKind(def: WorkflowDefinition): RunKind | undefined {
  const triggers = def.triggers ?? [];
  if (triggers.length > 0) return triggers.some((t) => repositoryOf(t)) ? 'item' : 'itemless';
  if (def.once_per === 'item' || def.once_per === 'head') return 'item';
  const { once_per, if_running } = RUN_DEFAULTS.itemless;
  return def.once_per === once_per && def.if_running === if_running ? 'itemless' : undefined;
}

/**
 * When the triggers of `next` change the kind of run, drops the once_per and if_running that still hold the
 * old kind's defaults, so the server fills in the new ones. What the author chose stays, except a once_per
 * that needs an item where there is none.
 */
function withRunDefaults(before: WorkflowDefinition, next: WorkflowDefinition): WorkflowDefinition {
  const from = runKind(before);
  const to = (next.triggers ?? []).length > 0 ? runKind(next) : from;
  if (from === undefined || from === to) return next;
  let out = next;
  if (out.once_per === RUN_DEFAULTS[from].once_per || (to === 'itemless' && out.once_per === 'head')) out = withKey(out, 'once_per', undefined);
  if (out.if_running === RUN_DEFAULTS[from].if_running) out = withKey(out, 'if_running', undefined);
  return out;
}

/** Adds a trigger at `index` of the list. */
export function insertTrigger(def: WorkflowDefinition, index: number, trigger: Trigger): WorkflowDefinition | undefined {
  const list = def.triggers ?? [];
  if (!Number.isInteger(index) || index < 0 || index > list.length) return undefined;
  return withRunDefaults(def, { ...def, triggers: [...list.slice(0, index), trigger, ...list.slice(index)] });
}

export function updateTrigger(def: WorkflowDefinition, index: number, fn: (trigger: Trigger) => Trigger): WorkflowDefinition | undefined {
  const list = def.triggers ?? [];
  const old = list[index];
  return old === undefined ? undefined : { ...def, triggers: list.map((t, i) => (i === index ? fn(t) : t)) };
}

export function removeTrigger(def: WorkflowDefinition, index: number): WorkflowDefinition | undefined {
  const list = def.triggers ?? [];
  return index >= 0 && index < list.length ? withRunDefaults(def, { ...def, triggers: list.filter((_t, i) => i !== index) }) : undefined;
}

/** The repository block of a trigger, with both lists present even where the server left one out. */
/** A repository reference without its account: the part after the last colon, since an account's name may hold colons. */
export const repositoryName = (ref: string): string => ref.slice(ref.lastIndexOf(':') + 1);

export function repositoryOf(trigger: Trigger | undefined): RepositoryTrigger | undefined {
  const r = trigger?.repository;
  if (!isRecord(r)) return undefined;
  return { ...r, repositories: Array.isArray(r.repositories) ? r.repositories : [], events: Array.isArray(r.events) ? r.events : [] };
}

/** Changes the repository block of the trigger at `index`; undefined when that trigger is not a repository trigger. */
export function updateRepository(def: WorkflowDefinition, index: number, fn: (r: RepositoryTrigger) => RepositoryTrigger): WorkflowDefinition | undefined {
  const current = repositoryOf(def.triggers?.[index]);
  return current && updateTrigger(def, index, (t) => ({ ...t, repository: fn(current) }));
}

interface PlacedEvent {
  /** The index of the repository trigger in `triggers`. */
  trigger: number;
  /** The index in its `events`. */
  index: number;
  match: Match;
}

/** Every event and command inside the repository triggers, in document order. */
export function repositoryEvents(def: WorkflowDefinition): PlacedEvent[] {
  return (def.triggers ?? []).flatMap((t, trigger) => (repositoryOf(t)?.events ?? []).map((match, index) => ({ trigger, index, match })));
}

/** The indexes of the repository triggers that name no repository yet: such a workflow can only be saved switched off. */
export function triggersWithoutRepository(def: WorkflowDefinition): number[] {
  return (def.triggers ?? []).flatMap((t, i) => {
    const r = repositoryOf(t);
    return r && r.repositories.length === 0 ? [i] : [];
  });
}
