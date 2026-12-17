import type { Condition, Json } from '../../api/types';
import { type DataNode, elemOf, typeWords } from '../data';

/*
 * What the condition editor reads and writes, kept apart from its controls so the round trips can be
 * tested: a shape the editor shows is written back exactly as it was read until someone changes it.
 */

export type Kind = 'check' | 'all' | 'any' | 'not' | 'ask' | 'unsupported';

export const OPERATORS = ['is', 'in', 'contains', 'exists', 'gt', 'gte', 'lt', 'lte'] as const;
export type Operator = (typeof OPERATORS)[number];

const isRecord = (v: unknown): v is Condition => typeof v === 'object' && v !== null && !Array.isArray(v);

/** Which shape a condition has, or `unsupported` when it has keys or a mix the editor would lose. */
export function kindOf(c: unknown): Kind {
  if (!isRecord(c)) return 'unsupported';
  const keys = Object.keys(c);
  const only = (...allowed: string[]) => keys.every((k) => allowed.includes(k));
  if (keys.length === 1 && (keys[0] === 'all' || keys[0] === 'any')) return Array.isArray(c[keys[0]]) ? keys[0] : 'unsupported';
  if (keys.length === 1 && keys[0] === 'not') return isRecord(c.not) ? 'not' : 'unsupported';
  if (keys.includes('ask')) return typeof c.ask === 'string' && only('ask', 'threshold') ? 'ask' : 'unsupported';
  const ops = keys.filter((k) => (OPERATORS as readonly string[]).includes(k));
  if (typeof c.field === 'string' && ops.length === 1 && keys.length === 2) return 'check';
  return 'unsupported';
}

/** True when the editor can show every part of the condition. */
export function representable(c: unknown): boolean {
  switch (kindOf(c)) {
    case 'check':
    case 'ask':
      return true;
    case 'not':
      return representable((c as Condition).not);
    case 'all':
    case 'any':
      return (((c as Condition).all ?? (c as Condition).any) as unknown[]).every(representable);
    default:
      return false;
  }
}

/** One field check, with a `not` around it folded into its wording. */
export interface Check {
  field: string;
  op: Operator;
  value: Json;
  /** Written as `not: { ... }` around the check. */
  negated: boolean;
}

/** The check a condition is, also through one `not`; undefined for anything else. */
export function readCheck(c: Condition): Check | undefined {
  if (kindOf(c) === 'not' && kindOf(c.not) === 'check') {
    const inner = readCheck(c.not!);
    return inner && { ...inner, negated: true };
  }
  if (kindOf(c) !== 'check') return undefined;
  const op = OPERATORS.find((o) => o in c)!;
  return { field: c.field!, op, value: c[op as keyof Condition] as Json, negated: false };
}

export function writeCheck(ch: Check): Condition {
  const inner: Condition = { field: ch.field, [ch.op]: ch.value };
  return ch.negated ? { not: inner } : inner;
}

/** How a field is compared, from its type: what validate.go's operator allows. */
export type Family = 'text' | 'login' | 'enum' | 'number' | 'boolean' | 'list' | 'object' | 'any';

export function familyOf(node: Pick<DataNode, 'type' | 'enum' | 'children'> | undefined): Family {
  if (!node) return 'any';
  const t = node.type;
  if (t === 'any') return 'any';
  if (elemOf(t)[0] === 'list') return 'list';
  if (node.children?.length || elemOf(t)[0] === 'map') return 'object';
  if (t === 'boolean') return 'boolean';
  if (t === 'integer' || t === 'number') return 'number';
  if (t === 'string' && node.enum?.length) return 'enum';
  if (t === 'string') return 'text';
  // A login, a branch or a repository is compared like text, but only text has contains.
  if (t === 'login' || t === 'branch' || t === 'repository') return 'login';
  // Data from outside and objects are only ever checked for being there.
  return 'object';
}

/** An operator as the editor offers it: an operator, maybe the negated wording. */
export interface Choice {
  key: string;
  op: Operator;
  negated: boolean;
  words: string;
}

const choice = (op: Operator, negated: boolean, words: string): Choice => ({ key: `${negated ? 'not:' : ''}${op}`, op, negated, words });

const IS = choice('is', false, 'is');
const IS_NOT = choice('is', true, 'is not');
const IN = choice('in', false, 'is one of');
const NOT_IN = choice('in', true, 'is none of');
const CONTAINS = choice('contains', false, 'contains');
const NOT_CONTAINS = choice('contains', true, 'does not contain');
const EXISTS = choice('exists', false, 'exists');
const NOT_EXISTS = choice('exists', true, 'does not exist');
const COMPARE = [choice('gt', false, 'is more than'), choice('gte', false, 'is at least'), choice('lt', false, 'is less than'), choice('lte', false, 'is at most')];

const BY_FAMILY: Record<Family, Choice[]> = {
  text: [IS, IS_NOT, IN, NOT_IN, CONTAINS, NOT_CONTAINS, EXISTS, NOT_EXISTS],
  login: [IS, IS_NOT, IN, NOT_IN, EXISTS, NOT_EXISTS],
  enum: [IS, IS_NOT, IN, NOT_IN, EXISTS, NOT_EXISTS],
  number: [IS, IS_NOT, IN, NOT_IN, ...COMPARE, EXISTS, NOT_EXISTS],
  boolean: [IS, IS_NOT, EXISTS, NOT_EXISTS],
  list: [CONTAINS, NOT_CONTAINS, EXISTS, NOT_EXISTS],
  object: [EXISTS, NOT_EXISTS],
  any: [IS, IS_NOT, IN, NOT_IN, CONTAINS, NOT_CONTAINS, ...COMPARE, EXISTS, NOT_EXISTS],
};

const ALL_CHOICES = BY_FAMILY.any;

export const choicesFor = (family: Family): Choice[] => BY_FAMILY[family];

/** The choice a check shows as. `exists: false` reads as "does not exist", and is kept as written. */
export function choiceOf(ch: Check): Choice {
  const negated = ch.op === 'exists' && ch.value === false ? !ch.negated : ch.negated;
  return ALL_CHOICES.find((c) => c.op === ch.op && c.negated === negated) ?? choice(ch.op, negated, ch.op);
}

/** True when the check's operator and value still make sense for a field of this family. */
export function fits(ch: Check, family: Family, node?: Pick<DataNode, 'enum'>): boolean {
  if (!choicesFor(family).some((c) => c.op === ch.op)) return false;
  if (ch.op === 'exists') return typeof ch.value === 'boolean';
  if (typeof ch.value === 'string' && ch.value.includes('{{')) return true;
  const scalar = (v: Json): boolean => {
    switch (family) {
      case 'number':
        return typeof v === 'number';
      case 'boolean':
        return typeof v === 'boolean';
      case 'enum':
        return typeof v === 'string' && (node?.enum ?? []).some((e) => e.toLowerCase() === v.toLowerCase());
      case 'text':
      case 'login':
      case 'list':
        return typeof v === 'string';
      default:
        return true;
    }
  };
  if (ch.op === 'in') return Array.isArray(ch.value) && ch.value.length > 0 && ch.value.every(scalar);
  return scalar(ch.value);
}

/** A starting value for an operator on a field of this family. */
export function emptyValue(op: Operator, family: Family, node?: Pick<DataNode, 'enum'>): Json {
  if (op === 'exists') return true;
  const first: Json = family === 'number' ? 0 : family === 'boolean' ? true : family === 'enum' ? (node?.enum?.[0] ?? '') : '';
  return op === 'in' ? (family === 'enum' ? [] : [first]) : op === 'gt' || op === 'gte' || op === 'lt' || op === 'lte' ? 0 : first;
}

/**
 * The check after a new field was chosen: operator and value stay when they still fit the field's
 * type, else the field's first operator with an empty value.
 */
export function withField(ch: Check, field: string, node: DataNode | undefined): Check {
  const family = familyOf(node);
  const next = { ...ch, field };
  if (fits(next, family, node)) return next;
  const keep = choicesFor(family).find((c) => c.op === ch.op && c.negated === ch.negated) ?? choicesFor(family)[0]!;
  const moved = { field, op: keep.op, negated: keep.negated, value: emptyValue(keep.op, family, node) };
  return moved;
}

/** One entry of the comparison list: what it says and the check it makes of the current one. */
export interface Comparison {
  key: string;
  words: string;
  next: Check;
}

/**
 * The comparisons offered for a check. For a yes or no field the value is part of the wording ("is
 * true"), so there is no second control. What is written is always among them, even where it does not
 * fit the field, so opening a condition never changes it.
 */
export function comparisons(ch: Check, node: DataNode | undefined): { current: string; list: Comparison[] } {
  const family = familyOf(node);
  const now = choiceOf(ch);
  const templated = typeof ch.value === 'string' && ch.value.includes('{{');
  const bool = (value: boolean, negated: boolean): Comparison => ({ key: `${negated ? 'not:' : ''}is:${value}`, words: `is ${negated ? 'not ' : ''}${value}`, next: { field: ch.field, op: 'is', negated, value } });
  const plain = (c: Choice): Comparison => {
    // Moving between is and is not keeps what was written; anything else starts from an empty value.
    const keep = c.op === ch.op && c.op !== 'exists';
    return { key: c.key, words: c.words, next: c.key === now.key ? ch : { field: ch.field, op: c.op, negated: c.negated, value: keep ? ch.value : emptyValue(c.op, family, node) } };
  };
  const asBool = family === 'boolean' && !templated;
  const list = asBool ? [bool(true, false), bool(false, false), bool(true, true), ...choicesFor(family).filter((c) => c.op !== 'is').map(plain)] : choicesFor(family).map(plain);
  const own = asBool && ch.op === 'is' && typeof ch.value === 'boolean' ? bool(ch.value, ch.negated) : plain(now);
  return { current: own.key, list: list.some((c) => c.key === own.key) ? list : [own, ...list] };
}

/** How a check reads on its row: the comparison, then the values to set apart from it. */
export function checkWords(ch: Check): { words: string; values: string[] } {
  const { words } = choiceOf(ch);
  if (ch.op === 'exists') return { words, values: [] };
  if (ch.op === 'is' && typeof ch.value === 'boolean') return { words: `${words} ${ch.value}`, values: [] };
  if (ch.op === 'is' && ch.value === '') return { words: `${words} empty`, values: [] };
  return { words, values: (Array.isArray(ch.value) ? ch.value : [ch.value]).map((v) => (typeof v === 'string' ? v.replace(/^\{\{\s*([^{}]+?)\s*\}\}$/, '$1') : JSON.stringify(v))) };
}

/** A field's name without where it comes from: `steps.triage.output.needs_info` is "needs info". */
export function fieldName(path: string): string {
  const rest = path.replace(/^(loop\.previous\.[^.]+|steps\.[^.]+|item|event|settings|run|loop)\./, '').replace(/^output\./, '');
  return rest.replaceAll('_', ' ').replaceAll('.', ' › ');
}

/** A group as the editor shows it: its conditions, how they are joined and whether a `not` is around it. */
export interface Group {
  items: Condition[];
  join: 'all' | 'any';
  negated: boolean;
}

export function readGroup(c: Condition): Group | undefined {
  const kind = kindOf(c);
  if (kind === 'all' || kind === 'any') return { items: c[kind]!, join: kind, negated: false };
  const inner = kind === 'not' ? kindOf(c.not) : undefined;
  if (inner === 'all' || inner === 'any') return { items: c.not![inner]!, join: inner, negated: true };
  return undefined;
}

export function writeGroup(g: Group): Condition {
  const inner: Condition = { [g.join]: g.items };
  return g.negated ? { not: inner } : inner;
}

/** The heading of a group. */
export const groupWords = (g: Pick<Group, 'join' | 'negated'>): string => (g.join === 'all' ? (g.negated ? 'Not all of' : 'All of') : g.negated ? 'None of' : 'At least one of');

const shown = (v: Json): string => (typeof v === 'string' ? `"${v}"` : Array.isArray(v) ? v.map(shown).join(', ') : JSON.stringify(v));

/** A condition as a sentence, for its summary: `item.labels contains "bug" and not ask ...`. */
export function sentence(c: Condition | undefined, depth = 0): string {
  if (c === undefined) return '';
  const wrap = (s: string) => (depth > 0 ? `(${s})` : s);
  const ch = readCheck(c);
  if (ch) {
    const words = choiceOf(ch).words;
    if (ch.op === 'exists') return `${ch.field} ${words}`;
    return `${ch.field} ${words} ${shown(ch.value)}`;
  }
  switch (kindOf(c)) {
    case 'all':
      return c.all!.length === 0 ? 'always' : wrap(c.all!.map((x) => sentence(x, depth + 1)).join(' and '));
    case 'any':
      return c.any!.length === 0 ? 'never' : wrap(c.any!.map((x) => sentence(x, depth + 1)).join(' or '));
    case 'not':
      return `not ${sentence(c.not, depth + 1)}`;
    case 'ask':
      return `the model answers yes to "${c.ask ?? ''}"`;
    default:
      return 'a condition shown as it is written';
  }
}

/** A condition in one readable line, for a node's subtitle or a summary. */
export const conditionSummary = (c: Condition | undefined): string => sentence(c);

/** A field as people read it in a picker: its name, where it comes from and its type. */
export const fieldWords = (node: DataNode, source: string): string => `${node.name} (${source}, ${typeWords(node.type)})`;
