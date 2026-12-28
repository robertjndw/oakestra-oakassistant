import { createFakeBackend, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { fireEvent, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it, vi } from 'vitest';

import { catalogFixture } from '../../test/designer';
import { Harness, pick, render, stubFlowDom } from '../../test/designer-harness';
import type { Integration, RepositoryTrigger, WorkflowDefinition } from '../api/types';
import { paletteEntries, triggerEntries } from './catalog';
import { type DataGroup, dataAt, flatten } from './data';
import { moveStep, placementRefusal } from './model';
import { IntegrationSelect } from './inspector/integration-input';
import { cronOf, partsOf, readingOf } from './inspector/schedule-form';
import { ValuePicker } from './inspector/value-picker';
import { generateSecret } from '../workflows/secret';

stubFlowDom();

const catalog = catalogFixture();
const def = (over: Partial<WorkflowDefinition> = {}): WorkflowDefinition => ({ name: 'W', triggers: [], steps: [], ...over });
const repo = (r: RepositoryTrigger = { repositories: [], events: [] }) => ({ repository: r });

describe('trigger choices', () => {
  const entry = (d: WorkflowDefinition, id: string, hasConnection = true) => triggerEntries(catalog, d, { hasConnection }).find((e) => e.id === id)!;

  it('offers one node each: Repository, Webhook, Schedule and Form, all usable on an empty workflow', () => {
    const all = triggerEntries(catalog, def());
    expect(all.map((e) => e.id)).toEqual(['trigger:repository', 'trigger:webhook', 'trigger:schedule', 'trigger:manual']);
    expect(all.every((e) => e.disabled === undefined)).toBe(true);
  });

  it('refuses a mix before it is made, with the reason, in both directions', () => {
    const withRepository = def({ triggers: [repo({ repositories: [], events: [{ event: 'issue.opened' }] })] });
    expect(entry(withRepository, 'trigger:webhook').disabled).toMatch(/Repository trigger/);
    expect(entry(withRepository, 'trigger:webhook').disabled).toMatch(/second workflow/);
    expect(entry(withRepository, 'trigger:repository').disabled).toBeUndefined();
    const withHook = def({ triggers: [{ id: 'h', event: 'webhook.received' }] });
    expect(entry(withHook, 'trigger:repository').disabled).toMatch(/Webhook, Schedule or Form/);
    expect(entry(withHook, 'trigger:schedule').disabled).toBeUndefined();
  });

  it('disables Repository without an account and says where to set one up', () => {
    const e = entry(def(), 'trigger:repository', false);
    expect(e.disabled).toMatch(/account/);
    expect(e.fix).toBe('integrations');
    expect(entry(def(), 'trigger:webhook', false).disabled).toBeUndefined();
  });

  it('starts a Repository node empty, gives a trigger that needs an id a free one, and a schedule a cron to start from', () => {
    expect(entry(def(), 'trigger:repository').make(def())).toEqual({ repository: { repositories: [], events: [] } });
    const d = def({ triggers: [{ id: 'webhook', event: 'webhook.received' }] });
    expect(entry(d, 'trigger:webhook').make(d)).toEqual({ event: 'webhook.received', id: 'webhook_2' });
    expect(entry(def(), 'trigger:schedule').make(def())).toEqual({ event: 'schedule.due', with: { cron: '0 * * * *' } });
    expect(entry(def(), 'trigger:manual').make(def())).toEqual({ event: 'manual.started' });
  });
});

describe('what a template may read without an item', () => {
  const hook = def({ triggers: [{ id: 'a', event: 'webhook.received' }], steps: [{ id: 'x', uses: 'notify.send' }] });
  const paths = (d: WorkflowDefinition) => flatten(dataAt(d, catalog, 'steps[0]')).map((r) => r.path);

  it('offers the body, the time and the delivery of a webhook and no item', () => {
    expect(paths(hook)).toEqual(expect.arrayContaining(['event.name', 'event.body', 'event.received_at', 'event.delivery']));
    expect(paths(hook).some((p) => p.startsWith('item'))).toBe(false);
    expect(flatten(dataAt(hook, catalog, 'steps[0]')).find((r) => r.path === 'event.body')?.type).toBe('data');
  });

  it('offers the scheduled time of a schedule and the declared form fields of a manual trigger', () => {
    expect(paths(def({ triggers: [{ event: 'schedule.due', with: { cron: '0 6 * * *' } }], steps: [{ id: 'x', uses: 'notify.send' }] }))).toContain('event.scheduled_at');
    const manual = def({
      triggers: [{ event: 'manual.started', with: { fields: { reason: { type: 'text' }, count: { type: 'integer' } } } }],
      steps: [{ id: 'x', uses: 'notify.send' }],
    });
    const refs = flatten(dataAt(manual, catalog, 'steps[0]'));
    expect(refs.find((r) => r.path === 'event.inputs.reason')?.type).toBe('string');
    expect(refs.find((r) => r.path === 'event.inputs.count')?.type).toBe('integer');
  });

  it('offers the choices of a form field from its enum, as the form and the server read them', () => {
    const manual = def({ triggers: [{ event: 'manual.started', with: { fields: { level: { type: 'choice', enum: ['low', 'high'] } } } }], steps: [{ id: 'x', uses: 'notify.send' }] });
    expect(flatten(dataAt(manual, catalog, 'steps[0]')).find((r) => r.path === 'event.inputs.level')?.enum).toEqual(['low', 'high']);
  });
});

describe('value picker and data', () => {
  const groups: DataGroup[] = [
    {
      id: 'event',
      title: 'Event',
      nodes: [
        { path: 'event.body', name: 'body', type: 'data', description: 'Body.', open: true },
        { path: 'event.delivery', name: 'delivery', type: 'string', description: 'Delivery.' },
      ],
    },
  ];

  it('offers data and a free path into it where an input accepts data', async () => {
    const onPick = vi.fn();
    const user = userEvent.setup();
    render(<ValuePicker data={groups} target={{ type: 'string' }} placement="whole" label="text" onPick={onPick} />);
    await user.click(screen.getByRole('button', { name: 'Insert a value into text' }));
    expect(screen.getByRole('button', { name: 'Insert event.body' })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Expand event.body' }));
    await user.type(screen.getByLabelText('Path inside event.body'), 'alert.title');
    await user.click(screen.getByRole('button', { name: 'Insert' }));
    expect(onPick).toHaveBeenCalledWith('event.body.alert.title');
  });

  it('offers no data, and no body path, where the input cannot take it', async () => {
    const user = userEvent.setup();
    render(<ValuePicker data={groups} target={{ type: 'login' }} placement="whole" label="login" onPick={() => undefined} />);
    await user.click(screen.getByRole('button', { name: 'Insert a value into login' }));
    expect(screen.queryByRole('button', { name: 'Insert event.body' })).toBeNull();
    expect(screen.queryByLabelText('Path inside event.body')).toBeNull();
    // Nothing fits a login here, so the fields are listed for reference and none can be chosen.
    expect(screen.getByText(/Nothing here fits login/)).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Insert event.delivery' })).toBeNull();
  });
});

describe('schedule', () => {
  it('reads presets in plain words, in the zone, and leaves anything else to the server', () => {
    expect(readingOf('0 * * * *', 'UTC')).toBe('Every hour, at the full hour (UTC).');
    expect(readingOf('30 6 * * *', 'Europe/Berlin')).toBe('Every day at 06:30 (Europe/Berlin).');
    expect(readingOf('0 9 * * 1', '')).toBe('Every Monday at 09:00 (UTC).');
    expect(readingOf('0 8 15 * *', 'UTC')).toBe('On day 15 of every month at 08:00 (UTC).');
    expect(readingOf('*/10 * * * 1-5', 'UTC')).toBeUndefined();
    expect(partsOf('*/10 * * * 1-5').preset).toBe('custom');
  });

  it('round-trips each preset through its cron text', () => {
    for (const cron of ['15 * * * *', '5 4 * * *', '5 4 * * 3', '5 4 9 * *']) expect(cronOf(partsOf(cron))).toBe(cron);
  });

  it('edits a schedule trigger in the designer: preset, time and zone', async () => {
    const seen: WorkflowDefinition[] = [];
    const user = userEvent.setup();
    render(<Harness initial={def({ triggers: [{ id: 'nightly', event: 'schedule.due', with: { cron: '0 6 * * *', timezone: 'UTC' } }], steps: [{ id: 's', uses: 'agent.run', with: { workspace: 'none', prompt: 'x' } }] })} onChange={(d) => seen.push(d)} />);
    await pick('Schedule trigger');
    expect(await screen.findByText('Every day at 06:00 (UTC).')).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText('At'), { target: { value: '07:15' } });
    expect(seen.at(-1)?.triggers[0]?.with?.cron).toBe('15 7 * * *');
    await user.clear(screen.getByLabelText('Time zone'));
    await user.type(screen.getByLabelText('Time zone'), 'Europe/Berlin');
    expect(seen.at(-1)?.triggers[0]?.with?.timezone).toBe('Europe/Berlin');
  });

  it('keeps Custom chosen for an expression that reads as a preset, and shows the expression to edit', async () => {
    const seen: WorkflowDefinition[] = [];
    const user = userEvent.setup();
    render(<Harness initial={def({ triggers: [{ id: 'nightly', event: 'schedule.due', with: { cron: '0 6 * * *' } }], steps: [{ id: 's', uses: 'agent.run', with: { workspace: 'none', prompt: 'x' } }] })} onChange={(d) => seen.push(d)} />);
    await pick('Schedule trigger');
    await user.click(screen.getByRole('combobox', { name: 'Repeats' }));
    await user.click(await screen.findByRole('option', { name: 'Custom (cron)' }));
    expect(screen.getByRole('combobox', { name: 'Repeats' })).toHaveTextContent('Custom (cron)');
    expect(screen.getByLabelText('Cron expression')).toHaveValue('0 6 * * *');
    expect(seen).toHaveLength(0);
  });
});

describe('manual trigger form fields', () => {
  it('adds, renames and types a field, and refuses a bad name', async () => {
    const seen: WorkflowDefinition[] = [];
    const user = userEvent.setup();
    render(<Harness initial={def({ triggers: [{ id: 'm', event: 'manual.started' }], steps: [{ id: 's', uses: 'agent.run', with: { workspace: 'none', prompt: 'x' } }] })} onChange={(d) => seen.push(d)} />);
    await pick('Form trigger');
    await user.click(await screen.findByRole('button', { name: 'Add a field' }));
    expect(seen.at(-1)?.triggers[0]?.with?.fields).toEqual({ field_1: { type: 'text' } });
    await user.click(screen.getByText('field_1'));
    const name = screen.getByLabelText('Field name');
    await user.clear(name);
    await user.type(name, 'Bad Name');
    await user.tab();
    expect(await screen.findByText(/lowercase letters/)).toBeInTheDocument();
    await user.clear(name);
    await user.type(name, 'reason');
    await user.tab();
    expect(seen.at(-1)?.triggers[0]?.with?.fields).toEqual({ reason: { type: 'text' } });
    await user.click(screen.getByLabelText('Field type'));
    await user.click(await screen.findByRole('option', { name: 'Whole number' }));
    expect(seen.at(-1)?.triggers[0]?.with?.fields).toEqual({ reason: { type: 'integer' } });
  });
});

describe('agent without a workspace', () => {
  it('hides what needs a repository and says why', async () => {
    render(<Harness initial={def({ triggers: [{ id: 'h', event: 'webhook.received' }], steps: [{ id: 'think', uses: 'agent.run', with: { workspace: 'none', prompt: 'x' } }] })} />);
    await pick('Agent think, runs in its own container');
    expect(await screen.findByText(/checks out no repository and has no tools or context/)).toBeInTheDocument();
    expect(screen.queryByRole('combobox', { name: /^Tools/ })).toBeNull();
    expect(screen.queryByRole('textbox', { name: /^Repository/ })).toBeNull();
    expect(screen.queryByText(/^repository.labels/i)).toBeNull();
  });

  it('keeps the repository labels where the run has an item, and shows them as refused where they were set without one', async () => {
    const steps = (labels?: boolean) => [{ id: 'think', uses: 'agent.run', with: { workspace: 'none', prompt: 'x', ...(labels === undefined ? {} : { repository_labels: labels }) } }];
    const { unmount } = render(<Harness initial={def({ triggers: [repo({ repositories: [], events: [{ event: 'issue.opened' }] })], steps: steps() })} />);
    await pick('Agent think, runs in its own container');
    expect(await screen.findByText(/^repository.labels/i)).toBeInTheDocument();
    unmount();
    const without = render(<Harness initial={def({ triggers: [{ id: 'h', event: 'webhook.received' }], steps: steps(true) })} />);
    await pick('Agent think, runs in its own container');
    expect(await screen.findByText(/^This does not apply without a workspace/)).toBeInTheDocument();
    without.unmount();
    // The server accepts a switch that is off.
    render(<Harness initial={def({ triggers: [{ id: 'h', event: 'webhook.received' }], steps: steps(false) })} />);
    await pick('Agent think, runs in its own container');
    await screen.findByText(/checks out no repository and has no tools or context/);
    expect(screen.queryByText(/^This does not apply without a workspace/)).toBeNull();
  });
});

describe('integration inputs', () => {
  const integration = (over: Partial<Integration>): Integration => ({
    id: 'i1', name: 'ops', kind: 'slack', base_url: '', auth: 'none', username: '', header_name: '', has_secret: true, allow_private_network: false, created_at: 1, updated_at: 1, ...over,
  });

  function mount(list: Integration[], format: string, value = '', onChange: (v: string | undefined) => void = () => undefined) {
    const input = { name: 'integration', type: 'string', description: '', required: true, format };
    const backend = createFakeBackend({ 'GET /v1/integrations': () => list });
    return renderInHost(<IntegrationSelect id="i" input={input} value={value} readOnly={false} onChange={onChange} />, { addon: { addonId: ADDON_ID }, backend, path: '/', route: '/' });
  }

  it('offers chat integrations to notify.send and only those', async () => {
    const user = userEvent.setup();
    const picked = vi.fn();
    mount([integration({ id: 'a', name: 'ops', kind: 'slack' }), integration({ id: 'b', name: 'api', kind: 'http' })], 'chat_integration', '', picked);
    await user.click(await screen.findByRole('combobox', { name: 'integration' }));
    expect(screen.getByRole('option', { name: 'ops (slack)' })).toBeInTheDocument();
    expect(screen.queryByRole('option', { name: /api/ })).toBeNull();
    await user.click(screen.getByRole('option', { name: 'ops (slack)' }));
    expect(picked).toHaveBeenCalledWith('ops');
  });

  it('offers HTTP services to http.request, and links to Integrations when none fit', async () => {
    mount([integration({ id: 'a', name: 'ops', kind: 'slack' })], 'integration');
    expect(await screen.findByText(/There is no HTTP service yet/)).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Add one under Integrations' })).toHaveAttribute('href', expect.stringContaining('integrations'));
  });

  it('keeps a name that matches nothing visible instead of dropping it', async () => {
    mount([integration({ name: 'ops' })], 'chat_integration', 'gone');
    expect(await screen.findByRole('combobox', { name: 'integration' })).toHaveTextContent('gone (not found)');
  });

  it('is what the designer shows for the integration input of a step', async () => {
    render(<Harness initial={def({ triggers: [repo({ repositories: [], events: [{ command: 'run', on: 'issue' }] })], steps: [{ id: 'tell', uses: 'notify.send', with: { integration: 'ops', text: 'Hi' } }] })} />);
    await pick('Send a message tell');
    expect(await screen.findByRole('combobox', { name: 'integration' })).toBeInTheDocument();
  });
});

describe('generated secrets', () => {
  it('has at least 32 bytes of the browser\'s random source, as hex, and differs each time', () => {
    const spy = vi.spyOn(crypto, 'getRandomValues');
    const a = generateSecret();
    expect(a).toMatch(/^[0-9a-f]{64}$/);
    expect(spy).toHaveBeenCalledTimes(1);
    expect(generateSecret()).not.toBe(a);
    expect(generateSecret(8)).toHaveLength(64);
    within(document.body);
  });
});

describe('what a lane or finally may hold', () => {
  const waitStep = { id: 'w', wait: { for: { go: [{ command: 'continue' }] }, timeout: '1d' } };
  const lanes = def({
    steps: [
      { id: 'a', uses: 'agent.run' },
      waitStep,
      { id: 'rep', repeat: { max: 2, steps: [{ id: 'inner_wait', wait: { for: { go: [{ command: 'continue' }] }, timeout: '1d' } }] } },
      { id: 'rep_ok', repeat: { max: 2, steps: [{ id: 'x', uses: 'agent.run' }] } },
      { id: 'par', parallel: { lanes: [{ name: 'one', steps: [{ id: 'l1', uses: 'agent.run' }] }, { name: 'two', steps: [{ id: 'l2', uses: 'agent.run' }] }] } },
      { id: 'br', branch: { cases: [{ name: 'c', steps: [{ id: 'e', end: { state: 'done' } }] }] } },
      { id: 'pause', delay: '2h' },
      { id: 'rep_pause', repeat: { max: 2, steps: [{ id: 'inner_pause', delay: '{{ settings.hours }}h' }] } },
    ],
  });
  const lane = 'steps[4].parallel.lanes[0].steps';

  it('refuses a wait, an end and a parallel at any depth, and lets a clean repeat through', () => {
    expect(placementRefusal(lanes.steps[1]!, lane)).toMatch(/wait/);
    expect(placementRefusal(lanes.steps[2]!, lane)).toMatch(/inside this wait/);
    expect(placementRefusal(lanes.steps[5]!, lane)).toMatch(/inside this end/);
    expect(placementRefusal(lanes.steps[4]!, lane)).toMatch(/parallel/);
    expect(placementRefusal(lanes.steps[3]!, lane)).toBeUndefined();
    expect(placementRefusal(lanes.steps[0]!, lane)).toBeUndefined();
    expect(placementRefusal(lanes.steps[1]!, 'steps')).toBeUndefined();
  });

  it('refuses a delay in a lane and in finally like a wait, also inside a container', () => {
    expect(placementRefusal(lanes.steps[6]!, lane)).toMatch(/this delay/);
    expect(placementRefusal(lanes.steps[7]!, lane)).toMatch(/inside this delay/);
    expect(placementRefusal(lanes.steps[6]!, 'finally')).toMatch(/finally steps hold only/);
    expect(placementRefusal(lanes.steps[6]!, 'steps[3].repeat.steps')).toBeUndefined();
    expect(moveStep(lanes, 'steps[6]', lane, 0)).toBeUndefined();
    expect(moveStep(lanes, 'steps[6]', 'finally', 0)).toBeUndefined();
    expect(moveStep(lanes, 'steps[6]', 'steps[3].repeat.steps', 0)).toBeDefined();
  });

  it('refuses the move itself, not only the palette', () => {
    expect(moveStep(lanes, 'steps[1]', lane, 1)).toBeUndefined();
    expect(moveStep(lanes, 'steps[2]', lane, 1)).toBeUndefined();
    expect(moveStep(lanes, 'steps[3]', lane, 1)).toBeDefined();
    expect(moveStep(lanes, 'steps[0]', lane, 1)).toBeDefined();
  });

  it('offers the palette the same: no wait, delay, end or parallel in a lane or a repeat in it, no wait, delay, repeat or end in finally', () => {
    const blocked = (list: string) => paletteEntries(lanes, catalog, list).filter((e) => e.disabled && e.id.startsWith('control:')).map((e) => e.id);
    expect(blocked(lane)).toEqual(['control:filter', 'control:wait', 'control:delay', 'control:parallel', 'control:end']);
    expect(blocked('steps[3].repeat.steps')).toEqual([]);
    expect(blocked('finally')).toEqual(['control:filter', 'control:wait', 'control:delay', 'control:repeat', 'control:end']);
  });
});

describe('workflow panel without an item', () => {
  const hook = (over: Partial<WorkflowDefinition> = {}) => def({ triggers: [{ id: 'h', event: 'webhook.received' }], steps: [{ id: 's', uses: 'agent.run', with: { workspace: 'none', prompt: 'x' } }], ...over });

  it('hides what the server refuses, unless the definition has it, and then offers to remove it', async () => {
    const seen: WorkflowDefinition[] = [];
    const user = userEvent.setup();
    const { unmount } = render(<Harness initial={hook()} onChange={(d) => seen.push(d)} />);
    expect(await screen.findByText(/every call, due time or form starts its own run/)).toBeInTheDocument();
    expect(screen.queryByText('Cancel the run when')).toBeNull();
    expect(screen.queryByText('Repositories')).toBeNull();
    unmount();
    render(<Harness initial={hook({ cancel_on: { stop: [{ command: 'stop' }] } })} onChange={(d) => seen.push(d)} />);
    expect(await screen.findByText(/the server refuses them/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Remove the cancel conditions' }));
    expect(seen.at(-1)).not.toHaveProperty('cancel_on');
  });
});

describe('a free JSON body', () => {
  it('keeps what reads as JSON as that value, a lone template as text, and the draft while it is invalid', async () => {
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={def({ triggers: [{ id: 'h', event: 'webhook.received' }], steps: [{ id: 'call', uses: 'http.request', with: { integration: 'api', method: 'POST' } }] })} onChange={(d) => seen.push(d)} />);
    await pick('HTTP request call');
    const body = await screen.findByRole('textbox', { name: /^Body/ });
    fireEvent.change(body, { target: { value: '{"n": 3, "t": "{{ event.body.x }}"}' } });
    expect(seen.at(-1)?.steps[0]?.with?.body).toEqual({ n: 3, t: '{{ event.body.x }}' });
    fireEvent.change(body, { target: { value: '{"n": ' } });
    expect(screen.getByText(/not valid JSON yet/)).toBeInTheDocument();
    expect(seen.at(-1)?.steps[0]?.with?.body).toEqual({ n: 3, t: '{{ event.body.x }}' });
    fireEvent.change(body, { target: { value: '{{ event.body }}' } });
    expect(seen.at(-1)?.steps[0]?.with?.body).toBe('{{ event.body }}');
    fireEvent.change(body, { target: { value: '' } });
    expect(seen.at(-1)?.steps[0]?.with).not.toHaveProperty('body');
  });
});

describe('workflow.call', () => {
  it('is offered in a workflow without an item, and in one with', () => {
    const itemless = def({ triggers: [{ event: 'webhook.received' }] });
    const withItem = def({ triggers: [repo({ repositories: [], events: [{ event: 'issue.opened' }] })] });
    for (const d of [itemless, withItem]) {
      const entry = paletteEntries(d, catalog, 'steps').find((e) => e.id === 'step:workflow.call');
      expect(entry).toBeDefined();
      expect(entry!.disabled).toBeUndefined();
    }
  });
});
