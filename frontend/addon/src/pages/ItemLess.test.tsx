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
import { adminMe, connection, endpoint, githubPlatform, run, runDetail, runStep, setupFixture, templateDefinition, workflow } from '../../test/fixtures';
import type { Workflow, WorkflowDefinition } from '../api';
import { NewWorkflowDialog } from '../components/new-workflow-dialog';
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
  steps: [{ id: 'think', uses: 'agent', with: { workspace: 'none', prompt: 'Look at {{ event.name }}' } }],
});

const itemless = (over: Partial<Workflow> = {}): Workflow =>
  workflow({
    id: 'w9',
    name: 'Alert handler',
    definition: definition(),
    repositories: [],
    repository_ids: [],
    triggers: [
      { key: 'alerts', event: 'webhook.received', url: SECRET_URL, has_secret: false, needs_secret: true, min_secret: 32 },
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

afterEach(() => vi.restoreAllMocks());

describe('Triggers card', () => {
  it('shows the webhook address, says every call is refused while no secret is set, and gives a curl example', async () => {
    renderPage();
    const card = await screen.findByRole('region', { name: 'Triggers' });
    expect(within(card).getByText(`POST ${SECRET_URL}`)).toBeInTheDocument();
    // The event is named by its title from the catalog, not by its dotted name.
    expect(within(card).getByText('Webhook')).toBeInTheDocument();
    expect(within(card).getByText('No secret is set, so every call is refused')).toBeInTheDocument();
    expect(within(card).getByLabelText('curl example')).toHaveTextContent(`curl -X POST '${SECRET_URL}'`);
    expect(within(card).getByLabelText('curl example')).toHaveTextContent('YOUR_SECRET');
    expect(within(card).getByRole('button', { name: 'Copy address' })).toBeInTheDocument();
  });

  it('shows the next run of a schedule in its zone and what went wrong last, and has no repositories card', async () => {
    renderPage();
    const card = await screen.findByRole('region', { name: 'Triggers' });
    expect(within(card).getByText(/Next run/)).toHaveTextContent('(Europe/Berlin)');
    expect(within(card).getByText('The agent was unreachable.')).toBeInTheDocument();
    expect(within(card).getByText(/Last fired/)).toBeInTheDocument();
    expect(screen.queryByRole('region', { name: 'Repositories' })).toBeNull();
  });

  it('generates a secret of at least 32 bytes, sends it once, shows it once, and keeps it out of every cache and the URL', async () => {
    const { user, backend, queryClient, calls } = renderPage({ 'PUT /v1/workflows/w9/triggers/alerts/secret': () => json({ ok: true }) });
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
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
    expect(backend.calls.every((c) => !c.path.includes(secret) && !(c.method === 'GET' && JSON.stringify(c).includes(secret)))).toBe(true);
    expect(calls('PUT', '/v1/workflows/w9/triggers/alerts/secret')).toHaveLength(1);

    await user.click(screen.getByRole('button', { name: 'I have copied it' }));
    expect(screen.queryByTestId('revealed-secret')).toBeNull();
  });

  it('asks before replacing a secret that is set, and encodes a key with a hash in the path', async () => {
    const w = itemless({ triggers: [{ key: 'webhook.received#0', event: 'webhook.received', url: SECRET_URL, has_secret: true, needs_secret: true }] });
    const { user, backend } = renderPage({
      'GET /v1/workflows/w9': () => w,
      'PUT /v1/workflows/w9/triggers/webhook.received%230/secret': () => json({ ok: true }),
    });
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
      'PUT /v1/workflows/w9/triggers/alerts/secret': () => json({ error: { code: 'invalid', message: 'secret: Use at least 32 characters.', details: { field: 'secret' } } }, { status: 422 }),
    });
    await user.click(await screen.findByRole('button', { name: 'Set your own' }));
    await user.type(screen.getByLabelText('Your secret'), 'short-secret-value');
    await user.click(screen.getByRole('button', { name: 'Set secret' }));
    expect((await screen.findAllByText(/at least 32/i)).length).toBeGreaterThan(0);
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
    await user.click(await screen.findByRole('option', { name: /manual\.started/ }));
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
    expect(await screen.findByText('A schedule (nightly)')).toBeInTheDocument();
    expect(screen.getByText('schedule.due, no issue or pull request')).toBeInTheDocument();
    expect(screen.getByText('None')).toBeInTheDocument();
  });
});

void run;

describe('New workflow asks for what a template cannot know', () => {
  const template = {
    id: 'alert',
    name: 'Chat alert',
    description: 'Tells a channel.',
    definition: {
      name: 'Chat alert',
      repositories: [],
      triggers: [{ id: 'hook', event: 'webhook.received' }],
      steps: [{ id: 'tell', uses: 'notify.send', with: { integration: 'placeholder', text: 'Hi' } }],
    },
  };

  function open(integrations: unknown[]) {
    const backend = createFakeBackend({
      'GET /v1/workflow-templates': () => [template],
      'GET /v1/workflows': () => [],
      'GET /v1/repositories': () => [],
      'GET /v1/connections': () => [connection()],
      'GET /v1/integrations': () => integrations,
      'POST /v1/workflows': () => json(itemless({ id: 'w10' }), { status: 201 }),
    });
    renderInHost(<NewWorkflowDialog open onOpenChange={() => undefined} onCreated={() => undefined} />, { addon: { addonId: ADDON_ID }, backend, path: '/', route: '/' });
    return { backend, user: userEvent.setup() };
  }

  it('blanks the integration, offers only chat ones, refuses to create without one, and lists no repositories', async () => {
    const { backend, user } = open([
      { id: 'i1', name: 'ops', kind: 'slack', base_url: '', auth: 'none', username: '', header_name: '', has_secret: true, allow_private_network: false, created_at: 1, updated_at: 1 },
      { id: 'i2', name: 'api', kind: 'http', base_url: '', auth: 'none', username: '', header_name: '', has_secret: false, allow_private_network: false, created_at: 1, updated_at: 1 },
    ]);
    const select = await screen.findByRole('combobox', { name: 'The integration for tell' });
    expect(select).toHaveTextContent('Choose an integration');
    expect(screen.queryByText('Repositories')).toBeNull();
    await user.click(screen.getByRole('button', { name: 'Create workflow' }));
    expect(await screen.findByText('Choose an integration.')).toBeInTheDocument();
    expect(backend.calls.filter((c) => c.method === 'POST')).toHaveLength(0);
    await user.click(select);
    expect(screen.queryByRole('option', { name: /api/ })).toBeNull();
    await user.click(await screen.findByRole('option', { name: 'ops (slack)' }));
    await user.click(screen.getByRole('button', { name: 'Create workflow' }));
    await waitFor(() => expect(backend.calls.filter((c) => c.method === 'POST')).toHaveLength(1));
    const sent = backend.calls.find((c) => c.method === 'POST')?.body as { definition: WorkflowDefinition };
    expect(sent.definition.steps[0]?.with?.integration).toBe('ops');
    expect(sent.definition.repositories).toEqual([]);
  });

  it('points to Integrations when none fits', async () => {
    open([]);
    expect(await screen.findByRole('link', { name: 'Add one under Integrations' })).toBeInTheDocument();
  });
});

describe('New workflow from the built-in item-less templates', () => {
  const templates = ['alert-to-issue', 'weekly-docs', 'question-to-chat'].map((id) => {
    const definition = templateDefinition(id);
    return { id, name: definition.name, description: definition.description ?? '', yaml: '', definition: { ...definition, repositories: [] } };
  });

  function open() {
    const backend = createFakeBackend({
      'GET /v1/workflow-templates': () => templates,
      'GET /v1/workflows': () => [],
      'GET /v1/repositories': () => [{ id: 'r1', connection_id: 'c1', full_name: 'oakestra/docs', owner: 'oakestra', name: 'docs', enabled: true, workflows: [] }],
      'GET /v1/connections': () => [connection()],
      'GET /v1/integrations': () => [{ id: 'i1', name: 'team', kind: 'slack', base_url: '', auth: 'none', username: '', header_name: '', has_secret: true, allow_private_network: false, created_at: 1, updated_at: 1 }],
      'POST /v1/workflows': () => json(itemless({ id: 'w10' }), { status: 201 }),
    });
    renderInHost(<NewWorkflowDialog open onOpenChange={() => undefined} onCreated={() => undefined} />, { addon: { addonId: ADDON_ID }, backend, path: '/', route: '/' });
    return { backend, user: userEvent.setup() };
  }

  it('asks for the chat and the repository settings instead of showing the placeholders, and writes the choices', async () => {
    const { backend, user } = open();
    // The first template is alert-to-issue: a repository and a chat.
    expect(await screen.findByRole('combobox', { name: 'Repository for the issues' })).toHaveTextContent('Choose a repository');
    expect(screen.queryByDisplayValue('team-chat')).toBeNull();
    expect(screen.queryByDisplayValue('github:your-org/your-repo')).toBeNull();
    await user.click(screen.getByRole('button', { name: 'Create workflow' }));
    expect(await screen.findByText('Choose a repository.')).toBeInTheDocument();
    expect(backend.calls.filter((c) => c.method === 'POST')).toHaveLength(0);
    await user.click(screen.getByRole('combobox', { name: 'Repository for the issues' }));
    await user.click(await screen.findByRole('option', { name: 'oakestra/docs' }));
    await user.click(screen.getByRole('combobox', { name: 'Chat integration' }));
    await user.click(await screen.findByRole('option', { name: 'team (slack)' }));
    await user.click(screen.getByRole('button', { name: 'Create workflow' }));
    await waitFor(() => expect(backend.calls.filter((c) => c.method === 'POST')).toHaveLength(1));
    const sent = backend.calls.find((c) => c.method === 'POST')?.body as { definition: WorkflowDefinition };
    expect(sent.definition.settings).toMatchObject({ repository: { value: 'GitHub App:oakestra/docs' }, chat: { value: 'team' } });
    expect(sent.definition.repositories).toEqual([]);
  });
});
