import { PageChromeProvider, TooltipProvider } from '@oakestra/ui';
import { createFakeBackend, json, renderInHost, type FakeRoutes } from '@oakestra/dashboard-sdk/testing';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ComponentProps } from 'react';
import { NavLink, Route, Routes, useLocation } from 'react-router';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

import type { Repository } from '../api';
import { adminMe, connection, endpoint, githubPlatform, memberMe, repository, setupFixture } from '../../test/fixtures';
import { RepositoryPage } from './RepositoryPage';

// The test host lends no router link to page components (the shell does), so page links get one here.
function RouterLink({ href, ...props }: ComponentProps<'a'> & { href: string; end?: boolean }) {
  return <NavLink to={href} {...props} />;
}

function renderRepository(routes: FakeRoutes, { admin = true }: { admin?: boolean } = {}) {
  const backend = createFakeBackend({
    'GET /v1/me': () => (admin ? adminMe() : memberMe()),
    'GET /v1/platforms': () => [githubPlatform()],
    'GET /v1/connections': () => [connection()],
    'GET /v1/setup': () => setupFixture({ oakestra: 'done' }, {}),
    'GET /v1/llm-endpoints': () => [endpoint()],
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
      path: `/addons/${ADDON_ID}/integrations/repositories/:repositoryId`,
      route: `/addons/${ADDON_ID}/integrations/repositories/r1`,
    },
  );
  const patches = () => backend.calls.filter((c) => c.method === 'PATCH' && c.path === '/v1/repositories/r1');
  return { ...host, backend, patches, user: userEvent.setup() };
}

const withRepository = (over: Partial<Repository> = {}): FakeRoutes => ({ 'GET /v1/repositories': () => [repository(over)] });
const save = () => screen.getByRole('button', { name: 'Save changes' });
const section = (name: string) => screen.findByRole('region', { name });

describe('RepositoryPage', () => {
  it('names the repository, its state and its last problem', async () => {
    renderRepository(withRepository({ last_error: 'GitHub rejected the token.' }));
    expect(await screen.findByRole('heading', { level: 1, name: 'oakestra/oakestra' })).toBeInTheDocument();
    expect(screen.getAllByText('Problem').length).toBeGreaterThan(0);
    expect(screen.getByText('GitHub rejected the token.')).toBeInTheDocument();
  });

  it('keeps showing the triggers a limit skipped after later checks went fine', async () => {
    renderRepository(withRepository({ cap_skips: { at: Date.now(), count: 1, text: 'A trigger on #30 was skipped.' } }));
    expect(await screen.findByText('Automatic runs were skipped')).toBeInTheDocument();
    expect(screen.getByText('A trigger on #30 was skipped.')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Dismiss/ })).toBeNull();
  });

  it('says so when there is no repository with this id', async () => {
    renderRepository({ 'GET /v1/repositories': () => [] });
    expect(await screen.findByText('Repository not found')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Back to integrations' })).toHaveAttribute('href', `/addons/${ADDON_ID}/integrations`);
  });

  it('shows its status with a link to the account, and the workflows that use it as plain links', async () => {
    renderRepository(withRepository({ workflows: [{ id: 'w1', name: 'Pull request review', enabled: true }, { id: 'w2', name: 'Issue triage', enabled: false }] }));
    const health = within(await section('Status'));
    expect(health.getByText('Working')).toBeInTheDocument();
    expect(await health.findByRole('link', { name: 'GitHub App' })).toHaveAttribute('href', `/addons/${ADDON_ID}/integrations/accounts/c1`);
    const used = within(await screen.findByRole('list', { name: 'Workflows that use this repository' }));
    expect(used.getByRole('link', { name: 'Pull request review' })).toHaveAttribute('href', `/addons/${ADDON_ID}/workflows/w1`);
    expect(used.getByText('Off')).toBeInTheDocument();
  });

  it('offers no way to attach or detach a workflow, and no Run now, since the trigger decides', async () => {
    renderRepository(withRepository());
    await screen.findByRole('list', { name: 'Workflows that use this repository' });
    expect(screen.queryByRole('button', { name: /Attach|Detach/ })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Run now' })).toBeNull();
    expect(screen.queryByRole('tablist')).toBeNull();
  });

  it('says so when no workflow uses it', async () => {
    renderRepository(withRepository({ workflows: [] }));
    expect(await screen.findByText('No workflow uses this repository')).toBeInTheDocument();
  });

  it('links to its runs', async () => {
    renderRepository(withRepository());
    expect(await screen.findByRole('link', { name: 'View runs' })).toHaveAttribute('href', `/addons/${ADDON_ID}/runs?repository=r1`);
  });

  it('shows its own settings, with the placement collapsed and the reproduction commands until it is switched on', async () => {
    renderRepository(withRepository());
    expect(await screen.findByLabelText('Notes for the assistant')).toBeInTheDocument();
    expect(await section('Running commands')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^Placement/ })).toHaveAttribute('aria-expanded', 'false');
    expect(screen.getByText('Oakestra chooses')).toBeInTheDocument();
    expect(screen.queryByLabelText('Setup command')).toBeNull();
    expect(screen.queryByRole('radiogroup', { name: /mode/i })).toBeNull();
  });

  it('shows the settings as text to someone who is not an administrator', async () => {
    renderRepository(withRepository(), { admin: false });
    expect(await screen.findByText('Only an administrator can change these settings.')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Save changes' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'More actions' })).toBeNull();
  });

  it('puts a field error at its field, and any other failure above the form', async () => {
    const { user, backend } = renderRepository({
      ...withRepository(),
      'PATCH /v1/repositories/r1': () => json({ error: { code: 'invalid', message: 'model: unknown model "gpt-9"' } }, { status: 422 }),
    });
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
    const { user, patches } = renderRepository(withRepository());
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
      enabled: true,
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
    const { user } = renderRepository(withRepository());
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

  it('pauses the checks of the repository with its switch', async () => {
    const { user, patches } = renderRepository(withRepository());
    const pause = await screen.findByRole('switch', { name: 'Pause checks for this repository' });
    expect(pause).not.toBeChecked();
    await user.click(pause);
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toMatchObject({ enabled: false });
  });

  it('shows a paused repository with its switch on', async () => {
    renderRepository(withRepository({ enabled: false }));
    expect(await screen.findByRole('switch', { name: 'Pause checks for this repository' })).toBeChecked();
    expect(screen.getAllByText('Paused').length).toBeGreaterThan(0);
  });
});

describe('RepositoryPage, removing the repository', () => {
  // A route for everything else, so the redirect after a removal shows where it went.
  function Elsewhere() {
    return <output aria-label="Location">{useLocation().pathname}</output>;
  }

  function renderRemoval(routes: FakeRoutes) {
    const backend = createFakeBackend({
      'GET /v1/me': () => adminMe(),
      'GET /v1/platforms': () => [githubPlatform()],
      'GET /v1/connections': () => [connection()],
      'GET /v1/setup': () => setupFixture({ oakestra: 'done' }, {}),
      'GET /v1/llm-endpoints': () => [endpoint()],
      ...routes,
    });
    renderInHost(
      <TooltipProvider>
        <PageChromeProvider Link={RouterLink}>
          <Routes>
            <Route path="integrations/repositories/:repositoryId" element={<RepositoryPage />} />
            <Route path="*" element={<Elsewhere />} />
          </Routes>
        </PageChromeProvider>
      </TooltipProvider>,
      { addon: { addonId: ADDON_ID }, backend, path: `/addons/${ADDON_ID}/*`, route: `/addons/${ADDON_ID}/integrations/repositories/r1` },
    );
    return { backend, user: userEvent.setup() };
  }

  async function openRemove(user: ReturnType<typeof userEvent.setup>) {
    await user.click(await screen.findByRole('button', { name: 'More actions' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Remove repository' }));
    return screen.findByRole('alertdialog');
  }

  it('names the workflows it is taken out of, and goes to its account once removed', async () => {
    const { backend, user } = renderRemoval({
      'GET /v1/repositories': () => [repository({ workflows: [{ id: 'w1', name: 'Pull request review', enabled: true }, { id: 'w2', name: 'Issue triage', enabled: false }] })],
      'DELETE /v1/repositories/r1': () => new Response(null, { status: 204 }),
    });
    const dialog = within(await openRemove(user));
    expect(dialog.getByText(/taken out of the Repository trigger of 2 workflows \(Pull request review, Issue triage\)/)).toBeInTheDocument();
    expect(dialog.queryByText(/adds it again/)).toBeNull();
    await user.click(dialog.getByRole('button', { name: 'Remove repository' }));
    expect(await screen.findByLabelText('Location')).toHaveTextContent(`/addons/${ADDON_ID}/integrations/accounts/c1`);
    expect(backend.calls.filter((c) => c.method === 'DELETE')).toHaveLength(1);
  });

  it('keeps the dialog open with the reason when the server refuses', async () => {
    const { user } = renderRemoval({
      'GET /v1/repositories': () => [repository()],
      'DELETE /v1/repositories/r1': () =>
        json({ error: { code: 'conflict', message: 'The workflow Pull request review is on and would have no repository left.' } }, { status: 409 }),
    });
    const dialog = within(await openRemove(user));
    await user.click(dialog.getByRole('button', { name: 'Remove repository' }));
    expect(await dialog.findByText(/would have no repository left/)).toBeInTheDocument();
    expect(screen.getByRole('alertdialog')).toBeInTheDocument();
    expect(screen.queryByLabelText('Location')).toBeNull();
  });
});
