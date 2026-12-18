import { createContext, type ReactNode, useContext, useState } from 'react';

import type { Catalog, Trigger, TriggerInfo, WorkflowDefinition } from '../api/types';
import type { Mark } from '../assistant/changes';
import type { Samples } from './data';
import type { Slot } from './layout';
import type { LiveState } from './live';
import type { ProblemMap } from './problems';
import type { RunOverlay } from './run-overlay';

export interface DesignerActions {
  select: (key: string | undefined) => void;
  /** Opens the palette for a slot, or for a new trigger when the slot's list is `triggers`. */
  add: (slot: Slot) => void;
  /** Moves the step at `from` into the slot. */
  drop: (from: string, slot: Slot) => void;
  /** The words of a slot for a screen reader: "after Plan", "at the start of the lane". */
  describe: (slot: Slot) => string;
  /** Replaces the definition. Edits of one field pass the same key, so typing is one undo step. */
  change: (next: WorkflowDefinition, key?: string) => void;
  /**
   * Opens the pop-up with this key, or closes whichever is open when given nothing; with `from`, it
   * closes only if that pop-up is still the open one. One at a time, so the canvas can close it on a
   * click, a pan or a zoom. Left out where nothing owns the state (the run diagram); `usePopup` then
   * keeps it in the pop-up itself.
   */
  popup?: (key: string | undefined, from?: string) => void;
}

export interface DesignerState {
  def: WorkflowDefinition;
  catalog: Catalog;
  problems: ProblemMap;
  selected?: string;
  /** Key of the pop-up that is open on the canvas, if any. */
  popup?: string;
  readOnly: boolean;
  actions: DesignerActions;
  /** Set where the canvas shows a run: each step then carries its state. */
  run?: RunOverlay;
  /** Values of a recent run, shown next to the fields they belong to. */
  samples?: Samples;
  /** Nodes the assistant added or changed, by the key a node selects. */
  marks?: ReadonlyMap<string, Mark>;
  /** Set only by the editor of a saved workflow: the triggers then say whether they are live. */
  live?: LiveState;
  /** What a selected trigger shows beside its form, for a trigger the server knows; the page fills it so the designer imports no page. */
  triggerExtra?: (info: TriggerInfo, trigger: Trigger) => ReactNode;
}

const Ctx = createContext<DesignerState | undefined>(undefined);

export const DesignerProvider = Ctx.Provider;

export function useDesigner(): DesignerState {
  const value = useContext(Ctx);
  if (!value) throw new Error('useDesigner needs a DesignerProvider');
  return value;
}

/**
 * Whether the pop-up with this key is open, how to open or close it, and whether another one is
 * open instead (a closing pop-up must then not take the focus back, or the new one would see the
 * focus leave and close at once).
 */
export function usePopup(key: string): [boolean, (open: boolean) => void, boolean] {
  const { popup, actions } = useDesigner();
  const [local, setLocal] = useState(false);
  if (!actions.popup) return [local, setLocal, false];
  const set = actions.popup;
  // A pop-up that is being replaced reports its close after the next one opened, so closing only counts while this key is still the open one.
  return [popup === key, (open) => (open ? set(key) : set(undefined, key)), popup !== undefined && popup !== key];
}

/** The MIME type a dragged step carries its path in. */
export const DRAG_TYPE = 'application/x-oakassistant-step';
