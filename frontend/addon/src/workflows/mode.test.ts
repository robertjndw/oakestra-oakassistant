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
    for (const id of ['review', 'triage', 'enrichment', 'plan-fix']) expect(modeOf(templateDefinition(id), catalog)).toEqual({ changes: false, text: 'Writes comments only.' });
  });

  it('names what the templates that change things change', () => {
    expect(modeOf(templateDefinition('fix-with-approval'), catalog)).toMatchObject({ changes: true });
    expect(modeOf(templateDefinition('fix-now'), catalog)).toMatchObject({ changes: true });
    expect(text(templateDefinition('fix-now'))).toBe('Changes the repository: open pull request, push and reply.');
    expect(text(templateDefinition('alert-to-issue'))).toBe('Changes the repository: open an issue. Sends to services outside the code host: send a message.');
  });

  it('follows the steps the author keeps, adds and deletes, in a workflow of its own', () => {
    const triage = templateDefinition('triage');
    triage.steps.splice(1, 0, { id: 'labels', uses: 'forge.add_labels' }, { id: 'who', uses: 'forge.assign' });
    expect(modeOf(triage, catalog)).toEqual({ changes: true, text: 'Changes the repository: add labels, assign.' });
    triage.steps = triage.steps.filter((s) => s.uses !== 'forge.add_labels' && s.uses !== 'forge.assign');
    expect(text(triage)).toBe('Writes comments only.');
  });

  it('reads steps inside repeats, cases, else, lanes and finally', () => {
    const labels = { id: 'a', uses: 'forge.add_labels' };
    const post = { id: 'p', uses: 'forge.set_issue_type' };
    const comment = { id: 'c', uses: 'forge.comment' };
    expect(text(flow([comment, { id: 'r', repeat: { max: 2, steps: [labels] } }]))).toBe('Changes the repository: add labels.');
    expect(text(flow([{ id: 'b', branch: { cases: [{ name: 'one', if: { field: 'event.name', is: 'x' }, steps: [comment] }], else: [post] } }]))).toBe('Changes the repository: set issue type.');
    expect(text(flow([{ id: 'l', parallel: { lanes: [{ name: 'one', steps: [comment] }, { name: 'two', steps: [labels] }] } }]))).toBe('Changes the repository: add labels.');
    expect(text(flow([comment], { finally: [{ id: 'f', uses: 'forge.assign' }] }))).toBe('Changes the repository: assign.');
  });

  it('names a step type once however often it is used', () => {
    expect(text(flow([{ id: 'a', uses: 'forge.add_labels' }, { id: 'b', uses: 'forge.add_labels' }]))).toBe('Changes the repository: add labels.');
  });

  it('counts review.post only when it requests changes, also through a setting', () => {
    const review = templateDefinition('review');
    expect(modeOf(review, catalog)).toEqual({ changes: false, text: 'Writes comments only.' });
    const set = (value: unknown) => {
      const out = structuredClone(review);
      (out.settings as Record<string, { value: unknown }>).request_changes!.value = value;
      return out;
    };
    expect(modeOf(set(true), catalog)).toEqual({ changes: true, text: 'Changes the repository: request changes.' });
    expect(modeOf(set(false), catalog)?.changes).toBe(false);
    const literal = (value: boolean) => flow([{ id: 'p', uses: 'review.post', with: { request_changes: value } }]);
    expect(modeOf(literal(true), catalog)?.changes).toBe(true);
    expect(modeOf(literal(false), catalog)).toEqual({ changes: false, text: 'Writes comments only.' });
  });

  it('does not call steps that send outside the code host comments', () => {
    const send = { id: 'n', uses: 'notify.send', with: { integration: 'chat' } };
    expect(modeOf(flow([send]), catalog)).toEqual({ changes: false, text: 'Sends to services outside the code host: send a message.' });
    expect(text(flow([{ id: 'c', uses: 'forge.comment' }, send]))).toBe('Writes comments and sends to services outside the code host: send a message.');
    expect(text(flow([{ id: 'h', uses: 'http.request' }, { id: 'a', uses: 'forge.assign' }]))).toBe('Changes the repository: assign. Sends to services outside the code host: HTTP request.');
    expect(text(templateDefinition('question-to-chat'))).toMatch(/outside the code host/);
  });

  it('says nothing without the catalog, for a step type it does not have, or when nothing writes', () => {
    expect(modeOf(templateDefinition('review'), undefined)).toBeUndefined();
    expect(text(flow([{ id: 'a', uses: 'forge.add_labels' }, { id: 'x', uses: 'no.such_step' }]))).toBeUndefined();
    expect(text(flow([{ id: 'a', uses: 'agent.run' }]))).toBeUndefined();
    expect(text(flow([]))).toBeUndefined();
  });
});
