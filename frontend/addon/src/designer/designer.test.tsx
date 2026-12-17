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
    expect(within(dialog).queryByRole('button', { name: /Comment/ })).toBeNull();
    await user.click(within(dialog).getByRole('switch', { name: /Only steps that fit/ }));
    const comment = within(dialog).getByRole('button', { name: /Comment/ });
    expect(comment).toBeDisabled();
    expect(comment).toHaveAccessibleDescription(/Needs an issue or pull request/);
    expect(within(dialog).getByRole('button', { name: /^Review pull request/ })).toBeDisabled();
    expect(within(dialog).getByRole('button', { name: /Wait/ })).toBeEnabled();
    // A search narrows the list; categories group it.
    expect(within(dialog).getByRole('region', { name: 'Flow control' })).toBeInTheDocument();
    await user.type(within(dialog).getByRole('textbox', { name: 'Search' }), 'zzz');
    expect(within(dialog).getByText('Nothing matches.')).toBeInTheDocument();
  });

  it('shows the condition alone when its card is selected, and the workflow again once it is removed', async () => {
    const user = userEvent.setup();
    render(<Harness initial={sample()} />);
    await screen.findByRole('group', { name: 'Agent look' });
    document.querySelector<HTMLElement>('[data-id="condition"]')!.focus();
    await user.keyboard('{Enter}');
    const details = screen.getByRole('complementary', { name: 'Details' });
    expect(within(details).getByRole('heading', { name: 'Only when' })).toBeInTheDocument();
    expect(within(details).queryByRole('textbox', { name: 'Name' })).not.toBeInTheDocument();
    await user.click(within(details).getByRole('button', { name: 'Remove this condition' }));
    expect(within(details).getByRole('heading', { name: 'Workflow' })).toBeInTheDocument();
  });

  it('offers them when a trigger brings an item, and leaves wait, end and parallel out of a lane', async () => {
    const user = userEvent.setup();
    const def = sample();
    def.triggers = [{ repository: { repositories: [], events: [{ event: 'issue.opened' }] } }];
    render(<Harness initial={def} />);
    await user.click(await screen.findByRole('button', { name: 'Add a step after Agent lane_a' }));
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    expect(within(dialog).getByRole('button', { name: /Comment/ })).toBeEnabled();
    expect(within(dialog).queryByRole('button', { name: /Wait/ })).toBeNull();
    await user.click(within(dialog).getByRole('switch', { name: /Only steps that fit/ }));
    expect(within(dialog).getByRole('button', { name: /Wait/ })).toBeDisabled();
    expect(within(dialog).getByRole('button', { name: /End the run/ })).toBeDisabled();
    expect(within(dialog).getByRole('button', { name: /Run in parallel/ })).toBeDisabled();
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

  it('leaves switched-off steps out until asked, and moves past them in one press', async () => {
    const user = userEvent.setup();
    const seen: WorkflowDefinition[] = [];
    const def: WorkflowDefinition = {
      ...small(),
      settings: { extra: false },
      steps: [
        { id: 'look', uses: 'agent', with: { prompt: 'Look' } },
        { id: 'more', uses: 'agent', if: { field: 'settings.extra', is: true } },
        { id: 'tell', uses: 'notify.send', with: { text: 'Hi' } },
      ],
    };
    render(<Harness initial={def} onChange={(d) => seen.push(d)} />);
    await screen.findByRole('group', { name: 'Agent look' });
    expect(screen.queryByRole('group', { name: 'Agent more' })).toBeNull();
    // The gap between look and tell adds right after look, before the hidden step.
    await user.click(screen.getByRole('button', { name: 'Add a step after Agent look' }));
    await user.keyboard('{Escape}');

    await pick('Agent look');
    await user.click(screen.getByRole('button', { name: 'Move down' }));
    expect(ids(seen[0]!)).toEqual(['more', 'tell', 'look']);
    expect(screen.getByRole('button', { name: 'Move down' })).toBeDisabled();

    const toggle = screen.getByRole('button', { name: 'Show 1 switched-off step' });
    expect(toggle).toHaveAttribute('aria-pressed', 'false');
    await user.click(toggle);
    expect(await screen.findByRole('group', { name: 'Agent more' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Hide 1 switched-off step' })).toHaveAttribute('aria-pressed', 'true');
  });

  it('keeps a switched-off step on the canvas while it has a problem', async () => {
    const def: WorkflowDefinition = { ...small(), settings: { extra: false }, steps: [{ id: 'more', uses: 'agent', if: { field: 'settings.extra', is: true } }] };
    render(<Harness initial={def} problems={[{ path: 'steps[0].with.prompt', message: 'Needs a prompt.' }]} />);
    expect(await screen.findByRole('group', { name: 'Agent more' })).toBeInTheDocument();
  });

  it('shows the data on an edge and copies the template of a field, also read-only', async () => {
    const user = userEvent.setup();
    const def = small();
    def.steps[0]!.with = { prompt: 'Look', output: { summary: 'string' } };
    render(<Harness initial={def} readOnly samples={{ label: 'run of today', values: { 'steps.look.state': 'done' } }} />);
    await user.click(await screen.findByRole('button', { name: /^Data from Agent \(look\)/ }));
    const dialog = await screen.findByRole('dialog', { name: 'Data from Agent (look)' });
    expect(screen.getByText('look { summary }')).toBeInTheDocument();
    expect(dialog).toHaveTextContent('Samples from the run of today');
    expect(dialog).toHaveTextContent('"done"');
    await user.click(within(dialog).getByRole('button', { name: 'Copy steps.look.state' }));
    expect(within(dialog).getByRole('status')).toHaveTextContent('Copied {{ steps.look.state }}');
    await expect(navigator.clipboard.readText()).resolves.toBe('{{ steps.look.state }}');
    // The trigger says what it brings.
    expect(screen.getByRole('button', { name: /^Data from the trigger/ })).toHaveTextContent('event');
  });
});
