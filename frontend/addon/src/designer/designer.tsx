import { Panel } from '@xyflow/react';
import { AlertDialog, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle, Button, InlineCode, plural } from '@oakestra/ui';
import { XIcon } from 'lucide-react';
import { type KeyboardEvent, type ReactNode, useEffect, useMemo, useRef, useState } from 'react';

import { useConnections } from '../api';
import type { Catalog, Problem, Trigger, TriggerInfo, WorkflowDefinition } from '../api/types';
import type { Mark } from '../assistant/changes';
import { FrameGrid } from '../components/editor-frame';
import { LabelsRepository, useFirstRepository } from '../components/label-picker';
import Canvas, { type CanvasHandle } from './canvas';
import { paletteEntries, titleOf, triggerEntries, triggerTitle } from './catalog';
import { DesignerProvider, type DesignerActions } from './context';
import type { Samples } from './data';
import type { LiveState } from './live';
import { StepInspector } from './inspector/step-form';
import { RepositoryTriggerInspector } from './inspector/repository-trigger-form';
import { TriggerInspector } from './inspector/trigger-form';
import { ConditionPanel, WorkflowPanel } from './inspector/workflow-panel';
import { type Layout, layoutDefinition, nodeKey, type Slot } from './layout';
import { childLists, duplicateStep, formatPath, insertStep, insertTrigger, listSteps, moveStep, parsePath, placementRefusal, removalImpact, removeStep, removeTrigger, repositoryOf, stepAt, triggerIndexOf, withKey } from './model';
import { Palette } from './palette';
import { ProblemPanel } from './problem-panel';
import { mapProblems, placeProblem, whereText } from './problems';
import { Toolbar } from './toolbar';
import type { LookMemory } from './viewport';

interface DesignerProps {
  definition: WorkflowDefinition;
  catalog: Catalog;
  problems: readonly Problem[];
  /** The heading of the list of problems, such as "Not saved: 2 problems to fix". Defaults to their number. */
  problemsTitle?: string;
  /** When it goes up, the list of problems opens and takes the focus. A background check leaves it as it is. */
  attention?: number;
  /** Shown under the list of problems. */
  problemsAction?: ReactNode;
  /** Keeps the selection and the view while the designer is not mounted. */
  memory?: LookMemory;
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

/** Whether the key still names something on the canvas. */
const resolves = (def: WorkflowDefinition, key: string): boolean => (key === 'if' ? def.if !== undefined : isStepKey(key) ? stepAt(def, key) !== undefined : def.triggers?.[triggerIndexOf(key) ?? -1] !== undefined);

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

export default function Designer({ definition: def, catalog, problems: list, problemsTitle, attention = 0, problemsAction, memory, readOnly: locked, onChange, onUndo, onRedo, samples, review, marks, marksNote, live, triggerExtra }: DesignerProps) {
  const [own, setOwn] = useState(() => {
    const kept = memory?.read().selected;
    return kept !== undefined && resolves(def, kept) ? kept : undefined;
  });
  const [notice, setNotice] = useState<string>();
  const selected = review ? review.selected : own;
  const pick = review
    ? review.onSelect
    : (key: string | undefined) => {
        setOwn(key);
        memory?.write({ selected: key });
      };
  // A refused drop's notice is about the step it was for; picking another node puts it away.
  const select = (key: string | undefined) => {
    setNotice(undefined);
    pick(key);
  };
  const readOnly = locked || review !== undefined;
  const labelsFrom = useFirstRepository(def);
  const [picker, setPicker] = useState<Slot>();
  // Kept after closing, so the dialog does not go empty while it fades out.
  const [removing, setRemoving] = useState<Removal>();
  const [popup, setPopup] = useState<string>();
  const problems = useMemo(() => mapProblems(def, list), [def, list]);
  const layout: Layout = useMemo(() => layoutDefinition(def), [def]);
  const stepPath = isStepKey(selected) && stepAt(def, selected) ? selected : undefined;
  const trigger = triggerIndexOf(selected);
  const selectedTrigger = trigger !== undefined ? def.triggers?.[trigger] : undefined;
  const conditionShown = selected === 'if' && def.if !== undefined;

  const canvas = useRef<CanvasHandle>(null);
  const region = useRef<HTMLDivElement>(null);
  const problemPanel = useRef<HTMLDivElement>(null);
  const [listOpen, setListOpen] = useState(false);
  const [answered, setAnswered] = useState(attention);
  if (answered !== attention) {
    setAnswered(attention);
    setListOpen(true);
  }
  if (listOpen && list.length === 0) setListOpen(false);
  const focused = useRef(attention);
  useEffect(() => {
    if (focused.current === attention) return;
    focused.current = attention;
    problemPanel.current?.focus();
  }, [attention]);

  // An edit can remove the focused element, and the shortcuts only work while the focus is inside the designer. So each
  // edit on the canvas names the node to focus, a frame later when it is drawn or once the edit's dialog has closed.
  const landing = useRef<{ key?: string }>(undefined);
  const land = () => {
    const to = landing.current;
    landing.current = undefined;
    if (to) requestAnimationFrame(() => canvas.current?.focus(to.key) || region.current?.focus({ preventScroll: true }));
    return to !== undefined;
  };
  // The dialogs have no trigger element, so remember what to focus again when one is cancelled.
  const opener = useRef<Element | null>(null);
  const openPicker = (slot: Slot) => {
    opener.current = document.activeElement;
    setPicker(slot);
  };
  const askToRemove = (path: string) => {
    opener.current = document.activeElement;
    setRemoving({ def, path, open: true });
  };
  const onDialogClosed = (e: Event) => {
    e.preventDefault();
    if (land()) return;
    const from = opener.current;
    const back = from instanceof HTMLElement && from.isConnected && from !== document.body ? from : region.current;
    back?.focus({ preventScroll: true });
  };
  const dialogOpen = picker !== undefined || removing?.open === true;

  const apply = (next: WorkflowDefinition | undefined, then?: string) => {
    if (!next) return;
    setNotice(undefined);
    onChange(next);
    select(then);
    if (then !== undefined) requestAnimationFrame(() => canvas.current?.reveal(then, { whole: true }));
    landing.current = { key: then };
    if (!dialogOpen) land();
  };

  // The buttons pass the selection, the shortcuts the node that has the focus.
  const remove = (key: string | undefined) => {
    const index = triggerIndexOf(key);
    if (isStepKey(key)) {
      if (removalImpact(def, key).length > 0) return askToRemove(key);
      apply(removeStep(def, key));
    } else if (index !== undefined) apply(removeTrigger(def, index));
    else if (key === 'if' && def.if !== undefined) apply(withKey(def, 'if', undefined));
  };
  const placeOfKey = (key: string | undefined) => (isStepKey(key) && stepAt(def, key) ? placeOf(key) : undefined);
  const neighbour = (key: string | undefined, delta: -1 | 1) => {
    const place = placeOfKey(key);
    if (!place) return undefined;
    const to = place.index + delta;
    return to >= 0 && to < (place.list === 'steps' ? def.steps.length : childListLength(def, place.list)) ? to : undefined;
  };
  const move = (key: string | undefined, delta: -1 | 1) => {
    const place = placeOfKey(key);
    const to = neighbour(key, delta);
    if (!place || key === undefined || to === undefined) return;
    apply(moveStep(def, key, place.list, delta < 0 ? to : to + 1), `${place.list}[${to}]`);
  };
  const duplicate = (key: string | undefined) => {
    const out = isStepKey(key) ? duplicateStep(def, key) : undefined;
    if (out) apply(out.definition, out.path);
  };
  const addAfter = (key: string | undefined) => {
    const place = placeOfKey(key);
    openPicker(place ? { list: place.list, index: place.index + 1 } : { list: 'steps', index: def.steps.length });
  };

  const actions: DesignerActions = {
    select,
    add: openPicker,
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
    const back = (step: () => void) => {
      e.preventDefault();
      step();
      // Undoing an added step removes the focused node, and the next Ctrl+Z needs the focus in here.
      requestAnimationFrame(() => {
        if (document.activeElement === null || document.activeElement === document.body) region.current?.focus({ preventScroll: true });
      });
    };
    if (mod && e.key.toLowerCase() === 'z') return back(e.shiftKey ? onRedo : onUndo);
    if (mod && e.key.toLowerCase() === 'y') return back(onRedo);
    if (readOnly || !onCanvas || target.closest('[data-problem-panel]')) return;
    // Keys act on the focused node, which may not be the selected one. Slot buttons and the tools are outside any
    // node, so there the selection counts.
    const id = target.closest<HTMLElement>('.react-flow__node')?.dataset.id;
    const node = id === undefined ? undefined : layout.nodes.find((n) => n.id === id);
    const key = (node && nodeKey(node)) ?? selected;
    if (e.key === 'Delete' || e.key === 'Backspace') {
      e.preventDefault();
      remove(key);
    } else if (e.altKey && e.key === 'ArrowUp') {
      e.preventDefault();
      move(key, -1);
    } else if (e.altKey && e.key === 'ArrowDown') {
      e.preventDefault();
      move(key, 1);
    } else if (mod && e.key.toLowerCase() === 'd') {
      e.preventDefault();
      duplicate(key);
    } else if (e.key === 'Insert') {
      e.preventDefault();
      addAfter(key);
    }
  };

  const toolbar = (
    <Toolbar
      edit={
        readOnly
          ? undefined
          : {
              addLabel: `Add a step${stepPath ? ' after this one' : ''}`,
              onAdd: () => addAfter(selected),
              onAddTrigger: () => openPicker({ list: 'triggers', index: def.triggers?.length ?? 0 }),
              canMoveUp: neighbour(selected, -1) !== undefined,
              canMoveDown: neighbour(selected, 1) !== undefined,
              onMove: (delta) => move(selected, delta),
              canDuplicate: stepPath !== undefined,
              onDuplicate: () => duplicate(selected),
              canDelete: stepPath !== undefined || trigger !== undefined || conditionShown,
              onDelete: () => remove(selected),
            }
      }
    />
  );
  const steps = picker && picker.list !== 'triggers' ? paletteEntries(def, catalog, picker.list) : [];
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
      <div ref={region} role="region" aria-label="Workflow designer" tabIndex={-1} onKeyDown={onKeyDown} className="oas:flex oas:min-h-0 oas:flex-1 oas:flex-col oas:gap-3 oas:outline-none">
        <FrameGrid
          mainLabel="Flow"
          main={
            <Canvas
              ref={canvas}
              layout={layout}
              memory={memory}
              tools={
                <>
                  {toolbar}
                  {note || list.length > 0 ? (
                    // Both share this corner so that they do not overlap. 44px keeps clear of the tools.
                    <Panel position="top-right" style={{ left: 44 }} className="oas:pointer-events-none oas:flex oas:flex-col oas:items-end oas:gap-2">
                      {note}
                      {list.length > 0 ? (
                        <ProblemPanel
                          ref={problemPanel}
                          problems={list}
                          title={problemsTitle ?? plural(list.length, 'problem')}
                          open={listOpen}
                          onOpen={setListOpen}
                          where={(p) => whereText(def, catalog, placeProblem(def, p))}
                          onPick={(p) => {
                            const key = placeProblem(def, p).key || undefined;
                            select(key);
                            if (key !== undefined) canvas.current?.reveal(key, { cover: problemPanel.current });
                          }}
                          action={problemsAction}
                        />
                      ) : null}
                    </Panel>
                  ) : null}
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
        onCloseAutoFocus={onDialogClosed}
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
          onCloseAutoFocus={onDialogClosed}
          onPick={(made) => {
            setPicker(undefined);
            const index = def.triggers?.length ?? 0;
            apply(insertTrigger(def, index, made), `triggers[${index}]`);
          }}
        />
      ) : null}
      <DeleteStepDialog
        removal={removing}
        catalog={catalog}
        onCancel={() => setRemoving(removing && { ...removing, open: false })}
        onCloseAutoFocus={onDialogClosed}
        onConfirm={(path) => {
          apply(removeStep(def, path));
          setRemoving(removing && { ...removing, open: false });
        }}
      />
    </DesignerProvider>
  );
}

/** Stays until it is put away or the draft is edited. */
function MarksNote({ text, onDismiss }: { text: string; onDismiss: () => void }) {
  return (
    <div role="status" className="nodrag nopan oas:pointer-events-auto oas:flex oas:items-center oas:gap-2 oas:rounded-full oas:border oas:bg-background oas:py-0.5 oas:pr-0.5 oas:pl-3 oas:text-xs oas:text-muted-foreground oas:shadow-xs">
      <span aria-hidden className="oas:flex oas:items-center oas:gap-1">
        <span className="oas:size-2.5 oas:rounded-[3px] oas:border-2 oas:border-primary" />
        <span className="oas:size-2.5 oas:rounded-[3px] oas:border-2 oas:border-dashed oas:border-primary" />
      </span>
      <span>{text}</span>
      <Button type="button" variant="ghost" size="icon-xs" aria-label="Hide the assistant's marks" className="oas:rounded-full" onClick={onDismiss}>
        <XIcon aria-hidden />
      </Button>
    </div>
  );
}

const READER_WORDS: Record<string, string> = { if: 'Only when', cancel_on: 'Cancel the run when' };

interface Removal {
  def: WorkflowDefinition;
  path: string;
  open: boolean;
}

/** What reads a step that is about to be deleted, grouped by reader. Two places with the same name count as one. */
function readersOf({ def, path }: Removal, catalog: Catalog) {
  const readers = new Map<string, { name: string; id?: string; reads: Set<string> }>();
  for (const { id, readBy } of removalImpact(def, path)) {
    for (const at of readBy) {
      const step = stepAt(def, at);
      const name = step ? titleOf(catalog, step).title : (READER_WORDS[at] ?? at);
      const key = `${name} ${step?.id ?? ''}`;
      const reader = readers.get(key) ?? { name, id: step?.id, reads: new Set<string>() };
      reader.reads.add(id);
      readers.set(key, reader);
    }
  }
  return [...readers.values()];
}

/** Asks before deleting a step that others read, and lists them by their names on the canvas. */
function DeleteStepDialog({ removal, catalog, onCancel, onConfirm, onCloseAutoFocus }: { removal: Removal | undefined; catalog: Catalog; onCancel: () => void; onConfirm: (path: string) => void; onCloseAutoFocus: (e: Event) => void }) {
  return (
    <AlertDialog open={removal?.open ?? false} onOpenChange={(open) => !open && onCancel()}>
      <AlertDialogContent onCloseAutoFocus={onCloseAutoFocus}>
        <AlertDialogHeader>
          <AlertDialogTitle>Delete this step?</AlertDialogTitle>
          <AlertDialogDescription>The places below use its output and will not work until you change them. You can undo this.</AlertDialogDescription>
        </AlertDialogHeader>
        <ul aria-label="What reads it" className="oas:max-h-60 oas:divide-y oas:overflow-auto oas:rounded-md oas:border oas:text-sm">
          {(removal ? readersOf(removal, catalog) : []).map(({ name, id, reads }) => (
            <li key={`${name} ${id ?? ''}`} className="oas:px-3 oas:py-2">
              <span className="oas:font-medium">{name}</span> {id ? <InlineCode>{id}</InlineCode> : null} <span className="oas:text-muted-foreground">reads</span>{' '}
              {[...reads].map((r, i) => (
                <span key={r}>
                  {i > 0 ? ', ' : null}
                  <InlineCode>{r}</InlineCode>
                </span>
              ))}
            </li>
          ))}
        </ul>
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
          <Button variant="destructive" onClick={() => removal && onConfirm(removal.path)}>
            Delete
          </Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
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
function TriggerPalette({ def, catalog, onClose, onCloseAutoFocus, onPick }: { def: WorkflowDefinition; catalog: Catalog; onClose: () => void; onCloseAutoFocus: (e: Event) => void; onPick: (trigger: Trigger) => void }) {
  const connections = useConnections();
  // While the accounts load, Repository is offered: the server checks on save anyway.
  const entries = triggerEntries(catalog, def, { hasConnection: connections.data === undefined || connections.data.length > 0 });
  return (
    <Palette
      open
      onOpenChange={(open) => !open && onClose()}
      title="Add a trigger"
      entries={entries}
      onCloseAutoFocus={onCloseAutoFocus}
      onPick={(id) => {
        const entry = entries.find((t) => t.id === id);
        if (entry) onPick(entry.make(def));
        else onClose();
      }}
    />
  );
}
