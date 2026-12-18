import type { Catalog, CatalogEvent, CatalogGroup, CatalogPreset, CatalogStep, CatalogTrigger, Condition, Json, Match, Trigger, WorkflowDefinition, WorkflowStep } from '../api/types';
import { itemTypeOf } from './data';
import { repositoryOf, stepKind, uniqueId } from './model';

/** Event sources that bring no issue or pull request with them. */
export const ITEMLESS_SOURCES = new Set(['webhook', 'schedule', 'manual']);

export function eventOf(catalog: Catalog, name: string | undefined): CatalogEvent | undefined {
  return name ? catalog.events.find((e) => e.name === name) : undefined;
}

export function stepType(catalog: Catalog, step: WorkflowStep): CatalogStep | undefined {
  return step.uses ? catalog.steps.find((s) => s.id === step.uses) : undefined;
}

/** True when the step starts a job container on Oakestra (an agent); control steps and actions run inside the server. */
export function runsInContainer(catalog: Catalog, step: WorkflowStep): boolean {
  return stepType(catalog, step)?.kind === 'agent';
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

/** A Filter as the picker adds it: an end that lets the run go on only while its condition holds. */
export function isFilter(step: WorkflowStep): boolean {
  const cond = step.if;
  return (
    step.end?.state === 'done' &&
    step.end.outcome === 'filtered' &&
    cond !== undefined &&
    Object.keys(cond).length === 1 &&
    cond.not !== undefined &&
    !step.repeat &&
    !step.branch &&
    !step.parallel &&
    !step.wait
  );
}

const valueWords = (v: unknown): string => (typeof v === 'string' ? v : JSON.stringify(v));

/** A condition in a few words, for a card's one line: "item.labels contains bug", "all of 3 checks". */
export function conditionWords(c: Condition): string {
  if (c.ask) return `the model says yes to: ${c.ask}`;
  if (c.all) return c.all.length === 1 && c.all[0] ? conditionWords(c.all[0]) : `all of ${c.all.length} checks hold`;
  if (c.any) return c.any.length === 1 && c.any[0] ? conditionWords(c.any[0]) : `any of ${c.any.length} checks holds`;
  if (c.not) return `not (${conditionWords(c.not)})`;
  if (!c.field) return 'its condition holds';
  if ('is' in c) return `${c.field} is ${valueWords(c.is)}`;
  if (Array.isArray(c.in)) return `${c.field} is one of ${c.in.map(valueWords).join(', ')}`;
  if ('contains' in c) return `${c.field} contains ${valueWords(c.contains)}`;
  const op = Object.keys(c).find((k) => k !== 'field');
  return op ? `${c.field} ${op.replaceAll('_', ' ')} ${valueWords(c[op])}` : c.field;
}

export function titleOf(catalog: Catalog, step: WorkflowStep): Title {
  if (isFilter(step)) return { title: 'Filter', icon: 'filter', subtitle: `Continues only when ${step.if?.not ? conditionWords(step.if.not) : 'its condition holds'}` };
  const kind = stepKind(step);
  const control = CONTROL_TITLES[kind];
  if (control) return control;
  const type = stepType(catalog, step);
  return { title: type?.title ?? step.uses ?? 'Step', icon: type?.icon, subtitle: type ? undefined : step.uses ? 'Unknown step type' : undefined };
}

export interface PaletteTab {
  id: string;
  title: string;
  /** Position among the tabs, so the picker can order them from the entries alone. */
  rank: number;
}

export interface PaletteEntry {
  id: string;
  title: string;
  description: string;
  category: string;
  icon?: string;
  /** Shown as a small tag, for the step types that run an agent. */
  badge?: string;
  /** Words that find the entry in a search without being in its text. */
  keywords?: string[];
  /** The tabs it is listed under besides "All"; every one of an entry's tabs lists it. */
  tabs?: PaletteTab[];
  /** A step is built when it is chosen, so its id is free at that moment. */
  make: (def: WorkflowDefinition) => WorkflowStep;
  /** Why it cannot be added here; set entries are shown but not selectable. */
  disabled?: string;
  /** Starts a job container on Oakestra when it runs, see `runsInContainer`. */
  container?: boolean;
  /** Does more on the forge than comment: labels, assignees, issues, commits, pull requests. */
  changes?: boolean;
  /** What it needs from the run, as words for the picker's details. */
  needs?: string;
  /** The names of what it gives out to later steps. */
  outputs?: string[];
  /** Its place among the suggestions for this list, lowest first; unset when it is not suggested. */
  suggested?: number;
  /** The step type a preset starts from, by its title. */
  variantOf?: string;
}

export const FLOW_CONTROL = 'Flow control';
const AGENT_BADGE = 'AI';

const CONTROLS: Omit<PaletteEntry, 'make'>[] = [
  { id: 'control:branch', title: 'If / else', keywords: ['branch', 'condition', 'switch'], description: 'Run the steps of the first case whose condition holds, else the else steps.', category: FLOW_CONTROL, icon: 'git-branch' },
  { id: 'control:filter', title: 'Filter', keywords: ['stop', 'only if', 'condition'], description: 'Continue only when a condition holds; otherwise end the run as filtered.', category: FLOW_CONTROL, icon: 'filter' },
  { id: 'control:wait', title: 'Wait', description: 'Pause the run until an event or a timeout.', category: FLOW_CONTROL, icon: 'hourglass' },
  { id: 'control:repeat', title: 'Repeat', keywords: ['loop'], description: 'Run steps again until a condition holds or a maximum is reached.', category: FLOW_CONTROL, icon: 'repeat' },
  { id: 'control:parallel', title: 'Run in parallel', keywords: ['parallel', 'lanes', 'fork'], description: 'Run lanes of steps side by side and continue when all finish.', category: FLOW_CONTROL, icon: 'git-fork' },
  { id: 'control:end', title: 'End the run', keywords: ['stop', 'finish'], description: 'Stop here with a state, an outcome and a reason.', category: FLOW_CONTROL, icon: 'square' },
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
    case 'filter':
      // A filter ends the run when its check fails, so the check starts as one that always holds: a new filter stops nothing until it is edited.
      return { id, if: { not: { field: 'event.name', exists: true } }, end: { state: 'done', outcome: 'filtered' } };
    default:
      return { id, end: { state: 'done' } };
  }
}

/** The lane a list path is inside, if any: wait, end and a nested parallel are not allowed there. */
function inLane(listPath: string): boolean {
  return /\.parallel\.lanes\[\d+\]\.steps/.test(listPath);
}

const AI_GROUP = 'ai';

/** The tabs of the step picker. A server that sends none gets the same four, built from the categories it has. */
export function paletteGroups(catalog: Catalog): CatalogGroup[] {
  if (catalog.groups && catalog.groups.length > 0) return catalog.groups;
  const fixed = new Set(['AI', FLOW_CONTROL, 'Messages and HTTP']);
  const rest = [...new Set(catalog.steps.map((s) => s.category ?? (s.kind === 'agent' ? 'Agents' : 'Actions')).filter((c) => !fixed.has(c)))];
  return [
    { id: AI_GROUP, title: 'AI', categories: ['AI'] },
    { id: 'flow', title: FLOW_CONTROL, categories: [FLOW_CONTROL] },
    { id: 'code', title: 'Code and repositories', categories: rest },
    { id: 'messages', title: 'Messages and HTTP', categories: ['Messages and HTTP'] },
  ];
}

const NO_ITEM_PRESET = 'Reads an issue or pull request, which this workflow does not have. The plain Agent step works here.';
const NO_DIFF_PRESET = 'Reads the diff of a pull request, and this workflow only gets issues.';

/** Presets name the item they read in `context`; the server refuses that without an item, and a diff exists only on a pull request. */
function presetReason(p: CatalogPreset, noItem: boolean, issueOnly: boolean): string | undefined {
  const context = Array.isArray(p.with.context) ? p.with.context : [];
  if (noItem && context.length > 0) return NO_ITEM_PRESET;
  if (issueOnly && context.includes('item.diff')) return NO_DIFF_PRESET;
  return undefined;
}

function stepEntries(t: CatalogStep, noItem: boolean, issueOnly: boolean): PaletteEntry[] {
  const category = t.category ?? (t.kind === 'agent' ? 'Agents' : 'Actions');
  const disabled = t.needs === 'item' && noItem ? NO_ITEM_REASON : undefined;
  const badge = t.kind === 'agent' ? AGENT_BADGE : undefined;
  const facts = {
    container: t.kind === 'agent',
    changes: t.changes === true,
    needs: t.needs === 'item' ? 'an issue or pull request' : t.needs === 'repository' ? 'a repository' : undefined,
    outputs: t.outputs?.map((o) => o.name),
  };
  const withDefaults = () => Object.fromEntries(t.inputs.filter((i) => i.required && i.default !== undefined).map((i) => [i.name, structuredClone(i.default as Json)]));
  const plain: PaletteEntry = {
    id: `step:${t.id}`,
    title: t.title ?? t.id,
    description: t.id === 'agent' && (t.presets?.length ?? 0) > 0 ? 'Runs a prompt you write.' : t.description,
    category,
    icon: t.icon,
    badge,
    disabled,
    ...facts,
    make: (d) => {
      const step: WorkflowStep = { id: uniqueId(d, t.id.replaceAll('.', '_')), uses: t.id };
      const defaults = withDefaults();
      if (Object.keys(defaults).length > 0) step.with = defaults;
      return step;
    },
  };
  const presets = (t.presets ?? []).map(
    (p): PaletteEntry => ({
      id: `preset:${t.id}:${p.id}`,
      title: p.title,
      description: p.description,
      category,
      icon: p.icon ?? t.icon,
      badge,
      disabled: disabled ?? presetReason(p, noItem, issueOnly),
      ...facts,
      // A preset fixes the output fields, so the step type's dynamic output names would mislead.
      outputs: p.with.output && typeof p.with.output === 'object' && !Array.isArray(p.with.output) ? Object.keys(p.with.output) : facts.outputs,
      variantOf: t.title ?? t.id,
      make: (d) => ({ id: uniqueId(d, p.id.replaceAll('.', '_')), uses: t.id, with: { ...withDefaults(), ...structuredClone<Record<string, Json>>(p.with) } }),
    }),
  );
  return [plain, ...presets];
}

/**
 * The few entries most workflows reach for next, by what the trigger brings: the step types made for
 * that item first, then the plain Agent and If / else, which fit anywhere.
 */
function suggestions(noItem: boolean, item: 'issue' | 'pull' | 'item'): string[] {
  const fitting = noItem
    ? ['step:http.request', 'step:notify.send', 'step:forge.create_issue']
    : item === 'issue'
      ? ['step:triage', 'step:forge.comment', 'step:forge.add_labels']
      : item === 'pull'
        ? ['step:review', 'step:review.post', 'step:forge.comment']
        : ['step:forge.comment', 'step:forge.add_labels'];
  return [...fitting, 'step:agent', 'control:branch'];
}

/** At most this many suggestions, so the group stays a shortcut rather than a second catalog. */
const MAX_SUGGESTED = 6;

/** What can be added to the list at `listPath`, with the reason for each that cannot. */
export function paletteEntries(def: WorkflowDefinition, catalog: Catalog, listPath: string): PaletteEntry[] {
  const noItem = lacksItem(def, catalog);
  const lane = inLane(listPath);
  const controls = CONTROLS.map((c): PaletteEntry => {
    const kind = c.id.slice('control:'.length);
    // A filter is an end step, so it goes where an end does not.
    const endLike = kind === 'end' || kind === 'filter';
    const blocked = lane && (kind === 'wait' || endLike || kind === 'parallel');
    const inFinally = listPath === 'finally' || listPath.startsWith('finally[');
    const noFinally = inFinally && (kind === 'wait' || kind === 'repeat' || endLike);
    return {
      ...c,
      make: (d) => makeControl(kind, d),
      disabled: blocked ? 'A parallel lane cannot contain a wait, an end or another parallel, at any depth.' : noFinally ? 'The finally steps hold only step types, branches and parallels.' : undefined,
    };
  });
  const steps = catalog.steps.flatMap((t) => stepEntries(t, noItem, !noItem && itemTypeOf(def, catalog) === 'issue'));
  const groups = paletteGroups(catalog);
  const all = [...controls, ...steps];
  const tabOf = (g: CatalogGroup, rank: number): PaletteTab => ({ id: g.id, title: g.title, rank });
  const placed = all.map((e) => {
    const tabs: PaletteTab[] = [];
    groups.forEach((g, rank) => {
      const isAgent = e.badge === AGENT_BADGE && (g.id === AI_GROUP || g.title === 'AI');
      if (g.categories.includes(e.category) || isAgent) tabs.push(tabOf(g, rank));
    });
    return { ...e, tabs };
  });
  // What no group names would be reachable only through "All": it gets a tab of its own.
  const stray = placed.filter((e) => e.tabs.length === 0);
  for (const e of stray) e.tabs = [{ id: 'other', title: 'Other', rank: groups.length }];
  const offered = suggestions(noItem, noItem ? 'item' : itemTypeOf(def, catalog)).filter((id) => placed.some((e) => e.id === id && !e.disabled));
  offered.slice(0, MAX_SUGGESTED).forEach((id, rank) => {
    const entry = placed.find((e) => e.id === id);
    if (entry) entry.suggested = rank;
  });
  return placed;
}

/**
 * The entries by category, in the order of the tabs that list them (an agent of another category
 * counts under that category's tab, not AI), with what cannot be added here last in each. Categories
 * with nothing to add here come last, so they do not bury the usable ones.
 */
export function groupByCategory<T extends { category: string; disabled?: string; tabs?: PaletteTab[] }>(entries: readonly T[]): [string, T[]][] {
  const groups = new Map<string, T[]>();
  for (const e of entries) groups.set(e.category, [...(groups.get(e.category) ?? []), e]);
  const unusable = (list: T[]) => Number(list.every((e) => e.disabled));
  const rank = (list: T[]) => Math.min(...list.map((e) => Math.max(-1, ...(e.tabs ?? []).map((t) => t.rank))));
  return [...groups]
    .map(([category, list]): [string, T[]] => [category, [...list.filter((e) => !e.disabled), ...list.filter((e) => e.disabled)]])
    .sort(([, a], [, b]) => unusable(a) - unusable(b) || rank(a) - rank(b));
}

export function matches(entry: { title: string; description: string; category: string; keywords?: string[] }, query: string): boolean {
  const q = query.trim().toLowerCase();
  return q === '' || [entry.title, entry.description, entry.category, ...(entry.keywords ?? [])].some((t) => t.toLowerCase().includes(q));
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
