import type { Catalog, CatalogOutput, CatalogStep, Json, Match, WorkflowDefinition, WorkflowStep } from '../api/types';
import { eventOf, lacksItem, stepType, titleOf } from './catalog';
import { isRecord } from '../values';
import { readSettings } from '../workflows/settings';
import { parsePath, previousIterationSteps, repositoryEvents, stepAt, stepsBefore } from './model';

/**
 * One value a template or condition can read, with what is known about its shape. This is the one
 * model of a workflow's data in the designer: the flow's output chips, the value picker, the input
 * and output tabs and the condition editor all draw it, so none of them can offer a path another denies.
 */
export interface DataNode {
  /** What goes between the braces: `item.labels`, `steps.triage.type`. */
  path: string;
  /** The last part of the path, for a tree. */
  name: string;
  type: string;
  description: string;
  /** The only values it can take, when the catalog or the definition says. */
  enum?: string[];
  /** The fields inside, when the type has any. */
  children?: DataNode[];
  /** True for data whose shape nobody declares (a webhook's body): any path below it is allowed. */
  open?: boolean;
  /** Set on `settings.<name>`: a constant put in place before anything else reads the definition. */
  setting?: { value: unknown };
}

export interface DataGroup {
  /** `event`, `item`, `step:<id>`, `previous:<id>`, `loop`, `run` or `settings`. */
  id: string;
  title: string;
  icon?: string;
  nodes: DataNode[];
}

/** Values of a real run, by the same paths a template reads: `steps.triage.type`. */
export interface Samples {
  /** What the values are from, for the reader: "run of 3 May, 14:02". */
  label: string;
  values: Record<string, unknown>;
}

// An event holds an item, which holds nothing of its own kind, so three levels reach every field there is.
const MAX_DEPTH = 3;


// The server lets a path go on below these (Catalog.field): their fields are not declared anywhere.
const isOpenType = (type: string) => type === 'data' || type === 'any' || type.startsWith('map<');

function nodeOf(catalog: Catalog, prefix: string, o: CatalogOutput, depth = 0): DataNode {
  const path = `${prefix}.${o.name}`;
  const fields = depth < MAX_DEPTH ? catalog.types.find((t) => t.name === o.type)?.fields : undefined;
  return {
    path,
    name: o.name,
    type: o.type,
    description: o.description,
    ...(o.enum?.length ? { enum: o.enum } : {}),
    ...(fields?.length ? { children: fields.map((f) => nodeOf(catalog, path, f, depth + 1)) } : {}),
    ...(isOpenType(o.type) ? { open: true } : {}),
  };
}

/** The catalog type a form field's value has in templates. */
export const FORM_TYPES: Record<string, string> = { text: 'string', longtext: 'string', choice: 'string', boolean: 'boolean', number: 'number', integer: 'integer' };

const typeFields = (catalog: Catalog, type: string): CatalogOutput[] => catalog.types.find((t) => t.name === type)?.fields ?? [];

/** What the run's item is: an issue or a pull request when every event agrees, else either. */
export function itemTypeOf(def: WorkflowDefinition, catalog: Catalog): 'issue' | 'pull' | 'item' {
  const kinds = new Set(repositoryEvents(def).map(({ match }) => match.on ?? eventOf(catalog, match.event)?.item));
  const [only] = kinds;
  return kinds.size === 1 && (only === 'issue' || only === 'pull') ? only : 'item';
}

const eventName = (m: Match): string | undefined => (m.command !== undefined ? 'comment.created' : m.event);

function itemlessEvent(def: WorkflowDefinition, catalog: Catalog): DataNode[] {
  const names = (def.triggers ?? []).flatMap((t) => (t.event ? [t.event] : []));
  const out: DataNode[] = [{ path: 'event.name', name: 'name', type: 'string', description: 'The name of the event that started the run.', enum: names }];
  for (const t of def.triggers ?? []) {
    for (const f of eventOf(catalog, t.event)?.fields ?? []) {
      const existing = out.find((n) => n.name === f.name);
      if (f.type !== 'form') {
        if (!existing) out.push(nodeOf(catalog, 'event', f));
        continue;
      }
      const form: DataNode = existing ?? { path: `event.${f.name}`, name: f.name, type: 'form', description: f.description, children: [] };
      if (!existing) out.push(form);
      const declared = t.with?.fields;
      for (const [name, d] of Object.entries(isRecord(declared) ? declared : {})) {
        if (form.children?.some((c) => c.name === name)) continue;
        const spec = isRecord(d) ? d : {};
        const options = Array.isArray(spec.enum) ? spec.enum.filter((v): v is string => typeof v === 'string') : [];
        form.children?.push({
          path: `event.${f.name}.${name}`,
          name,
          type: FORM_TYPES[typeof spec.type === 'string' ? spec.type : 'text'] ?? 'string',
          description: typeof spec.label === 'string' && spec.label !== '' ? spec.label : `The form's field ${name}.`,
          ...(options.length > 0 ? { enum: options } : {}),
        });
      }
    }
  }
  return out;
}

function eventGroup(def: WorkflowDefinition, catalog: Catalog): DataGroup {
  const base = { id: 'event', title: 'Event', icon: 'zap' };
  if (lacksItem(def, catalog)) return { ...base, nodes: itemlessEvent(def, catalog) };
  const names = [...new Set([...repositoryEvents(def).map(({ match }) => eventName(match)).filter((n): n is string => n !== undefined), 'manual'])];
  return {
    ...base,
    nodes: typeFields(catalog, 'event').map((f) => {
      const n = nodeOf(catalog, 'event', f);
      return f.name === 'name' && names.length > 1 ? { ...n, enum: names } : n;
    }),
  };
}

/** What starting the workflow hands to its steps: the event and, when there is one, the issue or pull request. */
export function triggerData(def: WorkflowDefinition, catalog: Catalog): DataGroup[] {
  const event = eventGroup(def, catalog);
  if (lacksItem(def, catalog)) return [event];
  const type = itemTypeOf(def, catalog);
  const title = type === 'issue' ? 'Issue' : type === 'pull' ? 'Pull request' : 'Issue or pull request';
  // The item itself goes first: inputs such as a comment's on take the whole issue or pull request.
  const whole: DataNode = { path: 'item', name: 'item', type, description: `The ${title.toLowerCase()} itself, for inputs that take it whole.` };
  const item: DataGroup = { id: 'item', title, icon: type === 'pull' ? 'git-pull-request' : 'circle-dot', nodes: [whole, ...typeFields(catalog, type).map((f) => nodeOf(catalog, 'item', f))] };
  return [item, event];
}

/** The value types a generic agent's output field and a map input's values may have. */
export const SCHEMA_TYPES = ['string', 'integer', 'number', 'boolean', 'list<string>'];

/** Whether the step has the output with the inputs it was given: some exist only for one value of an input. */
function gives(type: CatalogStep | undefined, step: WorkflowStep, output: CatalogOutput): boolean {
  if (!output.requires) return true;
  const { input, value } = output.requires;
  const given = step.with?.[input] ?? type?.inputs.find((i) => i.name === input)?.default;
  // A setting's value is not resolved here, so the output stays listed and the server decides.
  return given === value || (typeof given === 'string' && given.includes('{{'));
}

/** The outputs of a step as the server types them, below `prefix` (`steps.<id>` unless it is read from a later round). */
export function outputsOf(catalog: Catalog, step: WorkflowStep, prefix = `steps.${step.id ?? ''}`): DataNode[] {
  if (step.end) return [];
  const out: CatalogOutput[] = [];
  const type = stepType(catalog, step);
  const outcome = (values: string[]) => out.push({ name: 'outcome', type: 'string', description: 'How the step ended.', enum: values });
  if (step.wait) {
    const cases = Object.keys(isRecord(step.wait.for) ? step.wait.for : {}).sort();
    outcome(step.wait.on_timeout === 'continue' ? [...cases, 'timeout'] : cases);
    out.push({ name: 'event', type: 'event', description: 'The event that ended the wait.' });
  } else if (step.delay !== undefined) {
    outcome(['elapsed']);
  } else if (step.repeat) {
    outcome(['until', 'max']);
    out.push({ name: 'iterations', type: 'integer', description: 'How many rounds ran.' });
  } else if (step.branch) {
    outcome([...step.branch.cases.map((c) => c.name), ...(step.branch.else?.length ? ['else'] : [])]);
  } else if (type?.outcomes?.length) outcome(type.outcomes);

  const dynamic = type?.dynamic_output;
  const edits = step.with?.tools === 'edit' || step.with?.tools === 'edit_run';
  // Only an editing agent changes files, so the server denies `changes` to the others.
  out.push(...(type?.outputs ?? []).filter((o) => !(dynamic && (o.name === 'output' || (o.name === 'changes' && !edits))) && gives(type, step, o)));

  const nodes = out.map((o) => nodeOf(catalog, prefix, o));
  if (dynamic) {
    const schema = step.with?.[dynamic];
    // The server types only these (schemaType); a field of another type is not readable at all.
    const fields = Object.entries(isRecord(schema) ? schema : {}).filter((e): e is [string, Json & string] => typeof e[1] === 'string' && SCHEMA_TYPES.includes(e[1]));
    if (fields.length > 0) {
      const path = `${prefix}.output`;
      nodes.unshift({
        path,
        name: 'output',
        type: 'output',
        description: 'The fields you asked the model for.',
        children: fields.map(([name, t]) => ({ path: `${path}.${name}`, name, type: t, description: 'A field you asked the model for.' })),
      });
    }
  }
  nodes.push({ path: `${prefix}.state`, name: 'state', type: 'string', description: 'Whether the step ran: done, skipped or failed.', enum: ['done', 'skipped', 'failed'] });
  return nodes;
}

/** Everything the step at `path` can read, nearest first; without a path, what the workflow's own condition can. */
export function dataAt(def: WorkflowDefinition, catalog: Catalog, path: string | undefined): DataGroup[] {
  const start = triggerData(def, catalog);
  if (!path) {
    const constants = settingsGroup(def);
    return constants ? [...start, constants] : start;
  }
  const groupOf = (kind: string, id: string, stepPath: string, title: (t: string) => string, prefix: string): DataGroup[] => {
    const step = stepAt(def, stepPath);
    if (!step || step.end) return [];
    const t = titleOf(catalog, step);
    return [{ id: `${kind}:${id}`, title: title(t.title), icon: t.icon, nodes: outputsOf(catalog, step, prefix) }];
  };
  const before = stepsBefore(def, path).flatMap((r) => groupOf('step', r.id, r.path, (t) => `${t} (${r.id})`, `steps.${r.id}`));
  const rounds = previousIterationSteps(def, path);
  const previous = rounds.flatMap((r) => groupOf('previous', r.id, r.path, (t) => `${t} (${r.id}), last round`, `loop.previous.${r.id}`));
  const loop: DataGroup[] = path.includes('.repeat.steps[') ? [{ id: 'loop', title: 'Repeat', icon: 'repeat', nodes: [{ path: 'loop.index', name: 'index', type: 'integer', description: 'The round, from 0.' }] }] : [];
  const ended = parsePath(path)?.[0] === 'finally';
  const run: DataGroup = {
    id: 'run',
    title: 'The run',
    icon: 'flag',
    nodes: [
      ...(ended
        ? [
            { path: 'run.state', name: 'state', type: 'string', description: 'How the run ended.', enum: ['done', 'failed', 'cancelled'] },
            { path: 'run.outcome', name: 'outcome', type: 'string', description: 'The word the run ended with.' },
            { path: 'run.reason', name: 'reason', type: 'string', description: 'Why the run ended, as a sentence.' },
            { path: 'run.step', name: 'step', type: 'string', description: 'The step that ended the run.' },
            { path: 'run.uses', name: 'uses', type: 'string', description: 'The step type of the step that ended the run, empty when none did.' },
            nodeOf(catalog, 'run', { name: 'event', type: 'event', description: 'The event that cancelled the run.' }),
          ]
        : []),
      { path: 'run.id', name: 'id', type: 'string', description: "The run's id." },
      { path: 'run.url', name: 'url', type: 'string', description: "The run's page in the dashboard. Missing when the server does not know the dashboard's address; a step that reads it is then skipped." },
    ],
  };
  const settings = settingsGroup(def);
  // In finally the run comes first, since how it ended is mostly what those steps read.
  return [...(ended ? [run] : []), ...before.reverse(), ...loop, ...previous, ...start, ...(ended ? [] : [run]), ...(settings ? [settings] : [])];
}

/**
 * What the condition a repeat stops on can read. It is judged after a round, so it sees what a step at the
 * end of the body would see, without the repeat's own outcome.
 */
export function dataAtUntil(def: WorkflowDefinition, catalog: Catalog, path: string): DataGroup[] {
  const body = stepAt(def, path)?.repeat?.steps ?? [];
  return dataAt(def, catalog, `${path}.repeat.steps[${body.length}]`);
}

/** The type a setting has where it is read, as the server's settingVType gives it. */
function settingType(type: string): string {
  switch (type) {
    case 'boolean':
    case 'number':
    case 'integer':
      return type;
    case 'labels':
    case 'list':
    case 'logins':
      return 'list<string>';
    case 'map':
      return 'map<string>';
    default:
      return 'string';
  }
}

/**
 * The workflow's settings, typed. They are put in place before anything else reads the definition,
 * so unlike run data they may also fill inputs that must be written out. A setting is one value: no
 * path goes on below it, a map setting included.
 */
export function settingsGroup(def: WorkflowDefinition): DataGroup | undefined {
  const settings = readSettings(def);
  if (settings.length === 0) return undefined;
  return {
    id: 'settings',
    title: 'Settings',
    icon: 'sliders-horizontal',
    nodes: settings.map((s) => ({
      path: `settings.${s.name}`,
      name: s.name,
      type: settingType(s.type),
      description: [s.label, s.help].filter(Boolean).join('. '),
      ...(s.type === 'choice' && s.options.length > 0 ? { enum: s.options.map((o) => o.value) } : {}),
      setting: { value: s.value },
    })),
  };
}

/** Every node of the groups, parents before their fields. */
export function flatten(groups: readonly DataGroup[]): DataNode[] {
  const walk = (n: DataNode): DataNode[] => [n, ...(n.children ?? []).flatMap(walk)];
  return groups.flatMap((g) => g.nodes.flatMap(walk));
}

/** The part of a path a template can hold; a key with a dot, a slash or a space cannot be named. */
export const PATH_SEGMENT = /^[A-Za-z0-9_-]+$/;

/** What lies below open data: the element of a map, else more open data. */
const typeBelow = (type: string): string => elemOf(type)[1] || type;

/** The node a path names. A path below open data (a webhook's body) has no node of its own, so it gets one of that type. */
export function findData(groups: readonly DataGroup[], path: string): DataNode | undefined {
  const all = flatten(groups);
  const exact = all.find((n) => n.path === path);
  if (exact) return exact;
  // Take the deepest: fields from a sample lie below their open parent.
  const open = all.filter((n) => n.open && path.startsWith(`${n.path}.`)).sort((a, b) => b.path.length - a.path.length)[0];
  if (!open) return undefined;
  let type = open.type;
  for (const segment of path.slice(open.path.length + 1).split('.')) {
    if (!PATH_SEGMENT.test(segment) || !isOpenType(type)) return undefined;
    type = typeBelow(type);
  }
  return { path, name: path.slice(path.lastIndexOf('.') + 1), type, description: open.description, ...(isOpenType(type) ? { open: true } : {}) };
}

/** Bounds on the fields read off a sample, so a large body does not bury the fields the workflow declares. */
const SAMPLE_FIELDS = 50;
const SAMPLE_DEPTH = 5;

function sampleChildren(node: DataNode, value: unknown, depth: number): DataNode[] {
  if (depth === 0 || !isOpenType(node.type) || typeof value !== 'object' || value === null) return [];
  // For a list the keys are its indexes, as in a path.
  return Object.entries(value)
    .filter(([key]) => PATH_SEGMENT.test(key))
    .slice(0, SAMPLE_FIELDS)
    .map(([name, v]) => {
      const type = typeBelow(node.type);
      // A text or number has nothing below it. If a later run sends an object there, findData resolves it through the parent.
      const child: DataNode = { path: `${node.path}.${name}`, name, type, description: '', ...(isOpenType(type) && typeof v === 'object' && v !== null ? { open: true } : {}) };
      const children = sampleChildren(child, v, depth - 1);
      return children.length > 0 ? { ...child, children } : child;
    });
}

/**
 * The groups plus the undeclared fields a recent run held below open data, such as the keys of a webhook's
 * body. Keys no template can name are left out.
 */
export function withSampleFields(groups: readonly DataGroup[], samples: Samples | undefined): DataGroup[] {
  if (!samples) return [...groups];
  const fill = (n: DataNode): DataNode => {
    const children = n.open ? sampleChildren(n, sampleOf(samples, n.path), SAMPLE_DEPTH) : (n.children ?? []).map(fill);
    return children.length > 0 ? { ...n, children } : n;
  };
  return groups.map((g) => ({ ...g, nodes: g.nodes.map(fill) }));
}

const TYPE_WORDS: Record<string, string> = {
  string: 'text',
  integer: 'whole number',
  number: 'number',
  boolean: 'yes or no',
  login: 'user',
  any: 'any value',
  data: 'data',
  item: 'issue or pull request',
  pull: 'pull request',
  triage_draft: 'triage comment draft',
  fix_plan: 'fix plan',
  fix_replies: 'answers',
  feedback_item: 'feedback',
  form: 'form',
  output: 'fields',
};

/** A type as people say it: `list<string>` is "list of text". */
export function typeWords(type: string): string {
  const list = /^list<(.+)>$/.exec(type);
  if (list) return `list of ${typeWords(list[1]!)}`;
  const map = /^map<(.+)>$/.exec(type);
  if (map) return `${typeWords(map[1]!)} by name`;
  return TYPE_WORDS[type] ?? type;
}

const at = (v: unknown, key: string): unknown => (Array.isArray(v) ? (/^\d+$/.test(key) ? (v as unknown[])[Number(key)] : undefined) : isRecord(v) && Object.hasOwn(v, key) ? v[key] : undefined);

/** The value of a path in a run, looking inside stored objects and lists; undefined when the run has none. */
export function sampleOf(samples: Samples | undefined, path: string): unknown {
  if (!samples) return undefined;
  const parts = path.split('.');
  for (let n = parts.length; n > 0; n--) {
    const key = parts.slice(0, n).join('.');
    if (!(key in samples.values)) continue;
    return parts.slice(n).reduce<unknown>(at, samples.values[key]);
  }
  return undefined;
}


/** `list` or `map` and the element type, for `list<x>` and `map<x>`. */
export function elemOf(type: string): [kind: 'list' | 'map' | '', elem: string] {
  const m = /^(list|map)<(.+)>$/.exec(type);
  return m ? [m[1] as 'list' | 'map', m[2]!] : ['', ''];
}

/**
 * Whether a value of type `from` fits where `to` is expected: the server's assignable
 * (internal/workflow/catalog.go). A login or branch is text and an issue or pull request is an item,
 * never the other way round, and data from outside only ever becomes text, a number or a boolean.
 */
export function assignable(from: string, to: string): boolean {
  if (to === 'data') return true;
  if (from === 'data') return to === 'data' || to === 'string' || to === 'number' || to === 'boolean';
  if (from === to || to === 'any' || from === 'any') return true;
  if (to === 'string') return from === 'login' || from === 'branch';
  if (to === 'number') return from === 'integer';
  if (to === 'item') return from === 'issue' || from === 'pull';
  const [fk, fe] = elemOf(from);
  const [tk, te] = elemOf(to);
  return fk !== '' && fk === tk && assignable(fe, te);
}

/** Whether a value of the type can be placed inside text: the server's textual. */
export function textual(type: string): boolean {
  return ['string', 'integer', 'number', 'boolean', 'login', 'branch', 'repository', 'any', 'data'].includes(type);
}

/** What an input says about the values it takes; a CatalogInput has all of it. */
export interface Target {
  type: string;
  enum?: string[];
  format?: string;
  literal?: boolean;
  verbatim?: boolean;
}

/** Where a template goes: as the whole value (`{{ x }}` alone) or inside text. */
export type Placement = 'whole' | 'text';

const holdsTemplate = (v: unknown): boolean => (typeof v === 'string' ? v.includes('{{') : Array.isArray(v) ? v.some(holdsTemplate) : isRecord(v) ? Object.values(v).some(holdsTemplate) : false);

/**
 * Whether the node may be read into the input, placed as given, by the rules the server checks
 * (validate.go's value, and expand.go for settings). Run data never fills an input that must be
 * written out; a setting may, since it is put in place before those rules look. An input taken as
 * written (verbatim) only takes a setting as its whole value, and only such an input takes a setting
 * whose value holds `{{`.
 */
export function accepts(target: Target, node: DataNode, placement: Placement): boolean {
  if (node.setting) {
    if (holdsTemplate(node.setting.value) && !target.verbatim) return false;
    if (placement === 'whole') return assignable(node.type, target.type);
    return !target.verbatim && textual(node.type) && elemOf(node.type)[0] === '' && assignable('string', target.type);
  }
  if (target.literal || target.verbatim) return false;
  const data = node.type === 'data';
  if (placement === 'whole') return assignable(node.type, target.type) && !(data && ((target.enum?.length ?? 0) > 0 || (target.format ?? '') !== ''));
  return textual(node.type) && assignable('string', target.type) && !(data && ((target.enum?.length ?? 0) > 0 || target.format === 'label'));
}
