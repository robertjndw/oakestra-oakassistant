import { Background, ConnectionLineType, Controls, type EdgeTypes, type NodeTypes, type OnConnectEnd, type OnInit, type OnNodesChange, Position, ReactFlow, type ReactFlowInstance } from '@xyflow/react';
import baseCss from '@xyflow/react/dist/base.css?inline';
import { type ReactNode, type Ref, useEffect, useEffectEvent, useImperativeHandle, useMemo, useRef } from 'react';

import { conditionWords, CONTAINER_TEXT, isFilter, runsInContainer, titleOf, triggerTitle } from './catalog';
import { useDesigner } from './context';
import { type Layout, nodeKey } from './layout';
import { triggerState } from './live';
import { moveOnto, slotAfter, stepAt, triggerIndexOf } from './model';
import { stateText } from './run-overlay';
import { ConditionNode, EndNode, FrameNode, JoinNode, SectionNode, SlotEdge, SlotNode, StepNode, TriggerNode, TriggerSlotNode } from './nodes';
import { type LookMemory, startViewport, viewWith } from './viewport';

// base.css picks its dark colours with light-dark(), which follows the operating system. The
// dashboard switches themes with a class on an ancestor, so the variables are pointed at its tokens.
// The build rejects unprefixed class selectors in emitted CSS, so both sheets are rendered as text:
// every rule of base.css is scoped to .react-flow.
const THEME_CSS = `
.react-flow {
  --xy-edge-stroke: var(--border);
  --xy-edge-stroke-selected: var(--muted-foreground);
  --xy-background-color: var(--background);
  --xy-background-pattern-dots-color: var(--border);
  --xy-node-color: var(--foreground);
  --xy-node-border: 1px solid var(--border);
  --xy-handle-background-color: var(--muted-foreground);
  --xy-attribution-background-color: transparent;
  --xy-connectionline-stroke: var(--ring);
  --xy-connectionline-stroke-width: 1.5;
}
.react-flow__node:focus-visible { outline: 2px solid var(--ring); outline-offset: 3px; border-radius: 0.5rem; }
.react-flow__edge-path { stroke-width: 1.5; }
.react-flow__handle.source.connectable { z-index: 1; }
.react-flow__handle.source.connectable::after {
  content: '';
  position: absolute;
  left: 50%;
  top: 50%;
  width: 10px;
  height: 10px;
  box-sizing: border-box;
  transform: translate(-50%, -50%);
  border-radius: 9999px;
  border: 1.5px solid var(--muted-foreground);
  background: var(--background);
  transition: width 120ms, height 120ms, border-color 120ms;
}
.react-flow__handle.source.connectable:hover::after,
.react-flow__handle.source.connectingfrom::after {
  width: 14px;
  height: 14px;
  border-color: var(--ring);
}
`;

const NODE_TYPES: NodeTypes = {
  trigger: TriggerNode,
  trigger_slot: TriggerSlotNode,
  condition: ConditionNode,
  step: StepNode,
  repeat: StepNode,
  branch: StepNode,
  parallel: StepNode,
  join: JoinNode,
  end: EndNode,
  slot: SlotNode,
  section: SectionNode,
  frame: FrameNode,
};

const EDGE_TYPES: EdgeTypes = { smoothstep: SlotEdge };

// React Flow's default text tells screen readers that the arrow keys move nodes, which they do not here. Which of the
// two it uses does not depend on whether the flow can be edited, so both get the same text.
const nodeHelp = (text: string) => ({ 'node.a11yDescription.default': text, 'node.a11yDescription.keyboardDisabled': text });
const EDIT_HELP = nodeHelp('Press Enter or Space to show the details. Delete removes it, Alt and the up or down arrow move a step, Control D duplicates it, and Insert adds a step after it.');
const READ_HELP = nodeHelp('Press Enter or Space to show the details.');

const STEP_KINDS = new Set(['step', 'repeat', 'branch', 'parallel']);

export interface CanvasHandle {
  /** Pans just enough to show a node; see `viewWith` for `whole` and `cover`. */
  reveal: (key: string, options?: { whole?: boolean; cover?: Element | null }) => void;
  /** Puts the keyboard focus on a node; false when there is none with this key. */
  focus: (key: string | undefined) => boolean;
}

/** `tools` is drawn over the canvas, top left, and is the floating tool set of an editor. */
export default function Canvas({ layout, tools, memory, ref }: { layout: Layout; tools?: ReactNode; /** Keeps the last view across mounts. */ memory?: LookMemory; ref?: Ref<CanvasHandle> }) {
  const { def, catalog, selected, actions, run, readOnly, marks, live } = useDesigner();
  const editable = !readOnly && !run;
  const nodes = useMemo(() => {
    const triggerLabel = (path: string | undefined) => {
      const index = triggerIndexOf(path) ?? -1;
      const t = def.triggers?.[index];
      if (!t) return 'Trigger';
      const state = triggerState(t, index, live);
      return `${triggerTitle(catalog, t)} trigger${state ? `, ${state}` : ''}`;
    };
    return layout.nodes.map((n) => {
      const key = nodeKey(n);
      const step = n.data.kind === 'step' || n.data.kind === 'repeat' || n.data.kind === 'branch' || n.data.kind === 'parallel' ? stepAt(def, n.data.path ?? '') : undefined;
      const named = step ? `${titleOf(catalog, step).title}${step.id ? ` ${step.id}` : ''}${runsInContainer(catalog, step) ? `, ${CONTAINER_TEXT.toLowerCase()}` : ''}${step.if && !isFilter(step) ? `, only if ${conditionWords(step.if)}` : ''}${run ? `, ${stateText(run.rowOf(n.data.path ?? '')?.state)}` : ''}` : n.data.kind === 'trigger' ? triggerLabel(n.data.path) : n.data.kind === 'condition' ? 'Only when' : undefined;
      const mark = key !== undefined ? marks?.get(key) : undefined;
      const ariaLabel = named && mark ? `${named}, ${mark} by the assistant` : named;
      const interactive = key !== undefined;
      // Handles are given up front so edges (and their plus buttons) exist before anything is measured.
      const handles = [
        { type: 'target' as const, position: Position.Top, x: (n.width ?? 0) / 2, y: 0, width: 1, height: 1 },
        { type: 'source' as const, position: Position.Bottom, x: (n.width ?? 0) / 2, y: n.height ?? 0, width: 1, height: 1 },
      ];
      // The slot right after the node, where a line pulled out of its handle puts a step; nodes without one show no handle.
      const after = editable && key !== undefined ? slotAfter(def, layout.edges, key) : undefined;
      return { ...n, data: { ...n.data, after }, handles, selected: key !== undefined && key === selected, ariaLabel, selectable: interactive, focusable: interactive, draggable: false, connectable: after !== undefined, deletable: false };
    });
  }, [layout.nodes, layout.edges, def, catalog, selected, run, editable, marks, live]);
  const onNodesChange: OnNodesChange = (changes) => {
    for (const c of changes.getByType('select')) {
      if (!c.selected) continue;
      const node = layout.nodes.find((n) => n.id === c.id);
      if (node) actions.select(nodeKey(node));
    }
  };
  // A line let go over the pane ends in a click on the pane, which must not clear what the release just did.
  const connectedAt = useRef(0);
  // Releasing is judged by where the pointer is, not by handles: a step's card is the target, and its only
  // target handle is a point at its top. `to` is the pointer in flow coordinates, since no handle is a valid end.
  const onConnectEnd: OnConnectEnd = (_event, state) => {
    connectedAt.current = Date.now();
    const source = layout.nodes.find((n) => n.id === state.fromNode?.id);
    const key = source && nodeKey(source);
    const slot = key !== undefined && editable ? slotAfter(def, layout.edges, key) : undefined;
    const point = state.to;
    if (!slot || !point) return;
    const hit = layout.nodes.find((n) => n.data.kind !== 'frame' && point.x >= n.position.x && point.x <= n.position.x + (n.width ?? 0) && point.y >= n.position.y && point.y <= n.position.y + (n.height ?? 0));
    if (!hit) return actions.add(slot);
    const path = hit.data.path;
    if (!STEP_KINDS.has(hit.data.kind) || !path || path === key) return;
    if (moveOnto(def, path, slot)) actions.drop(path, slot);
  };
  const box = useRef<HTMLDivElement>(null);
  const flow = useRef<ReactFlowInstance>(undefined);
  const fitted = useRef(false);
  // React Flow's fitView shrinks a long flow until nobody can read it. Done once, when the box and the nodes first have
  // a size: the lazy canvas can initialise before its box is laid out.
  const fit = () => {
    const rect = box.current?.getBoundingClientRect();
    if (fitted.current || !flow.current || !rect || rect.width === 0 || rect.height === 0 || layout.nodes.length === 0) return;
    fitted.current = true;
    const kept = memory?.read().viewport;
    void flow.current.setViewport(kept ? { zoom: kept.zoom, x: kept.x + (rect.width - kept.width) / 2, y: kept.y } : startViewport(rect, layout.nodes));
  };
  const onInit: OnInit = (instance) => {
    flow.current = instance;
    fit();
  };
  useEffect(fit, [layout.nodes, memory]);
  // Keeps the middle in place when the box changes width.
  const seenWidth = useRef(0);
  const onWidth = useEffectEvent((width: number) => {
    const before = seenWidth.current;
    if (width === 0 || width === before) return;
    seenWidth.current = width;
    if (!fitted.current) return fit();
    if (before === 0 || !flow.current) return;
    const view = flow.current.getViewport();
    void flow.current.setViewport({ ...view, x: view.x + (width - before) / 2 });
  });
  useEffect(() => {
    if (!box.current) return;
    const observer = new ResizeObserver(([entry]) => entry && onWidth(entry.contentRect.width));
    observer.observe(box.current);
    return () => observer.disconnect();
  }, []);
  useImperativeHandle(ref, () => ({
    reveal: (key, { whole, cover } = {}) => {
      const rect = box.current?.getBoundingClientRect();
      if (!rect || rect.width === 0 || !flow.current) return;
      const over = cover?.getBoundingClientRect();
      const next = viewWith(flow.current.getViewport(), rect, layout, key, {
        whole,
        cover: over && { left: over.left - rect.left, right: over.right - rect.left, top: over.top - rect.top, bottom: over.bottom - rect.top },
      });
      if (next) void flow.current.setViewport(next);
    },
    focus: (key) => {
      const id = key === undefined ? undefined : layout.nodes.find((n) => nodeKey(n) === key)?.id;
      const node = id === undefined ? undefined : [...(box.current?.querySelectorAll<HTMLElement>('.react-flow__node') ?? [])].find((n) => n.dataset.id === id);
      node?.focus({ preventScroll: true });
      return !!node;
    },
  }));
  return (
    <div ref={box} className="oas:size-full">
      <style>{baseCss}</style>
      <style>{THEME_CSS}</style>
      <ReactFlow
        nodes={nodes}
        edges={layout.edges}
        nodeTypes={NODE_TYPES}
        edgeTypes={EDGE_TYPES}
        onNodesChange={onNodesChange}
        onPaneClick={() => {
          if (Date.now() - connectedAt.current < 300) return;
          actions.popup?.(undefined);
          actions.select(undefined);
        }}
        onNodeClick={() => actions.popup?.(undefined)}
        onMoveStart={() => actions.popup?.(undefined)}
        onMoveEnd={(_event, view) => memory?.write({ viewport: { ...view, width: box.current?.clientWidth ?? 0 } })}
        ariaLabelConfig={editable ? EDIT_HELP : READ_HELP}
        nodesDraggable={false}
        elevateNodesOnSelect={false}
        elevateEdgesOnSelect={false}
        nodesConnectable={editable}
        connectOnClick={false}
        onConnectEnd={onConnectEnd}
        connectionLineType={ConnectionLineType.SmoothStep}
        edgesFocusable={false}
        zoomOnDoubleClick={false}
        deleteKeyCode={null}
        minZoom={0.2}
        onInit={onInit}
      >
        <Background />
        <Controls showInteractive={false} />
        {tools}
      </ReactFlow>
    </div>
  );
}
