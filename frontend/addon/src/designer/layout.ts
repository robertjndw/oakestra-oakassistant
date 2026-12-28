import type { Edge, Node } from '@xyflow/react';

import type { WorkflowDefinition, WorkflowStep } from '../api/types';
import { childLists, stepKind } from './model';

// The flow is a tree (a list of steps, where a step may hold lists), so the layout is one recursive
// pass over sizes and one over positions, with fixed node sizes: no solver, same input same output.

/** A gap between steps: the list and the index a step inserted there would get. */
export interface Slot {
  list: string;
  index: number;
}

type NodeKind =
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
}

// One card size for everything a person reads on the canvas (triggers, the condition, steps and
// container heads), so no card grows with its text.
const CARD = { width: 264, height: 64 } as const;

export const SIZE = {
  step: CARD,
  trigger: CARD,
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

/** The key a node selects: a step path, `triggers[i]` or `if`. */
export const nodeKey = (node: FlowNode): string | undefined => (node.data.kind === 'condition' ? 'if' : node.data.kind === 'section' || node.data.kind === 'frame' ? undefined : node.data.path);

const listBelow = (n: number, list: string): string => `${list}[${n}]`;

const isContainer = (step: WorkflowStep): boolean => stepKind(step) === 'repeat' || stepKind(step) === 'branch' || stepKind(step) === 'parallel';

function sizeList(steps: WorkflowStep[], list: string): Size {
  if (steps.length === 0) return SIZE.slot;
  const sizes = steps.map((step, i) => sizeStep(step, listBelow(i, list)));
  return {
    width: Math.max(...sizes.map((s) => s.width)),
    height: sizes.reduce((sum, s) => sum + s.height, 0) + SIZE.gapY * (steps.length - 1),
  };
}

function sizeColumns(columns: { steps: WorkflowStep[]; path: string }[]): Size {
  const sizes = columns.map((c) => sizeList(c.steps, c.path));
  return {
    width: Math.max(SIZE.step.width, sizes.reduce((sum, s) => sum + s.width, 0) + SIZE.gapX * Math.max(0, sizes.length - 1)),
    height: Math.max(0, ...sizes.map((s) => s.height)),
  };
}

function sizeStep(step: WorkflowStep, path: string): Size {
  const kind = stepKind(step);
  if (kind === 'repeat') {
    const inner = sizeList(step.repeat?.steps ?? [], `${path}.repeat.steps`);
    return {
      width: Math.max(SIZE.step.width, inner.width) + 2 * SIZE.pad,
      height: SIZE.pad + SIZE.step.height + SIZE.gapY + inner.height + SIZE.gapY + SIZE.join.height + SIZE.pad,
    };
  }
  if (kind === 'branch' || kind === 'parallel') {
    const body = sizeColumns(childLists(step, path));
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
function buildList(steps: WorkflowStep[], list: string, cx: number, y: number): Built & { height: number } {
  if (steps.length === 0) {
    const id = `slot:${list}`;
    return { nodes: [node(id, 'slot', cx, y, SIZE.slot, { slot: { list, index: 0 } })], edges: [], entry: id, exit: id, height: SIZE.slot.height };
  }
  const nodes: FlowNode[] = [];
  const edges: FlowEdge[] = [];
  let top = y;
  let entry = '';
  let exit = '';
  steps.forEach((step, i) => {
    const path = listBelow(i, list);
    const b = buildStep(step, path, cx, top);
    nodes.push(...b.nodes);
    edges.push(...b.edges);
    if (i === 0) entry = b.entry;
    else edges.push(edge(exit, b.entry, { list, index: i }, undefined, listBelow(i - 1, list)));
    exit = b.exit;
    top += b.height + SIZE.gapY;
  });
  return { nodes, edges, entry, exit, height: top - SIZE.gapY - y };
}

/** The last step in a list, which the edge out of the list names. */
const lastPath = (steps: WorkflowStep[], list: string): string | undefined => (steps.length > 0 ? listBelow(steps.length - 1, list) : undefined);

function buildStep(step: WorkflowStep, path: string, cx: number, y: number): Built & { height: number } {
  const kind = stepKind(step);
  if (!isContainer(step)) {
    const id = `step:${path}`;
    return { nodes: [node(id, 'step', cx, y, SIZE.step, { path })], edges: [], entry: id, exit: id, height: SIZE.step.height };
  }
  const head = `step:${path}`;
  const join = `join:${path}`;
  const size = sizeStep(step, path);
  const nodes: FlowNode[] = [];
  const edges: FlowEdge[] = [];

  if (kind === 'repeat') {
    const frame = node(`frame:${path}`, 'frame', cx, y, size, { path });
    nodes.push(frame, node(head, 'repeat', cx, y + SIZE.pad, SIZE.step, { path }));
    const inner = step.repeat?.steps ?? [];
    const list = `${path}.repeat.steps`;
    const body = buildList(inner, list, cx, y + SIZE.pad + SIZE.step.height + SIZE.gapY);
    nodes.push(...body.nodes, node(join, 'join', cx, y + size.height - SIZE.pad - SIZE.join.height, SIZE.join, { path }));
    edges.push(...body.edges, edge(head, body.entry, { list, index: 0 }), edge(body.exit, join, { list, index: inner.length }, undefined, lastPath(inner, list)));
    return { nodes, edges, entry: head, exit: join, height: size.height };
  }

  nodes.push(node(head, kind === 'branch' ? 'branch' : 'parallel', cx, y, SIZE.step, { path }));
  const lists = childLists(step, path);
  const widths = lists.map((l) => sizeList(l.steps, l.path).width);
  let left = cx - (widths.reduce((a, b) => a + b, 0) + SIZE.gapX * Math.max(0, lists.length - 1)) / 2;
  const columnsY = y + SIZE.step.height + SIZE.gapY;
  lists.forEach((l, j) => {
    const colCx = left + widths[j]! / 2;
    left += widths[j]! + SIZE.gapX;
    const col = buildList(l.steps, l.path, colCx, columnsY);
    nodes.push(...col.nodes);
    // A case or lane shows its name on the edge into it; the else of a branch is just "else".
    edges.push(...col.edges, edge(head, col.entry, { list: l.path, index: 0 }, l.name || undefined), edge(col.exit, join, { list: l.path, index: l.steps.length }, undefined, lastPath(l.steps, l.path)));
  });
  if (lists.length === 0) edges.push(edge(head, join));
  nodes.push(node(join, 'join', cx, y + size.height - SIZE.join.height, SIZE.join, { path }));
  return { nodes, edges, entry: head, exit: join, height: size.height };
}

/**
 * Turns a definition into React Flow nodes and edges, top to bottom: the triggers, the condition
 * when `if` is set, the steps, then the finally section. Positions are absolute; a repeat is a
 * frame node behind its children. Every edge that stands for a gap between steps carries the slot
 * a step added there would take, and an empty list is one placeholder node holding its slot.
 */
export function layoutDefinition(def: WorkflowDefinition): Layout {
  const triggers = def.triggers ?? [];
  const steps = def.steps ?? [];
  const finallySteps = def.finally ?? [];

  const triggersWidth = Math.max(1, triggers.length) * SIZE.trigger.width + SIZE.gapX * Math.max(0, triggers.length - 1);
  // x = 0 is the middle of the flow, so nodes stay in place when it gets wider.
  const cx = 0;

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

  const main = buildList(steps, 'steps', cx, y);
  nodes.push(...main.nodes);
  edges.push(...main.edges, ...tail.map((s) => edge(s, main.entry, { list: 'steps', index: 0 }, undefined, entering)));
  y += main.height + SIZE.gapY;
  nodes.push(node('end:steps', 'end', cx, y, SIZE.end));
  edges.push(edge(main.exit, 'end:steps', { list: 'steps', index: steps.length }, undefined, lastPath(steps, 'steps')));
  y += SIZE.end.height;

  // The finally section always shows, empty too, so its steps can be added.
  y += SIZE.sectionGap;
  nodes.push(node('section:finally', 'section', cx, y, SIZE.section, { path: 'finally' }));
  y += SIZE.section.height + SIZE.gapY;
  const fin = buildList(finallySteps, 'finally', cx, y);
  nodes.push(...fin.nodes);
  edges.push(...fin.edges, edge('section:finally', fin.entry, { list: 'finally', index: 0 }, undefined, 'run'));
  y += fin.height + SIZE.gapY;
  nodes.push(node('end:finally', 'end', cx, y, SIZE.end));
  edges.push(edge(fin.exit, 'end:finally', { list: 'finally', index: finallySteps.length }, undefined, lastPath(finallySteps, 'finally')));
  y += SIZE.end.height;

  return { nodes, edges };
}
