import { createFakeBackend, json, type FakeRoutes, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { PageChromeProvider, TooltipProvider } from '@oakestra/ui';
import { QueryClient } from '@tanstack/react-query';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ComponentProps } from 'react';
import { NavLink } from 'react-router';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { catalogFixture } from '../../test/designer';
import { pick, stubFlowDom } from '../../test/designer-harness';
import { adminMe, connection, endpoint, githubPlatform, run, runDetail, runStep, setupFixture, workflow } from '../../test/fixtures';
import type { RunDetail, Workflow, WorkflowDefinition } from '../api';
import { RunPage } from './RunPage';
import { WorkflowPage } from './WorkflowPage';

function RouterLink({ href, ...props }: ComponentProps<'a'> & { href: string; end?: boolean }) {
  return <NavLink to={href} {...props} />;
}

const SECRET_URL = 'https://oas.example.com/hooks/abc';

const definition = (): WorkflowDefinition => ({
  name: 'Alert handler',
  description: '',
  repositories: [],
  triggers: [
    { id: 'alerts', event: 'webhook.received' },
    { id: 'nightly', event: 'schedule.due', with: { cron: '0 6 * * *', timezone: 'Europe/Berlin' } },
    { id: 'by_hand', event: 'manual.started', with: { fields: { reason: { type: 'text', label: 'Reason', required: true }, count: { type: 'integer', min: 1, max: 5 } } } },
  ],
  steps: [{ id: 'think', uses: 'agent.run', with: { workspace: 'none', prompt: 'Look at {{ event.name }}' } }],
});

const itemless = (over: Partial<Workflow> = {}): Workflow =>
  workflow({
    id: 'w9',
    name: 'Alert handler',
    definition: definition(),
    repositories: [],
    repository_ids: [],
    triggers: [
      { key: 'alerts', event: 'webhook.received', url: SECRET_URL, has_secret: false, needs_secret: true, min_secret: 24 },
      { key: 'nightly', event: 'schedule.due', has_secret: false, needs_secret: false, next_due_at: Date.UTC(2030, 0, 1, 5, 0), last_fired_at: Date.now() - 60_000, last_error: 'The agent was unreachable.' },
      { key: 'by_hand', event: 'manual.started', has_secret: false, needs_secret: false },
    ],
    ...over,
  });

function renderPage(routes: FakeRoutes = {}) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const backend = createFakeBackend({
    'GET /v1/me': adminMe,
    'GET /v1/platforms': () => [githubPlatform()],
    'GET /v1/connections': () => [connection()],
    'GET /v1/setup': () => setupFixture({ oakestra: 'done' }),
    'GET /v1/llm-endpoints': () => [endpoint()],
    'GET /v1/repositories': () => [],
    'GET /v1/workflows': () => [itemless()],
    'GET /v1/workflows/w9': () => itemless(),
    'GET /v1/runs': () => [],
    'GET /v1/workflow-catalog': () => catalogFixture(),
    ...routes,
  });
  const host = renderInHost(
    <TooltipProvider>
      <PageChromeProvider Link={RouterLink}>
        <WorkflowPage />
      </PageChromeProvider>
    </TooltipProvider>,
    { addon: { addonId: ADDON_ID }, backend, queryClient, path: `/addons/${ADDON_ID}/workflows/:workflowId`, route: `/addons/${ADDON_ID}/workflows/w9` },
  );
  const calls = (method: string, path: string) => backend.calls.filter((c) => c.method === method && c.path.split('?')[0] === path);
  return { ...host, backend, queryClient, calls, user: userEvent.setup() };
}

stubFlowDom();

afterEach(() => vi.restoreAllMocks());

/** Selects a trigger on the canvas and returns the side panel that then shows its facts. */
async function select(name: string) {
  await pick(name);
  return screen.findByRole('complementary', { name: 'Details' });
}

describe('Triggers of a workflow without an item', () => {
  it('shows the webhook address in the inspector, says every call is refused while no secret is set, and gives a curl example', async () => {
    renderPage();
    const panel = await select('Webhook trigger');
    expect(within(panel).getByRole('heading', { name: 'Webhook trigger' })).toBeInTheDocument();
    expect(within(panel).getByText(`POST ${SECRET_URL}`)).toBeInTheDocument();
    expect(within(panel).getByText('No secret is set, so every call is refused')).toBeInTheDocument();
    expect(within(panel).getByLabelText('curl example')).toHaveTextContent(`curl -X POST '${SECRET_URL}'`);
    expect(within(panel).getByLabelText('curl example')).toHaveTextContent('YOUR_SECRET');
    expect(within(panel).getByRole('button', { name: 'Copy address' })).toBeInTheDocument();
  });

  it('shows the missing secret on the node without selecting it, and no Active', async () => {
    renderPage();
    const node = await screen.findByRole('group', { name: 'Webhook trigger' });
    expect(node).toHaveTextContent('No secret set');
    expect(node).not.toHaveTextContent('Active');
  });

  it('shows a webhook with a secret as active', async () => {
    renderPage({ 'GET /v1/workflows/w9': () => itemless({ triggers: [{ key: 'alerts', event: 'webhook.received', url: SECRET_URL, has_secret: true, needs_secret: true }] }) });
    const node = await screen.findByRole('group', { name: 'Webhook trigger, active' });
    expect(node).toHaveTextContent('Active');
    expect(node).not.toHaveTextContent('No secret set');
  });

  it('shows every trigger as off while the workflow is switched off', async () => {
    renderPage({ 'GET /v1/workflows/w9': () => itemless({ enabled: false }) });
    expect(await screen.findByRole('group', { name: 'Schedule trigger, off' })).toHaveTextContent('Off');
    expect(screen.getByRole('group', { name: 'Form trigger, off' })).toBeInTheDocument();
  });

  it('shows the next run of a schedule in its zone and what went wrong last, and has no repositories card', async () => {
    renderPage();
    const panel = await select('Schedule trigger, active');
    expect(within(panel).getByText(/Next run/)).toHaveTextContent('(Europe/Berlin)');
    expect(within(panel).getByText('The agent was unreachable.')).toBeInTheDocument();
    expect(within(panel).getByText(/Last fired/)).toBeInTheDocument();
    expect(screen.queryByRole('region', { name: 'Repositories' })).toBeNull();
    expect(screen.queryByRole('region', { name: 'Triggers' })).toBeNull();
  });

  it('asks the person who wants to start a manual trigger by hand to use Run now', async () => {
    renderPage();
    const panel = await select('Form trigger, active');
    expect(within(panel).getByText('Fill in the form with Run now.')).toBeInTheDocument();
    expect(within(panel).getByText('Never fired.')).toBeInTheDocument();
  });

  it('says to save first for a trigger the server does not know yet, and tells it from the saved one again when the id is put back', async () => {
    const { user } = renderPage();
    const panel = await select('Webhook trigger');
    expect(within(panel).queryByText(/Save the workflow to get this webhook/)).toBeNull();
    const id = within(panel).getByRole('textbox', { name: /^Id/ });
    await user.type(id, '2');
    expect(await within(panel).findByText(/Save the workflow to get this webhook.s address and set its secret\./)).toBeInTheDocument();
    expect(within(panel).queryByText(/^POST /)).toBeNull();
    await user.type(id, '{Backspace}');
    expect(await within(panel).findByText(`POST ${SECRET_URL}`)).toBeInTheDocument();
  });

  it('generates a secret well above the minimum, sends it once, shows it once, and keeps it out of every cache and the URL', async () => {
    const { user, backend, queryClient, calls } = renderPage({ 'PUT /v1/workflows/w9/triggers/alerts/secret': () => json({ ok: true }) });
    await select('Webhook trigger');
    await user.click(await screen.findByRole('button', { name: 'Generate secret' }));
    const shown = await screen.findByTestId('revealed-secret');
    const sent = calls('PUT', '/v1/workflows/w9/triggers/alerts/secret').map((c) => (c.body as { secret: string }).secret);
    expect(sent).toHaveLength(1);
    expect(sent[0]).toMatch(/^[0-9a-f]{64,}$/);
    expect(shown).toHaveTextContent(sent[0] ?? '');
    expect(screen.getByText(/cannot be shown again/)).toBeInTheDocument();

    const secret = sent[0] ?? '';
    expect(JSON.stringify(queryClient.getQueryCache().getAll().map((q) => q.state.data))).not.toContain(secret);
    expect(JSON.stringify(queryClient.getMutationCache().getAll().map((m) => [m.state.variables, m.state.data]))).not.toContain(secret);
    // The editor checks an open draft after a pause, so on a slow machine that mutation may be here; the secret's never is.
    expect(queryClient.getMutationCache().getAll().filter((m) => !JSON.stringify(m.state.variables).startsWith('{"definition"'))).toHaveLength(0);
    expect(backend.calls.every((c) => !c.path.includes(secret) && !(c.method === 'GET' && JSON.stringify(c).includes(secret)))).toBe(true);
    expect(calls('PUT', '/v1/workflows/w9/triggers/alerts/secret')).toHaveLength(1);

    await user.click(screen.getByRole('button', { name: 'I have copied it' }));
    expect(screen.queryByTestId('revealed-secret')).toBeNull();
  });

  it('asks before replacing a secret that is set, and encodes a key with a hash in the path', async () => {
    // No id on the trigger, so the server names it by its event and place.
    const own = definition();
    own.triggers = [{ event: 'webhook.received' }];
    const w = itemless({ definition: own, triggers: [{ key: 'webhook.received#0', event: 'webhook.received', url: SECRET_URL, has_secret: true, needs_secret: true }] });
    const { user, backend } = renderPage({
      'GET /v1/workflows/w9': () => w,
      'PUT /v1/workflows/w9/triggers/webhook.received%230/secret': () => json({ ok: true }),
    });
    await select('Webhook trigger, active');
    await user.click(await screen.findByRole('button', { name: 'Generate a new secret' }));
    expect(await screen.findByText(/refused from now on/)).toBeInTheDocument();
    const puts = () => backend.calls.filter((c) => c.method === 'PUT');
    expect(puts()).toHaveLength(0);
    await user.click(screen.getByRole('button', { name: 'Replace' }));
    await waitFor(() => expect(puts()).toHaveLength(1));
    expect(puts()[0]?.path).toContain('webhook.received%230');
  });

  it('sets a secret of the owner, reports the server\'s refusal at the field and never puts it in the URL', async () => {
    const { user, backend } = renderPage({
      'PUT /v1/workflows/w9/triggers/alerts/secret': () => json({ error: { code: 'invalid', message: 'secret: Use at least 24 characters.', details: { field: 'secret' } } }, { status: 422 }),
    });
    await select('Webhook trigger');
    await user.click(await screen.findByRole('button', { name: 'Set your own' }));
    await user.type(screen.getByLabelText('Your secret'), 'short-secret-value');
    await user.click(screen.getByRole('button', { name: 'Set secret' }));
    expect((await screen.findAllByText(/at least 24/i)).length).toBeGreaterThan(0);
    expect(backend.calls.some((c) => c.path.includes('short-secret-value'))).toBe(false);
  });
});

describe('Run now without an item', () => {
  it('asks for the declared fields, puts the server\'s problems at their fields and sends numbers as numbers', async () => {
    const { user, calls } = renderPage({
      'POST /v1/workflows/w9/runs': ({ body }) => {
        const b = body as { inputs?: { reason?: string } };
        if (b.inputs?.reason === 'nope') return json({ error: { code: 'invalid', message: 'The inputs are refused.', details: { problems: [{ field: 'inputs.reason', message: 'Reason must be a sentence.' }] } } }, { status: 422 });
        return json({ ...runDetail({ id: 'run9', repository_id: '', item: null }) }, { status: 201 });
      },
    });
    await user.click(await screen.findByRole('button', { name: 'Run now' }));
    const dialog = await screen.findByRole('dialog');
    // Two triggers can be started by hand, so one is chosen.
    expect(within(dialog).getByText('Start it as')).toBeInTheDocument();
    await user.click(within(dialog).getByRole('combobox', { name: 'Start it as' }));
    await user.click(await screen.findByRole('option', { name: 'Form' }));
    await user.click(within(dialog).getByRole('button', { name: 'Start run' }));
    expect(await within(dialog).findByText('Reason is required.')).toBeInTheDocument();
    expect(calls('POST', '/v1/workflows/w9/runs')).toHaveLength(0);
    await user.type(within(dialog).getByLabelText(/Reason/), 'nope');
    await user.type(within(dialog).getByLabelText('count'), '3');
    await user.click(within(dialog).getByRole('button', { name: 'Start run' }));
    expect(await within(dialog).findByText('Reason must be a sentence.')).toBeInTheDocument();
    expect(calls('POST', '/v1/workflows/w9/runs')[0]?.body).toEqual({ trigger: 'by_hand', inputs: { reason: 'nope', count: 3 }, dry_run: true });
  });

  it('sends a JSON body for a webhook and refuses text that is not JSON before asking the server', async () => {
    const { user, calls } = renderPage({
      'GET /v1/workflows/w9': () => itemless({ triggers: [{ key: 'alerts', event: 'webhook.received', url: SECRET_URL, has_secret: true, needs_secret: true }] }),
      'POST /v1/workflows/w9/runs': () => json(runDetail({ id: 'run9', repository_id: '', item: null }), { status: 201 }),
    });
    await user.click(await screen.findByRole('button', { name: 'Run now' }));
    const dialog = await screen.findByRole('dialog');
    const text = within(dialog).getByLabelText('Body (JSON)');
    await user.clear(text);
    await user.type(text, 'not json');
    await user.click(within(dialog).getByRole('button', { name: 'Start run' }));
    expect(await within(dialog).findByText('This is not valid JSON.')).toBeInTheDocument();
    expect(calls('POST', '/v1/workflows/w9/runs')).toHaveLength(0);
    await user.click(within(dialog).getByRole('switch', { name: 'Dry run' }));
    await user.clear(text);
    await user.click(text);
    await user.paste('{"a":1}');
    await user.click(within(dialog).getByRole('button', { name: 'Start run' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows/w9/runs')[0]?.body).toEqual({ body: { a: 1 }, dry_run: false }));
  });
});

describe('RunPage without an item', () => {
  it('names what started the run and shows no repository', async () => {
    const detail = runDetail({
      id: 'run9',
      workflow_id: 'w9',
      repository_id: '',
      item: null,
      trigger_event: 'schedule.due',
      started_by: { kind: 'schedule', name: 'nightly' },
      steps: [runStep()],
    });
    const backend = createFakeBackend({
      'GET /v1/me': adminMe,
      'GET /v1/repositories': () => [],
      'GET /v1/connections': () => [connection()],
      'GET /v1/platforms': () => [githubPlatform()],
      'GET /v1/runs/run9': () => detail,
      'GET /v1/workflows/w9/versions/3': () => ({ version: 3, definition: definition(), created_by: 'a', created_at: 1 }),
    });
    renderInHost(
      <TooltipProvider>
        <PageChromeProvider Link={RouterLink}>
          <RunPage />
        </PageChromeProvider>
      </TooltipProvider>,
      { addon: { addonId: ADDON_ID }, backend, path: `/addons/${ADDON_ID}/runs/:runId`, route: `/addons/${ADDON_ID}/runs/run9` },
    );
    expect(await screen.findByText('Pull request review, started by a schedule (nightly)')).toBeInTheDocument();
    expect(screen.getByText('schedule.due, no issue or pull request')).toBeInTheDocument();
    expect(screen.getByText('None')).toBeInTheDocument();
  });
});

describe('Run again', () => {
  const started = (over: Partial<RunDetail> = {}) =>
    runDetail({
      id: 'run9',
      workflow_id: 'w9',
      workflow_name: 'Alert handler',
      repository_id: '',
      item: null,
      trigger_event: 'webhook.received',
      started_by: { kind: 'webhook', name: 'webhook.received', trigger: 'alerts' },
      event: { name: 'webhook.received', data: { body: { status: 'firing' } }, truncated: false },
      ...over,
    });

  function renderRun(detail: RunDetail, routes: FakeRoutes = {}) {
    const backend = createFakeBackend({
      'GET /v1/me': adminMe,
      'GET /v1/repositories': () => [],
      'GET /v1/connections': () => [connection()],
      'GET /v1/platforms': () => [githubPlatform()],
      'GET /v1/workflows': () => [itemless()],
      'GET /v1/workflows/w9': () => itemless(),
      'GET /v1/workflow-catalog': () => catalogFixture(),
      'GET /v1/runs/run9': () => detail,
      'GET /v1/runs/run10': () => started({ id: 'run10' }),
      'GET /v1/workflows/w9/versions/3': () => ({ version: 3, definition: definition(), created_by: 'a', created_at: 1 }),
      'POST /v1/workflows/w9/runs': () => json(started({ id: 'run10' }), { status: 201 }),
      ...routes,
    });
    renderInHost(
      <TooltipProvider>
        <PageChromeProvider Link={RouterLink}>
          <RunPage />
        </PageChromeProvider>
      </TooltipProvider>,
      { addon: { addonId: ADDON_ID }, backend, path: `/addons/${ADDON_ID}/runs/:runId`, route: `/addons/${ADDON_ID}/runs/run9` },
    );
    const posted = () => backend.calls.filter((c) => c.method === 'POST' && c.path === '/v1/workflows/w9/runs');
    return { user: userEvent.setup(), posted };
  }

  const button = () => screen.findByRole('button', { name: 'Run again' });

  it('starts a webhook run with the same body, as a dry run by default', async () => {
    const { user, posted } = renderRun(started());
    await waitFor(async () => expect(await button()).toBeEnabled());
    await user.click(await button());
    const dialog = await screen.findByRole('dialog', { name: 'Run Alert handler again' });
    expect(JSON.parse(within(dialog).getByLabelText<HTMLTextAreaElement>('Body (JSON)').value)).toEqual({ status: 'firing' });
    await user.click(within(dialog).getByRole('button', { name: 'Start run' }));
    await waitFor(() => expect(posted()[0]?.body).toEqual({ trigger: 'alerts', body: { status: 'firing' }, dry_run: true }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  });

  it('fills in the form and leaves out fields it no longer has', async () => {
    const { user, posted } = renderRun(
      started({
        trigger_event: 'manual.started',
        started_by: { kind: 'manual', name: 'manual.started', trigger: 'by_hand' },
        event: { name: 'manual.started', data: { by: 'admin', inputs: { reason: 'disk full', count: 3, gone: 'x' } }, truncated: false },
      }),
    );
    await waitFor(async () => expect(await button()).toBeEnabled());
    await user.click(await button());
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByLabelText(/Reason/)).toHaveValue('disk full');
    await user.click(within(dialog).getByRole('button', { name: 'Start run' }));
    await waitFor(() => expect(posted()[0]?.body).toEqual({ trigger: 'by_hand', inputs: { reason: 'disk full', count: 3 }, dry_run: true }));
  });

  it.each([
    ['input that was cut', { event: { name: 'webhook.received', data: {}, truncated: true } }],
    ['a number the browser rounds', { event: { name: 'webhook.received', data: { body: { id: 2 ** 60 } }, truncated: false } }],
  ])('is disabled for %s', async (_, over) => {
    renderRun(started(over));
    expect(await button()).toBeDisabled();
    await screen.findAllByText(/cannot be filled in again/);
  });

  it('is disabled when the trigger is gone', async () => {
    renderRun(started(), { 'GET /v1/workflows/w9': () => itemless({ triggers: [{ key: 'by_hand', event: 'manual.started', has_secret: false, needs_secret: false }] }) });
    await screen.findAllByText('The workflow no longer has a trigger like the one that started this run.');
    expect(await button()).toBeDisabled();
  });

  it('is not offered while the run goes on', async () => {
    renderRun(started({ state: 'running', ended_at: undefined }));
    await screen.findByRole('button', { name: 'Cancel run' });
    expect(screen.queryByRole('button', { name: 'Run again' })).toBeNull();
  });
});

void run;
