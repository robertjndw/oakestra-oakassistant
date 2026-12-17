import { describe, expect, it } from 'vitest';

import { runStep } from '../../test/fixtures';
import { armLabel, armNotTaken, buildTimeline, failedInside, caseNamesOf, foldSwitchedOff, SWITCHED_OFF } from './run-steps';

describe('buildTimeline', () => {
  it('keeps top-level steps in the order of their path, not of arrival', () => {
    const { main, after } = buildTimeline([runStep({ id: 'b', path: 'steps[1]', step_id: 'b' }), runStep({ id: 'a', path: 'steps[0]', step_id: 'a' })]);
    expect(main.map((n) => n.step.step_id)).toEqual(['a', 'b']);
    expect(after).toEqual([]);
  });

  it('puts finally steps apart', () => {
    const { main, after } = buildTimeline([runStep({ path: 'steps[0]' }), runStep({ id: 'f', path: 'finally[0]', step_id: 'f' })]);
    expect(main).toHaveLength(1);
    expect(after.map((n) => n.step.step_id)).toEqual(['f']);
  });

  it('nests the children of a repeat under the round named by the iteration', () => {
    const { main } = buildTimeline([
      runStep({ id: 'r', path: 'steps[0]', kind: 'repeat', step_id: 'loop' }),
      runStep({ id: 'c1', path: 'steps[0].repeat.steps[1]', iteration: '1', step_id: 'second' }),
      runStep({ id: 'c0', path: 'steps[0].repeat.steps[0]', iteration: '0', step_id: 'first' }),
      runStep({ id: 'c2', path: 'steps[0].repeat.steps[0]', iteration: '1', step_id: 'first' }),
    ]);
    const rounds = main[0]?.rounds ?? [];
    expect(rounds.map((r) => r.index)).toEqual([0, 1]);
    expect(rounds[0]?.steps.map((n) => n.step.step_id)).toEqual(['first']);
    expect(rounds[1]?.steps.map((n) => n.step.step_id)).toEqual(['first', 'second']);
  });

  it('nests a repeat inside a round of another repeat by its parent iteration', () => {
    const { main } = buildTimeline([
      runStep({ id: 'outer', path: 'steps[0]', kind: 'repeat', step_id: 'outer' }),
      runStep({ id: 'inner0', path: 'steps[0].repeat.steps[0]', iteration: '0', kind: 'repeat', step_id: 'inner' }),
      runStep({ id: 'inner1', path: 'steps[0].repeat.steps[0]', iteration: '1', kind: 'repeat', step_id: 'inner' }),
      runStep({ id: 'leaf', path: 'steps[0].repeat.steps[0].repeat.steps[0]', iteration: '1.2', step_id: 'leaf' }),
    ]);
    const second = main[0]?.rounds.find((r) => r.index === 1)?.steps[0];
    expect(second?.step.id).toBe('inner1');
    expect(second?.rounds[0]?.index).toBe(2);
    expect(second?.rounds[0]?.steps[0]?.step.step_id).toBe('leaf');
    // The inner repeat of round 0 has no children of its own.
    expect(main[0]?.rounds.find((r) => r.index === 0)?.steps[0]?.rounds).toEqual([]);
  });

  it('still shows a child whose repeat row is missing', () => {
    const { main } = buildTimeline([runStep({ path: 'steps[0].repeat.steps[0]', iteration: '0', step_id: 'lost' })]);
    expect(main.map((n) => n.step.step_id)).toEqual(['lost']);
  });
});

describe('buildTimeline in branches and parallel lanes', () => {
  it('nests the rows of cases, the else arm and lanes under their container, in arm order', () => {
    const { main } = buildTimeline([
      runStep({ id: 'b', path: 'steps[0]', kind: 'branch', step_id: 'fork', outcome: 'else' }),
      runStep({ id: 'e', path: 'steps[0].branch.else[0]', step_id: 'other' }),
      runStep({ id: 'c1', path: 'steps[0].branch.cases[1].steps[0]', step_id: 'second' }),
      runStep({ id: 'c0b', path: 'steps[0].branch.cases[0].steps[1]', step_id: 'first_b' }),
      runStep({ id: 'c0a', path: 'steps[0].branch.cases[0].steps[0]', step_id: 'first_a' }),
      runStep({ id: 'p', path: 'steps[1]', kind: 'parallel', step_id: 'both' }),
      runStep({ id: 'l1', path: 'steps[1].parallel.lanes[1].steps[0]', step_id: 'right' }),
      runStep({ id: 'l0', path: 'steps[1].parallel.lanes[0].steps[0]', step_id: 'left' }),
    ]);
    expect(main.map((n) => n.step.step_id)).toEqual(['fork', 'both']);
    const arms = main[0]!.arms;
    expect(arms.map((a) => `${a.kind}${a.index}`)).toEqual(['case0', 'case1', 'else0']);
    expect(arms[0]!.steps.map((n) => n.step.step_id)).toEqual(['first_a', 'first_b']);
    expect(main[1]!.arms.map((a) => a.steps[0]!.step.step_id)).toEqual(['left', 'right']);
  });

  it('keeps the round of a repeat that holds a branch, and a repeat inside a lane', () => {
    const { main } = buildTimeline([
      runStep({ id: 'r', path: 'steps[0]', kind: 'repeat', step_id: 'loop' }),
      runStep({ id: 'b0', path: 'steps[0].repeat.steps[0]', iteration: '0', kind: 'branch', step_id: 'fork' }),
      runStep({ id: 'b1', path: 'steps[0].repeat.steps[0]', iteration: '1', kind: 'branch', step_id: 'fork' }),
      runStep({ id: 'x0', path: 'steps[0].repeat.steps[0].branch.else[0]', iteration: '0', step_id: 'x0' }),
      runStep({ id: 'x1', path: 'steps[0].repeat.steps[0].branch.else[0]', iteration: '1', step_id: 'x1' }),
    ]);
    const rounds = main[0]!.rounds;
    expect(rounds.map((r) => r.steps[0]!.arms[0]!.steps[0]!.step.step_id)).toEqual(['x0', 'x1']);
  });

  it('still shows a child whose container row is missing', () => {
    const { main } = buildTimeline([runStep({ path: 'steps[0].parallel.lanes[0].steps[0]', step_id: 'lost' })]);
    expect(main.map((n) => n.step.step_id)).toEqual(['lost']);
  });
});

describe('foldSwitchedOff', () => {
  const off = (n: number) => runStep({ id: `off${n}`, path: `steps[${n}]`, step_id: `off${n}`, state: 'skipped', error: SWITCHED_OFF });
  const nodes = (steps: ReturnType<typeof runStep>[]) => buildTimeline(steps).main;

  it('folds a run of steps that settings switched off into one entry', () => {
    const folded = foldSwitchedOff(nodes([runStep({ path: 'steps[0]' }), off(1), off(2), off(3), runStep({ id: 'z', path: 'steps[4]', step_id: 'z' })]));
    expect(folded).toHaveLength(3);
    expect('switchedOff' in (folded[1] ?? {}) && folded[1]).toMatchObject({ switchedOff: [{}, {}, {}] });
  });

  it('keeps a single switched-off step as a step, and a step skipped for its condition', () => {
    const folded = foldSwitchedOff(nodes([off(0), runStep({ id: 'c1', path: 'steps[1]', state: 'skipped', error: 'Its condition did not hold.' }), runStep({ id: 'c2', path: 'steps[2]', state: 'skipped', error: 'Its condition did not hold.' })]));
    expect(folded.every((e) => 'step' in e)).toBe(true);
    expect(folded).toHaveLength(3);
  });

  it('starts a new fold after a step that ran', () => {
    const folded = foldSwitchedOff(nodes([off(0), off(1), runStep({ id: 'z', path: 'steps[2]' }), off(3), off(4)]));
    expect(folded.map((e) => ('switchedOff' in e ? e.switchedOff.length : 1))).toEqual([2, 1, 2]);
  });
});

describe('branch case names', () => {
  const names = caseNamesOf({
    name: 'W',
    repositories: [],
    triggers: [],
    steps: [{ id: 'a', uses: 'agent' }, { id: 'route', branch: { cases: [{ name: 'urgent', steps: [] }, { name: 'later', steps: [] }], else: [] } }],
  });

  it('reads them from the pinned version by the branch path', () => {
    expect(names).toEqual({ 'steps[1]': ['urgent', 'later'] });
  });

  it('shows a case by its name, and falls back to its number only when the name is unknown', () => {
    expect(armLabel({ kind: 'case', index: 1 }, 'steps[1]', names)).toBe('later');
    expect(armLabel({ kind: 'case', index: 1 }, 'steps[1]', {})).toBe('Case 2');
    expect(armLabel({ kind: 'case', index: 0 })).toBe('Case 1');
    expect(armLabel({ kind: 'else', index: 0 }, 'steps[1]', names)).toBe('Else');
    expect(armLabel({ kind: 'lane', index: 2 }, 'steps[1]', names)).toBe('Lane 3');
  });
});

describe('a branch with a failing step in an arm', () => {
  const { main } = buildTimeline([
    runStep({ id: 'b', path: 'steps[0]', kind: 'branch', step_id: 'route', state: 'cancelled' }),
    runStep({ id: 'a', path: 'steps[0].branch.cases[0].steps[0]', step_id: 'page', state: 'failed' }),
    runStep({ id: 'c', path: 'steps[0].branch.cases[1].steps[0]', step_id: 'log', state: 'skipped' }),
    runStep({ id: 'e', path: 'steps[0].branch.else[0]', step_id: 'other', state: 'skipped' }),
  ]);

  it('names the failed step behind a cancelled container', () => {
    expect(failedInside(main[0]!)?.step_id).toBe('page');
  });

  it('marks the arms that were not taken, and only those', () => {
    const arms = main[0]!.arms;
    expect(arms.map((a) => armNotTaken(a))).toEqual([false, true, true]);
  });
});
