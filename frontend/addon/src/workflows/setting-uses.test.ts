import { describe, expect, it } from 'vitest';

import { templateDefinition } from '../../test/fixtures';
import { settingHome, settingUses } from './setting-uses';

describe('where a setting is used', () => {
  it('finds triggers, the condition and steps, each step on its own', () => {
    expect(settingUses(templateDefinition('review'), 'auto_review')).toEqual(expect.arrayContaining(['triggers[0]', 'if']));
    expect(settingUses(templateDefinition('enrichment'), 'bug_label')).toContain('if');
    // after_plan is read inside repeats: the container itself is no use of it unless its own keys name it.
    for (const path of settingUses(templateDefinition('fix-issue'), 'after_plan')) expect(path).not.toBe('steps');
  });

  it('gives a setting a home only when one step takes it as an input and nothing else reads it', () => {
    const triage = templateDefinition('triage');
    expect(settingHome(triage, 'max_labels')).toBe('steps[0]');
    expect(settingHome(triage, 'apply_changes')).toBeUndefined();
    expect(settingHome(triage, 'nope')).toBeUndefined();
  });
});
