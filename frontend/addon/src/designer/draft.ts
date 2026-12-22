import { useState } from 'react';

import type { WorkflowDefinition } from '../api/types';
import { emptyHistory, type History, record, redo as redoHistory, undo as undoHistory } from './history';

// The server writes its canonical JSON with its own key order, so two drafts that mean the same
// must compare equal whatever order their keys came in. Array order is meaningful and kept.
const canonical = (v: unknown): unknown =>
  Array.isArray(v)
    ? v.map(canonical)
    : v !== null && typeof v === 'object'
      ? Object.fromEntries(
          Object.entries(v as Record<string, unknown>)
            .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
            .map(([k, x]) => [k, canonical(x)]),
        )
      : v;

export const sameJson = (a: unknown, b: unknown): boolean => JSON.stringify(canonical(a)) === JSON.stringify(canonical(b));

interface State {
  /** Set while the designer holds edits that differ from the saved definition. */
  def?: WorkflowDefinition;
  /** The YAML view's text when it differs from the saved export: typed there, or the server's writing of `def`. */
  yaml?: string;
  /** Set once the text was typed in: from then on the YAML holds the edits and `def` is stale. */
  yamlEdited?: boolean;
  history: History<WorkflowDefinition>;
}

/**
 * One draft for both views. Edits live on one side at a time; the other view is converted by the
 * server when the user switches, so the two never disagree. A YAML text that was only looked at keeps
 * the designer's draft and its undo history, so a look at the YAML costs nothing. A draft that equals
 * what was loaded is no draft at all, which keeps switching views from marking anything as edited.
 */
export function useDraft(base: WorkflowDefinition, exported: string | undefined) {
  const [state, setState] = useState<State>({ history: emptyHistory() });
  const definition = state.def ?? base;
  const yaml = state.yaml ?? exported ?? '';

  // Any change of the designer's draft makes a written YAML stale.
  const withDef = (next: WorkflowDefinition, history: History<WorkflowDefinition>): State => ({ def: sameJson(next, base) ? undefined : next, history });

  return {
    definition,
    yaml,
    dirty: state.def !== undefined || state.yamlEdited === true,
    /** Which side holds edits: where a save reads from. */
    source: state.yamlEdited ? ('yaml' as const) : state.def !== undefined ? ('definition' as const) : undefined,
    /** The YAML view's text already matches the designer's draft, so switching there needs no server. */
    yamlCurrent: state.yamlEdited === true || state.def === undefined || state.yaml !== undefined,
    canUndo: state.history.past.length > 0,
    canRedo: state.history.future.length > 0,
    /** `key` names the field being typed in, so a run of keystrokes is one undo step. */
    setDefinition: (next: WorkflowDefinition, key?: string) =>
      setState((s) => withDef(next, record(s.history, s.def ?? base, key, Date.now()))),
    setYaml: (text: string) => setState(text === exported ? { history: emptyHistory() } : { yaml: text, yamlEdited: true, history: emptyHistory() }),
    /** The server's reading of the YAML replaces it as the designer's draft. */
    adoptDefinition: (next: WorkflowDefinition) => setState({ def: sameJson(next, base) ? undefined : next, history: emptyHistory() }),
    /** The server's YAML for the designer's draft, shown in the YAML view until either side is edited. */
    adoptYaml: (text: string) => setState((s) => ({ ...s, yaml: text, yamlEdited: false })),
    undo: () =>
      setState((s) => {
        const out = undoHistory(s.history, s.def ?? base);
        return out ? withDef(out.value, out.history) : s;
      }),
    redo: () =>
      setState((s) => {
        const out = redoHistory(s.history, s.def ?? base);
        return out ? withDef(out.value, out.history) : s;
      }),
    discard: () => setState({ history: emptyHistory() }),
  };
}
