import { fireEvent, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { catalogFixture } from '../../../test/designer';
import { Harness, pick, render, stubFlowDom } from '../../../test/designer-harness';
import type { WorkflowDefinition } from '../../api/types';
import { closeTemplate, openTemplate, placementOf, suggestions } from './template-text';
import { dataAt } from '../data';
import { promptValue } from './prompt-input';

stubFlowDom();

const issues = (over: Partial<WorkflowDefinition> = {}): WorkflowDefinition => ({
  name: 'Assist',
  triggers: [{ repository: { repositories: [], events: [{ event: 'issue.opened' }] } }],
  steps: [
    { id: 'sort', uses: 'triage.run' },
    { id: 'tell', uses: 'forge.comment', with: { body: 'Hi', marker: 'm' } },
  ],
  ...over,
});

function open(def: WorkflowDefinition) {
  const seen: WorkflowDefinition[] = [];
  render(<Harness initial={def} onChange={(d) => seen.push(d)} />);
  return { seen, last: () => seen[seen.length - 1]!, user: userEvent.setup() };
}

const choose = async (user: ReturnType<typeof userEvent.setup>, name: string, option: string | RegExp) => {
  await user.click(screen.getByRole('combobox', { name }));
  await user.click(await screen.findByRole('option', { name: option }));
};

describe('{{ suggestions', () => {
  const catalog = catalogFixture();

  it('finds the open template before the caret and closes it without doubling braces', () => {
    expect(openTemplate('Hi {{ ite', 9)).toEqual({ start: 3, query: 'ite' });
    expect(openTemplate('Hi {{ item.title }} x', 21)).toBeUndefined();
    expect(closeTemplate('Hi {{ ite', 3, 9, 'item.title')).toEqual({ text: 'Hi {{ item.title }}', caret: 19 });
    expect(closeTemplate('{{ ite }} end', 0, 6, 'item.title').text).toBe('{{ item.title }} end');
    expect(placementOf('{{ it', 0, 5)).toBe('whole');
    expect(placementOf('x {{ it', 2, 7)).toBe('text');
  });

  it('offers only what fits where the template goes', () => {
    const groups = dataAt(issues(), catalog, 'steps[1]');
    const text = suggestions(groups, { type: 'string' }, 'text', 'item.').map((n) => n.path);
    expect(text).toContain('item.number');
    expect(text).not.toContain('item.labels');
    // As the whole value of a text input a number is not text.
    expect(suggestions(groups, { type: 'string' }, 'whole', 'item.').map((n) => n.path)).not.toContain('item.number');
    expect(suggestions(groups, { type: 'item' }, 'whole', '').map((n) => n.path)).toContain('item');
  });

  it('opens on {{ in a text field, moves with the arrows, inserts with Enter and closes on Escape alone', async () => {
    const { last, user } = open(issues());
    await pick('Post comment tell');
    const body = screen.getByRole('textbox', { name: /^Body/ });
    await user.click(body);
    // user-event reads { as the start of a key name, so {{ types one brace.
    await user.type(body, ' {{{{ item.ti');
    const list = screen.getByRole('listbox', { name: 'Values to insert' });
    expect(body).toHaveAttribute('aria-controls', list.id);
    const options = within(list).getAllByRole('option');
    expect(options[0]).toHaveTextContent(/^item\.title/);
    expect(options[0]).toHaveAttribute('aria-selected', 'true');
    await user.keyboard('{ArrowDown}');
    expect(body).toHaveAttribute('aria-activedescendant', options[1]!.id);
    await user.keyboard('{ArrowUp}{Enter}');
    expect(last().steps[1]!.with!.body).toBe('Hi {{ item.title }}');
    expect(screen.queryByRole('listbox')).toBeNull();
    await user.type(body, ' {{{{');
    expect(screen.getByRole('listbox')).toBeInTheDocument();
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('listbox')).toBeNull();
    // The step stays selected: the designer did not take the Escape as well.
    expect(screen.getByRole('textbox', { name: 'Id' })).toHaveValue('tell');
  });
});

describe('the prompt', () => {
  const builtIn = catalogFixture().steps.find((s) => s.id === 'triage.run')!.inputs.find((i) => i.name === 'prompt')!.default as string;

  it('stores nothing while it is the built-in text, as the server reads it', () => {
    expect(promptValue(builtIn, builtIn)).toBeUndefined();
    expect(promptValue(`  ${builtIn}\n`, builtIn)).toBeUndefined();
    expect(promptValue('   ', builtIn)).toBeUndefined();
    expect(promptValue('Mine', builtIn)).toBe('Mine');
    expect(promptValue('Mine', undefined)).toBe('Mine');
  });

  it('comes first, shows the built-in prompt, says when it was changed and goes back', async () => {
    const { last, seen, user } = open(issues());
    await pick('Triage issue sort, runs in its own container');
    const fields = screen.getAllByRole('textbox');
    const prompt = screen.getByRole('textbox', { name: /^Prompt/ });
    expect(fields[1]).toBe(prompt);
    expect(prompt).toHaveValue(builtIn);
    // The long default is the value, never repeated in a description.
    expect(screen.queryByText(new RegExp(`Default: "${builtIn.slice(0, 20)}`))).toBeNull();
    expect(seen).toHaveLength(0);
    await user.type(prompt, ' Be brief.');
    expect(last().steps[0]!.with!.prompt).toBe(`${builtIn} Be brief.`);
    expect(screen.getByText('Changed from the built-in prompt.')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Use the built-in prompt' }));
    expect(last().steps[0]).not.toHaveProperty('with');
    expect(prompt).toHaveValue(builtIn);
    await user.clear(prompt);
    expect(prompt).toHaveValue('');
    expect(last().steps[0]).not.toHaveProperty('with');
  });

  it('keeps the rest under More options, which opens by itself on a problem', async () => {
    const def = issues();
    render(<Harness initial={def} problems={[{ path: 'steps[0].with.max_labels', message: 'Too many.' }]} />);
    await pick('Triage issue sort, runs in its own container');
    const more = screen.getByText(/^More options \(\d+\)$/).closest('details')!;
    expect(more).toHaveAttribute('open');
    expect(within(more).getByText('Too many.')).toBeInTheDocument();
  });
});

describe('settings in inputs', () => {
  const withSettings = (): WorkflowDefinition =>
    issues({
      settings: { approve: { value: false, type: 'boolean', label: 'Make the changes' }, depth: { value: 'fast', type: 'choice', label: 'How deep', options: [{ value: 'fast' }, { value: 'thorough' }] } },
      steps: [
        { id: 'sort', uses: 'triage.run', with: { depth: '{{ settings.depth }}' } },
        { id: 'tell', uses: 'forge.comment', with: { body: 'Hi', marker: 'm' } },
      ],
    });

  it('edits a setting in the input that uses it', async () => {
    const { last, user } = open(withSettings());
    await pick('Triage issue sort, runs in its own container');
    await choose(user, 'How deep', /thorough/i);
    expect(last().steps[0]!.with!.depth).toBe('{{ settings.depth }}');
    expect((last().settings as Record<string, { value: unknown }>).depth!.value).toBe('thorough');
    expect(screen.queryByText(/^Shared with/)).toBeNull();
  });

  it('says which other steps share a setting and can give the input a value of its own', async () => {
    const def = withSettings();
    def.steps.push({ id: 'again', uses: 'triage.run', with: { depth: '{{ settings.depth }}' } });
    const { last, user } = open(def);
    await pick('Triage issue sort, runs in its own container');
    expect(screen.getByText(/^Shared with Triage issue\./)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Use a separate value here' }));
    expect(last().steps[0]!.with!.depth).toBe('fast');
    expect(last().steps[2]!.with!.depth).toBe('{{ settings.depth }}');
  });

  it('keeps shared settings on the workflow and leads to the step of the others', async () => {
    const { user } = open(withSettings());
    const settings = screen.getByRole('group', { name: 'Settings' });
    expect(within(settings).getByRole('switch', { name: 'Make the changes' })).toBeInTheDocument();
    expect(within(settings).queryByRole('combobox', { name: 'How deep' })).toBeNull();
    await user.click(within(settings).getByText('Set in a step (1)'));
    await user.click(within(settings).getByRole('button', { name: 'How deep in Triage issue' }));
    expect(screen.getByRole('combobox', { name: 'How deep' })).toBeInTheDocument();
  });

  it('says when a value is out of bounds while it is typed', async () => {
    const def = issues({ settings: { most: { value: 3, type: 'integer', label: 'Most', max: 10 } } });
    def.if = { field: 'item.number', gt: '{{ settings.most }}' };
    const { user } = open(def);
    await user.type(screen.getByRole('spinbutton', { name: 'Most' }), '0');
    await user.type(screen.getByRole('spinbutton', { name: 'Most' }), '0');
    expect(screen.getByText('At most 10.')).toBeInTheDocument();
  });
});

describe('condition fields and values', () => {
  const row = () => within(screen.getByRole('group', { name: 'Run only if' })).getByRole('group', { name: 'Condition' });

  it('reads as text, opens on a click, and offers the comparisons of the field', async () => {
    const def = issues();
    def.steps[1]!.if = { field: 'item.state', is: 'open' };
    const { last, seen, user } = open(def);
    await pick(/^Post comment tell/);
    expect(row()).toHaveTextContent('Issue state is open');
    expect(screen.queryByRole('combobox', { name: 'Comparison' })).toBeNull();
    await user.click(within(row()).getByRole('button', { expanded: false }));
    expect(seen).toHaveLength(0);
    await user.click(screen.getByRole('button', { name: /^Field: item\.state/ }));
    await user.type(await screen.findByRole('textbox', { name: 'Search fields' }), 'labels');
    await user.click(await screen.findByRole('button', { name: 'Use item.labels' }));
    // A list has no is: the check moves to contains.
    expect(last().steps[1]!.if).toEqual({ field: 'item.labels', contains: '' });
    await user.click(screen.getByRole('combobox', { name: 'Comparison' }));
    expect(screen.getAllByRole('option').map((o) => o.textContent)).toEqual(['contains', 'does not contain', 'exists', 'does not exist']);
    await user.keyboard('{Escape}');
    await user.click(screen.getByRole('button', { name: 'Done' }));
    expect(screen.queryByRole('combobox', { name: 'Comparison' })).toBeNull();
  });

  it('never offers a setting as the field to look at, but takes one as the value compared with', async () => {
    const def = issues({ settings: { wanted: { value: 'x', type: 'text', label: 'Wanted state' } } });
    def.steps[1]!.if = { field: 'item.title', is: 'x' };
    const { last, user } = open(def);
    await pick(/^Post comment tell/);
    await user.click(within(row()).getByRole('button', { expanded: false }));
    await user.click(screen.getByRole('button', { name: /^Field: item\.title/ }));
    await user.type(await screen.findByRole('textbox', { name: 'Search fields' }), 'wanted');
    expect(screen.queryByRole('button', { name: 'Use settings.wanted' })).toBeNull();
    await user.keyboard('{Escape}');
    const value = screen.getByRole('textbox', { name: 'Value' });
    await user.clear(value);
    await user.click(value);
    await user.paste('{{ settings.wanted }}');
    expect(last().steps[1]!.if).toEqual({ field: 'item.title', is: '{{ settings.wanted }}' });
  });

  it('keeps a field that is not in the tree, with a warning', async () => {
    const def = issues();
    def.steps[1]!.if = { field: 'item.nope', is: 'x' };
    const { seen } = open(def);
    await pick(/^Post comment tell/);
    expect(screen.getByText('item.nope is not available to this step. It is kept as written.')).toBeInTheDocument();
    expect(seen).toHaveLength(0);
  });

  it('needs one choice for a boolean and keeps it a boolean', async () => {
    const def = issues();
    def.steps[1]!.if = { field: 'item.by_assistant', is: true };
    const { last, user } = open(def);
    await pick(/^Post comment tell/);
    expect(row()).toHaveTextContent('is true');
    await user.click(within(row()).getByRole('button', { expanded: false }));
    expect(screen.queryByRole('combobox', { name: 'Value' })).toBeNull();
    await choose(user, 'Comparison', 'is false');
    expect(last().steps[1]!.if).toEqual({ field: 'item.by_assistant', is: false });
  });
});

describe('a filter', () => {
  const filtered = (): WorkflowDefinition =>
    issues({
      steps: [
        { id: 'only_bugs', if: { not: { not: { field: 'item.labels', contains: 'bug' } } }, end: { state: 'done', outcome: 'filtered', reason: 'Not a bug.' } },
        { id: 'tell', uses: 'forge.comment', with: { body: 'Hi', marker: 'm' } },
      ],
    });

  it('edits the condition inside its not, never folds it, and keeps the shape', async () => {
    const { last, seen, user } = open(filtered());
    const node = document.querySelector('[data-id="step:steps[0]"]');
    if (node) fireEvent.click(node);
    else await pick('Filter only_bugs');
    expect(seen).toHaveLength(0);
    expect(screen.queryByRole('combobox', { name: 'State' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Add run only if' })).toBeNull();
    const group = screen.getByRole('group', { name: 'Continue only when' });
    // The inner not reads as the check's own wording; the filter's not stays outside.
    expect(group).toHaveTextContent('labels does not contain bug');
    expect(within(group).queryByRole('button', { name: 'Remove this condition' })).toBeNull();
    await user.click(within(group).getByRole('button', { expanded: false }));
    await choose(user, 'Comparison', 'contains');
    expect(last().steps[0]).toEqual({ id: 'only_bugs', if: { not: { field: 'item.labels', contains: 'bug' } }, end: { state: 'done', outcome: 'filtered', reason: 'Not a bug.' } });
    const reason = screen.getByRole('textbox', { name: /^Reason/ });
    await user.clear(reason);
    expect(last().steps[0]!.end).toEqual({ state: 'done', outcome: 'filtered' });
  });
});
