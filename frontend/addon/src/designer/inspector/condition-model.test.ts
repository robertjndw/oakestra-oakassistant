import { describe, expect, it } from 'vitest';

import { sample } from '../../../test/designer';
import { templateDefinition } from '../../../test/fixtures';
import type { Condition, WorkflowDefinition } from '../../api/types';
import { listSteps } from '../model';
import { checkWords, choiceOf, choicesFor, comparisons, type Family, familyOf, fits, groupWords, kindOf, readCheck, readGroup, readsRun, withField, writeCheck, writeGroup } from './condition-model';

const TEMPLATES = ['review', 'triage', 'enrichment', 'fix-with-approval', 'alert-to-issue', 'weekly-docs', 'question-to-chat', 'pull-summary', 'docs-after-merge', 'task-to-pull', 'pull-labeler', 'needs-info-reminder', 'scheduled-check', 'webhook-to-chat', 'note-to-issue'];

/** Every condition a definition holds, wherever an editor shows one. */
function conditionsOf(def: WorkflowDefinition): Condition[] {
  const out: Condition[] = [];
  const add = (c: unknown) => c && out.push(c as Condition);
  add(def.if);
  for (const t of def.triggers ?? []) {
    add(t.if);
    for (const m of t.repository?.events ?? []) add(m.if);
  }
  for (const { step } of listSteps(def)) {
    add(step.if);
    add(step.repeat?.until);
    for (const c of step.branch?.cases ?? []) add(c.if);
    for (const list of Object.values(step.wait?.for ?? {})) for (const m of list) add(m.if);
  }
  return out;
}

/** Every condition below c, c included. */
const walk = (c: Condition): Condition[] => [c, ...[...(c.all ?? []), ...(c.any ?? []), ...(c.not ? [c.not] : [])].flatMap(walk)];

describe('reading and writing a check', () => {
  it('folds one not around a check into its wording and writes it back the same', () => {
    const c: Condition = { not: { field: 'item.state', is: 'open' } };
    expect(readCheck(c)).toEqual({ field: 'item.state', op: 'is', value: 'open', negated: true });
    expect(choiceOf(readCheck(c)!).words).toBe('is not');
    expect(writeCheck(readCheck(c)!)).toEqual(c);
    // A not around a group stays a not.
    expect(readCheck({ not: { all: [] } })).toBeUndefined();
    expect(readCheck({ not: { not: { field: 'a', is: 1 } } })).toBeUndefined();
  });

  it('reads a condition the server wrote without its empty field or list as the row it was', () => {
    // Go leaves an empty field and an empty list out, so this is what comes back from the YAML view.
    expect(readCheck({ is: '' })).toEqual({ field: '', op: 'is', value: '', negated: false });
    expect(readCheck({ contains: 'x' })).toMatchObject({ field: '', op: 'contains', value: 'x' });
    expect(readCheck({ not: { is: '' } })).toMatchObject({ field: '', negated: true });
    expect(readCheck({ field: 'item.state' })).toEqual({ field: 'item.state', op: 'in', value: [], negated: false });
    // A mix the editor would lose stays as it is.
    expect(kindOf({ is: 'a', in: ['b'] })).toBe('unsupported');
    expect(kindOf({ field: 'a', is: 'a', odd: 1 })).toBe('unsupported');
  });

  it('reads exists false as "does not exist" and keeps it as written', () => {
    const ch = readCheck({ field: 'item.body', exists: false })!;
    expect(choiceOf(ch).words).toBe('does not exist');
    expect(writeCheck(ch)).toEqual({ field: 'item.body', exists: false });
  });

  it.each([['sample', sample()] as const, ...TEMPLATES.map((id) => [id, templateDefinition(id)] as const)])('leaves every condition of %s exactly as it was', (_id, def) => {
    for (const c of conditionsOf(def)) {
      for (const part of walk(c)) {
        const ch = readCheck(part);
        if (ch) expect(writeCheck(ch)).toEqual(part);
      }
    }
  });
});

describe('operators by type', () => {
  const words = (f: Family) => choicesFor(f).map((c) => c.words);

  it('offers what validate.go allows for each type, with the negated wording', () => {
    expect(words('text')).toEqual(['is', 'is not', 'is one of', 'is none of', 'contains', 'does not contain', 'exists', 'does not exist']);
    expect(words('enum')).not.toContain('contains');
    expect(words('number')).toEqual(expect.arrayContaining(['is more than', 'is at least', 'is less than', 'is at most']));
    expect(words('boolean')).toEqual(['is', 'is not', 'exists', 'does not exist']);
    expect(words('list')).toEqual(['contains', 'does not contain', 'exists', 'does not exist']);
    expect(words('object')).toEqual(['exists', 'does not exist']);
  });

  it('knows a family from the type', () => {
    expect(familyOf({ type: 'string' })).toBe('text');
    expect(familyOf({ type: 'string', enum: ['a'] })).toBe('enum');
    expect(familyOf({ type: 'login' })).toBe('login');
    expect(familyOf({ type: 'integer' })).toBe('number');
    expect(familyOf({ type: 'list<string>' })).toBe('list');
    expect(familyOf({ type: 'map<string>' })).toBe('object');
    expect(familyOf({ type: 'data' })).toBe('any');
    expect(familyOf({ type: 'issue', children: [{ path: 'item.x', name: 'x', type: 'string', description: '' }] })).toBe('object');
    expect(familyOf(undefined)).toBe('any');
  });

  it('compares data from outside with anything, and nothing with a value of the run', () => {
    const ch = { field: 'event.body.x', op: 'is' as const, value: 'firing', negated: false };
    expect(fits(ch, 'any')).toBe(true);
    expect(fits({ ...ch, op: 'gt', value: '3' }, 'any')).toBe(false);
    expect(fits({ ...ch, op: 'gt', value: 3 }, 'any')).toBe(true);
    expect(fits({ ...ch, value: '{{ item.author }}' }, 'text')).toBe(false);
    expect(fits({ ...ch, op: 'in', value: ['a', '{{ steps.x.y }}'] }, 'text')).toBe(false);
    expect(fits({ ...ch, value: '{{ settings.who }}' }, 'login')).toBe(true);
    expect(fits({ ...ch, op: 'in', value: ['{{ settings.n }}', 3] }, 'number')).toBe(true);
    expect(readsRun('v{{ settings.a }} {{ event.name }}')).toBe(true);
  });

  it('keeps operator and value when a new field still fits, else starts over', () => {
    const ch = { field: 'a', op: 'is' as const, value: 'x', negated: true };
    expect(withField(ch, 'b', { path: 'b', name: 'b', type: 'string', description: '' })).toEqual({ ...ch, field: 'b' });
    expect(withField(ch, 'n', { path: 'n', name: 'n', type: 'integer', description: '' })).toEqual({ field: 'n', op: 'is', negated: true, value: 0 });
    expect(withField(ch, 'l', { path: 'l', name: 'l', type: 'list<string>', description: '' })).toEqual({ field: 'l', op: 'contains', negated: false, value: '' });
    // Text that reads as a number is not a number.
    expect(fits({ field: 'n', op: 'is', value: '7', negated: false }, 'number')).toBe(false);
    expect(fits({ field: 'e', op: 'in', value: ['A'], negated: false }, 'enum', { enum: ['a'] })).toBe(true);
  });
});

describe('rows and groups', () => {
  it('folds what a boolean is into the comparison and always lists the one in use', () => {
    const node = { path: 'b', name: 'b', type: 'boolean', description: '' };
    const { current, list } = comparisons({ field: 'b', op: 'is', value: true, negated: false }, node);
    expect(list.map((c) => c.words)).toEqual(['is true', 'is false', 'is not true', 'exists', 'does not exist']);
    expect(list.find((c) => c.key === current)?.words).toBe('is true');
    const odd = comparisons({ field: 'b', op: 'contains', value: 'x', negated: false }, node);
    expect(odd.list.map((c) => c.key)).toContain(odd.current);
  });

  it('sets the values apart from the words, names a template by what it reads, and says empty', () => {
    expect(checkWords({ field: 'a', op: 'in', value: ['x', 'y'], negated: false })).toEqual({ words: 'is one of', values: ['x', 'y'] });
    expect(checkWords({ field: 'a', op: 'contains', value: '{{ settings.bug_label }}', negated: false }).values).toEqual(['settings.bug_label']);
    expect(checkWords({ field: 'a', op: 'is', value: '', negated: true })).toEqual({ words: 'is not empty', values: [] });
  });

  it('reads every group and writes it back the same', () => {
    const c: Condition = { field: 'a', is: 1 };
    for (const [value, words] of [
      [{ all: [c] }, 'All of'],
      [{ any: [c] }, 'At least one of'],
      [{ not: { all: [c] } }, 'Not all of'],
      [{ not: { any: [c] } }, 'None of'],
    ] as [Condition, string][]) {
      const group = readGroup(value)!;
      expect(groupWords(group)).toBe(words);
      expect(writeGroup(group)).toEqual(value);
    }
    expect(readGroup(c)).toBeUndefined();
  });
});
