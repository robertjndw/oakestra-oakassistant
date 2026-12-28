import { describe, expect, it } from 'vitest';

import { catalogFixture, sample } from '../../test/designer';
import { templateDefinition } from '../../test/fixtures';
import type { WorkflowDefinition } from '../api/types';
import { accepts, assignable, dataAt, dataAtUntil, type DataNode, findData, flatten, outputsOf, settingsGroup, textual, typeWords, withSampleFields } from './data';
import { listSteps } from './model';

const catalog = catalogFixture();
const paths = (d: WorkflowDefinition, at: string | undefined) => flatten(dataAt(d, catalog, at)).map((n) => n.path);
const node = (type: string, over: Partial<DataNode> = {}): DataNode => ({ path: 'x', name: 'x', type, description: '', ...over });

describe('the type rules, as the server has them', () => {
  it('assigns logins and branches to text, integers to numbers, issues to items, and never back', () => {
    expect(assignable('login', 'string')).toBe(true);
    expect(assignable('string', 'login')).toBe(false);
    expect(assignable('integer', 'number')).toBe(true);
    expect(assignable('number', 'integer')).toBe(false);
    expect(assignable('issue', 'item')).toBe(true);
    expect(assignable('item', 'issue')).toBe(false);
    expect(assignable('list<login>', 'list<string>')).toBe(true);
    expect(assignable('list<string>', 'list<login>')).toBe(false);
    expect(assignable('anything', 'any')).toBe(true);
    expect(assignable('fix_plan', 'data')).toBe(true);
  });

  it('lets data become only text, a number or a boolean', () => {
    expect(['string', 'number', 'boolean', 'data'].map((t) => assignable('data', t))).toEqual([true, true, true, true]);
    expect(['integer', 'login', 'branch', 'repository', 'list<string>'].map((t) => assignable('data', t))).toEqual([false, false, false, false, false]);
  });

  it('places scalars inside text, never lists or objects', () => {
    expect(['string', 'integer', 'boolean', 'login', 'data', 'any'].every(textual)).toBe(true);
    expect(['list<string>', 'issue', 'map<string>', 'event'].some(textual)).toBe(false);
  });

  it('offers run data to an input only where the server takes it', () => {
    const text = { type: 'string' };
    expect(accepts(text, node('integer'), 'whole')).toBe(false);
    expect(accepts(text, node('integer'), 'text')).toBe(true);
    expect(accepts({ type: 'list<string>' }, node('list<string>'), 'whole')).toBe(true);
    expect(accepts({ type: 'list<string>' }, node('list<string>'), 'text')).toBe(false);
    // Data from outside never decides a value from a fixed list or a name such as a label.
    expect(accepts({ type: 'string', enum: ['a'] }, node('data'), 'whole')).toBe(false);
    expect(accepts({ type: 'string', format: 'label' }, node('data'), 'text')).toBe(false);
    expect(accepts({ type: 'string' }, node('data'), 'text')).toBe(true);
    // What must be written out takes no run data at all.
    expect(accepts({ type: 'string', literal: true }, node('string'), 'whole')).toBe(false);
    expect(accepts({ type: 'string', verbatim: true }, node('string'), 'text')).toBe(false);
  });

  it('lets a setting fill an input that must be written out, a verbatim one only as its whole value', () => {
    const setting = (type: string, value: unknown) => node(type, { setting: { value } });
    expect(accepts({ type: 'list<string>', literal: true }, setting('list<string>', ['a']), 'whole')).toBe(true);
    expect(accepts({ type: 'string', literal: true }, setting('integer', 3), 'text')).toBe(true);
    expect(accepts({ type: 'string', verbatim: true }, setting('string', 'x'), 'whole')).toBe(true);
    expect(accepts({ type: 'string', verbatim: true }, setting('string', 'x'), 'text')).toBe(false);
    // A value holding {{ would be read as a template anywhere but where text is taken as written.
    expect(accepts({ type: 'string' }, setting('string', 'a {{ b }}'), 'whole')).toBe(false);
    expect(accepts({ type: 'string', verbatim: true }, setting('string', 'a {{ b }}'), 'whole')).toBe(true);
    expect(accepts({ type: 'integer' }, setting('boolean', true), 'whole')).toBe(false);
  });
});

describe('what a step can read', () => {
  it('keeps every path the flat reference list offered: event, item, earlier steps, loop and run', () => {
    const d = sample();
    d.triggers = [{ repository: { repositories: [], events: [{ event: 'issue.opened' }] } }];
    const here = paths(d, 'steps[3].repeat.steps[1]');
    expect(here).toEqual(expect.arrayContaining(['event.name', 'item', 'item.title', 'item.labels', 'steps.look.state', 'steps.check.state', 'loop.previous.check.state', 'loop.previous.next.state', 'loop.index']));
    expect(here).not.toContain('steps.next.state');
    expect(paths(d, 'steps[0]').some((p) => p.startsWith('loop.'))).toBe(false);
    expect(paths(d, 'finally[0]')).toEqual(expect.arrayContaining(['run.state', 'run.outcome', 'run.reason', 'run.step', 'run.uses']));
  });

  it('lists the nearest step first and the settings last', () => {
    const d: WorkflowDefinition = { ...sample(), settings: { apply: { value: true, type: 'boolean', label: 'Apply changes' } } };
    const ids = dataAt(d, catalog, 'steps[3].repeat.steps[1]').map((g) => g.id);
    expect(ids.indexOf('step:check')).toBeLessThan(ids.indexOf('step:look'));
    expect(ids.at(-1)).toBe('settings');
  });

  it('gives every step the id and address of its run, and how it ended only to finally', () => {
    const d = sample();
    expect(paths(d, 'steps[0]')).toEqual(expect.arrayContaining(['run.id', 'run.url']));
    expect(paths(d, 'steps[0]')).not.toContain('run.state');
    expect(paths(d, 'finally[0]')).toEqual(expect.arrayContaining(['run.id', 'run.url', 'run.state']));
    expect(paths(d, undefined)).not.toContain('run.id');
  });

  it('lets the condition a repeat stops on read its body and rounds, never its own outcome', () => {
    const until = flatten(dataAtUntil(sample(), catalog, 'steps[3]')).map((n) => n.path);
    expect(until).toEqual(expect.arrayContaining(['steps.look.state', 'steps.check.state', 'steps.next.state', 'loop.index', 'loop.previous.check.state']));
    expect(until).not.toContain('steps.loop.outcome');
    // The repeat's own "Run only if" is judged before any round.
    expect(paths(sample(), 'steps[3]')).not.toContain('steps.check.state');
    expect(paths(sample(), 'steps[3]')).not.toContain('loop.index');
  });

  it.each(['plan-fix', 'fix-now', 'fix-with-approval'])('finds every field the stop conditions of %s read', (id) => {
    const def = templateDefinition(id);
    const repeats = listSteps(def).filter((s) => s.step.repeat?.until);
    if (id !== 'plan-fix') expect(repeats.length).toBeGreaterThan(0);
    for (const { step, path } of repeats) {
      const groups = dataAtUntil(def, catalog, path);
      for (const m of JSON.stringify(step.repeat!.until).matchAll(/"field":"([^"]+)"/g)) expect(findData(groups, m[1]!), `${path}: ${m[1]}`).toBeDefined();
    }
  });

  it('leaves out an output that needs another value of an input', () => {
    const own = catalogFixture();
    const ask = own.steps.find((s) => s.id === 'decide.ask')!;
    for (const [name, value] of [['yes', 'yes_no'], ['choice', 'choice']]) ask.outputs!.find((o) => o.name === name)!.requires = { input: 'kind', value: value! };
    const names = (w?: Record<string, string>) => outputsOf(own, { id: 'q', uses: 'decide.ask', ...(w ? { with: w } : {}) }).map((n) => n.name);
    expect(names({ kind: 'choice' })).toContain('choice');
    expect(names({ kind: 'choice' })).not.toContain('yes');
    // Left out, the input has its default.
    expect(names()).toContain('yes');
    expect(names()).not.toContain('choice');
    expect(names({ kind: '{{ settings.k }}' })).toEqual(expect.arrayContaining(['yes', 'choice']));
  });

  it('types the settings as the server does, with their values', () => {
    const d: WorkflowDefinition = {
      name: 's',
      triggers: [],
      steps: [],
      settings: { apply: false, labels: { type: 'labels', value: ['bug'] }, mode: { type: 'choice', value: 'stop', options: [{ value: 'stop' }, { value: 'ask' }] }, rules: { type: 'map', value: { a: 'b' } } },
    };
    const nodes = settingsGroup(d)!.nodes;
    expect(nodes.map((n) => [n.path, n.type])).toEqual([
      ['settings.apply', 'boolean'],
      ['settings.labels', 'list<string>'],
      ['settings.mode', 'string'],
      ['settings.rules', 'map<string>'],
    ]);
    expect(nodes[2]!.enum).toEqual(['stop', 'ask']);
    expect(nodes[1]!.setting).toEqual({ value: ['bug'] });
    // A setting is one value: nothing is read below it, a map included.
    expect(nodes[3]!.open).toBeUndefined();
    expect(settingsGroup({ name: 'n', triggers: [], steps: [] })).toBeUndefined();
  });

  it('offers the triage draft as the output the triage comment step takes, and names its type', () => {
    const d: WorkflowDefinition = { name: 'n', triggers: [], steps: [{ id: 'triage', uses: 'triage.run' }, { id: 'comment', uses: 'triage.post' }] };
    const draft = outputsOf(catalog, d.steps[0]!).find((n) => n.name === 'draft');
    expect(draft?.type).toBe('triage_draft');
    expect(typeWords('triage_draft')).toBe('triage comment draft');
    const post = catalog.steps.find((t) => t.id === 'triage.post')!;
    const input = post.inputs.find((i) => i.name === 'draft')!;
    expect(accepts(input, draft!, 'whole')).toBe(true);
  });

  it('gives an agent only the output fields the server types, and changes only when it edits', () => {
    const step = { id: 'a', uses: 'agent.run', with: { output: { ok: 'boolean', odd: 'fancy' } } };
    const out = outputsOf(catalog, step).map((n) => n.path);
    expect(out).toContain('steps.a.output');
    expect(flatten([{ id: 'x', title: 'x', nodes: outputsOf(catalog, step) }]).map((n) => n.path)).toContain('steps.a.output.ok');
    expect(flatten([{ id: 'x', title: 'x', nodes: outputsOf(catalog, step) }]).map((n) => n.path)).not.toContain('steps.a.output.odd');
    expect(out).not.toContain('steps.a.changes');
    expect(outputsOf(catalog, { ...step, with: { ...step.with, tools: 'edit' } }).map((n) => n.path)).toContain('steps.a.changes');
  });

  it('gives a delay only its state and the outcome elapsed, like the server records it', () => {
    const nodes = outputsOf(catalog, { id: 'cool_down', delay: '2h' });
    expect(nodes.map((n) => n.path)).toEqual(['steps.cool_down.outcome', 'steps.cool_down.state']);
    expect(nodes[0]!.enum).toEqual(['elapsed']);
    // A delay emptied while being edited is still a delay.
    expect(outputsOf(catalog, { id: 'cool_down', delay: '' })[0]!.enum).toEqual(['elapsed']);
  });

  it('lets a step after a wait read who answered on the run page and the note', () => {
    const d: WorkflowDefinition = {
      name: 'n',
      triggers: [{ event: 'manual.started' }],
      steps: [
        { id: 'ask', wait: { for: { approved: [{ event: 'dashboard.answered' }], rejected: [{ event: 'dashboard.answered' }] }, timeout: '1d', message: 'Go?' } },
        { id: 'tell', uses: 'notify.send' },
      ],
    };
    const nodes = flatten(dataAt(d, catalog, 'steps[1]'));
    expect(nodes.find((n) => n.path === 'steps.ask.event.by')).toMatchObject({ type: 'login' });
    expect(nodes.find((n) => n.path === 'steps.ask.event.note')).toMatchObject({ type: 'string' });
    expect(nodes.find((n) => n.path === 'steps.ask.outcome')!.enum).toEqual(['approved', 'rejected']);
  });

  it('finds a path below open data, of the type the open data holds', () => {
    const hook: WorkflowDefinition = { name: 'h', triggers: [{ event: 'webhook.received' }], steps: [{ id: 'x', uses: 'notify.send' }] };
    const groups = dataAt(hook, catalog, 'steps[0]');
    expect(findData(groups, 'event.body.alert.title')).toMatchObject({ type: 'data', open: true });
    expect(findData(groups, 'event.nothing')).toBeUndefined();
    expect(findData(groups, 'event.body.commonLabels.alert-name')).toMatchObject({ type: 'data' });
    expect(findData(groups, 'event.body.alerts.0.labels')).toMatchObject({ type: 'data' });
    // No template can name a key with a space or a slash.
    expect(findData(groups, 'event.body.a b')).toBeUndefined();
    expect(findData(groups, 'event.body.app.io/x')).toBeUndefined();
  });

  it('offers the keys a recent run held below open data, but none a template cannot name', () => {
    const hook: WorkflowDefinition = { name: 'h', triggers: [{ event: 'webhook.received' }], steps: [{ id: 'x', uses: 'notify.send' }] };
    const samples = { label: 'run', values: { 'event.body': { status: 'firing', 'app.io/x': 1, alerts: [{ labels: { severity: 'critical' } }] } } };
    const found = flatten(withSampleFields(dataAt(hook, catalog, 'steps[0]'), samples)).map((n) => n.path);
    expect(found).toEqual(expect.arrayContaining(['event.body', 'event.body.status', 'event.body.alerts.0.labels.severity']));
    expect(found.some((p) => p.includes('app.io'))).toBe(false);
  });

  it.each(['review', 'triage', 'enrichment', 'fix-with-approval', 'alert-to-issue', 'weekly-docs', 'question-to-chat', 'pull-summary', 'docs-after-merge', 'task-to-pull', 'pull-labeler', 'needs-info-reminder', 'scheduled-check', 'webhook-to-chat', 'note-to-issue', 'issue-digest', 'stale-pulls', 'alert-to-issue-approved'])('finds every field the %s template reads', (id) => {
    const def = templateDefinition(id);
    const settings = new Set(Object.keys(def.settings ?? {}).map((n) => `settings.${n}`));
    for (const { path } of listSteps(def)) {
      const groups = dataAt(def, catalog, path);
      const text = JSON.stringify(listSteps(def).find((s) => s.path === path)!.step.with ?? {});
      for (const m of text.matchAll(/\{\{\s*([\w.]+)\s*\}\}/g)) {
        const p = m[1]!;
        if (settings.has(p)) continue;
        // Data a template reads must be in the tree, or below open data.
        expect(findData(groups, p), `${path}: ${p}`).toBeDefined();
      }
    }
  });
});

describe('workflow.call outputs', () => {
  it('gives the started run and whether it started', () => {
    const out = outputsOf(catalog, { id: 'go', uses: 'workflow.call' });
    expect(out.map((n) => [n.path, n.type])).toEqual(expect.arrayContaining([['steps.go.run_id', 'string'], ['steps.go.started', 'boolean']]));
  });
});
