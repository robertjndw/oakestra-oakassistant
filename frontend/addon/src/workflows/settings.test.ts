import { describe, expect, it } from 'vitest';

import { templateDefinition } from '../../test/fixtures';
import type { WorkflowDefinition } from '../api/types';
import { applySettings, fieldSchema, formSchema, formValues, fromForm, problemFields, readSettings, sectionsOf, settingOf, toForm, wordsOf } from './settings';

const withSettings = (settings: Record<string, unknown>): WorkflowDefinition => ({
  name: 'Mine',
  triggers: [{ repository: { repositories: [], events: [{ command: 'run', on: 'issue' }] } }],
  settings,
  steps: [{ id: 'a', uses: 'agent' }],
});

describe('readSettings', () => {
  it('reads the settings of a template in the order of the block', () => {
    const settings = readSettings(templateDefinition('triage'));
    expect(settings.map((s) => s.name).slice(0, 4)).toEqual(['apply_changes', 'label_allowlist', 'label_denylist', 'label_instructions']);
    expect(settings.every((s) => s.editable)).toBe(true);
    expect(settings.find((s) => s.name === 'max_labels')).toMatchObject({ type: 'integer', min: 0, max: 10, group: 'Labels', label: 'Most labels per issue' });
  });

  it('infers the type of a short form and turns the name into words without a label', () => {
    const settings = readSettings(withSettings({ a_flag: true, max_labels: 3, title: 'x', body: 'a\nb', paths: ['docs/'] }));
    expect(settings.map((s) => [s.type, s.short, s.label])).toEqual([
      ['boolean', true, 'A flag'],
      ['number', true, 'Max labels'],
      ['text', true, 'Title'],
      ['longtext', true, 'Body'],
      ['list', true, 'Paths'],
    ]);
  });

  it('keeps an object without a value, an unknown type and a value of the wrong shape out of the editable ones', () => {
    const settings = readSettings(withSettings({ odd: { colour: 'red' }, future: { value: 1, type: 'duration' }, wrong: { value: 'x', type: 'boolean' } }));
    expect(settings.map((s) => s.editable)).toEqual([false, false, false]);
  });

  it('knows nothing of a definition without settings', () => {
    expect(readSettings(withSettings({}))).toEqual([]);
    expect(readSettings({ name: 'x', triggers: [], steps: [] })).toEqual([]);
  });
});

describe('wordsOf', () => {
  it('makes words of a name', () => {
    expect(wordsOf('max_labels')).toBe('Max labels');
    expect(wordsOf('x')).toBe('X');
  });
});

describe('sectionsOf', () => {
  it('puts the settings without a group first, then each group where it first appears', () => {
    const settings = readSettings(
      withSettings({
        a: { value: 1, group: 'Two' },
        b: true,
        c: { value: 2, group: 'One' },
        d: { value: 3, group: 'Two' },
      }),
    );
    expect(sectionsOf(settings).map((s) => [s.title, s.settings.map((x) => x.name)])).toEqual([
      ['Settings', ['b']],
      ['Two', ['a', 'd']],
      ['One', ['c']],
    ]);
  });

  it('has no first section when every setting has a group', () => {
    expect(sectionsOf(readSettings(templateDefinition('review'))).map((s) => s.title)).toEqual(['Review', 'Templates']);
  });
});

describe('the form values', () => {
  const triage = readSettings(templateDefinition('triage'));
  const find = (name: string) => triage.find((s) => s.name === name)!;

  it('shows lists as lines and maps as rows, and writes them back', () => {
    const list = readSettings(withSettings({ paths: ['a/', 'b/'], who: { value: ['x'], type: 'logins' }, rules: { value: { bug: 'text' }, type: 'map' } }));
    expect(toForm(list[0]!)).toBe('a/\nb/');
    expect(fromForm(list[0]!, 'a/\n\n  b/  \n')).toEqual(['a/', 'b/']);
    expect(fromForm(list[1]!, '@alice\nbob\nalice')).toEqual(['alice', 'bob']);
    expect(toForm(list[2]!)).toEqual([{ name: 'bug', text: 'text' }]);
    expect(fromForm(list[2]!, [{ name: ' bug ', text: 'a' }, { name: '', text: '' }])).toEqual({ bug: 'a' });
  });

  it('has a value for each editable setting', () => {
    expect(Object.keys(formValues(triage))).toHaveLength(triage.length);
    expect(formValues(triage).max_labels).toBe(3);
  });

  it('checks a number against its bounds and whole numbers', () => {
    const schema = fieldSchema(find('max_labels'));
    expect(schema.safeParse(11).error?.issues[0]?.message).toBe('At most 10.');
    expect(schema.safeParse(-1).error?.issues[0]?.message).toBe('At least 0.');
    expect(schema.safeParse(1.5).error?.issues[0]?.message).toBe('Enter a whole number.');
    expect(schema.safeParse(null).error?.issues[0]?.message).toBe('Enter a number.');
    expect(fieldSchema(find('min_confidence')).safeParse(0.25).success).toBe(true);
  });

  it('checks the limits of text, lists and maps', () => {
    expect(fieldSchema(find('enrichment_workflow')).safeParse('x'.repeat(101)).success).toBe(false);
    const [few] = readSettings(withSettings({ paths: { value: [], type: 'list', max_items: 2, max_length: 3 } }));
    expect(fieldSchema(few!).safeParse('a\nb\nc').error?.issues[0]?.message).toBe('At most 2 lines.');
    expect(fieldSchema(few!).safeParse('abcd').error?.issues[0]?.message).toBe('Each line at most 3 characters.');
    const rows = fieldSchema(find('label_instructions'));
    expect(rows.safeParse([{ name: 'a', text: 'x'.repeat(16001) }]).success).toBe(false);
    expect(rows.safeParse([{ name: 'a', text: '1' }, { name: 'a', text: '2' }]).error?.issues[0]?.message).toBe('Each name only once.');
    expect(rows.safeParse([{ name: '', text: 'orphan' }]).error?.issues[0]?.message).toBe('Give this row a name or remove it.');
    expect(rows.safeParse([{ name: '', text: '' }]).success).toBe(true);
  });

  it('builds one schema for the editable settings', () => {
    expect(formSchema(triage).safeParse({ settings: formValues(triage) }).success).toBe(true);
  });
});

describe('applySettings', () => {
  const sent = (def: WorkflowDefinition) => JSON.stringify(def.settings);

  it('does not touch the definition it was given, and changes nothing when nothing changed', () => {
    const def = templateDefinition('fix-issue');
    const before = JSON.stringify(def);
    const out = applySettings(def, formValues(readSettings(def)));
    expect(JSON.stringify(def)).toBe(before);
    expect(JSON.stringify(out)).toBe(before);
  });

  it('writes a short form as its value and a long form as its value only', () => {
    const def = withSettings({ plain: 5, rich: { value: 1, type: 'integer', label: 'Rich', min: 0, max: 9 } });
    const out = applySettings(def, { plain: 6, rich: 2 });
    expect(out.settings).toEqual({ plain: 6, rich: { value: 2, type: 'integer', label: 'Rich', min: 0, max: 9 } });
    expect(Object.keys(out.settings as object)).toEqual(['plain', 'rich']);
    expect(Object.keys((out.settings as Record<string, object>).rich as object)).toEqual(['value', 'type', 'label', 'min', 'max']);
  });

  it('keeps the order of the settings and everything outside them', () => {
    const def = templateDefinition('review');
    const out = applySettings(def, { ...formValues(readSettings(def)), request_changes: true, summary_template: 'x\n{{findings}}' });
    expect(Object.keys(out.settings as object)).toEqual(Object.keys(def.settings as object));
    expect({ ...out, settings: null }).toEqual({ ...def, settings: null });
    const was = def.settings as Record<string, { value: unknown }>;
    const now = out.settings as Record<string, { value: unknown }>;
    expect(was.request_changes?.value).toBe(false);
    expect(now.request_changes?.value).toBe(true);
    expect(now.summary_template?.value).toBe('x\n{{findings}}');
  });

  it('writes lists, logins and maps in the shape the backend takes', () => {
    const def = templateDefinition('triage');
    const out = applySettings(def, {
      ...formValues(readSettings(def)),
      label_denylist: ['wontfix'],
      label_instructions: [{ name: 'docs', text: 'Only README' }],
    });
    const value = (name: string) => (out.settings as Record<string, { value: unknown }>)[name]?.value;
    expect(value('label_denylist')).toEqual(['wontfix']);
    expect(value('label_instructions')).toEqual({ docs: 'Only README' });
    const fix = applySettings(templateDefinition('fix-issue'), { ...formValues(readSettings(templateDefinition('fix-issue'))), approvers: '@alice\nbob', protected_paths: '.github/\ndocs/' });
    expect((fix.settings as Record<string, { value: unknown }>).approvers?.value).toEqual(['alice', 'bob']);
    expect((fix.settings as Record<string, { value: unknown }>).protected_paths?.value).toEqual(['.github/', 'docs/']);
  });

  it('does not write a setting it cannot edit, and does not invent one', () => {
    const def = withSettings({ future: { value: 1, type: 'duration' }, ok: 1 });
    const out = applySettings(def, { future: 5, ok: 2, nope: 1 });
    expect(sent(out)).toBe(JSON.stringify({ future: { value: 1, type: 'duration' }, ok: 2 }));
  });

  it('does not count a value that was only tidied as a change', () => {
    const def = withSettings({ who: { value: [' alice '], type: 'logins' } });
    const form = formValues(readSettings(def));
    expect(sent(applySettings(def, form))).toBe(sent(def));
  });
});

describe('problemFields', () => {
  const fields = new Set(['max_labels', 'comment']);

  it('puts a problem into a setting on its field, with those of the same field together', () => {
    expect(
      problemFields(
        [
          { path: 'settings.max_labels.value', message: 'This must lie between 0 and 10.' },
          { path: 'settings.max_labels.max', message: 'Too large.' },
          { path: 'settings.comment', message: 'Not an option.' },
        ],
        fields,
      ),
    ).toEqual({ 'settings.max_labels': 'This must lie between 0 and 10. Too large.', 'settings.comment': 'Not an option.' });
  });

  it('leaves every other problem under its own path, so no field takes it', () => {
    expect(problemFields([{ path: 'steps[0].with.body', message: 'No setting is named b.' }, { path: 'settings.gone.value', message: 'x' }], fields)).toEqual({
      'steps[0].with.body': 'No setting is named b.',
      'settings.gone.value': 'x',
    });
  });

  it('reads the setting out of a path', () => {
    expect(settingOf('settings.max_labels')).toBe('max_labels');
    expect(settingOf('settings.protected_paths.value[2]')).toBe('protected_paths');
    expect(settingOf('settings')).toBeUndefined();
    expect(settingOf('steps[0]')).toBeUndefined();
  });
});
