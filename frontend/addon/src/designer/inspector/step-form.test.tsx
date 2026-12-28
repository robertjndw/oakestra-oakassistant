import { fireEvent, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { describe, expect, it } from 'vitest';

import { catalogFixture } from '../../../test/designer';
import { render } from '../../../test/designer-harness';
import { templateDefinition } from '../../../test/fixtures';
import type { Problem, WorkflowDefinition, WorkflowStep } from '../../api/types';
import { DesignerProvider } from '../context';
import type { Samples } from '../data';
import { listSteps } from '../model';
import { mapProblems } from '../problems';
import { insertJson, jsonText, readJson } from './input-control';
import { StepInspector } from './step-form';

const catalog = catalogFixture();

/** The inspector of one step on its own, with every edit it made and the undo key it gave. */
function open(def: WorkflowDefinition, path = 'steps[0]', { problems = [], samples }: { problems?: Problem[]; samples?: Samples } = {}) {
  const edits: { def: WorkflowDefinition; key?: string }[] = [];
  function Host() {
    const [current, setCurrent] = useState(def);
    const change = (next: WorkflowDefinition, key?: string) => {
      edits.push({ def: next, key });
      setCurrent(next);
    };
    return (
      <DesignerProvider value={{ def: current, catalog, problems: mapProblems(current, problems), selected: path, readOnly: false, samples, actions: { select: () => {}, add: () => {}, drop: () => {}, describe: () => '', change } }}>
        <StepInspector path={path} />
      </DesignerProvider>
    );
  }
  render(<Host />);
  return { edits, last: () => edits[edits.length - 1]!.def, user: userEvent.setup() };
}

const hook = (...steps: WorkflowStep[]): WorkflowDefinition => ({ name: 'n', triggers: [{ id: 'hook', event: 'webhook.received' }], steps });
const set = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } });
/** Leaves the field after typing: names are written then. */
const rename = (el: HTMLElement, value: string) => {
  set(el, value);
  fireEvent.blur(el);
};

describe('names of rows', () => {
  const def = () => hook({ id: 'look', uses: 'agent.run', with: { prompt: 'x', output: { summary: 'string', field_2: 'boolean' } } }, { id: 'say', uses: 'notify.send', with: { text: '{{ steps.look.output.field_2 }}' } });

  it('keeps both rows while a name passes through that of another, and rewrites what read it', () => {
    const { edits, last } = open(def());
    const name = screen.getByRole('textbox', { name: 'Output name 2' });
    set(name, 'summary');
    expect(edits).toEqual([]);
    rename(name, 'summary_ok');
    expect(Object.entries(last().steps[0]!.with!.output as object)).toEqual([['summary', 'string'], ['summary_ok', 'boolean']]);
    expect(last().steps[1]!.with!.text).toBe('{{ steps.look.output.summary_ok }}');
  });

  it('refuses an empty, a taken and an unreadable name, and Escape restores it', () => {
    const { edits } = open(def());
    const name = screen.getByRole('textbox', { name: 'Output name 2' });
    rename(name, 'summary');
    expect(screen.getByText('Another row has this name.')).toBeInTheDocument();
    rename(name, '');
    expect(screen.getByText('Give it a name.')).toBeInTheDocument();
    rename(name, 'Not one');
    expect(screen.getByText(/^Use lowercase letters/)).toBeInTheDocument();
    fireEvent.keyDown(name, { key: 'Escape' });
    expect(name).toHaveValue('field_2');
    expect(edits).toEqual([]);
  });

  it('takes any text as the name of a map row', () => {
    const { last } = open(hook({ id: 'get', uses: 'http.request', with: { query: { a: '1' } } }));
    rename(screen.getByRole('textbox', { name: 'Query name 1' }), 'per-page');
    expect(last().steps[0]!.with!.query).toEqual({ 'per-page': '1' });
  });
});

describe('a JSON value', () => {
  it('reads what is no JSON as text, and shows text so that it reads back the same', () => {
    expect(readJson('Alert {{ event.body.x }}')).toEqual({ value: 'Alert {{ event.body.x }}' });
    expect(readJson('{{ event.body.x }} failed')).toEqual({ value: '{{ event.body.x }} failed' });
    expect(readJson(' {{ event.body }} ')).toEqual({ value: '{{ event.body }}' });
    expect(readJson('{"a": 1}')).toEqual({ value: { a: 1 } });
    for (const unfinished of ['{"a": ', '[1, ', '"a']) expect(readJson(unfinished)).toBeUndefined();
    for (const v of ['plain', '{{ a.b }} x', '5', 'true', '"q"', '{x', '[x', '', ' ', 5, null, { a: [1] }]) expect(readJson(jsonText(v))).toEqual({ value: v });
    expect(jsonText('plain')).toBe('plain');
    expect(jsonText('5')).toBe('"5"');
  });

  it('puts a value at the caret, quoted where JSON needs it, and replaces only an empty field or a lone template', () => {
    const t = '{{ event.x }}';
    expect(insertJson('{"a": }', t, 6, 6)).toBe('{"a": "{{ event.x }}"}');
    expect(insertJson('{"a": "is "}', t, 10, 10)).toBe('{"a": "is {{ event.x }}"}');
    expect(insertJson('{"a": "\\"", "b": }', t, 17, 17)).toBe('{"a": "\\"", "b": "{{ event.x }}"}');
    expect(insertJson('Alert ', t, 6, 6)).toBe('Alert {{ event.x }}');
    expect(insertJson('', t, 0, 0)).toBe(t);
    expect(insertJson('{{ event.y }}', t, 3, 3)).toBe(t);
  });

  it('keeps the rest of the body when a value is inserted', async () => {
    const { last, user } = open(hook({ id: 'post', uses: 'http.request', with: { body: { a: 1, text: 'keep' } } }));
    const body = screen.getByRole<HTMLTextAreaElement>('textbox', { name: /^Body/ });
    set(body, '{"a": , "text": "keep"}');
    expect(screen.getByText(/not valid JSON yet/)).toBeInTheDocument();
    body.setSelectionRange(6, 6);
    await user.click(screen.getByRole('button', { name: 'Insert a value into Body' }));
    await user.click(await screen.findByRole('button', { name: 'Insert event.received_at' }));
    expect(last().steps[0]!.with!.body).toEqual({ a: '{{ event.received_at }}', text: 'keep' });
    expect(screen.queryByText(/not valid JSON yet/)).toBeNull();
  });
});

describe('conditions in the inspector', () => {
  it('lets Stop when read the body of the repeat, and cancel on a later step', async () => {
    const def: WorkflowDefinition = {
      name: 'n',
      triggers: [{ repository: { repositories: [], events: [{ event: 'issue.opened' }] } }],
      steps: [
        { id: 'r', repeat: { max: 2, until: { field: 'steps.a.output.ok', is: true }, cancel_on: { gone: [{ event: 'pull.closed' }] }, steps: [{ id: 'a', uses: 'agent.run', with: { prompt: 'x', output: { ok: 'boolean' } } }] } },
        { id: 'pr', uses: 'forge.open_pull' },
      ],
    };
    const { user } = open(def);
    expect(screen.queryByText(/is not available to this step/)).toBeNull();
    await user.click(screen.getByRole('combobox', { name: 'On a step (optional)' }));
    expect(await screen.findByRole('option', { name: 'pr' })).toBeInTheDocument();
  });

  it.each(['fix-now', 'fix-with-approval', 'plan-fix'])('warns about no field of the %s template', (id) => {
    const def = templateDefinition(id);
    for (const { path } of listSteps(def).filter((s) => s.step.repeat ?? s.step.if)) {
      const { unmount } = render(
        <DesignerProvider value={{ def, catalog, problems: mapProblems(def, []), selected: path, readOnly: false, actions: { select: () => {}, add: () => {}, drop: () => {}, describe: () => '', change: () => {} } }}>
          <StepInspector path={path} />
        </DesignerProvider>,
      );
      expect(screen.queryByText(/is not available to this step|does not fit the field/), path).toBeNull();
      unmount();
    }
  });

  it('compares data with text, a number or true and false', async () => {
    const { last, user } = open(hook({ id: 'a', uses: 'notify.send', if: { field: 'event.body.level', is: '5' } }));
    await user.click(screen.getByRole('button', { name: /level is ?5/ }));
    await user.click(screen.getByRole('combobox', { name: 'Compared as' }));
    await user.click(await screen.findByRole('option', { name: 'Number' }));
    expect(last().steps[0]!.if).toEqual({ field: 'event.body.level', is: 5 });
  });

  it('says that a value of the run cannot be compared with', () => {
    open(hook({ id: 'a', uses: 'notify.send', if: { field: 'event.name', is: '{{ event.body.x }}' } }));
    expect(screen.getByText(/cannot compare with a value of the run/)).toBeInTheDocument();
  });

  it('offers the keys the last webhook call had', async () => {
    const samples = { label: 'run', values: { 'event.body': { commonLabels: { severity: 'critical' } } } };
    const { last, user } = open(hook({ id: 'a', uses: 'notify.send', if: { field: '', is: '' } }), 'steps[0]', { samples });
    await user.click(screen.getByRole('button', { name: 'Choose a field' }));
    await user.type(await screen.findByRole('textbox', { name: 'Search fields' }), 'severity');
    await user.click(await screen.findByRole('button', { name: 'Use event.body.commonLabels.severity' }));
    expect(last().steps[0]!.if).toEqual({ field: 'event.body.commonLabels.severity', is: '' });
  });
});

describe('problems', () => {
  const messages = () => screen.getAllByText(/^Problem /).map((e) => e.textContent);

  it('shows what no control claims at the top, and the rest at its control', () => {
    open(hook({ id: 'a', uses: 'agent.run' }), 'steps[0]', {
      problems: [
        { path: 'steps[0].with', message: 'Problem of the whole.' },
        { path: 'steps[0].with.prompt', message: 'Problem of the prompt.' },
        { path: 'steps[0].with.odd', message: 'Problem of an unknown input.' },
        { path: 'steps[0].if.field', message: 'Problem of the condition.' },
      ],
    });
    expect(messages()).toHaveLength(4);
    expect(screen.getAllByRole('alert').filter((a) => a.getAttribute('data-slot') === 'alert').map((a) => a.textContent)).toEqual(['Problem of the whole.', 'Problem of an unknown input.']);
  });

  it('shows those of a branch case, a lane, a stop condition and a wait case', () => {
    const cases = { id: 'b', branch: { cases: [{ name: 'c', if: { field: '', is: '' }, steps: [] }] } };
    open(hook(cases), 'steps[0]', { problems: [{ path: 'steps[0].branch.cases[0].if.field', message: 'Problem one.' }, { path: 'steps[0].branch.cases[0].steps', message: 'Problem two.' }] });
    expect(within(screen.getByRole('group', { name: 'Case c' })).getAllByText(/^Problem /)).toHaveLength(2);
  });

  it.each([
    ['parallel.lanes[1].steps', { id: 'x', parallel: { lanes: [{ name: 'a', steps: [] }, { name: 'b', steps: [] }] } }],
    ['repeat.until.field', { id: 'x', repeat: { max: 1, until: { field: 'a', is: 1 }, steps: [] } }],
    ['repeat.steps', { id: 'x', repeat: { max: 1, steps: [] } }],
    ['wait.for', { id: 'x', wait: { for: {}, timeout: '1d' } }],
    ['wait.for.ok[0].event', { id: 'x', wait: { for: { ok: [{ event: 'dashboard.answered' }] }, timeout: '1d' } }],
    ['wait.for.ok', { id: 'x', wait: { for: { ok: [] }, timeout: '1d' } }],
    ['wait.on_timeout', { id: 'x', wait: { for: {}, timeout: '1d' } }],
  ] as [string, WorkflowStep][])('shows one at %s once', (field, step) => {
    open(hook(step), 'steps[0]', { problems: [{ path: `steps[0].${field}`, message: 'Problem here.' }] });
    expect(messages()).toEqual(['Problem here.']);
  });
});

describe('undo steps', () => {
  it('gives typing in a name, a command and a condition a key of its own, and adding a case none', async () => {
    const { edits, user } = open(hook({ id: 'b', branch: { cases: [{ name: 'c', if: { field: 'event.name', is: 'a' }, steps: [] }] } }));
    set(screen.getByRole('textbox', { name: 'Case name' }), 'cd');
    expect(edits.at(-1)!.key).toBe('steps[0]:case:0:name');
    await user.click(screen.getByRole('button', { name: 'Add a case' }));
    expect(edits.at(-1)!.key).toBeUndefined();
  });

  it('does so for a lane and the command and logins of a wait', async () => {
    const { edits, user } = open(hook({ id: 'w', wait: { for: { ok: [{ command: 'go', from: ['al'] }] }, timeout: '1d' } }));
    set(screen.getByRole('textbox', { name: 'Command' }), 'gone');
    expect(edits.at(-1)!.key).toBe('for:steps[0]:ok:0:command');
    set(screen.getByRole('textbox', { name: 'ok 1 login 1' }), 'alice');
    expect(edits.at(-1)!.key).toBe('for:steps[0]:ok:0:from');
    await user.click(within(screen.getByRole('group', { name: 'ok 1 login' })).getByRole('button', { name: 'Add' }));
    expect(edits.at(-1)!.key).toBeUndefined();
  });
});

describe('only by the author', () => {
  const issues = (match: Record<string, string>): WorkflowDefinition => ({
    name: 'n',
    triggers: [{ repository: { repositories: [], events: [{ event: 'issue.opened' }] } }],
    steps: [{ id: 'w', wait: { for: { ok: [match] }, timeout: '1d' } }],
  });

  it('narrows a comment, and goes when another event is chosen', async () => {
    const { last, user } = open(issues({ event: 'comment.created' }));
    await user.click(screen.getByRole('switch', { name: /^Only from the person who opened it/ }));
    expect(last().steps[0]!.wait!.for).toEqual({ ok: [{ event: 'comment.created', by: 'item_author' }] });
    await user.click(screen.getByRole('combobox', { name: 'Event' }));
    await user.click(await screen.findByRole('option', { name: 'Issue closed' }));
    expect(last().steps[0]!.wait!.for).toEqual({ ok: [{ event: 'issue.closed' }] });
  });

  it('is not offered for a command or another event', () => {
    open(issues({ command: 'go' }));
    expect(screen.queryByRole('switch', { name: /^Only from the person who opened it/ })).toBeNull();
  });
});
