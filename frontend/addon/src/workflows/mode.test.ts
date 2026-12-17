import { describe, expect, it } from 'vitest';

import { templateDefinition } from '../../test/fixtures';
import type { WorkflowDefinition } from '../api/types';
import { modeOf } from './mode';

const set = (def: WorkflowDefinition, name: string, value: unknown): WorkflowDefinition => {
  const out = structuredClone(def);
  (out.settings as Record<string, { value: unknown }>)[name]!.value = value;
  return out;
};

describe('modeOf', () => {
  it('says each template only comments as it comes', () => {
    for (const id of ['review', 'triage', 'enrichment', 'fix-issue']) expect(modeOf(templateDefinition(id))).toMatchObject({ changes: false });
    expect(modeOf(templateDefinition('review'))?.text).toBe('Only comments.');
    expect(modeOf(templateDefinition('fix-issue'))?.text).toBe('Only comments: posts a plan and stops.');
  });

  it('says what the switch of each template turns on', () => {
    expect(modeOf(set(templateDefinition('review'), 'request_changes', true))).toMatchObject({ changes: true, text: 'Can request changes on a pull request.' });
    expect(modeOf(set(templateDefinition('triage'), 'apply_changes', true))?.text).toBe('Changes things: sets the issue type, labels and assignee.');
    expect(modeOf(set(templateDefinition('enrichment'), 'apply_changes', true))?.text).toBe('Changes things: adds a label with its verdict.');
    expect(modeOf(set(templateDefinition('fix-issue'), 'after_plan', 'ask'))?.text).toBe('Changes things: opens a pull request once a person approves the plan.');
    expect(modeOf(set(templateDefinition('fix-issue'), 'after_plan', 'build'))?.text).toBe('Changes things: opens a pull request without asking.');
  });

  it('says nothing when the switch is missing, of another type or of an unknown value', () => {
    const noSwitch = templateDefinition('review');
    delete (noSwitch.settings as Record<string, unknown>).request_changes;
    expect(modeOf(noSwitch)).toBeUndefined();
    expect(modeOf(set(templateDefinition('review'), 'request_changes', 'yes'))).toBeUndefined();
    expect(modeOf(set(templateDefinition('fix-issue'), 'after_plan', 'later'))).toBeUndefined();
  });

  it('says nothing about a workflow with a step the template does not have, or of its own', () => {
    const extra = templateDefinition('review');
    extra.steps.push({ id: 'label', uses: 'forge.add_labels' });
    expect(modeOf(extra)).toBeUndefined();
    expect(modeOf({ name: 'x', repositories: [], triggers: [], steps: [{ id: 'a', uses: 'agent' }], settings: { request_changes: false } })).toBeUndefined();
  });
});
