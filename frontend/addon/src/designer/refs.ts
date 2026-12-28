import type { WorkflowDefinition, WorkflowStep } from '../api/types';
import { isRecord } from '../values';

/** Maps a step id to its new id, or to undefined to leave a reference alone. */
type IdMap = (id: string) => string | undefined;

/** What a walk changes: the text of references (between braces, or a condition's field), and where an id stands alone. */
interface Rewriter {
  refs: (text: string) => string;
  id: IdMap;
}

const TEMPLATE = /\{\{([\s\S]*?)\}\}/g;
// An id is the whole identifier after the prefix, so renaming `plan` never touches `plan_b` or
// `steps.plan_b`, and a dot before the prefix means it is a field of something else.
const REF = /(?<![\w.-])(steps\.|loop\.previous\.)([a-z][a-z0-9_]*)(?![\w-])/g;

/** Rewrites the references to steps. */
export function stepIds(map: IdMap): Rewriter {
  return {
    id: map,
    refs: (text) =>
      text.replace(REF, (all, prefix: string, id: string) => {
        const next = map(id);
        return next === undefined ? all : prefix + next;
      }),
  };
}

/** Rewrites the references to one field of an agent's output, `steps.<id>.output.<from>`. */
export function outputField(id: string, from: string, to: string): Rewriter {
  const field = new RegExp(`(?<![\\w.-])((?:steps|loop\\.previous)\\.${id}\\.output\\.)${from.replace(/[^\w-]/g, '\\$&')}(?![\\w-])`, 'g');
  return { id: () => undefined, refs: (text) => text.replace(field, (_all, prefix: string) => prefix + to) };
}

// Only what sits between braces is a reference: the same words in prose stay as they are.
function inTemplates(text: string, rw: Rewriter): string {
  return text.replace(TEMPLATE, (_all, expr: string) => `{{${rw.refs(expr)}}}`);
}

function deep(value: unknown, rw: Rewriter): unknown {
  if (typeof value === 'string') return inTemplates(value, rw);
  if (Array.isArray(value)) return value.map((v) => deep(v, rw));
  if (isRecord(value)) return Object.fromEntries(Object.entries(value).map(([k, v]) => [k, deep(v, rw)]));
  return value;
}

function condition(value: unknown, rw: Rewriter): unknown {
  if (!isRecord(value)) return value;
  // run.step holds a step's id, so the value it is compared with has to be renamed too.
  const named = (v: unknown): unknown => (typeof v === 'string' ? (rw.id(v) ?? v) : v);
  return Object.fromEntries(
    Object.entries(value).map(([k, v]) => {
      if (k === 'field' && typeof v === 'string') return [k, rw.refs(v)];
      if ((k === 'all' || k === 'any') && Array.isArray(v)) return [k, v.map((c) => condition(c, rw))];
      if (k === 'not') return [k, condition(v, rw)];
      if (value.field === 'run.step' && (k === 'is' || k === 'in')) return [k, Array.isArray(v) ? v.map(named) : named(v)];
      return [k, deep(v, rw)];
    }),
  );
}

function matcher(value: unknown, rw: Rewriter): unknown {
  if (!isRecord(value)) return value;
  return Object.fromEntries(
    Object.entries(value).map(([k, v]) => {
      if (k === 'of' && typeof v === 'string') return [k, rw.id(v) ?? v];
      if (k === 'if') return [k, condition(v, rw)];
      return [k, deep(v, rw)];
    }),
  );
}

function cases(value: unknown, rw: Rewriter): unknown {
  if (!isRecord(value)) return value;
  return Object.fromEntries(Object.entries(value).map(([name, ms]) => [name, Array.isArray(ms) ? ms.map((m) => matcher(m, rw)) : ms]));
}

function withKeys(value: unknown, each: (key: string, v: unknown) => unknown): unknown {
  if (!isRecord(value)) return value;
  return Object.fromEntries(Object.entries(value).map(([k, v]) => [k, each(k, v) ?? v]));
}

/**
 * Rewrites the references of one step. `nested` false leaves the steps inside a container alone,
 * which is how a step's own references are told from its children's. Keys the designer does not
 * know pass through as they are.
 */
export function rewriteStep(step: WorkflowStep, rw: Rewriter, nested = true): WorkflowStep {
  const list = (steps: unknown) => (nested && Array.isArray(steps) ? steps.map((s) => rewriteStep(s as WorkflowStep, rw, nested)) : steps);
  const out = Object.fromEntries(
    Object.entries(step).map(([k, v]) => {
      switch (k) {
        case 'if':
          return [k, condition(v, rw)];
        case 'with':
        case 'end':
          return [k, deep(v, rw)];
        case 'wait':
          return [k, withKeys(v, (wk, wv) => (wk === 'for' ? cases(wv, rw) : deep(wv, rw)))];
        case 'repeat':
          return [
            k,
            withKeys(v, (rk, rv) => (rk === 'until' ? condition(rv, rw) : rk === 'cancel_on' ? cases(rv, rw) : rk === 'steps' ? list(rv) : undefined)),
          ];
        case 'branch':
          return [
            k,
            withKeys(v, (bk, bv) =>
              bk === 'else'
                ? list(bv)
                : bk === 'cases' && Array.isArray(bv)
                  ? bv.map((c) => withKeys(c, (ck, cv) => (ck === 'if' ? condition(cv, rw) : ck === 'steps' ? list(cv) : undefined)))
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
export function rewriteDefinition(def: WorkflowDefinition, rw: Rewriter): WorkflowDefinition {
  const out: WorkflowDefinition = { ...def, steps: def.steps.map((s) => rewriteStep(s, rw)) };
  if (def.finally) out.finally = def.finally.map((s) => rewriteStep(s, rw));
  if (def.if) out.if = condition(def.if, rw) as WorkflowDefinition['if'];
  if (def.cancel_on) out.cancel_on = cases(def.cancel_on, rw) as WorkflowDefinition['cancel_on'];
  return out;
}

/** The step ids a step reads in its own text, not counting the steps inside it. */
export function stepReads(step: WorkflowStep): Set<string> {
  const seen = new Set<string>();
  rewriteStep(
    step,
    stepIds((id) => {
      seen.add(id);
      return undefined;
    }),
    false,
  );
  return seen;
}

/** The step ids the definition's own condition and cancel_on read, by where they are written. */
export function definitionReads(def: WorkflowDefinition): { site: 'if' | 'cancel_on'; ids: Set<string> }[] {
  const reads = (site: 'if' | 'cancel_on', walk: (rw: Rewriter) => void) => {
    const ids = new Set<string>();
    walk(
      stepIds((id) => {
        ids.add(id);
        return undefined;
      }),
    );
    return { site, ids };
  };
  return [
    reads('if', (rw) => def.if && condition(def.if, rw)),
    reads('cancel_on', (rw) => def.cancel_on && cases(def.cancel_on, rw)),
  ];
}
