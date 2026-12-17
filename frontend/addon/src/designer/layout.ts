import type { Edge, Node } from '@xyflow/react';

import type { WorkflowDefinition, WorkflowStep } from '../api/types';
import { switchedOff } from './catalog';
import { childLists, listSteps, stepKind } from './model';

// The flow is a tree (a list of steps, where a step may hold lists), so the layout is one recursive
// pass over sizes and one over positions, with fixed node sizes: no solver, same input same output.

/** A gap between steps: the list and the index a step inserted there would get. */
export interface Slot {
  list: string;
  index: number;
}

export type NodeKind =
  | 'trigger'
  | 'trigger_slot'
  | 'condition'
  | 'step'
  | 'repeat'
  | 'branch'
  | 'parallel'
  | 'join'
  | 'end'
  | 'slot'
  | 'section'
  | 'frame';

export interface FlowData {
  kind: NodeKind;
  /** The step's path (`steps[1].branch.cases[0].steps[0]`), the trigger's `triggers[0]`; for a frame the repeat's. */
  path?: string;
  /** Where a step added at this placeholder goes. */
  slot?: Slot;
  /** What a step node is: step, wait or end, to tell them apart without reading the step. */
  stepKind?: ReturnType<typeof stepKind>;
  [key: string]: unknown;
}

export type FlowNode = Node<FlowData>;
export type FlowEdge = Edge<{
  slot?: Slot;
  /** What was just added to the data the steps below can read: a step by its path, `triggers`, or `run` after the run ended. */
  from?: string;
}>;

export interface Layout {
  nodes: FlowNode[];
  edges: FlowEdge[];
  width: number;
  height: number;
}

export interface LayoutOptions {
  /** Show the finally section when the definition has none, so steps can be added. Default true. */
  emptyFinally?: boolean;
  /**
   * Steps left out of the drawing, with everything inside them. Their indexes stay those of the
   * definition: a gap next to a hidden step adds right after the visible step before it.
   */
  hidden?: ReadonlySet<string>;
}

// One card size for everything a person reads on the canvas (triggers, the condition, steps and
// container heads), so no card grows with its text.
const CARD = { width: 264, height: 64 } as const;

export const SIZE = {
  card: CARD,
  step: CARD,
  trigger: CARD,
  repositoryTrigger: CARD,
  condition: CARD,
  slot: { width: CARD.width, height: 44 },
  section: { width: CARD.width, height: 32 },
  join: { width: 16, height: 16 },
  end: { width: 72, height: 28 },
  /** Room for the data an edge names and, below it, its plus. */
  gapY: 72,
  gapX: 40,
  /** Space between a repeat's frame and what is in it. */
  pad: 24,
  /** Space between the main flow and the finally section. */
  sectionGap: 80,
} as const;

interface Size {
  width: number;
  height: number;
}

interface Built {
  nodes: FlowNode[];
  edges: FlowEdge[];
  /** Where the flow enters and leaves: the first and last node, which edges to the outside attach to. */
  entry: string;
  exit: string;
}

const listBelow = (n: number, list: string): string => `${list}[${n}]`;

const isContainer = (step: WorkflowStep): boolean => stepKind(step) === 'repeat' || stepKind(step) === 'branch' || stepKind(step) === 'parallel';

type Hidden = ReadonlySet<string>;

interface Placed {
  step: WorkflowStep;
  /** Its index in the definition's list, which hidden neighbours do not change. */
  index: number;
  path: string;
}

const visible = (steps: WorkflowStep[], list: string, hidden: Hidden): Placed[] =>
  steps.flatMap((step, index) => {
    const path = listBelow(index, list);
    return hidden.has(path) ? [] : [{ step, index, path }];
  });

function sizeList(steps: WorkflowStep[], list: string, hidden: Hidden): Size {
  const shown = visible(steps, list, hidden);
  if (shown.length === 0) return SIZE.slot;
  const sizes = shown.map((p) => sizeStep(p.step, p.path, hidden));
  return {
    width: Math.max(...sizes.map((s) => s.width)),
    height: sizes.reduce((sum, s) => sum + s.height, 0) + SIZE.gapY * (shown.length - 1),
  };
}

function sizeColumns(columns: { steps: WorkflowStep[]; path: string }[], hidden: Hidden): Size {
  const sizes = columns.map((c) => sizeList(c.steps, c.path, hidden));
  return {
    width: Math.max(SIZE.step.width, sizes.reduce((sum, s) => sum + s.width, 0) + SIZE.gapX * Math.max(0, sizes.length - 1)),
    height: Math.max(0, ...sizes.map((s) => s.height)),
  };
}

function sizeStep(step: WorkflowStep, path: string, hidden: Hidden): Size {
  const kind = stepKind(step);
  if (kind === 'repeat') {
    const inner = sizeList(step.repeat?.steps ?? [], `${path}.repeat.steps`, hidden);
    return {
      width: Math.max(SIZE.step.width, inner.width) + 2 * SIZE.pad,
      height: SIZE.pad + SIZE.step.height + SIZE.gapY + inner.height + SIZE.gapY + SIZE.join.height + SIZE.pad,
    };
  }
  if (kind === 'branch' || kind === 'parallel') {
    const body = sizeColumns(childLists(step, path), hidden);
    return { width: body.width, height: SIZE.step.height + SIZE.gapY + body.height + SIZE.gapY + SIZE.join.height };
  }
  return SIZE.step;
}

const topLeft = (cx: number, y: number, size: Size) => ({ x: Math.round(cx - size.width / 2), y });

function node(id: string, kind: NodeKind, cx: number, y: number, size: Size, data: Omit<FlowData, 'kind'> = {}): FlowNode {
  return { id, type: kind, position: topLeft(cx, y, size), width: size.width, height: size.height, data: { kind, ...data }, zIndex: kind === 'frame' ? -1 : 0 };
}

function edge(source: string, target: string, slot?: Slot, label?: string, from?: string): FlowEdge {
  return { id: `${source}->${target}`, source, target, type: 'smoothstep', ...(label ? { label } : {}), data: { ...(slot ? { slot } : {}), ...(from ? { from } : {}) } };
}

// Lays out one list centred on cx from y downwards. The edge into the first step and out of the
// last are the caller's, because they differ by container; the ones between steps carry their slot.
function buildList(steps: WorkflowStep[], list: string, cx: number, y: number, hidden: Hidden): Built & { height: number } {
  const shown = visible(steps, list, hidden);
  if (shown.length === 0) {
    const id = `slot:${list}`;
    return { nodes: [node(id, 'slot', cx, y, SIZE.slot, { slot: { list, index: 0 } })], edges: [], entry: id, exit: id, height: SIZE.slot.height };
  }
  const nodes: FlowNode[] = [];
  const edges: FlowEdge[] = [];
  let top = y;
  let entry = '';
  let exit = '';
  shown.forEach(({ step, path }, i) => {
    const b = buildStep(step, path, cx, top, hidden);
    nodes.push(...b.nodes);
    edges.push(...b.edges);
    if (i === 0) entry = b.entry;
    else edges.push(edge(exit, b.entry, { list, index: afterVisible(shown, i - 1) }, undefined, shown[i - 1]!.path));
    exit = b.exit;
    top += b.height + SIZE.gapY;
  });
  return { nodes, edges, entry, exit, height: top - SIZE.gapY - y };
}

/** Where a step added below the i-th visible step goes: right after it, before any hidden step that follows. */
const afterVisible = (shown: readonly Placed[], i: number): number => (shown[i]?.index ?? -1) + 1;

/** The last step drawn in a list, which the edge out of the list names. */
const lastVisible = (steps: WorkflowStep[], list: string, hidden: Hidden): string | undefined => visible(steps, list, hidden).at(-1)?.path;

/** The slot at the end of a list: after its last visible step. */
const endSlot = (steps: WorkflowStep[], list: string, hidden: Hidden): number => {
  const shown = visible(steps, list, hidden);
  return afterVisible(shown, shown.length - 1);
};

function buildStep(step: WorkflowStep, path: string, cx: number, y: number, hidden: Hidden): Built & { height: number } {
  const kind = stepKind(step);
  if (!isContainer(step)) {
    const id = `step:${path}`;
    return { nodes: [node(id, 'step', cx, y, SIZE.step, { path, stepKind: kind })], edges: [], entry: id, exit: id, height: SIZE.step.height };
  }
  const head = `step:${path}`;
  const join = `join:${path}`;
  const size = sizeStep(step, path, hidden);
  const nodes: FlowNode[] = [];
  const edges: FlowEdge[] = [];

  if (kind === 'repeat') {
    const frame = node(`frame:${path}`, 'frame', cx, y, size, { path });
    nodes.push(frame, node(head, 'repeat', cx, y + SIZE.pad, SIZE.step, { path, stepKind: kind }));
    const inner = step.repeat?.steps ?? [];
    const list = `${path}.repeat.steps`;
    const body = buildList(inner, list, cx, y + SIZE.pad + SIZE.step.height + SIZE.gapY, hidden);
    nodes.push(...body.nodes, node(join, 'join', cx, y + size.height - SIZE.pad - SIZE.join.height, SIZE.join, { path }));
    edges.push(...body.edges, edge(head, body.entry, { list, index: 0 }), edge(body.exit, join, { list, index: endSlot(inner, list, hidden) }, undefined, lastVisible(inner, list, hidden)));
    return { nodes, edges, entry: head, exit: join, height: size.height };
  }

  nodes.push(node(head, kind === 'branch' ? 'branch' : 'parallel', cx, y, SIZE.step, { path, stepKind: kind }));
  const lists = childLists(step, path);
  const widths = lists.map((l) => sizeList(l.steps, l.path, hidden).width);
  let left = cx - (widths.reduce((a, b) => a + b, 0) + SIZE.gapX * Math.max(0, lists.length - 1)) / 2;
  const columnsY = y + SIZE.step.height + SIZE.gapY;
  lists.forEach((l, j) => {
    const colCx = left + widths[j]! / 2;
    left += widths[j]! + SIZE.gapX;
    const col = buildList(l.steps, l.path, colCx, columnsY, hidden);
    nodes.push(...col.nodes);
    // A case or lane shows its name on the edge into it; the else of a branch is just "else".
    edges.push(...col.edges, edge(head, col.entry, { list: l.path, index: 0 }, l.name || undefined), edge(col.exit, join, { list: l.path, index: endSlot(l.steps, l.path, hidden) }, undefined, lastVisible(l.steps, l.path, hidden)));
  });
  if (lists.length === 0) edges.push(edge(head, join));
  nodes.push(node(join, 'join', cx, y + size.height - SIZE.join.height, SIZE.join, { path }));
  return { nodes, edges, entry: head, exit: join, height: size.height };
}

const within = (path: string, root: string): boolean => path === root || path.startsWith(`${root}.`);

export interface Keep {
  /** Nodes with problems, by key: a step path. */
  problems?: { has: (key: string) => boolean; keys: () => Iterable<string> };
  selected?: string;
}

/**
 * The switched-off steps to leave out of the drawing, outermost only (what is inside goes with
 * them). A step that has a problem, is selected, or holds either at any depth stays, so nothing
 * that needs attention disappears; a switched-off step inside one that stays is judged on its own.
 */
export function hiddenSteps(def: WorkflowDefinition, keep: Keep = {}): Set<string> {
  const flagged = [...(keep.problems?.keys() ?? [])];
  const kept = (path: string) => (keep.selected !== undefined && within(keep.selected, path)) || flagged.some((k) => within(k, path));
  const out = new Set<string>();
  for (const { step, path } of listSteps(def)) {
    if ([...out].some((r) => within(path, r))) continue;
    if (switchedOff(def, step) && !kept(path)) out.add(path);
  }
  return out;
}

/** The next step in the same list that is drawn, before (-1) or after (1) `index`; undefined at either end. */
export function visibleNeighbour(list: string, length: number, index: number, delta: -1 | 1, hidden: ReadonlySet<string>): number | undefined {
  for (let i = index + delta; i >= 0 && i < length; i += delta) if (!hidden.has(listBelow(i, list))) return i;
  return undefined;
}

/**
 * Turns a definition into React Flow nodes and edges, top to bottom: the triggers, the condition
 * when `if` is set, the steps, then the finally section. Positions are absolute; a repeat is a
 * frame node behind its children. Every edge that stands for a gap between steps carries the slot
 * a step added there would take, and an empty list is one placeholder node holding its slot.
 */
export function layoutDefinition(def: WorkflowDefinition, options: LayoutOptions = {}): Layout {
  const triggers = def.triggers ?? [];
  const steps = def.steps ?? [];
  const showFinally = def.finally !== undefined || options.emptyFinally !== false;
  const finallySteps = def.finally ?? [];
  const hidden: Hidden = options.hidden ?? new Set();

  const triggersWidth = Math.max(1, triggers.length) * SIZE.trigger.width + SIZE.gapX * Math.max(0, triggers.length - 1);
  const width = Math.max(triggersWidth, sizeList(steps, 'steps', hidden).width, showFinally ? sizeList(finallySteps, 'finally', hidden).width : 0, SIZE.step.width);
  const cx = width / 2;

  const nodes: FlowNode[] = [];
  const edges: FlowEdge[] = [];
  let y = 0;

  // What leaves the top block: the triggers meet in a point when there are several and no condition
  // to meet in, so there is one edge to put the first step's slot on.
  const sources: string[] = [];
  if (triggers.length === 0) {
    nodes.push(node('trigger_slot', 'trigger_slot', cx, y, SIZE.trigger, { slot: { list: 'triggers', index: 0 } }));
    sources.push('trigger_slot');
  } else {
    let left = cx - triggersWidth / 2;
    triggers.forEach((_t, i) => {
      nodes.push(node(`trigger:${i}`, 'trigger', left + SIZE.trigger.width / 2, y, SIZE.trigger, { path: `triggers[${i}]` }));
      sources.push(`trigger:${i}`);
      left += SIZE.trigger.width + SIZE.gapX;
    });
  }
  y += SIZE.trigger.height + SIZE.gapY;

  // Every trigger starts the run with the same data, so it is named once: on the only trigger's edge, or where several have met.
  const single = triggers.length === 1 ? 'triggers' : undefined;
  let tail = sources;
  let entering = triggers.length === 0 ? undefined : 'triggers';
  if (def.if) {
    nodes.push(node('condition', 'condition', cx, y, SIZE.condition, { path: 'if' }));
    edges.push(...sources.map((s) => edge(s, 'condition', undefined, undefined, single)));
    if (single) entering = undefined;
    tail = ['condition'];
    y += SIZE.condition.height + SIZE.gapY;
  } else if (sources.length > 1) {
    nodes.push(node('start', 'join', cx, y, SIZE.join));
    edges.push(...sources.map((s) => edge(s, 'start')));
    tail = ['start'];
    y += SIZE.join.height + SIZE.gapY;
  }

  const main = buildList(steps, 'steps', cx, y, hidden);
  nodes.push(...main.nodes);
  edges.push(...main.edges, ...tail.map((s) => edge(s, main.entry, { list: 'steps', index: 0 }, undefined, entering)));
  y += main.height + SIZE.gapY;
  nodes.push(node('end:steps', 'end', cx, y, SIZE.end));
  edges.push(edge(main.exit, 'end:steps', { list: 'steps', index: endSlot(steps, 'steps', hidden) }, undefined, lastVisible(steps, 'steps', hidden)));
  y += SIZE.end.height;

  if (showFinally) {
    y += SIZE.sectionGap;
    nodes.push(node('section:finally', 'section', cx, y, SIZE.section, { path: 'finally' }));
    y += SIZE.section.height + SIZE.gapY;
    const fin = buildList(finallySteps, 'finally', cx, y, hidden);
    nodes.push(...fin.nodes);
    edges.push(...fin.edges, edge('section:finally', fin.entry, { list: 'finally', index: 0 }, undefined, 'run'));
    y += fin.height + SIZE.gapY;
    nodes.push(node('end:finally', 'end', cx, y, SIZE.end));
    edges.push(edge(fin.exit, 'end:finally', { list: 'finally', index: endSlot(finallySteps, 'finally', hidden) }, undefined, lastVisible(finallySteps, 'finally', hidden)));
    y += SIZE.end.height;
  }

  return { nodes, edges, width, height: y };
}
