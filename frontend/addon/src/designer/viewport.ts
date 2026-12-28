import type { Viewport } from '@xyflow/react';

import { type FlowNode, type Layout, nodeKey } from './layout';

// Geometry of the canvas view, kept free of the DOM for the tests. A viewport maps a flow coordinate to a
// screen one as `at * zoom + offset`.

interface Size {
  width: number;
  height: number;
}

interface Bounds {
  left: number;
  top: number;
  right: number;
  bottom: number;
}

const MARGIN = 32;
/** The smallest zoom at which the whole flow is shown at once. */
const WHOLE_ZOOM = 0.9;
/** The smallest zoom to start at. Below it the cards' second line is too small to read. */
const MIN_START_ZOOM = 0.75;
/** Space kept around a node moved into view. The left leaves room for the floating tools. */
const EDGE = { left: 60, top: 24, right: 24, bottom: 24 } as const;

function boundsOf(nodes: readonly FlowNode[]): Bounds {
  return {
    left: Math.min(...nodes.map((n) => n.position.x)),
    top: Math.min(...nodes.map((n) => n.position.y)),
    right: Math.max(...nodes.map((n) => n.position.x + (n.width ?? 0))),
    bottom: Math.max(...nodes.map((n) => n.position.y + (n.height ?? 0))),
  };
}

/**
 * The first view of a flow: all of it, centred, when that is readable. Otherwise it starts at the top and
 * shrinks only to fit the width.
 */
export function startViewport(box: Size, nodes: readonly FlowNode[]): Viewport {
  const b = boundsOf(nodes);
  const across = (box.width - 2 * MARGIN) / (b.right - b.left);
  const down = (box.height - 2 * MARGIN) / (b.bottom - b.top);
  const whole = Math.min(across, down) >= WHOLE_ZOOM;
  const zoom = whole ? Math.min(1, across, down) : Math.min(1, Math.max(MIN_START_ZOOM, across));
  return {
    zoom,
    x: box.width / 2 - ((b.left + b.right) / 2) * zoom,
    y: whole ? box.height / 2 - ((b.top + b.bottom) / 2) * zoom : MARGIN - b.top * zoom,
  };
}

/** The offset that brings lo..hi between from and to with the least movement. */
function nudge(offset: number, lo: number, hi: number, from: number, to: number): number {
  if (lo + offset < from || hi - lo > to - from) return from - lo;
  return hi + offset > to ? to - hi : offset;
}

/**
 * The view moved just enough to show the node with this key, at the same zoom; undefined when it already
 * shows. `whole` includes what the node contains (a branch's arms) as far as it fits. `cover` is the box of
 * something floating over the canvas, in screen coordinates, to keep the node clear of.
 */
export function viewWith(view: Viewport, box: Size, layout: Layout, key: string, { whole = false, cover }: { whole?: boolean; cover?: Bounds } = {}): Viewport | undefined {
  const node = layout.nodes.find((n) => nodeKey(n) === key);
  if (!node) return undefined;
  const inside = (path: string | undefined) => path !== undefined && (path === key || path.startsWith(`${key}.`));
  const card = boundsOf([node]);
  const all = whole ? boundsOf([node, ...layout.nodes.filter((n) => inside(n.data.path) || inside(n.data.slot?.list))]) : card;
  const z = view.zoom;
  const across = (all.right - all.left) * z <= box.width - EDGE.left - EDGE.right ? all : card;
  const x = nudge(view.x, across.left * z, across.right * z, EDGE.left, box.width - EDGE.right);
  const covered = cover && card.left * z + x < cover.right && card.right * z + x > cover.left;
  const top = covered ? cover.bottom + EDGE.top / 2 : EDGE.top;
  const down = (all.bottom - all.top) * z <= box.height - top - EDGE.bottom ? all : card;
  const y = nudge(view.y, down.top * z, down.bottom * z, top, box.height - EDGE.bottom);
  return x === view.x && y === view.y ? undefined : { x, y, zoom: z };
}

/** What the canvas looks at and what is selected, kept while the canvas itself is not mounted. */
interface Look {
  selected?: string;
  /** With the width of the box, to keep the same middle when that changes. */
  viewport?: Viewport & { width: number };
}

/**
 * Held above the editor, since a save remounts it and the YAML view unmounts the canvas. A save carries it
 * over to the new version. Any other version starts fresh, because the same paths may be different steps.
 */
export function lookMemory() {
  let look: Look = {};
  let version: number | undefined;
  return {
    read: () => look,
    write: (part: Look) => {
      look = { ...look, ...part };
    },
    carryTo: (next: number) => {
      version = next;
    },
    open: (current: number) => {
      if (version !== current) look = {};
      version = current;
    },
  };
}

export type LookMemory = ReturnType<typeof lookMemory>;
