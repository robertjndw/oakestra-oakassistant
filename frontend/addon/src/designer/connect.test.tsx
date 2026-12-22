import { act, fireEvent, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type * as XYFlow from '@xyflow/react';
import type { FinalConnectionState, ReactFlowProps } from '@xyflow/react';
import { describe, expect, it, vi } from 'vitest';

import { Harness, render, stubFlowDom } from '../../test/designer-harness';
import type { WorkflowDefinition } from '../api/types';
import { layoutDefinition } from './layout';
import { listSteps } from './model';

// jsdom cannot drag a connection line, so the test calls the handler React Flow calls when one is let go.
const flow = vi.hoisted(() => ({ props: undefined as ReactFlowProps | undefined }));
vi.mock('@xyflow/react', async (importOriginal) => {
  const real = await importOriginal<typeof XYFlow>();
  return {
    ...real,
    ReactFlow: (props: ReactFlowProps) => {
      flow.props = props;
      return <real.ReactFlow {...props} />;
    },
  };
});

stubFlowDom();

const three = (): WorkflowDefinition => ({
  name: 'Three',
  triggers: [{ id: 'hook', event: 'webhook.received', with: { secret_name: 'x' } }],
  steps: [
    { id: 'a', uses: 'agent.run', with: { prompt: 'A' } },
    { id: 'b', uses: 'agent.run', with: { prompt: 'B' } },
    { id: 'c', uses: 'agent.run', with: { prompt: 'C' } },
    { id: 'loop', repeat: { max: 2, steps: [{ id: 'inner', uses: 'agent.run', with: { prompt: 'I' } }] } },
  ],
  finally: [{ id: 'fin', uses: 'agent.run', with: { prompt: 'F' } }],
});

const ids = (d: WorkflowDefinition) => listSteps(d).map((e) => e.step.id);

/** Lets go of a line pulled out of `from` at the centre of `onto`, or far away from every node. */
function release(def: WorkflowDefinition, from: string, onto?: string) {
  const nodes = layoutDefinition(def).nodes;
  const target = onto ? nodes.find((n) => n.id === onto)! : undefined;
  const to = target ? { x: target.position.x + target.width! / 2, y: target.position.y + target.height! / 2 } : { x: -5000, y: -5000 };
  const state = { fromNode: nodes.find((n) => n.id === from), to } as unknown as FinalConnectionState;
  act(() => flow.props!.onConnectEnd!(new MouseEvent('mouseup'), state));
}

describe('pulling a line out of a node', () => {
  it('shows a handle on every node a step can follow, and none on an end or in a read-only designer', async () => {
    const { unmount } = render(<Harness initial={three()} />);
    await screen.findByRole('group', { name: 'Agent a, runs in its own container' });
    const handle = document.querySelector('[data-id="step:steps[0]"] .react-flow__handle.source.connectable');
    expect(handle).toHaveAttribute('title', 'Drag to add or move a step after Agent a');
    expect(document.querySelector('[data-id="trigger:0"] .react-flow__handle.source.connectable')).toHaveAttribute('title', 'Drag to add or move a step at the start of the flow');
    expect(document.querySelector('[data-id="join:steps[3]"] .react-flow__handle.source.connectable')).not.toBeNull();
    expect(document.querySelector('[data-id="end:steps"] .react-flow__handle.source.connectable')).toBeNull();
    unmount();
    render(<Harness initial={three()} readOnly />);
    await screen.findByRole('group', { name: 'Agent a, runs in its own container' });
    expect(document.querySelector('.react-flow__handle.source.connectable')).toBeNull();
  });

  it('opens the palette for the slot right after the node when let go over the pane', async () => {
    const user = userEvent.setup();
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={three()} onChange={(d) => seen.push(d)} />);
    await screen.findByRole('group', { name: 'Agent a, runs in its own container' });
    release(three(), 'step:steps[0]');
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    await user.type(within(dialog).getByRole('textbox', { name: 'Search' }), 'message');
    await user.click(within(dialog).getByRole('option', { name: /Send a message/ }));
    expect(ids(seen[0]!)).toEqual(['a', 'notify_send', 'b', 'c', 'loop', 'inner', 'fin']);
  });

  it('opens the palette for the slot after a whole repeat when pulled from its card', async () => {
    const user = userEvent.setup();
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={three()} onChange={(d) => seen.push(d)} />);
    await screen.findByRole('group', { name: /loop/ });
    release(three(), 'step:steps[3]');
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    await user.type(within(dialog).getByRole('textbox', { name: 'Search' }), 'message');
    await user.click(within(dialog).getByRole('option', { name: /Send a message/ }));
    expect(seen[0]!.steps.map((s) => s.id)).toEqual(['a', 'b', 'c', 'loop', 'notify_send']);
  });

  it('moves the step it is let go on to right after the node', async () => {
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={three()} onChange={(d) => seen.push(d)} />);
    await screen.findByRole('group', { name: 'Agent a, runs in its own container' });
    release(three(), 'step:steps[0]', 'step:steps[2]');
    expect(ids(seen[0]!)).toEqual(['a', 'c', 'b', 'loop', 'inner', 'fin']);
  });

  it('does nothing on itself, on the step that already follows, or on a node that is not a step', async () => {
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={three()} onChange={(d) => seen.push(d)} />);
    await screen.findByRole('group', { name: 'Agent a, runs in its own container' });
    release(three(), 'step:steps[0]', 'step:steps[0]');
    release(three(), 'step:steps[0]', 'step:steps[1]');
    release(three(), 'step:steps[1]', 'trigger:0');
    release(three(), 'join:steps[3]', 'step:steps[3]');
    expect(seen).toEqual([]);
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('says why and changes nothing when the step may not go there', async () => {
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={three()} onChange={(d) => seen.push(d)} />);
    await screen.findByRole('group', { name: 'Agent a, runs in its own container' });
    release(three(), 'step:finally[0]', 'step:steps[3]');
    expect(seen).toEqual([]);
    expect(await screen.findByRole('status')).toHaveTextContent(/finally steps hold only/);
  });

  it('opens the palette on a click on the handle, like the plus', async () => {
    const user = userEvent.setup();
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={three()} onChange={(d) => seen.push(d)} />);
    await screen.findByRole('group', { name: 'Agent a, runs in its own container' });
    fireEvent.click(document.querySelector('[data-id="step:steps[1]"] .react-flow__handle.source.connectable')!);
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    await user.type(within(dialog).getByRole('textbox', { name: 'Search' }), 'message');
    await user.click(within(dialog).getByRole('option', { name: /Send a message/ }));
    expect(ids(seen[0]!)).toEqual(['a', 'b', 'notify_send', 'c', 'loop', 'inner', 'fin']);
  });
});
