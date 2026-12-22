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
    { id: 'look', uses: 'agent.run', with: { prompt: 'Look' } },
    { id: 'tell', uses: 'notify.send', with: { text: '{{ steps.look.summary }}' } },
  ],
});

const ids = (d: WorkflowDefinition) => listSteps(d).map((e) => e.step.id);

describe('Designer', () => {
  it('draws the triggers, the steps and a plus on every gap', async () => {
    render(<Harness initial={small()} />);
    expect(await screen.findByRole('group', { name: 'Agent look, runs in its own container' })).toBeInTheDocument();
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
    await user.click(within(dialog).getByRole('option', { name: /Send a message/ }));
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
    await user.click(within(dialog).getByRole('tab', { name: 'All' }));
    const comment = within(dialog).getByRole('option', { name: /Post comment/ });
    expect(comment).toHaveAttribute('aria-disabled', 'true');
    expect(comment).toHaveAccessibleDescription(/Needs an issue or pull request/);
    expect(within(dialog).getByRole('option', { name: /^Review pull request/ })).toHaveAttribute('aria-disabled', 'true');
    expect(within(dialog).getByRole('option', { name: /Wait/ })).not.toHaveAttribute('aria-disabled');
    // A search narrows the list; categories group it.
    expect(within(dialog).getByRole('group', { name: 'Flow control' })).toBeInTheDocument();
    await user.type(within(dialog).getByRole('textbox', { name: 'Search' }), 'zzz');
    expect(within(dialog).getByText('No step matches "zzz".')).toBeInTheDocument();
  });

  it('shows the condition alone when its card is selected, and the workflow again once it is removed', async () => {
    const user = userEvent.setup();
    render(<Harness initial={sample()} />);
    await screen.findByRole('group', { name: 'Agent look, runs in its own container' });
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
    await user.click(within(dialog).getByRole('tab', { name: 'All' }));
    expect(within(dialog).getByRole('option', { name: /Post comment/ })).not.toHaveAttribute('aria-disabled');
    expect(within(dialog).getByRole('option', { name: /Wait/ })).toHaveAttribute('aria-disabled', 'true');
    expect(within(dialog).getByRole('option', { name: /End the run/ })).toHaveAttribute('aria-disabled', 'true');
    expect(within(dialog).getByRole('option', { name: /^Parallel/ })).toHaveAttribute('aria-disabled', 'true');
    expect(within(dialog).getByRole('option', { name: /Repeat/ })).not.toHaveAttribute('aria-disabled');
  });

  it('moves a step with the keyboard, deletes it and undoes both', async () => {
    const user = userEvent.setup();
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={small()} onChange={(d) => seen.push(d)} />);
    await pick('Agent look, runs in its own container');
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

  it('leaves the flow alone when Delete or an arrow is pressed on a control of the details panel', async () => {
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={small()} onChange={(d) => seen.push(d)} />);
    await pick('Agent look, runs in its own container');
    const control = within(screen.getByRole('complementary', { name: 'Details' })).getByRole('switch', { name: 'Carry on if this step fails' });
    fireEvent.keyDown(control, { key: 'Delete' });
    fireEvent.keyDown(control, { key: 'Backspace' });
    fireEvent.keyDown(control, { key: 'ArrowDown', altKey: true });
    fireEvent.keyDown(control, { key: 'd', ctrlKey: true });
    expect(seen).toHaveLength(0);
  });

  it('shows the id from outside after an undo, not the text typed before it', async () => {
    const user = userEvent.setup();
    render(<Harness initial={small()} />);
    await pick('Agent look, runs in its own container');
    const id = screen.getByRole('textbox', { name: 'Id' });
    await user.clear(id);
    await user.type(id, 'seen{Enter}');
    expect(screen.getByRole('textbox', { name: 'Id' })).toHaveValue('seen');
    await user.click(screen.getByRole('button', { name: 'Undo' }));
    await pick('Agent look, runs in its own container');
    expect(screen.getByRole('textbox', { name: 'Id' })).toHaveValue('look');
  });

  it('deletes the Only when card with the Delete key', async () => {
    const user = userEvent.setup();
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={{ ...small(), if: { field: 'event.name', is: 'manual' } }} onChange={(d) => seen.push(d)} />);
    const card = await within(document.querySelector<HTMLElement>('.react-flow')!).findByRole('group', { name: 'Only when' });
    fireEvent.click(card);
    card.focus();
    await user.keyboard('{Delete}');
    expect(seen.at(-1)).not.toHaveProperty('if');
  });

  it('offers one add control in an empty finally section', async () => {
    render(<Harness initial={small()} />);
    expect(await screen.findAllByRole('button', { name: 'Add a step at the start of finally' })).toHaveLength(1);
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
    await pick('Agent look, runs in its own container');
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
    await pick('Agent look, runs in its own container');
    expect(screen.queryByRole('button', { name: /^Add a step/ })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Delete' })).toBeNull();
    expect(screen.getByRole('textbox', { name: 'Id' })).toHaveAttribute('readonly');
    await user.keyboard('{Delete}');
    expect(screen.getByRole('group', { name: 'Agent look, runs in its own container' })).toBeInTheDocument();
  });

  it('adds a trigger from the events of the catalog', async () => {
    const user = userEvent.setup();
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={small()} onChange={(d) => seen.push(d)} />);
    await user.click(await screen.findByRole('button', { name: 'Add a trigger' }));
    const dialog = await screen.findByRole('dialog', { name: 'Add a trigger' });
    await user.click(within(dialog).getByRole('option', { name: /Schedule/ }));
    expect(seen[0]!.triggers.map((t) => t.event)).toEqual(['webhook.received', 'schedule.due']);
  });

  it('moves a step one place at a time and stops at the ends', async () => {
    const user = userEvent.setup();
    const seen: WorkflowDefinition[] = [];
    const def: WorkflowDefinition = {
      ...small(),
      steps: [
        { id: 'look', uses: 'agent.run', with: { prompt: 'Look' } },
        { id: 'more', uses: 'agent.run' },
        { id: 'tell', uses: 'notify.send', with: { text: 'Hi' } },
      ],
    };
    render(<Harness initial={def} onChange={(d) => seen.push(d)} />);
    await screen.findByRole('group', { name: 'Agent look, runs in its own container' });
    await pick('Agent look, runs in its own container');
    expect(screen.getByRole('button', { name: 'Move up' })).toBeDisabled();
    await user.click(screen.getByRole('button', { name: 'Move down' }));
    expect(ids(seen[0]!)).toEqual(['more', 'look', 'tell']);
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

  describe('pop-ups on the canvas', () => {
    const withData = () => {
      const def = small();
      def.steps[0]!.with = { prompt: 'Look', output: { summary: 'string' } };
      return def;
    };

    it('keeps one open at a time and closes it when the empty canvas is clicked', async () => {
      const user = userEvent.setup();
      render(<Harness initial={withData()} />);
      await user.click(await screen.findByRole('button', { name: /^Data from the trigger/ }));
      expect(await screen.findByRole('dialog', { name: 'Data from the trigger' })).toBeInTheDocument();
      await user.click(screen.getByRole('button', { name: /^Data from Agent \(look\)/ }));
      expect(await screen.findByRole('dialog', { name: 'Data from Agent (look)' })).toBeInTheDocument();
      expect(screen.queryByRole('dialog', { name: 'Data from the trigger' })).toBeNull();
      fireEvent.click(document.querySelector('.react-flow__pane')!);
      expect(screen.queryByRole('dialog', { name: /^Data from/ })).toBeNull();
    });

    it('closes when a node is clicked, and forgets what was typed in it', async () => {
      const user = userEvent.setup();
      render(<Harness initial={withData()} />);
      const pill = await screen.findByRole('button', { name: /^Data from Agent \(look\)/ });
      await user.click(pill);
      await user.type(await screen.findByRole('textbox', { name: 'Search fields' }), 'state');
      await pick('Send a message tell');
      expect(screen.queryByRole('dialog', { name: /^Data from/ })).toBeNull();
      await user.click(pill);
      expect(await screen.findByRole('textbox', { name: 'Search fields' })).toHaveValue('');
    });

    it('closes on Escape', async () => {
      const user = userEvent.setup();
      render(<Harness initial={withData()} />);
      await user.click(await screen.findByRole('button', { name: /^Data from the trigger/ }));
      await screen.findByRole('dialog', { name: 'Data from the trigger' });
      await user.keyboard('{Escape}');
      expect(screen.queryByRole('dialog', { name: /^Data from/ })).toBeNull();
    });
  });

  describe('the tool set over the canvas', () => {
    it('sits inside the flow with named buttons, in groups, and says what a step is added after', async () => {
      render(<Harness initial={small()} />);
      const flow = screen.getByLabelText('Flow');
      const bar = within(flow).getByRole('toolbar', { name: 'Designer actions' });
      expect(within(bar).getAllByRole('button').map((b) => b.getAttribute('aria-label'))).toEqual(['Add a step', 'Add a trigger', 'Move up', 'Move down', 'Duplicate', 'Delete']);
      expect(within(bar).getByRole('button', { name: 'Add a step' })).toHaveAttribute('aria-keyshortcuts', 'Insert');
      expect(within(bar).getByRole('button', { name: 'Delete' })).toBeDisabled();
      await pick('Agent look, runs in its own container');
      expect(within(bar).getByRole('button', { name: 'Add a step after this one' })).toBeEnabled();
      expect(within(bar).getByRole('button', { name: 'Delete' })).toBeEnabled();
    });

    it('shows the name and shortcut in a tooltip', async () => {
      const user = userEvent.setup();
      render(<Harness initial={small()} />);
      await pick('Agent look, runs in its own container');
      await user.hover(screen.getByRole('button', { name: 'Duplicate' }));
      expect(await screen.findByRole('tooltip')).toHaveTextContent('DuplicateCtrl+D');
    });

    it('does not change the selection when a button is used', async () => {
      const user = userEvent.setup();
      render(<Harness initial={small()} />);
      await pick('Agent look, runs in its own container');
      await user.click(screen.getByRole('button', { name: 'Move down' }));
      // Moving selects the step at its new place, and the pane never saw the click.
      expect(screen.getByRole('textbox', { name: 'Id' })).toHaveValue('look');
    });

    it('is left out read-only, and offers nothing to run', async () => {
      const { rerender } = render(<Harness initial={small()} readOnly />);
      await screen.findByRole('group', { name: 'Agent look, runs in its own container' });
      expect(screen.queryByRole('toolbar')).toBeNull();
      rerender(<Harness initial={small()} />);
      const bar = screen.getByRole('toolbar', { name: 'Designer actions' });
      expect(within(bar).queryByRole('button', { name: /run/i })).toBeNull();
    });
  });

  describe('where a step runs', () => {
    const CONTAINER = 'Runs in its own container on Oakestra';

    it('marks an agent step with a container icon and leaves an action without one', async () => {
      render(<Harness initial={small()} />);
      const agent = await screen.findByRole('group', { name: 'Agent look, runs in its own container' });
      expect(within(agent).getByRole('img', { name: 'Runs in its own container' })).toBeInTheDocument();
      expect(within(screen.getByRole('group', { name: 'Send a message tell' })).queryByRole('img', { name: 'Runs in its own container' })).toBeNull();
    });

    it('says in the inspector where the selected step runs', async () => {
      render(<Harness initial={small()} />);
      await pick('Agent look, runs in its own container');
      const details = screen.getByRole('complementary', { name: 'Details' });
      expect(within(details).getByText(`${CONTAINER}.`)).toBeInTheDocument();
      await pick('Send a message tell');
      expect(within(details).getByText('Runs inside the server, as part of the run.')).toBeInTheDocument();
      expect(within(details).queryByText(`${CONTAINER}.`)).toBeNull();
    });
  });

  describe('a trigger of the saved workflow', () => {
    const hook = { key: 'hook', event: 'webhook.received', has_secret: true, needs_secret: true };

    it('says nothing about being live where no saved workflow is given, and asks to save a webhook first', async () => {
      render(<Harness initial={small()} />);
      const node = await screen.findByRole('group', { name: 'Webhook trigger' });
      expect(node).not.toHaveTextContent(/Active|Off/);
      await pick('Webhook trigger');
      expect(within(screen.getByRole('complementary', { name: 'Details' })).getByText(/Save the workflow to get this webhook.s address and set its secret\./)).toBeInTheDocument();
    });

    it('says active in the node and in its name, and off while the workflow is switched off', async () => {
      const { rerender } = render(<Harness initial={small()} live={{ enabled: true, triggers: [hook] }} />);
      expect(await screen.findByRole('group', { name: 'Webhook trigger, active' })).toHaveTextContent('Active');
      rerender(<Harness initial={small()} live={{ enabled: false, triggers: [hook] }} />);
      expect(await screen.findByRole('group', { name: 'Webhook trigger, off' })).toHaveTextContent('Off');
    });

    it('keeps a webhook without a secret out of Active and says so on the node', async () => {
      render(<Harness initial={small()} live={{ enabled: true, triggers: [{ ...hook, has_secret: false }] }} />);
      const node = await screen.findByRole('group', { name: 'Webhook trigger' });
      expect(node).toHaveTextContent('No secret set');
      expect(node).not.toHaveTextContent('Active');
    });
  });

  describe('what the assistant touched', () => {
    it('outlines added and changed nodes and says so in their names, beside the selection', async () => {
      const marks = new Map([
        ['steps[0]', 'added' as const],
        ['triggers[0]', 'changed' as const],
      ]);
      render(<Harness initial={small()} marks={marks} />);
      expect(await screen.findByRole('group', { name: 'Agent look, runs in its own container, added by the assistant' })).toBeInTheDocument();
      expect(screen.getByRole('group', { name: 'Webhook trigger, changed by the assistant' })).toBeInTheDocument();
      expect(screen.getByRole('group', { name: 'Send a message tell' })).toBeInTheDocument();
      await pick('Agent look, runs in its own container, added by the assistant');
      expect(screen.getByRole('textbox', { name: 'Id' })).toHaveValue('look');
    });

    it('puts a note over the canvas that can be dismissed', async () => {
      const user = userEvent.setup();
      let dismissed = 0;
      render(<Harness initial={small()} marks={new Map([['steps[0]', 'changed' as const]])} marksNote={{ text: '1 changed by the assistant', onDismiss: () => dismissed++ }} />);
      const note = await within(screen.getByLabelText('Flow')).findByRole('status');
      expect(note).toHaveTextContent('1 changed by the assistant');
      await user.click(within(note).getByRole('button', { name: "Hide the assistant's marks" }));
      expect(dismissed).toBe(1);
    });
  });
});
