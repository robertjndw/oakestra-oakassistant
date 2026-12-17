import { describe, expect, it } from 'vitest';

import { templateDefinition } from '../../test/fixtures';
import type { WorkflowDefinition } from '../api/types';
import { fieldSchema, readSettings, setSetting, toForm, wordsOf } from './settings';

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

describe('the form values', () => {
  const triage = readSettings(templateDefinition('triage'));
  const find = (name: string) => triage.find((s) => s.name === name)!;

  it('reads lists as lines and maps as rows', () => {
    const list = readSettings(withSettings({ paths: ['a/', 'b/'], who: { value: ['x'], type: 'logins' }, rules: { value: { bug: 'text' }, type: 'map' } }));
    expect(toForm(list[0]!)).toBe('a/\nb/');
    expect(toForm(list[2]!)).toEqual([{ name: 'bug', text: 'text' }]);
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
});

describe('setSetting', () => {
  it('writes a short form as its value and a long form as its value only', () => {
    const def = withSettings({ plain: 5, rich: { value: 1, type: 'integer', label: 'Rich', min: 0 } });
    setSetting(def, 'plain', 6);
    setSetting(def, 'rich', 2);
    setSetting(def, 'missing', 1);
    expect(JSON.stringify(def.settings)).toBe('{"plain":6,"rich":{"value":2,"type":"integer","label":"Rich","min":0}}');
  });
});
