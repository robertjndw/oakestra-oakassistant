import type { Catalog, CatalogEvent, CatalogOutput, CatalogStep, CatalogTrigger, Condition, Json, Match, Trigger, WorkflowDefinition, WorkflowStep } from '../api/types';
import { readSettings } from '../workflows/settings';
import { parsePath, previousIterationSteps, repositoryEvents, repositoryOf, stepAt, stepKind, stepsBefore, uniqueId } from './model';

/** Event sources that bring no issue or pull request with them. */
export const ITEMLESS_SOURCES = new Set(['webhook', 'schedule', 'manual']);

export function eventOf(catalog: Catalog, name: string | undefined): CatalogEvent | undefined {
  return name ? catalog.events.find((e) => e.name === name) : undefined;
}

export function stepType(catalog: Catalog, step: WorkflowStep): CatalogStep | undefined {
  return step.uses ? catalog.steps.find((s) => s.id === step.uses) : undefined;
}

/** True when every trigger comes from a source without an item, so steps that need one cannot work. */
export function lacksItem(def: WorkflowDefinition, catalog: Catalog): boolean {
  const triggers = def.triggers ?? [];
  return triggers.length > 0 && triggers.every((t) => triggerKindOf(catalog, t) === 'itemless');
}

export const NO_ITEM_REASON = 'Needs an issue or pull request, and this workflow\'s triggers do not provide one.';

export interface Title {
  title: string;
  icon?: string;
  subtitle?: string;
}

const CONTROL_TITLES: Record<string, Title> = {
  wait: { title: 'Wait', icon: 'hourglass', subtitle: 'Waits for an event or a timeout' },
  repeat: { title: 'Repeat', icon: 'repeat' },
  branch: { title: 'Branch', icon: 'git-branch', subtitle: 'If / else' },
  parallel: { title: 'Parallel', icon: 'git-fork', subtitle: 'Lanes that run together' },
  end: { title: 'End the run', icon: 'square' },
};

export function titleOf(catalog: Catalog, step: WorkflowStep): Title {
  const kind = stepKind(step);
  const control = CONTROL_TITLES[kind];
  if (control) return control;
  const type = stepType(catalog, step);
  return { title: type?.title ?? step.uses ?? 'Step', icon: type?.icon, subtitle: type ? undefined : step.uses ? 'Unknown step type' : undefined };
}

export interface PaletteEntry {
  id: string;
  title: string;
  description: string;
  category: string;
  icon?: string;
  /** A step is built when it is chosen, so its id is free at that moment. */
  make: (def: WorkflowDefinition) => WorkflowStep;
  /** Why it cannot be added here; set entries are shown but not selectable. */
  disabled?: string;
}

const CONTROLS: Omit<PaletteEntry, 'make'>[] = [
  { id: 'control:wait', title: 'Wait', description: 'Pause the run until an event or a timeout.', category: 'Control flow', icon: 'hourglass' },
  { id: 'control:repeat', title: 'Repeat', description: 'Run steps again until a condition holds or a maximum is reached.', category: 'Control flow', icon: 'repeat' },
  { id: 'control:branch', title: 'Branch', description: 'Run the steps of the first case whose condition holds, else the else steps.', category: 'Control flow', icon: 'git-branch' },
  { id: 'control:parallel', title: 'Parallel', description: 'Run lanes of steps side by side and continue when all finish.', category: 'Control flow', icon: 'git-fork' },
  { id: 'control:end', title: 'End the run', description: 'Stop here with a state, an outcome and a reason.', category: 'Control flow', icon: 'square' },
];

function makeControl(kind: string, def: WorkflowDefinition): WorkflowStep {
  const id = uniqueId(def, kind);
  switch (kind) {
    case 'wait':
      return { id, wait: { for: { continued: [{ command: 'continue' }] }, timeout: '7d' } };
    case 'repeat':
      return { id, repeat: { max: 3, steps: [] } };
    case 'branch':
      return { id, branch: { cases: [{ name: 'case_1', if: { field: 'event.name', is: 'manual' }, steps: [] }] } };
    case 'parallel':
      return { id, parallel: { lanes: [{ name: 'lane_1', steps: [] }, { name: 'lane_2', steps: [] }] } };
    default:
      return { id, end: { state: 'done' } };
  }
}

/** The lane a list path is inside, if any: wait, end and a nested parallel are not allowed there. */
function inLane(listPath: string): boolean {
  return /\.parallel\.lanes\[\d+\]\.steps/.test(listPath);
}

/** What can be added to the list at `listPath`, with the reason for each that cannot. */
export function paletteEntries(def: WorkflowDefinition, catalog: Catalog, listPath: string): PaletteEntry[] {
  const noItem = lacksItem(def, catalog);
  const lane = inLane(listPath);
  const controls = CONTROLS.map((c): PaletteEntry => {
    const kind = c.id.slice('control:'.length);
    const blocked = lane && (kind === 'wait' || kind === 'end' || kind === 'parallel');
    const inFinally = listPath === 'finally' || listPath.startsWith('finally[');
    const noFinally = inFinally && (kind === 'wait' || kind === 'repeat' || kind === 'end');
    return {
      ...c,
      make: (d) => makeControl(kind, d),
      disabled: blocked ? 'A parallel lane cannot contain a wait, an end or another parallel, at any depth.' : noFinally ? 'The finally steps hold only step types, branches and parallels.' : undefined,
    };
  });
  const steps = catalog.steps.map(
    (t): PaletteEntry => ({
      id: `step:${t.id}`,
      title: t.title ?? t.id,
      description: t.description,
      category: t.category ?? (t.kind === 'agent' ? 'Agents' : 'Actions'),
      icon: t.icon,
      disabled: t.needs === 'item' && noItem ? NO_ITEM_REASON : undefined,
      make: (d) => {
        const step: WorkflowStep = { id: uniqueId(d, t.id.replaceAll('.', '_')), uses: t.id };
        const withDefaults = Object.fromEntries(t.inputs.filter((i) => i.required && i.default !== undefined).map((i) => [i.name, i.default as Json]));
        if (Object.keys(withDefaults).length > 0) step.with = withDefaults;
        return step;
      },
    }),
  );
  return [...controls, ...steps];
}

/** The entries by category. Categories with nothing to add here come last, so they do not bury the usable ones. */
export function groupByCategory<T extends { category: string; disabled?: string }>(entries: readonly T[]): [string, T[]][] {
  const groups = new Map<string, T[]>();
  for (const e of entries) groups.set(e.category, [...(groups.get(e.category) ?? []), e]);
  const unusable = (list: T[]) => Number(list.every((e) => e.disabled));
  return [...groups].sort(([, a], [, b]) => unusable(a) - unusable(b));
}

export function matches(entry: { title: string; description: string; category: string }, query: string): boolean {
  const q = query.trim().toLowerCase();
  return q === '' || [entry.title, entry.description, entry.category].some((t) => t.toLowerCase().includes(q));
}

export type TriggerKind = 'item' | 'itemless';

/** Whether a trigger is about an issue or pull request (a repository trigger) or about none (webhook, schedule, form). */
export function triggerKindOf(catalog: Catalog, t: Trigger): TriggerKind | undefined {
  if (repositoryOf(t)) return 'item';
  const e = eventOf(catalog, t.event);
  if (!e) return undefined;
  return ITEMLESS_SOURCES.has(e.source ?? '') ? 'itemless' : 'item';
}

// Short, because it repeats on every refused entry; the server's full wording (triggers are all about an
// issue or pull request or all without one) is boiled down to the reason.
const REASON_ITEMLESS = 'Cannot be combined with a Repository trigger. Make a second workflow for this.';
const REASON_ITEM = 'Cannot be combined with a webhook, schedule or form trigger. Make a second workflow for this.';
export const NO_CONNECTION_REASON = 'Needs an account, such as a GitHub App, to watch repositories.';

/** The five-field cron of a new schedule: every hour on the hour. */
export const DEFAULT_CRON = '0 * * * *';

export interface TriggerEntry {
  id: string;
  title: string;
  description: string;
  category: string;
  icon?: string;
  disabled?: string;
  /** Where to go to remove the reason it is disabled. */
  fix?: 'integrations';
  make: (def: WorkflowDefinition) => Trigger;
}

/** What a server without the grouped triggers in its catalog would have offered: the same four nodes. */
function fallbackTriggers(catalog: Catalog): CatalogTrigger[] {
  const repository: CatalogTrigger = {
    id: 'repository',
    title: 'Repository',
    description: 'Something happens in a repository: an issue or pull request opens, a comment names a command, and more.',
    icon: 'folder-git-2',
    category: 'Triggers',
    events: catalog.events.filter((e) => !ITEMLESS_SOURCES.has(e.source ?? '') && !e.watched).map((e) => e.name),
    requires: 'connection',
  };
  const rest = catalog.events
    .filter((e) => ITEMLESS_SOURCES.has(e.source ?? ''))
    .map((e): CatalogTrigger => ({ id: e.source ?? e.name, title: e.title ?? e.name, description: e.description, icon: e.icon, category: 'Triggers', events: [e.name] }));
  return [repository, ...rest];
}

export const catalogTriggers = (catalog: Catalog): CatalogTrigger[] => catalog.triggers ?? fallbackTriggers(catalog);

function makeEventTrigger(e: CatalogEvent | undefined, name: string, def: WorkflowDefinition): Trigger {
  const trigger: Trigger = { event: name };
  // Something outside the definition (a webhook's address and secret) belongs to such a trigger, so it needs a name that survives edits.
  if (e?.needs_id) trigger.id = uniqueId(def, name.split('.')[0] ?? 'trigger');
  const withDefaults: Record<string, Json> = {};
  for (const i of e?.inputs ?? []) {
    if (i.name === 'cron') withDefaults.cron = DEFAULT_CRON;
    else if (i.required && i.default !== undefined) withDefaults[i.name] = i.default;
  }
  if (Object.keys(withDefaults).length > 0) trigger.with = withDefaults;
  return trigger;
}

/**
 * The trigger nodes the catalog offers: Repository, then one per trigger without an item. Repository
 * needs an account to watch with, and the two kinds do not mix in one workflow: both are listed with
 * the reason rather than hidden, since the server would refuse the save.
 */
export function triggerEntries(catalog: Catalog, def: WorkflowDefinition | undefined, { hasConnection = true }: { hasConnection?: boolean } = {}): TriggerEntry[] {
  const existing = new Set((def?.triggers ?? []).map((t) => triggerKindOf(catalog, t)).filter((k): k is TriggerKind => k !== undefined));
  const refuse = (kind: TriggerKind): string | undefined => {
    if (existing.size === 0 || (existing.size === 1 && existing.has(kind))) return undefined;
    return kind === 'itemless' ? REASON_ITEMLESS : REASON_ITEM;
  };
  return catalogTriggers(catalog).map((t): TriggerEntry => {
    const isRepository = t.id === 'repository';
    const kind: TriggerKind = isRepository ? 'item' : 'itemless';
    const needsAccount = t.requires === 'connection' && !hasConnection;
    const event = t.events[0] ?? '';
    return {
      id: `trigger:${t.id}`,
      title: t.title,
      description: t.description,
      category: t.category ?? 'Triggers',
      icon: t.icon,
      disabled: needsAccount ? NO_CONNECTION_REASON : refuse(kind),
      fix: needsAccount ? 'integrations' : undefined,
      make: (d) => (isRepository ? { repository: { repositories: [], events: [] } } : makeEventTrigger(eventOf(catalog, event), event, d)),
    };
  });
}

/** How the repository trigger groups its events, in this order. */
const EVENT_GROUPS: { title: string; test: (e: CatalogEvent) => boolean }[] = [
  { title: 'Issues', test: (e) => e.source === 'repository' && e.item === 'issue' },
  { title: 'Pull requests', test: (e) => e.source === 'repository' && e.item === 'pull' },
  { title: 'Comments', test: (e) => e.source === 'repository' && e.item !== 'issue' && e.item !== 'pull' },
  { title: 'Other workflows', test: (e) => e.source === 'workflow' },
];

export interface EventGroup {
  title: string;
  events: CatalogEvent[];
}

/** The events a repository trigger offers: those with an item that start a run, never the ones only a wait watches. */
export function repositoryEventGroups(catalog: Catalog): EventGroup[] {
  const listed = catalogTriggers(catalog).find((t) => t.id === 'repository')?.events;
  const offered = catalog.events.filter((e) => (listed ? listed.includes(e.name) : !e.watched && !ITEMLESS_SOURCES.has(e.source ?? '')));
  return EVENT_GROUPS.map((g) => ({ title: g.title, events: offered.filter(g.test) })).filter((g) => g.events.length > 0);
}

/** What a trigger node is called: Repository, or its event's title. */
export function triggerTitle(catalog: Catalog, t: Trigger): string {
  if (repositoryOf(t)) return 'Repository';
  return eventOf(catalog, t.event)?.title ?? t.event ?? 'Trigger';
}

/** A matcher in plain words: the event's title, or the command as it is written. */
export function matchWords(catalog: Catalog, m: Match): string {
  if (m.command !== undefined) return `/oak ${m.command}`.trim();
  return eventOf(catalog, m.event)?.title ?? m.event ?? 'Unknown event';
}

// What a step's settings switch off: only conditions that read settings alone can be decided here,
// the way the backend decides them when it expands the definition.
function decide(c: Condition, settings: Map<string, unknown>): boolean | undefined {
  if (c.all) return c.all.map((x) => decide(x, settings)).reduce<boolean | undefined>((a, b) => (a === false || b === false ? false : a === undefined || b === undefined ? undefined : true), true);
  if (c.any) return c.any.map((x) => decide(x, settings)).reduce<boolean | undefined>((a, b) => (a === true || b === true ? true : a === undefined || b === undefined ? undefined : false), false);
  if (c.not) {
    const inner = decide(c.not, settings);
    return inner === undefined ? undefined : !inner;
  }
  const field = c.field;
  if (!field?.startsWith('settings.')) return undefined;
  const name = field.slice('settings.'.length);
  if (!settings.has(name)) return undefined;
  const v = settings.get(name);
  if ('is' in c) return JSON.stringify(v) === JSON.stringify(c.is);
  if (Array.isArray(c.in)) return c.in.some((x) => JSON.stringify(x) === JSON.stringify(v));
  return undefined;
}

export function switchedOff(def: WorkflowDefinition, step: WorkflowStep): boolean {
  if (!step.if) return false;
  const values = new Map(readSettings(def).map((s) => [s.name, s.value]));
  return decide(step.if, values) === false;
}

export interface Reference {
  /** What goes between the braces. */
  path: string;
  type: string;
  description: string;
  group: string;
}

/** The catalog type a form field's value has in templates. */
const FORM_TYPES: Record<string, string> = { text: 'string', longtext: 'string', choice: 'string', boolean: 'boolean', number: 'number', integer: 'integer' };

const OBJECT_FALLBACK: Record<string, CatalogOutput[]> = {
  event: [
    { name: 'name', type: 'string', description: 'The name of the event that started the run.' },
    { name: 'author', type: 'login', description: 'Who caused the event.' },
  ],
  item: [
    { name: 'number', type: 'integer', description: 'The number of the issue or pull request.' },
    { name: 'title', type: 'string', description: 'Its title.' },
    { name: 'body', type: 'string', description: 'Its description.' },
    { name: 'author', type: 'login', description: 'Who opened it.' },
    { name: 'state', type: 'string', description: 'open or closed.' },
  ],
};

function fieldsOf(catalog: Catalog, type: string, fallback: string): CatalogOutput[] {
  return catalog.types.find((t) => t.name === type)?.fields ?? OBJECT_FALLBACK[fallback] ?? [];
}

function outputsOf(catalog: Catalog, step: WorkflowStep): CatalogOutput[] {
  const type = stepType(catalog, step);
  const out: CatalogOutput[] = [{ name: 'state', type: 'string', description: 'done, skipped or failed.' }];
  if (step.wait || type?.outcomes?.length) out.push({ name: 'outcome', type: 'string', description: 'How the step ended.', enum: type?.outcomes });
  out.push(...(type?.outputs ?? []));
  const schema = type?.dynamic_output ? step.with?.[type.dynamic_output] : undefined;
  if (schema && typeof schema === 'object' && !Array.isArray(schema)) {
    for (const [name, t] of Object.entries(schema)) out.push({ name: `output.${name}`, type: typeof t === 'string' ? t : 'any', description: 'A field of the result you asked for.' });
  }
  return out;
}

/** What a template at `path` (a step's, or undefined for the workflow's own) may read. */
export function referencesAt(def: WorkflowDefinition, catalog: Catalog, path: string | undefined): Reference[] {
  const out: Reference[] = [];
  if (lacksItem(def, catalog)) {
    out.push({ path: 'event.name', type: 'string', description: 'The name of the event that started the run.', group: 'The event' });
    const seen = new Set<string>(['event.name']);
    const add = (r: Reference) => {
      if (!seen.has(r.path)) out.push(r);
      seen.add(r.path);
    };
    for (const t of def.triggers ?? []) {
      const e = eventOf(catalog, t.event);
      for (const f of e?.fields ?? []) {
        if (f.type === 'form') {
          const declared = t.with?.fields;
          for (const [name, d] of Object.entries(declared && typeof declared === 'object' && !Array.isArray(declared) ? declared : {})) {
            const kind = typeof d === 'object' && d !== null && !Array.isArray(d) && typeof d.type === 'string' ? d.type : 'text';
            add({ path: `event.inputs.${name}`, type: FORM_TYPES[kind] ?? 'string', description: `The form's field ${name}.`, group: 'The form' });
          }
        } else add({ path: `event.${f.name}`, type: f.type, description: f.description, group: 'The event' });
      }
    }
  } else {
    for (const f of fieldsOf(catalog, 'event', 'event')) out.push({ path: `event.${f.name}`, type: f.type, description: f.description, group: 'The event' });
  }
  if (!lacksItem(def, catalog)) {
    // Only when every event of every repository trigger is about the same kind does item have its fields.
    const kinds = repositoryEvents(def).map(({ match }) => match.on ?? eventOf(catalog, match.event)?.item);
    const itemType = kinds.length > 0 && kinds.every((k) => k === 'pull') ? 'pull' : kinds.length > 0 && kinds.every((k) => k === 'issue') ? 'issue' : 'item';
    for (const f of fieldsOf(catalog, itemType, 'item')) out.push({ path: `item.${f.name}`, type: f.type, description: f.description, group: 'The issue or pull request' });
  }
  if (path) {
    for (const ref of stepsBefore(def, path)) {
      const step = stepAt(def, ref.path);
      if (!step || step.end) continue;
      for (const o of outputsOf(catalog, step)) out.push({ path: `steps.${ref.id}.${o.name}`, type: o.type, description: o.description, group: `Step ${ref.id}` });
    }
    for (const ref of previousIterationSteps(def, path)) {
      const step = stepAt(def, ref.path);
      if (!step || step.end) continue;
      for (const o of outputsOf(catalog, step)) out.push({ path: `loop.previous.${ref.id}.${o.name}`, type: o.type, description: o.description, group: `Last round of ${ref.id}` });
    }
    if (previousIterationSteps(def, path).length > 0) out.push({ path: 'loop.index', type: 'integer', description: 'The round, from 0.', group: 'Repeat' });
    if (parsePath(path)?.[0] === 'finally') {
      for (const f of ['state', 'outcome', 'reason', 'step']) out.push({ path: `run.${f}`, type: 'string', description: 'How the run ended.', group: 'The run' });
    }
  }
  return out;
}
