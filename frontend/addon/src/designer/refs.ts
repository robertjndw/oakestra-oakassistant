import type { WorkflowDefinition, WorkflowStep } from '../api/types';

/** Maps a step id to its new id, or to undefined to leave a reference alone. */
export type IdMap = (id: string) => string | undefined;

type Obj = Record<string, unknown>;

const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v);

const TEMPLATE = /\{\{([\s\S]*?)\}\}/g;
// An id is the whole identifier after the prefix, so renaming `plan` never touches `plan_b` or
// `steps.plan_b`, and a dot before the prefix means it is a field of something else.
const REF = /(?<![A-Za-z0-9_.])(steps\.|loop\.previous\.)([a-z][a-z0-9_]*)(?![A-Za-z0-9_])/g;

function refsIn(text: string, map: IdMap): string {
  return text.replace(REF, (all, prefix: string, id: string) => {
    const next = map(id);
    return next === undefined ? all : prefix + next;
  });
}

// Only what sits between braces is a reference: the same words in prose stay as they are.
function inTemplates(text: string, map: IdMap): string {
  return text.replace(TEMPLATE, (_all, expr: string) => `{{${refsIn(expr, map)}}}`);
}

function deep(value: unknown, map: IdMap): unknown {
  if (typeof value === 'string') return inTemplates(value, map);
  if (Array.isArray(value)) return value.map((v) => deep(v, map));
  if (isObj(value)) return Object.fromEntries(Object.entries(value).map(([k, v]) => [k, deep(v, map)]));
  return value;
}

function condition(value: unknown, map: IdMap): unknown {
  if (!isObj(value)) return value;
  return Object.fromEntries(
    Object.entries(value).map(([k, v]) => {
      if (k === 'field' && typeof v === 'string') return [k, refsIn(v, map)];
      if ((k === 'all' || k === 'any') && Array.isArray(v)) return [k, v.map((c) => condition(c, map))];
      if (k === 'not') return [k, condition(v, map)];
      return [k, deep(v, map)];
    }),
  );
}

function matcher(value: unknown, map: IdMap): unknown {
  if (!isObj(value)) return value;
  return Object.fromEntries(
    Object.entries(value).map(([k, v]) => {
      if (k === 'of' && typeof v === 'string') return [k, map(v) ?? v];
      if (k === 'if') return [k, condition(v, map)];
      return [k, deep(v, map)];
    }),
  );
}

function cases(value: unknown, map: IdMap): unknown {
  if (!isObj(value)) return value;
  return Object.fromEntries(Object.entries(value).map(([name, ms]) => [name, Array.isArray(ms) ? ms.map((m) => matcher(m, map)) : ms]));
}

function withKeys(value: unknown, each: (key: string, v: unknown) => unknown): unknown {
  if (!isObj(value)) return value;
  return Object.fromEntries(Object.entries(value).map(([k, v]) => [k, each(k, v) ?? v]));
}

/**
 * Rewrites the references of one step. `nested` false leaves the steps inside a container alone,
 * which is how a step's own references are told from its children's. Keys the designer does not
 * know pass through as they are.
 */
export function rewriteStep(step: WorkflowStep, map: IdMap, nested = true): WorkflowStep {
  const list = (steps: unknown) => (nested && Array.isArray(steps) ? steps.map((s) => rewriteStep(s as WorkflowStep, map, nested)) : steps);
  const out = Object.fromEntries(
    Object.entries(step).map(([k, v]) => {
      switch (k) {
        case 'if':
          return [k, condition(v, map)];
        case 'with':
        case 'end':
          return [k, deep(v, map)];
        case 'wait':
          return [k, withKeys(v, (wk, wv) => (wk === 'for' ? cases(wv, map) : deep(wv, map)))];
        case 'repeat':
          return [
            k,
            withKeys(v, (rk, rv) => (rk === 'until' ? condition(rv, map) : rk === 'cancel_on' ? cases(rv, map) : rk === 'steps' ? list(rv) : undefined)),
          ];
        case 'branch':
          return [
            k,
            withKeys(v, (bk, bv) =>
              bk === 'else'
                ? list(bv)
                : bk === 'cases' && Array.isArray(bv)
                  ? bv.map((c) => withKeys(c, (ck, cv) => (ck === 'if' ? condition(cv, map) : ck === 'steps' ? list(cv) : undefined)))
                  : undefined,
            ),
          ];
        case 'parallel':
          return [
            k,
            withKeys(v, (pk, pv) =>
              pk === 'lanes' && Array.isArray(pv) ? pv.map((l) => withKeys(l, (lk, lv) => (lk === 'steps' ? list(lv) : undefined))) : undefined,
            ),
          ];
        default:
          return [k, v];
      }
    }),
  );
  return out;
}

/** Rewrites every reference a definition makes to a step: its steps, finally, condition and cancel_on. */
export function rewriteDefinition(def: WorkflowDefinition, map: IdMap): WorkflowDefinition {
  const out: WorkflowDefinition = { ...def, steps: def.steps.map((s) => rewriteStep(s, map)) };
  if (def.finally) out.finally = def.finally.map((s) => rewriteStep(s, map));
  if (def.if) out.if = condition(def.if, map) as WorkflowDefinition['if'];
  if (def.cancel_on) out.cancel_on = cases(def.cancel_on, map) as WorkflowDefinition['cancel_on'];
  return out;
}

/** The step ids a step reads in its own text, not counting the steps inside it. */
export function stepReads(step: WorkflowStep): Set<string> {
  const seen = new Set<string>();
  rewriteStep(
    step,
    (id) => {
      seen.add(id);
      return undefined;
    },
    false,
  );
  return seen;
}

/** The step ids the definition's own condition and cancel_on read, by where they are written. */
export function definitionReads(def: WorkflowDefinition): { site: 'if' | 'cancel_on'; ids: Set<string> }[] {
  const reads = (site: 'if' | 'cancel_on', walk: (map: IdMap) => void) => {
    const ids = new Set<string>();
    walk((id) => {
      ids.add(id);
      return undefined;
    });
    return { site, ids };
  };
  return [
    reads('if', (map) => def.if && condition(def.if, map)),
    reads('cancel_on', (map) => def.cancel_on && cases(def.cancel_on, map)),
  ];
}
