import { describe, expect, it } from 'vitest';

import { catalogFixture } from '../../test/designer';
import { templateDefinition } from '../../test/fixtures';
import type { WorkflowDefinition, WorkflowStep } from '../api/types';
import { modeOf } from './mode';

const catalog = catalogFixture();
const flow = (steps: WorkflowStep[], over: Partial<WorkflowDefinition> = {}): WorkflowDefinition => ({ name: 'x', triggers: [], steps, ...over });
const text = (def: WorkflowDefinition) => modeOf(def, catalog)?.text;

describe('modeOf', () => {
  it('says the templates that only write comments only comment', () => {
    for (const id of ['review', 'triage', 'enrichment', 'plan-fix']) expect(modeOf(templateDefinition(id), catalog)).toEqual({ changes: false, text: 'Only comments.' });
  });

  it('names what the templates that change things change', () => {
    expect(modeOf(templateDefinition('fix-issue'), catalog)).toMatchObject({ changes: true });
    expect(modeOf(templateDefinition('fix-now'), catalog)).toMatchObject({ changes: true });
    expect(text(templateDefinition('fix-now'))).toBe('Changes things: Open pull request, Push and reply.');
    expect(text(templateDefinition('alert-to-issue'))).toBe('Changes things: Open an issue. Sends outside the forge: Send a message.');
  });

  it('follows the steps the author keeps, adds and deletes, in a workflow of its own', () => {
    const triage = templateDefinition('triage');
    triage.steps.splice(1, 0, { id: 'labels', uses: 'forge.add_labels' }, { id: 'who', uses: 'forge.assign' });
    expect(modeOf(triage, catalog)).toEqual({ changes: true, text: 'Changes things: Add labels, Assign.' });
    triage.steps = triage.steps.filter((s) => s.uses !== 'forge.add_labels' && s.uses !== 'forge.assign');
    expect(text(triage)).toBe('Only comments.');
  });

  it('reads steps inside repeats, cases, else, lanes and finally', () => {
    const labels = { id: 'a', uses: 'forge.add_labels' };
    const post = { id: 'p', uses: 'forge.set_issue_type' };
    const comment = { id: 'c', uses: 'forge.comment' };
    expect(text(flow([comment, { id: 'r', repeat: { max: 2, steps: [labels] } }]))).toBe('Changes things: Add labels.');
    expect(text(flow([{ id: 'b', branch: { cases: [{ name: 'one', if: { field: 'event.name', is: 'x' }, steps: [comment] }], else: [post] } }]))).toBe('Changes things: Set issue type.');
    expect(text(flow([{ id: 'l', parallel: { lanes: [{ name: 'one', steps: [comment] }, { name: 'two', steps: [labels] }] } }]))).toBe('Changes things: Add labels.');
    expect(text(flow([comment], { finally: [{ id: 'f', uses: 'forge.assign' }] }))).toBe('Changes things: Assign.');
  });

  it('names a step type once however often it is used', () => {
    expect(text(flow([{ id: 'a', uses: 'forge.add_labels' }, { id: 'b', uses: 'forge.add_labels' }]))).toBe('Changes things: Add labels.');
  });

  it('counts review.post only when it requests changes, also through a setting', () => {
    const review = templateDefinition('review');
    expect(modeOf(review, catalog)).toEqual({ changes: false, text: 'Only comments.' });
    const set = (value: unknown) => {
      const out = structuredClone(review);
      (out.settings as Record<string, { value: unknown }>).request_changes!.value = value;
      return out;
    };
    expect(modeOf(set(true), catalog)).toEqual({ changes: true, text: 'Changes things: Request changes.' });
    expect(modeOf(set(false), catalog)?.changes).toBe(false);
    const literal = (value: boolean) => flow([{ id: 'p', uses: 'review.post', with: { request_changes: value } }]);
    expect(modeOf(literal(true), catalog)?.changes).toBe(true);
    expect(modeOf(literal(false), catalog)).toEqual({ changes: false, text: 'Only comments.' });
  });

  it('does not call steps that send outside the forge comments', () => {
    const send = { id: 'n', uses: 'notify.send', with: { integration: 'chat' } };
    expect(modeOf(flow([send]), catalog)).toEqual({ changes: false, text: 'Sends outside the forge: Send a message.' });
    expect(text(flow([{ id: 'c', uses: 'forge.comment' }, send]))).toBe('Comments and sends outside the forge: Send a message.');
    expect(text(flow([{ id: 'h', uses: 'http.request' }, { id: 'a', uses: 'forge.assign' }]))).toBe('Changes things: Assign. Sends outside the forge: HTTP request.');
    expect(text(templateDefinition('question-to-chat'))).toMatch(/outside the forge/);
  });

  it('says nothing without the catalog, for a step type it does not have, or when nothing writes', () => {
    expect(modeOf(templateDefinition('review'), undefined)).toBeUndefined();
    expect(text(flow([{ id: 'a', uses: 'forge.add_labels' }, { id: 'x', uses: 'no.such_step' }]))).toBeUndefined();
    expect(text(flow([{ id: 'a', uses: 'agent' }]))).toBeUndefined();
    expect(text(flow([]))).toBeUndefined();
  });
});
