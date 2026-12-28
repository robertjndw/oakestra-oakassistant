import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { describe, expect, it } from 'vitest';

import type { WorkflowDefinition } from '../api/types';
import { sample } from '../../test/designer';
import { layoutDefinition } from './layout';
import {
  childLists,
  duplicateStep,
  formatPath,
  insertStep,
  insertTrigger,
  listAt,
  listSteps,
  moveOnto,
  moveStep,
  parsePath,
  previousIterationSteps,
  referencesTo,
  removalImpact,
  removeStep,
  removeTrigger,
  renameOutputField,
  renameStep,
  slotAfter,
  stepAt,
  stepKind,
  stepsBefore,
  uniqueId,
  updateStep,
} from './model';

const ids = (def: WorkflowDefinition) => listSteps(def).map((e) => e.step.id);

describe('paths', () => {
  it('round trips every container path', () => {
    for (const p of ['steps[0]', 'finally[2]', 'steps[1].branch.cases[0].steps[3]', 'steps[1].branch.else[0]', 'steps[2].parallel.lanes[1].steps[0]', 'steps[3].repeat.steps[1]']) {
      expect(formatPath(parsePath(p)!)).toBe(p);
    }
    expect(parsePath('steps[0')).toBeUndefined();
    expect(parsePath('steps..x')).toBeUndefined();
    expect(parsePath('')).toBeUndefined();
  });

  it('finds steps and lists by path', () => {
    const def = sample();
    expect(stepAt(def, 'steps[1].branch.cases[0].steps[1]')?.id).toBe('ping2');
    expect(stepAt(def, 'steps[1].branch.else[0]')?.id).toBe('issue');
    expect(stepAt(def, 'steps[2].parallel.lanes[1].steps[0]')?.id).toBe('lane_b');
    expect(stepAt(def, 'finally[0]')?.id).toBe('fin');
    expect(stepAt(def, 'steps[9]')).toBeUndefined();
    expect(listAt(def, 'steps[3].repeat.steps')).toHaveLength(2);
    expect(listAt({ ...def, finally: undefined }, 'finally')).toEqual([]);
    expect(listAt(def, 'steps[0]')).toBeUndefined();
    expect(childLists(stepAt(def, 'steps[1]')!, 'steps[1]').map((l) => [l.path, l.name])).toEqual([
      ['steps[1].branch.cases[0].steps', 'urgent'],
      ['steps[1].branch.cases[1].steps', 'normal'],
      ['steps[1].branch.else', 'else'],
    ]);
  });
});

describe('insert, update and remove', () => {
  it('inserts into every kind of list without touching the rest', () => {
    const def = sample();
    const before = structuredClone(def);
    const step = { id: 'new', uses: 'agent.run' };
    for (const [list, index] of [['steps', 0], ['steps', 4], ['steps[1].branch.else', 1], ['steps[2].parallel.lanes[0].steps', 0], ['steps[3].repeat.steps', 1], ['finally', 1]] as const) {
      const out = insertStep(def, list, index, step)!;
      expect(listAt(out, list)![index]).toEqual(step);
      expect(listAt(out, list)).toHaveLength(listAt(def, list)!.length + 1);
      expect(ids(out).filter((i) => i === 'new')).toHaveLength(1);
    }
    expect(def).toEqual(before);
    expect(insertStep(def, 'steps', 6, step)).toBeUndefined();
    expect(insertStep(def, 'steps[0]', 0, step)).toBeUndefined();
    expect(insertStep(def, 'steps[1].branch.cases[5].steps', 0, step)).toBeUndefined();
  });

  it('always offers an else list, creates it on insert and drops the key when it is emptied', () => {
    const def = sample();
    delete def.steps[1]!.branch!.else;
    expect(childLists(def.steps[1]!, 'steps[1]').map((l) => l.name)).toEqual(['urgent', 'normal', 'else']);
    expect(listAt(def, 'steps[1].branch.else')).toEqual([]);
    const added = insertStep(def, 'steps[1].branch.else', 0, { id: 'e', uses: 'x' })!;
    expect(added.steps[1]!.branch!.else).toHaveLength(1);
    const emptied = removeStep(added, 'steps[1].branch.else[0]')!;
    expect('else' in emptied.steps[1]!.branch!).toBe(false);
    expect(emptied.steps[1]!.branch!.cases).toBe(def.steps[1]!.branch!.cases);
    expect(insertStep(def, 'steps[0].branch.else', 0, { id: 'e' })).toBeUndefined();
  });

  it('creates finally on insert and drops it again when emptied', () => {
    const { finally: _f, ...bare } = sample();
    const added = insertStep(bare, 'finally', 0, { id: 'f', uses: 'x' })!;
    expect(added.finally).toHaveLength(1);
    expect('finally' in removeStep(added, 'finally[0]')!).toBe(false);
  });

  it('updates one step and keeps its unknown keys', () => {
    const def = sample();
    const out = updateStep(def, 'steps[1]', (s) => ({ ...s, on_failure: 'continue' }))!;
    expect(out.steps[1]).toMatchObject({ on_failure: 'continue', ui: { tone: 'alert' } });
    expect(out.vendor_key).toEqual({ keep: true });
    expect(out.steps[0]).toBe(def.steps[0]);
    expect(out.triggers).toBe(def.triggers);
  });

  it('removes a step from a nested list', () => {
    const out = removeStep(sample(), 'steps[1].branch.cases[0].steps[0]')!;
    expect(ids(out)).not.toContain('ping');
    expect(ids(out)).toContain('ping2');
    expect(removeStep(sample(), 'steps[7]')).toBeUndefined();
  });
});

describe('moveStep', () => {
  it('numbers slots before the move, so moving down within a list takes one off', () => {
    const def = sample();
    const down = moveStep(def, 'steps[0]', 'steps', 2)!;
    expect(ids(down).slice(0, 3)).toEqual(['route', 'ping', 'ping2']);
    expect(down.steps.map((s) => s.id)).toEqual(['route', 'look', 'both', 'loop']);
    const up = moveStep(def, 'steps[3]', 'steps', 0)!;
    expect(up.steps.map((s) => s.id)).toEqual(['loop', 'look', 'route', 'both']);
  });

  it('does nothing when dropped where it already is', () => {
    const def = sample();
    expect(moveStep(def, 'steps[1]', 'steps', 1)).toBe(def);
    expect(moveStep(def, 'steps[1]', 'steps', 2)).toBe(def);
  });

  it('keeps every other step identical, whatever the move', () => {
    const def = sample();
    const all = listSteps(def);
    const moves: [string, string, number][] = [
      ['steps[0]', 'steps[1].branch.else', 0],
      ['steps[1].branch.cases[0].steps[0]', 'steps[3].repeat.steps', 2],
      ['steps[3].repeat.steps[0]', 'finally', 1],
      ['finally[0]', 'steps[2].parallel.lanes[1].steps', 1],
      ['steps[1].branch.else[0]', 'steps', 0],
    ];
    // The moved steps are leaves, so each must come out as it went in and the others untouched.
    const leaves = (d: WorkflowDefinition) =>
      listSteps(d)
        .filter((e) => childLists(e.step, e.path).length === 0)
        .map((e) => JSON.stringify(e.step))
        .sort();
    for (const [from, list, index] of moves) {
      const out = moveStep(def, from, list, index)!;
      expect(out, `${from} -> ${list}[${index}]`).toBeDefined();
      expect(leaves(out)).toEqual(leaves(def));
      expect(listSteps(out)).toHaveLength(all.length);
      expect(ids(out).sort()).toEqual(ids(def).sort());
      expect(out.vendor_key).toBe(def.vendor_key);
      expect(out.triggers).toBe(def.triggers);
    }
  });

  it('puts the step in the slot it was dropped on', () => {
    const out = moveStep(sample(), 'steps[0]', 'steps[1].branch.else', 1)!;
    expect(out.steps[0]!.branch!.else!.map((s) => s.id)).toEqual(['issue', 'look']);
  });

  it('adjusts a destination that lies inside a later sibling', () => {
    const out = moveStep(sample(), 'steps[0]', 'steps[3].repeat.steps', 0)!;
    expect(out.steps.map((s) => s.id)).toEqual(['route', 'both', 'loop']);
    expect(out.steps[2]!.repeat!.steps.map((s) => s.id)).toEqual(['look', 'check', 'next']);
  });

  it('refuses to move a container into itself or its own children', () => {
    const def = sample();
    expect(moveStep(def, 'steps[1]', 'steps[1].branch.else', 0)).toBeUndefined();
    expect(moveStep(def, 'steps[3]', 'steps[3].repeat.steps', 1)).toBeUndefined();
    expect(moveStep(def, 'steps[2]', 'steps[2].parallel.lanes[0].steps', 0)).toBeUndefined();
    expect(moveStep(def, 'steps[0]', 'steps', 9)).toBeUndefined();
    expect(moveStep(def, 'steps[9]', 'steps', 0)).toBeUndefined();
  });
});

describe('slotAfter and moveOnto', () => {
  // The sample plus a repeat nested in a branch arm and an end step closing the else arm.
  const nested = (): WorkflowDefinition => {
    const def = sample();
    const route = def.steps[1]!.branch!;
    route.cases[0]!.steps.push({ id: 'inner', repeat: { max: 2, steps: [{ id: 'deep', uses: 'agent.run' }] } });
    route.else!.push({ id: 'stop', end: { state: 'failed' } });
    return def;
  };

  it.each([
    ['a trigger leads to the first step, past the condition', 'triggers[0]', { list: 'steps', index: 0 }],
    ['the condition leads to the first step', 'if', { list: 'steps', index: 0 }],
    ['a plain step', 'steps[0]', { list: 'steps', index: 1 }],
    ['a branch, after all of it', 'steps[1]', { list: 'steps', index: 2 }],
    ['a step in a case', 'steps[1].branch.cases[0].steps[0]', { list: 'steps[1].branch.cases[0].steps', index: 1 }],
    ['a repeat nested in a case, after all of it', 'steps[1].branch.cases[0].steps[2]', { list: 'steps[1].branch.cases[0].steps', index: 3 }],
    ['a step in that repeat', 'steps[1].branch.cases[0].steps[2].repeat.steps[0]', { list: 'steps[1].branch.cases[0].steps[2].repeat.steps', index: 1 }],
    ['the last step of the else', 'steps[1].branch.else[0]', { list: 'steps[1].branch.else', index: 1 }],
    ['a parallel, after all of it', 'steps[2]', { list: 'steps', index: 3 }],
    ['a step in a lane', 'steps[2].parallel.lanes[1].steps[0]', { list: 'steps[2].parallel.lanes[1].steps', index: 1 }],
    ['the last main step, a repeat', 'steps[3]', { list: 'steps', index: 4 }],
    ['a finally step', 'finally[0]', { list: 'finally', index: 1 }],
    ['an end step', 'steps[1].branch.else[1]', undefined],
    ['a path that is not there', 'steps[9]', undefined],
  ])('%s', (_name, key, want) => {
    const def = nested();
    expect(slotAfter(def, layoutDefinition(def).edges, key)).toEqual(want);
  });

  it('agrees with the plus on the edge that leaves each node', () => {
    const def = nested();
    const { edges } = layoutDefinition(def);
    for (const { path } of listSteps(def)) {
      const step = stepAt(def, path)!;
      if (step.end) continue;
      const exit = step.repeat || step.branch || step.parallel ? `join:${path}` : `step:${path}`;
      expect(slotAfter(def, edges, path)).toEqual(edges.find((e) => e.source === exit)!.data!.slot);
    }
  });

  it('reaches the first step from each of several triggers, with or without a condition', () => {
    const def: WorkflowDefinition = { name: 'Two', triggers: [{ event: 'manual.started' }, { event: 'webhook.received' }], steps: [{ id: 'a', uses: 'agent.run' }] };
    expect(slotAfter(def, layoutDefinition(def).edges, 'triggers[1]')).toEqual({ list: 'steps', index: 0 });
    const gated = { ...def, if: { field: 'event.name', is: 'manual' } };
    expect(slotAfter(gated, layoutDefinition(gated).edges, 'triggers[0]')).toEqual({ list: 'steps', index: 0 });
    expect(slotAfter(def, layoutDefinition(def).edges, 'if')).toBeUndefined();
  });

  it('says whether a step pulled onto moves, is refused or stays', () => {
    const def = sample();
    expect(moveOnto(def, 'steps[3]', { list: 'steps', index: 1 })).toBe('move');
    // Already right after the source.
    expect(moveOnto(def, 'steps[1]', { list: 'steps', index: 1 })).toBeUndefined();
    // Into itself.
    expect(moveOnto(def, 'steps[3]', { list: 'steps[3].repeat.steps', index: 1 })).toBeUndefined();
    // A repeat may not go into finally; a branch without a wait, end or parallel may go into a lane.
    expect(moveOnto(def, 'steps[3]', { list: 'finally', index: 1 })).toBe('refused');
    expect(moveOnto(def, 'steps[1]', { list: 'steps[2].parallel.lanes[0].steps', index: 1 })).toBe('move');
    expect(moveOnto(def, 'steps[9]', { list: 'steps', index: 0 })).toBeUndefined();
  });
});

describe('uniqueId and duplicateStep', () => {
  it('finds the first free id and cleans a base', () => {
    const def = sample();
    expect(uniqueId(def, 'fresh')).toBe('fresh');
    expect(uniqueId(def, 'look')).toBe('look_2');
    expect(uniqueId(def, 'hook')).toBe('hook_2');
    expect(uniqueId(def, 'Send mail!')).toBe('send_mail_');
    expect(uniqueId(def, '9')).toBe('step');
    expect(uniqueId(def, 'look', ['look_2'])).toBe('look_3');
  });

  it('copies a container with fresh ids and rewrites references inside the copy only', () => {
    const def = sample();
    const { definition, path } = duplicateStep(def, 'steps[3]')!;
    expect(path).toBe('steps[4]');
    const copy = definition.steps[4]!;
    expect(copy.id).toBe('loop_copy');
    expect(copy.repeat!.steps.map((s) => s.id)).toEqual(['check_copy', 'next_copy']);
    expect(copy.repeat!.until).toEqual({ field: 'steps.check_copy.done', is: true });
    expect(copy.repeat!.steps[0]!.with!.prompt).toBe('Again: {{ loop.previous.check_copy.v }} (the steps.check text is prose)');
    expect(copy.repeat!.steps[1]!.if).toEqual({ all: [{ field: 'steps.check_copy.done', is: false }, { field: 'steps.look.x', is: '{{ steps.check_copy.y }}' }] });
    expect(definition.steps[3]).toEqual(def.steps[3]);
    expect(new Set(ids(definition)).size).toBe(ids(definition).length);
  });

  it('copies a branch, leaving references to steps outside it alone', () => {
    const { definition } = duplicateStep(sample(), 'steps[1]')!;
    const copy = definition.steps[2]!;
    expect(copy.id).toBe('route_copy');
    const cases = copy.branch!.cases;
    expect(cases[0]!.steps[0]!.with!.text).toBe('{{ steps.look.output.title }} and {{ steps.ping_b_copy.x }}');
    expect(copy.ui).toEqual({ tone: 'alert' });
    expect(duplicateStep(definition, 'steps[1]')!.definition.steps[2]!.id).toBe('route_copy_2');
    expect(duplicateStep(sample(), 'steps[1].branch.else[0]')!.path).toBe('steps[1].branch.else[1]');
  });
});

describe('delays and waits answered on the run page', () => {
  const def = (): WorkflowDefinition => ({
    name: 'Pause',
    triggers: [{ event: 'manual.started' }],
    steps: [
      { id: 'draft', uses: 'agent.run', with: { prompt: 'Write it' } },
      {
        id: 'ask',
        wait: { for: { approved: [{ event: 'dashboard.answered' }], rejected: [{ event: 'dashboard.answered' }] }, timeout: '2d', on_timeout: 'continue', message: 'Post {{ steps.draft.output.title }}?' },
      },
      { id: 'cool_down', delay: '{{ settings.hours }}h' },
    ],
  });

  it('tells a delay from the other kinds, also while its text is empty', () => {
    expect(stepKind({ id: 'p', delay: '2h' })).toBe('delay');
    expect(stepKind({ id: 'p', delay: '' })).toBe('delay');
    expect(stepKind(def().steps[1]!)).toBe('wait');
  });

  it('keeps a delay and a wait message as written through insert, duplicate and move', () => {
    const inserted = insertStep(def(), 'steps', 0, { id: 'first', delay: '30m' })!;
    expect(inserted.steps[0]).toEqual({ id: 'first', delay: '30m' });
    const { definition } = duplicateStep(def(), 'steps[2]')!;
    expect(definition.steps[3]).toEqual({ id: 'cool_down_copy', delay: '{{ settings.hours }}h' });
    const moved = moveStep(def(), 'steps[2]', 'steps', 0)!;
    expect(moved.steps[0]).toEqual({ id: 'cool_down', delay: '{{ settings.hours }}h' });
    expect(moved.steps[2]!.wait).toEqual(def().steps[1]!.wait);
  });

  it('rewrites a step a wait message reads when that step is renamed', () => {
    const renamed = renameStep(def(), 'steps[0]', 'writer')!;
    expect(renamed.steps[1]!.wait!.message).toBe('Post {{ steps.writer.output.title }}?');
    expect(referencesTo(def(), 'draft')).toEqual(['steps[1]']);
  });
});

describe('renameStep', () => {
  it('rewrites templates, conditions, matchers and loop.previous, and nothing else', () => {
    const out = renameStep(sample(), 'steps[0]', 'scan')!;
    expect(out.steps[0]!.id).toBe('scan');
    expect(out.cancel_on).toEqual({ stop: [{ command: 'stop', of: 'scan' }] });
    expect(out.steps[1]!.branch!.cases[0]!.if).toEqual({ field: 'steps.scan.output.urgent', is: true });
    expect(out.steps[1]!.branch!.cases[0]!.steps[0]!.with!.text).toBe('{{ steps.scan.output.title }} and {{ steps.ping_b.x }}');
    expect(out.steps[1]!.branch!.else![0]!.with!.title).toBe('{{ steps.scan.output.title }}');
    expect(out.steps[3]!.repeat!.steps[1]!.if).toEqual({ all: [{ field: 'steps.check.done', is: false }, { field: 'steps.scan.x', is: '{{ steps.check.y }}' }] });
    expect(out.finally![0]!.with!.body).toBe('{{ steps.scan.output.title }} {{ steps.lane_a.r }}');
    expect(out.steps[0]!.with!.prompt).toBe('Look at {{ event.body }}');
  });

  it('leaves similar ids, other prefixes and prose alone', () => {
    const def = sample();
    const out = renameStep(def, 'steps[3].repeat.steps[0]', 'verify')!;
    expect(out.steps[3]!.repeat!.until).toEqual({ field: 'steps.verify.done', is: true });
    expect(out.steps[3]!.repeat!.steps[0]!.with!.prompt).toBe('Again: {{ loop.previous.verify.v }} (the steps.check text is prose)');
    const ping = renameStep(def, 'steps[1].branch.cases[0].steps[0]', 'ping_x')!;
    expect(ping.steps[1]!.branch!.cases[0]!.steps[0]!.with!.text).toContain('{{ steps.ping_b.x }}');
    const b = renameStep(def, 'steps[1].branch.cases[1].steps[0]', 'pb')!;
    expect(b.steps[1]!.branch!.cases[0]!.steps[0]!.with!.text).toBe('{{ steps.look.output.title }} and {{ steps.pb.x }}');
    expect(ids(b).filter((i) => i === 'ping')).toHaveLength(1);
  });

  it('keeps everything else identical and refuses bad or taken ids', () => {
    const def = sample();
    const out = renameStep(def, 'steps[2]', 'together')!;
    expect(JSON.stringify(out).replace('together', 'both')).toBe(JSON.stringify(def));
    expect(renameStep(def, 'steps[0]', 'route')).toBeUndefined();
    expect(renameStep(def, 'steps[0]', 'hook')).toBeUndefined();
    expect(renameStep(def, 'steps[0]', 'Bad Id')).toBeUndefined();
    expect(renameStep(def, 'steps[0]', 'look')).toBe(def);
    expect(renameStep(def, 'steps[9]', 'zzz')).toBeUndefined();
  });
});

describe('stepsBefore', () => {
  const idsAt = (path: string) => stepsBefore(sample(), path).map((r) => r.id);

  it('lists what a step added at the end of a list could read', () => {
    const def: WorkflowDefinition = {
      name: 'x',
      triggers: [],
      steps: [{ id: 'a', uses: 'agent.run' }, { id: 'r', repeat: { max: 2, steps: [] } }, { id: 'b', uses: 'agent.run' }],
      finally: [],
    };
    const at = (path: string) => stepsBefore(def, path).map((r) => r.id);
    expect(at('steps[3]')).toEqual(['a', 'r', 'b']);
    expect(at('steps[1].repeat.steps[0]')).toEqual(['a']);
    expect(at('finally[0]')).toEqual(['a', 'r', 'b']);
    expect(stepsBefore({ ...def, steps: [] }, 'steps[0]')).toEqual([]);
  });


  it('lists the earlier steps in document order', () => {
    expect(idsAt('steps[0]')).toEqual([]);
    expect(idsAt('steps[1]')).toEqual(['look']);
    expect(idsAt('steps[2]')).toEqual(['look', 'route', 'ping', 'ping2', 'ping_b', 'issue']);
  });

  it('leaves out the containers a step is in and sibling cases, but not earlier steps of its own', () => {
    expect(idsAt('steps[1].branch.cases[0].steps[1]')).toEqual(['look', 'ping']);
    expect(idsAt('steps[1].branch.cases[1].steps[0]')).toEqual(['look']);
    expect(idsAt('steps[1].branch.else[0]')).toEqual(['look']);
  });

  it('leaves out sibling lanes of a parallel and the repeat a step is in', () => {
    const def = sample();
    const out = insertStep(def, 'steps[2].parallel.lanes[1].steps', 1, { id: 'lane_b2', uses: 'agent.run' })!;
    expect(stepsBefore(out, 'steps[2].parallel.lanes[1].steps[1]').map((r) => r.id)).toEqual(['look', 'route', 'ping', 'ping2', 'ping_b', 'issue', 'lane_b']);
    expect(idsAt('steps[3].repeat.steps[1]')).toEqual(['look', 'route', 'ping', 'ping2', 'ping_b', 'issue', 'both', 'lane_a', 'lane_b', 'check']);
  });

  it('lets finally read every main step, and the finally steps before it', () => {
    const def = insertStep(sample(), 'finally', 1, { id: 'fin2', uses: 'x' })!;
    const got = stepsBefore(def, 'finally[1]').map((r) => r.id);
    expect(got).toEqual(expect.arrayContaining(['look', 'ping_b', 'lane_b', 'loop', 'next', 'fin']));
    expect(got).not.toContain('fin2');
    expect(stepsBefore(def, 'finally[0]').map((r) => r.id)).not.toContain('fin2');
    expect(stepsBefore(def, 'steps[0]').map((r) => r.id)).not.toContain('fin');
  });

  it('names the steps loop.previous may read inside a repeat', () => {
    expect(previousIterationSteps(sample(), 'steps[3].repeat.steps[0]').map((r) => r.id)).toEqual(['check', 'next']);
    expect(previousIterationSteps(sample(), 'steps[0]')).toEqual([]);
  });
});

describe('referencesTo and removalImpact', () => {
  it('finds who reads a step, including the definition itself', () => {
    const def = sample();
    expect(referencesTo(def, 'look')).toEqual(expect.arrayContaining(['steps[1].branch.cases[0].steps[0]', 'steps[1].branch.else[0]', 'finally[0]', 'cancel_on']));
    expect(referencesTo(def, 'ping_b')).toEqual(['steps[1].branch.cases[0].steps[0]']);
    expect(referencesTo(def, 'lane_b')).toEqual([]);
    expect(referencesTo(def, 'check')).toEqual(expect.arrayContaining(['steps[3]', 'steps[3].repeat.steps[1]']));
  });

  it('reports what removing a container would leave dangling, not what is inside it', () => {
    const def = sample();
    expect(removalImpact(def, 'steps[3]')).toEqual([]);
    expect(removalImpact(def, 'steps[2]')).toEqual([{ id: 'lane_a', readBy: ['finally[0]'] }]);
    expect(removalImpact(def, 'steps[1].branch.cases[1].steps[0]')).toEqual([{ id: 'ping_b', readBy: ['steps[1].branch.cases[0].steps[0]'] }]);
    expect(removalImpact(def, 'steps[0]')[0]).toMatchObject({ id: 'look' });
  });
});

describe('the built-in templates the backend writes as test data', () => {
  const dir = resolve(process.cwd(), '../../internal/workflow/testdata');
  const load = (name: string) => JSON.parse(readFileSync(resolve(dir, `template-${name}.json`), 'utf8')) as WorkflowDefinition;

  for (const name of ['review', 'triage', 'enrichment', 'fix-with-approval']) {
    it(`${name}: an identity move, a duplicate and a rename keep the rest as it was`, () => {
      const def = load(name);
      const first = listSteps(def)[0]!;
      expect(moveStep(def, first.path, 'steps', 0)).toBe(def);
      const all = listSteps(def);
      for (const e of all) {
        if (!e.step.id || /^[a-z][a-z0-9_]*$/.test(e.step.id) === false) continue;
        const out = renameStep(def, e.path, `${e.step.id}_x`)!;
        expect(out).toBeDefined();
        expect(JSON.stringify(out).replaceAll(`${e.step.id}_x`, e.step.id)).toBe(JSON.stringify(def));
      }
      const dup = duplicateStep(def, first.path)!;
      expect(listSteps(dup.definition)).toHaveLength(all.length + listSteps({ ...def, steps: [first.step], finally: [] }).length);
      expect(def).toEqual(load(name));
    });
  }
});

describe('what follows a rename besides step ids', () => {
  it('rewrites run.step when a step is renamed, and counts it as read', () => {
    const def: WorkflowDefinition = {
      name: 'n',
      triggers: [],
      steps: [{ id: 'plan', uses: 'agent.run' }],
      finally: [
        { id: 'a', uses: 'notify.send', if: { field: 'run.step', is: 'plan' } },
        { id: 'b', uses: 'notify.send', if: { all: [{ field: 'run.step', in: ['plan', 'agent.run'] }, { field: 'run.outcome', is: 'plan' }] } },
      ],
    };
    expect(referencesTo(def, 'plan')).toEqual(['finally[0]', 'finally[1]']);
    const next = renameStep(def, 'steps[0]', 'draft')!;
    expect(next.finally!.map((s) => s.if)).toEqual([{ field: 'run.step', is: 'draft' }, { all: [{ field: 'run.step', in: ['draft', 'agent.run'] }, { field: 'run.outcome', is: 'plan' }] }]);
  });

  it('renames a field an agent is asked for in its place, with what reads it', () => {
    const def: WorkflowDefinition = {
      name: 'n',
      triggers: [],
      steps: [
        {
          id: 'r',
          repeat: {
            max: 2,
            until: { field: 'steps.look.output.ok', is: true },
            steps: [
              { id: 'look', uses: 'agent.run', with: { prompt: '{{ loop.previous.look.output.ok }}', output: { ok: 'boolean', ok_why: 'string' } } },
              { id: 'say', uses: 'notify.send', with: { text: '{{ steps.look.output.ok }} {{ steps.look.output.ok_why }} {{ steps.look2.output.ok }} steps.look.output.ok' } },
            ],
          },
        },
      ],
    };
    const next = renameOutputField(def, 'steps[0].repeat.steps[0]', 'output', 'ok', 'good')!;
    const [look, say] = next.steps[0]!.repeat!.steps;
    expect(Object.entries(look!.with!.output as object)).toEqual([['good', 'boolean'], ['ok_why', 'string']]);
    expect(look!.with!.prompt).toBe('{{ loop.previous.look.output.good }}');
    expect(say!.with!.text).toBe('{{ steps.look.output.good }} {{ steps.look.output.ok_why }} {{ steps.look2.output.ok }} steps.look.output.ok');
    expect(next.steps[0]!.repeat!.until).toEqual({ field: 'steps.look.output.good', is: true });
    expect(renameOutputField(def, 'steps[0].repeat.steps[0]', 'output', 'ok', 'ok_why')).toBeUndefined();
  });
});

describe('the run defaults when the triggers change kind', () => {
  const repository = { repository: { repositories: [], events: [] } };
  const schedule = { event: 'schedule.due' };
  const withRuns = (triggers: WorkflowDefinition['triggers'], once_per?: string, if_running?: string): WorkflowDefinition => ({ name: 'n', triggers, ...(once_per ? { once_per } : {}), ...(if_running ? { if_running } : {}), steps: [] });
  const swap = (def: WorkflowDefinition, to: WorkflowDefinition['triggers'][number]) => {
    const { once_per, if_running } = insertTrigger(removeTrigger(def, 0)!, 0, to)!;
    return [once_per, if_running];
  };

  it('drops the defaults of the old kind, both ways', () => {
    expect(swap(withRuns([repository], 'item', 'skip'), schedule)).toEqual([undefined, undefined]);
    expect(swap(withRuns([schedule], 'event', 'allow'), repository)).toEqual([undefined, undefined]);
  });

  it('keeps what the author chose, but not a once_per that needs an item', () => {
    expect(swap(withRuns([repository], 'head', 'replace'), schedule)).toEqual([undefined, 'replace']);
    expect(swap(withRuns([schedule], 'event', 'skip'), repository)).toEqual(['event', 'skip']);
  });

  it('leaves both alone when the same kind comes back or another trigger joins', () => {
    expect(swap(withRuns([repository], 'item', 'skip'), repository)).toEqual(['item', 'skip']);
    expect(swap(withRuns([schedule], 'event', 'allow'), schedule)).toEqual(['event', 'allow']);
    expect(insertTrigger(withRuns([repository], 'item', 'skip'), 1, repository)).toMatchObject({ once_per: 'item', if_running: 'skip' });
  });
});
