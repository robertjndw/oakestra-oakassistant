import { createFakeBackend, json, type FakeRoutes, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Route, Routes } from 'react-router';
import { describe, expect, it } from 'vitest';

import { catalogFixture } from '../../test/designer';
import { pick, stubFlowDom } from '../../test/designer-harness';
import {
  adminMe,
  backfillPlan,
  connection,
  endpoint,
  githubPlatform,
  memberMe,
  repository,
  repositoryLabels,
  run,
  setupFixture,
  templateDefinition,
  workflow,
  workflowOutcomes,
} from '../../test/fixtures';
import type { WorkflowDefinition } from '../api';
import { WorkflowPage } from './WorkflowPage';

stubFlowDom();

const triage = () => workflow({ id: 'w2', name: 'Issue triage', version: 4, definition: templateDefinition('triage') });

const YAML = 'name: Pull request review\ntriggers:\n  - command: review\n';

function renderWorkflow(routes: FakeRoutes = {}, { tab, admin = true, id = 'w2' }: { tab?: string; admin?: boolean; id?: string } = {}) {
  const backend = createFakeBackend({
    'GET /v1/me': () => (admin ? adminMe() : memberMe()),
    'GET /v1/platforms': () => [githubPlatform()],
    'GET /v1/connections': () => [connection()],
    'GET /v1/setup': () => setupFixture({ oakestra: 'done' }),
    'GET /v1/llm-endpoints': () => [endpoint()],
    'GET /v1/repositories': () => [repository(), repository({ id: 'r2', full_name: 'oakestra/docs' })],
    'GET /v1/repositories/r1/labels': repositoryLabels,
    'GET /v1/workflows': () => [triage()],
    'GET /v1/workflows/w2': triage,
    'GET /v1/workflows/w2/export': () => new Response(YAML, { headers: { 'content-type': 'application/yaml' } }),
    'GET /v1/workflows/w2/versions': () => [
      { version: 4, definition: triage().definition, created_by: 'admin', created_at: Date.now() - 3_600_000 },
      { version: 3, definition: triage().definition, created_by: 'alice', created_at: Date.now() - 86_400_000 },
    ],
    'GET /v1/workflow-catalog': catalogFixture,
    'GET /v1/runs': () => [],
    ...routes,
  });
  const host = renderInHost(
    // Catch-all, because starting a run or deleting the workflow navigates away and the test router throws on unknown routes.
    <Routes>
      <Route path="workflows/:workflowId" element={<WorkflowPage />} />
      <Route path="*" element={null} />
    </Routes>,
    {
      backend,
      path: '/addons/test-addon/*',
      route: `/addons/test-addon/workflows/${id}${tab ? `?tab=${tab}` : ''}`,
    },
  );
  const calls = (method: string, path: string) => backend.calls.filter((c) => c.method === method && c.path.split('?')[0] === path);
  return { ...host, backend, calls, user: userEvent.setup() };
}

const section = (name: string) => screen.findByRole('region', { name });
describe('WorkflowPage header', () => {
  it('names the workflow and has the editor first, then Runs and Versions', async () => {
    renderWorkflow();
    expect(await screen.findByRole('heading', { level: 1, name: 'Issue triage' })).toBeInTheDocument();
    const list = screen.getByRole('tablist', { name: 'Workflow sections' });
    expect(within(list).getAllByRole('tab').map((t) => t.textContent)).toEqual(['Workflow', 'Runs', 'Versions']);
    expect(within(list).getByRole('tab', { name: 'Workflow', selected: true })).toBeInTheDocument();
    expect(screen.getByText('Version 4')).toBeInTheDocument();
  });

  it.each(['workflow', 'definition', 'overview'])('opens the editor for ?tab=%s, the old ids included', async (tab) => {
    renderWorkflow({}, { tab });
    expect(await screen.findByRole('tab', { name: 'Workflow', selected: true })).toBeInTheDocument();
    expect(await screen.findByRole('region', { name: 'Workflow designer' })).toBeInTheDocument();
  });

  it('explains a disabled Run now', async () => {
    renderWorkflow({ 'GET /v1/workflows/w2': () => ({ ...triage(), repository_ids: [] }) });
    expect(await screen.findByRole('button', { name: /Run now/ })).toBeDisabled();
    expect(screen.getByText('A run needs a repository. Choose one in the Repository trigger and save.')).toBeInTheDocument();
  });

  it('says whether the workflow changes things or only comments, from its steps', async () => {
    renderWorkflow();
    expect(await screen.findByTestId('workflow-mode')).toHaveTextContent('Writes comments only.');
  });

  it('names what a workflow with steps that change things changes', async () => {
    const own = templateDefinition('triage');
    own.steps.splice(1, 0, { id: 'labels', uses: 'forge.add_labels' });
    renderWorkflow({ 'GET /v1/workflows/w2': () => workflow({ id: 'w2', name: 'Issue triage', definition: own }) });
    expect(await screen.findByTestId('workflow-mode')).toHaveTextContent('Changes the repository: add labels.');
  });

  it('leaves the sentence out when the steps do not say what the workflow does', async () => {
    const agentOnly: WorkflowDefinition = { name: 'Own', triggers: [], steps: [{ id: 'a', uses: 'agent.run' }] };
    renderWorkflow({ 'GET /v1/workflows/w3': () => workflow({ id: 'w3', name: 'Own', definition: agentOnly }) }, { id: 'w3' });
    await screen.findByRole('heading', { level: 1, name: 'Own' });
    expect(screen.queryByTestId('workflow-mode')).toBeNull();
  });

  it('says so when there is no workflow with this id', async () => {
    renderWorkflow({ 'GET /v1/workflows/gone': () => json({ error: { code: 'not_found', message: 'No such workflow.' } }, { status: 404 }) }, { id: 'gone' });
    expect(await screen.findByText('Workflow not found')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Back to workflows' })).toHaveAttribute('href', '/addons/test-addon/workflows');
  });

  it('switches the workflow off from the header and explains what that does', async () => {
    const { user, calls } = renderWorkflow({ 'POST /v1/workflows/w2/disable': () => workflow({ id: 'w2', enabled: false }) });
    const toggle = await screen.findByRole('switch', { name: 'Workflow switched on' });
    expect(toggle).toBeChecked();
    expect(screen.getByText('On')).toBeInTheDocument();
    await user.hover(toggle);
    expect((await screen.findAllByText(/Switching it off only stops new runs/)).length).toBeGreaterThan(0);
    await user.click(toggle);
    await waitFor(() => expect(calls('POST', '/v1/workflows/w2/disable')).toHaveLength(1));
  });

  it('says on the Repository trigger whether the workflow is live', async () => {
    const live = workflow({ id: 'w2', name: 'Issue triage', version: 4 });
    renderWorkflow({ 'GET /v1/workflows/w2': () => live });
    expect(await screen.findByRole('group', { name: 'Repository trigger, active' })).toHaveTextContent('Active');
  });

  it('says on the Repository trigger that the workflow is off, and never active', async () => {
    const off = workflow({ id: 'w2', name: 'Issue triage', version: 4, enabled: false });
    renderWorkflow({ 'GET /v1/workflows/w2': () => off });
    const node = await screen.findByRole('group', { name: 'Repository trigger, off' });
    expect(node).toHaveTextContent('Off');
    expect(node).not.toHaveTextContent('Active');
    expect(screen.getByRole('switch', { name: 'Workflow switched on' })).not.toBeChecked();
  });

  it('lists the chosen repositories in the Repository trigger, linked, and marks a paused one', async () => {
    const own = workflow({
      id: 'w2',
      name: 'Issue triage',
      version: 4,
      definition: { ...templateDefinition('triage'), triggers: [{ repository: { repositories: ['GitHub App:oakestra/oakestra', 'GitHub App:oakestra/docs'], events: [{ event: 'issue.opened' }] } }] },
      repositories: ['GitHub App:oakestra/oakestra', 'GitHub App:oakestra/docs'],
      repository_ids: ['r1', 'r2'],
    });
    renderWorkflow({
      'GET /v1/workflows/w2': () => own,
      'GET /v1/repositories': () => [repository(), repository({ id: 'r2', full_name: 'oakestra/docs', enabled: false })],
    });
    await pick('Repository trigger, active');
    const chosen = await screen.findByRole('list', { name: 'Chosen repositories' });
    expect(within(chosen).getByRole('link', { name: 'oakestra/oakestra' })).toHaveAttribute('href', '/addons/test-addon/integrations/repositories/r1');
    expect(within(chosen).getByRole('link', { name: 'oakestra/docs' })).toHaveAttribute('href', '/addons/test-addon/integrations/repositories/r2');
    expect(within(chosen).getAllByText('Paused')).toHaveLength(1);
  });

  it('says what is missing to switch on a workflow whose Repository trigger names no repository', async () => {
    const definition: WorkflowDefinition = { name: 'Draft', triggers: [{ repository: { repositories: [], events: [{ event: 'issue.opened' }] } }], steps: [{ id: 'a', uses: 'agent.run' }] };
    renderWorkflow({ 'GET /v1/workflows/w5': () => workflow({ id: 'w5', name: 'Draft', enabled: false, definition, repositories: [], repository_ids: [] }) }, { id: 'w5' });
    expect(await screen.findByTestId('workflow-missing')).toHaveTextContent('choose at least one repository');
    expect(screen.getByRole('switch', { name: 'Workflow switched on' })).toBeDisabled();
    const node = await screen.findByRole('group', { name: 'Repository trigger, off' });
    expect(node).toHaveTextContent('Choose a repository');
    expect(node).not.toHaveTextContent('Active');
  });

  it('asks before deleting and says that live runs are cancelled', async () => {
    const { user, calls } = renderWorkflow({ 'DELETE /v1/workflows/w2': () => new Response(null, { status: 204 }) });
    // The designer's own toolbar has a Delete too, so the header's is the one outside it.
    await user.click((await screen.findAllByRole('button', { name: 'Delete' })).find((b) => !b.closest('[role="region"]'))!);
    const dialog = await screen.findByRole('alertdialog');
    expect(within(dialog).getByText(/Runs in progress are cancelled/)).toBeInTheDocument();
    expect(within(dialog).getByText(/only stops new runs/)).toBeInTheDocument();
    expect(calls('DELETE', '/v1/workflows/w2')).toHaveLength(0);
    await user.click(within(dialog).getByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(calls('DELETE', '/v1/workflows/w2')).toHaveLength(1));
  });

  it('shows no write controls to someone who is not an administrator', async () => {
    renderWorkflow({}, { admin: false });
    expect(await screen.findByRole('heading', { level: 1, name: 'Issue triage' })).toBeInTheDocument();
    expect(screen.queryByRole('switch', { name: 'Workflow switched on' })).toBeNull();
    expect(screen.getByText('On')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Delete' })).toBeNull();
    expect(screen.queryByRole('button', { name: /Run now/ })).toBeNull();
  });
});

describe('WorkflowPage definition', () => {
  const editor = async (routes: FakeRoutes = {}) => {
    const host = renderWorkflow(routes, { tab: 'workflow' });
    // The editor opens in the designer; these tests are about the text.
    await host.user.click(await screen.findByRole('tab', { name: 'YAML' }));
    const text = await screen.findByRole<HTMLTextAreaElement>('textbox', { name: 'Workflow definition (YAML)' });
    await waitFor(() => expect(text.value).toBe(YAML));
    return { ...host, text };
  };

  it('loads the export, says comments are not kept, and has nothing to save until it is edited', async () => {
    await editor();
    expect(screen.getByText(/Comments and formatting are not kept/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Save as a new version' })).toBeDisabled();
  });

  it('shows the problems of a validation next to their path, and the warnings without blocking', async () => {
    const { user, text, calls } = await editor({
      'POST /v1/workflows/validate': () => ({ problems: [{ path: 'steps[0].with.max_labels', message: 'must be at least 1' }], warnings: ['The step triage writes labels.'] }),
    });
    await user.type(text, 'x');
    await user.click(screen.getByRole('button', { name: 'Validate' }));
    const problems = await screen.findByRole('list', { name: 'Problems' });
    expect(within(problems).getByText('steps[0].with.max_labels')).toBeInTheDocument();
    expect(within(problems).getByText(/must be at least 1/)).toBeInTheDocument();
    expect(screen.getByRole('list', { name: 'Warnings' })).toHaveTextContent('The step triage writes labels.');
    expect(calls('POST', '/v1/workflows/validate').map((c) => c.body)).toContainEqual({ yaml: `${YAML}x` });
    // A problem does not disable saving: the server decides.
    expect(screen.getByRole('button', { name: 'Save as a new version' })).toBeEnabled();
  });

  it('saves with the version it was loaded at and shows the warnings of the save', async () => {
    const { user, text, calls } = await editor({
      'PUT /v1/workflows/w2': () => json({ ...triage(), version: 5, warnings: ['Check the triggers.'] }),
      'GET /v1/workflows/w2/export': ({ query }) => new Response(query.get('version') === '5' ? `${YAML}# v5\n` : YAML),
    });
    await user.type(text, '# edit');
    await user.click(screen.getByRole('button', { name: 'Save as a new version' }));
    await waitFor(() => expect(calls('PUT', '/v1/workflows/w2')).toHaveLength(1));
    expect(calls('PUT', '/v1/workflows/w2')[0]?.body).toEqual({ yaml: `${YAML}# edit`, base_version: 4 });
    expect(await screen.findByText('Check the triggers.')).toBeInTheDocument();
  });

  it('keeps the text of a refused save and shows the problems the server found', async () => {
    const { user, text } = await editor({
      'PUT /v1/workflows/w2': () =>
        json({ error: { code: 'unprocessable', message: 'invalid workflow', details: { problems: [{ path: 'triggers[0]', message: 'unknown event "pull.opend"' }] } } }, { status: 422 }),
    });
    await user.type(text, 'x');
    await user.click(screen.getByRole('button', { name: 'Save as a new version' }));
    expect(await screen.findByText('triggers[0]')).toBeInTheDocument();
    expect(screen.getByText(/unknown event "pull.opend"/)).toBeInTheDocument();
    expect(text.value).toBe(`${YAML}x`);
  });

  it('holds Save with one notice once a newer version exists under the edits', async () => {
    let current = triage();
    const { user, text, queryClient } = await editor({ 'GET /v1/workflows/w2': () => current });
    await user.type(text, 'mine');
    current = { ...triage(), version: 5 };
    await act(() => queryClient.invalidateQueries());
    expect(await screen.findByText('A newer version exists')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Save as a new version' })).toBeDisabled();
    expect(screen.queryByText('Someone saved a newer version')).toBeNull();
    expect(screen.getAllByRole('button', { name: /discard your changes/ })).toHaveLength(1);
  });

  it('says in the restore question that the unsaved changes of the Workflow tab stay behind', async () => {
    const { user, text } = await editor();
    await user.type(text, 'mine');
    await user.click(screen.getByRole('tab', { name: /^Versions/ }));
    await user.click(await screen.findByRole('button', { name: 'Restore version 3' }));
    expect(await within(await screen.findByRole('alertdialog')).findByText(/unsaved changes in the Workflow tab/)).toBeInTheDocument();
  });

  it('keeps the text on a conflict, says someone saved a newer version and offers to load it', async () => {
    let current = triage();
    const { user, text } = await editor({
      'GET /v1/workflows/w2': () => current,
      'PUT /v1/workflows/w2': () => {
        current = { ...triage(), version: 5 };
        return json({ error: { code: 'conflict', message: 'The workflow is at version 5 now.' } }, { status: 409 });
      },
      'GET /v1/workflows/w2/export': ({ query }) => new Response(query.get('version') === '5' ? 'name: newer\n' : YAML),
    });
    await user.type(text, 'mine');
    await user.click(screen.getByRole('button', { name: 'Save as a new version' }));
    expect(await screen.findByText('Someone saved a newer version')).toBeInTheDocument();
    expect(screen.getByText(/The workflow is at version 5 now\./)).toBeInTheDocument();
    expect(text.value).toBe(`${YAML}mine`);
    await user.click(screen.getByRole('button', { name: /Load the newer version and discard your changes/ }));
    await waitFor(() => expect(screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'Workflow definition (YAML)' }).value).toBe('name: newer\n'));
  });

  it('marks the tab while there is unsaved text, and Discard puts the export back once confirmed', async () => {
    const { user, text } = await editor();
    await user.type(text, 'x');
    expect(screen.getByRole('tab', { name: /^Workflow \(unsaved changes\)/ })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Discard changes' }));
    const confirm = await screen.findByRole('alertdialog', { name: 'Discard your changes?' });
    await user.click(within(confirm).getByRole('button', { name: 'Keep editing' }));
    expect(text.value).toBe(`${YAML}x`);
    await user.click(screen.getByRole('button', { name: 'Discard changes' }));
    await user.click(within(await screen.findByRole('alertdialog', { name: 'Discard your changes?' })).getByRole('button', { name: 'Discard' }));
    expect(text.value).toBe(YAML);
    expect(screen.getByRole('tab', { name: 'Workflow' })).toBeInTheDocument();
  });

  it('shows the text read-only to someone who is not an administrator', async () => {
    const { user } = renderWorkflow({}, { tab: 'workflow', admin: false });
    await user.click(await screen.findByRole('tab', { name: 'YAML' }));
    const text = await screen.findByRole<HTMLTextAreaElement>('textbox', { name: 'Workflow definition (YAML)' });
    expect(text).toHaveAttribute('readonly');
    expect(screen.queryByRole('button', { name: 'Validate' })).toBeNull();
  });
});

describe('WorkflowPage versions', () => {
  it('lists the versions, views one and restores another as a new version', async () => {
    const { user, calls } = renderWorkflow(
      {
        'GET /v1/workflows/w2/export': ({ query }) => new Response(`# version ${query.get('version')}\n`),
        'PUT /v1/workflows/w2': () => json({ ...triage(), version: 5, warnings: [] }),
      },
      { tab: 'versions' },
    );
    const list = await screen.findByRole('list', { name: 'Versions' });
    expect(within(list).getByText('Version 4')).toBeInTheDocument();
    expect(within(list).getByText('current')).toBeInTheDocument();
    // The current version has no Restore.
    expect(within(list).queryByRole('button', { name: 'Restore version 4' })).toBeNull();
    await user.click(within(list).getByRole('button', { name: 'View version 3' }));
    expect(await screen.findByLabelText('Version 3 as YAML')).toHaveTextContent('# version 3');
    await user.keyboard('{Escape}');
    await user.click(within(list).getByRole('button', { name: 'Restore version 3' }));
    expect(await screen.findByText(/saved as version 5/)).toBeInTheDocument();
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Restore' }));
    await waitFor(() => expect(calls('PUT', '/v1/workflows/w2')).toHaveLength(1));
    expect(calls('PUT', '/v1/workflows/w2')[0]?.body).toEqual({ definition: triage().definition, base_version: 4 });
  });

  it('offers no restore to someone who is not an administrator', async () => {
    renderWorkflow({}, { tab: 'versions', admin: false });
    const list = await screen.findByRole('list', { name: 'Versions' });
    expect(within(list).queryByRole('button', { name: /Restore/ })).toBeNull();
    expect(within(list).getByRole('button', { name: 'View version 3' })).toBeInTheDocument();
  });
});

describe('WorkflowPage runs', () => {
  const PLAN = 'GET /v1/workflows/w2/backfill';
  const START = 'POST /v1/workflows/w2/backfill';

  it('lists the runs of the workflow, each linked, with a way to all of them', async () => {
    renderWorkflow(
      { 'GET /v1/runs': () => [run({ workflow_id: 'w2', workflow_name: 'Issue triage', state: 'failed', reason: 'The model did not answer.', item: { kind: 'issue', number: 7, title: 'Crash on start', url: '' } })] },
      { tab: 'runs' },
    );
    const list = await screen.findByRole('list', { name: 'Runs of this workflow' });
    expect(within(list).getByRole('link', { name: '#7 Crash on start' })).toHaveAttribute('href', '/addons/test-addon/runs/run1');
    expect(within(list).getByText('The model did not answer.')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'View all runs' })).toHaveAttribute('href', '/addons/test-addon/runs?workflow=w2');
  });

  it('starts a dry run on an issue number and lands on the run', async () => {
    const { user, calls } = renderWorkflow({
      'POST /v1/workflows/w2/runs': () => new Response(JSON.stringify(run({ id: 'run8', workflow_id: 'w2', dry_run: true, state: 'running' })), { status: 201 }),
    });
    await user.click(await screen.findByRole('button', { name: /Run now/ }));
    const dialog = await screen.findByRole('dialog');
    await user.click(await within(dialog).findByRole('button', { name: 'Run on an issue by its number instead' }));
    // The workflow is fixed on its own page, the repository is the only one it runs on, and issues are the default for triage.
    expect(within(dialog).queryByLabelText('Workflow')).toBeNull();
    expect(within(dialog).queryByLabelText('Repository')).toBeNull();
    expect(within(dialog).queryByText('It is a')).toBeNull();
    expect(within(dialog).getByText('Runs on oakestra/oakestra.')).toBeInTheDocument();
    expect(within(dialog).queryByRole('radio', { name: 'Several open issues' })).toBeNull();
    await user.type(await within(dialog).findByLabelText('Issue number'), '7');
    expect(within(dialog).getByRole('switch', { name: 'Dry run' })).toBeChecked();
    await user.click(within(dialog).getByRole('button', { name: 'Start run' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows/w2/runs')).toHaveLength(1));
    expect(calls('POST', '/v1/workflows/w2/runs')[0]?.body).toEqual({ repository_id: 'r1', kind: 'issue', number: 7, dry_run: true });
  });

  it('stays on the page with unsaved changes when a run is started, and says which version runs', async () => {
    const { user, calls, notify } = renderWorkflow(
      { 'POST /v1/workflows/w2/runs': () => new Response(JSON.stringify(run({ id: 'run8', workflow_id: 'w2', dry_run: true, state: 'running' })), { status: 201 }) },
      { tab: 'workflow' },
    );
    await user.click(await screen.findByRole('tab', { name: 'YAML' }));
    await user.type(await screen.findByRole('textbox', { name: 'Workflow definition (YAML)' }), 'x');
    await user.click(screen.getByRole('button', { name: /Run now/ }));
    const dialog = await screen.findByRole('dialog');
    expect(await within(dialog).findByText('You have unsaved changes. This runs the saved version 4.')).toBeInTheDocument();
    await user.click(await within(dialog).findByRole('button', { name: 'Run on an issue by its number instead' }));
    await user.type(await within(dialog).findByLabelText('Issue number'), '7');
    await user.click(within(dialog).getByRole('button', { name: 'Start run' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows/w2/runs')).toHaveLength(1));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(screen.queryByRole('alertdialog')).toBeNull();
    expect(screen.getByRole('tab', { name: /^Workflow \(unsaved changes\)/ })).toBeInTheDocument();
    expect(notify.calls).toMatchObject([{ level: 'success', message: 'Dry run started', options: { action: { label: 'Open run' } } }]);
  });

  it('names the workflows that start this one before it is deleted', async () => {
    const { user } = renderWorkflow({ 'GET /v1/workflows/w2': () => ({ ...triage(), used_by: [{ id: 'w5', name: 'Release train' }] }) });
    // The canvas has a Delete of its own; the page's comes first.
    await user.click((await screen.findAllByRole('button', { name: 'Delete' }))[0]!);
    expect(await screen.findByRole('alertdialog')).toHaveTextContent('It is started by the workflow Release train. The steps that start it will be skipped.');
  });

  it('refuses an issue number that is no number before calling the backend', async () => {
    const { user, calls } = renderWorkflow();
    await user.click(await screen.findByRole('button', { name: /Run now/ }));
    const dialog = await screen.findByRole('dialog');
    await user.click(await within(dialog).findByRole('button', { name: 'Run on an issue by its number instead' }));
    await user.type(await within(dialog).findByLabelText('Issue number'), 'abc');
    await user.click(within(dialog).getByRole('button', { name: 'Start run' }));
    expect(await within(dialog).findByText(/Enter the issue's number, for example 42/)).toBeInTheDocument();
    expect(calls('POST', '/v1/workflows/w2/runs')).toHaveLength(0);
  });

  it('opens on the open pull requests when the workflow is only about them', async () => {
    const review = () => workflow({ id: 'w2', name: 'Review', version: 4, definition: templateDefinition('review') });
    const { user } = renderWorkflow({ 'GET /v1/workflows': () => [review()], 'GET /v1/workflows/w2': review, [PLAN]: () => backfillPlan({ workflow_id: 'w2', kind: 'pull' }) });
    await user.click(await screen.findByRole('button', { name: /Run now/ }));
    const dialog = await screen.findByRole('dialog');
    expect(await within(dialog).findByRole('list', { name: 'Open pull requests' })).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Run on a pull request by its number instead' }));
    expect(await within(dialog).findByLabelText('Pull request number')).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: 'Back to the open pull requests' })).toBeInTheDocument();
  });

  it('opens on the open issues, runs on the picked ones and then points to the runs', async () => {
    const { user, calls } = renderWorkflow({
      [PLAN]: () => backfillPlan({ workflow_id: 'w2' }),
      'GET /v1/settings': () => ({ max_concurrent_jobs: '4' }),
      [START]: () => json({ started: [run({ id: 'a' }), run({ id: 'b' })], skipped: [{ number: 27, reason: 'A run is going on already.' }] }, { status: 201 }),
    });
    await user.click(await screen.findByRole('button', { name: /Run now/ }));
    const dialog = await screen.findByRole('dialog');
    const list = await within(dialog).findByRole('list', { name: 'Open issues' });
    expect(within(dialog).getByText(/4 open issues/)).toHaveTextContent('4 open issues: 3 not handled, 1 handled.');
    // A handled issue is out of view until "All open" is chosen, and can never be picked.
    expect(within(list).queryByText('Docs for the CLI')).toBeNull();
    expect(within(list).getByText('Last run failed')).toBeInTheDocument();
    await user.click(within(list).getByRole('checkbox', { name: /#12 Crash on start/ }));
    await user.click(within(list).getByRole('checkbox', { name: /#31 Dashboard shows stale nodes/ }));
    expect(within(dialog).getByText(/One run per issue/)).toBeInTheDocument();
    await user.click(within(dialog).getByRole('switch', { name: 'Dry run' }));
    await user.click(within(dialog).getByRole('button', { name: 'Run on 2 issues' }));
    expect(await within(dialog).findByText('2 runs started')).toBeInTheDocument();
    expect(calls('POST', '/v1/workflows/w2/backfill')[0]?.body).toEqual({ repository_id: 'r1', kind: 'issue', numbers: [31, 12], dry_run: false });
    await user.click(within(dialog).getByRole('button', { name: '1 issue skipped' }));
    expect(within(dialog).getByText('A run is going on already.')).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: /View the runs/ })).toBeInTheDocument();
  });

  it('says when GitHub could not be read and tries again', async () => {
    let fail = true;
    const { user } = renderWorkflow({
      [PLAN]: () => (fail ? json({ error: { code: 'bad_gateway', message: 'GitHub did not answer.' } }, { status: 502 }) : backfillPlan({ workflow_id: 'w2' })),
    });
    await user.click(await screen.findByRole('button', { name: /Run now/ }));
    const dialog = await screen.findByRole('dialog');
    expect(await within(dialog).findByText('Could not read the open issues from GitHub')).toBeInTheDocument();
    fail = false;
    await user.click(within(dialog).getByRole('button', { name: 'Try again' }));
    expect(await within(dialog).findByRole('list', { name: 'Open issues' })).toBeInTheDocument();
  });

  it('shows how triage did for the workflow, asking for 30 days first and 90 when switched', async () => {
    const { user, backend } = renderWorkflow(
      { 'GET /v1/workflows/w2/outcomes': ({ query }) => workflowOutcomes({ workflow_id: 'w2', days: Number(query.get('days')) }) },
      { tab: 'runs' },
    );
    const found = await section('How triage did');
    const headlines = await within(found).findByLabelText('Headline numbers');
    expect(headlines.textContent).toContain('Labels kept75%30/40 labels it set');
    expect(headlines.textContent).toContain('Duplicates confirmed2/6');
    await user.click(within(found).getByRole('radio', { name: '90 days' }));
    await waitFor(() =>
      expect(backend.calls.filter((c) => c.path.startsWith('/v1/workflows/w2/outcomes')).map((c) => new URLSearchParams(c.path.split('?')[1]).get('days'))).toEqual(['30', '90']),
    );
  });

  it('says there is no triage step for a workflow without one', async () => {
    renderWorkflow(
      { 'GET /v1/workflows/w2/outcomes': () => workflowOutcomes({ workflow_id: 'w2', windows: [] }) },
      { tab: 'runs' },
    );
    expect(await screen.findByText('No triage step')).toBeInTheDocument();
  });
});
