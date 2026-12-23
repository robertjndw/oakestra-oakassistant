import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { createFakeBackend, type FakeBackend, type FakeCall, type FakeRoutes, json, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { screen, waitFor, within } from '@testing-library/react';
import { createMemoryPreferenceStore, preferenceKey } from '@oakestra/dashboard-sdk';
import { TooltipProvider } from '@oakestra/ui';
import userEvent from '@testing-library/user-event';
import { useLocation } from 'react-router';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it, vi } from 'vitest';

import {
  adminMe,
  connection,
  decisionModel,
  endpoint,
  githubPlatform,
  tokenPlatform,
  jobDetail,
  memberMe,
  PEM,
  repository,
  repositoryLabels,
  run,
  runDetail,
  runStep,
  setupFixture,
  workflow,
} from '../../test/fixtures';
import addon from '../index';
import { AccountPage } from './AccountPage';
import { IntegrationsPage } from './IntegrationsPage';
import { LLMEndpointsPage } from './LLMEndpointsPage';
import { SetupPage } from './SetupPage';
import { StepPage } from './StepPage';

// The shell provides the tooltip provider (DisabledReason needs one); the test host does not.
const render = (ui: React.ReactElement, backend: FakeBackend) =>
  renderInHost(<TooltipProvider>{ui}</TooltipProvider>, { addon: { addonId: ADDON_ID }, backend });

/** The detail of one step at its own URL below its run, so `useParams()` has both ids. */
const renderStep = (backend: FakeBackend, id = 'j1', runId = 'run1') =>
  renderInHost(
    <TooltipProvider>
      <StepPage />
    </TooltipProvider>,
    { addon: { addonId: ADDON_ID }, backend, path: `/addons/${ADDON_ID}/runs/:runId/jobs/:jobId`, route: `/addons/${ADDON_ID}/runs/${runId}/jobs/${id}` },
  );

/** Waits until the checklist was read again after the step's verification. */
const settled = (made: readonly FakeCall[]) =>
  waitFor(() => {
    const trail = made.map((c) => `${c.method} ${c.path}`);
    expect(trail.indexOf('GET /v1/setup', trail.indexOf('POST /v1/setup/forge_connection/verify'))).toBeGreaterThan(-1);
  });

/** Opens a setup step that is optional, so the checklist does not open it by itself. */
const openStep = async (title: RegExp) => {
  const button = await screen.findByRole('button', { name: title });
  if (button.getAttribute('aria-expanded') === 'false') await userEvent.click(button);
};

/** Shows the query of the address, for pages that clean it up. */
function Search() {
  return <output aria-label="Search">{useLocation().search}</output>;
}

/** The routes are keyed `METHOD /v1/path`; `calls` is the live list of requests the page sent. */
const createBackend = (routes: FakeRoutes) => {
  const backend = createFakeBackend(routes);
  return { backend, calls: backend.calls };
};

/** The backend's error envelope. */
const errorResponse = (status: number, code: string, message: string) => json({ error: { code, message } }, { status });

// The definition's route types are a union of literal shapes; the tests only read these fields.
const routes = [...addon.routes] as { path?: string; roles?: readonly string[]; children?: { path?: string; children?: { path?: string }[] }[] }[];

/** The routes every page reads. */
const common = (admin = true) => ({
  'GET /v1/me': () => (admin ? adminMe() : memberMe()),
  'GET /v1/platforms': () => [githubPlatform()],
  'GET /v1/setup': () => setupFixture({ oakestra: 'done', public_url: 'done', forge_connection: 'todo' }),
});

/** The calls to one route, with the query string apart so routes compare without it. */
const calls = (list: readonly FakeCall[], method: string, path: string) =>
  list
    .map((c) => {
      const [route = '', query = ''] = c.path.split('?');
      return { ...c, path: route, query: new URLSearchParams(query) };
    })
    .filter((c) => c.method === method && c.path === path);

describe('addon definition', () => {
  it('exposes the pages, with Settings admin only', () => {
    const paths = routes.map((r) => r.path ?? '(index)');
    expect(paths).toEqual(['(index)', 'setup', 'workflows', 'runs', 'integrations', 'models', 'llm-endpoints', 'connections', 'repositories', 'jobs', 'settings']);
    // A workflow opens as its own page below the list; "new" comes first so it is not read as an id.
    expect(routes.find((r) => r.path === 'workflows')?.children?.map((r) => r.path ?? '(index)')).toEqual(['(index)', 'new', ':workflowId']);
    // A step opens below its run, so the run is its crumb.
    const runRoutes = routes.find((r) => r.path === 'runs')?.children;
    expect(runRoutes?.map((r) => r.path ?? '(index)')).toEqual(['(index)', ':runId']);
    expect(runRoutes?.find((r) => r.path === ':runId')?.children?.map((r) => r.path ?? '(index)')).toEqual(['(index)', 'jobs/:jobId']);
    expect(routes.find((r) => r.path === 'integrations')?.children?.map((r) => r.path ?? '(index)')).toEqual([
      '(index)',
      'accounts/:connectionId',
      'repositories/:repositoryId',
    ]);
    expect(addon.settings).toMatchObject({ path: 'settings', roles: ['Admin'] });
    expect(routes.find((r) => r.path === 'settings')?.roles).toEqual(['Admin']);
    expect(routes.filter((r) => r.roles).length).toBe(1);
  });

  it('lists the pages in the nav in this order, with no Repositories, Jobs or Connections', () => {
    const [item] = addon.contributions?.['nav.items'] ?? [];
    expect(item?.children?.map((c) => c.label)).toEqual(['Workflows', 'Runs', 'Integrations', 'Models', 'Setup', 'Settings']);
    expect(item?.children?.find((c) => c.id === 'settings')?.roles).toEqual(['Admin']);
  });
});

describe('SetupPage', () => {
  it('opens only the first step that is not done and locks the blocked ones', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/setup': () =>
        setupFixture(
          { oakestra: 'done', public_url: 'done', forge_connection: 'todo', forge_access: 'blocked', llm_endpoint: 'todo' },
          { forge_access: { message: 'Finish the step "Create the GitHub App" first.' } },
        ),
      'GET /v1/connections': () => [],
      'GET /v1/llm-endpoints': () => [],
    });
    render(<SetupPage />, backend);

    expect(await screen.findByText('2/5 steps done')).toBeTruthy();
    const open = (await screen.findAllByRole('button', { expanded: true })).map((b) => b.textContent);
    expect(open).toHaveLength(1);
    // The code host steps are optional, so the first required step is the open one.
    expect(open[0]).toContain('Connect a language model');
    expect(within(screen.getByRole('button', { name: /Create the GitHub App/ })).getByText('Optional')).toBeTruthy();
    // Done steps are collapsed with their own message, not hidden.
    expect(screen.getByRole('button', { name: /Connect to Oakestra/, expanded: false })).toBeTruthy();
    // A locked step is no button and shows the backend's words.
    expect(screen.queryByRole('button', { name: /Install the App on your repositories/ })).toBeNull();
    expect(screen.getByText('Finish the step "Create the GitHub App" first.')).toBeTruthy();
  });

  it('shows a failing check with its message and hint', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/setup': () =>
        setupFixture(
          { oakestra: 'failing' },
          {
            oakestra: {
              message: 'OakAssistant cannot reach Oakestra.',
              hint: 'Check OAS_OAKESTRA_API and restart the addon.',
              checks: [
                { id: 'login', ok: true, message: 'OakAssistant can log in to Oakestra.' },
                {
                  id: 'worker',
                  ok: false,
                  message: 'No worker node is online.',
                  hint: 'Start the NodeEngine on one machine.',
                },
              ],
            },
          },
        ),
    });
    render(<SetupPage />, backend);

    expect(await screen.findByText('OakAssistant cannot reach Oakestra.')).toBeTruthy();
    expect(screen.getByText(/Check OAS_OAKESTRA_API and restart the addon/)).toBeTruthy();
    const checks = within(screen.getByRole('list', { name: 'Checks' }));
    expect(checks.getByText(/OakAssistant can log in/)).toBeTruthy();
    expect(checks.getByText(/No worker node is online/)).toBeTruthy();
    expect(checks.getByText(/Start the NodeEngine on one machine/)).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Check again' })).toBeTruthy();
  });

  it('saves the GitHub App, then verifies the step, then reloads the checklist', async () => {
    let verified = false;
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/setup': () =>
        setupFixture({
          oakestra: 'done',
          public_url: 'done',
          forge_connection: verified ? 'done' : 'todo',
          forge_access: verified ? 'todo' : 'blocked',
        }),
      'GET /v1/connections': () => [],
      'POST /v1/connections': () => new Response(JSON.stringify(connection()), { status: 201 }),
      'POST /v1/setup/:step/verify': () => {
        verified = true;
        return { ...setupFixture({ forge_connection: 'done' }).steps[2] };
      },
    });
    const user = userEvent.setup();
    render(<SetupPage />, backend);
    await openStep(/Create the GitHub App/);

    await user.type(await screen.findByLabelText('App ID'), '12345');
    await user.upload(screen.getByLabelText('Private key'), new File([PEM], 'app.private-key.pem'));
    await user.click(screen.getByRole('button', { name: 'Save and check' }));

    await settled(made);
    const trail = made.map((c) => `${c.method} ${c.path}`);
    const create = trail.indexOf('POST /v1/connections');
    const verify = trail.indexOf('POST /v1/setup/forge_connection/verify');
    const refetch = trail.indexOf('GET /v1/setup', verify);
    expect(create).toBeGreaterThan(-1);
    expect(verify).toBeGreaterThan(create);
    expect(refetch).toBeGreaterThan(verify);
    expect(calls(made, 'POST', '/v1/connections')[0]?.body).toMatchObject({
      kind: 'github',
      name: 'GitHub App',
      config: { app_id: '12345' },
      secret: PEM.trim(),
      handle: '',
    });
  });

  it('posts the App manifest to GitHub, public for an assistant account and private for an organization', async () => {
    const posted: { action: string; manifest: string }[] = [];
    const submit = vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(function (this: HTMLFormElement) {
      posted.push({ action: this.action, manifest: new FormData(this).get('manifest') as string });
    });
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/connections': () => [],
      'POST /v1/connections/registration': () => ({ url: 'https://github.com/settings/apps/new?state=s1', manifest: '{"name":"OakAssistant"}' }),
    });
    const user = userEvent.setup();
    try {
      render(<SetupPage />, backend);
    await openStep(/Create the GitHub App/);
      const create = await screen.findByRole('button', { name: 'Create the GitHub App on GitHub' });

      // Nothing to derive a name from for an account we do not know, so the person gives one.
      await user.click(screen.getByLabelText('A GitHub account made for the assistant'));
      expect(create.hasAttribute('disabled')).toBe(true);
      await user.type(screen.getByLabelText('App name'), 'acme-reviewer');
      await user.click(create);
      await waitFor(() => expect(posted).toHaveLength(1));
      expect(posted[0]).toEqual({ action: 'https://github.com/settings/apps/new?state=s1', manifest: '{"name":"OakAssistant"}' });
      const first = calls(made, 'POST', '/v1/connections/registration')[0]?.body as Record<string, unknown>;
      // The assistant account owns the App under its own name, so it is the handle too.
      expect(first).toMatchObject({
        org: '',
        name: 'acme-reviewer',
        public: true,
        handle: 'acme-reviewer',
        redirect_url: `${window.location.origin}${window.location.pathname}`,
      });
      expect(first.connection_id).toBeUndefined();
    } finally {
      submit.mockRestore();
    }
  });

  it('sends the assistant account typed for an organization App', async () => {
    const submit = vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(() => undefined);
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/connections': () => [],
      'POST /v1/connections/registration': () => ({ url: 'https://github.com/organizations/oakestra/settings/apps/new?state=s4', manifest: '{}' }),
    });
    const user = userEvent.setup();
    try {
      render(<SetupPage />, backend);
    await openStep(/Create the GitHub App/);
      const create = await screen.findByRole('button', { name: 'Create the GitHub App on GitHub' });
      await user.type(screen.getByLabelText('Organization'), 'oakestra');
      const handle = document.getElementById('gh-app-create-handle') as HTMLInputElement;
      expect(handle.value).toBe('');
      await user.type(handle, '@OakAssistant');
      await user.click(create);
      await waitFor(() => expect(submit).toHaveBeenCalledTimes(1));
      expect(calls(made, 'POST', '/v1/connections/registration')[0]?.body).toMatchObject({ org: 'oakestra', handle: '@OakAssistant' });
    } finally {
      submit.mockRestore();
    }
  });

  it('does not offer an App name that is no login as the assistant account', async () => {
    const submit = vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(() => undefined);
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/connections': () => [],
      'POST /v1/connections/registration': () => ({ url: 'https://github.com/settings/apps/new?state=s4', manifest: '{}' }),
    });
    const user = userEvent.setup();
    try {
      render(<SetupPage />, backend);
    await openStep(/Create the GitHub App/);
      await user.click(await screen.findByLabelText('A GitHub account made for the assistant'));
      await user.type(screen.getByLabelText('App name'), 'Acme Review Bot');
      // The by-hand form further down has a field of the same name.
      expect((document.getElementById('gh-app-create-handle') as HTMLInputElement).value).toBe('');
      await user.click(screen.getByRole('button', { name: 'Create the GitHub App on GitHub' }));
      await waitFor(() => expect(submit).toHaveBeenCalledTimes(1));
      expect(calls(made, 'POST', '/v1/connections/registration')[0]?.body).toMatchObject({ name: 'Acme Review Bot', handle: '' });
    } finally {
      submit.mockRestore();
    }
  });

  it('asks for a private App of the organization and takes the address of an Enterprise Server', async () => {
    const submit = vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(() => undefined);
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/connections': () => [],
      'POST /v1/connections/registration': () => ({ url: 'https://ghe.example/organizations/oakestra/settings/apps/new?state=s2', manifest: '{}' }),
    });
    const user = userEvent.setup();
    try {
      render(<SetupPage />, backend);
    await openStep(/Create the GitHub App/);
      const create = await screen.findByRole('button', { name: 'Create the GitHub App on GitHub' });
      // The organization is the default owner, and its name gives the App's.
      expect(screen.getByLabelText('The organization that holds the repositories (recommended)').getAttribute('aria-checked')).toBe('true');
      expect(create.hasAttribute('disabled')).toBe(true);
      await user.type(screen.getByLabelText('Organization'), 'oakestra');
      expect(screen.getByLabelText<HTMLInputElement>('App name').value).toBe('oakestra-oakassistant');
      await user.type(screen.getAllByLabelText('Address')[0] as HTMLElement, 'https://ghe.example/api/v3');
      await user.click(create);
      await waitFor(() => expect(submit).toHaveBeenCalledTimes(1));
      expect(calls(made, 'POST', '/v1/connections/registration')[0]?.body).toMatchObject({
        org: 'oakestra',
        name: 'oakestra-oakassistant',
        public: false,
        base_url: 'https://ghe.example/api/v3',
      });
      // An empty handle is sent as such: on a connection that has one, it removes it.
      expect(calls(made, 'POST', '/v1/connections/registration')[0]?.body).toHaveProperty('handle', '');
    } finally {
      submit.mockRestore();
    }
  });

  it('replaces the App of the connection that exists instead of adding a second one', async () => {
    const submit = vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(() => undefined);
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/setup': () => setupFixture({ oakestra: 'done', public_url: 'done', forge_connection: 'failing' }),
      'GET /v1/connections': () => [connection({ id: 'c7', base_url: 'https://ghe.example/api/v3' })],
      'POST /v1/connections/registration': () => ({ url: 'https://ghe.example/settings/apps/new?state=s3', manifest: '{}' }),
    });
    const user = userEvent.setup();
    try {
      render(<SetupPage />, backend);
    await openStep(/Create the GitHub App/);
      await user.type(await screen.findByLabelText('Organization'), 'oakestra');
      await user.click(screen.getByRole('button', { name: 'Create a new GitHub App on GitHub' }));
      await waitFor(() => expect(submit).toHaveBeenCalledTimes(1));
      expect(calls(made, 'POST', '/v1/connections/registration')[0]?.body).toMatchObject({
        connection_id: 'c7',
        base_url: 'https://ghe.example/api/v3',
      });
    } finally {
      submit.mockRestore();
    }
  });

  it('finishes the App when GitHub sends the browser back, then verifies the step and cleans the address', async () => {
    let verified = false;
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/setup': () =>
        setupFixture({ oakestra: 'done', public_url: 'done', forge_connection: verified ? 'done' : 'todo', forge_access: verified ? 'todo' : 'blocked' }),
      'GET /v1/connections': () => (verified ? [connection()] : []),
      'POST /v1/connections/registration/complete': () => new Response(JSON.stringify(connection({ name: 'OakAssistant' })), { status: 201 }),
      'POST /v1/setup/:step/verify': () => {
        verified = true;
        return { ...setupFixture({ forge_connection: 'done' }).steps[2] };
      },
    });
    renderInHost(
      <TooltipProvider>
        <SetupPage />
        <Search />
      </TooltipProvider>,
      { addon: { addonId: ADDON_ID }, backend, path: `/addons/${ADDON_ID}/setup`, route: `/addons/${ADDON_ID}/setup?code=c0de&state=return-1&tab=x` },
    );

    await settled(made);
    expect(calls(made, 'POST', '/v1/connections/registration/complete')).toHaveLength(1);
    expect(calls(made, 'POST', '/v1/connections/registration/complete')[0]?.body).toEqual({ code: 'c0de', state: 'return-1' });
    const trail = made.map((c) => `${c.method} ${c.path}`);
    expect(trail.indexOf('POST /v1/setup/forge_connection/verify')).toBeGreaterThan(trail.indexOf('POST /v1/connections/registration/complete'));
    expect(screen.getByLabelText('Search').textContent).toBe('?tab=x');
  });

  it('keeps the code in the address when GitHub could not be reached, and drops a code that is spent', async () => {
    let status = 502;
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/connections': () => [],
      'POST /v1/connections/registration/complete': () =>
        status === 502
          ? errorResponse(502, 'unavailable', 'GitHub created the App, but OakAssistant could not fetch its key from GitHub.')
          : errorResponse(422, 'unprocessable', 'GitHub no longer accepts the code it sent back.'),
    });
    const user = userEvent.setup();
    renderInHost(
      <TooltipProvider>
        <SetupPage />
        <Search />
      </TooltipProvider>,
      { addon: { addonId: ADDON_ID }, backend, path: `/addons/${ADDON_ID}/setup`, route: `/addons/${ADDON_ID}/setup?code=c0de&state=return-2` },
    );

    expect(await screen.findByText(/could not fetch its key/)).toBeTruthy();
    expect(screen.getByLabelText('Search').textContent).toBe('?code=c0de&state=return-2');

    status = 422;
    await user.click(screen.getByRole('button', { name: 'Try again' }));
    expect(await screen.findByText(/no longer accepts the code/)).toBeTruthy();
    expect(calls(made, 'POST', '/v1/connections/registration/complete')).toHaveLength(2);
    await waitFor(() => expect(screen.getByLabelText('Search').textContent).toBe(''));
    expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
  });

  it('still opens the pre-filled form for someone who creates the App by hand', async () => {
    const queries: URLSearchParams[] = [];
    const { backend } = createBackend({
      ...common(),
      'GET /v1/connections': () => [],
      'GET /v1/connections/registration-url': (req) => {
        queries.push(req.query);
        return { url: 'https://github.com/settings/apps/new' };
      },
    });
    const user = userEvent.setup();
    render(<SetupPage />, backend);
    await openStep(/Create the GitHub App/);
    await user.type(await screen.findByLabelText('Organization'), 'oakestra');
    await user.clear(screen.getByLabelText('App name'));
    await user.type(screen.getByLabelText('App name'), 'Oakestra Review');
    await user.click(screen.getByRole('button', { name: "Open GitHub's form in a new tab" }));
    await waitFor(() => expect(queries).toHaveLength(1));
    expect(queries[0]?.get('public')).toBe('false');
    expect(queries[0]?.get('org')).toBe('oakestra');
    expect(queries[0]?.get('name')).toBe('Oakestra Review');
    expect(await screen.findByRole('link', { name: 'GitHub did not open? Use this link.' })).toBeTruthy();
  });

  it('refuses a file that is not a private key before calling the backend', async () => {
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/connections': () => [],
    });
    const user = userEvent.setup();
    render(<SetupPage />, backend);
    await openStep(/Create the GitHub App/);
    await user.type(await screen.findByLabelText('App ID'), '12345');
    await user.type(screen.getByLabelText('Or paste the content of the file'), 'hello');
    await user.click(screen.getByRole('button', { name: 'Save and check' }));
    expect(await screen.findByText(/does not look like a private key/)).toBeTruthy();
    expect(calls(made, 'POST', '/v1/connections')).toHaveLength(0);
  });

  it('runs the test as a dry run of a workflow and shows the preview with the notice that nothing was posted', async () => {
    let polled = 0;
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/setup': () =>
        setupFixture({
          oakestra: 'done',
          public_url: 'done',
          forge_connection: 'done',
          forge_access: 'done',
          llm_endpoint: 'done',
          workflow: 'done',
          test_run: 'todo',
        }),
      'GET /v1/repositories': () => [repository()],
      'GET /v1/workflows': () => [workflow()],
      'POST /v1/workflows/w1/runs': () => new Response(JSON.stringify(run({ id: 'run9', state: 'running', dry_run: true })), { status: 201 }),
      'GET /v1/runs/run9': () => {
        polled += 1;
        return runDetail({
          id: 'run9',
          dry_run: true,
          state: polled > 1 ? 'done' : 'running',
          steps:
            polled > 1
              ? [runStep({ preview: { kind: 'review', verdict: 'comment', body: 'Looks good, one nit.', posted: false, comments: [{ path: 'main.go', line: 7, body: 'Rename this.' }] } })]
              : [],
        });
      },
      'POST /v1/setup/:step/verify': () => setupFixture({ test_run: 'done' }).steps[6],
    });
    const user = userEvent.setup();
    render(<SetupPage />, backend);

    await user.type(await screen.findByLabelText('Pull request number'), '42');
    await user.click(screen.getByRole('button', { name: 'Run test' }));

    expect(await screen.findByText('Nothing was posted', {}, { timeout: 8000 })).toBeTruthy();
    expect(screen.getByText('Looks good, one nit.')).toBeTruthy();
    expect(screen.getByText('Rename this.')).toBeTruthy();
    expect(calls(made, 'POST', '/v1/workflows/w1/runs')[0]?.body).toEqual({
      repository_id: 'r1',
      kind: 'pull',
      number: 42,
      dry_run: true,
    });
    await waitFor(() => expect(calls(made, 'POST', '/v1/setup/test_run/verify')).toHaveLength(1));
  }, 15000);

  it('sends a test run of a workflow without an item to its own page', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/setup': () => setupFixture({ oakestra: 'done', public_url: 'done', llm_endpoint: 'done', workflow: 'done', test_run: 'todo' }),
      'GET /v1/repositories': () => [],
      'GET /v1/workflows': () => [
        workflow({ id: 'w5', name: 'Nightly report', repositories: [], repository_ids: [], triggers: [{ key: 'nightly', event: 'schedule.due', has_secret: false, needs_secret: false }] }),
      ],
    });
    render(<SetupPage />, backend);
    expect(await screen.findByText(/Start a dry run from the workflow's page/)).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Nightly report' }).getAttribute('href')).toBe(`/addons/${ADDON_ID}/workflows/w5`);
    expect(screen.queryByRole('button', { name: 'Run test' })).toBeNull();
  });

  it('has a step that creates the first workflow, linking to the workflows, and no step that adds a repository', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/setup': () => setupFixture({ oakestra: 'done', public_url: 'done', llm_endpoint: 'done', workflow: 'todo' }),
    });
    render(<SetupPage />, backend);
    expect(await screen.findByRole('button', { name: /Switch on a first workflow/, expanded: true })).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Open the workflows' }).getAttribute('href')).toBe(`/addons/${ADDON_ID}/workflows`);
    expect(screen.getByRole('link', { name: 'Create a workflow' }).getAttribute('href')).toBe(`/addons/${ADDON_ID}/workflows/new`);
    expect(screen.queryByRole('button', { name: /Add a repository/ })).toBeNull();
  });

  it('is read-only for a non-admin', async () => {
    const { backend } = createBackend({
      ...common(false),
      'GET /v1/connections': () => [],
    });
    render(<SetupPage />, backend);
    expect(await screen.findByText('Only an administrator can change this')).toBeTruthy();
    expect(screen.getByText('2/5 steps done')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Save and check' })).toBeNull();
    expect(screen.queryByLabelText('App ID')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Check again' })).toBeNull();
  });

  it('shows the all-done state when setup is complete', async () => {
    const all = Object.fromEntries(['oakestra', 'public_url', 'forge_connection', 'forge_access', 'llm_endpoint', 'workflow', 'test_run'].map((id) => [id, 'done' as const]));
    const { backend } = createBackend({ ...common(), 'GET /v1/setup': () => setupFixture(all) });
    const preferences = createMemoryPreferenceStore();
    renderInHost(
      <TooltipProvider>
        <SetupPage />
      </TooltipProvider>,
      { addon: { addonId: ADDON_ID }, backend, preferences, user: { username: 'admin' } },
    );
    expect(await screen.findByText('Setup is complete')).toBeTruthy();
    expect(screen.getByText('5/5 steps done')).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Go to the workflows' }).getAttribute('href')).toBe(`/addons/${ADDON_ID}/workflows`);
    expect(screen.queryAllByRole('button', { expanded: true })).toHaveLength(0);
  });
});

/** The run the step page reads for the step's name and its workflow. */
const stepRun = { 'GET /v1/runs/run1': () => runDetail({ steps: [runStep({ job_id: 'j1' }), runStep({ id: 'rs3', path: 'steps[2]', step_id: 'other', job_id: 'j2' })] }) };
const catalogRoute = { 'GET /v1/workflow-catalog': () => JSON.parse(readFileSync(resolve(process.cwd(), 'test/catalog.json'), 'utf8')) as unknown };

describe('StepPage', () => {
  it('is titled with the step as the run names it, with the item, workflow and repository below, and the turns and token ceiling', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/repositories': () => [repository()],
      ...stepRun,
      ...catalogRoute,
      'GET /v1/jobs/j1': () => jobDetail({ llm_usage: { requests: 40, steps: 39, prompt_tokens: 700_000, completion_tokens: 6800 } }),
    });
    renderStep(backend);
    expect(await screen.findByRole('heading', { level: 1, name: 'Review pull request' })).toBeTruthy();
    expect(await screen.findByText('#42 Fix the scheduler, Pull request review, oakestra/oakestra')).toBeTruthy();
    expect(screen.getByText('39/80 turns, 706.8K/5.8M tokens')).toBeTruthy();
    // The crumb already leads back to the run.
    expect(screen.queryByRole('link', { name: 'Back to the run' })).toBeNull();
  });

  it('treats a step without an item, or with the old item numbered 0, as about no item', async () => {
    for (const subject of [null, { kind: 'issue', number: 0, title: '', url: '' }]) {
      const { backend } = createBackend({
        ...common(),
        'GET /v1/repositories': () => [repository()],
        ...stepRun,
        'GET /v1/jobs/j1': () => jobDetail({ subject, repository_id: null }),
      });
      const { unmount } = renderStep(backend);
      expect(await screen.findByRole('heading', { level: 1, name: 'review' })).toBeTruthy();
      expect(await screen.findByText('Pull request review')).toBeTruthy();
      expect(screen.queryByText(/#0/)).toBeNull();
      expect(screen.queryByRole('link', { name: /Open on/ })).toBeNull();
      unmount();
    }
  });

  it('asks before it cancels a running step', async () => {
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/repositories': () => [repository()],
      ...stepRun,
      'GET /v1/jobs/j1': () => jobDetail({ state: 'running', finished_at: undefined }),
      'POST /v1/jobs/j1/cancel': () => jobDetail({ state: 'cancelled' }),
    });
    renderStep(backend);
    await userEvent.click(await screen.findByRole('button', { name: 'Cancel step' }));
    expect(calls(made, 'POST', '/v1/jobs/j1/cancel')).toHaveLength(0);
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel step' }));
    await waitFor(() => expect(calls(made, 'POST', '/v1/jobs/j1/cancel')).toHaveLength(1));
  });

  it('shows the phase of a fix issue job next to its kit', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/repositories': () => [repository()],
      ...stepRun,
      'GET /v1/jobs/j1': () => jobDetail({ kit: 'fix', phase: 'implement' }),
    });
    renderStep(backend);
    expect(await screen.findByRole('heading', { level: 1, name: 'review' })).toBeTruthy();
    expect(await screen.findByText('Implement')).toBeTruthy();
  });

  it('shows the posted labels in the repository colours, and plain to a non-admin', async () => {
    const preview = { kind: 'comment' as const, body: 'Triage', posted: true, labels: ['bug', 'scope/scheduling'], issue_type: 'Feature' };
    const routes = (admin: boolean) => ({
      ...common(admin),
      'GET /v1/repositories': () => [repository()],
      ...stepRun,
      'GET /v1/repositories/r1/labels': repositoryLabels,
      'GET /v1/jobs/j1': () => jobDetail({ state: 'done', preview }),
    });
    const { backend, calls: made } = createBackend(routes(true));
    const { unmount } = renderStep(backend);
    const posted = within(await screen.findByRole('region', { name: 'What was posted' }));
    // The colour the label has on the forge, not a theme token.
    // eslint-disable-next-line oakestra/no-inline-color
    await waitFor(() => expect(posted.getByText('bug').closest('[data-slot="label-chip"]')).toHaveStyle({ backgroundColor: '#d73a4a' }));
    // A label the repository no longer has keeps its name, without a colour or a warning.
    expect(posted.getByText('scope/scheduling').closest('[data-slot="label-chip"]')?.getAttribute('style')).toBeNull();
    expect(posted.getByText('Feature').closest('[data-slot="label-chip"]')).toBeTruthy();
    unmount();

    const member = createBackend(routes(false));
    renderStep(member.backend);
    const plain = within(await screen.findByRole('region', { name: 'What was posted' }));
    expect(plain.getByText('bug').closest('[data-slot="label-chip"]')?.getAttribute('style')).toBeNull();
    expect(calls(member.calls, 'GET', '/v1/repositories/r1/labels')).toHaveLength(0);
    expect(calls(made, 'GET', '/v1/repositories/r1/labels')).toHaveLength(1);
  });

  it('says so when the step does not exist and leads back to the run', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/repositories': () => [repository()],
      ...stepRun,
      'GET /v1/jobs/gone': () => errorResponse(404, 'not_found', 'No such job.'),
    });
    renderStep(backend, 'gone');
    expect(await screen.findByText('Step not found')).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Back to the run' }).getAttribute('href')).toBe(`/addons/${ADDON_ID}/runs/run1`);
  });

  it('shows the plain error of a failed step and offers no retry, only the way back to the run', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/repositories': () => [repository()],
      ...stepRun,
      'GET /v1/jobs/j1': () => jobDetail({ state: 'failed', error: 'The model did not answer in time.', run_id: 'run1' }),
    });
    renderStep(backend);
    expect(await screen.findByText('This step failed')).toBeTruthy();
    expect(screen.getAllByText('The model did not answer in time.').length).toBeGreaterThan(0);
    expect(within(screen.getByRole('region', { name: 'Log' })).getByText('The job was queued.')).toBeTruthy();
    expect(screen.queryByRole('button', { name: /Run again/ })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Cancel step' })).toBeNull();
  });

  it('shows a step that belongs to another run as not found, so the crumb is never wrong', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/repositories': () => [repository()],
      ...stepRun,
      'GET /v1/jobs/j1': () => jobDetail({ run_id: 'run7' }),
    });
    renderStep(backend);
    expect(await screen.findByText('This step does not belong to this run.')).toBeTruthy();
    // Nothing of the other run's step leaks into the header, and it cannot be stopped from here.
    expect(screen.queryByRole('heading', { level: 1, name: 'review' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Cancel step' })).toBeNull();
    expect(screen.queryByText(/Pull request review/)).toBeNull();
    expect(screen.getByRole('link', { name: 'Back to the run' }).getAttribute('href')).toBe(`/addons/${ADDON_ID}/runs/run1`);
  });

  it('words a stopped step as a step, and never as a job', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/repositories': () => [repository()],
      ...stepRun,
      'GET /v1/jobs/j1': () => jobDetail({ state: 'cancelled', error: 'Stopped by an administrator.', run_id: 'run1' }),
    });
    renderStep(backend);
    expect(await screen.findByText('This step was cancelled')).toBeTruthy();
    expect(screen.queryByText(/This job/)).toBeNull();
    expect(screen.queryByRole('button', { name: /job/i })).toBeNull();
  });

  it('does not accept a step without a run under an arbitrary run, and offers no way to stop it', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/repositories': () => [repository()],
      ...stepRun,
      'GET /v1/jobs/j1': () => jobDetail({ kit: 'triage', state: 'running', run_id: undefined }),
    });
    renderStep(backend);
    expect(await screen.findByText('This step does not belong to this run.')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Cancel step' })).toBeNull();
  });

  it('shows the log with its sources and tool calls on the page', async () => {
    const created = Date.now() - 600_000;
    const detail = jobDetail({
      created_at: created,
      state: 'running',
      finished_at: undefined,
      events: [
        { seq: 1, at: created, message: 'server: Queued.' },
        { seq: 2, at: created + 65_000, message: 'runner: Agent started with model m.' },
      ],
      transcript: {
        steps: 2,
        tool_calls: 2,
        prompt_tokens: 10,
        completion_tokens: 5,
        duration_ms: 3000,
        calls: [
          { step: 1, tool: 'read_file', args: 'main.go' },
          { step: 2, tool: 'grep', args: 'TODO', error: true },
        ],
      },
    });
    const { backend } = createBackend({
      ...common(),
      'GET /v1/repositories': () => [repository()],
      ...stepRun,
      'GET /v1/jobs/j1': () => detail,
    });
    const user = userEvent.setup();
    renderStep(backend);
    // A running job repeats its latest event above the cards, so it is in view without scrolling.
    expect(await screen.findAllByText('Agent started with model m.')).toHaveLength(2);
    expect(screen.getAllByText('Queued.')).toHaveLength(1);
    const run = screen.getByRole('region', { name: 'Step' });
    expect(within(run).getByText(/^Running for/)).toBeTruthy();
    expect(within(run).getByRole('button', { name: 'Copy step ID' })).toBeTruthy();
    const models = screen.getByRole('region', { name: 'Models' });
    expect(within(models).getByText((_, el) => el?.tagName === 'DD' && el.textContent?.startsWith('2 turns, 2 tool calls') && el.textContent.endsWith('1 failed'))).toBeTruthy();
    const failed = within(models).getByRole('button', { name: /1 failed/ });
    await user.hover(failed);
    const tip = await screen.findByRole('tooltip');
    expect(tip.textContent).toContain('1 tool call returned an error');
    expect(tip.textContent).toContain('Turn 2 grep TODO');

    const log = screen.getByRole('region', { name: 'Log' });
    const events = within(within(log).getByRole('region', { name: 'Events' })).getAllByRole('listitem');
    expect(events.map((e) => e.textContent)).toEqual(['+0:00serverQueued.', '+1:05runnerAgent started with model m.']);
    expect(within(log).getByRole('button', { name: 'Copy log' })).toBeTruthy();

    // The failed count opens the tool calls tab.
    await user.click(failed);
    expect(within(log).getByRole('tab', { name: /^Tool calls/ }).getAttribute('aria-selected')).toBe('true');
    const toolCalls = within(within(log).getByRole('region', { name: 'Tool calls' })).getAllByRole('listitem');
    expect(toolCalls.map((c) => c.textContent)).toEqual(['1.read_filemain.go', '2.grepTODO (failed)']);
  });
});

/** One account's page at its own URL, so `useParams()` has the id. */
const renderAccount = (backend: FakeBackend, id = 'c1') =>
  renderInHost(
    <TooltipProvider>
      <AccountPage />
    </TooltipProvider>,
    { addon: { addonId: ADDON_ID }, backend, path: `/addons/${ADDON_ID}/integrations/accounts/:connectionId`, route: `/addons/${ADDON_ID}/integrations/accounts/${id}` },
  );

describe('AccountPage', () => {
  const routesFor = (over: FakeRoutes = {}): FakeRoutes => ({
    ...common(),
    'GET /v1/connections': () => [connection({ accounts: ['oakestra', 'acme'] })],
    'GET /v1/repositories': () => [repository(), repository({ id: 'r2', connection_id: 'c9', full_name: 'other/elsewhere' })],
    ...over,
  });

  it('shows the state: the descriptor fields and the accounts it is installed on', async () => {
    const { backend } = createBackend(routesFor());
    renderAccount(backend);
    expect(await screen.findByRole('heading', { level: 1, name: 'GitHub App' })).toBeTruthy();
    expect(await screen.findByText('12345')).toBeTruthy();
    expect(screen.getByText('oakestra, acme')).toBeTruthy();
    expect(screen.getByText('https://api.github.com')).toBeTruthy();
  });

  it('lists the repositories in use through this account only, each linked to its settings', async () => {
    const { backend } = createBackend(routesFor());
    renderAccount(backend);
    const list = within(await screen.findByRole('list', { name: 'Repositories in use' }));
    expect(list.getByRole('link', { name: 'oakestra/oakestra' }).getAttribute('href')).toBe(`/addons/${ADDON_ID}/integrations/repositories/r1`);
    expect(list.queryByText('other/elsewhere')).toBeNull();
    expect(list.getByText('1 workflow')).toBeTruthy();
  });

  it('says that a trigger adds repositories, and offers no way to add one here', async () => {
    const { backend } = createBackend(routesFor({ 'GET /v1/repositories': () => [] }));
    renderAccount(backend);
    expect(await screen.findByText('No repository in use yet')).toBeTruthy();
    expect(screen.getByText(/Choose a repository in the Repository trigger of a workflow/)).toBeTruthy();
    expect(screen.queryByRole('button', { name: /Add repository/ })).toBeNull();
  });

  it('shows the last error whole', async () => {
    const message = 'GitHub rejected the App key. Generate a new private key on the App page and upload it under Edit.';
    const { backend } = createBackend(routesFor({ 'GET /v1/connections': () => [connection({ last_error: message })] }));
    renderAccount(backend);
    expect(await screen.findByText(message)).toBeTruthy();
  });

  it('checks the account and shows each check', async () => {
    const { backend, calls: made } = createBackend(
      routesFor({
        'POST /v1/connections/c1/verify': () => ({
          checks: [
            { id: 'credentials', ok: true, message: 'GitHub accepted the App.' },
            { id: 'permissions', ok: false, message: 'The App lacks the Issues permission.', hint: 'Grant it on GitHub.' },
          ],
        }),
      }),
    );
    const user = userEvent.setup();
    renderAccount(backend);
    await user.click(await screen.findByRole('button', { name: 'Check' }));
    expect(await screen.findByText('GitHub accepted the App.')).toBeTruthy();
    expect(screen.getByText(/lacks the Issues permission/)).toBeTruthy();
    expect(screen.getByText(/Grant it on GitHub/)).toBeTruthy();
    expect(calls(made, 'POST', '/v1/connections/c1/verify')).toHaveLength(1);
  });

  it('keeps the plain list of what the account can see one click away', async () => {
    const { backend } = createBackend(
      routesFor({
        'POST /v1/connections/c1/sync': () => ({ accounts: ['oakestra'], repositories: [{ full_name: 'oakestra/docs', private: false, added: false }] }),
      }),
    );
    const user = userEvent.setup();
    renderAccount(backend);
    await user.click(await screen.findByRole('button', { name: 'More actions' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Repositories it can see' }));
    expect(await screen.findByText('oakestra/docs')).toBeTruthy();
    expect(screen.getByText('Not used yet')).toBeTruthy();
  });

  it('explains an account that is still in use when deleting it', async () => {
    const { backend } = createBackend(
      routesFor({ 'DELETE /v1/connections/c1': () => errorResponse(409, 'conflict', 'the connection still has repositories; delete them first') }),
    );
    const user = userEvent.setup();
    renderAccount(backend);
    await user.click(await screen.findByRole('button', { name: 'More actions' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Delete' }));
    await user.click(await screen.findByRole('button', { name: 'Delete account' }));
    expect(await screen.findByText(/still has repositories; delete them first/)).toBeTruthy();
  });

  it('says so when there is no account with this id and leads back to Integrations', async () => {
    const { backend } = createBackend(routesFor());
    renderAccount(backend, 'gone');
    expect(await screen.findByText('Account not found')).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Back to integrations' }).getAttribute('href')).toBe(`/addons/${ADDON_ID}/integrations`);
  });

  it('is read-only for a non-admin', async () => {
    const { backend } = createBackend(routesFor({ ...common(false) }));
    renderAccount(backend);
    expect(await screen.findByRole('heading', { level: 1, name: 'GitHub App' })).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Check' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Edit' })).toBeNull();
  });
});

/** The list item of one model server; list items have no accessible name, so it is found by its text. */
const endpointItem = async (name: string) => {
  const list = await screen.findByRole('list', { name: 'Model servers' });
  const item = within(list).getByText(name).closest('li');
  if (!item) throw new Error(`No list item for ${name}`);
  return item;
};

describe('LLMEndpointsPage', () => {
  it('marks the default and makes another endpoint the default', async () => {
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [endpoint(), endpoint({ id: 'e2', name: 'Local vLLM', is_default: false })],
      'PATCH /v1/llm-endpoints/e2': () => endpoint({ id: 'e2', is_default: true }),
    });
    const user = userEvent.setup();
    render(<LLMEndpointsPage />, backend);
    expect(await screen.findByText('Default')).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Actions for Local vLLM' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Make default' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/llm-endpoints/e2')).toHaveLength(1));
    expect(calls(made, 'PATCH', '/v1/llm-endpoints/e2')[0]?.body).toEqual({ is_default: true });
  });

  it('shows the four checks of an endpoint', async () => {
    const checks = ['models', 'model', 'chat', 'tools'].map((id) => ({ id, ok: id !== 'tools', message: `Check ${id}`, hint: id === 'tools' ? 'Use a tool-calling model.' : undefined }));
    const { backend } = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [endpoint()],
      'POST /v1/llm-endpoints/e1/verify': () => ({ checks }),
    });
    const user = userEvent.setup();
    render(<LLMEndpointsPage />, backend);
    await user.click(await screen.findByRole('button', { name: /^Actions for / }));
    await user.click(await screen.findByRole('menuitem', { name: 'Check' }));
    expect(await screen.findByText('Check tools')).toBeTruthy();
    expect(screen.getAllByRole('listitem').filter((li) => li.getAttribute('data-check')).length).toBe(4);
    expect(screen.getByText(/Use a tool-calling model/)).toBeTruthy();
  });
});

describe('decision model on the Models page', () => {
  it('shows the empty card with what to do next', async () => {
    const { backend } = createBackend({ ...common(), 'GET /v1/llm-endpoints': () => [endpoint()] });
    render(<LLMEndpointsPage />, backend);
    expect(await screen.findByText('Decision model (optional)')).toBeTruthy();
    expect(screen.getByText('Without one, your language model makes every decision.')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Set up decision model' })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'What is a decision model?' })).toBeTruthy();
    expect(screen.queryByText('Decisions')).toBeNull();
  });

  it('shows the configured decision model and removes it with an empty decision_model', async () => {
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [endpoint(), decisionModel()],
      'PATCH /v1/llm-endpoints/e2': () => decisionModel({ decision_model: '' }),
    });
    const user = userEvent.setup();
    render(<LLMEndpointsPage />, backend);
    expect(await screen.findByText('Ready')).toBeTruthy();
    expect(screen.getByText('judge')).toBeTruthy();
    expect(screen.getByText(/\/v1\/systemone/)).toBeTruthy();
    expect(screen.getByText((_, el) => el?.tagName === 'SPAN' && el.textContent === 'Checked 3 minutes ago')).toBeTruthy();
    expect(screen.getByText('Missing info')).toBeTruthy();
    expect(screen.getByText('Bug severity')).toBeTruthy();
    // The badge sits on the endpoint that serves the decision model.
    expect(within(await endpointItem('Local vLLM')).getByText('Decisions')).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'More actions for the decision model' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Delete' }));
    await user.click(await screen.findByRole('button', { name: 'Delete decision model' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/llm-endpoints/e2')).toHaveLength(1));
    expect(calls(made, 'PATCH', '/v1/llm-endpoints/e2')[0]?.body).toEqual({ decision_model: '' });
  });

  it('warns when the decision model does not answer', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [
        endpoint(),
        decisionModel({
          decision_verification: { checks: [{ id: 'decision', ok: false, message: 'The model did not answer.', hint: 'Start it.' }], checked_at: Date.now(), current: true },
        }),
      ],
    });
    render(<LLMEndpointsPage />, backend);
    expect(await screen.findByText('Not answering')).toBeTruthy();
    expect(screen.getByText(/Runs use your language model until it does/)).toBeTruthy();
    expect(screen.getByText('The model did not answer.')).toBeTruthy();
  });

  it('keeps a decisions-only server out of the language model list, also when it is the only server', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [endpoint(), decisionModel({ default_model: '', serves_chat: false })],
    });
    const view = render(<LLMEndpointsPage />, backend);
    const list = await screen.findByRole('list', { name: 'Model servers' });
    expect(within(list).queryByText('Local vLLM')).toBeNull();
    expect(within(list).getByText('Oakestra OpenAI API')).toBeTruthy();
    // The decision model card names it instead.
    expect(screen.getByText('Local vLLM')).toBeTruthy();
    view.unmount();

    const alone = createBackend({ ...common(), 'GET /v1/llm-endpoints': () => [decisionModel({ default_model: '', serves_chat: false })] });
    render(<LLMEndpointsPage />, alone.backend);
    expect(await screen.findByText('No model servers yet')).toBeTruthy();
    expect(screen.queryByRole('list', { name: 'Model servers' })).toBeNull();
  });

  it('says the decision model also answers the conditions of workflows', async () => {
    const { backend } = createBackend({ ...common(), 'GET /v1/llm-endpoints': () => [endpoint(), decisionModel()] });
    render(<LLMEndpointsPage />, backend);
    expect(await screen.findByText(/Answers the yes\/no questions of workflow conditions/)).toBeTruthy();
    expect(screen.getByText('Workflow conditions')).toBeTruthy();
  });

  it('lists decision models first, disables chat-only ones, then saves and shows the check', async () => {
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [endpoint()],
      'POST /v1/llm-endpoints/probe-models': () => ({
        models: ['qwen-7b', 'embed', 'judge'],
        capabilities: { 'qwen-7b': ['chat'], judge: ['chat', 'decisions'] },
      }),
      'PATCH /v1/llm-endpoints/e1': () => endpoint({ decision_model: 'judge' }),
      'POST /v1/llm-endpoints/e1/verify-decision': () => ({
        checks: [{ id: 'decision', ok: true, message: 'The model answered a test decision.' }],
        api: 'systemone',
        latency_ms: 140,
        sample: { question: 'What kind of issue is this?', answers: [{ label: 'feature', probability: 0.04 }, { label: 'bug', probability: 0.94 }] },
      }),
    });
    const user = userEvent.setup();
    render(<LLMEndpointsPage />, backend);
    await user.click(await screen.findByRole('button', { name: 'Set up decision model' }));
    const dialog = await screen.findByRole('dialog');
    // The only endpoint is preselected and its models load by themselves.
    await waitFor(() => expect(calls(made, 'POST', '/v1/llm-endpoints/probe-models')).toHaveLength(1));
    expect(calls(made, 'POST', '/v1/llm-endpoints/probe-models')[0]?.body).toEqual({ base_url: 'http://10.0.0.1:8095/v1', endpoint_id: 'e1' });
    await user.click(await within(dialog).findByRole('combobox', { name: 'Model' }));
    const options = await screen.findAllByRole('option');
    expect(options.map((o) => o.textContent)).toEqual(['judgeDecisions', 'embed', 'qwen-7bChat only']);
    expect(options[2]?.getAttribute('aria-disabled')).toBe('true');
    expect(options[0]?.getAttribute('aria-disabled')).not.toBe('true');
    await user.click(options[0] as HTMLElement);

    await user.click(within(dialog).getByRole('button', { name: 'Save and check' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/llm-endpoints/e1')).toHaveLength(1));
    expect(calls(made, 'PATCH', '/v1/llm-endpoints/e1')[0]?.body).toEqual({ decision_model: 'judge' });
    expect(await within(dialog).findByText('The model answered a test decision.')).toBeTruthy();
    const bars = within(within(dialog).getByRole('list', { name: 'Sample answer' })).getAllByRole('listitem');
    expect(bars.map((b) => b.textContent)).toEqual(['bug94%', 'feature4%']);
  });

  it('creates a decisions-only endpoint for another server', async () => {
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [],
      'POST /v1/llm-endpoints/probe-models': () => ({ models: ['judge'] }),
      'POST /v1/llm-endpoints': () => new Response(JSON.stringify(decisionModel({ id: 'e5', serves_chat: false })), { status: 201 }),
      'POST /v1/llm-endpoints/e5/verify-decision': () => ({ checks: [{ id: 'decision', ok: true, message: 'Fine.' }], api: 'decisions' }),
    });
    const user = userEvent.setup();
    render(<LLMEndpointsPage />, backend);
    await user.click(await screen.findByRole('button', { name: 'Set up decision model' }));
    const dialog = await screen.findByRole('dialog');
    await user.type(within(dialog).getByLabelText('Address'), 'http://10.0.0.9:8095/v1');
    await user.type(within(dialog).getByLabelText('API key'), 'sk-ooa-x');
    await user.click(within(dialog).getByRole('button', { name: 'Load models' }));
    // No capabilities reported: the model can simply be typed.
    await waitFor(() => expect(calls(made, 'POST', '/v1/llm-endpoints/probe-models').length).toBeGreaterThan(0));
    await user.type(within(dialog).getByLabelText('Model'), 'judge');
    await user.click(within(dialog).getByRole('button', { name: 'Save and check' }));
    await waitFor(() => expect(calls(made, 'POST', '/v1/llm-endpoints')).toHaveLength(1));
    expect(calls(made, 'POST', '/v1/llm-endpoints')[0]?.body).toMatchObject({
      base_url: 'http://10.0.0.9:8095/v1',
      api_key: 'sk-ooa-x',
      default_model: '',
      decision_model: 'judge',
    });
    expect(await within(dialog).findByText('Fine.')).toBeTruthy();
  });
});

describe('optional setup step', () => {
  it('shows the decision model step as optional and leaves it out of the count', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/setup': () => setupFixture({ oakestra: 'done', public_url: 'done', forge_connection: 'todo' }),
      'GET /v1/connections': () => [],
    });
    render(<SetupPage />, backend);
    expect(await screen.findByText('2/5 steps done')).toBeTruthy();
    const step = screen.getByRole('button', { name: /Add a decision model/ });
    expect(within(step).getByText('Optional')).toBeTruthy();
    expect(step.getAttribute('aria-expanded')).toBe('false');
    // The first required step stays the one that is open, never an optional one.
    expect(screen.queryAllByRole('button', { expanded: true })).toEqual([]);
  });

  it('is complete without it, and Skip for now is remembered', async () => {
    const all = Object.fromEntries(['oakestra', 'public_url', 'forge_connection', 'forge_access', 'llm_endpoint', 'workflow', 'test_run'].map((id) => [id, 'done' as const]));
    const { backend } = createBackend({ ...common(), 'GET /v1/setup': () => setupFixture(all), 'GET /v1/llm-endpoints': () => [endpoint()] });
    const user = userEvent.setup();
    const preferences = createMemoryPreferenceStore();
    renderInHost(
      <TooltipProvider>
        <SetupPage />
      </TooltipProvider>,
      { addon: { addonId: ADDON_ID }, backend, preferences, user: { username: 'admin' } },
    );
    expect(await screen.findByText('Setup is complete')).toBeTruthy();
    expect(screen.getByText('5/5 steps done')).toBeTruthy();
    await user.click(screen.getByRole('button', { name: /Add a decision model/ }));
    expect(screen.getByRole('button', { name: 'Set up decision model' })).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Skip for now' }));
    expect(preferences.get(preferenceKey('admin', ADDON_ID, 'setup.skipped.decision_model'))).toBe('true');
    expect(screen.getByRole('button', { name: /Add a decision model/ }).getAttribute('aria-expanded')).toBe('false');
  });
});

describe('decisions in a step', () => {
  it('shows who decided and the probabilities, with labels below the threshold greyed', async () => {
    const decisions = {
      model: 'judge',
      depth: 'fast',
      duration_ms: 800,
      threshold: 0.7,
      type: { bug: 0.94, feature: 0.04 },
      labels: { bug: 0.91, docs: 0.61 },
      duplicates: { '12': 0.3 },
    };
    const { backend } = createBackend({
      ...common(),
      ...stepRun,
      'GET /v1/jobs/j2': () =>
        jobDetail({
          id: 'j2',
          kit: 'triage',
          decision_model: 'judge',
          result: { decisions },
          preview: { kind: 'comment', body: 'Looks like a bug.', labels: ['bug'], posted: false },
        }),
    });
    renderStep(backend, 'j2');
    expect(await screen.findByText((_, el) => el?.tagName === 'SPAN' && /^judge decided everything in 800 ms$/.test(el.textContent ?? ''))).toBeTruthy();
    const labels = within(screen.getByRole('list', { name: 'Labels' })).getAllByRole('listitem');
    expect(labels.map((l) => l.textContent)).toEqual(['bug91%', 'docsLeft out (61%, below 70%)']);
    expect(within(screen.getByRole('list', { name: 'Issue type' })).getAllByRole('listitem')[0]?.textContent).toBe('bug94%');
    expect(screen.getByText('#12')).toBeTruthy();
  });
});

describe('a platform without a module of its own', () => {
  const tokenSetup = (status: Record<string, 'done' | 'todo' | 'blocked'>) =>
    setupFixture(
      { oakestra: 'done', public_url: 'done', ...status },
      { forge_connection: { platform: 'faketoken', title: 'Connect Fake' }, forge_access: { platform: 'faketoken' } },
    );

  it('draws the connection step from the descriptor and saves with the token', async () => {
    let verified = false;
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/platforms': () => [tokenPlatform()],
      'GET /v1/setup': () => tokenSetup({ forge_connection: verified ? 'done' : 'todo', forge_access: verified ? 'todo' : 'blocked' }),
      'GET /v1/connections': () => [],
      'POST /v1/connections': () => new Response(JSON.stringify(connection({ kind: 'faketoken' })), { status: 201 }),
      'POST /v1/setup/:step/verify': () => {
        verified = true;
        return tokenSetup({ forge_connection: 'done' }).steps[2];
      },
    });
    const user = userEvent.setup();
    render(<SetupPage />, backend);
    await openStep(/Connect Fake/);

    await user.type(await screen.findByLabelText('Access token'), 'tok-1');
    await user.click(screen.getByRole('button', { name: 'Save and check' }));
    await waitFor(() => expect(calls(made, 'POST', '/v1/setup/forge_connection/verify')).toHaveLength(1));
    expect(calls(made, 'POST', '/v1/connections')[0]?.body).toEqual({ kind: 'faketoken', name: 'Access token', config: {}, secret: 'tok-1' });
    // GitHub's own steps never show up for another platform.
    expect(screen.queryByRole('button', { name: 'Create the GitHub App on GitHub' })).toBeNull();
  });

  it('words the access step with the platform and links to the install page of the connection', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/platforms': () => [tokenPlatform()],
      'GET /v1/setup': () => tokenSetup({ forge_connection: 'done', forge_access: 'todo' }),
      'GET /v1/connections': () => [connection({ kind: 'faketoken', base_url: 'https://fake.example', config: {}, install_url: 'https://fake.example/install' })],
      'POST /v1/connections/c1/sync': () => ({ accounts: [], repositories: [] }),
    });
    render(<SetupPage />, backend);
    await openStep(/Install the App on your repositories/);
    const link = await screen.findByRole('link', { name: /Install on Fake/ });
    expect(link.getAttribute('href')).toBe('https://fake.example/install');
    expect(await screen.findByText('The access token can see no repository yet.')).toBeTruthy();
  });
});

describe('installing the GitHub App', () => {
  const installStep = (over: Record<string, unknown> = {}) =>
    setupFixture({ oakestra: 'done', public_url: 'done', forge_connection: 'done', forge_access: 'todo' }, { forge_access: over });
  const sync = () => ({ accounts: [], repositories: [] });

  it('links to the install page of the App when the connection has one', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/setup': () => installStep(),
      'GET /v1/connections': () => [connection({ install_url: 'https://github.com/apps/oak/installations/new' })],
      'POST /v1/connections/c1/sync': sync,
    });
    render(<SetupPage />, backend);
    await openStep(/Install the App on your repositories/);
    const link = await screen.findByRole('link', { name: /Install on GitHub/ });
    expect(link.getAttribute('href')).toBe('https://github.com/apps/oak/installations/new');
    expect(link.getAttribute('target')).toBe('_blank');
  });

  it('prefers the action of the step', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/setup': () =>
        installStep({ action: { kind: 'install', label: 'Install it now', url: 'https://github.com/apps/other/installations/new' } }),
      'GET /v1/connections': () => [connection({ install_url: 'https://github.com/apps/oak/installations/new' })],
      'POST /v1/connections/c1/sync': sync,
    });
    render(<SetupPage />, backend);
    await openStep(/Install the App on your repositories/);
    const link = await screen.findByRole('link', { name: /Install it now/ });
    expect(link.getAttribute('href')).toBe('https://github.com/apps/other/installations/new');
  });

  it('falls back to the GitHub Apps page while the install address is unknown', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/setup': () => installStep(),
      'GET /v1/connections': () => [connection()],
      'POST /v1/connections/c1/sync': sync,
    });
    render(<SetupPage />, backend);
    await openStep(/Install the App on your repositories/);
    const link = await screen.findByRole('link', { name: /Open your GitHub Apps on GitHub/ });
    expect(link.getAttribute('href')).toBe('https://github.com/settings/apps');
  });
});

describe('connection fields and errors', () => {
  it('shows the last error of a connection in the list, whole', async () => {
    const message = 'GitHub rejected the App key. Generate a new private key on the App page and upload it under Edit.';
    const { backend } = createBackend({ ...common(), 'GET /v1/connections': () => [connection({ last_error: message })], 'GET /v1/repositories': () => [], 'GET /v1/integrations': () => [] });
    render(<IntegrationsPage />, backend);
    expect(await screen.findByText(message)).toBeTruthy();
  });

  it.each([
    ['private_key', 'The private key is not a valid RSA key.', /not a valid RSA key/],
    ['app_id', 'The App ID must be a number.', /must be a number/],
    ['base_url', 'The address must start with https://.', /must start with https/],
  ])('puts a %s error at its field in the connection dialog', async (field, message, pattern) => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/connections': () => [connection()],
      'GET /v1/repositories': () => [],
      'GET /v1/integrations': () => [],
      'PATCH /v1/connections/c1': () => errorResponse(422, 'invalid', `${field}: ${message}`),
    });
    const user = userEvent.setup();
    render(<IntegrationsPage />, backend);
    await user.click(await screen.findByRole('button', { name: 'Actions for GitHub App' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Edit' }));
    const dialog = await screen.findByRole('dialog');
    await user.click(within(dialog).getByRole('button', { name: 'Save and check' }));
    const text = await within(dialog).findByText(pattern);
    expect(text.closest('[data-invalid="true"]')).toBeTruthy();
    expect(within(dialog).queryByText('Could not save the account')).toBeNull();
  });

  it('puts a private_key error at the field in the setup step', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/connections': () => [],
      'POST /v1/connections': () => errorResponse(422, 'invalid', 'private_key: This is not an RSA key.'),
    });
    const user = userEvent.setup();
    render(<SetupPage />, backend);
    await openStep(/Create the GitHub App/);
    await user.type(await screen.findByLabelText('App ID'), '12345');
    await user.upload(screen.getByLabelText('Private key'), new File([PEM], 'app.pem'));
    await user.click(screen.getByRole('button', { name: 'Save and check' }));
    const text = await screen.findByText('This is not an RSA key.');
    expect(text.closest('[data-invalid="true"]')).toBeTruthy();
  });
});

describe('language model step', () => {
  it('asks for a check of a model nobody checked, and runs it only on the button', async () => {
    const todo = setupFixture(
      { oakestra: 'done', public_url: 'done', forge_connection: 'done', forge_access: 'done', llm_endpoint: 'todo' },
      { llm_endpoint: { message: 'The model "m" has not been checked yet.', hint: 'Press Check to send the model a short test question.' } },
    );
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/setup': () => todo,
      'GET /v1/llm-endpoints': () => [endpoint()],
      'POST /v1/setup/:step/verify': () => ({ ...todo.steps[4], status: 'done', checked_at: Date.now() }),
    });
    const user = userEvent.setup();
    render(<SetupPage />, backend);
    expect(await screen.findByText('The model "m" has not been checked yet.')).toBeTruthy();
    expect(screen.queryByText(/Last checked/)).toBeNull();
    expect(calls(made, 'POST', '/v1/setup/llm_endpoint/verify')).toHaveLength(0);
    await user.click(await screen.findByRole('button', { name: 'Check' }));
    await waitFor(() => expect(calls(made, 'POST', '/v1/setup/llm_endpoint/verify')).toHaveLength(1));
  });

  it('says why a finished step behind an unfinished one is not checked again', async () => {
    const checklist = setupFixture({ oakestra: 'done', public_url: 'failing', llm_endpoint: 'done' });
    const message = 'Finish the step "Make the addon reachable from your worker nodes" first.';
    const { backend } = createBackend({
      ...common(),
      'GET /v1/setup': () => checklist,
      'GET /v1/llm-endpoints': () => [endpoint()],
      'POST /v1/setup/:step/verify': () => ({ ...checklist.steps.find((s) => s.id === 'llm_endpoint'), status: 'blocked', message }),
    });
    const user = userEvent.setup();
    const { container } = render(<SetupPage />, backend);
    await waitFor(() => expect(container.querySelector('[data-step="llm_endpoint"] h2 button')).not.toBeNull());
    await user.click(container.querySelector('[data-step="llm_endpoint"] h2 button')!);
    expect(screen.queryByText(message)).toBeNull();
    await user.click(await screen.findByRole('button', { name: /^Check/ }));
    expect(await screen.findByText(message)).toBeInTheDocument();
  });

  it('shows the stored result with its age to readers', async () => {
    const { backend } = createBackend({
      ...common(false),
      'GET /v1/setup': () =>
        setupFixture(
          { oakestra: 'done', public_url: 'done', forge_connection: 'done', forge_access: 'done', llm_endpoint: 'failing' },
          {
            llm_endpoint: {
              message: 'The model answered in plain text instead of calling the test tool.',
              hint: 'Switch on tool calling.',
              checked_at: Date.now() - 3 * 3_600_000,
            },
          },
        ),
      'GET /v1/llm-endpoints': () => [endpoint()],
    });
    render(<SetupPage />, backend);
    expect(await screen.findByText(/instead of calling the test tool/)).toBeTruthy();
    expect(screen.getByText((_, el) => el?.tagName === 'P' && /^Last checked .*3 hours ago\.$/.test(el.textContent ?? ''))).toBeTruthy();
    expect(screen.queryByRole('button', { name: /^Check/ })).toBeNull();
  });
});

describe('loading models before saving an endpoint', () => {
  const llmSetup = () => setupFixture({ oakestra: 'done', public_url: 'done', forge_connection: 'done', forge_access: 'done', llm_endpoint: 'todo' });

  it('loads the models, lets one be picked, and only then saves', async () => {
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [],
      // An embedding model arrives with an empty list: the backend only passes on chat and decisions.
      'POST /v1/llm-endpoints/probe-models': () => ({
        models: ['bge-m3', 'judge', 'qwen-7b', 'llama-70b'],
        capabilities: { 'bge-m3': [], judge: ['decisions'], 'qwen-7b': ['chat'], 'llama-70b': ['chat', 'decisions'] },
      }),
      'POST /v1/llm-endpoints': () => new Response(JSON.stringify(endpoint({ id: 'e9' })), { status: 201 }),
      'POST /v1/llm-endpoints/e9/verify': () => ({ checks: [{ id: 'chat', ok: true, message: 'The model answered.' }] }),
    });
    const user = userEvent.setup();
    render(<LLMEndpointsPage />, backend);
    await user.click((await screen.findAllByRole('button', { name: /Add model server/ }))[0] as HTMLElement);
    const dialog = await screen.findByRole('dialog');
    await user.type(within(dialog).getByLabelText('Address'), 'http://10.0.0.1:8095/v1');
    await user.type(within(dialog).getByLabelText('API key'), 'sk-ooa-secret');
    await user.click(within(dialog).getByRole('button', { name: 'Load models' }));
    await waitFor(() => expect(calls(made, 'POST', '/v1/llm-endpoints/probe-models').length).toBeGreaterThan(0));
    expect(calls(made, 'POST', '/v1/llm-endpoints/probe-models')[0]?.body).toEqual({
      base_url: 'http://10.0.0.1:8095/v1',
      api_key: 'sk-ooa-secret',
    });
    expect(calls(made, 'POST', '/v1/llm-endpoints')).toHaveLength(0);

    await user.click(await within(dialog).findByRole('combobox', { name: 'Model' }));
    expect(await screen.findByRole('option', { name: 'qwen-7b' })).toBeTruthy();
    expect(screen.queryByRole('option', { name: 'bge-m3' })).toBeNull();
    expect(screen.queryByRole('option', { name: 'judge' })).toBeNull();
    await user.click(await screen.findByRole('option', { name: 'llama-70b' }));
    await user.click(within(dialog).getByRole('button', { name: 'Save and check' }));
    await waitFor(() => expect(calls(made, 'POST', '/v1/llm-endpoints')).toHaveLength(1));
    expect(calls(made, 'POST', '/v1/llm-endpoints')[0]?.body).toMatchObject({
      base_url: 'http://10.0.0.1:8095/v1',
      api_key: 'sk-ooa-secret',
      default_model: 'llama-70b',
    });
    expect(await within(dialog).findByText('The model answered.')).toBeTruthy();
  });

  it('refuses to save without a model', async () => {
    const { backend, calls: made } = createBackend({ ...common(), 'GET /v1/llm-endpoints': () => [] });
    const user = userEvent.setup();
    render(<LLMEndpointsPage />, backend);
    await user.click((await screen.findAllByRole('button', { name: /Add model server/ }))[0] as HTMLElement);
    const dialog = await screen.findByRole('dialog');
    await user.type(within(dialog).getByLabelText('Address'), 'http://10.0.0.1:8095/v1');
    await user.click(within(dialog).getByRole('button', { name: 'Save and check' }));
    expect(await within(dialog).findByText(/Choose a model/)).toBeTruthy();
    expect(calls(made, 'POST', '/v1/llm-endpoints')).toHaveLength(0);
  });

  it('shows a failed probe at the address and still accepts a typed model', async () => {
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/setup': llmSetup,
      'GET /v1/llm-endpoints': () => [],
      'POST /v1/llm-endpoints/probe-models': () => errorResponse(502, 'bad_gateway', 'The server at that address did not answer.'),
      'POST /v1/llm-endpoints': () => new Response(JSON.stringify(endpoint({ id: 'e9' })), { status: 201 }),
      'POST /v1/setup/:step/verify': () => ({ ...llmSetup().steps[4] }),
    });
    const user = userEvent.setup();
    render(<SetupPage />, backend);
    const address = await screen.findByLabelText('Address');
    await user.type(address, 'http://10.0.0.1:8095/v1');
    await user.click(screen.getByRole('button', { name: 'Load models' }));
    const text = await screen.findByText(/did not answer/);
    expect(text.closest('[data-invalid="true"]')).toBeTruthy();
    await user.type(screen.getByLabelText('Model'), 'my-model');
    await user.click(screen.getByRole('button', { name: 'Save and check' }));
    await waitFor(() => expect(calls(made, 'POST', '/v1/llm-endpoints')).toHaveLength(1));
    expect(calls(made, 'POST', '/v1/llm-endpoints')[0]?.body).toMatchObject({ default_model: 'my-model' });
  });

  it('drops the "choose a model" message once the models load after a failed try', async () => {
    let probes = 0;
    const { backend } = createBackend({
      ...common(),
      'GET /v1/setup': llmSetup,
      'GET /v1/llm-endpoints': () => [],
      'POST /v1/llm-endpoints/probe-models': () =>
        ++probes === 1 ? errorResponse(502, 'bad_gateway', 'The server refused the API key.') : { models: ['qwen-7b'] },
    });
    const user = userEvent.setup();
    render(<SetupPage />, backend);
    await user.type(await screen.findByLabelText('Address'), 'http://10.0.0.1:8095/v1');
    await user.click(screen.getByRole('button', { name: 'Load models' }));
    expect(await screen.findByText(/refused the API key/)).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Save and check' }));
    expect(await screen.findByText(/Choose a model/)).toBeTruthy();

    await user.type(screen.getByLabelText('API key'), 'sk-ooa-right');
    await user.click(screen.getByRole('button', { name: 'Load models' }));
    expect(await screen.findByRole('combobox')).toBeTruthy();
    expect(screen.queryByText(/Choose a model\. Press/)).toBeNull();
    expect(screen.queryByText(/refused the API key/)).toBeNull();
  });

  it('drops a save error at a field once that field is edited', async () => {
    const { backend } = createBackend({
      ...common(),
      'GET /v1/setup': llmSetup,
      'GET /v1/llm-endpoints': () => [],
      'POST /v1/llm-endpoints': () => errorResponse(422, 'invalid', 'api_key: is too long to be an API key'),
    });
    const user = userEvent.setup();
    render(<SetupPage />, backend);
    await user.type(await screen.findByLabelText('Address'), 'http://10.0.0.1:8095/v1');
    await user.type(screen.getByLabelText('Model'), 'my-model');
    await user.click(screen.getByRole('button', { name: 'Save and check' }));
    expect(await screen.findByText(/too long to be an API key/)).toBeTruthy();
    await user.type(screen.getByLabelText('Model'), 'x');
    expect(screen.getByText(/too long to be an API key/)).toBeTruthy();
    await user.type(screen.getByLabelText('API key'), 'k');
    expect(screen.queryByText(/too long to be an API key/)).toBeNull();
  });

  it('loads on blur once address and key are filled', async () => {
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/setup': llmSetup,
      'GET /v1/llm-endpoints': () => [],
      'POST /v1/llm-endpoints/probe-models': () => ({ models: ['qwen-7b'] }),
    });
    const user = userEvent.setup();
    render(<SetupPage />, backend);
    await user.type(await screen.findByLabelText('Address'), 'http://10.0.0.1:8095/v1');
    await user.type(screen.getByLabelText('API key'), 'sk-ooa-secret');
    await user.tab();
    await waitFor(() => expect(calls(made, 'POST', '/v1/llm-endpoints/probe-models')).toHaveLength(1));
    expect(await screen.findByRole('combobox')).toBeTruthy();
  });

  it('asks with the endpoint id when editing without retyping the key', async () => {
    const { backend, calls: made } = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [endpoint()],
      'POST /v1/llm-endpoints/probe-models': () => ({ models: ['qwen-7b', 'llama-70b'] }),
    });
    const user = userEvent.setup();
    render(<LLMEndpointsPage />, backend);
    await user.click(await screen.findByRole('button', { name: 'Actions for Oakestra OpenAI API' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Edit' }));
    const dialog = await screen.findByRole('dialog');
    await user.click(within(dialog).getByRole('button', { name: 'Load models' }));
    await waitFor(() => expect(calls(made, 'POST', '/v1/llm-endpoints/probe-models')).toHaveLength(1));
    expect(calls(made, 'POST', '/v1/llm-endpoints/probe-models')[0]?.body).toEqual({
      base_url: 'http://10.0.0.1:8095/v1',
      endpoint_id: 'e1',
    });
  });
});
