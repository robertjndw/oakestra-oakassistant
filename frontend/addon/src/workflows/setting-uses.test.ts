import { describe, expect, it } from 'vitest';

import { templateDefinition } from '../../test/fixtures';
import { renameSetting, settingHome, settingUses } from './setting-uses';

describe('where a setting is used', () => {
  it('finds the steps that read it, each step on its own, and no trigger or condition', () => {
    const uses = settingUses(templateDefinition('fix-now'), 'max_changed_files');
    expect(uses).toEqual(expect.arrayContaining(['steps[0].repeat.steps[0]', 'steps[2]', 'steps[5]']));
    // A container is no use of a setting its steps read.
    expect(uses).not.toContain('steps[0]');
    expect(settingUses(templateDefinition('fix-with-approval'), 'plan_expiry_days')).toEqual(expect.arrayContaining(['steps[0].repeat.steps[4]', 'finally[0]']));
    expect(settingUses(templateDefinition('review'), 'request_changes')).toEqual(['steps[0]', 'steps[1]']);
  });

  it('finds a setting read by a trigger or the workflow condition', () => {
    const def = { name: 'x', triggers: [{ id: 't', event: 'webhook.received', with: { secret_name: '{{ settings.s }}' } }], if: { field: 'event.name', is: '{{ settings.s }}' }, steps: [], settings: { s: 'a' } };
    expect(settingUses(def, 's')).toEqual(['triggers[0]', 'if']);
  });

  it('gives a setting a home only when one step takes it as an input and nothing else reads it', () => {
    const def = { name: 'x', triggers: [], steps: [{ id: 'a', uses: 'triage.run', with: { max_labels: '{{ settings.max_labels }}' } }, { id: 'b', uses: 'agent.run' }], settings: { max_labels: 3 } };
    expect(settingHome(def, 'max_labels')).toBe('steps[0]');
    expect(settingHome(templateDefinition('fix-now'), 'max_changed_files')).toBeUndefined();
    expect(settingHome(def, 'nope')).toBeUndefined();
  });
});

describe('renameSetting', () => {
  it('renames the declaration in place and every reference, and leaves other names alone', () => {
    const def = { name: 'x', triggers: [], steps: [{ id: 'a', uses: 'agent.run', with: { prompt: 'At most {{ settings.max }} and {{ settings.max_labels }}' } }], settings: { first: 1, max: 3, last: 2 } };
    const out = renameSetting(def, 'max', 'limit');
    expect(Object.keys(out.settings as object)).toEqual(['first', 'limit', 'last']);
    expect(out.steps[0]!.with!.prompt).toBe('At most {{ settings.limit }} and {{ settings.max_labels }}');
  });
});
