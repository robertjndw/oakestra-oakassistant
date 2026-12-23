import { BaseEdge, EdgeLabelRenderer, getSmoothStepPath, Handle, type EdgeProps, type NodeProps, Position, useConnection } from '@xyflow/react';
import { plural, StatusDot } from '@oakestra/ui';
import { CircleAlertIcon, ContainerIcon, FilterIcon, PlusIcon } from 'lucide-react';
import { type DragEvent, type MouseEvent, type PointerEvent, type ReactNode, useRef, useState } from 'react';

import type { Condition, Trigger, WorkflowDefinition, WorkflowStep } from '../api/types';
import type { Mark } from '../assistant/changes';
import { upperFirst } from '../values';
import { settingValue } from '../workflows/settings';
import { CONTAINER_TEXT, conditionWords, eventOf, isFilter, matchWords, runsInContainer, titleOf, triggerTitle } from './catalog';
import { DRAG_TYPE, useDesigner } from './context';
import { EdgeData } from './edge-data';
import { NamedIcon } from './icons';
import { type FlowData, type FlowEdge, type FlowNode, SIZE, type Slot } from './layout';
import { lacksSecret, savedTrigger, triggerState } from './live';
import { moveOnto, repositoryName, repositoryOf, stepAt, triggerIndexOf } from './model';
import { StateMark } from './run-overlay';

// An outline outside the border, so it shows beside the selection ring and the problem border; solid for
// added, dashed for changed, and the tag says it in words.
const MARK_STYLE: Record<Mark, string> = {
  added: 'oas:outline-2 oas:outline-offset-4 oas:outline-primary',
  changed: 'oas:outline-2 oas:outline-offset-4 oas:outline-dashed oas:outline-primary',
};

// Inline, because base.css sizes handles and the shell's styles must not be fought with !important.
const HANDLE_STYLE = { width: 1, height: 1, minWidth: 0, minHeight: 0, border: 0, background: 'transparent' } as const;

/** Where a line pulled out of this node puts a step; set by the canvas only where one may follow and the flow can be edited. */
const afterOf = (data: FlowData): Slot | undefined => data.after as Slot | undefined;

/**
 * The source handle stays the 1px point edges attach to, so the layout's precomputed handles still hold;
 * the dot people grab is drawn around it by the canvas's styles. A press that does not move is a click,
 * which React Flow leaves alone, so it opens the palette like the plus on the outgoing edge.
 */
function Handles({ after }: { after?: Slot }) {
  const { actions } = useDesigner();
  const down = useRef<{ x: number; y: number }>(undefined);
  return (
    <>
      <Handle type="target" position={Position.Top} isConnectable={false} style={HANDLE_STYLE} />
      {after ? (
        <Handle
          type="source"
          position={Position.Bottom}
          style={HANDLE_STYLE}
          title={`Drag to add or move a step ${actions.describe(after)}`}
          onPointerDown={(e: PointerEvent) => {
            down.current = { x: e.clientX, y: e.clientY };
          }}
          onClick={(e: MouseEvent) => {
            e.stopPropagation();
            const from = down.current;
            down.current = undefined;
            if (from && Math.hypot(e.clientX - from.x, e.clientY - from.y) > 3) return;
            actions.add(after);
          }}
        />
      ) : (
        <Handle type="source" position={Position.Bottom} isConnectable={false} style={HANDLE_STYLE} />
      )}
    </>
  );
}

/** The card every trigger, condition and step is drawn as: one size, two rows. */
function Card({
  selected,
  problems,
  icon,
  title,
  subtitle,
  subtitleTitle,
  subtitleTone,
  aside,
  mark,
  className = '',
  ...rest
}: {
  selected: boolean;
  problems?: number;
  /** What the assistant did to this node, if anything. */
  mark?: Mark;
  icon?: string;
  title: string;
  subtitle?: ReactNode;
  /** The subtitle's text when it is markup, for the tooltip of a truncated line. */
  subtitleTitle?: string;
  subtitleTone?: 'muted' | 'destructive';
  aside?: ReactNode;
  className?: string;
} & Record<string, unknown>) {
  return (
    <div
      {...rest}
      className={`${className} oas:relative oas:grid oas:h-full oas:w-full oas:grid-rows-[2rem_1.25rem] oas:content-center oas:rounded-lg oas:border oas:bg-card oas:text-card-foreground oas:shadow-xs ${
        selected ? 'oas:ring-2 oas:ring-ring' : ''
      } ${problems ? 'oas:border-destructive' : ''} ${mark ? MARK_STYLE[mark] : ''}`}
    >
      {mark ? (
        <span aria-hidden className="oas:absolute oas:-top-2.5 oas:left-3 oas:rounded-sm oas:bg-primary oas:px-1 oas:text-xs oas:leading-4 oas:font-medium oas:text-primary-foreground">
          {mark === 'added' ? 'New' : 'Changed'}
        </span>
      ) : null}
      <div className={`oas:flex oas:min-w-0 oas:items-end oas:gap-2 oas:px-3`}>
        <span className="oas:flex oas:size-6 oas:shrink-0 oas:items-center oas:justify-center oas:rounded-md oas:bg-muted oas:text-muted-foreground">
          <NamedIcon name={icon} className="oas:size-3.5" />
        </span>
        <span className="oas:min-w-0 oas:flex-1 oas:truncate oas:pb-0.5 oas:text-sm oas:font-medium" title={title}>
          {title}
        </span>
        {aside ? <span className="oas:flex oas:shrink-0 oas:items-center oas:gap-1.5 oas:pb-1">{aside}</span> : null}
      </div>
      <span
        className={`oas:block oas:min-w-0 oas:truncate oas:pr-3 oas:pl-11 oas:text-xs oas:leading-5 ${subtitleTone === 'destructive' ? 'oas:text-destructive' : 'oas:text-muted-foreground'}`}
        title={subtitleTitle ?? (typeof subtitle === 'string' ? subtitle : undefined)}
      >
        {subtitle}
      </span>
      {problems ? (
        <span className="oas:absolute oas:-top-2 oas:-right-2 oas:flex oas:size-5 oas:items-center oas:justify-center oas:rounded-full oas:bg-destructive oas:text-destructive-foreground" role="img" aria-label={plural(problems, 'problem')}>
          <CircleAlertIcon className="oas:size-3.5" aria-hidden />
        </span>
      ) : null}
    </div>
  );
}

/** Text with the settings it names filled in, as a run would read it; one that is not there stays as written. */
function filled(def: WorkflowDefinition, text: string): string {
  return text.replace(/\{\{\s*settings\.([a-z0-9_]+)\s*\}\}/g, (written, name: string) => {
    const value = settingValue(def, name);
    return typeof value === 'string' || typeof value === 'number' ? String(value) : written;
  });
}

/** One line on what a control step does, for the card's subtitle. */
function detailOf(def: WorkflowDefinition, step: WorkflowStep, fallback?: string): string | undefined {
  if (step.repeat) return `Up to ${plural(step.repeat.max ?? 0, 'round')}${step.repeat.until ? ', or until its condition holds' : ''}`;
  if (step.branch) {
    const names = (step.branch.cases ?? []).map((c) => c.name);
    return `${names.join(', ')}${step.branch.else?.length ? ', else' : ''}`;
  }
  if (step.parallel) return `${plural(step.parallel.lanes?.length ?? 0, 'lane')} side by side`;
  if (step.wait) {
    const cases = Object.keys(step.wait.for ?? {});
    return `For ${cases.join(' or ') || 'an event'}${step.wait.timeout ? `, at most ${filled(def, step.wait.timeout)}` : ''}`;
  }
  if (step.delay !== undefined) return step.delay ? `For ${filled(def, String(step.delay))}` : 'No duration yet';
  if (step.end) return `As ${step.end.state}${step.end.outcome ? `, ${step.end.outcome}` : ''}`;
  return fallback;
}

export function StepNode({ data }: NodeProps<FlowNode>) {
  const { def, catalog, problems, selected, readOnly, run, marks } = useDesigner();
  const path = data.path ?? '';
  const step = stepAt(def, path);
  // While a line is pulled out of a node, the card under the pointer shows whether letting go there moves it.
  const pulling = useConnection((c) => (c.inProgress ? afterOf(c.fromNode.data as FlowData) : undefined));
  const [over, setOver] = useState(false);
  if (!step) return null;
  const target = over && pulling !== undefined && moveOnto(def, path, pulling) === 'move';
  const t = titleOf(catalog, step);
  const placed = problems.byNode.get(path);
  const draggable = !readOnly;
  const detail = isFilter(step) ? t.subtitle : detailOf(def, step, t.subtitle);
  // A filter's title and line are its condition already.
  const onlyIf = step.if && !isFilter(step) ? conditionWords(step.if) : undefined;
  const line = [step.id, detail].filter(Boolean).join(' · ');
  // An end with a condition may not end the run, so the card shows the condition first.
  const subtitle = step.end && onlyIf ? [step.id, `If ${onlyIf}`].filter(Boolean).join(' · ') : line;
  return (
    <>
      <Handles after={afterOf(data)} />
      <Card
        selected={selected === path || target}
        problems={placed?.length}
        mark={marks?.get(path)}
        icon={t.icon}
        title={t.title}
        subtitle={subtitle}
        subtitleTitle={onlyIf ? `${line}\nOnly if ${onlyIf}` : undefined}
        aside={
          <>
            {onlyIf ? (
              <FilterIcon role="img" aria-label={`Only if ${onlyIf}`} className="oas:size-3.5 oas:shrink-0 oas:text-muted-foreground">
                <title>{`Only if ${onlyIf}`}</title>
              </FilterIcon>
            ) : null}
            {/* A run's card also shows the state, and three icons would squeeze the title. */}
            {runsInContainer(catalog, step) && !(run && onlyIf) ? (
              <ContainerIcon role="img" aria-label={CONTAINER_TEXT} className="oas:size-3.5 oas:shrink-0 oas:text-muted-foreground">
                <title>{CONTAINER_TEXT}</title>
              </ContainerIcon>
            ) : null}
            {run ? <StateMark state={run.rowOf(path)?.state} extra={step.repeat && run.roundsOf(path) > 0 ? `${run.roundsOf(path)}x` : undefined} /> : null}
          </>
        }
        draggable={draggable}
        onMouseEnter={() => setOver(true)}
        onMouseLeave={() => setOver(false)}
        onDragStart={(e: DragEvent) => {
          e.dataTransfer.setData(DRAG_TYPE, path);
          e.dataTransfer.effectAllowed = 'move';
        }}
        className="nodrag nopan"
      />
    </>
  );
}

/** What a trigger without an item is about, in one line: its schedule, its id or what its event means. */
function triggerDetail(trigger: Trigger, description: string | undefined): string | undefined {
  const cron = trigger.with?.cron;
  if (typeof cron === 'string' && cron !== '') return `${cron}${typeof trigger.with?.timezone === 'string' ? ` (${trigger.with.timezone})` : ''}`;
  const fields = trigger.with?.fields;
  if (fields && typeof fields === 'object' && !Array.isArray(fields)) return `A form with ${plural(Object.keys(fields).length, 'field')}`;
  return trigger.id ?? description;
}

/** Whether the saved workflow's trigger is live: a dot and a word, so it reads without colour. */
function LiveTag({ state }: { state: 'active' | 'off' | undefined }) {
  if (!state) return null;
  const active = state === 'active';
  return (
    <span className={`oas:flex oas:items-center oas:gap-1 oas:text-xs oas:font-medium ${active ? 'oas:text-success' : 'oas:text-muted-foreground'}`}>
      <StatusDot tone={active ? 'success' : 'neutral'} size="sm" />
      {active ? 'Active' : 'Off'}
    </span>
  );
}

export function TriggerNode({ data }: NodeProps<FlowNode>) {
  const { def, catalog, problems, selected, marks, live } = useDesigner();
  const path = data.path ?? '';
  const index = triggerIndexOf(path) ?? -1;
  const trigger = def.triggers?.[index];
  if (!trigger) return null;
  const repository = repositoryOf(trigger);
  const title = triggerTitle(catalog, trigger);
  const state = triggerState(trigger, index, live);
  if (repository) {
    const names = repository.repositories.map(repositoryName);
    const events = repository.events.map((m) => matchWords(catalog, m));
    const missing = names.length === 0 ? 'Choose a repository' : events.length === 0 ? 'Choose what starts a run' : undefined;
    const line = missing ?? `${names.join(', ')} · ${events.join(', ')}`;
    return (
      <>
        <Handles after={afterOf(data)} />
        <Card
          selected={selected === path}
          problems={problems.byNode.get(path)?.length}
          mark={marks?.get(path)}
          icon="folder-git-2"
          title={title}
          subtitle={line}
          subtitleTitle={[names.join(', '), events.join(', ')].filter(Boolean).join('\n') || line}
          subtitleTone={missing ? 'destructive' : 'muted'}
          aside={
            <>
              {names.length > 1 ? <span className="oas:text-xs oas:text-muted-foreground">{plural(names.length, 'repository', 'repositories')}</span> : null}
              <LiveTag state={state} />
            </>
          }
        />
      </>
    );
  }
  const event = eventOf(catalog, trigger.event);
  const noSecret = lacksSecret(savedTrigger(live, trigger, index));
  return (
    <>
      <Handles after={afterOf(data)} />
      <Card
        selected={selected === path}
        problems={problems.byNode.get(path)?.length}
        mark={marks?.get(path)}
        icon={event?.icon ?? 'zap'}
        title={title}
        subtitle={noSecret ? 'No secret set' : event ? triggerDetail(trigger, event.description) : 'Unknown trigger'}
        subtitleTone={noSecret || !event ? 'destructive' : 'muted'}
        aside={<LiveTag state={state} />}
      />
    </>
  );
}

function summary(c: Condition): string {
  return upperFirst(conditionWords(c));
}

export function ConditionNode({ data }: NodeProps<FlowNode>) {
  const { def, problems, selected, marks } = useDesigner();
  return (
    <>
      <Handles after={afterOf(data)} />
      <Card
        selected={selected === 'if'}
        problems={problems.byNode.get('if')?.length}
        mark={marks?.get('if')}
        icon="filter"
        title="Only when"
        subtitle={def.if ? summary(def.if) : ''}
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

export function JoinNode({ data }: NodeProps<FlowNode>) {
  return (
    <>
      <Handles after={afterOf(data)} />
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
      aria-label={readOnly ? 'No trigger' : 'Add a trigger'}
      onClick={() => actions.add(slot)}
      className="nodrag nopan oas:pointer-events-auto oas:flex oas:size-full oas:items-center oas:justify-center oas:gap-1 oas:rounded-lg oas:border oas:border-dashed oas:text-sm oas:text-muted-foreground oas:enabled:hover:bg-accent"
    >
      <Handle type="source" position={Position.Bottom} isConnectable={false} style={HANDLE_STYLE} />
      {readOnly ? 'No trigger' : (
        <>
          <PlusIcon className="oas:size-4" aria-hidden /> Add a trigger
        </>
      )}
    </button>
  );
}

export function SlotEdge({ id, source, target, sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, label, data }: EdgeProps<FlowEdge>) {
  const [path, midX, midY] = getSmoothStepPath({ sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, borderRadius: 12 });
  const slot = data?.slot;
  // An arm's name and its plus sit right above the arm's first step, so it is clear which arm they belong to.
  const x = label ? targetX : midX;
  // An empty list's placeholder is its one add control; a plus on the lines into and out of it would add at the same place.
  const button = useSlotButton(source.startsWith('slot:') || target.startsWith('slot:') ? undefined : slot);
  const { def } = useDesigner();
  // A repeat's flow leaves inside its frame, so the data waits until it is past the border.
  const dataY = sourceY + (source.startsWith('join:') && data?.from && stepAt(def, data.from)?.repeat ? SIZE.pad + 18 : 22);
  // The data goes right under the node it comes from, and the plus below it, clear of both cards.
  const plusY = label ? targetY - 16 : data?.from ? targetY - 20 : midY;
  return (
    <>
      <BaseEdge id={id} path={path} />
      <EdgeLabelRenderer>
        {data?.from ? (
          <div style={{ transform: `translate(-50%, -50%) translate(${sourceX}px, ${dataY}px)`, pointerEvents: 'all', zIndex: 2 }} className="nodrag nopan oas:absolute">
            <EdgeData from={data.from} slot={slot} />
          </div>
        ) : null}
        <div style={{ transform: `translate(-50%, -50%) translate(${x}px, ${plusY}px)`, pointerEvents: 'all', zIndex: 2 }} className="nodrag nopan oas:absolute oas:flex oas:items-center oas:gap-1">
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

