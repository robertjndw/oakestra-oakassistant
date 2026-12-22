import { describe, expect, it } from 'vitest';

import type { WorkflowDefinition } from '../api/types';
import { changeSummary, changesOf, removedSummary } from './changes';

const draft = (): WorkflowDefinition => ({
  name: 'Bugs',
  triggers: [{ id: 'hook', event: 'webhook.received' }],
  steps: [
    { id: 'look', uses: 'agent.run', with: { prompt: 'Look' } },
    { id: 'tell', uses: 'notify.send', with: { text: 'Hi' } },
  ],
});

const marks = (proposal: WorkflowDefinition, base = draft()) => Object.fromEntries(changesOf(base, proposal).marks);

describe('changesOf', () => {
  it.each<[string, (d: WorkflowDefinition) => WorkflowDefinition, Record<string, string>]>([
    ['nothing for an equal definition', (d) => d, {}],
    ['nothing for a step that only moved', (d) => ({ ...d, steps: [d.steps[1]!, d.steps[0]!] }), {}],
    ['a new step as added', (d) => ({ ...d, steps: [...d.steps, { id: 'more', uses: 'agent.run' }] }), { 'steps[2]': 'added' }],
    ['a step whose own fields differ as changed', (d) => ({ ...d, steps: [d.steps[0]!, { id: 'tell', uses: 'notify.send', with: { text: 'Bye' } }] }), { 'steps[1]': 'changed' }],
    ['a step that moved and changed at its new place', (d) => ({ ...d, steps: [{ ...d.steps[1]!, with: { text: 'Bye' } }, d.steps[0]!] }), { 'steps[0]': 'changed' }],
    ['a step without an id by its place', (d) => ({ ...d, steps: [...d.steps, { uses: 'agent.run' }] }), { 'steps[2]': 'added' }],
    ['a changed trigger at an existing place', (d) => ({ ...d, triggers: [{ id: 'hook', event: 'schedule.due' }] }), { 'triggers[0]': 'changed' }],
    ['a trigger beyond the draft\'s as added', (d) => ({ ...d, triggers: [...d.triggers, { event: 'manual.started' }] }), { 'triggers[1]': 'added' }],
    ['a trigger put in front, leaving the moved one untouched', (d) => ({ ...d, triggers: [{ event: 'manual.started' }, d.triggers[0]!] }), { 'triggers[0]': 'changed' }],
    ['a new condition as added', (d) => ({ ...d, if: { field: 'item.draft', is: false } }), { if: 'added' }],
  ])('marks %s', (_, change, want) => {
    expect(marks(change(draft()))).toEqual(want);
  });

  it('marks a changed child in a repeat and not the repeat around it', () => {
    const base: WorkflowDefinition = { ...draft(), steps: [{ id: 'loop', repeat: { max: 2, steps: [{ id: 'inner', uses: 'agent.run', with: { prompt: 'A' } }] } }] };
    const next: WorkflowDefinition = { ...base, steps: [{ id: 'loop', repeat: { max: 2, steps: [{ id: 'inner', uses: 'agent.run', with: { prompt: 'B' } }] } }] };
    expect(marks(next, base)).toEqual({ 'steps[0].repeat.steps[0]': 'changed' });
    const more: WorkflowDefinition = { ...base, steps: [{ id: 'loop', repeat: { max: 3, steps: base.steps[0]!.repeat!.steps } }] };
    expect(marks(more, base)).toEqual({ 'steps[0]': 'changed' });
  });

  it('marks a changed condition, and lists what was removed by name', () => {
    const base: WorkflowDefinition = { ...draft(), if: { field: 'item.draft', is: false }, triggers: [...draft().triggers, { event: 'manual.started' }] };
    const next: WorkflowDefinition = { ...draft(), if: { field: 'item.draft', is: true }, steps: [draft().steps[0]!] };
    const changes = changesOf(base, next);
    expect(Object.fromEntries(changes.marks)).toEqual({ if: 'changed' });
    expect(changes.removed).toEqual([
      { kind: 'step', name: 'tell' },
      { kind: 'trigger', name: 'manual.started' },
    ]);
    expect(changeSummary(changes)).toBe('1 changed, 2 removed');
    expect(removedSummary(changes)).toBe('1 step removed: tell; 1 trigger removed: manual.started');
    expect(removedSummary(changesOf({ ...draft(), if: { field: 'x', is: 1 } }, draft()))).toBe('the condition removed');
  });

  it('says so when nothing changed', () => {
    expect(changeSummary(changesOf(draft(), draft()))).toBe('No changes');
    expect(removedSummary(changesOf(draft(), draft()))).toBe('');
  });
});
