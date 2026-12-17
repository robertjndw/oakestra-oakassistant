import { BaseEdge, EdgeLabelRenderer, getSmoothStepPath, Handle, type EdgeProps, type NodeProps, Position } from '@xyflow/react';
import { CircleAlertIcon, PlusIcon } from 'lucide-react';
import type { DragEvent, ReactNode } from 'react';

import type { Condition, Trigger, WorkflowStep } from '../api/types';
import { conditionWords, eventOf, isFilter, matchWords, switchedOff, titleOf, triggerTitle } from './catalog';
import { DRAG_TYPE, useDesigner } from './context';
import { outputsOf, triggerData } from './data';
import { DataFooter, FooterNote, stepChips, triggerChips } from './data-chips';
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

/** The card every trigger, condition and step is drawn as: one size, three rows, nothing that can grow it. */
function Card({
  selected,
  dimmed,
  problems,
  icon,
  title,
  subtitle,
  subtitleTitle,
  subtitleTone,
  aside,
  footer,
  className = '',
  ...rest
}: {
  selected: boolean;
  dimmed?: boolean;
  problems?: number;
  icon?: string;
  title: string;
  subtitle?: ReactNode;
  /** The subtitle's text when it is markup, for the tooltip of a truncated line. */
  subtitleTitle?: string;
  subtitleTone?: 'muted' | 'destructive';
  aside?: ReactNode;
  footer: ReactNode;
  className?: string;
} & Record<string, unknown>) {
  return (
    <div
      {...rest}
      className={`${className} oas:relative oas:grid oas:h-full oas:w-full oas:grid-rows-[2.25rem_1.25rem_minmax(0,1fr)] oas:rounded-lg oas:border oas:bg-card oas:text-card-foreground oas:shadow-xs ${
        selected ? 'oas:ring-2 oas:ring-ring' : ''
      } ${problems ? 'oas:border-destructive' : ''}`}
    >
      <div className={`oas:flex oas:min-w-0 oas:items-end oas:gap-2 oas:px-3 ${dimmed ? 'oas:opacity-55' : ''}`}>
        <span className="oas:flex oas:size-6 oas:shrink-0 oas:items-center oas:justify-center oas:rounded-md oas:bg-muted oas:text-muted-foreground">
          <NamedIcon name={icon} className="oas:size-3.5" />
        </span>
        <span className="oas:min-w-0 oas:flex-1 oas:truncate oas:pb-0.5 oas:text-sm oas:font-medium" title={title}>
          {title}
        </span>
        {aside ? <span className="oas:flex oas:shrink-0 oas:items-center oas:gap-1.5 oas:pb-1">{aside}</span> : null}
      </div>
      <span
        className={`oas:block oas:min-w-0 oas:truncate oas:pr-3 oas:pl-11 oas:text-xs oas:leading-5 ${subtitleTone === 'destructive' ? 'oas:text-destructive' : 'oas:text-muted-foreground'} ${dimmed ? 'oas:opacity-55' : ''}`}
        title={subtitleTitle ?? (typeof subtitle === 'string' ? subtitle : undefined)}
      >
        {subtitle}
      </span>
      <div className="oas:mt-1 oas:min-w-0 oas:border-t oas:border-border/70">{footer}</div>
      {problems ? (
        <span className="oas:absolute oas:-top-2 oas:-right-2 oas:flex oas:size-5 oas:items-center oas:justify-center oas:rounded-full oas:bg-destructive oas:text-destructive-foreground" role="img" aria-label={`${problems} ${problems === 1 ? 'problem' : 'problems'}`}>
          <CircleAlertIcon className="oas:size-3.5" aria-hidden />
        </span>
      ) : null}
    </div>
  );
}

const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;

/** One line on what a control step does, for the card's subtitle. */
function detailOf(step: WorkflowStep, fallback?: string): string | undefined {
  if (step.repeat) return `Up to ${plural(step.repeat.max ?? 0, 'round')}${step.repeat.until ? ', or until its condition holds' : ''}`;
  if (step.branch) {
    const names = (step.branch.cases ?? []).map((c) => c.name);
    return `${names.join(', ')}${step.branch.else?.length ? ', else' : ''}`;
  }
  if (step.parallel) return `${plural(step.parallel.lanes?.length ?? 0, 'lane')} side by side`;
  if (step.wait) {
    const cases = Object.keys(step.wait.for ?? {});
    return `For ${cases.join(' or ') || 'an event'}${step.wait.timeout ? `, at most ${step.wait.timeout}` : ''}`;
  }
  if (step.end) return `As ${step.end.state}${step.end.outcome ? `, ${step.end.outcome}` : ''}`;
  return fallback;
}

/** What a node without outputs to read says in its footer instead. */
function footerNote(step: WorkflowStep): string {
  if (isFilter(step)) return 'Ends the other runs here';
  if (step.end) return 'Ends the run here';
  if (step.parallel) return 'Goes on when every lane ends';
  return 'Only whether it ran';
}

export function StepNode({ data }: NodeProps<FlowNode>) {
  const { def, catalog, problems, selected, readOnly, run } = useDesigner();
  const path = data.path ?? '';
  const step = stepAt(def, path);
  if (!step) return null;
  const t = titleOf(catalog, step);
  const placed = problems.byNode.get(path);
  const draggable = !readOnly;
  const off = switchedOff(def, step);
  const nodes = outputsOf(catalog, step);
  const chips = stepChips(nodes);
  const detail = isFilter(step) ? t.subtitle : detailOf(step, t.subtitle);
  const subtitle = [step.id, detail].filter(Boolean).join(' · ');
  return (
    <>
      <Handles />
      <Card
        selected={selected === path}
        dimmed={off}
        problems={placed?.length}
        icon={t.icon}
        title={t.title}
        subtitle={subtitle}
        aside={
          <>
            {off ? (
              <span className="oas:rounded-sm oas:border oas:px-1 oas:text-xs oas:leading-4 oas:text-muted-foreground" title="The workflow's settings switch this step off, so it never runs.">
                Off
              </span>
            ) : null}
            {run ? <StateMark state={run.rowOf(path)?.state} extra={step.repeat && run.roundsOf(path) > 0 ? `${run.roundsOf(path)}x` : undefined} /> : null}
          </>
        }
        footer={
          nodes.length > 0 ? (
            <DataFooter title={`${t.title}${step.id ? ` ${step.id}` : ''}`} chips={chips} note={footerNote(step)} groups={[{ id: `step:${step.id ?? path}`, title: t.title, icon: t.icon, nodes }]} />
          ) : (
            <FooterNote>{footerNote(step)}</FooterNote>
          )
        }
        draggable={draggable}
        onDragStart={(e: DragEvent) => {
          e.dataTransfer.setData(DRAG_TYPE, path);
          e.dataTransfer.effectAllowed = 'move';
        }}
        className="nodrag nopan"
      />
    </>
  );
}

/**
 * `connection:owner/name` as people say it: the name on the forge. A connection's name may hold
 * anything, colons and spaces included ("GitHub App"), while a repository's name holds no colon, so
 * the cut is at the last one.
 */
export const repositoryName = (ref: string): string => ref.slice(ref.lastIndexOf(':') + 1);

/** What a trigger without an item is about, in one line: its schedule, its id or what its event means. */
function triggerDetail(trigger: Trigger, description: string | undefined): string | undefined {
  const cron = trigger.with?.cron;
  if (typeof cron === 'string' && cron !== '') return `${cron}${typeof trigger.with?.timezone === 'string' ? ` (${trigger.with.timezone})` : ''}`;
  const fields = trigger.with?.fields;
  if (fields && typeof fields === 'object' && !Array.isArray(fields)) return `A form with ${plural(Object.keys(fields).length, 'field')}`;
  return trigger.id ?? description;
}

export function TriggerNode({ data }: NodeProps<FlowNode>) {
  const { def, catalog, problems, selected } = useDesigner();
  const path = data.path ?? '';
  const trigger = def.triggers?.[Number(/\[(\d+)\]/.exec(path)?.[1])];
  if (!trigger) return null;
  const groups = triggerData(def, catalog);
  const repository = repositoryOf(trigger);
  const title = triggerTitle(catalog, trigger);
  const footer = <DataFooter title={`the ${title} trigger`} chips={triggerChips(groups)} groups={groups} />;
  if (repository) {
    const names = repository.repositories.map(repositoryName);
    const events = repository.events.map((m) => matchWords(catalog, m));
    const missing = names.length === 0 ? 'Choose a repository' : events.length === 0 ? 'Choose what starts a run' : undefined;
    const line = missing ?? `${names.join(', ')} · ${events.join(', ')}`;
    return (
      <>
        <Handles />
        <Card
          selected={selected === path}
          problems={problems.byNode.get(path)?.length}
          icon="folder-git-2"
          title="Repository"
          subtitle={line}
          subtitleTitle={[names.join(', '), events.join(', ')].filter(Boolean).join('\n') || line}
          subtitleTone={missing ? 'destructive' : 'muted'}
          aside={names.length > 1 ? <span className="oas:text-xs oas:text-muted-foreground">{plural(names.length, 'repository', 'repositories')}</span> : undefined}
          footer={footer}
        />
      </>
    );
  }
  const event = eventOf(catalog, trigger.event);
  return (
    <>
      <Handles />
      <Card
        selected={selected === path}
        problems={problems.byNode.get(path)?.length}
        icon={event?.icon ?? 'zap'}
        title={title}
        subtitle={event ? triggerDetail(trigger, event.description) : 'Unknown trigger'}
        subtitleTone={event ? 'muted' : 'destructive'}
        footer={footer}
      />
    </>
  );
}

function summary(c: Condition): string {
  const words = conditionWords(c);
  return words.charAt(0).toUpperCase() + words.slice(1);
}

export function ConditionNode() {
  const { def, problems, selected } = useDesigner();
  return (
    <>
      <Handles />
      <Card
        selected={selected === 'if'}
        problems={problems.byNode.get('if')?.length}
        icon="filter"
        title="Only when"
        subtitle={def.if ? summary(def.if) : ''}
        footer={<FooterNote>Other runs are skipped here</FooterNote>}
      />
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
