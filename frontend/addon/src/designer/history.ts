// Undo and redo over whole definitions: they are small and every edit already makes a new one, so
// a stack of them is simpler and safer than inverting operations.

export interface History<T> {
  past: T[];
  future: T[];
  /** What the last edit was about and when, so typing in one field is one undo step. */
  last?: { key: string; at: number };
}

export const emptyHistory = <T>(): History<T> => ({ past: [], future: [] });

const LIMIT = 100;
/** Edits of one field closer together than this are one step. */
const COALESCE_MS = 1000;

export function record<T>(history: History<T>, before: T, key: string | undefined, now: number): History<T> {
  const merge = key !== undefined && history.last?.key === key && now - history.last.at < COALESCE_MS && history.past.length > 0;
  return {
    past: merge ? history.past : [...history.past, before].slice(-LIMIT),
    future: [],
    last: key === undefined ? undefined : { key, at: now },
  };
}

export function undo<T>(history: History<T>, current: T): { history: History<T>; value: T } | undefined {
  const value = history.past[history.past.length - 1];
  if (value === undefined) return undefined;
  return { history: { past: history.past.slice(0, -1), future: [current, ...history.future] }, value };
}

export function redo<T>(history: History<T>, current: T): { history: History<T>; value: T } | undefined {
  const value = history.future[0];
  if (value === undefined) return undefined;
  return { history: { past: [...history.past, current], future: history.future.slice(1) }, value };
}
