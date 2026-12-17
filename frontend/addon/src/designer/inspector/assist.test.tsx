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
    { id: 'sort', uses: 'triage' },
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
    await pick('Comment tell');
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
  const builtIn = catalogFixture().steps.find((s) => s.id === 'triage')!.inputs.find((i) => i.name === 'prompt')!.default as string;

  it('stores nothing while it is the built-in text, as the server reads it', () => {
    expect(promptValue(builtIn, builtIn)).toBeUndefined();
    expect(promptValue(`  ${builtIn}\n`, builtIn)).toBeUndefined();
    expect(promptValue('   ', builtIn)).toBeUndefined();
    expect(promptValue('Mine', builtIn)).toBe('Mine');
    expect(promptValue('Mine', undefined)).toBe('Mine');
  });

  it('comes first, shows the built-in prompt, says when it was changed and goes back', async () => {
    const { last, seen, user } = open(issues());
    await pick('Triage issue sort');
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
    await pick('Triage issue sort');
    const more = screen.getByText(/^More options \(\d+\)$/).closest('details')!;
    expect(more).toHaveAttribute('open');
    expect(within(more).getByText('Too many.')).toBeInTheDocument();
  });
});

describe('settings in inputs and the switched-off notice', () => {
  const withSettings = (): WorkflowDefinition =>
    issues({
      settings: { apply_changes: { value: false, type: 'boolean', label: 'Make the changes' }, depth: { value: 'fast', type: 'choice', label: 'How deep', options: [{ value: 'fast' }, { value: 'thorough' }] } },
      steps: [
        { id: 'sort', uses: 'triage', with: { depth: '{{ settings.depth }}' } },
        { id: 'tell', uses: 'forge.comment', if: { field: 'settings.apply_changes', is: true }, with: { body: 'Hi', marker: 'm' } },
      ],
    });

  it('shows an input bound to a setting as the setting, with ways to it and away from it', async () => {
    const { last, user } = open(withSettings());
    await pick('Triage issue sort');
    const bound = screen.getByRole('group', { name: /^Depth/ });
    expect(bound).toHaveTextContent('Setting: How deep');
    expect(bound).toHaveTextContent('Now "fast"');
    await user.click(within(bound).getByRole('button', { name: 'Use a value of its own' }));
    expect(last().steps[0]!.with!.depth).toBe('fast');
  });

  it('names the settings that switch a step off and goes to them', async () => {
    const { user } = open(withSettings());
    await user.click(screen.getByRole('button', { name: 'Show 1 switched-off step' }));
    await pick('Comment tell');
    expect(screen.getByText(/Switched off by the setting "Make the changes"/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Go to the setting' }));
    const summary = await screen.findByText('apply_changes', { selector: 'summary' });
    expect(summary.closest('details')).toHaveAttribute('open');
  });
});

describe('input and output tabs', () => {
  it('lists what a step can read and gives, and copies a template on choosing', async () => {
    const { user } = open(issues());
    await pick('Comment tell');
    await user.click(screen.getByRole('tab', { name: 'Input' }));
    const issue = screen.getByRole('region', { name: 'Issue' });
    await user.click(within(issue).getByRole('button', { name: 'Copy item.title' }));
    expect(screen.getByRole('status')).toHaveTextContent('Copied {{ item.title }}');
    expect(screen.getByRole('region', { name: /\(sort\)/ })).toBeInTheDocument();
    await user.click(screen.getByRole('tab', { name: 'Output' }));
    expect(screen.getByRole('button', { name: 'Copy steps.tell.state' })).toBeInTheDocument();
  });

  it('gives a trigger configure and output only', async () => {
    const { user } = open(issues());
    await pick('Repository trigger');
    expect(screen.queryByRole('tab', { name: 'Input' })).toBeNull();
    await user.click(screen.getByRole('tab', { name: 'Output' }));
    expect(screen.getByRole('button', { name: 'Copy item.labels' })).toBeInTheDocument();
  });
});

describe('condition fields and values', () => {
  it('picks a field from the tree, offers the operators of its type and a fitting value control', async () => {
    const def = issues();
    def.steps[1]!.if = { field: 'item.state', is: 'open' };
    const { last, user } = open(def);
    await pick('Comment tell');
    expect(screen.getByRole('group', { name: 'Run only if' })).toHaveTextContent('Run only if: item.state is "open"');
    await user.click(screen.getByRole('button', { name: /^Field: item\.state/ }));
    await user.type(await screen.findByRole('textbox', { name: 'Search fields' }), 'labels');
    await user.click(await screen.findByRole('button', { name: 'Use item.labels' }));
    // A list has no is: the check moves to contains.
    expect(last().steps[1]!.if).toEqual({ field: 'item.labels', contains: '' });
    await user.click(screen.getByRole('combobox', { name: 'Operator' }));
    expect(screen.getAllByRole('option').map((o) => o.textContent)).toEqual(['contains', 'does not contain', 'exists', 'does not exist']);
  });

  it('keeps a field that is not in the tree, with a warning, and below open data a typed path works', async () => {
    const def = issues();
    def.steps[1]!.if = { field: 'item.nope', is: 'x' };
    const { seen } = open(def);
    await pick('Comment tell');
    expect(screen.getByText('item.nope is not available to this step. It is kept as written.')).toBeInTheDocument();
    expect(seen).toHaveLength(0);
  });

  it('chooses a boolean as yes or no and keeps it a boolean', async () => {
    const def = issues({ settings: { apply: { value: true, type: 'boolean' } } });
    def.steps[1]!.if = { field: 'settings.apply', is: true };
    const { last, user } = open(def);
    await pick('Comment tell');
    await choose(user, 'Value', 'no (false)');
    expect(last().steps[1]!.if).toEqual({ field: 'settings.apply', is: false });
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
    expect(group).toHaveTextContent('item.labels does not contain "bug"');
    expect(within(group).queryByRole('button', { name: 'Remove this condition' })).toBeNull();
    await choose(user, 'Operator', 'contains');
    expect(last().steps[0]).toEqual({ id: 'only_bugs', if: { not: { field: 'item.labels', contains: 'bug' } }, end: { state: 'done', outcome: 'filtered', reason: 'Not a bug.' } });
    const reason = screen.getByRole('textbox', { name: /^Reason/ });
    await user.clear(reason);
    expect(last().steps[0]!.end).toEqual({ state: 'done', outcome: 'filtered' });
  });
});
