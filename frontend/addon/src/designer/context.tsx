import { createContext, useContext } from 'react';

import type { Catalog, WorkflowDefinition } from '../api/types';
import type { Samples } from './data';
import type { Slot } from './layout';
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
}

export interface DesignerState {
  def: WorkflowDefinition;
  catalog: Catalog;
  problems: ProblemMap;
  selected?: string;
  readOnly: boolean;
  actions: DesignerActions;
  /** Set where the canvas shows a run: each step then carries its state. */
  run?: RunOverlay;
  /** Values of a recent run, shown next to the fields they belong to. */
  samples?: Samples;
}

const Ctx = createContext<DesignerState | undefined>(undefined);

export const DesignerProvider = Ctx.Provider;

export function useDesigner(): DesignerState {
  const value = useContext(Ctx);
  if (!value) throw new Error('useDesigner needs a DesignerProvider');
  return value;
}

/** The MIME type a dragged step carries its path in. */
export const DRAG_TYPE = 'application/x-oakassistant-step';
