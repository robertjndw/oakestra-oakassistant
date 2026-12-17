import { Button, ConfirmDialog, InlineCode } from '@oakestra/ui';
import { ArrowDownIcon, ArrowUpIcon, CopyIcon, PlusIcon, Redo2Icon, Trash2Icon, Undo2Icon, ZapIcon } from 'lucide-react';
import { type KeyboardEvent, useMemo, useState } from 'react';

import { useConnections } from '../api';
import type { Catalog, Problem, Trigger, WorkflowDefinition } from '../api/types';
import { LabelsRepository } from '../components/label-picker';
import Canvas from './canvas';
import { paletteEntries, titleOf, triggerEntries, triggerTitle } from './catalog';
import { DesignerProvider, type DesignerActions } from './context';
import type { Samples } from './data';
import { StepInspector } from './inspector/step-form';
import { RepositoryTriggerInspector } from './inspector/repository-trigger-form';
import { TriggerInspector } from './inspector/trigger-form';
import { useFirstRepository } from './inspector/setting-field';
import { ConditionPanel, WorkflowPanel } from './inspector/workflow-panel';
import { hiddenSteps, type Layout, layoutDefinition, type Slot, visibleNeighbour } from './layout';
import { childLists, duplicateStep, formatPath, insertStep, insertTrigger, listSteps, moveStep, parsePath, placementRefusal, removalImpact, removeStep, removeTrigger, repositoryOf, stepAt } from './model';
import { Palette } from './palette';
import { mapProblems, placeProblem } from './problems';
import { SwitchedOffToggle } from './switched-off';

export interface DesignerProps {
  definition: WorkflowDefinition;
  catalog: Catalog;
  problems: readonly Problem[];
  readOnly: boolean;
  onChange: (next: WorkflowDefinition, key?: string) => void;
  onUndo: () => void;
  onRedo: () => void;
  canUndo: boolean;
  canRedo: boolean;
  /** Values of a recent run, shown next to the fields they fill. */
  samples?: Samples;
}

const isStepKey = (key: string | undefined): key is string => key !== undefined && /^(steps|finally)\[/.test(key);
const triggerIndex = (key: string | undefined) => (key?.startsWith('triggers[') ? Number(/\[(\d+)\]/.exec(key)?.[1]) : undefined);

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

export default function Designer({ definition: def, catalog, problems: list, readOnly, onChange, onUndo, onRedo, canUndo, canRedo, samples }: DesignerProps) {
  const [selected, select] = useState<string>();
  const labelsFrom = useFirstRepository(def);
  const [picker, setPicker] = useState<Slot>();
  const [removing, setRemoving] = useState<string>();
  const [notice, setNotice] = useState<string>();
  const [showOff, setShowOff] = useState(false);
  const problems = useMemo(() => mapProblems(def, list), [def, list]);
  // A template shows what will run: steps its settings switch off stay out of the way until asked for.
  const offCount = useMemo(() => hiddenSteps(def).size, [def]);
  const hidden = useMemo(() => (showOff ? new Set<string>() : hiddenSteps(def, { problems: problems.byNode, selected })), [def, showOff, problems, selected]);
  const layout: Layout = useMemo(() => layoutDefinition(def, { hidden }), [def, hidden]);
  const stepPath = isStepKey(selected) && stepAt(def, selected) ? selected : undefined;
  const trigger = triggerIndex(selected);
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
  };
  const listLength = place ? (place.list === 'steps' ? def.steps.length : (childListLength(def, place.list))) : 0;
  // Moving skips the steps that are not drawn, so every press changes what is seen.
  const neighbour = (delta: -1 | 1) => (place ? visibleNeighbour(place.list, listLength, place.index, delta, hidden) : undefined);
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
  };

  const onKeyDown = (e: KeyboardEvent) => {
    const target = e.target as HTMLElement;
    if (target.closest('input, textarea, select, [contenteditable="true"], [role="combobox"], [role="dialog"], [role="listbox"]')) return;
    const mod = e.metaKey || e.ctrlKey;
    if (mod && e.key.toLowerCase() === 'z') {
      e.preventDefault();
      return e.shiftKey ? onRedo() : onUndo();
    }
    if (mod && e.key.toLowerCase() === 'y') {
      e.preventDefault();
      return onRedo();
    }
    if (readOnly) return;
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

  const steps = picker && picker.list !== 'triggers' ? paletteEntries(def, catalog, picker.list) : [];
  const impact = removing ? removalImpact(def, removing) : [];

  return (
    <DesignerProvider value={{ def, catalog, problems, selected, readOnly, actions, samples }}>
      {/* The shortcuts belong to the whole designer, so the one handler sits on its container and skips typing in fields. */}
      {/* eslint-disable-next-line jsx-a11y/no-noninteractive-element-interactions */}
      <div role="region" aria-label="Workflow designer" tabIndex={-1} onKeyDown={onKeyDown} className="oas:flex oas:flex-col oas:gap-3 oas:outline-none">
        <div role="toolbar" aria-label="Designer actions" className="oas:flex oas:flex-wrap oas:items-center oas:gap-1.5">
          <Button type="button" variant="outline" size="sm" disabled={!canUndo} onClick={onUndo} aria-keyshortcuts="Control+Z Meta+Z">
            <Undo2Icon aria-hidden /> Undo
          </Button>
          <Button type="button" variant="outline" size="sm" disabled={!canRedo} onClick={onRedo} aria-keyshortcuts="Control+Y Meta+Shift+Z">
            <Redo2Icon aria-hidden /> Redo
          </Button>
          {readOnly ? null : (
            <>
              <span className="oas:mx-1 oas:h-5 oas:w-px oas:bg-border" aria-hidden />
              <Button type="button" size="sm" onClick={addAfter} aria-keyshortcuts="Insert">
                <PlusIcon aria-hidden /> Add a step{stepPath ? ' after this one' : ''}
              </Button>
              <Button type="button" variant="outline" size="sm" onClick={() => setPicker({ list: 'triggers', index: def.triggers?.length ?? 0 })}>
                <ZapIcon aria-hidden /> Add a trigger
              </Button>
              <Button type="button" variant="outline" size="sm" disabled={neighbour(-1) === undefined} onClick={() => move(-1)} aria-keyshortcuts="Alt+ArrowUp">
                <ArrowUpIcon aria-hidden /> Move up
              </Button>
              <Button type="button" variant="outline" size="sm" disabled={neighbour(1) === undefined} onClick={() => move(1)} aria-keyshortcuts="Alt+ArrowDown">
                <ArrowDownIcon aria-hidden /> Move down
              </Button>
              <Button type="button" variant="outline" size="sm" disabled={!stepPath} onClick={duplicate} aria-keyshortcuts="Control+D Meta+D">
                <CopyIcon aria-hidden /> Duplicate
              </Button>
              <Button type="button" variant="outline" size="sm" disabled={!stepPath && trigger === undefined} onClick={removeSelected} aria-keyshortcuts="Delete">
                <Trash2Icon aria-hidden /> Delete
              </Button>
            </>
          )}
          <SwitchedOffToggle count={offCount} shown={showOff} onChange={setShowOff} />
        </div>
        {notice ? (
          <p role="status" className="oas:rounded-md oas:border oas:border-destructive/40 oas:px-3 oas:py-2 oas:text-sm oas:text-destructive">
            {notice}
          </p>
        ) : null}
        <div className="oas:grid oas:gap-3 oas:lg:grid-cols-[minmax(0,1fr)_22rem]">
          <div className="oas:h-[max(32rem,calc(100dvh-21rem))] oas:overflow-hidden oas:rounded-lg oas:border" aria-label="Flow">
            <Canvas layout={layout} />
          </div>
          <aside aria-label="Details" className="oas:max-h-[max(32rem,calc(100dvh-21rem))] oas:overflow-auto oas:rounded-lg oas:border oas:p-3">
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
          </aside>
        </div>
        {list.length > 0 ? (
          <ul aria-label="Where the problems are" className="oas:flex oas:flex-col oas:gap-1 oas:text-sm">
            {list.map((p, i) => (
              <li key={`${p.path}-${i}`}>
                <button type="button" className="oas:text-left oas:hover:underline" onClick={() => select(placeProblem(def, p).key || undefined)}>
                  <InlineCode>{p.path || 'definition'}</InlineCode> {p.message}
                </button>
              </li>
            ))}
          </ul>
        ) : null}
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
