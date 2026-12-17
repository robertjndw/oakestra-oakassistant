import { describe, expect, it } from 'vitest';

import { workflowTemplates } from '../../test/fixtures';
import { settingValue } from './settings';
import { linkEnrichment, planTemplates, startsWithoutItem, uniqueName } from './templates';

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

describe('planTemplates', () => {
  it('sets the repositories and leaves the template untouched', () => {
    const triage = pick('triage');
    const before = JSON.stringify(triage);
    const [plan] = planTemplates([triage], [], ['gh:oak/app']);
    expect(plan?.definition.repositories).toEqual(['gh:oak/app']);
    expect(JSON.stringify(triage)).toBe(before);
  });

  it('gives names that are free, counting the batch itself', () => {
    const plans = planTemplates([pick('triage'), { ...pick('triage'), id: 'again' }], ['Issue triage'], ['gh:oak/app']);
    expect(plans.map((p) => p.name)).toEqual(['Issue triage (2)', 'Issue triage (3)']);
  });

  it('plans all four with their own settings', () => {
    const plans = planTemplates(all, [], ['gh:oak/app']);
    expect(plans.map((p) => p.name)).toEqual(['Pull request review', 'Issue triage', 'Bug enrichment', 'Fix issue']);
    expect(plans.map((p) => p.definition.settings)).toEqual(all.map((t) => t.definition.settings));
    expect(enrichmentOf(plans[1]!.definition)).toBe('Bug enrichment');
  });

  it('points the triage at the name its enrichment workflow was given', () => {
    const plans = planTemplates([pick('enrichment'), pick('triage')], ['Bug enrichment'], ['gh:oak/app']);
    expect(plans[0]?.name).toBe('Bug enrichment (2)');
    expect(enrichmentOf(plans[1]!.definition)).toBe('Bug enrichment (2)');
  });

  it('keeps the enrichment workflow that is there already, and starts none when there is none', () => {
    expect(enrichmentOf(planTemplates([pick('triage')], ['bug enrichment'], [])[0]!.definition)).toBe('Bug enrichment');
    expect(enrichmentOf(planTemplates([pick('triage')], ['Pull request review'], [])[0]!.definition)).toBe('');
    expect(enrichmentOf(planTemplates([pick('triage')], [], [])[0]!.definition)).toBe('');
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
    const def = { name: 'x', repositories: [], triggers: [], steps: [], settings: { enrichment_workflow: 'Bug enrichment' } };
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
