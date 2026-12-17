import { BaseEdge, EdgeLabelRenderer, getSmoothStepPath, Handle, type EdgeProps, type NodeProps, Position } from '@xyflow/react';
import { CircleAlertIcon, PlusIcon } from 'lucide-react';
import type { DragEvent, ReactNode } from 'react';

import type { Condition } from '../api/types';
import { eventOf, matchWords, switchedOff, titleOf } from './catalog';
import { DRAG_TYPE, useDesigner } from './context';
import { NamedIcon } from './icons';
import type { FlowData, FlowEdge, FlowNode, Slot } from './layout';
import { repositoryOf, stepAt } from './model';
import { StateMark } from './run-overlay';

// Inline, because base.css sizes handles and the shell's styles must not be fought with !important.
const HANDLE_STYLE = { width: 1, height: 1, minWidth: 0, minHeight: 0, border: 0, background: 'transparent' } as const;

function Handles() {
  return (
    <>
      <Handle type="target" position={Position.Top} isConnectable={false} style={HANDLE_STYLE} />
      <Handle type="source" position={Position.Bottom} isConnectable={false} style={HANDLE_STYLE} />
    </>
  );
}

function Card({ selected, dimmed, problems, children, className = '', ...rest }: { selected: boolean; dimmed?: boolean; problems?: number; children: ReactNode; className?: string } & Record<string, unknown>) {
  return (
    <div
      {...rest}
      className={`${className} oas:relative oas:flex oas:h-full oas:w-full oas:items-center oas:gap-2 oas:rounded-lg oas:border oas:bg-card oas:px-3 oas:text-card-foreground oas:shadow-xs ${
        selected ? 'oas:ring-2 oas:ring-ring' : ''
      } ${dimmed ? 'oas:opacity-55' : ''} ${problems ? 'oas:border-destructive' : ''}`}
    >
      {children}
      {problems ? (
        <span className="oas:absolute oas:-top-2 oas:-right-2 oas:flex oas:size-5 oas:items-center oas:justify-center oas:rounded-full oas:bg-destructive oas:text-destructive-foreground" role="img" aria-label={`${problems} ${problems === 1 ? 'problem' : 'problems'}`}>
          <CircleAlertIcon className="oas:size-3.5" aria-hidden />
        </span>
      ) : null}
    </div>
  );
}

function Label({ title, subtitle }: { title: string; subtitle?: string }) {
  return (
    <span className="oas:min-w-0 oas:flex-1">
      <span className="oas:block oas:truncate oas:text-sm oas:font-medium">{title}</span>
      {subtitle ? <span className="oas:block oas:truncate oas:text-xs oas:text-muted-foreground">{subtitle}</span> : null}
    </span>
  );
}

export function StepNode({ data }: NodeProps<FlowNode>) {
  const { def, catalog, problems, selected, readOnly, run } = useDesigner();
  const path = data.path ?? '';
  const step = stepAt(def, path);
  if (!step) return null;
  const t = titleOf(catalog, step);
  const placed = problems.byNode.get(path);
  const draggable = !readOnly;
  return (
    <>
      <Handles />
      <Card
        selected={selected === path}
        dimmed={switchedOff(def, step)}
        problems={placed?.length}
        draggable={draggable}
        onDragStart={(e: DragEvent) => {
          e.dataTransfer.setData(DRAG_TYPE, path);
          e.dataTransfer.effectAllowed = 'move';
        }}
        className="nodrag nopan"
      >
        <NamedIcon name={t.icon} className="oas:size-4 oas:shrink-0 oas:text-muted-foreground" />
        <Label title={t.title} subtitle={step.id ? `${step.id}${t.subtitle ? ` - ${t.subtitle}` : ''}` : t.subtitle} />
        {run ? <StateMark state={run.rowOf(path)?.state} extra={step.repeat && run.roundsOf(path) > 0 ? `${run.roundsOf(path)}x` : undefined} /> : null}
      </Card>
    </>
  );
}

/** `connection:owner/name` as people say it: the name on the forge. */
export const repositoryName = (ref: string): string => ref.slice(ref.indexOf(':') + 1);

export function TriggerNode({ data }: NodeProps<FlowNode>) {
  const { def, catalog, problems, selected } = useDesigner();
  const path = data.path ?? '';
  const trigger = def.triggers?.[Number(/\[(\d+)\]/.exec(path)?.[1])];
  if (!trigger) return null;
  const repository = repositoryOf(trigger);
  if (repository) {
    const names = repository.repositories.map(repositoryName);
    const events = repository.events.map((m) => matchWords(catalog, m));
    return (
      <>
        <Handles />
        <Card selected={selected === path} problems={problems.byNode.get(path)?.length}>
          <NamedIcon name="folder-git-2" className="oas:size-4 oas:shrink-0 oas:self-start oas:mt-3 oas:text-muted-foreground" />
          <span className="oas:min-w-0 oas:flex-1">
            <span className="oas:block oas:truncate oas:text-sm oas:font-medium">Repository</span>
            <span className={`oas:block oas:truncate oas:text-xs ${names.length === 0 ? 'oas:text-destructive' : ''}`} title={names.join(', ')}>
              {names.length === 0 ? 'Choose a repository' : names.join(', ')}
            </span>
            <span className="oas:block oas:truncate oas:text-xs oas:text-muted-foreground" title={events.join(', ')}>
              {events.length === 0 ? 'Choose what starts a run' : events.join(', ')}
            </span>
          </span>
        </Card>
      </>
    );
  }
  const event = eventOf(catalog, trigger.event);
  return (
    <>
      <Handles />
      <Card selected={selected === path} problems={problems.byNode.get(path)?.length}>
        <NamedIcon name={event?.icon ?? 'zap'} className="oas:size-4 oas:shrink-0 oas:text-muted-foreground" />
        <Label title={event?.title ?? trigger.event ?? 'Trigger'} subtitle={trigger.id ?? (event ? undefined : 'Unknown trigger')} />
      </Card>
    </>
  );
}

function summary(c: Condition): string {
  if (c.ask) return `Asks: ${c.ask}`;
  if (c.all) return `All of ${c.all.length} checks`;
  if (c.any) return `Any of ${c.any.length} checks`;
  if (c.not) return 'Not ...';
  return c.field ?? 'Condition';
}

export function ConditionNode() {
  const { def, problems, selected } = useDesigner();
  return (
    <>
      <Handles />
      <Card selected={selected === 'if'} problems={problems.byNode.get('if')?.length}>
        <NamedIcon name="filter" className="oas:size-4 oas:shrink-0 oas:text-muted-foreground" />
        <Label title="Only when" subtitle={def.if ? summary(def.if) : ''} />
      </Card>
    </>
  );
}

export function SectionNode() {
  return (
    <div className="oas:flex oas:h-full oas:items-center oas:justify-center oas:text-xs oas:font-medium oas:tracking-wide oas:text-muted-foreground">
      <Handle type="source" position={Position.Bottom} isConnectable={false} style={HANDLE_STYLE} />
      After the run ends (finally)
    </div>
  );
}

export function EndNode() {
  return (
    <>
      <Handles />
      <div className="oas:flex oas:h-full oas:items-center oas:justify-center oas:rounded-full oas:border oas:bg-muted oas:text-xs oas:text-muted-foreground">End</div>
    </>
  );
}

export function JoinNode() {
  return (
    <>
      <Handles />
      <div className="oas:size-full oas:rounded-full oas:border oas:bg-muted" />
    </>
  );
}

export function FrameNode() {
  return <div className="oas:size-full oas:rounded-xl oas:border oas:border-dashed oas:bg-muted/30" />;
}

function useSlotButton(slot: Slot | undefined) {
  const { actions, readOnly } = useDesigner();
  if (!slot || readOnly) return undefined;
  const words = actions.describe(slot);
  return {
    label: `Add a step ${words}`,
    onClick: () => actions.add(slot),
    onDragOver: (e: DragEvent) => {
      if (e.dataTransfer.types.includes(DRAG_TYPE)) e.preventDefault();
    },
    onDrop: (e: DragEvent) => {
      const from = e.dataTransfer.getData(DRAG_TYPE);
      if (from) {
        e.preventDefault();
        actions.drop(from, slot);
      }
    },
  };
}

// React Flow switches pointer events off on nodes nobody can select, which these are, so the
// placeholder buttons switch them on again for themselves.
export function SlotNode({ data }: NodeProps<FlowNode>) {
  const button = useSlotButton(data.slot);
  const { readOnly } = useDesigner();
  return (
    <>
      <Handles />
      <button
        type="button"
        disabled={!button}
        aria-label={button?.label ?? 'Empty'}
        onClick={button?.onClick}
        onDragOver={button?.onDragOver}
        onDrop={button?.onDrop}
        className="nodrag nopan oas:pointer-events-auto oas:flex oas:size-full oas:items-center oas:justify-center oas:gap-1 oas:rounded-lg oas:border oas:border-dashed oas:text-sm oas:text-muted-foreground oas:enabled:hover:bg-accent oas:focus-visible:ring-2 oas:focus-visible:ring-ring"
      >
        {readOnly ? 'No steps' : (
          <>
            <PlusIcon className="oas:size-4" aria-hidden /> Add a step
          </>
        )}
      </button>
    </>
  );
}

export function TriggerSlotNode({ data }: NodeProps<FlowNode>) {
  const { actions, readOnly } = useDesigner();
  const slot = data.slot as Slot;
  return (
    <button
      type="button"
      disabled={readOnly}
      aria-label="Add a trigger"
      onClick={() => actions.add(slot)}
      className="nodrag nopan oas:pointer-events-auto oas:flex oas:size-full oas:items-center oas:justify-center oas:gap-1 oas:rounded-lg oas:border oas:border-dashed oas:text-sm oas:text-muted-foreground oas:enabled:hover:bg-accent"
    >
      <Handle type="source" position={Position.Bottom} isConnectable={false} style={HANDLE_STYLE} />
      <PlusIcon className="oas:size-4" aria-hidden /> Add a trigger
    </button>
  );
}

export function SlotEdge({ id, sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, label, data }: EdgeProps<FlowEdge>) {
  const [path, midX, midY] = getSmoothStepPath({ sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, borderRadius: 12 });
  const slot = data?.slot;
  // An arm's name and its plus sit right above the arm's first step, so it is clear which arm they belong to.
  const x = label ? targetX : midX;
  const y = label ? targetY - 16 : midY;
  const button = useSlotButton(slot);
  return (
    <>
      <BaseEdge id={id} path={path} />
      <EdgeLabelRenderer>
        <div style={{ transform: `translate(-50%, -50%) translate(${x}px, ${y}px)`, pointerEvents: 'all', zIndex: 2 }} className="nodrag nopan oas:absolute oas:flex oas:items-center oas:gap-1">
          {label ? <span className="oas:rounded-sm oas:bg-background oas:px-1 oas:text-xs oas:text-muted-foreground">{label}</span> : null}
          {button ? (
            <button
              type="button"
              aria-label={button.label}
              title={button.label}
              onClick={button.onClick}
              onDragOver={button.onDragOver}
              onDrop={button.onDrop}
              className="oas:flex oas:size-5 oas:items-center oas:justify-center oas:rounded-full oas:border oas:bg-background oas:text-muted-foreground oas:hover:bg-accent oas:hover:text-foreground oas:focus-visible:ring-2 oas:focus-visible:ring-ring"
            >
              <PlusIcon className="oas:size-3" aria-hidden />
            </button>
          ) : null}
        </div>
      </EdgeLabelRenderer>
    </>
  );
}

export type { FlowData };
