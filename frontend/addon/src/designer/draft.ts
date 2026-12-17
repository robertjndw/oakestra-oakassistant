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
  /** Set while the YAML view holds a text that differs from the saved export. */
  yaml?: string;
  history: History<WorkflowDefinition>;
}

/**
 * One draft for both views. At most one of `def` and `yaml` holds the edits; the other view is
 * converted by the server when the user switches, so the two never disagree. A draft that equals
 * what was loaded is no draft at all, which keeps switching views from marking anything as edited.
 */
export function useDraft(base: WorkflowDefinition, exported: string | undefined) {
  const [state, setState] = useState<State>({ history: emptyHistory() });
  const definition = state.def ?? base;
  const yaml = state.yaml ?? exported ?? '';

  const withDef = (next: WorkflowDefinition, history: History<WorkflowDefinition>): State => ({ def: sameJson(next, base) ? undefined : next, history });

  return {
    definition,
    yaml,
    dirty: state.def !== undefined || state.yaml !== undefined,
    /** Which side holds edits: where a save reads from. */
    source: state.yaml !== undefined ? ('yaml' as const) : state.def !== undefined ? ('definition' as const) : undefined,
    canUndo: state.history.past.length > 0,
    canRedo: state.history.future.length > 0,
    /** `key` names the field being typed in, so a run of keystrokes is one undo step. */
    setDefinition: (next: WorkflowDefinition, key?: string) =>
      setState((s) => withDef(next, record(s.history, s.def ?? base, key, Date.now()))),
    setYaml: (text: string) => setState({ yaml: text === exported ? undefined : text, history: emptyHistory() }),
    /** The server's reading of the YAML replaces it as the designer's draft. */
    adoptDefinition: (next: WorkflowDefinition) => setState({ def: sameJson(next, base) ? undefined : next, history: emptyHistory() }),
    /** The server's YAML for the designer's draft replaces it as the YAML view's. */
    adoptYaml: (text: string) => setState((s) => ({ yaml: text === exported ? undefined : text, history: s.history })),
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
