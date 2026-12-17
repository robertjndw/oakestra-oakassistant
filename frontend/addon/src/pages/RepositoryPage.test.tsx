import { PageChromeProvider, TooltipProvider } from '@oakestra/ui';
import { createFakeBackend, json, renderInHost, type FakeRoutes } from '@oakestra/dashboard-sdk/testing';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ComponentProps } from 'react';
import { NavLink } from 'react-router';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

import type { Repository } from '../api';
import { adminMe, connection, endpoint, githubPlatform, job, memberMe, repository, repositoryLabels, run, setupFixture, workflow } from '../../test/fixtures';
import { RepositoryPage } from './RepositoryPage';

// The test host lends no router link to page components (the shell does), so page links get one here.
function RouterLink({ href, ...props }: ComponentProps<'a'> & { href: string; end?: boolean }) {
  return <NavLink to={href} {...props} />;
}

function renderRepository(routes: FakeRoutes, { tab, admin = true }: { tab?: string; admin?: boolean } = {}) {
  const backend = createFakeBackend({
    'GET /v1/me': () => (admin ? adminMe() : memberMe()),
    'GET /v1/workflows': () => [workflow(), workflow({ id: 'w2', name: 'Issue triage', repository_ids: [] })],
    'GET /v1/runs': () => [],
    'GET /v1/platforms': () => [githubPlatform()],
    'GET /v1/connections': () => [connection()],
    'GET /v1/setup': () => setupFixture({ oakestra: 'done' }, {}),
    'GET /v1/llm-endpoints': () => [endpoint()],
    'GET /v1/jobs': () => [],
    'GET /v1/repositories/r1/labels': repositoryLabels,
    'PATCH /v1/repositories/r1': () => repository(),
    ...routes,
  });
  const host = renderInHost(
    // The shell provides the tooltip provider; the test host does not.
    <TooltipProvider>
      <PageChromeProvider Link={RouterLink}>
        <RepositoryPage />
      </PageChromeProvider>
    </TooltipProvider>,
    {
      addon: { addonId: ADDON_ID },
      backend,
      path: `/addons/${ADDON_ID}/repositories/:repositoryId`,
      route: `/addons/${ADDON_ID}/repositories/r1${tab ? `?tab=${tab}` : ''}`,
    },
  );
  const patches = () => backend.calls.filter((c) => c.method === 'PATCH' && c.path === '/v1/repositories/r1');
  return { ...host, backend, patches, user: userEvent.setup() };
}

const withRepository = (over: Partial<Repository> = {}): FakeRoutes => ({ 'GET /v1/repositories': () => [repository(over)] });
const tab = (label: string) => screen.getByRole('tab', { name: label });
const openTab = async (user: ReturnType<typeof userEvent.setup>, label: string) => {
  await user.click(await screen.findByRole('tab', { name: new RegExp(`^${label}`) }));
};
const save = () => screen.getByRole('button', { name: 'Save changes' });
const section = (name: string) => screen.findByRole('region', { name });
describe('RepositoryPage', () => {
  it('names the repository, its state and its last problem', async () => {
    renderRepository(withRepository({ last_error: 'GitHub rejected the token.' }));
    expect(await screen.findByRole('heading', { level: 1, name: 'oakestra/oakestra' })).toBeInTheDocument();
    expect(screen.getByText('Problem')).toBeInTheDocument();
    expect(screen.getByText('GitHub rejected the token.')).toBeInTheDocument();
  });

  it('says so when there is no repository with this id', async () => {
    renderRepository({ 'GET /v1/repositories': () => [] });
    expect(await screen.findByText('Repository not found')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Back to repositories' })).toHaveAttribute('href', `/addons/${ADDON_ID}/repositories`);
  });

  it('has General, Workflows and Activity, opens on General, and has no mode or feature options any more', async () => {
    renderRepository(withRepository());
    const list = await screen.findByRole('tablist', { name: 'Repository sections' });
    expect(within(list).getAllByRole('tab').map((t) => t.textContent)).toEqual(['General', 'Workflows', 'Activity']);
    expect(tab('General')).toHaveAttribute('aria-selected', 'true');
    expect(await screen.findByLabelText('Notes for the assistant')).toBeInTheDocument();
    expect(screen.queryByRole('radiogroup', { name: /mode/i })).toBeNull();
  });

  it('keeps the placement collapsed until asked for, and the reproduction commands until it is switched on', async () => {
    renderRepository(withRepository(), { tab: 'general' });
    expect(await section('Reproducing bugs')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^Placement/ })).toHaveAttribute('aria-expanded', 'false');
    expect(screen.getByText('Oakestra chooses')).toBeInTheDocument();
    expect(screen.queryByLabelText('Setup command')).toBeNull();
  });

  it('shows the activity on its own tab, and keeps a draft while looking at it', async () => {
    const { user } = renderRepository(withRepository(), { tab: 'general' });
    const notes = await screen.findByLabelText('Notes for the assistant');
    await user.type(notes, 'x');
    await openTab(user, 'Activity');
    expect(await screen.findByText('No runs yet')).toBeInTheDocument();
    expect(await screen.findByText('No jobs yet')).toBeInTheDocument();
    expect(tab('Activity')).toHaveAttribute('aria-selected', 'true');
    await openTab(user, 'General');
    expect(screen.getByLabelText('Notes for the assistant')).toHaveValue('x');
  });

  it('lists recent runs and jobs, each linked to its page, with a way to all of them', async () => {
    renderRepository(
      {
        ...withRepository(),
        'GET /v1/runs': () => [run(), run({ id: 'run2', state: 'failed', reason: 'The model did not answer.', item: { kind: 'issue', number: 7, title: 'Crash on start', url: '' } })],
        'GET /v1/jobs': () => [job(), job({ id: 'j3', feature: 'fix_issue', phase: 'feedback', subject: { kind: 'issue', number: 8, title: 'Other', url: '' } })],
      },
      { tab: 'activity' },
    );
    const runs = await screen.findByRole('list', { name: 'Recent runs' });
    expect(within(runs).getByRole('link', { name: '#42 Fix the scheduler' })).toHaveAttribute('href', `/addons/${ADDON_ID}/runs/run1`);
    expect(within(runs).getByText('The model did not answer.')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'View all runs' })).toHaveAttribute('href', `/addons/${ADDON_ID}/runs?repository=r1`);
    const jobs = await screen.findByRole('list', { name: 'Recent jobs' });
    expect(within(jobs).getByRole('link', { name: '#42 Fix the scheduler' })).toHaveAttribute('href', `/addons/${ADDON_ID}/jobs/j1`);
    expect(within(jobs).getByText('Feedback')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'View all jobs' })).toHaveAttribute('href', `/addons/${ADDON_ID}/jobs?repository=r1`);
  });

  it('shows the settings as text to someone who is not an administrator', async () => {
    renderRepository(withRepository(), { admin: false });
    expect(await screen.findByText('Only an administrator can change these settings.')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Save changes' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Run now' })).toBeNull();
  });

  it('puts a field error at its field, and any other failure above the form', async () => {
    const { user, backend } = renderRepository(
      {
        ...withRepository(),
        'PATCH /v1/repositories/r1': () => json({ error: { code: 'invalid', message: 'model: unknown model "gpt-9"' } }, { status: 422 }),
      },
      { tab: 'general' },
    );
    const model = await screen.findByLabelText('Model');
    await user.type(model, 'gpt-9');
    await user.click(save());
    expect(await screen.findByText('unknown model "gpt-9"')).toBeInTheDocument();
    expect(model).toHaveAttribute('aria-invalid', 'true');

    backend.use({ 'PATCH /v1/repositories/r1': () => json({ error: { code: 'internal', message: 'database is locked' } }, { status: 500 }) });
    await user.click(save());
    expect(await screen.findByText('Could not save the repository')).toBeInTheDocument();
    expect(screen.getByText('database is locked')).toBeInTheDocument();
  });

  it('checks the polling interval before sending, and sends only repository settings', async () => {
    const { user, patches } = renderRepository(withRepository(), { tab: 'general' });
    const group = await screen.findByRole('radiogroup', { name: 'Time between checks' });
    expect(within(group).getByRole('radio', { name: 'Default' })).toBeChecked();
    await user.click(within(group).getByRole('radio', { name: 'Custom' }));
    await user.type(screen.getByRole('textbox', { name: 'Time between checks: custom value' }), '5');
    await user.click(save());
    expect(await screen.findByText('At least 15 seconds. Choose Default to use the one from the settings.')).toBeInTheDocument();
    expect(patches()).toHaveLength(0);

    await user.click(within(group).getByRole('radio', { name: '5 min' }));
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({
      poll_interval_seconds: 300,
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

  it('counts unsaved changes, and Discard puts the stored values back', async () => {
    const { user } = renderRepository(withRepository(), { tab: 'general' });
    await screen.findByLabelText('Notes for the assistant');
    expect(save()).toBeDisabled();
    expect(screen.getByText('No unsaved changes')).toBeInTheDocument();
    await user.type(screen.getByLabelText('Notes for the assistant'), 'x');
    expect(screen.getByText('1 unsaved change')).toBeInTheDocument();
    expect(save()).toBeEnabled();
    await user.click(screen.getByRole('button', { name: 'Discard' }));
    expect(screen.getByLabelText('Notes for the assistant')).toHaveValue('');
    expect(screen.getByText('No unsaved changes')).toBeInTheDocument();
  });
});

describe('workflows of a repository', () => {
  it('lists the workflows that run here and the others to attach, and detaches and attaches with their version', async () => {
    const { user, backend } = renderRepository(
      {
        ...withRepository(),
        'POST /v1/workflows/w2/repositories/r1': () => workflow({ id: 'w2' }),
        'DELETE /v1/workflows/w1/repositories/r1': () => workflow(),
      },
      { tab: 'workflows' },
    );
    const here = within(await screen.findByRole('list', { name: 'Workflows on this repository' }));
    expect(here.getByRole('link', { name: 'Pull request review' })).toHaveAttribute('href', `/addons/${ADDON_ID}/workflows/w1`);
    const others = within(screen.getByRole('list', { name: 'Workflows that can be attached' }));
    await user.click(others.getByRole('button', { name: 'Attach Issue triage' }));
    await waitFor(() => expect(backend.calls.filter((c) => c.method === 'POST' && c.path.startsWith('/v1/workflows/w2/repositories/r1'))).toHaveLength(1));
    expect(backend.calls.find((c) => c.method === 'POST' && c.path.startsWith('/v1/workflows/w2/repositories/r1'))?.path).toContain('base_version=3');
    await user.click(here.getByRole('button', { name: 'Detach Pull request review' }));
    await waitFor(() => expect(backend.calls.filter((c) => c.method === 'DELETE' && c.path.startsWith('/v1/workflows/w1/repositories/r1'))).toHaveLength(1));
  });

  it('shows them to someone who is not an administrator without the buttons', async () => {
    renderRepository(withRepository(), { tab: 'workflows', admin: false });
    expect(await screen.findByRole('list', { name: 'Workflows on this repository' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^Attach/ })).toBeNull();
    expect(screen.queryByRole('button', { name: /^Detach/ })).toBeNull();
  });

  it('says so when no workflow runs here', async () => {
    renderRepository({ ...withRepository(), 'GET /v1/workflows': () => [] }, { tab: 'workflows' });
    expect(await screen.findByText('No workflow runs here')).toBeInTheDocument();
  });

  it('opens Run now on the repository, with the workflow to choose', async () => {
    const { user } = renderRepository(withRepository());
    await user.click(await screen.findByRole('button', { name: 'Run now' }));
    const dialog = await screen.findByRole('dialog', { name: 'Run now on oakestra/oakestra' });
    expect(await within(dialog).findByLabelText('Workflow')).toBeInTheDocument();
    expect(within(dialog).getByRole('radio', { name: 'Several open issues' })).toBeInTheDocument();
  });
});
