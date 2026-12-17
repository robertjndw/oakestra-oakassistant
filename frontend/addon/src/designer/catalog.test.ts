import { describe, expect, it } from 'vitest';

import { catalogFixture, sample } from '../../test/designer';
import type { WorkflowDefinition } from '../api/types';
import { groupByCategory, lacksItem, matchWords, paletteEntries, referencesAt, repositoryEventGroups, switchedOff } from './catalog';
import { emptyHistory, record, redo, undo } from './history';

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
    expect(blocked).toEqual(['control:wait', 'control:parallel', 'control:end']);
  });

  it('decides what the settings switch off, and only when the settings alone decide it', () => {
    const d = def({
      settings: { apply: { value: false, type: 'boolean' }, mode: { value: 'stop', type: 'text' } },
      steps: [
        { id: 'a', uses: 'x', if: { field: 'settings.apply', is: true } },
        { id: 'b', uses: 'x', if: { all: [{ field: 'settings.apply', is: false }, { field: 'settings.mode', in: ['stop', 'ask'] }] } },
        { id: 'c', uses: 'x', if: { all: [{ field: 'settings.apply', is: true }, { field: 'item.state', is: 'open' }] } },
        { id: 'd', uses: 'x', if: { field: 'item.state', is: 'open' } },
        { id: 'e', uses: 'x' },
      ],
    });
    expect(d.steps.map((s) => switchedOff(d, s))).toEqual([true, false, true, false, false]);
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
});
