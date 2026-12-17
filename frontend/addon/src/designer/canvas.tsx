import { Background, Controls, type EdgeTypes, type NodeTypes, type OnInit, type OnNodesChange, Position, ReactFlow } from '@xyflow/react';
import baseCss from '@xyflow/react/dist/base.css?inline';
import { useMemo, useRef } from 'react';

import { titleOf, triggerTitle } from './catalog';
import { useDesigner } from './context';
import type { Layout } from './layout';
import { stepAt } from './model';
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
}
.react-flow__edge-path { stroke-width: 1.5; }
`;

const START_NODES = 8;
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

export default function Canvas({ layout }: { layout: Layout }) {
  const { def, catalog, selected, actions, run } = useDesigner();
  const nodes = useMemo(() => {
    const triggerLabel = (path: string | undefined) => {
      const t = def.triggers?.[Number(/\[(\d+)\]/.exec(path ?? '')?.[1])];
      return t ? `${triggerTitle(catalog, t)} trigger` : 'Trigger';
    };
    return layout.nodes.map((n) => {
      const key = keyOf(n);
      const step = n.data.kind === 'step' || n.data.kind === 'repeat' || n.data.kind === 'branch' || n.data.kind === 'parallel' ? stepAt(def, n.data.path ?? '') : undefined;
      const ariaLabel = step ? `${titleOf(catalog, step).title}${step.id ? ` ${step.id}` : ''}${run ? `, ${stateText(run.rowOf(n.data.path ?? '')?.state)}` : ''}` : n.data.kind === 'trigger' ? triggerLabel(n.data.path) : n.data.kind === 'condition' ? 'Condition' : undefined;
      const interactive = key !== undefined;
      // Handles are given up front so edges (and their plus buttons) exist before anything is measured.
      const handles = [
        { type: 'target' as const, position: Position.Top, x: (n.width ?? 0) / 2, y: 0, width: 1, height: 1 },
        { type: 'source' as const, position: Position.Bottom, x: (n.width ?? 0) / 2, y: n.height ?? 0, width: 1, height: 1 },
      ];
      return { ...n, handles, selected: key !== undefined && key === selected, ariaLabel, selectable: interactive, focusable: interactive, draggable: false, connectable: false, deletable: false };
    });
  }, [layout.nodes, def, catalog, selected, run]);
  const onNodesChange: OnNodesChange = (changes) => {
    for (const c of changes.getByType('select')) {
      if (!c.selected) continue;
      const node = layout.nodes.find((n) => n.id === c.id);
      if (node) actions.select(keyOf(node));
    }
  };
  const box = useRef<HTMLDivElement>(null);
  // fitView gave no room above the first nodes, and a long flow fitted whole is unreadable. So the view starts at the
  // top, on the first few nodes, centred, with a margin all round and never smaller than text can be read at.
  const onInit: OnInit = (flow) => {
    const rect = box.current?.getBoundingClientRect();
    const first = layout.nodes.slice(0, START_NODES);
    if (!rect || rect.width === 0 || rect.height === 0 || first.length === 0) return;
    const left = Math.min(...first.map((n) => n.position.x));
    const top = Math.min(...first.map((n) => n.position.y));
    const right = Math.max(...first.map((n) => n.position.x + (n.width ?? 0)));
    const bottom = Math.max(...first.map((n) => n.position.y + (n.height ?? 0)));
    const zoom = Math.max(MIN_START_ZOOM, Math.min(1, (rect.width - 2 * MARGIN) / (right - left), (rect.height - 2 * MARGIN) / (bottom - top)));
    void flow.setViewport({ zoom, x: (rect.width - (right - left) * zoom) / 2 - left * zoom, y: MARGIN - top * zoom });
  };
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
        onPaneClick={() => actions.select(undefined)}
        nodesDraggable={false}
        elevateNodesOnSelect={false}
        elevateEdgesOnSelect={false}
        nodesConnectable={false}
        edgesFocusable={false}
        zoomOnDoubleClick={false}
        deleteKeyCode={null}
        minZoom={0.2}
        onInit={onInit}
      >
        <Background />
        <Controls showInteractive={false} />
      </ReactFlow>
    </div>
  );
}
