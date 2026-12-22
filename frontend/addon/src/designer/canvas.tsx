import { Background, ConnectionLineType, Controls, type EdgeTypes, type NodeTypes, type OnConnectEnd, type OnInit, type OnNodesChange, Position, ReactFlow, type ReactFlowInstance } from '@xyflow/react';
import baseCss from '@xyflow/react/dist/base.css?inline';
import { type ReactNode, useEffect, useMemo, useRef } from 'react';

import { CONTAINER_TEXT, runsInContainer, titleOf, triggerTitle } from './catalog';
import { useDesigner } from './context';
import type { Layout } from './layout';
import { triggerState } from './live';
import { moveOnto, slotAfter, stepAt, triggerIndexOf } from './model';
import { stateText } from './run-overlay';
import { ConditionNode, EndNode, FrameNode, JoinNode, SectionNode, SlotEdge, SlotNode, StepNode, TriggerNode, TriggerSlotNode } from './nodes';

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

/** Below this the node text is too small to read, so a long flow starts at its top instead of shrinking further. */
const MIN_START_ZOOM = 0.75;
const MARGIN = 32;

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

/** The key a node selects: a step path, `triggers[i]` or `if`. */
const keyOf = (node: { data: { kind: string; path?: string } }): string | undefined =>
  node.data.kind === 'condition' ? 'if' : node.data.kind === 'section' || node.data.kind === 'frame' ? undefined : node.data.path;

const STEP_KINDS = new Set(['step', 'repeat', 'branch', 'parallel']);

/** `tools` is drawn over the canvas, top left, and is the floating tool set of an editor. */
export default function Canvas({ layout, tools }: { layout: Layout; tools?: ReactNode }) {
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
      const key = keyOf(n);
      const step = n.data.kind === 'step' || n.data.kind === 'repeat' || n.data.kind === 'branch' || n.data.kind === 'parallel' ? stepAt(def, n.data.path ?? '') : undefined;
      const named = step ? `${titleOf(catalog, step).title}${step.id ? ` ${step.id}` : ''}${runsInContainer(catalog, step) ? `, ${CONTAINER_TEXT.toLowerCase()}` : ''}${run ? `, ${stateText(run.rowOf(n.data.path ?? '')?.state)}` : ''}` : n.data.kind === 'trigger' ? triggerLabel(n.data.path) : n.data.kind === 'condition' ? 'Only when' : undefined;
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
      if (node) actions.select(keyOf(node));
    }
  };
  // A line let go over the pane ends in a click on the pane, which must not clear what the release just did.
  const connectedAt = useRef(0);
  // Releasing is judged by where the pointer is, not by handles: a step's card is the target, and its only
  // target handle is a point at its top. `to` is the pointer in flow coordinates, since no handle is a valid end.
  const onConnectEnd: OnConnectEnd = (_event, state) => {
    connectedAt.current = Date.now();
    const source = layout.nodes.find((n) => n.id === state.fromNode?.id);
    const key = source && keyOf(source);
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
  // The whole flow, centred, at most at full size. fitView gives no room above the first nodes, and a flow too long to
  // read fitted whole starts at its top at the smallest readable zoom instead. Done once, when the box and the nodes
  // first have a size: the lazy canvas can initialise before its box is laid out.
  const fit = () => {
    const rect = box.current?.getBoundingClientRect();
    const nodes = layout.nodes;
    if (fitted.current || !flow.current || !rect || rect.width === 0 || rect.height === 0 || nodes.length === 0) return;
    const left = Math.min(...nodes.map((n) => n.position.x));
    const top = Math.min(...nodes.map((n) => n.position.y));
    const right = Math.max(...nodes.map((n) => n.position.x + (n.width ?? 0)));
    const bottom = Math.max(...nodes.map((n) => n.position.y + (n.height ?? 0)));
    const zoom = Math.max(MIN_START_ZOOM, Math.min(1, (rect.width - 2 * MARGIN) / (right - left), (rect.height - 2 * MARGIN) / (bottom - top)));
    const height = (bottom - top) * zoom;
    const y = height + 2 * MARGIN <= rect.height ? (rect.height - height) / 2 - top * zoom : MARGIN - top * zoom;
    fitted.current = true;
    void flow.current.setViewport({ zoom, x: (rect.width - (right - left) * zoom) / 2 - left * zoom, y });
  };
  const onInit: OnInit = (instance) => {
    flow.current = instance;
    fit();
  };
  useEffect(fit, [layout.nodes]);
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
