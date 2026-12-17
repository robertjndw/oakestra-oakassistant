// What a workflow's `settings` block says, as form values, and how changed values go back into the
// definition. Generic: it knows the types of the backend's settings contract, never a template.
//
// A save sends the whole definition with only the values that changed. A setting written in short
// form (its value alone) stays in short form; one in long form changes only its `value`. Nothing is
// reordered, because the backend keeps the order of the block and shows it as the author wrote it.

import { z } from 'zod';

import type { Problem, WorkflowDefinition } from '../api/types';

export const EDITABLE_TYPES = ['boolean', 'number', 'integer', 'text', 'longtext', 'choice', 'label', 'labels', 'list', 'logins', 'map'] as const;
export type SettingType = (typeof EDITABLE_TYPES)[number];

export interface Option {
  value: string;
  label: string;
}

export interface Setting {
  name: string;
  /** What the definition says; anything outside `EDITABLE_TYPES` is shown but not editable. */
  type: string;
  /** The type is known and the value has the shape it needs. */
  editable: boolean;
  /** Written as its value alone. */
  short: boolean;
  value: unknown;
  label: string;
  help: string;
  group: string;
  min?: number;
  max?: number;
  maxLength?: number;
  maxItems?: number;
  options: Option[];
}

export interface MapRow {
  name: string;
  text: string;
}

/** The title of the section that holds the settings without a group. */
export const FIRST_SECTION = 'Settings';

export const isEditableType = (type: string): type is SettingType => (EDITABLE_TYPES as readonly string[]).includes(type);

const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);
const isStrings = (v: unknown): v is string[] => Array.isArray(v) && v.every((x) => typeof x === 'string');

/** "max_labels" becomes "Max labels". */
export function wordsOf(name: string): string {
  const text = name.replaceAll('_', ' ').trim();
  return text.charAt(0).toUpperCase() + text.slice(1);
}

/** The type of a setting written as its value alone, as the backend infers it. */
export function inferType(value: unknown): string {
  if (typeof value === 'boolean') return 'boolean';
  if (typeof value === 'number') return 'number';
  if (typeof value === 'string') return value.includes('\n') ? 'longtext' : 'text';
  if (isStrings(value)) return 'list';
  return 'unknown';
}

function shapeFits(type: string, value: unknown): boolean {
  switch (type) {
    case 'boolean':
      return typeof value === 'boolean';
    case 'number':
    case 'integer':
      return typeof value === 'number';
    case 'text':
    case 'longtext':
    case 'choice':
    case 'label':
      return typeof value === 'string';
    case 'labels':
    case 'list':
    case 'logins':
      return isStrings(value);
    case 'map':
      return isRecord(value) && Object.values(value).every((v) => typeof v === 'string');
    default:
      return false;
  }
}

const count = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? v : undefined);

function options(raw: unknown): Option[] {
  if (!Array.isArray(raw)) return [];
  return raw.flatMap((o): Option[] => (isRecord(o) && typeof o.value === 'string' ? [{ value: o.value, label: typeof o.label === 'string' && o.label ? o.label : wordsOf(o.value) }] : []));
}

/** The settings of a definition in the order of the block. */
export function readSettings(definition: WorkflowDefinition): Setting[] {
  const block = definition.settings;
  if (!isRecord(block)) return [];
  return Object.entries(block).map(([name, raw]): Setting => {
    const long = isRecord(raw) && 'value' in raw;
    const value = long ? raw.value : raw;
    const meta = long ? raw : {};
    const type = typeof meta.type === 'string' ? meta.type : inferType(value);
    const text = (key: string) => (typeof meta[key] === 'string' ? meta[key] : '');
    return {
      name,
      type,
      editable: isEditableType(type) && shapeFits(type, value),
      short: !long,
      value,
      label: text('label').trim() || wordsOf(name),
      help: text('help'),
      group: text('group').trim(),
      min: count(meta.min),
      max: count(meta.max),
      maxLength: count(meta.max_length),
      maxItems: count(meta.max_items),
      options: options(meta.options),
    };
  });
}

export interface Section {
  title: string;
  settings: Setting[];
}

/** The settings by group, the ungrouped ones first, each group where its first setting stands. */
export function sectionsOf(settings: readonly Setting[]): Section[] {
  const loose: Setting[] = [];
  const groups = new Map<string, Setting[]>();
  for (const s of settings) {
    if (!s.group || s.group === FIRST_SECTION) loose.push(s);
    else groups.set(s.group, [...(groups.get(s.group) ?? []), s]);
  }
  return [...(loose.length > 0 ? [{ title: FIRST_SECTION, settings: loose }] : []), ...[...groups].map(([title, list]) => ({ title, settings: list }))];
}

const text = (value: unknown) => (typeof value === 'string' ? value : '');

const lines = (value: string) => value.split('\n').map((l) => l.trim()).filter(Boolean);

const cleanLogin = (login: string) => login.replace(/^@/, '').trim();

/** A setting's value as its form control holds it. */
export function toForm(s: Setting): unknown {
  switch (s.type) {
    case 'list':
    case 'logins':
      return Array.isArray(s.value) ? (s.value as string[]).join('\n') : '';
    case 'map':
      return Object.entries(isRecord(s.value) ? s.value : {}).map(([name, text]): MapRow => ({ name, text: String(text) }));
    default:
      return s.value;
  }
}

/** What a form value means as the setting's value. */
export function fromForm(s: Setting, value: unknown): unknown {
  switch (s.type) {
    case 'list':
      return lines(text(value));
    case 'logins':
      return [...new Set(lines(text(value)).map(cleanLogin).filter(Boolean))];
    case 'labels':
      return (Array.isArray(value) ? value : []).map((v) => String(v).trim()).filter(Boolean);
    case 'map': {
      const rows = (Array.isArray(value) ? value : []) as MapRow[];
      return Object.fromEntries(rows.filter((r) => r.name.trim()).map((r) => [r.name.trim(), r.text]));
    }
    default:
      return value;
  }
}

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

/** The checks a value must pass before it is sent, from the setting's own bounds; the backend checks again. */
export function fieldSchema(s: Setting): z.ZodType {
  switch (s.type) {
    case 'boolean':
      return z.boolean();
    case 'number':
    case 'integer': {
      let n = z.number({ error: 'Enter a number.' });
      if (s.type === 'integer') n = n.int('Enter a whole number.');
      if (s.min !== undefined) n = n.min(s.min, `At least ${s.min}.`);
      if (s.max !== undefined) n = n.max(s.max, `At most ${s.max}.`);
      return n;
    }
    case 'text': {
      const max = s.maxLength ?? 1000;
      return z.string().max(max, `At most ${plural(max, 'character', 'characters')}.`);
    }
    case 'longtext': {
      const max = s.maxLength ?? 16000;
      return z.string().max(max, `At most ${plural(max, 'character', 'characters')}.`);
    }
    case 'label':
      return z.string().max(s.maxLength ?? 100, `At most ${s.maxLength ?? 100} characters.`);
    case 'labels': {
      const most = s.maxItems ?? 100;
      const each = s.maxLength ?? 100;
      return z.array(z.string().max(each, `Each label at most ${each} characters.`)).max(most, `At most ${plural(most, 'label', 'labels')}.`);
    }
    case 'list': {
      const most = s.maxItems ?? 100;
      const each = s.maxLength ?? 500;
      return z
        .string()
        .refine((v) => lines(v).length <= most, `At most ${plural(most, 'line', 'lines')}.`)
        .refine((v) => lines(v).every((l) => l.length <= each), `Each line at most ${each} characters.`);
    }
    case 'logins': {
      const most = s.maxItems ?? 50;
      return z.string().refine((v) => lines(v).length <= most, `At most ${plural(most, 'login', 'logins')}.`);
    }
    case 'map': {
      const max = s.maxLength ?? 16000;
      const most = s.maxItems ?? 100;
      return z
        .array(z.object({ name: z.string().max(100, 'At most 100 characters.'), text: z.string().max(max, `At most ${plural(max, 'character', 'characters')}.`) }))
        .max(most, `At most ${plural(most, 'row', 'rows')}.`)
        .superRefine((rows, ctx) => {
          const seen = new Set<string>();
          rows.forEach((r, i) => {
            const name = r.name.trim();
            if (!name && r.text.trim()) ctx.addIssue({ code: 'custom', path: [i, 'name'], message: 'Give this row a name or remove it.' });
            if (name && seen.has(name)) ctx.addIssue({ code: 'custom', path: [i, 'name'], message: 'Each name only once.' });
            seen.add(name);
          });
        });
    }
    default:
      return z.unknown();
  }
}

/** The form's `settings` object: a value for each editable setting. */
export function formValues(settings: readonly Setting[]): Record<string, unknown> {
  return Object.fromEntries(settings.filter((s) => s.editable).map((s) => [s.name, toForm(s)]));
}

export function formSchema(settings: readonly Setting[]) {
  return z.object({ settings: z.object(Object.fromEntries(settings.filter((s) => s.editable).map((s) => [s.name, fieldSchema(s)]))) });
}

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

/**
 * `definition` with the values of `next` written to the settings the form changed (compared with
 * what the form started from, so a value that was only tidied is not a change). The input is not
 * touched. Settings the form cannot edit are never written.
 */
export function applySettings(definition: WorkflowDefinition, next: Record<string, unknown>): WorkflowDefinition {
  const out = structuredClone(definition);
  const block = out.settings;
  if (!isRecord(block)) return out;
  for (const s of readSettings(definition)) {
    if (!s.editable || !(s.name in next) || same(next[s.name], toForm(s))) continue;
    const value = fromForm(s, next[s.name]);
    if (s.short) block[s.name] = value;
    else (block[s.name] as Record<string, unknown>).value = value;
  }
  return out;
}

/** Writes one value into a setting, whatever the form it is written in; a no-op when the setting does not exist. */
export function setSetting(definition: WorkflowDefinition, name: string, value: unknown): void {
  const block = definition.settings;
  if (!isRecord(block) || !(name in block)) return;
  const raw = block[name];
  if (isRecord(raw) && 'value' in raw) raw.value = value;
  else block[name] = value;
}

/** The value of a setting by name, if it has one. */
export function settingValue(definition: WorkflowDefinition, name: string): unknown {
  return readSettings(definition).find((s) => s.name === name)?.value;
}

const SETTING_PATH = /^settings\.([a-z][a-z0-9_]*)(?:[.[]|$)/;

/** The setting a problem's path points into, if it does. */
export const settingOf = (path: string): string | undefined => SETTING_PATH.exec(path)?.[1];

/**
 * The server's problems that point into a setting, by the form field they belong to. Every other
 * problem comes back under its own path, which no field has, so the form shows the failure
 * above itself.
 */
export function problemFields(problems: readonly Problem[], fields: ReadonlySet<string>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const p of problems) {
    const name = settingOf(p.path);
    const key = name && fields.has(name) ? `settings.${name}` : p.path || 'definition';
    out[key] = out[key] ? `${out[key]} ${p.message}` : p.message;
  }
  return out;
}

/** `error` carrying `fieldErrors`, without changing the error itself. */
export function withFieldErrors(error: unknown, fieldErrors: Record<string, string>): unknown {
  if (typeof error !== 'object' || error === null) return error;
  return Object.create(error, { fieldErrors: { value: fieldErrors, enumerable: true } });
}
