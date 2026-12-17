import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { describe, expect, it } from 'vitest';

import { sample } from '../../test/designer';
import type { WorkflowDefinition } from '../api/types';
import { type FlowNode, hiddenSteps, layoutDefinition, SIZE, visibleNeighbour } from './layout';
import { listSteps } from './model';

const STEP_KINDS = new Set(['step', 'repeat', 'branch', 'parallel']);

const rect = (n: FlowNode) => ({ x: n.position.x, y: n.position.y, w: n.width!, h: n.height! });

function overlaps(a: FlowNode, b: FlowNode): boolean {
  const p = rect(a);
  const q = rect(b);
  return p.x < q.x + q.w && q.x < p.x + p.w && p.y < q.y + q.h && q.y < p.y + p.h;
}

function inside(inner: FlowNode, frame: FlowNode): boolean {
  const i = rect(inner);
  const f = rect(frame);
  return i.x >= f.x && i.y >= f.y && i.x + i.w <= f.x + f.w && i.y + i.h <= f.y + f.h;
}

function check(def: WorkflowDefinition, hidden: ReadonlySet<string> = new Set()) {
  const out = layoutDefinition(def, { hidden });
  const solid = out.nodes.filter((n) => n.data.kind !== 'frame');

  // No two nodes overlap, frames aside, which hold their children on purpose.
  for (let i = 0; i < solid.length; i++) for (let j = i + 1; j < solid.length; j++) expect(overlaps(solid[i]!, solid[j]!), `${solid[i]!.id} and ${solid[j]!.id}`).toBe(false);
  expect(new Set(out.nodes.map((n) => n.id)).size).toBe(out.nodes.length);
  expect(new Set(out.edges.map((e) => e.id)).size).toBe(out.edges.length);

  // Every step is drawn once, and an edge only joins nodes that exist.
  const drawn = solid.filter((n) => STEP_KINDS.has(n.data.kind)).map((n) => n.data.path);
  const isHidden = (path: string) => [...hidden].some((h) => path === h || path.startsWith(`${h}.`));
  expect(drawn.sort()).toEqual(listSteps(def).map((e) => e.path).filter((p) => !isHidden(p)).sort());
  const ids = new Set(out.nodes.map((n) => n.id));
  for (const e of out.edges) {
    expect(ids.has(e.source), e.id).toBe(true);
    expect(ids.has(e.target), e.id).toBe(true);
  }

  // A repeat's frame holds its head and everything inside, and no frame holds a stranger.
  for (const frame of out.nodes.filter((n) => n.data.kind === 'frame')) {
    const path = frame.data.path!;
    const own = listSteps(def).filter((e) => e.path.startsWith(`${path}.`) && !isHidden(e.path)).map((e) => e.path);
    for (const n of solid) {
      const owned = n.data.path === path || own.includes(n.data.path ?? '') || n.id === `join:${path}` || n.id.startsWith(`slot:${path}.`);
      expect(inside(n, frame), `${n.id} in ${frame.id}`).toBe(owned);
    }
  }

  // Everything sits in the reported box.
  for (const n of out.nodes) {
    const r = rect(n);
    expect(r.x).toBeGreaterThanOrEqual(0);
    expect(r.y).toBeGreaterThanOrEqual(0);
    expect(r.x + r.w).toBeLessThanOrEqual(out.width);
    expect(r.y + r.h).toBeLessThanOrEqual(out.height);
  }
  return out;
}

describe('layoutDefinition', () => {
  const dir = resolve(process.cwd(), '../../internal/workflow/testdata');
  for (const name of ['review', 'triage', 'enrichment', 'fix-issue']) {
    it(`lays out the ${name} template without overlap`, () => {
      const def = JSON.parse(readFileSync(resolve(dir, `template-${name}.json`), 'utf8')) as WorkflowDefinition;
      const out = check(def);
      expect(out.nodes.filter((n) => n.data.kind === 'trigger')).toHaveLength(def.triggers.length);
      expect(out.nodes.some((n) => n.data.kind === 'condition')).toBe(!!def.if);
    });
  }

  it('lays out every kind of container', () => {
    const out = check(sample());
    const at = (id: string) => out.nodes.find((n) => n.id === id)!;
    // Cases and lanes are columns side by side below their head, and merge in one join.
    const [a, b] = [at('step:steps[1].branch.cases[0].steps[0]'), at('step:steps[1].branch.cases[1].steps[0]')];
    expect(a.position.y).toBe(b.position.y);
    expect(a.position.x).toBeLessThan(b.position.x);
    expect(at('step:steps[1].branch.else[0]').position.x).toBeGreaterThan(b.position.x);
    expect(at('step:steps[1]').position.y).toBeLessThan(a.position.y);
    expect(at('join:steps[1]').position.y).toBeGreaterThan(at('step:steps[1].branch.cases[0].steps[1]').position.y);
    expect(at('step:steps[2].parallel.lanes[0].steps[0]').position.y).toBe(at('step:steps[2].parallel.lanes[1].steps[0]').position.y);
    expect(out.edges.filter((e) => e.target === 'join:steps[1]')).toHaveLength(3);
    expect(out.edges.find((e) => e.target === 'step:steps[1].branch.cases[1].steps[0]')?.label).toBe('normal');
    expect(out.edges.find((e) => e.target === 'step:steps[1].branch.else[0]')?.label).toBe('else');
    // finally is its own section below the end of the steps.
    expect(at('section:finally').position.y).toBeGreaterThan(at('end:steps').position.y);
    expect(at('step:finally[0]').position.y).toBeGreaterThan(at('section:finally').position.y);
    expect(out.edges.some((e) => e.source === 'end:steps')).toBe(false);
  });

  it('puts the slot of each gap on its edge', () => {
    const out = check(sample());
    const slotOf = (source: string, target: string) => out.edges.find((e) => e.id === `${source}->${target}`)?.data?.slot;
    expect(slotOf('step:steps[0]', 'step:steps[1]')).toEqual({ list: 'steps', index: 1 });
    expect(slotOf('join:steps[1]', 'step:steps[2]')).toEqual({ list: 'steps', index: 2 });
    expect(slotOf('trigger:0', 'condition')).toBeUndefined();
    expect(slotOf('condition', 'step:steps[0]')).toEqual({ list: 'steps', index: 0 });
    expect(slotOf('step:steps[3]', 'step:steps[3].repeat.steps[0]')).toEqual({ list: 'steps[3].repeat.steps', index: 0 });
    expect(slotOf('step:steps[3].repeat.steps[1]', 'join:steps[3]')).toEqual({ list: 'steps[3].repeat.steps', index: 2 });
    expect(slotOf('step:steps[1].branch.cases[0].steps[0]', 'step:steps[1].branch.cases[0].steps[1]')).toEqual({ list: 'steps[1].branch.cases[0].steps', index: 1 });
    expect(slotOf('join:steps[3]', 'end:steps')).toEqual({ list: 'steps', index: 4 });
    expect(slotOf('step:finally[0]', 'end:finally')).toEqual({ list: 'finally', index: 1 });
  });

  it('shows a placeholder with its slot for every empty list', () => {
    const def: WorkflowDefinition = {
      name: 'Empty',
      triggers: [{ event: 'manual.started' }, { event: 'schedule.due' }],
      steps: [
        { id: 'r', repeat: { max: 2, steps: [] } },
        { id: 'b', branch: { cases: [{ name: 'x', steps: [] }], else: [] } },
        { id: 'p', parallel: { lanes: [{ name: 'one', steps: [] }, { name: 'two', steps: [] }] } },
      ],
    };
    const out = check(def);
    const slots = out.nodes.filter((n) => n.data.kind === 'slot').map((n) => n.data.slot);
    expect(slots).toEqual(
      expect.arrayContaining([
        { list: 'steps[0].repeat.steps', index: 0 },
        { list: 'steps[1].branch.cases[0].steps', index: 0 },
        { list: 'steps[1].branch.else', index: 0 },
        { list: 'steps[2].parallel.lanes[1].steps', index: 0 },
        { list: 'finally', index: 0 },
      ]),
    );
    // Two triggers and no condition meet in a start node that carries the first slot.
    expect(out.edges.find((e) => e.source === 'start')?.data?.slot).toEqual({ list: 'steps', index: 0 });
    expect(layoutDefinition({ ...def, steps: [] }).nodes.some((n) => n.id === 'slot:steps')).toBe(true);
    expect(layoutDefinition({ ...def, triggers: [] }).nodes.some((n) => n.data.kind === 'trigger_slot')).toBe(true);
  });

  it('draws an else column even when the branch has no else key', () => {
    const def = sample();
    delete def.steps[1]!.branch!.else;
    const out = check(def);
    expect(out.nodes.find((n) => n.id === 'slot:steps[1].branch.else')?.data.slot).toEqual({ list: 'steps[1].branch.else', index: 0 });
  });

  it('can leave out an empty finally and is deterministic', () => {
    const def = sample();
    delete def.finally;
    expect(layoutDefinition(def, { emptyFinally: false }).nodes.some((n) => n.data.kind === 'section')).toBe(false);
    expect(layoutDefinition(def).nodes.some((n) => n.data.kind === 'section')).toBe(true);
    expect(layoutDefinition(sample())).toEqual(layoutDefinition(sample()));
  });

  it('draws every card at one size, placeholders at its width', () => {
    const out = check(sample());
    const cards = out.nodes.filter((n) => ['trigger', 'trigger_slot', 'condition', 'step', 'repeat', 'branch', 'parallel'].includes(n.data.kind));
    for (const n of cards) expect({ id: n.id, w: n.width, h: n.height }).toEqual({ id: n.id, w: SIZE.card.width, h: SIZE.card.height });
    for (const n of out.nodes.filter((n) => n.data.kind === 'slot' || n.data.kind === 'section')) expect(n.width).toBe(SIZE.card.width);
    const repo = check({ ...sample(), triggers: [{ repository: { repositories: [], events: [] } }, { event: 'schedule.due' }] });
    expect(new Set(repo.nodes.filter((n) => n.data.kind === 'trigger').map((n) => n.height))).toEqual(new Set([SIZE.card.height]));
  });
});

describe('switched-off steps', () => {
  const off = { if: { field: 'settings.extra', is: true } };
  const withOff = (): WorkflowDefinition => ({
    name: 'Off',
    settings: { extra: false },
    triggers: [{ event: 'manual.started' }],
    steps: [
      { id: 'a', uses: 'agent' },
      { id: 'b', uses: 'agent', ...off },
      { id: 'c', uses: 'agent', ...off },
      { id: 'd', uses: 'agent' },
      {
        id: 'br',
        branch: {
          cases: [{ name: 'x', steps: [{ id: 'x1', uses: 'agent', ...off }, { id: 'x2', uses: 'agent' }] }],
          else: [{ id: 'e1', uses: 'agent', ...off }],
        },
      },
      { id: 'par', parallel: { lanes: [{ name: 'l', steps: [{ id: 'l1', uses: 'agent' }, { id: 'l2', uses: 'agent', ...off }] }] } },
      { id: 'rep', repeat: { max: 2, steps: [{ id: 'r1', uses: 'agent', ...off }, { id: 'r2', uses: 'agent' }] } },
      { id: 'box', ...off, repeat: { max: 2, steps: [{ id: 'in', uses: 'agent' }] } },
      { id: 'z', uses: 'agent', ...off },
    ],
  });

  it('hides the outermost switched-off steps, but never one with a problem or the selection inside', () => {
    const def = withOff();
    expect([...hiddenSteps(def)]).toEqual([
      'steps[1]',
      'steps[2]',
      'steps[4].branch.cases[0].steps[0]',
      'steps[4].branch.else[0]',
      'steps[5].parallel.lanes[0].steps[1]',
      'steps[6].repeat.steps[0]',
      'steps[7]',
      'steps[8]',
    ]);
    const problems = new Map([['steps[7].repeat.steps[0]', []]]);
    expect(hiddenSteps(def, { problems }).has('steps[7]')).toBe(false);
    expect(hiddenSteps(def, { selected: 'steps[2]' }).has('steps[2]')).toBe(false);
    expect(hiddenSteps(def, { selected: 'steps[2]' }).has('steps[1]')).toBe(true);
    // A step whose settings let it run is never hidden.
    expect(hiddenSteps({ ...def, settings: { extra: true } }).size).toBe(0);
  });

  it('adds next to a hidden step at its index in the definition, in every kind of list', () => {
    const def = withOff();
    const out = check(def, hiddenSteps(def));
    const slotOf = (source: string, target: string) => out.edges.find((e) => e.id === `${source}->${target}`)?.data?.slot;
    // After a, before the hidden b and c: right after a.
    expect(slotOf('step:steps[0]', 'step:steps[3]')).toEqual({ list: 'steps', index: 1 });
    expect(slotOf('step:steps[4]', 'step:steps[4].branch.cases[0].steps[1]')).toEqual({ list: 'steps[4].branch.cases[0].steps', index: 0 });
    expect(slotOf('step:steps[4].branch.cases[0].steps[1]', 'join:steps[4]')).toEqual({ list: 'steps[4].branch.cases[0].steps', index: 2 });
    expect(slotOf('step:steps[5].parallel.lanes[0].steps[0]', 'join:steps[5]')).toEqual({ list: 'steps[5].parallel.lanes[0].steps', index: 1 });
    expect(slotOf('step:steps[6]', 'step:steps[6].repeat.steps[1]')).toEqual({ list: 'steps[6].repeat.steps', index: 0 });
    expect(slotOf('step:steps[6].repeat.steps[1]', 'join:steps[6]')).toEqual({ list: 'steps[6].repeat.steps', index: 2 });
    // The flow ends after rep, before the hidden box and z.
    expect(slotOf('join:steps[6]', 'end:steps')).toEqual({ list: 'steps', index: 7 });
    // A list whose steps are all hidden shows its placeholder, which adds at the start.
    expect(out.nodes.find((n) => n.id === 'slot:steps[4].branch.else')?.data.slot).toEqual({ list: 'steps[4].branch.else', index: 0 });
  });

  it('shows a placeholder for a flow whose steps are all hidden', () => {
    const def: WorkflowDefinition = { name: 'All off', settings: { extra: false }, triggers: [{ event: 'manual.started' }], steps: [{ id: 'only', uses: 'agent', ...off }] };
    const out = check(def, hiddenSteps(def));
    expect(out.nodes.find((n) => n.id === 'slot:steps')?.data.slot).toEqual({ list: 'steps', index: 0 });
    expect(out.edges.find((e) => e.target === 'end:steps')?.data?.slot).toEqual({ list: 'steps', index: 0 });
  });

  it('finds the next drawn neighbour past hidden ones', () => {
    const hidden = hiddenSteps(withOff());
    expect(visibleNeighbour('steps', 9, 3, -1, hidden)).toBe(0);
    expect(visibleNeighbour('steps', 9, 0, 1, hidden)).toBe(3);
    expect(visibleNeighbour('steps', 9, 0, -1, hidden)).toBeUndefined();
    expect(visibleNeighbour('steps', 9, 6, 1, hidden)).toBeUndefined();
  });
});
