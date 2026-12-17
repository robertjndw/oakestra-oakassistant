import { describe, expect, it } from 'vitest';

import { workflowTemplates } from '../../test/fixtures';
import { settingValue } from './settings';
import { draftOf, linkEnrichment, listensToRepositories, startsWithoutItem, uniqueName } from './templates';

const all = workflowTemplates().filter((t) => !startsWithoutItem(t.definition));
const pick = (id: string) => all.find((t) => t.id === id)!;
const enrichmentOf = (definition: Parameters<typeof settingValue>[0]) => settingValue(definition, 'enrichment_workflow');

describe('uniqueName', () => {
  it('keeps a free name and numbers a taken one', () => {
    expect(uniqueName('Issue triage', [])).toBe('Issue triage');
    expect(uniqueName('Issue triage', ['Issue triage'])).toBe('Issue triage (2)');
    expect(uniqueName('Issue triage', ['Issue triage', 'Issue triage (2)'])).toBe('Issue triage (3)');
    expect(uniqueName('Issue triage', ['issue triage'])).toBe('Issue triage (2)');
  });
});

describe('the templates', () => {
  it('are four, each with settings that only comment', () => {
    expect(all.map((t) => t.id)).toEqual(['review', 'triage', 'enrichment', 'fix-issue']);
    for (const t of all) expect(Object.keys(t.definition.settings ?? {}).length).toBeGreaterThan(0);
  });
});

describe('draftOf', () => {
  it('copies the template under a free name and leaves the template untouched', () => {
    const triage = pick('triage');
    const before = JSON.stringify(triage);
    const draft = draftOf([triage], ['Issue triage'], 'triage');
    expect(draft?.name).toBe('Issue triage (2)');
    expect(draft?.settings).toEqual(triage.definition.settings === undefined ? undefined : expect.any(Object));
    expect(JSON.stringify(triage)).toBe(before);
  });

  it('keeps the enrichment workflow that is there already, and starts none when there is none', () => {
    expect(enrichmentOf(draftOf(all, ['bug enrichment'], 'triage')!)).toBe('Bug enrichment');
    expect(enrichmentOf(draftOf(all, ['Pull request review'], 'triage')!)).toBe('');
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

describe('linkEnrichment', () => {
  it('leaves a setting that is empty or another one alone, and a definition without it', () => {
    const triage = structuredClone(pick('triage').definition);
    (triage.settings as Record<string, { value: unknown }>).enrichment_workflow!.value = '';
    linkEnrichment(triage, new Map([['Bug enrichment', 'Other']]), []);
    expect(enrichmentOf(triage)).toBe('');
    expect(() => linkEnrichment(structuredClone(pick('review').definition), new Map(), [])).not.toThrow();
  });

  it('writes a short form as its value', () => {
    const def = { name: 'x', triggers: [], steps: [], settings: { enrichment_workflow: 'Bug enrichment' } };
    linkEnrichment(def, new Map([['Bug enrichment', 'Bug enrichment (2)']]), []);
    expect(def.settings.enrichment_workflow).toBe('Bug enrichment (2)');
  });
});

describe('startsWithoutItem', () => {
  it('tells the three templates that start from outside the forge', () => {
    const itemless = workflowTemplates().filter((t) => startsWithoutItem(t.definition)).map((t) => t.id);
    expect(itemless).toEqual(['alert-to-issue', 'weekly-docs', 'question-to-chat']);
  });
});
