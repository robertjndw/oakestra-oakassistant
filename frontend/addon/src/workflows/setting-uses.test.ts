import { describe, expect, it } from 'vitest';

import { templateDefinition } from '../../test/fixtures';
import { settingHome, settingUses } from './setting-uses';

describe('where a setting is used', () => {
  it('finds the steps that read it, each step on its own, and no trigger or condition', () => {
    const uses = settingUses(templateDefinition('fix-now'), 'max_changed_files');
    expect(uses).toEqual(expect.arrayContaining(['steps[0].repeat.steps[0]', 'steps[2]', 'steps[5]']));
    // A container is no use of a setting its steps read.
    expect(uses).not.toContain('steps[0]');
    expect(settingUses(templateDefinition('fix-issue'), 'plan_expiry_days')).toEqual(expect.arrayContaining(['steps[0].repeat.steps[4]', 'finally[0]']));
    expect(settingUses(templateDefinition('review'), 'request_changes')).toEqual(['steps[0]', 'steps[1]']);
  });

  it('finds a setting read by a trigger or the workflow condition', () => {
    const def = { name: 'x', triggers: [{ id: 't', event: 'webhook.received', with: { secret_name: '{{ settings.s }}' } }], if: { field: 'event.name', is: '{{ settings.s }}' }, steps: [], settings: { s: 'a' } };
    expect(settingUses(def, 's')).toEqual(['triggers[0]', 'if']);
  });

  it('gives a setting a home only when one step takes it as an input and nothing else reads it', () => {
    const def = { name: 'x', triggers: [], steps: [{ id: 'a', uses: 'triage', with: { max_labels: '{{ settings.max_labels }}' } }, { id: 'b', uses: 'agent' }], settings: { max_labels: 3 } };
    expect(settingHome(def, 'max_labels')).toBe('steps[0]');
    expect(settingHome(templateDefinition('fix-now'), 'max_changed_files')).toBeUndefined();
    expect(settingHome(def, 'nope')).toBeUndefined();
  });
});
