import { describe, expect, it } from 'vitest';

import type { WorkflowDefinition, WorkflowStep } from '../api/types';
import { type FlowNode, layoutDefinition, SIZE } from './layout';
import { lookMemory, startViewport, viewWith } from './viewport';

const agent = (id: string): WorkflowStep => ({ id, uses: 'agent.run' });
const flow = (steps: WorkflowStep[]): WorkflowDefinition => ({ name: 'F', triggers: [{ event: 'webhook.received' }], steps });
const block = (width: number, height: number): FlowNode[] => [{ id: 'n', type: 'step', position: { x: -width / 2, y: 0 }, width, height, data: { kind: 'step', path: 'steps[0]' } }];

describe('startViewport', () => {
  it('shows all of a flow that is readable whole, centred', () => {
    const v = startViewport({ width: 800, height: 600 }, block(264, 560));
    expect(v.zoom).toBeCloseTo(536 / 560);
    expect(v.x).toBe(400);
    expect(v.y).toBeCloseTo(32);
  });

  it('starts a long flow at its top at full size, since shrinking would not show its end', () => {
    expect(startViewport({ width: 740, height: 560 }, block(312, 3000))).toEqual({ zoom: 1, x: 370, y: 32 });
    // The canvas beside the details on a small window.
    expect(startViewport({ width: 400, height: 520 }, block(312, 3000)).zoom).toBe(1);
  });

  it('shrinks for width only, and not below what can be read', () => {
    expect(startViewport({ width: 560, height: 520 }, block(568, 3000)).zoom).toBeCloseTo(496 / 568);
    expect(startViewport({ width: 400, height: 520 }, block(568, 3000)).zoom).toBe(0.75);
  });
});

describe('viewWith', () => {
  const box = { width: 700, height: 500 };
  const layout = layoutDefinition(flow([agent('a'), { id: 'b', branch: { cases: [{ name: 'yes', if: { field: 'x', is: 1 }, steps: [agent('c')] }], else: [] } }, agent('d')]));
  const at = (key: string) => layout.nodes.find((n) => n.data.path === key)!;
  const shown = (v: { x: number; y: number; zoom: number }, n: FlowNode) => ({ left: n.position.x * v.zoom + v.x, top: n.position.y * v.zoom + v.y, bottom: (n.position.y + n.height!) * v.zoom + v.y });

  it('leaves the view alone when the node shows, or is not there', () => {
    const v = { x: 350, y: 32, zoom: 1 };
    expect(viewWith(v, box, layout, 'steps[0]')).toBeUndefined();
    expect(viewWith(v, box, layout, 'steps[9]')).toBeUndefined();
  });

  it('pans by the least amount and keeps the zoom', () => {
    const v = viewWith({ x: 350, y: 32, zoom: 0.8 }, box, layout, 'steps[2]')!;
    expect(v).toMatchObject({ x: 350, zoom: 0.8 });
    expect(shown(v, at('steps[2]')).bottom).toBeCloseTo(476);
  });

  it('brings the arms of a branch along, empty ones too', () => {
    const v = viewWith({ x: 350, y: 32, zoom: 1 }, box, layout, 'steps[1]', { whole: true })!;
    const join = layout.nodes.find((n) => n.id === 'join:steps[1]')!;
    expect(shown(v, join).bottom).toBeCloseTo(476);
    expect(shown(v, at('steps[1]')).top).toBeGreaterThanOrEqual(24);
  });

  it('keeps the node out from under what floats over the canvas', () => {
    const cover = { left: 300, right: 685, top: 15, bottom: 270 };
    const v = viewWith({ x: 350, y: 0, zoom: 1 }, box, layout, 'steps[0]', { cover })!;
    expect(shown(v, at('steps[0]')).top).toBeGreaterThan(270);
  });
});

it('lays out around x = 0, so a wider flow does not move the steps it had', () => {
  const xOf = (steps: WorkflowStep[]) => layoutDefinition(flow(steps)).nodes.find((n) => n.data.path === 'steps[0]')!.position.x;
  const wide: WorkflowStep = { id: 'p', parallel: { lanes: [{ name: 'x', steps: [agent('l')] }, { name: 'y', steps: [agent('m')] }, { name: 'z', steps: [agent('n')] }] } };
  expect(xOf([agent('a')])).toBe(-SIZE.step.width / 2);
  expect(xOf([agent('a'), wide])).toBe(-SIZE.step.width / 2);
});

it('carries the view over to the version a save made, and drops it for any other', () => {
  const memory = lookMemory();
  memory.open(1);
  memory.write({ selected: 'steps[0]' });
  memory.carryTo(2);
  memory.open(2);
  expect(memory.read().selected).toBe('steps[0]');
  memory.open(3);
  expect(memory.read()).toEqual({});
});
