import { describe, expect, it } from 'vitest';

import { catalogFixture, sample } from '../../test/designer';
import { fieldProblem, mapProblems, placeProblem, unclaimed, whereText } from './problems';

describe('placeProblem', () => {
  const def = sample();
  it('puts a problem on the node of its longest prefix, with the rest as the field', () => {
    expect(placeProblem(def, { path: 'steps[0].with.prompt', message: 'm' })).toEqual({ key: 'steps[0]', field: 'with.prompt', message: 'm' });
    expect(placeProblem(def, { path: 'steps[1].branch.cases[0].steps[1].with.text', message: 'm' })).toMatchObject({ key: 'steps[1].branch.cases[0].steps[1]', field: 'with.text' });
    expect(placeProblem(def, { path: 'steps[1].branch.cases[0].if.field', message: 'm' })).toMatchObject({ key: 'steps[1]', field: 'branch.cases[0].if.field' });
    expect(placeProblem(def, { path: 'steps[3].repeat.until', message: 'm' })).toMatchObject({ key: 'steps[3]', field: 'repeat.until' });
    expect(placeProblem(def, { path: 'finally[0].with.body', message: 'm' })).toMatchObject({ key: 'finally[0]', field: 'with.body' });
    expect(placeProblem(def, { path: 'steps[2]', message: 'm' })).toMatchObject({ key: 'steps[2]', field: '' });
  });

  it('puts triggers and the condition on their nodes, and the rest on the workflow', () => {
    expect(placeProblem(def, { path: 'triggers[0].with.cron', message: 'm' })).toMatchObject({ key: 'triggers[0]', field: 'with.cron' });
    expect(placeProblem(def, { path: 'if.field', message: 'm' })).toMatchObject({ key: 'if', field: 'field' });
    expect(placeProblem(def, { path: 'name', message: 'm' })).toMatchObject({ key: '', field: 'name' });
    expect(placeProblem(def, { path: 'steps[9].with.x', message: 'm' }).key).toBe('');
    expect(placeProblem(def, { path: '', message: 'm' }).key).toBe('');
  });

  it('places a problem under a key that is no identifier on its step and its input', () => {
    const placed = placeProblem(def, { path: 'steps[0].with.query.per-page', message: 'm' });
    expect(placed).toEqual({ key: 'steps[0]', field: 'with.query.per-page', message: 'm' });
    expect(fieldProblem([placed], 'with.query')).toBe('m');
    expect(whereText(def, catalogFixture(), placed)).toBe('Agent look, Query');
    expect(placeProblem(def, { path: 'steps[0].with.label_instructions.good first issue', message: 'm' })).toMatchObject({ key: 'steps[0]', field: 'with.label_instructions.good first issue' });
    expect(placeProblem(def, { path: 'steps[9].with.query.per-page', message: 'm' })).toMatchObject({ key: '' });
  });

  it('puts what is inside a Repository trigger on its node, with the event as the field', () => {
    const repo = { ...def, triggers: [{ repository: { repositories: ['gh:o/a'], events: [{ event: 'issue.opened' }, { command: 'fix' }, { event: 'pull.opened', from: ['x'] }] } }] };
    expect(placeProblem(repo, { path: 'triggers[0].repository.events[2].from', message: 'm' })).toEqual({ key: 'triggers[0]', field: 'repository.events[2].from', message: 'm' });
    expect(placeProblem(repo, { path: 'triggers[0].repository.repositories[0]', message: 'm' })).toMatchObject({ key: 'triggers[0]', field: 'repository.repositories[0]' });
    expect(fieldProblem(mapProblems(repo, [{ path: 'triggers[0].repository.repositories[0]', message: 'gone' }]).byNode.get('triggers[0]'), 'repository.repositories')).toBe('gone');
  });

  it('groups by node and finds the sentence for a field or what lies below it', () => {
    const map = mapProblems(def, [
      { path: 'steps[0].with.prompt', message: 'a' },
      { path: 'steps[0].with.output.urgent', message: 'b' },
      { path: 'name', message: 'c' },
    ]);
    expect(map.general.map((p) => p.message)).toEqual(['c']);
    const placed = map.byNode.get('steps[0]');
    expect(fieldProblem(placed, 'with.prompt')).toBe('a');
    expect(fieldProblem(placed, 'with.output')).toBe('b');
    expect(fieldProblem(placed, 'with.text')).toBeUndefined();
    expect(unclaimed(placed, ['with.prompt']).map((p) => p.message)).toEqual(['b']);
  });
});
