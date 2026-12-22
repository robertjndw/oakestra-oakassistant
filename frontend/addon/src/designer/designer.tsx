import { Panel } from '@xyflow/react';
import { Button, ConfirmDialog } from '@oakestra/ui';
import { XIcon } from 'lucide-react';
import { type KeyboardEvent, type ReactNode, useMemo, useState } from 'react';

import { useConnections } from '../api';
import type { Catalog, Problem, Trigger, TriggerInfo, WorkflowDefinition } from '../api/types';
import type { Mark } from '../assistant/changes';
import { FrameGrid } from '../components/editor-frame';
import { LabelsRepository, useFirstRepository } from '../components/label-picker';
import Canvas from './canvas';
import { paletteEntries, titleOf, triggerEntries, triggerTitle } from './catalog';
import { DesignerProvider, type DesignerActions } from './context';
import type { Samples } from './data';
import type { LiveState } from './live';
import { StepInspector } from './inspector/step-form';
import { RepositoryTriggerInspector } from './inspector/repository-trigger-form';
import { TriggerInspector } from './inspector/trigger-form';
import { ConditionPanel, WorkflowPanel } from './inspector/workflow-panel';
import { type Layout, layoutDefinition, type Slot } from './layout';
import { childLists, duplicateStep, formatPath, insertStep, insertTrigger, listSteps, moveStep, parsePath, placementRefusal, removalImpact, removeStep, removeTrigger, repositoryOf, stepAt, triggerIndexOf, withKey } from './model';
import { Palette } from './palette';
import { mapProblems, placeProblem, whereText } from './problems';
import { Toolbar } from './toolbar';

interface DesignerProps {
  definition: WorkflowDefinition;
  catalog: Catalog;
  problems: readonly Problem[];
  readOnly: boolean;
  onChange: (next: WorkflowDefinition, key?: string) => void;
  /** For the keyboard shortcuts; the buttons belong to the editor around the designer. */
  onUndo: () => void;
  onRedo: () => void;
  /** Values of a recent run, shown next to the fields they fill. */
  samples?: Samples;
  /**
   * Shows the canvas only, with this panel in place of the details: nothing on the canvas edits, and
   * the selection is the panel's. The designer stays mounted, so the view does not move.
   */
  review?: { label: string; panel: ReactNode; selected?: string; onSelect: (key: string | undefined) => void };
  /** Nodes the assistant added or changed. */
  marks?: ReadonlyMap<string, Mark>;
  /** A line over the canvas about the marks, which the person can put away. */
  marksNote?: { text: string; onDismiss: () => void };
  /** The saved workflow's state, for the editor of a saved workflow only. */
  live?: LiveState;
  /** What a selected trigger the server knows shows beside its form. */
  triggerExtra?: (info: TriggerInfo, trigger: Trigger) => ReactNode;
}

const isStepKey = (key: string | undefined): key is string => key !== undefined && /^(steps|finally)\[/.test(key);

/** Where a step sits: its list and its index in it. */
function placeOf(path: string): { list: string; index: number } | undefined {
  const segs = parsePath(path);
  if (!segs || typeof segs[segs.length - 1] !== 'number') return undefined;
  return { list: formatPath(segs.slice(0, -1)), index: segs[segs.length - 1] as number };
}

function listLabel(def: WorkflowDefinition, list: string): string {
  if (list === 'steps') return 'the flow';
  if (list === 'finally') return 'finally';
  for (const { step, path } of listSteps(def)) {
    const found = childLists(step, path).find((l) => l.path === list);
    if (found) return step.repeat ? `repeat ${step.id ?? ''}`.trim() : `${found.name || 'lane'}`;
  }
  return 'the list';
}

function describeSlot(def: WorkflowDefinition, catalog: Catalog, slot: Slot): string {
  if (slot.list === 'triggers') return 'as a trigger';
  const before = slot.index > 0 ? stepAt(def, `${slot.list}[${slot.index - 1}]`) : undefined;
  if (!before) return `at the start of ${listLabel(def, slot.list)}`;
  return `after ${titleOf(catalog, before).title}${before.id ? ` ${before.id}` : ''}`;
}

export default function Designer({ definition: def, catalog, problems: list, readOnly: locked, onChange, onUndo, onRedo, samples, review, marks, marksNote, live, triggerExtra }: DesignerProps) {
  const [own, setOwn] = useState<string>();
  const [notice, setNotice] = useState<string>();
  const selected = review ? review.selected : own;
  const pick = review ? review.onSelect : setOwn;
  // A refused drop's notice is about the step it was for; picking another node puts it away.
  const select = (key: string | undefined) => {
    setNotice(undefined);
    pick(key);
  };
  const readOnly = locked || review !== undefined;
  const labelsFrom = useFirstRepository(def);
  const [picker, setPicker] = useState<Slot>();
  const [removing, setRemoving] = useState<string>();
  const [popup, setPopup] = useState<string>();
  const problems = useMemo(() => mapProblems(def, list), [def, list]);
  const layout: Layout = useMemo(() => layoutDefinition(def), [def]);
  const stepPath = isStepKey(selected) && stepAt(def, selected) ? selected : undefined;
  const trigger = triggerIndexOf(selected);
  const selectedTrigger = trigger !== undefined ? def.triggers?.[trigger] : undefined;
  const conditionShown = selected === 'if' && def.if !== undefined;
  const place = stepPath ? placeOf(stepPath) : undefined;

  const apply = (next: WorkflowDefinition | undefined, then?: string) => {
    if (!next) return;
    setNotice(undefined);
    onChange(next);
    select(then);
  };

  const removeSelected = () => {
    if (stepPath) {
      if (removalImpact(def, stepPath).length > 0) return setRemoving(stepPath);
      apply(removeStep(def, stepPath));
    } else if (trigger !== undefined) apply(removeTrigger(def, trigger));
    else if (conditionShown) apply(withKey(def, 'if', undefined));
  };
  const listLength = place ? (place.list === 'steps' ? def.steps.length : (childListLength(def, place.list))) : 0;
  const neighbour = (delta: -1 | 1) => {
    if (!place) return undefined;
    const to = place.index + delta;
    return to >= 0 && to < listLength ? to : undefined;
  };
  const move = (delta: -1 | 1) => {
    const to = neighbour(delta);
    if (!place || !stepPath || to === undefined) return;
    apply(moveStep(def, stepPath, place.list, delta < 0 ? to : to + 1), `${place.list}[${to}]`);
  };
  const duplicate = () => {
    const out = stepPath ? duplicateStep(def, stepPath) : undefined;
    if (out) apply(out.definition, out.path);
  };
  const addAfter = () => setPicker(place ? { list: place.list, index: place.index + 1 } : { list: 'steps', index: def.steps.length });

  const actions: DesignerActions = {
    select,
    add: (slot) => setPicker(slot),
    drop: (from, slot) => {
      const step = stepAt(def, from);
      const why = step ? placementRefusal(step, slot.list) : undefined;
      setNotice(why);
      if (!why) apply(moveStep(def, from, slot.list, slot.index));
    },
    describe: (slot) => describeSlot(def, catalog, slot),
    change: onChange,
    popup: (key, from) => setPopup((open) => (from !== undefined && open !== from ? open : key)),
  };

  const onKeyDown = (e: KeyboardEvent) => {
    const target = e.target as HTMLElement;
    if (target.closest('input, textarea, select, [contenteditable="true"], [role="combobox"], [role="dialog"], [role="listbox"]')) return;
    // Undo and redo work wherever the focus is in the designer; the keys that delete, move or add steps only on the
    // canvas, so a Delete or an arrow pressed on a control of the details panel never changes the flow.
    const onCanvas = target.closest('.react-flow') !== null;
    const mod = e.metaKey || e.ctrlKey;
    if (mod && e.key.toLowerCase() === 'z') {
      e.preventDefault();
      return e.shiftKey ? onRedo() : onUndo();
    }
    if (mod && e.key.toLowerCase() === 'y') {
      e.preventDefault();
      return onRedo();
    }
    if (readOnly || !onCanvas) return;
    if (e.key === 'Delete' || e.key === 'Backspace') {
      e.preventDefault();
      removeSelected();
    } else if (e.altKey && e.key === 'ArrowUp') {
      e.preventDefault();
      move(-1);
    } else if (e.altKey && e.key === 'ArrowDown') {
      e.preventDefault();
      move(1);
    } else if (mod && e.key.toLowerCase() === 'd') {
      e.preventDefault();
      duplicate();
    } else if (e.key === 'Insert') {
      e.preventDefault();
      addAfter();
    }
  };

  const toolbar = (
    <Toolbar
      edit={
        readOnly
          ? undefined
          : {
              addLabel: `Add a step${stepPath ? ' after this one' : ''}`,
              onAdd: addAfter,
              onAddTrigger: () => setPicker({ list: 'triggers', index: def.triggers?.length ?? 0 }),
              canMoveUp: neighbour(-1) !== undefined,
              canMoveDown: neighbour(1) !== undefined,
              onMove: move,
              canDuplicate: stepPath !== undefined,
              onDuplicate: duplicate,
              canDelete: stepPath !== undefined || trigger !== undefined || conditionShown,
              onDelete: removeSelected,
            }
      }
    />
  );
  const steps = picker && picker.list !== 'triggers' ? paletteEntries(def, catalog, picker.list) : [];
  const impact = removing ? removalImpact(def, removing) : [];

  const note = marksNote && !review ? <MarksNote {...marksNote} /> : null;
  const details = (
    <div className="oas:min-h-0 oas:flex-1 oas:overflow-auto oas:p-3">
      <h3 className="oas:mb-3 oas:text-sm oas:font-semibold">
        {stepPath ? titleOf(catalog, stepAt(def, stepPath)!).title : selectedTrigger ? `${triggerTitle(catalog, selectedTrigger)} trigger` : conditionShown ? 'Only when' : 'Workflow'}
      </h3>
      <LabelsRepository value={readOnly ? undefined : labelsFrom}>
      {stepPath ? (
        <StepInspector key={stepPath} path={stepPath} />
      ) : trigger !== undefined && selectedTrigger ? (
        repositoryOf(selectedTrigger) ? <RepositoryTriggerInspector key={trigger} index={trigger} /> : <TriggerInspector key={trigger} index={trigger} />
      ) : conditionShown ? (
        <ConditionPanel />
      ) : (
        <WorkflowPanel />
      )}
      </LabelsRepository>
    </div>
  );

  return (
    <DesignerProvider value={{ def, catalog, problems, selected, popup, readOnly, actions, samples, marks, live, triggerExtra }}>
      {/* The shortcuts belong to the whole designer, so the one handler sits on its container and skips typing in fields. */}
      {/* eslint-disable-next-line jsx-a11y/no-noninteractive-element-interactions */}
      <div role="region" aria-label="Workflow designer" tabIndex={-1} onKeyDown={onKeyDown} className="oas:flex oas:min-h-0 oas:flex-1 oas:flex-col oas:gap-3 oas:outline-none">
        {list.length > 0 ? (
          <ul aria-label="Where the problems are" className="oas:flex oas:max-h-[min(10rem,20dvh)] oas:shrink-0 oas:flex-col oas:gap-1 oas:overflow-auto oas:text-sm">
            {list.map((p, i) => (
              <li key={`${p.path}-${i}`}>
                <button type="button" className="oas:text-left oas:hover:underline" onClick={() => select(placeProblem(def, p).key || undefined)}>
                  <span className="oas:font-medium">{whereText(def, catalog, placeProblem(def, p))}:</span> {p.message}
                </button>
              </li>
            ))}
          </ul>
        ) : null}
        <FrameGrid
          mainLabel="Flow"
          main={
            <Canvas
              layout={layout}
              tools={
                <>
                  {toolbar}
                  {note}
                  {notice ? (
                    <Panel position="bottom-center">
                      <p role="status" className="nodrag nopan oas:rounded-md oas:border oas:border-destructive/40 oas:bg-background oas:px-3 oas:py-2 oas:text-sm oas:text-destructive oas:shadow-xs">
                        {notice}
                      </p>
                    </Panel>
                  ) : null}
                </>
              }
            />
          }
          sideLabel={review ? review.label : 'Details'}
          side={review ? review.panel : details}
        />
      </div>
      <Palette
        open={picker !== undefined && picker.list !== 'triggers'}
        onOpenChange={(open) => !open && setPicker(undefined)}
        title="Add a step"
        entries={steps}
        onPick={(id) => {
          if (!picker) return;
          setPicker(undefined);
          const entry = steps.find((s) => s.id === id);
          if (entry) apply(insertStep(def, picker.list, picker.index, entry.make(def)), `${picker.list}[${picker.index}]`);
        }}
      />
      {picker?.list === 'triggers' ? (
        <TriggerPalette
          def={def}
          catalog={catalog}
          onClose={() => setPicker(undefined)}
          onPick={(made) => {
            setPicker(undefined);
            const index = def.triggers?.length ?? 0;
            apply(insertTrigger(def, index, made), `triggers[${index}]`);
          }}
        />
      ) : null}
      <ConfirmDialog
        open={removing !== undefined}
        onOpenChange={(open) => !open && setRemoving(undefined)}
        title="Delete this step?"
        description={`${impact.map((i) => `${i.id} is read by ${i.readBy.join(', ')}`).join('; ')}. Those references will be wrong until you change them. You can undo this.`}
        confirmLabel="Delete"
        destructive
        onConfirm={() => {
          if (removing) apply(removeStep(def, removing));
          setRemoving(undefined);
        }}
      />
    </DesignerProvider>
  );
}

/**
 * Floats in the top right corner, which the start view leaves empty since it centres the flow, and stays
 * until it is put away or the draft is edited.
 */
function MarksNote({ text, onDismiss }: { text: string; onDismiss: () => void }) {
  return (
    <Panel position="top-right">
      <div role="status" className="nodrag nopan oas:flex oas:items-center oas:gap-2 oas:rounded-full oas:border oas:bg-background oas:py-0.5 oas:pr-0.5 oas:pl-3 oas:text-xs oas:text-muted-foreground oas:shadow-xs">
        <span aria-hidden className="oas:flex oas:items-center oas:gap-1">
          <span className="oas:size-2.5 oas:rounded-[3px] oas:border-2 oas:border-primary" />
          <span className="oas:size-2.5 oas:rounded-[3px] oas:border-2 oas:border-dashed oas:border-primary" />
        </span>
        <span>{text}</span>
        <Button type="button" variant="ghost" size="icon-xs" aria-label="Hide the assistant's marks" className="oas:rounded-full" onClick={onDismiss}>
          <XIcon aria-hidden />
        </Button>
      </div>
    </Panel>
  );
}

function childListLength(def: WorkflowDefinition, list: string): number {
  for (const { step, path } of listSteps(def)) {
    const found = childLists(step, path).find((l) => l.path === list);
    if (found) return found.steps.length;
  }
  return list === 'finally' ? (def.finally?.length ?? 0) : 0;
}

/** The trigger picker. Mounted only while it is open, so only an editor that adds a trigger asks which accounts exist. */
function TriggerPalette({ def, catalog, onClose, onPick }: { def: WorkflowDefinition; catalog: Catalog; onClose: () => void; onPick: (trigger: Trigger) => void }) {
  const connections = useConnections();
  // While the accounts load, Repository is offered: the server checks on save anyway.
  const entries = triggerEntries(catalog, def, { hasConnection: connections.data === undefined || connections.data.length > 0 });
  return (
    <Palette
      open
      onOpenChange={(open) => !open && onClose()}
      title="Add a trigger"
      entries={entries}
      onPick={(id) => {
        const entry = entries.find((t) => t.id === id);
        if (entry) onPick(entry.make(def));
        else onClose();
      }}
    />
  );
}
