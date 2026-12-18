import { createMemoryPreferenceStore } from '@oakestra/dashboard-sdk';
import { createFakeBackend, type FakeRoutes, json, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { PageChromeProvider, TooltipProvider } from '@oakestra/ui';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ComponentProps } from 'react';
import { NavLink, useLocation } from 'react-router';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

import { catalogFixture } from '../../test/designer';
import { adminMe, connection, githubPlatform, memberMe, repository, setupFixture, templateDefinition, workflow, workflowTemplates } from '../../test/fixtures';
import type { WorkflowDefinition } from '../api';
import { WorkflowsPage } from './WorkflowsPage';

function RouterLink({ href, ...props }: ComponentProps<'a'> & { href: string; end?: boolean }) {
  return <NavLink to={href} {...props} />;
}

function Location() {
  const location = useLocation();
  return (
    <>
      <output aria-label="Location">{location.pathname}</output>
      <output aria-label="Query">{location.search}</output>
    </>
  );
}

const render = (routes: FakeRoutes = {}, { admin = true, preferences = createMemoryPreferenceStore() } = {}) => {
  const backend = createFakeBackend({
    'GET /v1/me': () => (admin ? adminMe() : memberMe()),
    'GET /v1/platforms': () => [githubPlatform()],
    'GET /v1/connections': () => [connection()],
    'GET /v1/integrations': () => [],
    'GET /v1/setup': () => setupFixture({ oakestra: 'done' }),
    'GET /v1/repositories': () => [repository(), repository({ id: 'r2', full_name: 'oakestra/docs' })],
    'GET /v1/workflow-templates': workflowTemplates,
    'GET /v1/workflow-catalog': catalogFixture,
    ...routes,
  });
  const host = renderInHost(
    <TooltipProvider>
      <PageChromeProvider Link={RouterLink}>
        <WorkflowsPage />
        <Location />
      </PageChromeProvider>
    </TooltipProvider>,
    { addon: { addonId: ADDON_ID }, backend, preferences, user: { username: 'admin' } },
  );
  const calls = (method: string, path: string) => backend.calls.filter((c) => c.method === method && c.path === path);
  return { ...host, backend, calls, user: userEvent.setup() };
};

describe('WorkflowsPage', () => {
  it('shows the empty state with a way to create the first workflow', async () => {
    render({ 'GET /v1/workflows': () => [] });
    expect(await screen.findByText('No workflows yet')).toBeInTheDocument();
    expect(screen.getAllByRole('button', { name: /New workflow/ }).length).toBeGreaterThan(0);
  });

  it('says when the templates cannot be loaded instead of loading for good', async () => {
    const { user } = render({
      'GET /v1/workflows': () => [],
      'GET /v1/workflow-templates': () => json({ error: { code: 'internal', message: 'database is locked' } }, { status: 500 }),
    });
    await user.click((await screen.findAllByRole('button', { name: /New workflow/ }))[0] as HTMLElement);
    expect(await screen.findByText('Could not load the templates')).toBeInTheDocument();
  });

  it('tells a non-admin that an administrator has to create the first one, without a button', async () => {
    render({ 'GET /v1/workflows': () => [] }, { admin: false });
    expect(await screen.findByText('An administrator has to create the first workflow.')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /New workflow/ })).toBeNull();
  });

  it('shows the backend message when the call fails', async () => {
    render({ 'GET /v1/workflows': () => json({ error: { code: 'internal', message: 'database is locked' } }, { status: 500 }) });
    expect(await screen.findByText(/database is locked/)).toBeInTheDocument();
  });

  it('lists name, description, version and repositories, and switches one off with the switch', async () => {
    const { user, calls } = render({
      'GET /v1/workflows': () => [workflow(), workflow({ id: 'w2', name: 'Issue triage', description: '', repository_ids: [], enabled: false })],
      'POST /v1/workflows/w1/disable': () => workflow({ enabled: false }),
    });
    expect(await screen.findByRole('link', { name: 'Pull request review' })).toHaveAttribute('href', `/addons/${ADDON_ID}/workflows/w1`);
    expect(screen.getByText('Reviews each new head commit of a pull request.')).toBeInTheDocument();
    expect(screen.getAllByText('Version 3').length).toBeGreaterThan(0);
    expect(screen.getByText('oakestra/oakestra')).toBeInTheDocument();
    expect(screen.getByText('No repository chosen')).toBeInTheDocument();
    expect(screen.getByRole('switch', { name: 'Switch Issue triage on or off' })).not.toBeChecked();
    await user.click(screen.getByRole('switch', { name: 'Switch Pull request review on or off' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows/w1/disable')).toHaveLength(1));
  });

  it('says why a workflow without a repository cannot be switched on, before the server refuses', async () => {
    const empty = { name: 'Empty', triggers: [{ repository: { repositories: [], events: [{ event: 'issue.opened' }] } }], steps: [] };
    render({ 'GET /v1/workflows': () => [workflow({ id: 'w3', name: 'Empty', repository_ids: [], enabled: false, definition: empty })] });
    const toggle = await screen.findByRole('switch', { name: 'Switch Empty on or off' });
    expect(toggle).toBeDisabled();
    expect(screen.getByText('To switch it on, choose at least one repository in its Repository trigger.')).toBeInTheDocument();
  });

  it('shows a badge instead of the switch to someone who is not an administrator', async () => {
    render({ 'GET /v1/workflows': () => [workflow()] }, { admin: false });
    await screen.findByRole('link', { name: 'Pull request review' });
    expect(screen.queryByRole('switch')).toBeNull();
    expect(screen.getByText('On')).toBeInTheDocument();
  });

  it('only asks which template to start from, then opens its unsaved draft', async () => {
    const { user, calls } = render({ 'GET /v1/workflows': () => [workflow()] });
    await user.click((await screen.findAllByRole('button', { name: /New workflow/ }))[0] as HTMLElement);
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    expect(within(dialog).queryByLabelText('Name')).toBeNull();
    expect(within(dialog).queryByRole('checkbox')).toBeNull();
    await user.click(await within(dialog).findByRole('option', { name: /^Issue triage/ }));
    await user.click(within(dialog).getByRole('button', { name: 'Open the designer' }));
    await waitFor(() => expect(screen.getByRole('status', { name: 'Location' }).textContent).toBe(`/addons/${ADDON_ID}/workflows/new`));
    expect(screen.getByLabelText('Query')).toHaveTextContent('?template=triage');
    expect(calls('POST', '/v1/workflows')).toHaveLength(0);
  });

  it('offers a blank start', async () => {
    const { user } = render({ 'GET /v1/workflows': () => [] });
    await user.click((await screen.findAllByRole('button', { name: /New workflow/ }))[0] as HTMLElement);
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    await user.click(await within(dialog).findByRole('option', { name: /^Blank/ }));
    await user.click(within(dialog).getByRole('button', { name: 'Open the designer' }));
    expect(await screen.findByLabelText('Query')).toHaveTextContent('?template=blank');
  });

  it('says in plain words whether a workflow changes things or only comments, where it can tell', async () => {
    const triage = templateDefinition('triage');
    triage.steps.splice(1, 0, { id: 'labels', uses: 'forge.add_labels' }, { id: 'type', uses: 'forge.set_issue_type' });
    const agentOnly: WorkflowDefinition = { name: 'Own', triggers: [], steps: [{ id: 'a', uses: 'agent.run' }] };
    render({
      'GET /v1/workflows': () => [
        workflow({ id: 'w1', name: 'Review', definition: templateDefinition('review') }),
        workflow({ id: 'w2', name: 'Triage', definition: triage }),
        workflow({ id: 'w3', name: 'Own', definition: agentOnly }),
      ],
    });
    await screen.findByRole('link', { name: 'Review' });
    expect(screen.getAllByText('Writes comments only.')).toHaveLength(1);
    expect(screen.getByText('Changes the repository: add labels, set issue type.')).toBeInTheDocument();
    expect(screen.queryByText(/Writes comments only\.$/, { selector: 'li' })).toBeNull();
  });

});

