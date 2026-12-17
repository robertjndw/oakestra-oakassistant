import { describe, expect, it } from 'vitest';

import { workflowTemplates } from '../../test/fixtures';
import { draftOf, listensToRepositories, startsWithoutItem, uniqueName } from './templates';

const all = workflowTemplates().filter((t) => !startsWithoutItem(t.definition));
const pick = (id: string) => all.find((t) => t.id === id)!;

describe('uniqueName', () => {
  it('keeps a free name and numbers a taken one', () => {
    expect(uniqueName('Issue triage', [])).toBe('Issue triage');
    expect(uniqueName('Issue triage', ['Issue triage'])).toBe('Issue triage (2)');
    expect(uniqueName('Issue triage', ['Issue triage', 'Issue triage (2)'])).toBe('Issue triage (3)');
    expect(uniqueName('Issue triage', ['issue triage'])).toBe('Issue triage (2)');
  });
});

describe('the templates', () => {
  it('are the ones the server has, and only those with shared values have settings', () => {
    expect(all.map((t) => t.id)).toEqual(['review', 'triage', 'enrichment', 'plan-fix', 'fix-issue', 'fix-now']);
    const names = (id: string) => Object.keys(pick(id).definition.settings ?? {});
    expect(names('triage')).toEqual([]);
    expect(names('enrichment')).toEqual([]);
    expect(names('review')).toEqual(['request_changes']);
    expect(names('plan-fix')).toEqual(['approvers']);
    expect(names('fix-now')).toEqual(expect.arrayContaining(['approvers', 'max_changed_files', 'protected_paths']));
  });

  it('hold no condition on a setting', () => {
    for (const t of all) expect(JSON.stringify(t.definition)).not.toMatch(/"field":\s*"settings\./);
  });
});

describe('draftOf', () => {
  it('copies the template under a free name and leaves the template untouched', () => {
    const triage = pick('triage');
    const before = JSON.stringify(triage);
    const draft = draftOf([triage], ['Issue triage'], 'triage');
    expect(draft?.name).toBe('Issue triage (2)');
    expect(JSON.stringify(triage)).toBe(before);
  });

  it('starts a blank one with no trigger and no steps, and knows no template it was not given', () => {
    expect(draftOf(all, ['New workflow'], 'blank')).toEqual({ name: 'New workflow (2)', description: '', triggers: [], steps: [] });
    expect(draftOf(all, [], 'nope')).toBeUndefined();
  });
});

describe('listensToRepositories', () => {
  it('is true only with a Repository trigger', () => {
    expect(listensToRepositories({ name: 'x', triggers: [{ repository: { repositories: [], events: [] } }], steps: [] })).toBe(true);
    expect(listensToRepositories({ name: 'x', triggers: [{ id: 'hook', event: 'webhook.received' }], steps: [] })).toBe(false);
  });
});

describe('startsWithoutItem', () => {
  it('tells the three templates that start from outside the forge', () => {
    const itemless = workflowTemplates().filter((t) => startsWithoutItem(t.definition)).map((t) => t.id);
    expect(itemless).toEqual(['alert-to-issue', 'weekly-docs', 'question-to-chat']);
  });
});
