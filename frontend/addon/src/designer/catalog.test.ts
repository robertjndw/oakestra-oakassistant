import { describe, expect, it } from 'vitest';

import { catalogFixture, sample } from '../../test/designer';
import type { WorkflowDefinition } from '../api/types';
import { groupByCategory, lacksItem, matches, matchWords, paletteEntries, paletteGroups, repositoryEventGroups, isFilter, runsInContainer, titleOf } from './catalog';
import { emptyHistory, record, redo, undo } from './history';
import { dataAt } from './data';

// The top-level fields of each group: what the flat reference list offered before the data tree.
const referencesAt = (...args: Parameters<typeof dataAt>) => dataAt(...args).flatMap((g) => g.nodes);
import { repositoryName } from './nodes';

const def = (over: Partial<WorkflowDefinition>): WorkflowDefinition => ({ ...sample(), ...over });

describe('catalog helpers', () => {
  const catalog = catalogFixture();

  it('knows when no trigger brings an issue or a pull request', () => {
    expect(lacksItem(def({ triggers: [{ event: 'webhook.received' }, { event: 'schedule.due' }] }), catalog)).toBe(true);
    expect(lacksItem(def({ triggers: [{ event: 'webhook.received' }, { repository: { repositories: [], events: [{ event: 'issue.opened' }] } }] }), catalog)).toBe(false);
    expect(lacksItem(def({ triggers: [{ repository: { repositories: [], events: [{ command: 'fix' }] } }] }), catalog)).toBe(false);
    expect(lacksItem(def({ triggers: [] }), catalog)).toBe(false);
  });

  it('disables what needs an item with a reason, and builds valid defaults for controls', () => {
    const d = def({ triggers: [{ event: 'manual.started' }] });
    const entries = paletteEntries(d, catalog, 'steps');
    expect(entries.find((e) => e.id === 'step:forge.comment')?.disabled).toMatch(/issue or pull request/);
    expect(entries.find((e) => e.id === 'step:notify.send')?.disabled).toBeUndefined();
    expect(entries.find((e) => e.id === 'control:branch')!.make(d)).toMatchObject({ id: 'branch', branch: { cases: [{ name: 'case_1', steps: [] }] } });
    expect(entries.find((e) => e.id === 'control:parallel')!.make(d).parallel!.lanes).toHaveLength(2);
    expect(entries.find((e) => e.id === 'control:repeat')!.make(d).repeat).toMatchObject({ max: 3, steps: [] });
    expect(entries.find((e) => e.id === 'control:wait')!.make(d).wait!.timeout).toBe('7d');
    expect(entries.find((e) => e.id === 'control:end')!.make(d).end).toEqual({ state: 'done' });
    // The id of a new step is free in the definition.
    expect(entries.find((e) => e.id === 'step:agent')!.make(d).id).toBe('agent');
    expect(entries.find((e) => e.id === 'step:agent')!.make(def({ steps: [{ id: 'agent', uses: 'agent' }] })).id).toBe('agent_2');
  });

  it('offers no wait, end or parallel inside a lane', () => {
    const entries = paletteEntries(sample(), catalog, 'steps[2].parallel.lanes[0].steps');
    const blocked = entries.filter((e) => e.disabled && e.id.startsWith('control:')).map((e) => e.id);
    expect(blocked).toEqual(['control:filter', 'control:wait', 'control:parallel', 'control:end']);
  });

  it('lists what a template may read, with types: the event, the item, earlier steps, loop.previous', () => {
    const d = sample();
    d.triggers = [{ repository: { repositories: [], events: [{ event: 'issue.opened' }] } }];
    const refs = referencesAt(d, catalog, 'steps[3].repeat.steps[1]');
    const paths = refs.map((r) => r.path);
    expect(paths).toEqual(expect.arrayContaining(['event.name', 'item.title', 'steps.look.state', 'steps.check.state', 'loop.previous.check.state', 'loop.previous.next.state', 'loop.index']));
    expect(paths).not.toContain('steps.next.state');
    expect(refs.find((r) => r.path === 'item.labels')?.type).toBe('list<string>');
    expect(referencesAt(d, catalog, 'steps[0]').some((r) => r.path.startsWith('loop.'))).toBe(false);
    const hook = def({ triggers: [{ event: 'webhook.received' }] });
    expect(referencesAt(hook, catalog, 'steps[0]').map((r) => r.path)).toContain('event.body');
    expect(referencesAt(hook, catalog, 'steps[0]').some((r) => r.path.startsWith('item.'))).toBe(false);
    expect(referencesAt(d, catalog, 'finally[0]').map((r) => r.path)).toContain('run.state');
  });
});

describe('the events of a repository trigger', () => {
  const catalog = catalogFixture();
  const repo = (events: WorkflowDefinition['triggers'][number][]) => def({ triggers: events });
  const itemFields = (d: WorkflowDefinition) => referencesAt(d, catalog, 'steps[0]').filter((r) => r.path.startsWith('item.'));

  it('groups them by Issues, Pull requests, Comments and Other workflows, without the ones only a wait watches', () => {
    const groups = repositoryEventGroups(catalog);
    expect(groups.map((g) => g.title)).toEqual(['Issues', 'Pull requests', 'Comments', 'Other workflows']);
    const names = groups.flatMap((g) => g.events.map((e) => e.name));
    expect(names).toContain('issue.opened');
    expect(names).toContain('workflow.started');
    expect(names).not.toContain('comment.thumbs_up');
    expect(names).not.toContain('webhook.received');
  });

  it('says them in plain words', () => {
    expect(matchWords(catalog, { event: 'issue.opened' })).toBe('Issue opened');
    expect(matchWords(catalog, { command: 'triage', on: 'issue' })).toBe('/oak triage');
    expect(matchWords(catalog, { event: 'made.up' })).toBe('made.up');
  });

  it('reads the item type for references from the events inside every repository trigger', () => {
    const pulls = repo([{ repository: { repositories: [], events: [{ event: 'pull.opened' }, { command: 'review', on: 'pull' }] } }]);
    expect(itemFields(pulls).length).toBeGreaterThan(0);
    const issues = repo([{ repository: { repositories: [], events: [{ event: 'issue.opened' }] } }]);
    const mixed = repo([{ repository: { repositories: [], events: [{ event: 'issue.opened' }] } }, { repository: { repositories: [], events: [{ event: 'pull.opened' }] } }]);
    const asPaths = (d: WorkflowDefinition) => itemFields(d).map((r) => r.path).sort();
    const typeFields = (name: string) => (catalog.types.find((t) => t.name === name)?.fields ?? []).map((f) => `item.${f.name}`).sort();
    expect(asPaths(pulls)).toEqual(typeFields('pull'));
    expect(asPaths(issues)).toEqual(typeFields('issue'));
    expect(asPaths(mixed)).toEqual(typeFields('item'));
  });
});

describe('history', () => {
  it('undoes and redoes, and a new edit drops what could have been redone', () => {
    let h = emptyHistory<number>();
    h = record(h, 1, undefined, 0);
    h = record(h, 2, undefined, 0);
    const back = undo(h, 3)!;
    expect(back.value).toBe(2);
    const again = redo(back.history, 2)!;
    expect(again.value).toBe(3);
    expect(record(back.history, 2, undefined, 0).future).toEqual([]);
    expect(undo(emptyHistory<number>(), 1)).toBeUndefined();
  });

  it('makes a run of edits to one field a single step', () => {
    let h = emptyHistory<string>();
    h = record(h, 'a', 'name', 0);
    h = record(h, 'ab', 'name', 100);
    h = record(h, 'abc', 'name', 200);
    expect(h.past).toEqual(['a']);
    h = record(h, 'abcd', 'other', 300);
    expect(h.past).toEqual(['a', 'abcd']);
    h = record(h, 'x', 'other', 5000);
    expect(h.past).toHaveLength(3);
  });
});

describe('groupByCategory', () => {
  it('puts categories with nothing to add last and keeps the order otherwise', () => {
    const groups = groupByCategory([
      { category: 'Review', disabled: 'no' },
      { category: 'Forge', disabled: 'no' },
      { category: 'Outside' },
      { category: 'Forge' },
    ]);
    expect(groups.map(([name]) => name)).toEqual(['Forge', 'Outside', 'Review']);
  });

  it('puts what cannot be added last within its category, and orders categories by their tab', () => {
    const tab = (rank: number) => ({ id: String(rank), title: String(rank), rank });
    const groups = groupByCategory([
      { id: 'a', category: 'Messages', tabs: [tab(3)] },
      { id: 'b', category: 'Issues', disabled: 'no', tabs: [tab(0), tab(2)] },
      { id: 'c', category: 'Issues', tabs: [tab(0), tab(2)] },
      { id: 'd', category: 'AI', tabs: [tab(0)] },
    ]);
    expect(groups.map(([name, list]) => [name, list.map((e) => e.id)])).toEqual([
      ['AI', ['d']],
      ['Issues', ['c', 'b']],
      ['Messages', ['a']],
    ]);
  });
});

describe('runsInContainer', () => {
  const catalog = catalogFixture();

  it('is true only for steps whose step type is an agent', () => {
    expect(runsInContainer(catalog, { id: 'a', uses: 'agent' })).toBe(true);
    expect(runsInContainer(catalog, { id: 't', uses: 'triage' })).toBe(true);
    expect(runsInContainer(catalog, { id: 'c', uses: 'forge.comment' })).toBe(false);
    expect(runsInContainer(catalog, { id: 'b', branch: { cases: [] } })).toBe(false);
    expect(runsInContainer(catalog, { id: 'u', uses: 'made.up' })).toBe(false);
  });
});

describe('suggested entries', () => {
  const catalog = catalogFixture();
  const suggested = (d: WorkflowDefinition, list = 'steps') =>
    paletteEntries(d, catalog, list)
      .filter((e) => e.suggested !== undefined)
      .sort((a, b) => a.suggested! - b.suggested!)
      .map((e) => e.id);
  const repo = (event: string) => def({ triggers: [{ repository: { repositories: [], events: [{ event }] } }] });

  it('follows the item the trigger brings, then the plain Agent and If / else', () => {
    expect(suggested(repo('issue.opened'))).toEqual(['step:triage', 'step:forge.comment', 'step:forge.add_labels', 'step:agent', 'control:branch']);
    expect(suggested(repo('pull.opened'))).toEqual(['step:review', 'step:review.post', 'step:forge.comment', 'step:agent', 'control:branch']);
    expect(suggested(def({ triggers: [{ event: 'webhook.received' }] }))).toEqual(['step:http.request', 'step:notify.send', 'step:forge.create_issue', 'step:agent', 'control:branch']);
  });

  it('carries what the picker shows about each step type', () => {
    const entries = paletteEntries(repo('issue.opened'), catalog, 'steps');
    expect(entries.find((e) => e.id === 'step:triage')).toMatchObject({ container: true, changes: false, needs: 'an issue or pull request', badge: 'AI' });
    expect(entries.find((e) => e.id === 'step:forge.add_labels')).toMatchObject({ container: false, changes: true, outputs: ['added'] });
    expect(entries.find((e) => e.id === 'control:wait')?.container).toBeUndefined();
    const preset = entries.find((e) => e.id.startsWith('preset:agent:'))!;
    expect(preset.variantOf).toBe('Agent');
    expect(preset.outputs).toEqual(Object.keys(catalog.steps.find((s) => s.id === 'agent')!.presets!.find((p) => `preset:agent:${p.id}` === preset.id)!.with.output as object));
  });
});

describe('step picker entries', () => {
  const withExtras = () => {
    const c = catalogFixture();
    c.groups = [
      { id: 'ai', title: 'AI', categories: ['AI'] },
      { id: 'flow', title: 'Flow control', categories: ['Flow control'] },
      { id: 'code', title: 'Code and repositories', categories: ['Repository', 'Issues', 'Code review'] },
      { id: 'messages', title: 'Messages and HTTP', categories: ['Messages and HTTP'] },
    ];
    const agent = c.steps.find((s) => s.id === 'agent')!;
    agent.presets = [{ id: 'summarize', title: 'Summarize', description: 'Summarize the text.', icon: 'sparkles', with: { prompt: 'Summarize {{ event.name }}', output: { summary: 'string' } } }];
    return c;
  };
  const d = def({ triggers: [{ repository: { repositories: [], events: [{ event: 'issue.opened' }] } }] });

  it('puts presets right after their step type, with a deep copy of their inputs and an id of their own', () => {
    const catalog = withExtras();
    const entries = paletteEntries(d, catalog, 'steps');
    const ids = entries.map((e) => e.id);
    expect(ids.indexOf('preset:agent:summarize')).toBe(ids.indexOf('step:agent') + 1);
    const preset = entries.find((e) => e.id === 'preset:agent:summarize')!;
    expect(preset).toMatchObject({ title: 'Summarize', category: 'AI', icon: 'sparkles', badge: 'AI' });
    const made = preset.make(d);
    expect(made).toMatchObject({ id: 'summarize', uses: 'agent', with: { prompt: 'Summarize {{ event.name }}' } });
    (made.with!.output as Record<string, string>).summary = 'text';
    expect(catalog.steps.find((s) => s.id === 'agent')!.presets![0]!.with.output).toEqual({ summary: 'string' });
    expect(entries.find((e) => e.id === 'step:agent')!.description).toMatch(/prompt you write/);
  });

  it('makes a filter as an end step that stops on a failing check, and keeps it out of lanes and finally', () => {
    const entries = paletteEntries(d, withExtras(), 'steps');
    const filter = entries.find((e) => e.id === 'control:filter')!;
    expect(filter.make(d)).toMatchObject({ id: 'filter', if: { not: { field: expect.any(String) } }, end: { state: 'done', outcome: 'filtered' } });
    expect(paletteEntries(d, withExtras(), 'finally').find((e) => e.id === 'control:filter')!.disabled).toBeTruthy();
    expect(entries.find((e) => e.id === 'control:branch')).toMatchObject({ title: 'If / else', category: 'Flow control' });
    expect(entries.filter((e) => e.id.startsWith('control:')).map((e) => e.title)).toEqual(['If / else', 'Filter', 'Wait', 'Repeat', 'Run in parallel', 'End the run']);
  });

  it('lists agent step types under AI as well as in their own tab, and falls back to four tabs without groups', () => {
    const entries = paletteEntries(d, withExtras(), 'steps');
    const tabsOf = (id: string) => entries.find((e) => e.id === id)!.tabs!.map((t) => t.title);
    expect(tabsOf('step:triage')).toEqual(['AI', 'Code and repositories']);
    expect(tabsOf('control:wait')).toEqual(['Flow control']);
    expect(tabsOf('step:notify.send')).toEqual(['Messages and HTTP']);
    const bare = catalogFixture();
    delete bare.groups;
    expect(paletteGroups(bare).map((g) => g.title)).toEqual(['AI', 'Flow control', 'Code and repositories', 'Messages and HTTP']);
    const fallback = paletteEntries(d, bare, 'steps');
    expect(fallback.every((e) => (e.tabs?.length ?? 0) > 0)).toBe(true);
    expect(fallback.find((e) => e.id === 'step:forge.comment')!.tabs!.map((t) => t.title)).toEqual(['Code and repositories']);
  });

  it('finds Branch by search although the title says If / else', () => {
    const branch = paletteEntries(d, withExtras(), 'steps').find((e) => e.id === 'control:branch')!;
    expect(matches(branch, 'branch')).toBe(true);
    expect(matches(branch, 'zzz')).toBe(false);
  });

  it('disables presets that read an item where there is none, and diff presets where only issues come', () => {
    const catalog = withExtras();
    const agent = catalog.steps.find((s) => s.id === 'agent')!;
    agent.presets = [
      { id: 'summarize', title: 'Summarize', description: 'x', with: { context: ['item'], prompt: 'p' } },
      { id: 'review_diff', title: 'Review diff', description: 'x', with: { context: ['item', 'item.diff'], prompt: 'p' } },
      { id: 'free', title: 'Free', description: 'x', with: { prompt: 'p' } },
    ];
    const reason = (dd: WorkflowDefinition, id: string) => paletteEntries(dd, catalog, 'steps').find((e) => e.id === `preset:agent:${id}`)!.disabled;
    const itemless = def({ triggers: [{ event: 'manual.started' }] });
    expect(reason(itemless, 'summarize')).toMatch(/plain Agent step works here/);
    expect(reason(itemless, 'free')).toBeUndefined();
    const issues = def({ triggers: [{ repository: { repositories: [], events: [{ event: 'issue.opened' }] } }] });
    expect(reason(issues, 'summarize')).toBeUndefined();
    expect(reason(issues, 'review_diff')).toMatch(/only gets issues/);
    const pulls = def({ triggers: [{ repository: { repositories: [], events: [{ event: 'pull.opened' }] } }] });
    expect(reason(pulls, 'review_diff')).toBeUndefined();
  });
});

describe('repositoryName', () => {
  it('cuts at the last colon, since an account name may hold colons and spaces', () => {
    expect(repositoryName('github:oakestra/oakestra')).toBe('oakestra/oakestra');
    expect(repositoryName('GitHub App:oakestra/dashboard-v2')).toBe('oakestra/dashboard-v2');
    expect(repositoryName('prod: GitHub App:oakestra/dashboard-v2')).toBe('oakestra/dashboard-v2');
    expect(repositoryName('oakestra/oakestra')).toBe('oakestra/oakestra');
  });
});

describe('isFilter', () => {
  const catalog = catalogFixture();
  const filter = { id: 'only_bugs', if: { not: { field: 'item.labels', contains: 'bug' } }, end: { state: 'done', outcome: 'filtered' } };

  it('knows a filter by its exact shape and names it after its condition', () => {
    expect(isFilter(filter)).toBe(true);
    expect(titleOf(catalog, filter)).toEqual({ title: 'Filter', icon: 'filter', subtitle: 'Continues only when item.labels contains bug' });
    expect(isFilter({ ...filter, end: { state: 'done' } })).toBe(false);
    expect(isFilter({ ...filter, end: { state: 'failed', outcome: 'filtered' } })).toBe(false);
    expect(isFilter({ ...filter, if: { not: filter.if.not, field: 'x' } })).toBe(false);
    expect(isFilter({ ...filter, if: filter.if.not })).toBe(false);
    expect(titleOf(catalog, { id: 'stop', end: { state: 'done' } }).title).toBe('End the run');
  });
});
