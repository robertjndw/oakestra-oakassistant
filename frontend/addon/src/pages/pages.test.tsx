import { renderInHost } from '@oakestra/dashboard-sdk/testing';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

import { createBackend, errorResponse, type RecordedCall } from '../../test/backend';
import {
  adminMe,
  connection,
  decisionModel,
  endpoint,
  features,
  job,
  jobDetail,
  memberMe,
  PEM,
  repository,
  setupFixture,
  triageOutcomes,
} from '../../test/fixtures';
import addon from '../index';
import { ConnectionsPage } from './ConnectionsPage';
import { JobsPage } from './JobsPage';
import { LandingPage } from './LandingPage';
import { LLMEndpointsPage } from './LLMEndpointsPage';
import { RepositoriesPage } from './RepositoriesPage';
import { SettingsPage } from './SettingsPage';
import { SetupPage } from './SetupPage';

const render = (ui: React.ReactElement, addonFetch: (r: Request) => Promise<Response>) =>
  renderInHost(ui, { addon: { addonId: ADDON_ID }, addonFetch });

// The definition's route types are a union of literal shapes; the tests only read these fields.
const routes = [...addon.routes] as { path?: string; roles?: readonly string[] }[];

/** The routes every page reads. */
const common = (admin = true) => ({
  'GET /v1/me': () => (admin ? adminMe() : memberMe()),
  'GET /v1/features': features,
  'GET /v1/setup': () => setupFixture({ oakestra: 'done', public_url: 'done', github_app: 'todo' }),
});

const calls = (list: RecordedCall[], method: string, path: string) =>
  list.filter((c) => c.method === method && c.path === path);

describe('addon definition', () => {
  it('exposes the pages, with Settings admin only', () => {
    const paths = routes.map((r) => r.path ?? '(index)');
    expect(paths).toEqual(['(index)', 'setup', 'repositories', 'jobs', 'connections', 'llm-endpoints', 'settings']);
    expect(routes.find((r) => r.path === 'settings')?.roles).toEqual(['Admin']);
    expect(routes.filter((r) => r.roles).length).toBe(1);
  });

  it('lists every page in the nav, Setup included', () => {
    const [item] = addon.contributions?.['nav.items'] ?? [];
    expect(item?.children?.map((c) => c.label)).toEqual([
      'Setup',
      'Repositories',
      'Jobs',
      'Connections',
      'Models',
      'Settings',
    ]);
    expect(item?.children?.find((c) => c.id === 'settings')?.roles).toEqual(['Admin']);
  });
});

describe('SetupPage', () => {
  it('opens only the first step that is not done and locks the blocked ones', async () => {
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/setup': () =>
        setupFixture(
          { oakestra: 'done', public_url: 'done', github_app: 'todo', github_install: 'blocked' },
          { github_install: { message: 'Finish the step "Create the GitHub App" first.' } },
        ),
      'GET /v1/connections': () => [],
    });
    render(<SetupPage />, addonFetch);

    expect(await screen.findByText('2 of 7 steps done')).toBeTruthy();
    const open = (await screen.findAllByRole('button', { expanded: true })).map((b) => b.textContent);
    expect(open).toHaveLength(1);
    expect(open[0]).toContain('Create the GitHub App');
    // Done steps are collapsed with their own message, not hidden.
    expect(screen.getByRole('button', { name: /Connect to Oakestra/, expanded: false })).toBeTruthy();
    // A locked step is no button and shows the backend's words.
    expect(screen.queryByRole('button', { name: /Install the App on your repositories/ })).toBeNull();
    expect(screen.getByText('Finish the step "Create the GitHub App" first.')).toBeTruthy();
  });

  it('shows a failing check with its message and hint', async () => {
    const { addonFetch } = createBackend({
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
    render(<SetupPage />, addonFetch);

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
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/setup': () =>
        setupFixture({
          oakestra: 'done',
          public_url: 'done',
          github_app: verified ? 'done' : 'todo',
          github_install: verified ? 'todo' : 'blocked',
        }),
      'GET /v1/connections': () => [],
      'POST /v1/connections': () => new Response(JSON.stringify(connection()), { status: 201 }),
      'POST /v1/setup/:step/verify': () => {
        verified = true;
        return { ...setupFixture({ github_app: 'done' }).steps[2] };
      },
    });
    const user = userEvent.setup();
    render(<SetupPage />, addonFetch);

    await user.type(await screen.findByLabelText('App ID'), '12345');
    await user.upload(screen.getByLabelText('Private key'), new File([PEM], 'app.private-key.pem'));
    await user.click(screen.getByRole('button', { name: 'Save and check' }));

    await waitFor(() => expect(screen.getByText('3 of 7 steps done')).toBeTruthy());
    const trail = made.map((c) => `${c.method} ${c.path}`);
    const create = trail.indexOf('POST /v1/connections');
    const verify = trail.indexOf('POST /v1/setup/github_app/verify');
    const refetch = trail.indexOf('GET /v1/setup', verify);
    expect(create).toBeGreaterThan(-1);
    expect(verify).toBeGreaterThan(create);
    expect(refetch).toBeGreaterThan(verify);
    expect(calls(made, 'POST', '/v1/connections')[0]?.body).toMatchObject({
      name: 'GitHub App',
      app_id: '12345',
      private_key: PEM.trim(),
    });
  });

  it('refuses a file that is not a private key before calling the backend', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/connections': () => [],
    });
    const user = userEvent.setup();
    render(<SetupPage />, addonFetch);
    await user.type(await screen.findByLabelText('App ID'), '12345');
    await user.type(screen.getByLabelText('Or paste the content of the file'), 'hello');
    await user.click(screen.getByRole('button', { name: 'Save and check' }));
    expect(await screen.findByText(/does not look like a private key/)).toBeTruthy();
    expect(calls(made, 'POST', '/v1/connections')).toHaveLength(0);
  });

  it('runs the test and shows the preview with the notice that nothing was posted', async () => {
    let polled = 0;
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/setup': () =>
        setupFixture({
          oakestra: 'done',
          public_url: 'done',
          github_app: 'done',
          github_install: 'done',
          llm_endpoint: 'done',
          repository: 'done',
          test_run: 'todo',
        }),
      'GET /v1/repositories': () => [repository()],
      'POST /v1/jobs': () => new Response(JSON.stringify(job({ id: 'j9', state: 'queued', dry_run: true })), { status: 201 }),
      'GET /v1/jobs/j9': () => {
        polled += 1;
        return jobDetail({
          id: 'j9',
          dry_run: true,
          state: polled > 1 ? 'done' : 'running',
          preview: polled > 1 ? { kind: 'review', verdict: 'comment', body: 'Looks good, one nit.', posted: false, comments: [{ path: 'main.go', line: 7, body: 'Rename this.' }] } : undefined,
        });
      },
      'POST /v1/setup/:step/verify': () => setupFixture({ test_run: 'done' }).steps[6],
    });
    const user = userEvent.setup();
    render(<SetupPage />, addonFetch);

    await user.type(await screen.findByLabelText('Issue or pull request number'), '42');
    await user.click(screen.getByRole('button', { name: 'Run test' }));

    expect(await screen.findByText('Nothing was posted', {}, { timeout: 8000 })).toBeTruthy();
    expect(screen.getByText('Looks good, one nit.')).toBeTruthy();
    expect(screen.getByText('Rename this.')).toBeTruthy();
    expect(calls(made, 'POST', '/v1/jobs')[0]?.body).toEqual({
      repository_id: 'r1',
      feature: 'pr_review',
      number: 42,
      dry_run: true,
    });
    await waitFor(() => expect(calls(made, 'POST', '/v1/setup/test_run/verify')).toHaveLength(1));
  }, 15000);

  it('is read-only for a non-admin', async () => {
    const { addonFetch } = createBackend({
      ...common(false),
      'GET /v1/connections': () => [],
    });
    render(<SetupPage />, addonFetch);
    expect(await screen.findByText('Only an administrator can change this')).toBeTruthy();
    expect(screen.getByText('2 of 7 steps done')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Save and check' })).toBeNull();
    expect(screen.queryByLabelText('App ID')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Check again' })).toBeNull();
  });

  it('shows the all-done state when setup is complete', async () => {
    const all = Object.fromEntries(['oakestra', 'public_url', 'github_app', 'github_install', 'llm_endpoint', 'repository', 'test_run'].map((id) => [id, 'done' as const]));
    const { addonFetch } = createBackend({ ...common(), 'GET /v1/setup': () => setupFixture(all) });
    render(<SetupPage />, addonFetch);
    expect(await screen.findByText('Setup is complete')).toBeTruthy();
    expect(screen.getByText('7 of 7 steps done')).toBeTruthy();
    expect(screen.queryAllByRole('button', { expanded: true })).toHaveLength(0);
  });
});

describe('LandingPage', () => {
  it('opens Repositories once setup is complete', async () => {
    const all = Object.fromEntries(['oakestra', 'public_url', 'github_app', 'github_install', 'llm_endpoint', 'repository', 'test_run'].map((id) => [id, 'done' as const]));
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/setup': () => setupFixture(all),
      'GET /v1/repositories': () => [],
    });
    render(<LandingPage />, addonFetch);
    expect(await screen.findByText('No repositories yet')).toBeTruthy();
  });

  it('opens the checklist while setup is incomplete', async () => {
    const { addonFetch } = createBackend({ ...common(), 'GET /v1/connections': () => [] });
    render(<LandingPage />, addonFetch);
    expect(await screen.findByText('2 of 7 steps done')).toBeTruthy();
  });
});

describe('RepositoriesPage', () => {
  it('shows the empty state when nothing is configured', async () => {
    const { addonFetch } = createBackend({ ...common(), 'GET /v1/repositories': () => [] });
    render(<RepositoriesPage />, addonFetch);
    expect(await screen.findByText('No repositories yet')).toBeTruthy();
    expect(screen.getAllByRole('button', { name: /Add repository/ }).length).toBeGreaterThan(0);
  });

  it('shows the backend message when the call fails', async () => {
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/repositories': () => errorResponse(500, 'internal', 'database is locked'),
    });
    render(<RepositoriesPage />, addonFetch);
    expect(await screen.findByText(/database is locked/)).toBeTruthy();
  });

  it('shows the setup banner while the checklist is open', async () => {
    const { addonFetch } = createBackend({ ...common(), 'GET /v1/repositories': () => [] });
    render(<RepositoriesPage />, addonFetch);
    expect(await screen.findByText('Setup: 2 of 7 done')).toBeTruthy();
  });

  it('lists repositories with their modes and last error, and pauses one with the switch', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/repositories': () => [repository({ last_error: 'GitHub rejected the token.' })],
      'PATCH /v1/repositories/r1': () => repository({ enabled: false }),
    });
    const user = userEvent.setup();
    render(<RepositoriesPage />, addonFetch);
    expect(await screen.findByText('oakestra/oakestra')).toBeTruthy();
    expect(screen.getByText('Pull request review: Suggest')).toBeTruthy();
    expect(screen.getByText('Issue triage: Off')).toBeTruthy();
    expect(screen.getByText('GitHub rejected the token.')).toBeTruthy();
    await user.click(screen.getByRole('switch', { name: 'Watch oakestra/oakestra' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/repositories/r1')).toHaveLength(1));
    expect(calls(made, 'PATCH', '/v1/repositories/r1')[0]?.body).toEqual({ enabled: false });
  });

  it('adds a repository picked from the ones the App can see', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/repositories': () => [],
      'GET /v1/connections': () => [connection()],
      'POST /v1/connections/c1/sync': () => ({
        accounts: ['oakestra'],
        repositories: [
          { full_name: 'oakestra/docs', private: false, added: false },
          { full_name: 'oakestra/oakestra', private: true, added: false },
        ],
      }),
      'POST /v1/repositories': () => new Response(JSON.stringify(repository({ full_name: 'oakestra/docs' })), { status: 201 }),
    });
    const user = userEvent.setup();
    render(<RepositoriesPage />, addonFetch);
    await user.click((await screen.findAllByRole('button', { name: /Add repository/ }))[0] as HTMLElement);
    await user.click(await screen.findByLabelText('oakestra/docs'));
    await user.click(within(screen.getByRole('radiogroup', { name: 'Pull request review mode' })).getByRole('radio', { name: 'Apply' }));
    await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Add repository' }));
    await waitFor(() => expect(calls(made, 'POST', '/v1/repositories')).toHaveLength(1));
    expect(calls(made, 'POST', '/v1/repositories')[0]?.body).toMatchObject({
      connection_id: 'c1',
      full_name: 'oakestra/docs',
      features: { pr_review: { mode: 'apply' }, issue_triage: { mode: 'suggest' } },
    });
  });
});

describe('JobsPage', () => {
  it('shows the empty state and asks for jobs without a filter', async () => {
    const { addonFetch, calls: made } = createBackend({ ...common(), 'GET /v1/jobs': () => [] });
    render(<JobsPage />, addonFetch);
    expect(await screen.findByText('No jobs yet')).toBeTruthy();
    expect(calls(made, 'GET', '/v1/jobs')[0]?.query.toString()).toBe('');
  });

  it('falls back to tokens or a placeholder while steps and limits are unknown', async () => {
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/jobs': () => [
        job({ id: 'j1', llm_usage: { requests: 2, steps: 0, prompt_tokens: 2000, completion_tokens: 300 }, limits: undefined }),
        job({ id: 'j2', state: 'queued', llm_usage: { requests: 0, steps: 0, prompt_tokens: 0, completion_tokens: 0 }, limits: undefined }),
        job({ id: 'j3', state: 'failed', llm_usage: { requests: 0, steps: 0, prompt_tokens: 0, completion_tokens: 0 }, limits: undefined }),
      ],
    });
    render(<JobsPage />, addonFetch);
    expect(await screen.findByText('2.3K tokens')).toBeTruthy();
    expect(screen.getByText('Not yet')).toBeTruthy();
    expect(screen.getAllByText('-').length).toBeGreaterThan(0);
  });

  it('shows the steps and the token ceiling in the job detail', async () => {
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/jobs': () => [job()],
      'GET /v1/jobs/j1': () =>
        jobDetail({ llm_usage: { requests: 40, steps: 39, prompt_tokens: 700_000, completion_tokens: 6800 } }),
    });
    const user = userEvent.setup();
    render(<JobsPage />, addonFetch);
    await user.click(await screen.findByRole('button', { name: 'Pull request review' }));
    const sheet = await screen.findByRole('dialog');
    expect(await within(sheet).findByText('39 of 80 steps, 706.8K of 5.8M tokens')).toBeTruthy();
  });

  it('lists jobs with a link to the subject and starts a dry run from Run now', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/jobs': () => [job({ dry_run: true })],
      'GET /v1/repositories': () => [repository()],
      'POST /v1/jobs': () => new Response(JSON.stringify(job({ id: 'j2', state: 'queued' })), { status: 201 }),
      'GET /v1/jobs/j2': () => jobDetail({ id: 'j2', state: 'queued' }),
    });
    const user = userEvent.setup();
    render(<JobsPage />, addonFetch);
    const link = await screen.findByRole('link', { name: '#42 Fix the scheduler' });
    expect(link.getAttribute('href')).toBe('https://github.com/oakestra/oakestra/pull/42');
    expect(screen.getByText('Dry run')).toBeTruthy();
    expect(screen.getByText('5 of 80 steps, 4.8K tokens')).toBeTruthy();

    await user.click(screen.getByRole('button', { name: /Run now/ }));
    const dialog = await screen.findByRole('dialog');
    await user.type(within(dialog).getByLabelText('Issue or pull request number'), '7');
    await user.click(within(dialog).getByRole('button', { name: 'Run now' }));
    await waitFor(() => expect(calls(made, 'POST', '/v1/jobs')).toHaveLength(1));
    expect(calls(made, 'POST', '/v1/jobs')[0]?.body).toEqual({
      repository_id: 'r1',
      feature: 'pr_review',
      number: 7,
      dry_run: true,
    });
  });

  it('opens the detail with the plain error of a failed job and retries it', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/jobs': () => [job({ state: 'failed', error: 'The model did not answer in time.' })],
      'GET /v1/repositories': () => [repository()],
      'GET /v1/jobs/j1': () => jobDetail({ state: 'failed', error: 'The model did not answer in time.' }),
      'POST /v1/jobs/j1/retry': () => job({ state: 'queued' }),
    });
    const user = userEvent.setup();
    render(<JobsPage />, addonFetch);
    await user.click(await screen.findByRole('button', { name: 'Pull request review' }));
    expect(await screen.findByText('This job failed')).toBeTruthy();
    expect(screen.getAllByText('The model did not answer in time.').length).toBeGreaterThan(0);
    expect(screen.queryByText('The job was queued.')).toBeNull();
    await user.click(screen.getByRole('button', { name: /Retry/ }));
    await waitFor(() => expect(calls(made, 'POST', '/v1/jobs/j1/retry')).toHaveLength(1));
  });

  it('keeps the log out of the sheet and opens it, with its sources and tool calls, in a dialog', async () => {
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
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/jobs': () => [job({ state: 'running' })],
      'GET /v1/repositories': () => [repository()],
      'GET /v1/jobs/j1': () => detail,
    });
    const user = userEvent.setup();
    render(<JobsPage />, addonFetch);
    await user.click(await screen.findByRole('button', { name: 'Pull request review' }));
    const sheet = await screen.findByRole('dialog');
    // A running job shows only its latest event in the sheet.
    expect(await within(sheet).findByText('Agent started with model m.')).toBeTruthy();
    expect(within(sheet).queryByText('Queued.')).toBeNull();
    expect(within(sheet).queryByText('read_file')).toBeNull();
    const facts = within(sheet).getByRole('region', { name: 'Overview' });
    expect(within(facts).getByText(/^Running for/)).toBeTruthy();
    expect(within(facts).getByText((_, el) => el?.tagName === 'DD' && el.textContent === '2 steps, 2 tool calls, 1 failed')).toBeTruthy();
    expect(within(facts).getByRole('button', { name: 'Copy job id' })).toBeTruthy();

    await user.click(within(sheet).getByRole('button', { name: 'View log' }));
    const log = await screen.findByRole('dialog', { name: 'Log' });
    const events = within(within(log).getByRole('region', { name: 'Events' })).getAllByRole('listitem');
    expect(events.map((e) => e.textContent)).toEqual(['+0:00serverQueued.', '+1:05runnerAgent started with model m.']);
    expect(within(log).getByRole('button', { name: 'Copy log' })).toBeTruthy();

    await user.click(within(log).getByRole('tab', { name: 'Tool calls (2)' }));
    const toolCalls = within(within(log).getByRole('region', { name: 'Tool calls' })).getAllByRole('listitem');
    expect(toolCalls.map((c) => c.textContent)).toEqual(['1.read_filemain.go', '2.grepTODO (failed)']);
  });
});

describe('ConnectionsPage', () => {
  it('checks a connection and shows each check', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/connections': () => [connection()],
      'POST /v1/connections/c1/verify': () => ({
        checks: [
          { id: 'credentials', ok: true, message: 'GitHub accepted the App.' },
          { id: 'permissions', ok: false, message: 'The App lacks the Issues permission.', hint: 'Grant it on GitHub.' },
        ],
      }),
    });
    const user = userEvent.setup();
    render(<ConnectionsPage />, addonFetch);
    await user.click(await screen.findByRole('button', { name: 'Check' }));
    expect(await screen.findByText('GitHub accepted the App.')).toBeTruthy();
    expect(screen.getByText(/lacks the Issues permission/)).toBeTruthy();
    expect(screen.getByText(/Grant it on GitHub/)).toBeTruthy();
    expect(calls(made, 'POST', '/v1/connections/c1/verify')).toHaveLength(1);
  });

  it('explains a connection that is still in use when deleting it', async () => {
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/connections': () => [connection()],
      'DELETE /v1/connections/c1': () => errorResponse(409, 'conflict', 'the connection still has repositories; delete them first'),
    });
    const user = userEvent.setup();
    render(<ConnectionsPage />, addonFetch);
    await user.click(await screen.findByRole('button', { name: 'Delete' }));
    await user.click(await screen.findByRole('button', { name: 'Delete connection' }));
    expect(await screen.findByText(/still has repositories; delete them first/)).toBeTruthy();
  });
});

describe('LLMEndpointsPage', () => {
  it('marks the default and makes another endpoint the default', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [endpoint(), endpoint({ id: 'e2', name: 'Local vLLM', is_default: false })],
      'PATCH /v1/llm-endpoints/e2': () => endpoint({ id: 'e2', is_default: true }),
    });
    const user = userEvent.setup();
    render(<LLMEndpointsPage />, addonFetch);
    expect(await screen.findByText('Default')).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Make default' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/llm-endpoints/e2')).toHaveLength(1));
    expect(calls(made, 'PATCH', '/v1/llm-endpoints/e2')[0]?.body).toEqual({ is_default: true });
  });

  it('shows the four checks of an endpoint', async () => {
    const checks = ['models', 'model', 'chat', 'tools'].map((id) => ({ id, ok: id !== 'tools', message: `Check ${id}`, hint: id === 'tools' ? 'Use a tool-calling model.' : undefined }));
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [endpoint()],
      'POST /v1/llm-endpoints/e1/verify': () => ({ checks }),
    });
    const user = userEvent.setup();
    render(<LLMEndpointsPage />, addonFetch);
    await user.click(await screen.findByRole('button', { name: 'Check' }));
    expect(await screen.findByText('Check tools')).toBeTruthy();
    expect(screen.getAllByRole('listitem').filter((li) => li.getAttribute('data-check')).length).toBe(4);
    expect(screen.getByText(/Use a tool-calling model/)).toBeTruthy();
  });
});

describe('decision model on the Models page', () => {
  it('shows the empty card with what to do next', async () => {
    const { addonFetch } = createBackend({ ...common(), 'GET /v1/llm-endpoints': () => [endpoint()] });
    render(<LLMEndpointsPage />, addonFetch);
    expect(await screen.findByText('Decision model (optional)')).toBeTruthy();
    expect(screen.getByText('Without one, your language model makes every decision.')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Set up decision model' })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'What is a decision model?' })).toBeTruthy();
    expect(screen.queryByText('Decisions')).toBeNull();
  });

  it('shows the configured decision model and removes it with an empty decision_model', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [endpoint(), decisionModel()],
      'PATCH /v1/llm-endpoints/e2': () => decisionModel({ decision_model: '' }),
    });
    const user = userEvent.setup();
    render(<LLMEndpointsPage />, addonFetch);
    expect(await screen.findByText('Ready')).toBeTruthy();
    expect(screen.getByText('judge')).toBeTruthy();
    expect(screen.getByText(/\/v1\/systemone/)).toBeTruthy();
    expect(screen.getByText(/checked 3 minutes ago/)).toBeTruthy();
    expect(screen.getByText(/Issue type · Labels · Duplicates · Missing info · Bug severity/)).toBeTruthy();
    // The badge sits on the endpoint that serves the decision model.
    expect(within(screen.getByRole('row', { name: /Local vLLM/ })).getByText('Decisions')).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Remove' }));
    await user.click(await screen.findByRole('button', { name: 'Remove decision model' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/llm-endpoints/e2')).toHaveLength(1));
    expect(calls(made, 'PATCH', '/v1/llm-endpoints/e2')[0]?.body).toEqual({ decision_model: '' });
  });

  it('warns when the decision model does not answer', async () => {
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [
        endpoint(),
        decisionModel({
          decision_verification: { checks: [{ id: 'decision', ok: false, message: 'The model did not answer.', hint: 'Start it.' }], checked_at: Date.now(), current: true },
        }),
      ],
    });
    render(<LLMEndpointsPage />, addonFetch);
    expect(await screen.findByText('Not answering')).toBeTruthy();
    expect(screen.getByText(/Jobs use your language model until it does/)).toBeTruthy();
    expect(screen.getByText('The model did not answer.')).toBeTruthy();
  });

  it('marks a decisions-only server and offers no default for it', async () => {
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [endpoint(), decisionModel({ default_model: '', serves_chat: false })],
    });
    render(<LLMEndpointsPage />, addonFetch);
    const row = await screen.findByRole('row', { name: /Local vLLM/ });
    expect(within(row).getByText('Decisions only')).toBeTruthy();
    expect(within(row).queryByRole('button', { name: 'Make default' })).toBeNull();
  });

  it('lists decision models first, disables chat-only ones, then saves and shows the check', async () => {
    const { addonFetch, calls: made } = createBackend({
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
    render(<LLMEndpointsPage />, addonFetch);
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
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [],
      'POST /v1/llm-endpoints/probe-models': () => ({ models: ['judge'] }),
      'POST /v1/llm-endpoints': () => new Response(JSON.stringify(decisionModel({ id: 'e5', serves_chat: false })), { status: 201 }),
      'POST /v1/llm-endpoints/e5/verify-decision': () => ({ checks: [{ id: 'decision', ok: true, message: 'Fine.' }], api: 'decisions' }),
    });
    const user = userEvent.setup();
    render(<LLMEndpointsPage />, addonFetch);
    await user.click(await screen.findByRole('button', { name: 'Set up decision model' }));
    const dialog = await screen.findByRole('dialog');
    await user.type(within(dialog).getByLabelText('Server address'), 'http://10.0.0.9:8095/v1');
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
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/setup': () => setupFixture({ oakestra: 'done', public_url: 'done', github_app: 'todo' }),
      'GET /v1/connections': () => [],
    });
    render(<SetupPage />, addonFetch);
    expect(await screen.findByText('2 of 7 steps done')).toBeTruthy();
    const step = screen.getByRole('button', { name: /Add a decision model/ });
    expect(within(step).getByText('Optional')).toBeTruthy();
    expect(step.getAttribute('aria-expanded')).toBe('false');
    // The first required step stays the one that is open.
    expect((await screen.findAllByRole('button', { expanded: true })).map((b) => b.textContent)).toEqual([expect.stringContaining('Create the GitHub App')]);
  });

  it('is complete without it, and Skip for now is remembered', async () => {
    localStorage.removeItem('oas.setup.skipped.decision_model');
    const all = Object.fromEntries(['oakestra', 'public_url', 'github_app', 'github_install', 'llm_endpoint', 'repository', 'test_run'].map((id) => [id, 'done' as const]));
    const { addonFetch } = createBackend({ ...common(), 'GET /v1/setup': () => setupFixture(all), 'GET /v1/llm-endpoints': () => [endpoint()] });
    const user = userEvent.setup();
    render(<SetupPage />, addonFetch);
    expect(await screen.findByText('Setup is complete')).toBeTruthy();
    expect(screen.getByText('7 of 7 steps done')).toBeTruthy();
    await user.click(screen.getByRole('button', { name: /Add a decision model/ }));
    expect(screen.getByRole('button', { name: 'Set up' })).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Skip for now' }));
    expect(localStorage.getItem('oas.setup.skipped.decision_model')).toBe('1');
    expect(screen.getByRole('button', { name: /Add a decision model/ }).getAttribute('aria-expanded')).toBe('false');
    localStorage.removeItem('oas.setup.skipped.decision_model');
  });
});

describe('triage depth in the repository sheet', () => {
  const openTriage = async (user: ReturnType<typeof userEvent.setup>, endpoints: unknown[]) => {
    const backend = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => endpoints,
      'GET /v1/repositories': () => [repository({ features: { pr_review: { mode: 'suggest', options: {} }, issue_triage: { mode: 'suggest', options: {} } } })],
      'PATCH /v1/repositories/r1': () => repository(),
    });
    render(<RepositoriesPage />, backend.addonFetch);
    await user.click(await screen.findByRole('button', { name: 'oakestra/oakestra' }));
    return { ...backend, triage: await screen.findByRole('group', { name: 'Issue triage' }) };
  };

  it('disables Fast without a decision model and says what runs instead', async () => {
    const user = userEvent.setup();
    const { triage } = await openTriage(user, [endpoint()]);
    expect(within(triage).getByRole('radio', { name: 'Fast' }).hasAttribute('disabled')).toBe(true);
    expect(within(triage).getByRole('radio', { name: 'Thorough' }).getAttribute('aria-checked')).toBe('true');
    expect(within(triage).getByTestId('depth-engine').textContent).toContain('Runs: Thorough. No decision model is set up, so Fast is not available yet. Set one up');
    expect(within(triage).getByRole('link', { name: 'Set one up' })).toBeTruthy();
    expect(within(triage).getByText(/Your language model reads the code/)).toBeTruthy();
  });

  it('runs Fast with the decision model and sends depth only when it differs from the default', async () => {
    const user = userEvent.setup();
    const { triage, calls: made } = await openTriage(user, [endpoint(), decisionModel()]);
    await waitFor(() => expect(within(triage).getByTestId('depth-engine').textContent).toBe('Runs: Fast, with decision model judge'));
    await user.click(within(triage).getByRole('radio', { name: 'Thorough' }));
    expect(within(triage).getByTestId('depth-engine').textContent).toBe('Runs: Thorough. Labels and type still come from judge first.');
    // Depth has its toggle, not a text box among the options.
    expect(within(triage).queryByRole('textbox', { name: 'Depth' })).toBeNull();
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/repositories/r1')).toHaveLength(1));
    const body = calls(made, 'PATCH', '/v1/repositories/r1')[0]?.body as { features: Record<string, unknown> };
    expect(body.features.issue_triage).toEqual({ mode: 'suggest', options: { depth: 'thorough' } });
  });
});

describe('decisions in a job', () => {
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
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/jobs': () => [job({ id: 'j2', feature: 'issue_triage', decision_model: 'judge' })],
      'GET /v1/jobs/j2': () =>
        jobDetail({
          id: 'j2',
          feature: 'issue_triage',
          decision_model: 'judge',
          result: { decisions },
          preview: { kind: 'comment', body: 'Looks like a bug.', labels: ['bug'], posted: false },
        }),
    });
    const user = userEvent.setup();
    render(<JobsPage />, addonFetch);
    expect(await screen.findByTitle('Decision model')).toBeTruthy();
    await user.click(await screen.findByRole('button', { name: 'Issue triage' }));
    const sheet = await screen.findByRole('dialog');
    expect(await within(sheet).findByText((_, el) => el?.tagName === 'SPAN' && /^judge decided everything in 800 ms$/.test(el.textContent ?? ''))).toBeTruthy();
    const labels = within(within(sheet).getByRole('list', { name: 'Labels' })).getAllByRole('listitem');
    expect(labels.map((l) => l.textContent)).toEqual(['bug91%', 'docsLeft out (61%, below 70%)']);
    expect(within(within(sheet).getByRole('list', { name: 'Issue type' })).getAllByRole('listitem')[0]?.textContent).toBe('bug94%');
    expect(within(sheet).getByText('#12')).toBeTruthy();
  });
});

describe('SettingsPage', () => {
  it('counts one job at a time and saves only what changed', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/settings': () => ({ max_concurrent_jobs: '2', job_memory_mb: '2048', job_token_budget: '', job_max_steps: '{}', new_backend_key: 'x' }),
      'PATCH /v1/settings': () => ({ max_concurrent_jobs: '3', job_memory_mb: '2048', job_token_budget: '', job_max_steps: '{}', new_backend_key: 'x' }),
    });
    const user = userEvent.setup();
    render(<SettingsPage />, addonFetch);
    expect((await screen.findByLabelText('New backend key') as HTMLInputElement).value).toBe('x');
    // Small counts are no slider: 3 is as valid as 2 or 4.
    expect(screen.queryByRole('slider', { name: 'Jobs at the same time' })).toBeNull();
    const jobs = screen.getByLabelText('Jobs at the same time') as HTMLInputElement;
    await user.click(screen.getByRole('button', { name: 'One more: Jobs at the same time' }));
    expect(jobs.value).toBe('3');
    expect(screen.getByText(/ask Oakestra for 6 GB of memory together/)).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Save settings' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/settings')).toHaveLength(1));
    expect(calls(made, 'PATCH', '/v1/settings')[0]?.body).toEqual({ max_concurrent_jobs: '3' });
  });

  it('offers one steps counter per feature and sends only the values that differ from the default', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/settings': () => ({ job_max_steps: '{"issue_triage":40}', job_token_budget: '' }),
      'PATCH /v1/settings': () => ({ job_max_steps: '{"pr_review":120}', job_token_budget: '' }),
    });
    const user = userEvent.setup();
    render(<SettingsPage />, addonFetch);
    const review = (await screen.findByLabelText('Pull request review')) as HTMLInputElement;
    const triage = screen.getByLabelText('Issue triage') as HTMLInputElement;
    expect(review.value).toBe('80');
    expect(triage.value).toBe('40');
    expect(screen.getByRole('region', { name: 'Limits per job' }).contains(review)).toBe(true);
    expect(screen.queryByRole('button', { name: 'Reset to default: Pull request review' })).toBeNull();
    expect(screen.getAllByText(/A step is one turn of the model/).length).toBe(2);
    expect(screen.queryByText(/Model requests per job/)).toBeNull();

    await user.clear(review);
    await user.type(review, '120');
    // Back to its default, the triage entry must leave the map.
    await user.click(screen.getByRole('button', { name: 'Reset to default: Issue triage' }));
    expect(triage.value).toBe('25');
    expect(screen.getByText('2 unsaved changes')).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Save settings' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/settings')).toHaveLength(1));
    expect(calls(made, 'PATCH', '/v1/settings')[0]?.body).toEqual({ job_max_steps: '{"pr_review":120}' });
  });

  it('sends an empty map when every counter is back at its default, and keeps the steps within bounds', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/settings': () => ({ job_max_steps: '{"pr_review":120}' }),
      'PATCH /v1/settings': () => ({ job_max_steps: '{}' }),
    });
    const user = userEvent.setup();
    render(<SettingsPage />, addonFetch);
    const review = (await screen.findByLabelText('Pull request review')) as HTMLInputElement;
    await user.click(screen.getByRole('button', { name: 'Reset to default: Pull request review' }));
    expect(review.value).toBe('80');
    await user.click(screen.getByRole('button', { name: 'Save settings' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/settings')).toHaveLength(1));
    expect(calls(made, 'PATCH', '/v1/settings')[0]?.body).toEqual({ job_max_steps: '{}' });

    await user.clear(review);
    await user.type(review, '5');
    await user.click(review);
    await user.keyboard('{ArrowDown}');
    expect(review.value).toBe('5');
    expect(screen.getByRole('button', { name: 'One less: Pull request review' }).hasAttribute('disabled')).toBe(true);
  });

  it('shows the token ceiling as automatic until an exact value is asked for, and sends "" to go back', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/settings': () => ({ job_token_budget: '250000', job_max_steps: '{}' }),
      'PATCH /v1/settings': () => ({ job_token_budget: '', job_max_steps: '{}' }),
    });
    const user = userEvent.setup();
    render(<SettingsPage />, addonFetch);
    const ceiling = (await screen.findByLabelText('Token ceiling')) as HTMLInputElement;
    expect(ceiling.value).toBe('250000');
    expect(screen.queryByRole('button', { name: /Reset to default: Token ceiling/ })).toBeNull();
    await user.click(screen.getByRole('button', { name: 'Use automatic: Token ceiling' }));
    expect(screen.getByText('Automatic')).toBeTruthy();
    expect(screen.queryByLabelText('Token ceiling')).toBeNull();
    expect(screen.getByText('1 unsaved change')).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Save settings' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/settings')).toHaveLength(1));
    expect(calls(made, 'PATCH', '/v1/settings')[0]?.body).toEqual({ job_token_budget: '' });
  });

  it('sets an exact token ceiling from automatic', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/settings': () => ({ job_token_budget: '', job_max_steps: '{}' }),
      'PATCH /v1/settings': () => ({ job_token_budget: '2000000', job_max_steps: '{}' }),
    });
    const user = userEvent.setup();
    render(<SettingsPage />, addonFetch);
    expect(await screen.findByText('Automatic')).toBeTruthy();
    expect(screen.queryByText(/Model requests per job|Tokens per job/)).toBeNull();
    await user.click(screen.getByRole('button', { name: 'Exact value: Token ceiling' }));
    const ceiling = screen.getByLabelText('Token ceiling') as HTMLInputElement;
    expect(document.activeElement).toBe(ceiling);
    expect(screen.getByText('No unsaved changes')).toBeTruthy();
    await user.type(ceiling, '2000000');
    await user.click(screen.getByRole('button', { name: 'Save settings' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/settings')).toHaveLength(1));
    expect(calls(made, 'PATCH', '/v1/settings')[0]?.body).toEqual({ job_token_budget: '2000000' });
  });

  it('keeps the counters within the bounds of the backend', async () => {
    const { addonFetch } = createBackend({ ...common(), 'GET /v1/settings': () => ({ max_concurrent_jobs: '1' }) });
    const user = userEvent.setup();
    render(<SettingsPage />, addonFetch);
    const jobs = (await screen.findByLabelText('Jobs at the same time')) as HTMLInputElement;
    expect(screen.getByRole('button', { name: 'One less: Jobs at the same time' }).hasAttribute('disabled')).toBe(true);
    await user.click(jobs);
    await user.keyboard('{ArrowUp}{ArrowUp}');
    expect(jobs.value).toBe('3');
  });

  it('groups the settings and discards unsaved edits', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/settings': () => ({ max_concurrent_jobs: '2', job_timeout: '30m', new_backend_key: 'x' }),
    });
    const user = userEvent.setup();
    render(<SettingsPage />, addonFetch);
    await user.click(await screen.findByRole('button', { name: 'Exact value: Longest a job may run' }));
    const field = screen.getByLabelText('Longest a job may run') as HTMLInputElement;
    expect(document.activeElement).toBe(field);
    expect(screen.getByRole('region', { name: 'Capacity' }).contains(screen.getByLabelText('Jobs at the same time'))).toBe(true);
    expect(screen.getByRole('region', { name: 'Limits per job' }).contains(field)).toBe(true);
    expect(screen.getByRole('region', { name: 'Other' }).contains(screen.getByLabelText('New backend key'))).toBe(true);
    await user.clear(field);
    await user.type(field, '2h');
    expect(screen.getByText('1 unsaved change')).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Discard' }));
    expect(field.value).toBe('30m');
    expect(screen.getByRole('button', { name: 'Save settings' }).hasAttribute('disabled')).toBe(true);
    expect(calls(made, 'PATCH', '/v1/settings')).toHaveLength(0);
  });

  it('shows a value between steps as an exact value and offers the default', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/settings': () => ({ job_memory_mb: '3000', default_poll_interval: '1m0s' }),
      'PATCH /v1/settings': () => ({ job_memory_mb: '2048', default_poll_interval: '1m0s' }),
    });
    const user = userEvent.setup();
    render(<SettingsPage />, addonFetch);
    const memory = (await screen.findByLabelText('Memory per job')) as HTMLInputElement;
    expect(memory.value).toBe('3000');
    // Go prints the default as "1m0s"; it is still the 1 minute step and the default.
    expect(screen.getByRole('slider', { name: 'Default time between checks' }).getAttribute('aria-valuetext')).toBe('1 min');
    expect(screen.queryByRole('button', { name: 'Reset to default: Default time between checks' })).toBeNull();
    await user.click(screen.getByRole('button', { name: 'Reset to default: Memory per job' }));
    expect(screen.getByRole('slider', { name: 'Memory per job' }).getAttribute('aria-valuetext')).toBe('2 GB');
    await user.click(screen.getByRole('button', { name: 'Save settings' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/settings')).toHaveLength(1));
    expect(calls(made, 'PATCH', '/v1/settings')[0]?.body).toEqual({ job_memory_mb: '2048' });
  });

  it('shows the backend validation error at the field', async () => {
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/settings': () => ({ max_concurrent_jobs: '2' }),
      'PATCH /v1/settings': () => errorResponse(422, 'unprocessable', 'max_concurrent_jobs: must be a whole number between 1 and 64'),
    });
    const user = userEvent.setup();
    render(<SettingsPage />, addonFetch);
    const field = await screen.findByLabelText('Jobs at the same time');
    await user.clear(field);
    await user.type(field, '900');
    await user.click(screen.getByRole('button', { name: 'Save settings' }));
    expect(await screen.findByText('must be a whole number between 1 and 64')).toBeTruthy();
    expect(field.getAttribute('aria-invalid')).toBe('true');
  });
});

describe('feature options in the repository sheet', () => {
  const open = async (user: ReturnType<typeof userEvent.setup>, extra: Record<string, () => unknown> = {}) => {
    const backend = createBackend({
      ...common(),
      'GET /v1/repositories': () => [
        repository({ features: { pr_review: { mode: 'suggest', options: {} }, issue_triage: { mode: 'apply', options: { min_confidence: 0.9 } } } }),
      ],
      'PATCH /v1/repositories/r1': () => repository(),
      ...extra,
    });
    render(<RepositoriesPage />, backend.addonFetch);
    await user.click(await screen.findByRole('button', { name: 'oakestra/oakestra' }));
    const triage = await screen.findByRole('group', { name: 'Issue triage' });
    await user.click(within(triage).getByText(/^Options/));
    return { ...backend, triage, review: screen.getByRole('group', { name: 'Pull request review' }) };
  };

  it('shows the stored value or else the default, with a plain explanation', async () => {
    const user = userEvent.setup();
    const { triage, review } = await open(user);
    expect((within(triage).getByLabelText('Minimum confidence') as HTMLInputElement).value).toBe('0.9');
    expect((within(triage).getByLabelText('Most labels per issue') as HTMLInputElement).value).toBe('3');
    expect(within(triage).getByText(/0\.7 means 70 percent/)).toBeTruthy();
    expect(within(triage).getByText(/changed from the defaults/)).toBeTruthy();
    expect(within(review).getByRole('switch', { name: 'Allow "Request changes"' }).getAttribute('aria-checked')).toBe('true');
    expect(within(review).queryByText(/changed from the defaults/)).toBeNull();
  });

  it('sends the options of the changed feature only, and only the keys off their default', async () => {
    const user = userEvent.setup();
    const { calls: made, triage } = await open(user);
    const max = within(triage).getByLabelText('Most labels per issue');
    await user.clear(max);
    await user.type(max, '5');
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/repositories/r1')).toHaveLength(1));
    expect(calls(made, 'PATCH', '/v1/repositories/r1')[0]?.body).toEqual({
      features: {
        pr_review: { mode: 'suggest' },
        issue_triage: { mode: 'apply', options: { max_labels: 5, min_confidence: 0.9 } },
      },
      poll_interval_seconds: null,
      llm_endpoint_id: '',
      model: '',
      reproduction_enabled: false,
      setup_command: '',
      test_command: '',
      agent_notes: '',
      placement_cluster: '',
      placement_node: '',
    });
  });

  it('edits label instructions as rows and sends the map', async () => {
    const user = userEvent.setup();
    const { calls: made, triage } = await open(user);
    await user.click(within(triage).getByRole('button', { name: 'Add a label' }));
    await user.type(within(triage).getByLabelText('Label name 1'), 'docs');
    await user.type(within(triage).getByLabelText('Instruction for label 1'), 'Only for README changes');
    await user.click(within(triage).getByRole('button', { name: 'Add a label' }));
    await user.type(within(triage).getByLabelText('Label name 2'), 'perf');
    await user.click(within(triage).getByRole('button', { name: 'Remove label 2' }));
    expect(within(triage).queryByLabelText('Label name 2')).toBeNull();
    await user.type(within(triage).getByLabelText('Label for bugs that lack information'), 'needs-info');
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/repositories/r1')).toHaveLength(1));
    const body = calls(made, 'PATCH', '/v1/repositories/r1')[0]?.body as { features: Record<string, unknown> };
    expect(body.features.issue_triage).toEqual({
      mode: 'apply',
      options: { label_instructions: { docs: 'Only for README changes' }, needs_info_label: 'needs-info', min_confidence: 0.9 },
    });
  });

  it('sends the triage comment setting when it is off its default', async () => {
    const user = userEvent.setup();
    const { calls: made, triage } = await open(user);
    expect(within(triage).getByText(/Only when needed posts it for duplicates/)).toBeTruthy();
    await user.click(within(triage).getByRole('combobox', { name: 'Triage comment' }));
    await user.click(await screen.findByRole('option', { name: 'Only when needed' }));
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/repositories/r1')).toHaveLength(1));
    const body = calls(made, 'PATCH', '/v1/repositories/r1')[0]?.body as { features: Record<string, unknown> };
    expect(body.features.issue_triage).toEqual({ mode: 'apply', options: { comment: 'when_needed', min_confidence: 0.9 } });
  });

  it('shows stored label instructions and stops adding rows at the limit', async () => {
    const user = userEvent.setup();
    const many = Object.fromEntries(Array.from({ length: 100 }, (_, i) => [`l${i}`, 'x']));
    const backend = createBackend({
      ...common(),
      'GET /v1/repositories': () => [repository({ features: { issue_triage: { mode: 'apply', options: { label_instructions: many } } } })],
    });
    render(<RepositoriesPage />, backend.addonFetch);
    await user.click(await screen.findByRole('button', { name: 'oakestra/oakestra' }));
    const triage = await screen.findByRole('group', { name: 'Issue triage' });
    await user.click(within(triage).getByText(/^Options/));
    expect((within(triage).getByLabelText('Label name 1') as HTMLInputElement).value).toBe('l0');
    expect((within(triage).getByRole('button', { name: 'Add a label' }) as HTMLButtonElement).disabled).toBe(true);
  });

  it('resets to the defaults with null', async () => {
    const user = userEvent.setup();
    const { calls: made, triage } = await open(user);
    await user.click(within(triage).getByRole('button', { name: 'Reset to defaults' }));
    expect((within(triage).getByLabelText('Minimum confidence') as HTMLInputElement).value).toBe('0.7');
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/repositories/r1')).toHaveLength(1));
    const body = calls(made, 'PATCH', '/v1/repositories/r1')[0]?.body as { features: Record<string, unknown> };
    expect(body.features.issue_triage).toEqual({ mode: 'apply', options: null });
    expect(body.features.pr_review).toEqual({ mode: 'suggest' });
  });

  it('sends review instructions and severity only while they differ from the defaults', async () => {
    const user = userEvent.setup();
    const { calls: made, review } = await open(user);
    await user.click(within(review).getByText(/^Options/));
    await user.type(within(review).getByLabelText('Review instructions'), 'Answer in German');
    await user.click(within(review).getByRole('combobox', { name: 'Inline comments from severity' }));
    await user.click(await screen.findByRole('option', { name: 'Major' }));
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/repositories/r1')).toHaveLength(1));
    const body = calls(made, 'PATCH', '/v1/repositories/r1')[0]?.body as { features: Record<string, unknown> };
    expect(body.features.pr_review).toEqual({ mode: 'suggest', options: { instructions: 'Answer in German', inline_min_severity: 'major' } });
  });

  it('stops sending review instructions and severity once they are back at the defaults', async () => {
    const user = userEvent.setup();
    const { calls: made, review } = await open(user, {
      'GET /v1/repositories': () => [
        repository({ features: { pr_review: { mode: 'suggest', options: { instructions: 'Be brief', inline_min_severity: 'major' } } } }),
      ],
    });
    await user.click(within(review).getByText(/^Options/));
    await user.clear(within(review).getByLabelText('Review instructions'));
    await user.click(within(review).getByRole('combobox', { name: 'Inline comments from severity' }));
    await user.click(await screen.findByRole('option', { name: 'Minor' }));
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(calls(made, 'PATCH', '/v1/repositories/r1')).toHaveLength(1));
    const body = calls(made, 'PATCH', '/v1/repositories/r1')[0]?.body as { features: Record<string, unknown> };
    expect(body.features.pr_review).toEqual({ mode: 'suggest', options: null });
  });

  it('shows a 422 at the options form of that feature', async () => {
    const user = userEvent.setup();
    const { triage, review } = await open(user, {
      'PATCH /v1/repositories/r1': () =>
        errorResponse(422, 'invalid', 'features.issue_triage.options: label_allowlist and label_denylist cannot both be set; use one of them'),
    });
    await user.type(screen.getByLabelText('Notes for the assistant'), 'x');
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    expect(await within(triage).findByText(/cannot both be set/)).toBeTruthy();
    expect(within(review).queryByText(/cannot both be set/)).toBeNull();
    expect(screen.queryByText('Could not save the repository')).toBeNull();
  });

  it('counts unsaved changes, and Discard puts the stored values back', async () => {
    const user = userEvent.setup();
    const { triage } = await open(user);
    const save = screen.getByRole('button', { name: 'Save changes' }) as HTMLButtonElement;
    expect(save.disabled).toBe(true);
    expect(screen.getByText('No unsaved changes')).toBeTruthy();
    const confidence = within(triage).getByLabelText('Minimum confidence') as HTMLInputElement;
    await user.clear(confidence);
    await user.type(confidence, '0.8');
    await user.type(screen.getByLabelText('Notes for the assistant'), 'x');
    expect(screen.getByText('2 unsaved changes')).toBeTruthy();
    expect(save.disabled).toBe(false);
    await user.click(screen.getByRole('button', { name: 'Discard' }));
    await user.click(within(screen.getByRole('group', { name: 'Issue triage' })).getByText(/^Options/));
    expect((screen.getByLabelText('Minimum confidence') as HTMLInputElement).value).toBe('0.9');
    expect(screen.getByText('No unsaved changes')).toBeTruthy();
  });

  it('asks before closing with unsaved changes', async () => {
    const user = userEvent.setup();
    await open(user);
    await user.type(screen.getByLabelText('Notes for the assistant'), 'x');
    await user.keyboard('{Escape}');
    const confirm = await screen.findByRole('alertdialog', { name: 'Discard unsaved changes?' });
    await user.click(within(confirm).getByRole('button', { name: 'Keep editing' }));
    expect((screen.getByLabelText('Notes for the assistant') as HTMLTextAreaElement).value).toContain('x');
    await user.keyboard('{Escape}');
    await user.click(await screen.findByRole('button', { name: 'Discard changes' }));
    await waitFor(() => expect(screen.queryByLabelText('Notes for the assistant')).toBeNull());
  });
});

describe('installing the GitHub App', () => {
  const installStep = (over: Record<string, unknown> = {}) =>
    setupFixture({ oakestra: 'done', public_url: 'done', github_app: 'done', github_install: 'todo' }, { github_install: over });
  const sync = () => ({ accounts: [], repositories: [] });

  it('links to the install page of the App when the connection has one', async () => {
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/setup': () => installStep(),
      'GET /v1/connections': () => [connection({ install_url: 'https://github.com/apps/oak/installations/new', app_slug: 'oak' })],
      'POST /v1/connections/c1/sync': sync,
    });
    render(<SetupPage />, addonFetch);
    const link = await screen.findByRole('link', { name: /Install the App on GitHub/ });
    expect(link.getAttribute('href')).toBe('https://github.com/apps/oak/installations/new');
    expect(link.getAttribute('target')).toBe('_blank');
  });

  it('prefers the action of the step', async () => {
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/setup': () =>
        installStep({ action: { kind: 'github_app_install', label: 'Install it now', url: 'https://github.com/apps/other/installations/new' } }),
      'GET /v1/connections': () => [connection({ install_url: 'https://github.com/apps/oak/installations/new' })],
      'POST /v1/connections/c1/sync': sync,
    });
    render(<SetupPage />, addonFetch);
    const link = await screen.findByRole('link', { name: /Install it now/ });
    expect(link.getAttribute('href')).toBe('https://github.com/apps/other/installations/new');
  });

  it('falls back to the GitHub Apps page while the install address is unknown', async () => {
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/setup': () => installStep(),
      'GET /v1/connections': () => [connection()],
      'POST /v1/connections/c1/sync': sync,
    });
    render(<SetupPage />, addonFetch);
    const link = await screen.findByRole('link', { name: /Open your GitHub Apps on GitHub/ });
    expect(link.getAttribute('href')).toBe('https://github.com/settings/apps');
  });
});

describe('connection fields and errors', () => {
  it('shows the last error of a connection in the list, whole', async () => {
    const message = 'GitHub rejected the App key. Generate a new private key on the App page and upload it under Edit.';
    const { addonFetch } = createBackend({ ...common(), 'GET /v1/connections': () => [connection({ last_error: message })] });
    render(<ConnectionsPage />, addonFetch);
    expect(await screen.findByText(message)).toBeTruthy();
  });

  it.each([
    ['private_key', 'The private key is not a valid RSA key.', /not a valid RSA key/],
    ['app_id', 'The App ID must be a number.', /must be a number/],
    ['base_url', 'The address must start with https://.', /must start with https/],
  ])('puts a %s error at its field in the connection dialog', async (field, message, pattern) => {
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/connections': () => [connection()],
      'PATCH /v1/connections/c1': () => errorResponse(422, 'invalid', `${field}: ${message}`),
    });
    const user = userEvent.setup();
    render(<ConnectionsPage />, addonFetch);
    await user.click(await screen.findByRole('button', { name: 'Edit' }));
    const dialog = await screen.findByRole('dialog');
    await user.click(within(dialog).getByRole('button', { name: 'Save and check' }));
    const text = await within(dialog).findByText(pattern);
    expect(text.closest('[data-invalid="true"]')).toBeTruthy();
    expect(within(dialog).queryByText('Could not save the connection')).toBeNull();
  });

  it('puts a private_key error at the field in the setup step', async () => {
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/connections': () => [],
      'POST /v1/connections': () => errorResponse(422, 'invalid', 'private_key: This is not an RSA key.'),
    });
    const user = userEvent.setup();
    render(<SetupPage />, addonFetch);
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
      { oakestra: 'done', public_url: 'done', github_app: 'done', github_install: 'done', llm_endpoint: 'todo' },
      { llm_endpoint: { message: 'The model "m" has not been checked yet.', hint: 'Press Check to send the model a short test question.' } },
    );
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/setup': () => todo,
      'GET /v1/llm-endpoints': () => [endpoint()],
      'POST /v1/setup/:step/verify': () => ({ ...todo.steps[4], status: 'done', checked_at: Date.now() }),
    });
    const user = userEvent.setup();
    render(<SetupPage />, addonFetch);
    expect(await screen.findByText('The model "m" has not been checked yet.')).toBeTruthy();
    expect(screen.queryByText(/Last checked/)).toBeNull();
    expect(calls(made, 'POST', '/v1/setup/llm_endpoint/verify')).toHaveLength(0);
    await user.click(await screen.findByRole('button', { name: 'Check' }));
    await waitFor(() => expect(calls(made, 'POST', '/v1/setup/llm_endpoint/verify')).toHaveLength(1));
  });

  it('shows the stored result with its age to readers', async () => {
    const { addonFetch } = createBackend({
      ...common(false),
      'GET /v1/setup': () =>
        setupFixture(
          { oakestra: 'done', public_url: 'done', github_app: 'done', github_install: 'done', llm_endpoint: 'failing' },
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
    render(<SetupPage />, addonFetch);
    expect(await screen.findByText(/instead of calling the test tool/)).toBeTruthy();
    expect(screen.getByText(/Last checked .*3 hours ago/)).toBeTruthy();
    expect(screen.queryByRole('button', { name: /^Check/ })).toBeNull();
  });
});

describe('loading models before saving an endpoint', () => {
  const llmSetup = () => setupFixture({ oakestra: 'done', public_url: 'done', github_app: 'done', github_install: 'done', llm_endpoint: 'todo' });

  it('loads the models, lets one be picked, and only then saves', async () => {
    const { addonFetch, calls: made } = createBackend({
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
    render(<LLMEndpointsPage />, addonFetch);
    await user.click((await screen.findAllByRole('button', { name: /Add endpoint/ }))[0] as HTMLElement);
    const dialog = await screen.findByRole('dialog');
    await user.type(within(dialog).getByLabelText('Server address'), 'http://10.0.0.1:8095/v1');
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
    const { addonFetch, calls: made } = createBackend({ ...common(), 'GET /v1/llm-endpoints': () => [] });
    const user = userEvent.setup();
    render(<LLMEndpointsPage />, addonFetch);
    await user.click((await screen.findAllByRole('button', { name: /Add endpoint/ }))[0] as HTMLElement);
    const dialog = await screen.findByRole('dialog');
    await user.type(within(dialog).getByLabelText('Server address'), 'http://10.0.0.1:8095/v1');
    await user.click(within(dialog).getByRole('button', { name: 'Save and check' }));
    expect(await within(dialog).findByText(/Choose a model/)).toBeTruthy();
    expect(calls(made, 'POST', '/v1/llm-endpoints')).toHaveLength(0);
  });

  it('shows a failed probe at the address and still accepts a typed model', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/setup': llmSetup,
      'GET /v1/llm-endpoints': () => [],
      'POST /v1/llm-endpoints/probe-models': () => errorResponse(502, 'bad_gateway', 'The server at that address did not answer.'),
      'POST /v1/llm-endpoints': () => new Response(JSON.stringify(endpoint({ id: 'e9' })), { status: 201 }),
      'POST /v1/setup/:step/verify': () => ({ ...llmSetup().steps[4] }),
    });
    const user = userEvent.setup();
    render(<SetupPage />, addonFetch);
    const address = await screen.findByLabelText('Server address');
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
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/setup': llmSetup,
      'GET /v1/llm-endpoints': () => [],
      'POST /v1/llm-endpoints/probe-models': () =>
        ++probes === 1 ? errorResponse(502, 'bad_gateway', 'The server refused the API key.') : { models: ['qwen-7b'] },
    });
    const user = userEvent.setup();
    render(<SetupPage />, addonFetch);
    await user.type(await screen.findByLabelText('Server address'), 'http://10.0.0.1:8095/v1');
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
    const { addonFetch } = createBackend({
      ...common(),
      'GET /v1/setup': llmSetup,
      'GET /v1/llm-endpoints': () => [],
      'POST /v1/llm-endpoints': () => errorResponse(422, 'invalid', 'api_key: is too long to be an API key'),
    });
    const user = userEvent.setup();
    render(<SetupPage />, addonFetch);
    await user.type(await screen.findByLabelText('Server address'), 'http://10.0.0.1:8095/v1');
    await user.type(screen.getByLabelText('Model'), 'my-model');
    await user.click(screen.getByRole('button', { name: 'Save and check' }));
    expect(await screen.findByText(/too long to be an API key/)).toBeTruthy();
    await user.type(screen.getByLabelText('Model'), 'x');
    expect(screen.getByText(/too long to be an API key/)).toBeTruthy();
    await user.type(screen.getByLabelText('API key'), 'k');
    expect(screen.queryByText(/too long to be an API key/)).toBeNull();
  });

  it('loads on blur once address and key are filled', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/setup': llmSetup,
      'GET /v1/llm-endpoints': () => [],
      'POST /v1/llm-endpoints/probe-models': () => ({ models: ['qwen-7b'] }),
    });
    const user = userEvent.setup();
    render(<SetupPage />, addonFetch);
    await user.type(await screen.findByLabelText('Server address'), 'http://10.0.0.1:8095/v1');
    await user.type(screen.getByLabelText('API key'), 'sk-ooa-secret');
    await user.tab();
    await waitFor(() => expect(calls(made, 'POST', '/v1/llm-endpoints/probe-models')).toHaveLength(1));
    expect(await screen.findByRole('combobox')).toBeTruthy();
  });

  it('asks with the endpoint id when editing without retyping the key', async () => {
    const { addonFetch, calls: made } = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [endpoint()],
      'POST /v1/llm-endpoints/probe-models': () => ({ models: ['qwen-7b', 'llama-70b'] }),
    });
    const user = userEvent.setup();
    render(<LLMEndpointsPage />, addonFetch);
    await user.click(await screen.findByRole('button', { name: 'Edit' }));
    const dialog = await screen.findByRole('dialog');
    await user.click(within(dialog).getByRole('button', { name: 'Load models' }));
    await waitFor(() => expect(calls(made, 'POST', '/v1/llm-endpoints/probe-models')).toHaveLength(1));
    expect(calls(made, 'POST', '/v1/llm-endpoints/probe-models')[0]?.body).toEqual({
      base_url: 'http://10.0.0.1:8095/v1',
      endpoint_id: 'e1',
    });
  });
});

describe('triage results in the repository sheet', () => {
  const triageOn = (mode: 'apply' | 'suggest') =>
    repository({ features: { pr_review: { mode: 'suggest', options: {} }, issue_triage: { mode, options: {} } } });
  const open = async (outcomes: (call: RecordedCall) => unknown, repo = triageOn('apply')) => {
    const backend = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [endpoint()],
      'GET /v1/repositories': () => [repo],
      'GET /v1/repositories/r1/outcomes/issue_triage': outcomes,
    });
    render(<RepositoriesPage />, backend.addonFetch);
    await userEvent.setup().click(await screen.findByRole('button', { name: 'oakestra/oakestra' }));
    return { ...backend, section: await screen.findByRole('region', { name: 'How triage did' }) };
  };

  it('shows the headline numbers, the worst labels and Fast against Thorough', async () => {
    const { section } = await open(() => triageOutcomes());
    const headlines = await within(section).findByLabelText('Headline numbers');
    const text = headlines.textContent ?? '';
    expect(text).toContain('Labels kept75%30 of 40 labels it set');
    expect(text).toContain('Suggestions adopted40%4 of 10');
    expect(text).toContain('Labels it missed7');
    expect(text).toContain('6 up, 1 down');
    expect(text).toContain('Assignee kept4 of 5');
    expect(text).toContain('Issue type kept8 of 8');
    expect(text).toContain('Duplicates confirmed2 of 6');
    const table = within(section).getByRole('table', { name: 'Labels people corrected most' });
    expect(within(table).getByText('area/ui')).toBeTruthy();
    // A label nobody corrected is not a candidate for an instruction.
    expect(within(table).queryByText('bug')).toBeNull();
    expect(within(section).getByText(/label instruction in the triage options above/)).toBeTruthy();
    const depths = within(section).getByLabelText('Labels kept, Fast and Thorough');
    expect(depths.textContent).toContain('90% kept');
    expect(depths.textContent).toContain('60% kept');
  });

  it('leaves out the kept share when triage only suggested', async () => {
    const summary = triageOutcomes().summary!;
    const { section } = await open(
      () =>
        triageOutcomes({
          summary: {
            ...summary,
            labels: { ...summary.labels, set: 0, kept: 0, removed: 0 },
            assignee: { set: 0, kept: 0, changed: 0 },
            issue_type: { set: 0, kept: 0, changed: 0 },
            by_depth: {},
          },
        }),
      triageOn('suggest'),
    );
    const headlines = await within(section).findByLabelText('Headline numbers');
    expect(headlines.textContent).toContain('Suggestions adopted40%');
    expect(headlines.textContent).not.toContain('Labels kept');
    expect(headlines.textContent).not.toContain('Assignee kept');
    expect(within(section).queryByLabelText('Labels kept, Fast and Thorough')).toBeNull();
  });

  it('explains the delay and counts the waiting triages while nothing is checked', async () => {
    const { section } = await open(() => triageOutcomes({ summary: null, pending: 3 }));
    const empty = await within(section).findByTestId('outcomes-empty');
    expect(empty.textContent).toContain('Each triage is checked once, 7 days after it was posted');
    expect(empty.textContent).toContain('3 triages are waiting to be checked.');
  });

  it('asks for 30 days first and again for 90 when switched', async () => {
    const user = userEvent.setup();
    const { section, calls: made } = await open((call) => triageOutcomes({ days: Number(call.query.get('days')) }));
    await within(section).findByLabelText('Headline numbers');
    expect(calls(made, 'GET', '/v1/repositories/r1/outcomes/issue_triage')[0]?.query.get('days')).toBe('30');
    await user.click(within(section).getByRole('radio', { name: '90 days' }));
    await waitFor(() =>
      expect(calls(made, 'GET', '/v1/repositories/r1/outcomes/issue_triage').map((c) => c.query.get('days'))).toEqual(['30', '90']),
    );
  });

  it('stays out of the way when triage is off and nothing was ever checked', async () => {
    const backend = createBackend({
      ...common(),
      'GET /v1/llm-endpoints': () => [endpoint()],
      'GET /v1/repositories': () => [repository()],
      'GET /v1/repositories/r1/outcomes/issue_triage': () => triageOutcomes({ summary: null }),
    });
    render(<RepositoriesPage />, backend.addonFetch);
    await userEvent.setup().click(await screen.findByRole('button', { name: 'oakestra/oakestra' }));
    await screen.findByText('Recent jobs');
    await waitFor(() => expect(calls(backend.calls, 'GET', '/v1/repositories/r1/outcomes/issue_triage')).toHaveLength(1));
    expect(screen.queryByText('How triage did')).toBeNull();
  });
});
