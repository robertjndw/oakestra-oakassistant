import { fireEvent, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { sample } from '../../../test/designer';
import { Harness, pick, render, stubFlowDom } from '../../../test/designer-harness';
import type { Workflow, WorkflowDefinition } from '../../api/types';

stubFlowDom();

const base = (): WorkflowDefinition => ({
  name: 'Forms',
  triggers: [{ id: 'hook', event: 'webhook.received', with: { secret_name: 'x' }, vendor: { keep: 1 } }],
  steps: [
    { id: 'look', uses: 'agent.run', ui: { x: 1 }, with: { prompt: 'Look', paths: ['a'], output: { urgent: 'boolean' }, env: { A: '1' } } },
    { id: 'tell', uses: 'notify.send', with: { text: 'Hi' } },
    { id: 'sort', uses: 'triage.run', with: { label_allowlist: ['a'], label_instructions: { A: '1' }, needs_info_label: 'needs-info' } },
    { id: 'who', uses: 'forge.assign', with: { assignees: ['alice'] } },
  ],
});

/** Renders the designer and returns what the last edit produced. */
function open(def: WorkflowDefinition = base(), readOnly = false) {
  const seen: WorkflowDefinition[] = [];
  render(<Harness initial={def} readOnly={readOnly} onChange={(d) => seen.push(d)} />);
  const last = () => seen[seen.length - 1]!;
  return { seen, last, user: userEvent.setup() };
}

const choose = async (user: ReturnType<typeof userEvent.setup>, name: string, option: string | RegExp) => {
  await user.click(screen.getByRole('combobox', { name }));
  await user.click(await screen.findByRole('option', { name: option }));
};

describe('forms from the catalog', () => {
  it('edits text, and leaves the key out when an optional input is cleared', async () => {
    const { last, user } = open();
    await pick('Agent look, runs in its own container');
    const prompt = screen.getByRole('textbox', { name: /^Prompt/ });
    expect(prompt).toHaveValue('Look');
    await user.type(prompt, ' well');
    expect(last().steps[0]!.with!.prompt).toBe('Look well');
    await user.clear(prompt);
    expect(last().steps[0]!.with).not.toHaveProperty('prompt');
    // The keys the form does not know are untouched.
    expect(last().steps[0]!.ui).toEqual({ x: 1 });
    expect(last().triggers[0]).toEqual(base().triggers[0]);
  });

  it('picks from an enum and goes back to the default with the empty choice', async () => {
    const { last, user } = open();
    await pick('Agent look, runs in its own container');
    await choose(user, 'Workspace', 'none');
    expect(last().steps[0]!.with!.workspace).toBe('none');
    await choose(user, 'Workspace', /^Default/);
    expect(last().steps[0]!.with).not.toHaveProperty('Workspace');
  });

  it('keeps numbers numeric, within the catalog bounds', async () => {
    const { last, user } = open();
    await pick('Triage issue sort, runs in its own container');
    const n = screen.getByRole('spinbutton', { name: /Max labels/ });
    expect(n).toHaveAttribute('min', '0');
    expect(n).toHaveAttribute('max', '10');
    await user.type(n, '7');
    expect(last().steps[2]!.with!.max_labels).toBe(7);
    await user.clear(n);
    expect(last().steps[2]!.with).not.toHaveProperty('max_labels');
  });

  it('writes a boolean as true and false', async () => {
    const { last, user } = open();
    await pick('Assign who');
    await user.click(screen.getByRole('switch', { name: /^Only if unassigned/ }));
    // The catalog's default is on, so the first click writes the opposite.
    expect(last().steps[3]!.with!.only_if_unassigned).toBe(false);
    await user.click(screen.getByRole('switch', { name: /^Only if unassigned/ }));
    expect(last().steps[3]!.with!.only_if_unassigned).toBe(true);
  });

  it('edits a list of text', async () => {
    const { last, user } = open();
    await pick('Assign who');
    const group = screen.getByRole('group', { name: 'Assignees' });
    await user.click(within(group).getByRole('button', { name: 'Add' }));
    await user.type(within(group).getByRole('textbox', { name: 'Assignees 2' }), 'bob');
    expect(last().steps[3]!.with!.assignees).toEqual(['alice', 'bob']);
    await user.click(within(group).getByRole('button', { name: 'Remove Assignees 1' }));
    expect(last().steps[3]!.with!.assignees).toEqual(['bob']);
  });

  it('picks labels for the inputs that take them, one or several, instead of asking for text', async () => {
    const { last, user } = open();
    await pick('Triage issue sort, runs in its own container');
    const several = screen.getByRole('group', { name: 'Label allowlist' });
    expect(within(several).getByText('a')).toBeInTheDocument();
    expect(within(several).getByRole('button', { name: 'Add or remove' })).toBeInTheDocument();
    expect(screen.queryByRole('textbox', { name: /^Label allowlist/ })).toBeNull();
    await user.click(within(several).getByRole('button', { name: 'Remove a' }));
    expect(last().steps[2]!.with).not.toHaveProperty('label_allowlist');
    // One label is a select showing the chosen one; there is no free text box for it.
    expect(screen.getByRole('button', { name: /Needs info label/ })).toHaveTextContent('needs-info');
    expect(screen.queryByRole('textbox', { name: /Needs info label/ })).toBeNull();
  });

  it('edits a map and the fields of the agent result, keeping their order', async () => {
    const { last, user } = open();
    await pick('Triage issue sort, runs in its own container');
    const env = screen.getByRole('group', { name: 'Label instructions' });
    await user.click(within(env).getByRole('button', { name: 'Add' }));
    expect(Object.keys(last().steps[2]!.with!.label_instructions as object)).toEqual(['A', 'field_2']);
    await user.type(within(env).getByRole('textbox', { name: 'Label instructions value 1' }), '2');
    expect(last().steps[2]!.with!.label_instructions).toMatchObject({ A: '12' });

    await pick('Agent look, runs in its own container');
    const output = screen.getByRole('group', { name: 'Output' });
    await user.click(within(output).getByRole('button', { name: 'Add' }));
    await choose(user, 'Output type 2', 'integer');
    expect(last().steps[0]!.with!.output).toEqual({ urgent: 'boolean', field_2: 'integer' });
    await user.click(within(output).getByRole('button', { name: 'Remove Output 1' }));
    expect(last().steps[0]!.with!.output).toEqual({ field_2: 'integer' });
  });

  it('keeps an input that holds a template editable as text, whatever its type', async () => {
    const def = base();
    def.steps[2]!.with = { max_labels: '{{ steps.tell.n }}', label_allowlist: '{{ item.labels }}', needs_info_label: '{{ event.body.l }}' };
    def.steps[3]!.with = { only_if_unassigned: '{{ event.body.w }}' };
    def.steps[0]!.with = { prompt: 'x', workspace: '{{ event.body.ws }}' };
    const { last, user } = open(def);
    await pick('Triage issue sort, runs in its own container');
    expect(screen.queryByRole('spinbutton', { name: /Max labels/ })).toBeNull();
    const n = screen.getByRole('textbox', { name: /Max labels/ });
    expect(n).toHaveValue('{{ steps.tell.n }}');
    await user.type(n, ' ');
    expect(last().steps[2]!.with!.max_labels).toBe('{{ steps.tell.n }} ');
    expect(screen.getByRole('textbox', { name: /^Label allowlist/ })).toHaveValue('{{ item.labels }}');
    expect(screen.getByRole('textbox', { name: /^Needs info label/ })).toHaveValue('{{ event.body.l }}');
    await pick('Assign who');
    expect(screen.getByRole('textbox', { name: /^Only if unassigned/ })).toHaveValue('{{ event.body.w }}');
    await pick('Triage issue sort, runs in its own container');
    await pick('Agent look, runs in its own container');
    expect(screen.getByRole('textbox', { name: /^Workspace/ })).toHaveValue('{{ event.body.ws }}');
  });

  it('shows what a form cannot represent as it is, and never changes it', async () => {
    const def = base();
    def.steps[0]!.with = { prompt: 'x', tools: { odd: true }, extra_input: [1, 2] };
    const { seen } = open(def);
    await pick('Agent look, runs in its own container');
    expect(screen.getByRole('group', { name: 'Tools' })).toHaveTextContent('"odd": true');
    expect(screen.getByRole('group', { name: 'extra_input' })).toHaveTextContent('The step type does not list this input');
    expect(seen).toHaveLength(0);
  });
});

describe('value picker', () => {
  it('inserts a reference to an earlier step, with its type, and is not offered for a literal input', async () => {
    const { last, user } = open();
    await pick('Send a message tell');
    await user.click(screen.getByRole('button', { name: 'Insert a value into Text' }));
    const list = await screen.findByRole('region', { name: 'Agent (look)' });
    await user.click(within(list).getByRole('button', { name: 'Expand steps.look.output' }));
    expect(within(list).getByRole('button', { name: 'Insert steps.look.output.urgent' }).parentElement).toHaveTextContent('yes or no');
    // The agent does not edit files, so it gives no changes to read.
    expect(within(list).queryByRole('button', { name: 'Insert steps.look.changes' })).toBeNull();
    expect(screen.queryByRole('region', { name: /\(tell\)/ })).toBeNull();
    await user.click(within(list).getByRole('button', { name: 'Insert steps.look.output.urgent' }));
    expect(last().steps[1]!.with!.text).toMatch(/\{\{ steps\.look\.output\.urgent \}\}/);

    await pick('Agent look, runs in its own container');
    expect(screen.queryByRole('button', { name: 'Insert a value into Repository' })).toBeNull();
    expect(screen.getByRole('button', { name: 'Insert a value into Prompt' })).toBeInTheDocument();
  });

  it('puts a reference into text as a template', async () => {
    const { last, user } = open();
    await pick('Send a message tell');
    await user.click(screen.getByRole('button', { name: 'Insert a value into Text' }));
    await user.type(await screen.findByRole('textbox', { name: 'Search values' }), 'event.name');
    await user.click(await screen.findByRole('button', { name: 'Insert event.name' }));
    expect(last().steps[1]!.with!.text).toContain('{{ event.name }}');
  });
});

describe('ids', () => {
  it('renames a step and the references to it on Enter, and says why an id is refused', async () => {
    const { last, user } = open();
    await pick('Agent look, runs in its own container');
    const id = screen.getByRole('textbox', { name: 'Id' });
    await user.clear(id);
    await user.type(id, 'scan');
    // Nothing is renamed while the id is being typed.
    expect(screen.getByRole('textbox', { name: 'Id' })).toHaveValue('scan');
    expect(last()).toBeUndefined();
    await user.type(id, '{Enter}');
    expect(last().steps[0]!.id).toBe('scan');
    expect(last().steps[1]!.with!.text).toBe('Hi');
    await user.clear(id);
    await user.type(id, 'Bad Id{Enter}');
    expect(screen.getByText(/lowercase letters/)).toBeInTheDocument();
    expect(last().steps[0]!.id).toBe('scan');
    await user.clear(id);
    await user.type(id, 'tell{Enter}');
    expect(screen.getByText('Another step or trigger already has this id.')).toBeInTheDocument();
    expect(last().steps[0]!.id).toBe('scan');
  });

  it('commits on blur and restores the old id on Escape', async () => {
    const { last, user } = open();
    await pick('Agent look, runs in its own container');
    const id = screen.getByRole('textbox', { name: 'Id' });
    await user.clear(id);
    await user.type(id, 'other');
    await user.type(id, '{Escape}');
    expect(id).toHaveValue('look');
    expect(last()).toBeUndefined();
    await user.clear(id);
    await user.type(id, 'other');
    await user.tab();
    expect(last().steps[0]!.id).toBe('other');
  });

  it('rewrites the references of other steps when the id changes', async () => {
    const def = base();
    def.steps[1]!.with = { text: 'Found {{ steps.look.summary }}' };
    const { last, user } = open(def);
    await pick('Agent look, runs in its own container');
    const id = screen.getByRole('textbox', { name: 'Id' });
    await user.clear(id);
    await user.type(id, 'x{Enter}');
    expect(last().steps[1]!.with!.text).toBe('Found {{ steps.x.summary }}');
  });
});

describe('conditions', () => {
  it('builds a check from the tree, a group and a negation, and takes them apart', async () => {
    const { last, user } = open();
    await pick('Agent look, runs in its own container');
    await user.click(screen.getByRole('button', { name: 'Add a condition' }));
    expect(last().steps[0]!.if).toEqual({ field: '', is: '' });
    // A new check opens the field list by itself.
    await user.type(await screen.findByRole('textbox', { name: 'Search fields' }), 'delivery');
    await user.click(await screen.findByRole('button', { name: 'Use event.delivery' }));
    expect(last().steps[0]!.if).toEqual({ field: 'event.delivery', is: '' });
    // The field is text, so what reads as a boolean stays text.
    await user.type(screen.getByRole('textbox', { name: 'Value' }), 'true');
    expect(last().steps[0]!.if).toEqual({ field: 'event.delivery', is: 'true' });
    await choose(user, 'Comparison', 'is not');
    expect(last().steps[0]!.if).toEqual({ not: { field: 'event.delivery', is: 'true' } });
    expect(screen.getByRole('group', { name: 'Run only if' })).toHaveTextContent('delivery is not true');
    await choose(user, 'Comparison', 'is one of');
    await user.type(screen.getByRole('textbox', { name: 'Value 1' }), '3');
    expect(last().steps[0]!.if).toEqual({ field: 'event.delivery', in: ['3'] });
    await choose(user, 'Comparison', 'does not exist');
    expect(last().steps[0]!.if).toEqual({ not: { field: 'event.delivery', exists: true } });
    // A second condition puts a group around both; the word between them switches the whole group.
    await user.click(screen.getByRole('button', { name: 'Condition' }));
    expect(last().steps[0]!.if).toEqual({ all: [{ not: { field: 'event.delivery', exists: true } }, { field: '', is: '' }] });
    await user.keyboard('{Escape}');
    await user.click(screen.getByRole('button', { name: 'Joined by and. Change to or' }));
    expect(last().steps[0]!.if).toEqual({ any: [{ not: { field: 'event.delivery', exists: true } }, { field: '', is: '' }] });
    await user.click(screen.getAllByRole('button', { name: 'Group' })[0]!);
    await user.keyboard('{Escape}');
    const group = screen.getByRole('group', { name: 'All of' });
    await user.click(within(group).getByRole('button', { name: 'Negate' }));
    expect((last().steps[0]!.if as { any: unknown[] }).any[2]).toEqual({ not: { all: [{ field: '', is: '' }] } });
    await user.click(screen.getByRole('button', { name: 'Remove this group' }));
    await user.click(screen.getAllByRole('button', { name: 'Remove this condition' })[1]!);
    await user.click(screen.getByRole('button', { name: 'Remove this condition' }));
    expect(last().steps[0]).not.toHaveProperty('if');
  });

  it('offers a question for the model only in the workflow own condition', async () => {
    const { last, user } = open();
    await pick('Agent look, runs in its own container');
    await user.click(screen.getByRole('button', { name: 'Add a condition' }));
    await user.keyboard('{Escape}');
    expect(screen.getByRole('button', { name: 'Condition' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Question' })).toBeNull();
    // Nothing selected: the workflow itself.
    fireEvent.click(document.querySelector('.react-flow__pane')!);
    await user.click(await screen.findByRole('button', { name: 'Add a condition' }));
    await user.keyboard('{Escape}');
    await user.click(screen.getByRole('button', { name: 'Question' }));
    await user.type(screen.getByRole('textbox', { name: 'Question' }), 'Is it a bug?');
    expect(last().if).toEqual({ all: [{ field: '', is: '' }, { ask: 'Is it a bug?' }] });
    await user.click(screen.getAllByRole('button', { name: 'Remove this condition' })[0]!);
    expect(last().if).toEqual({ all: [{ ask: 'Is it a bug?' }] });
  });

  it('shows a condition with a shape it cannot edit as it is', async () => {
    const def = base();
    def.steps[0]!.if = { field: 'a', is: 1, exists: true };
    const { seen } = open(def);
    await pick(/^Agent look/);
    expect(screen.getByRole('group', { name: 'Condition' })).toHaveTextContent('"exists": true');
    expect(seen).toHaveLength(0);
  });

  it('takes a condition that is null for none, so a case can be given one', async () => {
    const def = base();
    def.steps = [{ id: 'route', branch: { cases: [{ name: 'urgent', if: null as never, steps: [] }] } }];
    const { last, user } = open(def);
    await pick('If / else route');
    await user.click(within(screen.getByRole('group', { name: 'Case urgent' })).getByRole('button', { name: 'Add a condition' }));
    expect(last().steps[0]!.branch!.cases[0]!.if).toEqual({ field: '', is: '' });
  });
});

describe('containers', () => {
  it('adds, renames, reorders and removes the cases of a branch', async () => {
    const { last, user } = open(sample());
    await pick('If / else route');
    await user.click(screen.getByRole('button', { name: 'Add a case' }));
    expect(last().steps[1]!.branch!.cases.map((c) => c.name)).toEqual(['urgent', 'normal', 'case_3']);
    const name = screen.getAllByRole('textbox', { name: 'Case name' })[2]!;
    await user.clear(name);
    await user.type(name, 'late');
    expect(last().steps[1]!.branch!.cases[2]!.name).toBe('late');
    await user.click(screen.getByRole('button', { name: 'Move case late up' }));
    expect(last().steps[1]!.branch!.cases.map((c) => c.name)).toEqual(['urgent', 'late', 'normal']);
    // Another case with the same name is flagged.
    await user.clear(screen.getAllByRole('textbox', { name: 'Case name' })[1]!);
    await user.type(screen.getAllByRole('textbox', { name: 'Case name' })[1]!, 'urgent');
    expect(screen.getAllByText('Another one has this name.').length).toBeGreaterThan(0);
    await user.click(screen.getAllByRole('button', { name: 'Remove case urgent' })[0]!);
    expect(screen.getByRole('alertdialog')).toHaveTextContent('Its 2 steps are removed');
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Remove' }));
    expect(last().steps[1]!.branch!.cases).toHaveLength(2);
    expect(last().steps[1]!.ui).toEqual({ tone: 'alert' });
  });

  it('adds, renames and removes the lanes of a parallel block', async () => {
    const { last, user } = open(sample());
    await pick('Parallel both');
    await user.click(screen.getByRole('button', { name: 'Add a lane' }));
    expect(last().steps[2]!.parallel!.lanes.map((l) => l.name)).toEqual(['a', 'b', 'lane_3']);
    const name = screen.getAllByRole('textbox', { name: 'Lane name' })[2]!;
    await user.clear(name);
    await user.type(name, 'c');
    await user.click(screen.getByRole('button', { name: 'Remove lane c' }));
    expect(last().steps[2]!.parallel!.lanes.map((l) => l.name)).toEqual(['a', 'b']);
  });

  it('edits the maximum of a repeat', async () => {
    const { last } = open(sample());
    await pick('Repeat loop');
    const max = screen.getByRole('spinbutton', { name: /^Max/ });
    fireEvent.change(max, { target: { value: '5' } });
    expect(last().steps[3]!.repeat!.max).toBe(5);
    expect(last().steps[3]!.repeat!.until).toEqual({ field: 'steps.check.done', is: true });
  });
});

describe('triggers and the workflow', () => {
  it('edits the id of a trigger and keeps the trigger keys it does not know', async () => {
    const { last, user } = open();
    await pick('Webhook trigger');
    const id = screen.getByRole('textbox', { name: 'Id' });
    await user.type(id, '2');
    expect(last().triggers[0]).toEqual({ id: 'hook2', event: 'webhook.received', with: { secret_name: 'x' }, vendor: { keep: 1 } });
    await user.click(screen.getByRole('button', { name: 'Delete this trigger' }));
    expect(last().triggers).toEqual([]);
  });

  it('edits the name, how runs overlap and the unknown keys survive', async () => {
    const def = base();
    def.extra_key = { a: 1 };
    const { last, user } = open(def);
    const name = screen.getByRole('textbox', { name: 'Name' });
    await user.clear(name);
    await user.type(name, 'Renamed');
    expect(last().name).toBe('Renamed');
    // A workflow without an item runs everything it is called for, so allow is what it shows until told otherwise.
    expect(screen.getByRole('combobox', { name: 'When a run is already going' })).toHaveTextContent('Run both');
    expect(screen.queryByRole('combobox', { name: 'One run per' })).toBeNull();
    await choose(user, 'When a run is already going', 'Skip the new run');
    expect(last().if_running).toBe('skip');
    expect(last().extra_key).toEqual({ a: 1 });
    expect(last().steps).toEqual(base().steps);
  });
});

describe('repeat maximum', () => {
  it('stays empty with a message when cleared, and never writes a number nobody typed', async () => {
    const { last } = open(sample());
    await pick('Repeat loop');
    const max = screen.getByRole('spinbutton', { name: /^Max/ });
    fireEvent.change(max, { target: { value: '' } });
    expect(max).toHaveValue(null);
    expect(screen.getByText('Enter how many rounds, from 1 to 100.')).toBeInTheDocument();
    expect(last().steps[3]!.repeat).not.toHaveProperty('max');
    expect(last().steps[3]!.repeat!.until).toEqual({ field: 'steps.check.done', is: true });
  });
});

const waiting = (): WorkflowDefinition => ({
  name: 'Waits',
  triggers: [{ repository: { repositories: [], events: [{ command: 'fix', on: 'issue' }] } }],
  cancel_on: { stopped: [{ command: 'stop' }] },
  steps: [
    { id: 'plan', uses: 'agent.run', with: { prompt: 'Plan' } },
    { id: 'hold', wait: { for: { approved: [{ command: 'approve', early: true, future: { keep: 1 } }, { event: 'comment.thumbs_up', of: 'plan' }], changed: [{ event: 'pull.feedback', of: 'plan' }] }, timeout: '7d', on_timeout: 'continue' } },
  ],
});

describe('wait cases', () => {
  it('edits the matchers of a case and keeps the keys it does not know', async () => {
    const { last, user } = open(waiting());
    await pick('Wait hold');
    const early = screen.getByRole('switch', { name: /Count a command that came while the run was busy/ });
    expect(early).toBeChecked();
    await user.click(early);
    expect(last().steps[1]!.wait!.for.approved![0]).toEqual({ command: 'approve', future: { keep: 1 } });
    const command = screen.getByRole('textbox', { name: 'Command' });
    await user.clear(command);
    await user.type(command, 'go');
    expect(last().steps[1]!.wait!.for.approved![0]).toMatchObject({ command: 'go' });
    // Timeout and what happens when it passes stay as they were.
    expect(last().steps[1]!.wait).toMatchObject({ timeout: '7d', on_timeout: 'continue' });
  });

  it('asks for the step to watch on an event that is found by watching, and lists only earlier steps', async () => {
    const def = waiting();
    def.steps[1]!.wait!.for.changed = [{ event: 'pull.feedback' }];
    const { last, user } = open(def);
    await pick('Wait hold');
    expect(screen.getByText('Choose the step to watch.')).toBeInTheDocument();
    await user.click(screen.getAllByRole('combobox', { name: 'Step to watch' }).at(-1)!);
    expect(screen.getAllByRole('option').map((o) => o.textContent)).toEqual(expect.arrayContaining(['plan']));
    expect(screen.queryByRole('option', { name: 'hold' })).not.toBeInTheDocument();
    await user.click(await screen.findByRole('option', { name: 'plan' }));
    expect(last().steps[1]!.wait!.for.changed).toEqual([{ event: 'pull.feedback', of: 'plan' }]);
  });

  it('offers events that happen on an item only, adds and removes cases and matchers', async () => {
    const { last, user } = open(waiting());
    await pick('Wait hold');
    await user.click(screen.getAllByRole('combobox', { name: /kind$/ })[0]!);
    await user.keyboard('{Escape}');
    await user.click(screen.getAllByRole('combobox', { name: 'Event' })[0]!);
    const options = screen.getAllByRole('option').map((o) => o.textContent);
    expect(options).toContain('Thumbs-up on a comment');
    expect(options).not.toContain('Webhook');
    expect(options).not.toContain('Schedule');
    await user.keyboard('{Escape}');
    await user.click(screen.getByRole('button', { name: 'Add a case' }));
    expect(Object.keys(last().steps[1]!.wait!.for)).toEqual(['approved', 'changed', 'case_3']);
    await user.click(screen.getByRole('button', { name: 'Add an event or command to approved' }));
    expect(last().steps[1]!.wait!.for.approved).toHaveLength(3);
    await user.click(screen.getByRole('button', { name: 'Remove case case_3' }));
    expect(Object.keys(last().steps[1]!.wait!.for)).toEqual(['approved', 'changed']);
  });

  it('renames a case in place on Enter and refuses a taken or reserved name', async () => {
    const { last, user } = open(waiting());
    await pick('Wait hold');
    const name = screen.getByDisplayValue('approved');
    await user.clear(name);
    await user.type(name, 'changed{Enter}');
    expect(screen.getByText('Another case has this name.')).toBeInTheDocument();
    await user.clear(name);
    await user.type(name, 'timeout{Enter}');
    expect(screen.getByText(/timeout is the outcome of the wait running out/)).toBeInTheDocument();
    expect(last()).toBeUndefined();
    await user.clear(name);
    await user.type(name, 'granted{Enter}');
    expect(Object.keys(last().steps[1]!.wait!.for)).toEqual(['granted', 'changed']);
  });

  it('shows a wait whose cases it cannot represent as they are', async () => {
    const def = waiting();
    (def.steps[1]!.wait as unknown as { for: unknown }).for = { odd: [{ event: 'a', command: 'b' }] };
    open(def);
    await pick('Wait hold');
    expect(screen.getByRole('group', { name: 'Events it waits for' })).toHaveTextContent('Change it in the YAML view');
  });

  it('edits the workflow-level cancel_on', async () => {
    const { last, user } = open(waiting());
    expect(screen.getByRole('group', { name: 'Cancel the run when' })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Remove case stopped' }));
    expect(last()).not.toHaveProperty('cancel_on');
  });
});

const settingsOf = (d: WorkflowDefinition) => d.settings as Record<string, unknown>;

describe('settings declarations', () => {
  it('adds, edits, renames and removes a setting', async () => {
    const def = base();
    const keep = { value: 3, type: 'integer', label: 'Keep', max: 9, vendor: 1 };
    def.settings = { keep_me: keep };
    const { last, user } = open(def);
    await user.click(screen.getByRole('button', { name: 'Add a setting' }));
    expect(last().settings).toEqual({ keep_me: keep, setting_2: false });
    const label = screen.getAllByRole('textbox', { name: 'Setting label' })[1]!;
    await user.type(label, 'Be careful');
    expect(settingsOf(last()).setting_2).toEqual({ value: false, type: 'boolean', label: 'Be careful' });
    const name = screen.getAllByRole('textbox', { name: 'Setting name' })[1]!;
    await user.clear(name);
    await user.type(name, 'careful{Enter}');
    expect(Object.keys(settingsOf(last()))).toEqual(['keep_me', 'careful']);
    // What the form does not know about the other setting is untouched.
    expect(settingsOf(last()).keep_me).toEqual(keep);
    await user.click(screen.getByRole('button', { name: 'Remove setting careful' }));
    expect(last().settings).toEqual({ keep_me: keep });
    await user.click(screen.getByRole('button', { name: 'Remove setting keep_me' }));
    expect(last()).not.toHaveProperty('settings');
  });

  it('changes the type and writes a number setting with its bounds', async () => {
    const def = base();
    def.settings = { rounds: 3 };
    const { last, user } = open(def);
    await user.type(screen.getByRole('spinbutton', { name: 'Largest' }), '9');
    expect(settingsOf(last()).rounds).toEqual({ value: 3, type: 'number', max: 9 });
    await choose(user, 'Setting type', 'Yes or no');
    // A boolean with no other keys is what an author writes as its value alone.
    expect(settingsOf(last()).rounds).toBe(false);
  });

  it('renames a setting and every reference to it, and the field follows an undo', async () => {
    const def = base();
    def.settings = { rounds: 3 };
    def.steps[0]!.with!.prompt = 'At most {{ settings.rounds }} rounds';
    const { last, user } = open(def);
    const name = screen.getByRole('textbox', { name: 'Setting name' });
    await user.clear(name);
    await user.type(name, 'tries{Enter}');
    expect(settingsOf(last())).toEqual({ tries: 3 });
    expect(last().steps[0]!.with!.prompt).toBe('At most {{ settings.tries }} rounds');
    await user.click(screen.getByRole('button', { name: 'Undo' }));
    expect(screen.getByRole('textbox', { name: 'Setting name' })).toHaveValue('rounds');
  });

  it('lets a number setting be emptied to type another, without writing 0', async () => {
    const def = base();
    def.settings = { rounds: 3 };
    const { seen, user } = open(def);
    const value = screen.getByRole('spinbutton', { name: /rounds/i });
    await user.clear(value);
    expect(value).toHaveValue(null);
    expect(seen).toHaveLength(0);
    await user.type(value, '7');
    expect(settingsOf(seen.at(-1)!).rounds).toBe(7);
  });

  it('refuses a bad or taken name inline and leaves the settings alone', async () => {
    const def = base();
    def.settings = { a: 1, b: 2 };
    const { last, user } = open(def);
    const name = screen.getAllByRole('textbox', { name: 'Setting name' })[0]!;
    await user.clear(name);
    await user.type(name, 'b{Enter}');
    expect(screen.getByText('Another setting has this name.')).toBeInTheDocument();
    await user.clear(name);
    await user.type(name, 'Bad Name{Enter}');
    expect(screen.getByText(/lowercase letters/)).toBeInTheDocument();
    expect(last()).toBeUndefined();
  });

  it('is read-only for people who cannot edit', () => {
    const def = base();
    def.settings = { a: 1 };
    open(def, true);
    expect(screen.queryByRole('button', { name: 'Add a setting' })).not.toBeInTheDocument();
  });
});

describe('workflow.call', () => {
  const wf = (name: string, triggers: WorkflowDefinition['triggers'], id = name): Workflow => ({
    id,
    name,
    description: '',
    enabled: true,
    version: 1,
    definition: { name, triggers, steps: [] },
    repositories: [],
    repository_ids: [],
    created_at: 0,
    updated_at: 0,
  });
  const form = {
    event: 'manual.started',
    with: { fields: { title: { type: 'text', label: 'Title', required: true }, level: { type: 'choice', enum: ['low', 'high'] }, count: { type: 'integer', min: 1 } } },
  };
  const workflows = [wf('Tell the team', [form]), wf('Hooked', [{ event: 'webhook.received' }]), wf('Calls', [{ event: 'manual.started' }]), wf('Empty form', [{ event: 'manual.started' }])];
  const caller = (call: Record<string, unknown> = { workflow: 'Tell the team' }): WorkflowDefinition => ({
    name: 'calls',
    triggers: [{ id: 'hook', event: 'webhook.received', with: { secret_name: 'x' } }],
    steps: [{ id: 'go', uses: 'workflow.call', with: call as never }],
  });
  const openCall = (def: WorkflowDefinition) => {
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={def} onChange={(d) => seen.push(d)} />, { 'GET /v1/workflows': () => workflows });
    return { last: () => seen[seen.length - 1]!, user: userEvent.setup() };
  };

  it('lists only the workflows with a form, not the one being edited, and one row per field', async () => {
    const { user } = openCall({ ...caller(), name: 'Calls' });
    await pick('Call workflow go');
    await user.click(await screen.findByRole('combobox', { name: 'Workflow' }));
    const names = (await screen.findAllByRole('option')).map((o) => o.textContent);
    expect(names).toEqual(['Tell the team', 'Empty form']);
    await user.keyboard('{Escape}');
    expect(await screen.findByRole('textbox', { name: /^Title/ })).toBeInTheDocument();
    expect(screen.getByRole('combobox', { name: 'Level' })).toBeInTheDocument();
    expect(screen.getByRole('spinbutton', { name: /^Count/ })).toBeInTheDocument();
  });

  it('writes with.inputs.<field>, drops the key when it is cleared and types the values', async () => {
    const { last, user } = openCall(caller());
    await pick('Call workflow go');
    const title = await screen.findByRole('textbox', { name: /^Title/ });
    await user.type(title, 'Hi');
    expect(last().steps[0]!.with).toEqual({ workflow: 'Tell the team', inputs: { title: 'Hi' } });
    await choose(user, 'Level', 'high');
    await user.type(screen.getByRole('spinbutton', { name: /^Count/ }), '3');
    expect(last().steps[0]!.with!.inputs).toEqual({ title: 'Hi', level: 'high', count: 3 });
    await user.clear(title);
    expect(last().steps[0]!.with!.inputs).toEqual({ level: 'high', count: 3 });
  });

  it('shows a key the form has no field for, and removes it', async () => {
    const { last, user } = openCall(caller({ workflow: 'Tell the team', inputs: { title: 'a', gone: 'b' } }));
    await pick('Call workflow go');
    const stale = await screen.findByRole('group', { name: 'Unknown field gone' });
    expect(stale).toHaveTextContent(/no such field/);
    await user.click(within(stale).getByRole('button', { name: 'Remove gone' }));
    expect(last().steps[0]!.with!.inputs).toEqual({ title: 'a' });
  });

  it('says so when the target is not found or has no fields', async () => {
    const { user } = openCall(caller({ workflow: 'Nowhere' }));
    await pick('Call workflow go');
    expect(await screen.findByText(/server will refuse it/)).toBeInTheDocument();
    await choose(user, 'Workflow', 'Empty form');
    expect(await screen.findByText(/form without fields/)).toBeInTheDocument();
  });
});

describe('pause steps', () => {
  const paused = (): WorkflowDefinition => ({
    name: 'Pause',
    triggers: [{ event: 'manual.started' }],
    steps: [
      { id: 'ask', wait: { for: { approved: [{ command: 'approve' }] }, timeout: '1d' } },
      { id: 'cool_down', delay: '2h' },
      { id: 'later', delay: '{{ settings.hours }}h' },
    ],
  });

  it('makes a case a button on the run page, without a step to watch, and then offers the message', async () => {
    const { last, user } = open(paused());
    await pick('Wait ask');
    expect(screen.queryByRole('textbox', { name: /^Message/ })).not.toBeInTheDocument();
    await choose(user, 'approved 1 kind', "A button on the run's page");
    expect(last().steps[0]!.wait!.for).toEqual({ approved: [{ event: 'dashboard.answered' }] });
    expect(screen.queryByRole('combobox', { name: /Step to watch|On a step/ })).not.toBeInTheDocument();
    await user.type(screen.getByRole('textbox', { name: /^Message/ }), 'Ship it?');
    expect(last().steps[0]!.wait!.message).toBe('Ship it?');
    await user.clear(screen.getByRole('textbox', { name: /^Message/ }));
    expect(last().steps[0]!.wait).not.toHaveProperty('message');
  });

  it('edits a delay as a number and a unit, and says when it is out of bounds', async () => {
    const { last, user } = open(paused());
    await pick('Delay cool_down');
    const amount = screen.getByRole('spinbutton', { name: 'Pause for' });
    expect(amount).toHaveValue(2);
    await user.clear(amount);
    await user.type(amount, '3');
    expect(last().steps[1]!.delay).toBe('3h');
    await choose(user, 'Unit', 'days');
    expect(last().steps[1]!.delay).toBe('3d');
    await user.type(amount, '99');
    expect(last().steps[1]!.delay).toBe('399d');
    expect(screen.getByText('A delay must lie between 1 minute and 365 days.')).toBeInTheDocument();
  });

  it('keeps a delay built from a setting as text', async () => {
    const { seen, user } = open(paused());
    await pick('Delay later');
    expect(screen.getByRole('textbox', { name: 'Pause for' })).toHaveValue('{{ settings.hours }}h');
    expect(screen.queryByRole('spinbutton', { name: 'Pause for' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Reset to 1 hour' })).not.toBeInTheDocument();
    await user.click(screen.getByRole('textbox', { name: 'Pause for' }));
    expect(seen).toEqual([]);
  });
});
