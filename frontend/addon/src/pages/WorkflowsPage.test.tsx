import { createMemoryPreferenceStore } from '@oakestra/dashboard-sdk';
import { createFakeBackend, type FakeRoutes, json, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { PageChromeProvider, TooltipProvider } from '@oakestra/ui';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ComponentProps } from 'react';
import { NavLink, useLocation } from 'react-router';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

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
    'GET /v1/import': () => ({ done: true, report: null }),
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
    expect(await screen.findByText('Could not load the form')).toBeInTheDocument();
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
    expect(screen.getByText('No repositories')).toBeInTheDocument();
    expect(screen.getByRole('switch', { name: 'Run Issue triage' })).not.toBeChecked();
    await user.click(screen.getByRole('switch', { name: 'Run Pull request review' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows/w1/disable')).toHaveLength(1));
  });

  it('shows a badge instead of the switch to someone who is not an administrator', async () => {
    render({ 'GET /v1/workflows': () => [workflow()] }, { admin: false });
    await screen.findByRole('link', { name: 'Pull request review' });
    expect(screen.queryByRole('switch')).toBeNull();
    expect(screen.getByText('On')).toBeInTheDocument();
  });

  it('creates a workflow from a template under a free name and opens it', async () => {
    const { user, calls } = render({
      'GET /v1/workflows': () => [workflow()],
      'POST /v1/workflows': ({ body }) => new Response(JSON.stringify({ ...workflow({ id: 'w9', name: (body as { definition: { name: string } }).definition.name }), warnings: [] }), { status: 201 }),
    });
    await user.click((await screen.findAllByRole('button', { name: /New workflow/ }))[0] as HTMLElement);
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    // The first template is the default choice and its name is taken, so the suggestion is numbered.
    expect(await within(dialog).findByLabelText('Name')).toHaveValue('Pull request review (2)');
    await user.click(within(dialog).getByRole('radio', { name: /Issue triage/ }));
    expect(within(dialog).getByLabelText('Name')).toHaveValue('Issue triage');
    await user.click(within(dialog).getByRole('checkbox', { name: 'oakestra/docs' }));
    await user.click(within(dialog).getByRole('button', { name: 'Create workflow' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows')).toHaveLength(1));
    const body = calls('POST', '/v1/workflows')[0]?.body as { definition: { name: string; repositories: string[] } };
    expect(body.definition.name).toBe('Issue triage');
    expect(body.definition.repositories).toEqual(['GitHub App:oakestra/docs']);
    await waitFor(() => expect(screen.getByRole('status', { name: 'Location' }).textContent).toBe(`/addons/${ADDON_ID}/workflows/w9`));
  });

  describe('creating from each template', () => {
    // The switch that gives each template its rights, and what turning it on writes.
    const cases = [
      ['review', 'Pull request review', 'switch', 'Allow "Request changes"', 'request_changes', true],
      ['triage', 'Issue triage', 'switch', 'Make the changes', 'apply_changes', true],
      ['enrichment', 'Bug enrichment', 'switch', 'Add the verdict label', 'apply_changes', true],
      ['fix-issue', 'Fix issue', 'combobox', 'After the plan', 'after_plan', 'ask'],
    ] as const;

    const open = async (routes: FakeRoutes = {}) => {
      const host = render({
        'GET /v1/workflows': () => [],
        'POST /v1/workflows': ({ body }) => new Response(JSON.stringify({ ...workflow({ id: 'w9', name: (body as { definition: { name: string } }).definition.name }), warnings: [] }), { status: 201 }),
        ...routes,
      });
      await host.user.click((await screen.findAllByRole('button', { name: /New workflow/ }))[0] as HTMLElement);
      return { ...host, dialog: await screen.findByRole('dialog', { name: 'New workflow' }) };
    };

    it.each(cases)('shows the form of %s right after it is chosen and creates the workflow with the changed value only', async (id, name, role, control, setting, value) => {
      const { user, dialog, calls } = await open();
      await user.click(await within(dialog).findByRole('radio', { name: new RegExp(`^${name}`) }));
      expect(within(dialog).getByLabelText('Name')).toHaveValue(name);
      const field = within(dialog).getByRole(role, { name: control });
      if (role === 'switch') {
        await user.click(field);
      } else {
        await user.click(field);
        await user.click(await screen.findByRole('option', { name: 'Ask for approval' }));
      }
      await user.click(within(dialog).getByRole('button', { name: 'Create workflow' }));
      await waitFor(() => expect(calls('POST', '/v1/workflows')).toHaveLength(1));
      const sent = (calls('POST', '/v1/workflows')[0]?.body as { definition: WorkflowDefinition }).definition;
      const wanted = structuredClone(workflowTemplates().find((t) => t.id === id)?.definition as WorkflowDefinition);
      (wanted.settings as Record<string, { value: unknown }>)[setting]!.value = value;
      wanted.repositories = [];
      // No workflow named Bug enrichment is there, so a triage starts none.
      if (id === 'triage') (wanted.settings as Record<string, { value: unknown }>).enrichment_workflow!.value = '';
      expect(sent).toEqual(wanted);
      expect(JSON.stringify(sent.settings)).toBe(JSON.stringify(wanted.settings));
    });

    it('shows the settings of a template in sections, and none for a blank workflow', async () => {
      const { user, dialog } = await open();
      await user.click(await within(dialog).findByRole('radio', { name: /^Issue triage/ }));
      for (const group of ['Changes the workflow makes', 'Labels', 'Triage']) expect(within(dialog).getByRole('region', { name: group })).toBeInTheDocument();
      await user.click(within(dialog).getByRole('radio', { name: /^Blank/ }));
      expect(within(dialog).queryByRole('region', { name: 'Labels' })).toBeNull();
      await user.click(within(dialog).getByRole('radio', { name: /^Fix issue/ }));
      expect(within(dialog).getByRole('region', { name: 'Approval' })).toBeInTheDocument();
      expect(within(dialog).queryByRole('region', { name: 'Labels' })).toBeNull();
    });

    it('does not carry what was typed for one template over to the next', async () => {
      const { user, dialog } = await open();
      await user.click(await within(dialog).findByRole('radio', { name: /^Issue triage/ }));
      await user.click(within(dialog).getByRole('switch', { name: 'Make the changes' }));
      await user.click(within(dialog).getByRole('radio', { name: /^Bug enrichment/ }));
      expect(within(dialog).getByRole('switch', { name: 'Add the verdict label' })).not.toBeChecked();
      await user.click(within(dialog).getByRole('radio', { name: /^Issue triage/ }));
      expect(within(dialog).getByRole('switch', { name: 'Make the changes' })).not.toBeChecked();
    });

    it('starts no enrichment from a triage when no workflow of that name is there, and keeps the one that is', async () => {
      const first = await open();
      await first.user.click(await within(first.dialog).findByRole('radio', { name: /^Issue triage/ }));
      expect(within(first.dialog).getByLabelText('Workflow for bugs')).toHaveValue('');
      first.unmount();

      const second = await open({ 'GET /v1/workflows': () => [workflow({ id: 'w4', name: 'Bug enrichment' })] });
      await second.user.click(await within(second.dialog).findByRole('radio', { name: /^Issue triage/ }));
      expect(within(second.dialog).getByLabelText('Workflow for bugs')).toHaveValue('Bug enrichment');
    });

    it('puts a refused setting at its field and keeps the dialog', async () => {
      const { user, dialog } = await open({
        'POST /v1/workflows': () =>
          json({ error: { code: 'unprocessable', message: 'The definition has problems.', details: { problems: [{ path: 'settings.max_labels.value', message: 'This must lie between 0 and 10.' }] } } }, { status: 422 }),
      });
      await user.click(await within(dialog).findByRole('radio', { name: /^Issue triage/ }));
      await user.click(within(dialog).getByRole('button', { name: 'Create workflow' }));
      expect(await within(dialog).findByText('This must lie between 0 and 10.')).toBeInTheDocument();
      expect(within(dialog).getByLabelText('Most labels per issue')).toHaveAttribute('aria-invalid', 'true');
      expect(screen.getByRole('dialog', { name: 'New workflow' })).toBeInTheDocument();
    });
  });

  it('says in plain words whether a workflow changes things or only comments, where it can tell', async () => {
    const triage = templateDefinition('triage');
    (triage.settings as Record<string, { value: unknown }>).apply_changes!.value = true;
    render({
      'GET /v1/workflows': () => [
        workflow({ id: 'w1', name: 'Review', definition: templateDefinition('review') }),
        workflow({ id: 'w2', name: 'Triage', definition: triage }),
        workflow({ id: 'w3', name: 'Own' }),
      ],
    });
    await screen.findByRole('link', { name: 'Review' });
    expect(screen.getAllByText('Only comments.')).toHaveLength(1);
    expect(screen.getByText('Changes things: sets the issue type, labels and assignee.')).toBeInTheDocument();
    expect(screen.queryByText(/Only comments\.$/, { selector: 'li' })).toBeNull();
  });

  it('starts a blank workflow from one agent step', async () => {
    const { user, calls } = render({
      'GET /v1/workflows': () => [],
      'POST /v1/workflows': () => new Response(JSON.stringify({ ...workflow({ id: 'w9' }), warnings: [] }), { status: 201 }),
    });
    await user.click((await screen.findAllByRole('button', { name: /New workflow/ }))[0] as HTMLElement);
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    await user.click(await within(dialog).findByRole('radio', { name: /Blank/ }));
    await user.click(within(dialog).getByRole('button', { name: 'Create workflow' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows')).toHaveLength(1));
    const body = calls('POST', '/v1/workflows')[0]?.body as { definition: { name: string; steps: { uses: string }[]; repositories: string[] } };
    expect(body.definition.name).toBe('New workflow');
    expect(body.definition.steps.map((s) => s.uses)).toEqual(['agent']);
    expect(body.definition.repositories).toEqual([]);
    // A blank workflow is a placeholder to build on, so it opens in the designer.
    expect(await screen.findByLabelText('Query')).toHaveTextContent('?tab=definition');
  });

  it('puts a refused name at the name field', async () => {
    const { user } = render({
      'GET /v1/workflows': () => [],
      'POST /v1/workflows': () => json({ error: { code: 'unprocessable', message: 'name: a workflow with this name exists' } }, { status: 422 }),
    });
    await user.click((await screen.findAllByRole('button', { name: /New workflow/ }))[0] as HTMLElement);
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    await user.click(await within(dialog).findByRole('button', { name: 'Create workflow' }));
    expect(await within(dialog).findByText('a workflow with this name exists')).toBeInTheDocument();
    expect(within(dialog).getByLabelText('Name')).toHaveAttribute('aria-invalid', 'true');
  });
});

describe('import problems', () => {
  const report = {
    at: 1_700_000_000_000,
    workflows: [],
    waiting_runs: 0,
    ended_runs: 0,
    handled_items: 0,
    cancelled_jobs: 0,
    problems: [{ repository_id: 'r1', repository: 'oakestra/oakestra', feature: 'issue_triage', message: 'The option label_allowlist could not be used with the deny list.' }],
  };

  it('lists what could not be carried over, with the repository, until it is dismissed in this browser', async () => {
    const preferences = createMemoryPreferenceStore();
    const { user, unmount } = render({ 'GET /v1/workflows': () => [workflow()], 'GET /v1/import': () => ({ done: true, report }) }, { preferences });
    const list = await screen.findByRole('list', { name: 'Import problems' });
    expect(within(list).getByText('oakestra/oakestra')).toBeInTheDocument();
    expect(within(list).getByText(/label_allowlist could not be used/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Dismiss this notice' }));
    expect(screen.queryByRole('list', { name: 'Import problems' })).toBeNull();
    unmount();

    // The dismissal is remembered by the browser, not by the server.
    render({ 'GET /v1/workflows': () => [workflow()], 'GET /v1/import': () => ({ done: true, report }) }, { preferences });
    await screen.findByRole('link', { name: 'Pull request review' });
    expect(screen.queryByRole('list', { name: 'Import problems' })).toBeNull();
  });

  it('shows nothing when the import had no problems', async () => {
    render({ 'GET /v1/workflows': () => [workflow()], 'GET /v1/import': () => ({ done: true, report: { ...report, problems: [] } }) });
    await screen.findByRole('link', { name: 'Pull request review' });
    expect(screen.queryByText(/could not be carried over/)).toBeNull();
  });
});
