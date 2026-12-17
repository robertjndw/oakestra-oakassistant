import { createFakeBackend, json, type FakeRoutes, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { PageChromeProvider, TooltipProvider } from '@oakestra/ui';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ComponentProps } from 'react';
import { NavLink } from 'react-router';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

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
import { readSettings } from '../workflows/settings';
import { WorkflowPage } from './WorkflowPage';

// The test host lends no router link to page components (the shell does), so page links get one here.
function RouterLink({ href, ...props }: ComponentProps<'a'> & { href: string; end?: boolean }) {
  return <NavLink to={href} {...props} />;
}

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
    'GET /v1/runs': () => [],
    ...routes,
  });
  const host = renderInHost(
    <TooltipProvider>
      <PageChromeProvider Link={RouterLink}>
        <WorkflowPage />
      </PageChromeProvider>
    </TooltipProvider>,
    {
      addon: { addonId: ADDON_ID },
      backend,
      path: `/addons/${ADDON_ID}/workflows/:workflowId`,
      route: `/addons/${ADDON_ID}/workflows/${id}${tab ? `?tab=${tab}` : ''}`,
    },
  );
  const calls = (method: string, path: string) => backend.calls.filter((c) => c.method === method && c.path.split('?')[0] === path);
  return { ...host, backend, calls, user: userEvent.setup() };
}

const openTab = async (user: ReturnType<typeof userEvent.setup>, label: string) => {
  await user.click(await screen.findByRole('tab', { name: new RegExp(`^${label}`) }));
};
const save = () => screen.getByRole('button', { name: 'Save changes' });
const section = (name: string) => screen.findByRole('region', { name });
describe('WorkflowPage overview', () => {
  it('names the workflow and has Overview, Settings, Definition, Versions and Runs', async () => {
    renderWorkflow();
    expect(await screen.findByRole('heading', { level: 1, name: 'Issue triage' })).toBeInTheDocument();
    const list = screen.getByRole('tablist', { name: 'Workflow sections' });
    expect(within(list).getAllByRole('tab').map((t) => t.textContent)).toEqual(['Overview', 'Settings', 'Definition', 'Versions', 'Runs']);
    expect(screen.getByText('Version 4')).toBeInTheDocument();
  });

  it('says whether the workflow changes things or only comments, for a template, and nothing for a workflow of its own', async () => {
    renderWorkflow();
    expect(await screen.findByTestId('workflow-mode')).toHaveTextContent('Only comments.');
  });

  it('leaves the sentence out when the switches do not say what the workflow does', async () => {
    renderWorkflow({ 'GET /v1/workflows/w3': () => workflow({ id: 'w3', name: 'Own' }) }, { id: 'w3' });
    await screen.findByRole('heading', { level: 1, name: 'Own' });
    expect(screen.queryByTestId('workflow-mode')).toBeNull();
  });

  it('says so when there is no workflow with this id', async () => {
    renderWorkflow({ 'GET /v1/workflows/gone': () => json({ error: { code: 'not_found', message: 'No such workflow.' } }, { status: 404 }) }, { id: 'gone' });
    expect(await screen.findByText('Workflow not found')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Back to workflows' })).toHaveAttribute('href', `/addons/${ADDON_ID}/workflows`);
  });

  it('switches the workflow off and says that this only stops new runs', async () => {
    const { user, calls } = renderWorkflow({ 'POST /v1/workflows/w2/disable': () => workflow({ id: 'w2', enabled: false }) });
    expect(await screen.findByText(/Switching a workflow off only stops new runs/)).toBeInTheDocument();
    await user.click(screen.getByRole('switch'));
    await waitFor(() => expect(calls('POST', '/v1/workflows/w2/disable')).toHaveLength(1));
  });

  it('lists where it listens read-only and points to its Repository trigger', async () => {
    const { user, calls } = renderWorkflow();
    const card = await section('Repositories');
    expect(within(card).getByRole('link', { name: 'oakestra/oakestra' })).toHaveAttribute('href', `/addons/${ADDON_ID}/integrations/repositories/r1`);
    expect(within(card).queryByRole('button', { name: /Attach|Detach/ })).toBeNull();
    await user.click(within(card).getByRole('button', { name: /Open the trigger/ }));
    expect(await screen.findByRole('tab', { name: /^Definition/, selected: true })).toBeInTheDocument();
    expect(calls('POST', '/v1/workflows/w2/repositories/r2')).toHaveLength(0);
  });

  it('says what is missing to switch on a workflow whose Repository trigger names no repository', async () => {
    const definition: WorkflowDefinition = { name: 'Draft', triggers: [{ repository: { repositories: [], events: [{ event: 'issue.opened' }] } }], steps: [{ id: 'a', uses: 'agent' }] };
    renderWorkflow({ 'GET /v1/workflows/w5': () => workflow({ id: 'w5', name: 'Draft', enabled: false, definition, repositories: [], repository_ids: [] }) }, { id: 'w5' });
    expect(await screen.findByTestId('workflow-missing')).toHaveTextContent('choose at least one repository');
    expect(screen.getByRole('switch')).toBeDisabled();
    expect(within(await section('Repositories')).getByText('No repository chosen')).toBeInTheDocument();
  });

  it('asks before deleting and says that live runs are cancelled', async () => {
    const { user, calls } = renderWorkflow({ 'DELETE /v1/workflows/w2': () => new Response(null, { status: 204 }) });
    await user.click(await screen.findByRole('button', { name: /Delete/ }));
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
    expect(screen.queryByRole('switch')).toBeNull();
    expect(screen.queryByRole('button', { name: /Delete/ })).toBeNull();
    expect(screen.queryByRole('button', { name: /Run now/ })).toBeNull();
    expect(screen.getByText('oakestra/oakestra')).toBeInTheDocument();
  });
});

/** Everything but `settings` of a saved definition, to show that nothing else moved. */
const rest = (definition: WorkflowDefinition) => ({ ...definition, settings: undefined });
const settingsOf = (body: unknown) => (body as { definition: { settings: Record<string, unknown> } }).definition.settings;
const valueOf = (settings: Record<string, unknown>, name: string) => (settings[name] as { value: unknown }).value;

describe('WorkflowPage settings', () => {
  const open = async (routes: FakeRoutes = {}) => {
    const host = renderWorkflow({ 'PUT /v1/workflows/w2': () => json({ ...triage(), version: 5, warnings: [] }), ...routes }, { tab: 'settings' });
    return { ...host, found: await screen.findByRole('region', { name: 'Labels' }) };
  };
  const putBody = (calls: (m: string, p: string) => { body?: unknown }[]) => calls('PUT', '/v1/workflows/w2')[0]?.body;

  it('shows the settings of the workflow in the order of its block, in sections by group', async () => {
    renderWorkflow({}, { tab: 'settings' });
    await screen.findByRole('region', { name: 'Labels' });
    const regions = screen.getAllByRole('region').map((r) => r.getAttribute('aria-label') ?? r.querySelector('h2, h3')?.textContent);
    expect(regions).toEqual(['Changes the workflow makes', 'Labels', 'Triage']);
    const labels = screen.getAllByRole('region').flatMap((r) => [...r.querySelectorAll('[data-slot="setting-row"]')].map((row) => row.querySelector('[id$="-label"]')?.textContent));
    expect(labels.slice(0, 3)).toEqual(['Make the changes', 'Assign someone', 'Set the issue type']);
    expect(screen.getByText('Sets the issue type, the labels and the assignee it found. Switched off, it only comments with what it suggests.')).toBeInTheDocument();
    expect(screen.queryByText('Only an administrator can change this workflow.')).toBeNull();
  });

  it('saves the whole definition with the one value that changed, and the version it was read at', async () => {
    const { user, calls } = await open();
    await user.click(screen.getByRole('switch', { name: 'Make the changes' }));
    expect(screen.getByText('1 unsaved change')).toBeInTheDocument();
    await user.click(save());
    await waitFor(() => expect(calls('PUT', '/v1/workflows/w2')).toHaveLength(1));
    const body = putBody(calls) as { base_version: number; definition: WorkflowDefinition };
    expect(body.base_version).toBe(4);
    expect(rest(body.definition)).toEqual(rest(triage().definition));
    const was = triage().definition.settings as Record<string, unknown>;
    expect(Object.keys(body.definition.settings ?? {})).toEqual(Object.keys(was));
    expect(valueOf(settingsOf(body), 'apply_changes')).toBe(true);
    // Every other setting is as it was, in long form.
    expect({ ...settingsOf(body), apply_changes: null }).toEqual({ ...was, apply_changes: null });
  });

  it('sends a number, a choice and a text of the template', async () => {
    const { user, found, calls } = await open();
    const max = within(found).getByLabelText('Most labels per issue');
    await user.clear(max);
    await user.type(max, '5');
    await user.click(screen.getByRole('combobox', { name: 'Triage comment' }));
    await user.click(await screen.findByRole('option', { name: 'Only when needed' }));
    const score = screen.getByLabelText('Minimum confidence');
    await user.clear(score);
    await user.type(score, '0.85');
    const target = screen.getByLabelText('Workflow for bugs');
    await user.clear(target);
    await user.type(target, 'Bug hunt');
    await user.click(save());
    await waitFor(() => expect(calls('PUT', '/v1/workflows/w2')).toHaveLength(1));
    const settings = settingsOf(putBody(calls));
    expect([valueOf(settings, 'max_labels'), valueOf(settings, 'comment'), valueOf(settings, 'min_confidence'), valueOf(settings, 'enrichment_workflow')]).toEqual([5, 'when_needed', 0.85, 'Bug hunt']);
  });

  it('refuses a number outside its bounds before it is sent', async () => {
    const { user, found, calls } = await open();
    const max = within(found).getByLabelText('Most labels per issue');
    await user.clear(max);
    await user.type(max, '11');
    await user.click(save());
    expect(await screen.findByText('At most 10.')).toBeInTheDocument();
    expect(calls('PUT', '/v1/workflows/w2')).toHaveLength(0);
  });

  it('shows a problem of a setting at its field and keeps the rest of the form', async () => {
    const { user, found, calls } = await open({
      'PUT /v1/workflows/w2': () =>
        json({ error: { code: 'unprocessable', message: 'The definition has problems.', details: { problems: [{ path: 'settings.max_labels.value', message: 'This must lie between 0 and 10.' }] } } }, { status: 422 }),
    });
    const max = within(found).getByLabelText('Most labels per issue');
    await user.clear(max);
    await user.type(max, '4');
    await user.click(save());
    expect(await screen.findByText('This must lie between 0 and 10.')).toBeInTheDocument();
    expect(within(found).getByLabelText('Most labels per issue')).toHaveAttribute('aria-invalid', 'true');
    expect(within(found).getByLabelText('Most labels per issue')).toHaveValue(4);
    expect(screen.queryByText('Could not save the workflow')).toBeNull();
    expect(calls('PUT', '/v1/workflows/w2')).toHaveLength(1);
  });

  it('shows a problem elsewhere in the definition above the form, as before', async () => {
    const { user, found } = await open({
      'PUT /v1/workflows/w2': () =>
        json({ error: { code: 'unprocessable', message: 'steps[0].with.max_labels: must be at least 1', details: { problems: [{ path: 'steps[0].with.max_labels', message: 'must be at least 1' }] } } }, { status: 422 }),
    });
    const max = within(found).getByLabelText('Most labels per issue');
    await user.clear(max);
    await user.type(max, '5');
    await user.click(save());
    expect(await screen.findByText('Could not save the workflow')).toBeInTheDocument();
    expect(screen.getByText(/must be at least 1/)).toBeInTheDocument();
  });

  it('shows the settings as text to someone who is not an administrator', async () => {
    renderWorkflow({}, { tab: 'settings', admin: false });
    expect(await screen.findByText('Only an administrator can change this workflow.')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Save changes' })).toBeNull();
  });

  it('offers the newer version when someone saved while settings were being edited, and does not drop the edits', async () => {
    let current = triage();
    const { user, found } = await open({
      'GET /v1/workflows/w2': () => current,
      // Another administrator's save arrives with the refetch the page itself causes next.
      'POST /v1/workflows/w2/disable': () => {
        current = { ...triage(), version: 5, enabled: false };
        return current;
      },
    });
    const max = within(found).getByLabelText('Most labels per issue');
    await user.clear(max);
    await user.type(max, '5');
    await openTab(user, 'Overview');
    await user.click(await screen.findByRole('switch'));
    expect(await screen.findByText('Version 5')).toBeInTheDocument();
    await openTab(user, 'Settings');
    expect(await screen.findByText('A newer version exists')).toBeInTheDocument();
    expect(within(found).getByLabelText('Most labels per issue')).toHaveValue(5);
    await user.click(screen.getByRole('button', { name: /Load version 5 and drop my changes/ }));
    await waitFor(() => expect(screen.queryByText('A newer version exists')).toBeNull());
  });

  it('refuses a stale save: the version in the request is the one the form was read at', async () => {
    const { user, found, calls } = await open({ 'PUT /v1/workflows/w2': () => json({ error: { code: 'conflict', message: 'Version 5 was saved meanwhile.' } }, { status: 409 }) });
    await user.clear(within(found).getByLabelText('Most labels per issue'));
    await user.type(within(found).getByLabelText('Most labels per issue'), '2');
    await user.click(save());
    expect(await screen.findByText(/Version 5 was saved meanwhile/)).toBeInTheDocument();
    expect((putBody(calls) as { base_version: number }).base_version).toBe(4);
  });
});

describe('WorkflowPage settings of the built-in templates', () => {
  const templates = [
    ['review', 'Pull request review', ['Review', 'Templates']],
    ['triage', 'Issue triage', ['Changes the workflow makes', 'Labels', 'Triage']],
    ['enrichment', 'Bug enrichment', ['Changes the workflow makes', 'Labels']],
    ['fix-issue', 'Fix issue', ['Approval', 'Pull request', 'Limits', 'Instructions']],
  ] as const;

  it.each(templates)('shows every setting of %s with its label, in sections by group, and saves nothing unchanged', async (id, name, groups) => {
    const w = () => workflow({ id: 'w7', name, version: 2, definition: templateDefinition(id) });
    const { calls } = renderWorkflow({ 'GET /v1/workflows/w7': w, 'GET /v1/workflows': () => [w()] }, { id: 'w7', tab: 'settings' });
    await screen.findByRole('region', { name: groups[0] });
    for (const g of groups) expect(screen.getByRole('region', { name: g })).toBeInTheDocument();
    const settings = readSettings(templateDefinition(id));
    for (const s of settings) expect(screen.getAllByText(s.label).length, s.name).toBeGreaterThan(0);
    // Nothing was edited, so there is nothing to save.
    expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled();
    expect(calls('PUT', '/v1/workflows/w7')).toHaveLength(0);
  });

  it('saves the switch that gives the review its rights and the choice that gives the fix its', async () => {
    const review = () => workflow({ id: 'w5', name: 'Pull request review', version: 2, definition: templateDefinition('review') });
    const fix = () => workflow({ id: 'w6', name: 'Fix issue', version: 2, definition: templateDefinition('fix-issue') });
    const a = renderWorkflow({ 'GET /v1/workflows/w5': review, 'PUT /v1/workflows/w5': () => json({ ...review(), version: 3, warnings: [] }) }, { id: 'w5', tab: 'settings' });
    await screen.findByRole('region', { name: 'Review' });
    await a.user.click(screen.getByRole('switch', { name: 'Allow "Request changes"' }));
    await a.user.type(screen.getByLabelText('Review instructions'), 'Answer in German');
    await a.user.click(save());
    await waitFor(() => expect(a.calls('PUT', '/v1/workflows/w5')).toHaveLength(1));
    const reviewed = settingsOf(a.calls('PUT', '/v1/workflows/w5')[0]?.body);
    expect([valueOf(reviewed, 'request_changes'), valueOf(reviewed, 'instructions')]).toEqual([true, 'Answer in German']);
    a.unmount();

    const b = renderWorkflow({ 'GET /v1/workflows/w6': fix, 'PUT /v1/workflows/w6': () => json({ ...fix(), version: 3, warnings: [] }) }, { id: 'w6', tab: 'settings' });
    await screen.findByRole('region', { name: 'Approval' });
    await b.user.click(screen.getByRole('combobox', { name: 'After the plan' }));
    await b.user.click(await screen.findByRole('option', { name: 'Ask for approval' }));
    await b.user.type(screen.getByRole('textbox', { name: 'Who can approve' }), '@alice{Enter}bob');
    const paths = screen.getByRole('textbox', { name: 'Paths it never writes' });
    expect(paths).toHaveValue('.github/');
    await b.user.type(paths, '{Enter}docs/');
    await b.user.click(save());
    await waitFor(() => expect(b.calls('PUT', '/v1/workflows/w6')).toHaveLength(1));
    const fixed = settingsOf(b.calls('PUT', '/v1/workflows/w6')[0]?.body);
    expect([valueOf(fixed, 'after_plan'), valueOf(fixed, 'approvers'), valueOf(fixed, 'protected_paths')]).toEqual(['ask', ['alice', 'bob'], ['.github/', 'docs/']]);
  });
});

describe('WorkflowPage settings of a workflow somebody wrote', () => {
  const written = (): WorkflowDefinition => ({
    name: 'Docs follow-up',
    repositories: ['GitHub App:oakestra/oakestra'],
    triggers: [{ repository: { repositories: [], events: [{ command: 'docs', on: 'issue' }] } }],
    settings: {
      note_prefix: 'docs: ',
      retries: 2,
      loud: false,
      skip_paths: ['vendor/'],
      tone: { value: 'Friendly.\nShort.', type: 'longtext', label: 'Tone of the note', help: 'Written into the prompt.', group: 'Wording', max_length: 200 },
      reviewers: { value: ['alice'], type: 'logins', group: 'Wording' },
      extra_labels: { value: ['docs'], type: 'labels', max_items: 3, group: 'Wording' },
      level: { value: 'low', type: 'choice', options: [{ value: 'low', label: 'Low' }, { value: 'high', label: 'High' }], group: 'Wording' },
      ratio: { value: 0.5, type: 'number', min: 0, max: 1, group: 'Numbers' },
      count: { value: 3, type: 'integer', min: 1, max: 9, group: 'Numbers' },
      title: { value: 'Docs', type: 'text', group: 'Numbers' },
      fix_label: { value: 'docs', type: 'label', group: 'Numbers' },
      snippets: { value: { greeting: 'Hello' }, type: 'map', label: 'Snippets', group: 'Numbers', max_length: 50 },
      timeout: { value: 5, type: 'duration', label: 'Timeout', group: 'Numbers' },
    },
    steps: [{ id: 'write', uses: 'agent', with: { prompt: '{{ settings.note_prefix }}' } }],
  });
  const mine = () => workflow({ id: 'w8', name: 'Docs follow-up', version: 1, definition: written() });
  const render = (routes: FakeRoutes = {}, options: { admin?: boolean } = {}) =>
    renderWorkflow({ 'GET /v1/workflows/w8': mine, 'PUT /v1/workflows/w8': () => json({ ...mine(), version: 2, warnings: [] }), ...routes }, { id: 'w8', tab: 'settings', ...options });

  it('renders every type, the ungrouped settings first, with words made of a name that has no label', async () => {
    render();
    await screen.findByRole('region', { name: 'Settings' });
    expect(screen.getAllByRole('region').map((r) => r.getAttribute('aria-label') ?? r.querySelector('h2, h3')?.textContent)).toEqual(['Settings', 'Wording', 'Numbers']);
    expect(screen.getByLabelText('Note prefix')).toHaveValue('docs: ');
    expect(screen.getByLabelText('Retries')).toHaveValue(2);
    expect(screen.getByRole('switch', { name: 'Loud' })).not.toBeChecked();
    expect(screen.getByRole('textbox', { name: 'Skip paths' })).toHaveValue('vendor/');
    expect(screen.getByRole('textbox', { name: 'Tone of the note' })).toHaveValue('Friendly.\nShort.');
    expect(screen.getByText('Written into the prompt.')).toBeInTheDocument();
    expect(screen.getByRole('textbox', { name: 'Reviewers' })).toHaveValue('alice');
    expect(within(screen.getByRole('group', { name: 'Extra labels' })).getByText('docs')).toBeInTheDocument();
    expect(screen.getByRole('combobox', { name: 'Level' })).toHaveTextContent('Low');
    expect(screen.getByLabelText('Ratio')).toHaveValue(0.5);
    expect(screen.getByLabelText('Count')).toHaveValue(3);
    expect(screen.getByLabelText('Title')).toHaveValue('Docs');
    expect(screen.getByLabelText('Name of row 1')).toHaveValue('greeting');
    expect(screen.getByLabelText('Text of row 1')).toHaveValue('Hello');
  });

  it('says a type it does not know cannot be edited here and points to the Definition tab, and leaves it as it is', async () => {
    const { user, calls } = render();
    await screen.findByRole('region', { name: 'Numbers' });
    expect(screen.getByText('Timeout')).toBeInTheDocument();
    expect(screen.getByText(/It cannot be edited here\. Change it in the Definition tab\./)).toBeInTheDocument();
    await user.click(screen.getByRole('switch', { name: 'Loud' }));
    await user.click(save());
    await waitFor(() => expect(calls('PUT', '/v1/workflows/w8')).toHaveLength(1));
    expect(settingsOf(calls('PUT', '/v1/workflows/w8')[0]?.body).timeout).toEqual({ value: 5, type: 'duration', label: 'Timeout', group: 'Numbers' });
  });

  it('keeps the short form short and the long form long, changes only the values and never the order', async () => {
    const { user, calls } = render();
    await screen.findByRole('region', { name: 'Wording' });
    const prefix = screen.getByLabelText('Note prefix');
    await user.clear(prefix);
    await user.type(prefix, 'doc: ');
    await user.clear(screen.getByLabelText('Retries'));
    await user.type(screen.getByLabelText('Retries'), '4');
    await user.click(screen.getByRole('switch', { name: 'Loud' }));
    await user.type(screen.getByRole('textbox', { name: 'Skip paths' }), '{Enter}build/');
    await user.type(screen.getByRole('textbox', { name: 'Reviewers' }), '{Enter}@bob');
    await user.click(screen.getByRole('combobox', { name: 'Level' }));
    await user.click(await screen.findByRole('option', { name: 'High' }));
    await user.clear(screen.getByLabelText('Count'));
    await user.type(screen.getByLabelText('Count'), '6');
    await user.click(screen.getByRole('button', { name: 'Add row' }));
    await user.type(screen.getByLabelText('Name of row 2'), 'bye');
    await user.type(screen.getByLabelText('Text of row 2'), 'Bye');
    await user.click(save());
    await waitFor(() => expect(calls('PUT', '/v1/workflows/w8')).toHaveLength(1));
    const body = calls('PUT', '/v1/workflows/w8')[0]?.body as { base_version: number; definition: WorkflowDefinition };
    expect(body.base_version).toBe(1);
    const expected = written();
    const settings = expected.settings as Record<string, unknown>;
    settings.note_prefix = 'doc: ';
    settings.retries = 4;
    settings.loud = true;
    settings.skip_paths = ['vendor/', 'build/'];
    const long = (name: string) => settings[name] as { value: unknown };
    long('reviewers').value = ['alice', 'bob'];
    long('level').value = 'high';
    long('count').value = 6;
    long('snippets').value = { greeting: 'Hello', bye: 'Bye' };
    expect(body.definition).toEqual(expected);
    expect(JSON.stringify(body.definition.settings)).toBe(JSON.stringify(expected.settings));
    expect(Object.keys(body.definition.settings ?? {})).toEqual(Object.keys(written().settings as object));
  });

  it('holds a number to the bounds of its setting and stops the text at its limit', async () => {
    const { user, calls } = render();
    await screen.findByRole('region', { name: 'Wording' });
    expect(screen.getByRole('textbox', { name: 'Tone of the note' })).toHaveAttribute('maxlength', '200');
    await user.clear(screen.getByLabelText('Count'));
    await user.type(screen.getByLabelText('Count'), '10');
    await user.click(save());
    expect(await screen.findByText('At most 9.')).toBeInTheDocument();
    expect(calls('PUT', '/v1/workflows/w8')).toHaveLength(0);
  });

  it('shows the values as text to someone who is not an administrator', async () => {
    render({}, { admin: false });
    expect(await screen.findByText('Only an administrator can change this workflow.')).toBeInTheDocument();
    expect(screen.queryByRole('switch', { name: 'Loud' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Save changes' })).toBeNull();
  });

  it('says what a workflow without settings can do', async () => {
    renderWorkflow(
      { 'GET /v1/workflows/w3': () => workflow({ id: 'w3', name: 'Custom', definition: { name: 'Custom', triggers: [{ repository: { repositories: [], events: [{ command: 'run', on: 'issue' }] } }], steps: [{ id: 'write', uses: 'agent' }] } }) },
      { id: 'w3', tab: 'settings' },
    );
    expect(await screen.findByText('This workflow has no settings')).toBeInTheDocument();
    expect(screen.getByText(/Declare options in a/)).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Save changes' })).toBeNull();
  });
});

describe('WorkflowPage settings of the triage template with labels', () => {
  const open = async (routes: FakeRoutes = {}) => {
    const host = renderWorkflow({ 'PUT /v1/workflows/w2': () => json({ ...triage(), version: 5, warnings: [] }), ...routes }, { tab: 'settings' });
    return { ...host, found: await screen.findByRole('region', { name: 'Labels' }) };
  };
  const sent = (calls: (m: string, p: string) => { body?: unknown }[]) => settingsOf(calls('PUT', '/v1/workflows/w2')[0]?.body);

  it('picks the labels of the instructions and of the needs-info setting from the repository', async () => {
    const { user, found, calls } = await open();
    // A new row opens its list right away.
    await user.click(within(found).getByRole('button', { name: 'Add label' }));
    await user.click(await screen.findByRole('option', { name: /^docs/ }));
    expect(within(found).getByRole('button', { name: /^Label 1:\s*docs$/ })).toBeInTheDocument();
    await user.type(within(found).getByLabelText('Instruction for label 1'), 'Only for README changes');
    await user.click(within(found).getByRole('button', { name: 'Add label' }));
    // A label that already has a row is not offered again.
    expect(await screen.findByRole('option', { name: /^perf/ })).toBeInTheDocument();
    expect(screen.queryByRole('option', { name: /^docs/ })).toBeNull();
    await user.click(screen.getByRole('option', { name: /^perf/ }));
    await user.click(within(found).getByRole('button', { name: 'Remove label 2' }));
    expect(within(found).queryByRole('button', { name: /^Label 2:/ })).toBeNull();
    await user.click(screen.getByLabelText('Label for bugs that lack information'));
    await user.click(await screen.findByRole('option', { name: /^needs-info/ }));
    await user.click(save());
    await waitFor(() => expect(calls('PUT', '/v1/workflows/w2')).toHaveLength(1));
    const settings = sent(calls);
    expect(valueOf(settings, 'label_instructions')).toEqual({ docs: 'Only for README changes' });
    expect(valueOf(settings, 'needs_info_label')).toBe('needs-info');
  });

  it('keeps the allow list and the deny list apart', async () => {
    const { user, found, calls } = await open();
    const allow = within(found).getByRole('group', { name: 'Labels to choose from' });
    const deny = within(found).getByRole('group', { name: 'Labels never chosen' });
    await user.click(within(allow).getByRole('button', { name: 'Choose labels' }));
    await user.click(await screen.findByRole('option', { name: /^bug/ }));
    await user.click(screen.getByRole('option', { name: /^wontfix/ }));
    await user.keyboard('{Escape}');
    // The pill carries the colour the label has on GitHub.
    // eslint-disable-next-line oakestra/no-inline-color
    expect(within(allow).getByText('bug').closest('[data-slot="label-chip"]')).toHaveStyle({ backgroundColor: '#d73a4a' });
    await user.click(within(allow).getByRole('button', { name: 'Remove wontfix' }));
    await user.click(within(deny).getByRole('button', { name: 'Choose labels' }));
    await user.click(await screen.findByRole('option', { name: /^perf/ }));
    await user.keyboard('{Escape}');
    await user.click(save());
    await waitFor(() => expect(calls('PUT', '/v1/workflows/w2')).toHaveLength(1));
    const settings = sent(calls);
    expect([valueOf(settings, 'label_allowlist'), valueOf(settings, 'label_denylist')]).toEqual([['bug'], ['perf']]);
  });

  it('takes a typed label name while GitHub cannot be asked', async () => {
    const { user, calls } = await open({
      'GET /v1/repositories/r1/labels': () => json({ error: { code: 'unavailable', message: 'The forge could not be reached.' } }, { status: 502 }),
    });
    await user.click(screen.getByLabelText('Label for bugs that lack information'));
    expect(await screen.findByText('The labels could not be loaded')).toBeInTheDocument();
    await user.type(screen.getByRole('combobox', { name: 'Filter labels' }), 'needs-info');
    await user.click(screen.getByRole('option', { name: 'Use "needs-info"' }));
    await user.click(save());
    await waitFor(() => expect(calls('PUT', '/v1/workflows/w2')).toHaveLength(1));
    expect(valueOf(sent(calls), 'needs_info_label')).toBe('needs-info');
  });

  it('stops adding label rows at the limit', async () => {
    const many = Object.fromEntries(Array.from({ length: 100 }, (_, i) => [`l${i}`, 'x']));
    const def = templateDefinition('triage');
    (def.settings as Record<string, { value: unknown }>).label_instructions!.value = many;
    const { found } = await open({ 'GET /v1/workflows/w2': () => workflow({ id: 'w2', name: 'Issue triage', version: 4, definition: def }) });
    expect(within(found).getByRole('button', { name: /^Label 1:\s*l0$/ })).toBeInTheDocument();
    expect(within(found).getByRole('button', { name: 'Add label' })).toBeDisabled();
  });

  it('marks a stored label the repository no longer has', async () => {
    const def = templateDefinition('triage');
    (def.settings as Record<string, { value: unknown }>).label_allowlist!.value = ['Bug', 'gone'];
    const { found } = await open({ 'GET /v1/workflows/w2': () => workflow({ id: 'w2', name: 'Issue triage', version: 4, definition: def }) });
    expect(await within(found).findByText('bug')).toBeInTheDocument();
    expect(await within(found).findByText('One of these is not a label of this repository any more and has no effect.')).toBeInTheDocument();
    expect(within(found).getByTitle('gone: not a label of this repository')).toBeInTheDocument();
  });
});

describe('WorkflowPage definition', () => {
  const editor = async (routes: FakeRoutes = {}) => {
    const host = renderWorkflow(routes, { tab: 'definition' });
    // The Definition tab opens in the designer; these tests are about the text.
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
    expect(calls('POST', '/v1/workflows/validate')[0]?.body).toEqual({ yaml: `${YAML}x` });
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
    await user.click(screen.getByRole('button', { name: /Load the newer version and drop my text/ }));
    await waitFor(() => expect(screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'Workflow definition (YAML)' }).value).toBe('name: newer\n'));
  });

  it('marks the tab while there is unsaved text, and Discard puts the export back', async () => {
    const { user, text } = await editor();
    await user.type(text, 'x');
    expect(screen.getByRole('tab', { name: /^Definition \(unsaved changes\)/ })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Discard my changes' }));
    expect(text.value).toBe(YAML);
    expect(screen.getByRole('tab', { name: 'Definition' })).toBeInTheDocument();
  });

  it('shows the text read-only to someone who is not an administrator', async () => {
    const { user } = renderWorkflow({}, { tab: 'definition', admin: false });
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
    expect(within(list).getByRole('link', { name: '#7 Crash on start' })).toHaveAttribute('href', `/addons/${ADDON_ID}/runs/run1`);
    expect(within(list).getByText('The model did not answer.')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'View all runs' })).toHaveAttribute('href', `/addons/${ADDON_ID}/runs?workflow=w2`);
  });

  it('starts a dry run on an issue number and lands on the run', async () => {
    const { user, calls } = renderWorkflow({
      'POST /v1/workflows/w2/runs': () => new Response(JSON.stringify(run({ id: 'run8', workflow_id: 'w2', dry_run: true, state: 'running' })), { status: 201 }),
    });
    await user.click(await screen.findByRole('button', { name: /Run now/ }));
    const dialog = await screen.findByRole('dialog');
    // The workflow is fixed on its own page, the repository is the only one it runs on, and issues are the default for triage.
    expect(within(dialog).queryByLabelText('Workflow')).toBeNull();
    await user.type(await within(dialog).findByLabelText('Number'), '7');
    expect(within(dialog).getByRole('switch', { name: 'Dry run' })).toBeChecked();
    await user.click(within(dialog).getByRole('button', { name: 'Start run' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows/w2/runs')).toHaveLength(1));
    expect(calls('POST', '/v1/workflows/w2/runs')[0]?.body).toEqual({ repository_id: 'r1', kind: 'issue', number: 7, dry_run: true });
  });

  it('refuses an issue number that is no number before calling the backend', async () => {
    const { user, calls } = renderWorkflow();
    await user.click(await screen.findByRole('button', { name: /Run now/ }));
    const dialog = await screen.findByRole('dialog');
    await user.type(await within(dialog).findByLabelText('Number'), 'abc');
    await user.click(within(dialog).getByRole('button', { name: 'Start run' }));
    expect(await within(dialog).findByText(/Enter the number of the issue or pull request/)).toBeInTheDocument();
    expect(calls('POST', '/v1/workflows/w2/runs')).toHaveLength(0);
  });

  it('runs on several open issues and then points to the runs', async () => {
    const { user, calls } = renderWorkflow({
      [PLAN]: () => backfillPlan({ workflow_id: 'w2' }),
      'GET /v1/settings': () => ({ max_concurrent_jobs: '4' }),
      [START]: () => json({ started: [run({ id: 'a' }), run({ id: 'b' })], skipped: [{ number: 27, reason: 'A run is going on already.' }] }, { status: 201 }),
    });
    await user.click(await screen.findByRole('button', { name: /Run now/ }));
    const dialog = await screen.findByRole('dialog');
    await user.click(within(dialog).getByRole('radio', { name: 'Several open issues' }));
    const list = await within(dialog).findByRole('list', { name: 'Open issues' });
    expect(within(dialog).getByText(/4 open issues/)).toHaveTextContent('4 open issues: 3 not handled, 1 handled.');
    // A handled issue is out of view until "All open" is chosen, and can never be picked.
    expect(within(list).queryByText('Docs for the CLI')).toBeNull();
    expect(within(list).getByText('Last run failed')).toBeInTheDocument();
    await user.click(within(list).getByRole('checkbox', { name: /#12 Crash on start/ }));
    await user.click(within(list).getByRole('checkbox', { name: /#31 Dashboard shows stale nodes/ }));
    expect(within(dialog).getByText(/One run per issue/)).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Run on 2 issues' }));
    expect(await within(dialog).findByText('2 runs started')).toBeInTheDocument();
    expect(calls('POST', '/v1/workflows/w2/backfill')[0]?.body).toEqual({ repository_id: 'r1', numbers: [31, 12], dry_run: false });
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
    await user.click(within(dialog).getByRole('radio', { name: 'Several open issues' }));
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
