import { createFakeBackend, type FakeRoutes, json, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { PageChromeProvider, TooltipProvider } from '@oakestra/ui';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ComponentProps } from 'react';
import { NavLink, Route, Routes, useLocation } from 'react-router';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

import { catalogFixture } from '../../test/designer';
import { pick, stubFlowDom } from '../../test/designer-harness';
import { adminMe, connection, memberMe, workflow } from '../../test/fixtures';
import type { WorkflowDefinition, WorkflowTemplate } from '../api';
import { NewWorkflowPage } from './WorkflowNewPage';

stubFlowDom();

function RouterLink({ href, ...props }: ComponentProps<'a'> & { href: string; end?: boolean }) {
  return <NavLink to={href} {...props} />;
}

/** Stands in for the shell's guard, which asks before an in-app navigation or a reload leaves unsaved edits. */
function Guard({ when }: { when: boolean }) {
  return <output aria-label="Unsaved guard">{String(when)}</output>;
}

function Location() {
  const location = useLocation();
  return <output aria-label="Location">{`${location.pathname}${location.search}`}</output>;
}

const triageTemplate = (): WorkflowTemplate => ({
  id: 'triage',
  name: 'Issue triage',
  description: 'Sorts new issues.',
  yaml: '',
  definition: {
    name: 'Issue triage',
    description: 'Sorts new issues.',
    settings: { approve: { value: false, type: 'boolean', label: 'Make the changes' } },
    triggers: [{ repository: { repositories: [], events: [{ event: 'issue.opened' }, { command: 'triage', on: 'issue' }] } }],
    steps: [{ id: 'look', uses: 'agent.run', with: { prompt: 'Look' } }],
  },
});

const alertTemplate = (): WorkflowTemplate => ({
  id: 'alert',
  name: 'Chat alert',
  description: 'Tells a channel.',
  yaml: '',
  definition: { name: 'Chat alert', triggers: [{ id: 'hook', event: 'webhook.received' }], steps: [{ id: 'tell', uses: 'notify.send', with: { integration: 'placeholder', text: 'Hi' } }] },
});

const slack = { id: 'i1', name: 'ops', kind: 'slack', base_url: '', auth: 'none', username: '', header_name: '', has_secret: true, allow_private_network: false, created_at: 1, updated_at: 1 };
const http = { ...slack, id: 'i2', name: 'api', kind: 'http' };

function open(template: string, routes: FakeRoutes = {}, { admin = true } = {}) {
  const backend = createFakeBackend({
    'GET /v1/me': () => (admin ? adminMe() : memberMe()),
    'GET /v1/workflow-templates': () => [triageTemplate(), alertTemplate()],
    'GET /v1/workflows': () => [workflow({ name: 'Issue triage' })],
    'GET /v1/workflow-catalog': () => catalogFixture(),
    'GET /v1/connections': () => [connection()],
    'GET /v1/repositories': () => [],
    'GET /v1/integrations': () => [slack, http],
    'POST /v1/connections/c1/sync': () => ({ accounts: ['oakestra'], repositories: [{ full_name: 'oakestra/oakestra', private: false, added: false }] }),
    'POST /v1/workflows/validate': () => ({ problems: [], warnings: [] }),
    'POST /v1/workflows': ({ body }) => json({ ...workflow({ id: 'w9', name: (body as { definition: WorkflowDefinition }).definition.name }), warnings: [] }, { status: 201 }),
    ...routes,
  });
  const host = renderInHost(
    <TooltipProvider>
      <PageChromeProvider Link={RouterLink} UnsavedChangesGuard={Guard}>
        <Routes>
          <Route path={`/addons/${ADDON_ID}/workflows/new`} element={<NewWorkflowPage />} />
          <Route path={`/addons/${ADDON_ID}/workflows/:id`} element={<p>Workflow page</p>} />
        </Routes>
        <Location />
      </PageChromeProvider>
    </TooltipProvider>,
    { addon: { addonId: ADDON_ID }, backend, path: '*', route: `/addons/${ADDON_ID}/workflows/new?template=${template}` },
  );
  const posts = () => backend.calls.filter((c) => c.method === 'POST' && c.path === '/v1/workflows');
  return { ...host, backend, posts, user: userEvent.setup() };
}

describe('NewWorkflowPage', () => {
  it('opens a template as an unsaved draft under a free name, and the first save creates it switched off and moves to it', async () => {
    const { user, posts } = open('triage');
    expect(await screen.findByRole('heading', { level: 1, name: 'Issue triage (2)' })).toBeInTheDocument();
    expect(screen.getByText(/Not saved yet/)).toBeInTheDocument();
    expect(await screen.findByTestId('saved-switched-off')).toHaveTextContent('choose a repository in the Repository trigger');
    expect(await screen.findByRole('group', { name: 'Repository trigger' })).toHaveTextContent('Choose a repository');
    expect(posts()).toHaveLength(0);
    await user.click(screen.getByRole('button', { name: 'Save switched off' }));
    await waitFor(() => expect(posts()).toHaveLength(1));
    // Exactly the contract's shape: the template as it is, renamed, and switched off.
    expect(posts()[0]?.body).toEqual({ definition: { ...triageTemplate().definition, name: 'Issue triage (2)' }, enabled: false });
    await waitFor(() => expect(screen.getByRole('status', { name: 'Location' })).toHaveTextContent(`/addons/${ADDON_ID}/workflows/w9?tab=workflow`));
  }, 15_000);

  it('puts every notice before the boxes, so none is ever below the fold', async () => {
    open('triage');
    const notice = await screen.findByTestId('saved-switched-off');
    const details = await screen.findByRole('complementary', { name: 'Details' });
    expect(notice.compareDocumentPosition(details) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(notice.compareDocumentPosition(screen.getByRole('button', { name: 'Validate' })) & Node.DOCUMENT_POSITION_PRECEDING).toBeTruthy();
  });

  it('saves switched on once the Repository trigger names a repository', async () => {
    const { user, posts } = open('triage');
    await pick('Repository trigger');
    await user.type(await screen.findByPlaceholderText('Search, or type owner/name'), 'oak');
    await user.click(await screen.findByRole('option', { name: /oakestra\/oakestra/ }));
    await waitFor(() => expect(screen.queryByTestId('saved-switched-off')).toBeNull());
    await user.click(screen.getByRole('button', { name: 'Save and switch on' }));
    await waitFor(() => expect(posts()).toHaveLength(1));
    const body = posts()[0]?.body as { definition: WorkflowDefinition; enabled: boolean };
    expect(body.enabled).toBe(true);
    expect(body.definition.triggers).toEqual([{ repository: { repositories: ['GitHub App:oakestra/oakestra'], events: [{ event: 'issue.opened' }, { command: 'triage', on: 'issue' }] } }]);
    expect(body.definition).not.toHaveProperty('repositories');
  });

  it('can save a finished draft switched off, and offers that when another workflow is in the way', async () => {
    const message = 'The workflow "Fix" already listens to issue.assigned_to_assistant on oakestra/oakestra; only one workflow per repository may be switched on for it.';
    const { user, posts } = open('alert', {
      'POST /v1/workflows': ({ body }) =>
        (body as { enabled: boolean }).enabled
          ? json({ error: { code: 'unprocessable', message: 'The definition has problems.', details: { problems: [{ path: 'triggers[0]', message }] } } }, { status: 422 })
          : json({ ...workflow({ id: 'w9', name: 'Chat alert' }), warnings: [] }, { status: 201 }),
    });
    await user.click(await screen.findByRole('button', { name: 'More ways to save' }));
    await user.click(await screen.findByRole('menuitem', { name: /Save switched off/ }));
    // The template's open choices are asked for however it is saved.
    expect(await screen.findByText('Choose a service.')).toBeInTheDocument();
    expect(posts()).toHaveLength(0);
    await user.click(screen.getByRole('combobox', { name: 'The service for tell' }));
    await user.click(await screen.findByRole('option', { name: 'ops (slack)' }));
    await user.click(screen.getByRole('button', { name: 'Save and switch on' }));
    const found = await screen.findByRole('group', { name: 'Not saved: 1 problem to fix' });
    await user.click(within(found).getByRole('button', { name: 'Save switched off' }));
    await waitFor(() => expect(posts()).toHaveLength(2));
    expect(posts().map((c) => (c.body as { enabled: boolean }).enabled)).toEqual([true, false]);
  });

  it('starts blank with no trigger and no steps, only the places to add them, and keeps the draft when the server refuses it', async () => {
    const { user, posts } = open('blank', {
      'POST /v1/workflows': () => json({ error: { code: 'unprocessable', message: 'The definition has problems.', details: { problems: [{ path: 'name', message: 'A workflow with this name exists.' }] } } }, { status: 422 }),
    });
    expect(await screen.findByRole('heading', { level: 1, name: 'New workflow' })).toBeInTheDocument();
    const flow = await screen.findByRole('region', { name: 'Workflow designer' });
    expect(within(flow).getAllByRole('button', { name: 'Add a trigger' }).length).toBeGreaterThan(0);
    expect(within(flow).getAllByRole('button', { name: /Add a step/ }).length).toBeGreaterThan(0);
    expect(screen.queryByTestId('saved-switched-off')).toBeNull();
    await user.click(screen.getByRole('button', { name: 'Save and switch on' }));
    await waitFor(() => expect(posts()).toHaveLength(1));
    expect(posts()[0]?.body).toEqual({ definition: { name: 'New workflow', description: '', triggers: [], steps: [] }, enabled: true });
    expect(await screen.findAllByText('A workflow with this name exists.')).not.toHaveLength(0);
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('New workflow');
    expect(screen.getByRole('status', { name: 'Location' })).toHaveTextContent('/workflows/new?template=blank');
  });

  it('asks for what the template cannot know, offers only fitting integrations and refuses to save without one', async () => {
    const { user, posts } = open('alert');
    const select = await screen.findByRole('combobox', { name: 'The service for tell' });
    expect(select).toHaveTextContent('Choose a service');
    await user.click(screen.getByRole('button', { name: 'Save and switch on' }));
    expect(await screen.findByText('Choose a service.')).toBeInTheDocument();
    expect(posts()).toHaveLength(0);
    await user.click(select);
    expect(screen.queryByRole('option', { name: /api/ })).toBeNull();
    await user.click(await screen.findByRole('option', { name: 'ops (slack)' }));
    await user.click(screen.getByRole('button', { name: 'Save and switch on' }));
    await waitFor(() => expect(posts()).toHaveLength(1));
    expect((posts()[0]?.body as { definition: WorkflowDefinition }).definition.steps[0]?.with?.integration).toBe('ops');
  });

  it('points to Integrations when no integration fits', async () => {
    open('alert', { 'GET /v1/integrations': () => [] });
    expect(await screen.findByRole('link', { name: 'Add one under Integrations' })).toHaveAttribute('href', expect.stringContaining('integrations'));
  });

  it('asks before the page is left with edits, and not before', async () => {
    const { user } = open('triage');
    await screen.findByRole('heading', { level: 1, name: 'Issue triage (2)' });
    expect(screen.getByRole('status', { name: 'Unsaved guard' })).toHaveTextContent('false');
    const name = await screen.findByRole('textbox', { name: 'Name' });
    await user.type(name, 'x');
    expect(screen.getByRole('status', { name: 'Unsaved guard' })).toHaveTextContent('true');
  });

  it('leaves the template choices and the switched-off notice out while typed YAML holds the edits', async () => {
    const { user } = open('alert', { 'POST /v1/workflows/validate': () => ({ problems: [], warnings: [], yaml: 'name: Chat alert (2)\n' }) });
    expect(await screen.findByRole('combobox', { name: 'The service for tell' })).toBeInTheDocument();
    await user.click(screen.getByRole('tab', { name: 'YAML' }));
    await user.type(await screen.findByRole('textbox', { name: 'Workflow definition (YAML)' }), '# x');
    expect(screen.queryByRole('combobox', { name: 'The service for tell' })).toBeNull();
    expect(screen.getByRole('button', { name: 'Save' })).toBeInTheDocument();
  });

  it('has the same editor as a saved workflow: the views, Validate, and the YAML the server writes', async () => {
    const { user, backend } = open('triage', { 'POST /v1/workflows/validate': () => ({ problems: [], warnings: [], yaml: 'name: Issue triage (2)\n' }) });
    await screen.findByRole('group', { name: 'Repository trigger' });
    expect(within(screen.getByRole('tablist', { name: 'Editor view' })).getAllByRole('tab').map((t) => t.textContent?.trim())).toEqual(['Designer', 'YAML', 'Assistant']);
    for (const name of ['Undo', 'Redo', 'Validate', 'Save switched off', 'Discard changes']) expect(screen.getByRole('button', { name })).toBeInTheDocument();
    await user.click(screen.getByRole('tab', { name: 'YAML' }));
    expect(await screen.findByRole('textbox', { name: 'Workflow definition (YAML)' })).toHaveValue('name: Issue triage (2)\n');
    const asked = backend.calls.filter((c) => c.method === 'POST' && c.path === '/v1/workflows/validate').at(-1);
    expect(asked?.body).toEqual({ definition: { ...triageTemplate().definition, name: 'Issue triage (2)' } });
    expect(screen.getByRole('complementary', { name: 'Check' })).toBeInTheDocument();
    // Looking at the text is not an edit.
    expect(screen.getByRole('button', { name: 'Discard changes' })).toBeDisabled();
    await user.click(screen.getByRole('button', { name: 'Validate' }));
    expect(await within(screen.getByRole('complementary', { name: 'Check' })).findByText(/No problems/)).toBeInTheDocument();
  });

  it('says so for a template the server does not have', async () => {
    open('nope');
    expect(await screen.findByText('Template not found')).toBeInTheDocument();
  });

  it('shows a reader the draft without a way to save it', async () => {
    open('triage', {}, { admin: false });
    expect(await screen.findByText('Only an administrator can create workflows.')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^Save/ })).toBeNull();
  });
});
