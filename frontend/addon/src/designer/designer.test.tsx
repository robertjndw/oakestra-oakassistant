import { fireEvent, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { Harness, pick, render, stubFlowDom } from '../../test/designer-harness';
import { sample } from '../../test/designer';
import type { WorkflowDefinition } from '../api/types';
import { listSteps } from './model';

stubFlowDom();

const small = (): WorkflowDefinition => ({
  name: 'Small',
  triggers: [{ id: 'hook', event: 'webhook.received', with: { secret_name: 'x' } }],
  steps: [
    { id: 'look', uses: 'agent', with: { prompt: 'Look' } },
    { id: 'tell', uses: 'notify.send', with: { text: '{{ steps.look.summary }}' } },
  ],
});

const ids = (d: WorkflowDefinition) => listSteps(d).map((e) => e.step.id);

describe('Designer', () => {
  it('draws the triggers, the steps and a plus on every gap', async () => {
    render(<Harness initial={small()} />);
    expect(await screen.findByRole('group', { name: 'Agent look' })).toBeInTheDocument();
    expect(screen.getByRole('group', { name: 'Send a message tell' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Add a step at the start of the flow' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Add a step after Agent look' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Add a step after Send a message tell' })).toBeInTheDocument();
  });

  it('adds a step from the palette into the gap that was clicked, and undo takes it out', async () => {
    const user = userEvent.setup();
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={small()} onChange={(d) => seen.push(d)} />);
    await user.click(await screen.findByRole('button', { name: 'Add a step after Agent look' }));
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    await user.type(within(dialog).getByRole('textbox', { name: 'Search' }), 'message');
    await user.click(within(dialog).getByRole('button', { name: /Send a message/ }));
    expect(ids(seen[0]!)).toEqual(['look', 'notify_send', 'tell']);
    await user.click(screen.getByRole('button', { name: 'Undo' }));
    expect(screen.queryByRole('group', { name: /notify_send/ })).toBeNull();
    await user.click(screen.getByRole('button', { name: 'Redo' }));
    expect(await screen.findByRole('group', { name: 'Send a message notify_send' })).toBeInTheDocument();
  });

  it('lists what needs an issue or pull request with the reason when no trigger brings one', async () => {
    const user = userEvent.setup();
    render(<Harness initial={small()} />);
    await user.click(await screen.findByRole('button', { name: 'Add a step after Agent look' }));
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    const comment = within(dialog).getByRole('button', { name: /Comment/ });
    expect(comment).toBeDisabled();
    expect(comment).toHaveAccessibleDescription(/Needs an issue or pull request/);
    expect(within(dialog).getByRole('button', { name: /Review/ })).toBeDisabled();
    expect(within(dialog).getByRole('button', { name: /Wait/ })).toBeEnabled();
    // A search narrows the list; categories group it.
    expect(within(dialog).getByRole('region', { name: 'Control flow' })).toBeInTheDocument();
    await user.type(within(dialog).getByRole('textbox', { name: 'Search' }), 'zzz');
    expect(within(dialog).getByText('Nothing matches.')).toBeInTheDocument();
  });

  it('offers them when a trigger brings an item, and leaves wait, end and parallel out of a lane', async () => {
    const user = userEvent.setup();
    const def = sample();
    def.triggers = [{ repository: { repositories: [], events: [{ event: 'issue.opened' }] } }];
    render(<Harness initial={def} />);
    await user.click(await screen.findByRole('button', { name: 'Add a step after Agent lane_a' }));
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    expect(within(dialog).getByRole('button', { name: /Comment/ })).toBeEnabled();
    expect(within(dialog).getByRole('button', { name: /Wait/ })).toBeDisabled();
    expect(within(dialog).getByRole('button', { name: /End the run/ })).toBeDisabled();
    expect(within(dialog).getByRole('button', { name: /Parallel/ })).toBeDisabled();
    expect(within(dialog).getByRole('button', { name: /Repeat/ })).toBeEnabled();
  });

  it('moves a step with the keyboard, deletes it and undoes both', async () => {
    const user = userEvent.setup();
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={small()} onChange={(d) => seen.push(d)} />);
    await pick('Agent look');
    expect(screen.getByRole('textbox', { name: 'Id' })).toHaveValue('look');
    await user.keyboard('{Alt>}{ArrowDown}{/Alt}');
    expect(ids(seen[0]!)).toEqual(['tell', 'look']);
    await user.keyboard('{Control>}z{/Control}');
    expect(screen.getByRole('button', { name: 'Undo' })).toBeDisabled();
    await pick('Send a message tell');
    await user.keyboard('{Control>}d{/Control}');
    expect(ids(seen[seen.length - 1]!)).toEqual(['look', 'tell', 'tell_copy']);
    await user.keyboard('{Delete}');
    expect(ids(seen[seen.length - 1]!)).toEqual(['look', 'tell']);
  });

  it('moves a step into a gap by dropping it there', async () => {
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={small()} onChange={(d) => seen.push(d)} />);
    const plus = await screen.findByRole('button', { name: 'Add a step after Send a message tell' });
    const data = new Map<string, string>([['application/x-oakassistant-step', 'steps[0]']]);
    fireEvent.drop(plus, { dataTransfer: { types: [...data.keys()], getData: (t: string) => data.get(t) ?? '' } });
    expect(ids(seen[0]!)).toEqual(['tell', 'look']);
  });

  it('asks before deleting a step that others read, naming who reads it', async () => {
    const user = userEvent.setup();
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={small()} onChange={(d) => seen.push(d)} />);
    await pick('Agent look');
    await user.click(screen.getByRole('button', { name: 'Delete' }));
    const dialog = await screen.findByRole('alertdialog');
    expect(dialog).toHaveTextContent('look is read by steps[1]');
    expect(seen).toHaveLength(0);
    await user.click(within(dialog).getByRole('button', { name: 'Delete' }));
    expect(ids(seen[0]!)).toEqual(['tell']);
  });

  it('is read-only for someone who may not edit: no plus, no toolbar actions, locked fields', async () => {
    const user = userEvent.setup();
    render(<Harness initial={small()} readOnly />);
    await pick('Agent look');
    expect(screen.queryByRole('button', { name: /^Add a step/ })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Delete' })).toBeNull();
    expect(screen.getByRole('textbox', { name: 'Id' })).toHaveAttribute('readonly');
    await user.keyboard('{Delete}');
    expect(screen.getByRole('group', { name: 'Agent look' })).toBeInTheDocument();
  });

  it('adds a trigger from the events of the catalog', async () => {
    const user = userEvent.setup();
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={small()} onChange={(d) => seen.push(d)} />);
    await user.click(await screen.findByRole('button', { name: 'Add a trigger' }));
    const dialog = await screen.findByRole('dialog', { name: 'Add a trigger' });
    await user.click(within(dialog).getByRole('button', { name: /Schedule/ }));
    expect(seen[0]!.triggers.map((t) => t.event)).toEqual(['webhook.received', 'schedule.due']);
  });
});
