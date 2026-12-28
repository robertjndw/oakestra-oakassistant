import { createFakeBackend, deferred, json, type FakeRoutes, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { PageChromeProvider, TooltipProvider } from '@oakestra/ui';
import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ComponentProps } from 'react';
import { NavLink } from 'react-router';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

import { catalogFixture } from '../../test/designer';
import { pick, stubFlowDom } from '../../test/designer-harness';
import { adminMe, connection, githubPlatform, memberMe, repository, setupFixture, templateDefinition, workflow } from '../../test/fixtures';
import type { WorkflowDefinition } from '../api';
import { WorkflowPage } from './WorkflowPage';

stubFlowDom();

function RouterLink({ href, ...props }: ComponentProps<'a'> & { href: string; end?: boolean }) {
  return <NavLink to={href} {...props} />;
}

const YAML = 'name: Review\ntriggers:\n  - command: review\n';
const base = (): WorkflowDefinition => ({
  name: 'Review',
  triggers: [{ repository: { repositories: [], events: [{ command: 'review', on: 'pull' }] } }],
  steps: [
    { id: 'look', uses: 'agent.run', with: { prompt: 'Look' } },
    { id: 'tell', uses: 'notify.send', with: { text: 'Hi' } },
  ],
});
const current = () => workflow({ id: 'w2', name: 'Review', version: 4, definition: base() });

function open(routes: FakeRoutes = {}, { admin = true }: { admin?: boolean } = {}) {
  const backend = createFakeBackend({
    'GET /v1/me': () => (admin ? adminMe() : memberMe()),
    'GET /v1/platforms': () => [githubPlatform()],
    'GET /v1/connections': () => [connection()],
    'GET /v1/setup': () => setupFixture({ oakestra: 'done' }),
    'GET /v1/repositories': () => [repository()],
    'GET /v1/workflow-catalog': () => catalogFixture(),
    'GET /v1/workflows': () => [current()],
    'GET /v1/workflows/w2': current,
    'GET /v1/workflows/w2/export': () => new Response(YAML),
    'GET /v1/runs': () => [],
    ...routes,
  });
  const host = renderInHost(
    <TooltipProvider>
      <PageChromeProvider Link={RouterLink}>
        <WorkflowPage />
      </PageChromeProvider>
    </TooltipProvider>,
    { addon: { addonId: ADDON_ID }, backend, path: `/addons/${ADDON_ID}/workflows/:workflowId`, route: `/addons/${ADDON_ID}/workflows/w2?tab=workflow` },
  );
  const calls = (method: string, path: string) => backend.calls.filter((c) => c.method === method && c.path.split('?')[0] === path);
  return { ...host, backend, calls, user: userEvent.setup() };
}

const designerTab = () => screen.findByRole('tab', { name: 'Designer' });
const yamlTab = () => screen.findByRole('tab', { name: 'YAML' });
const rename = async (user: ReturnType<typeof userEvent.setup>, text: string) => {
  const name = await screen.findByRole('textbox', { name: 'Name' });
  await user.clear(name);
  await user.type(name, text);
};
const saveButton = () => screen.getByRole('button', { name: 'Save as a new version' });

describe('the Workflow tab', () => {
  it('opens in the designer, and switching views with nothing edited changes nothing', async () => {
    const { user, calls } = open();
    expect(await screen.findByRole('group', { name: 'Agent look, runs in its own container' })).toBeInTheDocument();
    expect(await designerTab()).toHaveAttribute('aria-selected', 'true');
    await user.click(await yamlTab());
    expect(await screen.findByRole('textbox', { name: 'Workflow definition (YAML)' })).toHaveValue(YAML);
    await user.click(await designerTab());
    expect(await screen.findByRole('group', { name: 'Agent look, runs in its own container' })).toBeInTheDocument();
    expect(saveButton()).toBeDisabled();
    expect(screen.getByRole('tab', { name: 'Workflow' })).toBeInTheDocument();
    // Only the check of the saved version, which asks for its warnings, may have run by now; switching converts nothing.
    expect(calls('POST', '/v1/workflows/validate').filter((c) => JSON.stringify(c.body) !== JSON.stringify({ definition: base() }))).toHaveLength(0);
  });

  it('saves what the designer holds as a definition, on top of the version it was loaded at', async () => {
    const { user, calls } = open({ 'PUT /v1/workflows/w2': () => json({ ...current(), version: 5, warnings: [] }), 'POST /v1/workflows/validate': () => ({ problems: [], warnings: [] }) });
    await rename(user, 'Renamed');
    expect(screen.getByRole('tab', { name: /^Workflow \(unsaved changes\)/ })).toBeInTheDocument();
    await user.click(saveButton());
    await waitFor(() => expect(calls('PUT', '/v1/workflows/w2')).toHaveLength(1));
    expect(calls('PUT', '/v1/workflows/w2')[0]?.body).toEqual({ definition: { ...base(), name: 'Renamed' }, base_version: 4 });
  });

  it('shows the designer draft as YAML when switching, and saves it as the definition while the text is not edited', async () => {
    const { user, calls } = open({
      'POST /v1/workflows/validate': () => ({ problems: [], warnings: [], definition: { ...base(), name: 'Renamed' }, yaml: 'name: Renamed\n' }),
      'PUT /v1/workflows/w2': () => json({ ...current(), version: 5, warnings: [] }),
    });
    await rename(user, 'Renamed');
    await user.click(await yamlTab());
    const text = await screen.findByRole('textbox', { name: 'Workflow definition (YAML)' });
    expect(text).toHaveValue('name: Renamed\n');
    expect(calls('POST', '/v1/workflows/validate').at(-1)?.body).toEqual({ definition: { ...base(), name: 'Renamed' } });
    expect(screen.getByRole('tab', { name: /^Workflow \(unsaved changes\)/ })).toBeInTheDocument();
    await user.click(saveButton());
    await waitFor(() => expect(calls('PUT', '/v1/workflows/w2')).toHaveLength(1));
    expect(calls('PUT', '/v1/workflows/w2')[0]?.body).toEqual({ definition: { ...base(), name: 'Renamed' }, base_version: 4 });
  });

  it('comes back from a look at the YAML with the draft and its undo history, without asking the server again', async () => {
    const { user, calls } = open({ 'POST /v1/workflows/validate': () => ({ problems: [], warnings: [], definition: { ...base(), name: 'Renamed' }, yaml: 'name: Renamed\n' }) });
    await rename(user, 'Renamed');
    await user.click(await yamlTab());
    await screen.findByRole('textbox', { name: 'Workflow definition (YAML)' });
    const asked = calls('POST', '/v1/workflows/validate').filter((c) => (c.body as { yaml?: string }).yaml !== undefined).length;
    await user.click(await designerTab());
    expect(await screen.findByRole('textbox', { name: 'Name' })).toHaveValue('Renamed');
    expect(calls('POST', '/v1/workflows/validate').filter((c) => (c.body as { yaml?: string }).yaml !== undefined)).toHaveLength(asked);
    expect(screen.getByRole('button', { name: 'Undo' })).toBeEnabled();
    await user.click(screen.getByRole('button', { name: 'Undo' }));
    expect(screen.getByRole('textbox', { name: 'Name' })).not.toHaveValue('Renamed');
  });

  it('turns edited YAML into the designer draft when switching, and saves the definition', async () => {
    const edited = { ...base(), name: 'From text' };
    const { user, calls } = open({
      'POST /v1/workflows/validate': () => ({ problems: [], warnings: [], definition: edited, yaml: 'name: From text\n' }),
      'PUT /v1/workflows/w2': () => json({ ...current(), version: 5, warnings: [] }),
    });
    await user.click(await yamlTab());
    await user.type(await screen.findByRole('textbox', { name: 'Workflow definition (YAML)' }), '# x');
    await user.click(await designerTab());
    expect(await screen.findByRole('textbox', { name: 'Name' })).toHaveValue('From text');
    expect(calls('POST', '/v1/workflows/validate').map((c) => c.body)).toContainEqual({ yaml: `${YAML}# x` });
    await user.click(saveButton());
    await waitFor(() => expect(calls('PUT', '/v1/workflows/w2')).toHaveLength(1));
    expect(calls('PUT', '/v1/workflows/w2')[0]?.body).toEqual({ definition: edited, base_version: 4 });
  });

  it('does not count YAML that reads back as the saved definition as an edit', async () => {
    const { user } = open({ 'POST /v1/workflows/validate': () => ({ problems: [], warnings: [], definition: base(), yaml: YAML }) });
    await user.click(await yamlTab());
    await user.type(await screen.findByRole('textbox', { name: 'Workflow definition (YAML)' }), '# only a comment');
    await user.click(await designerTab());
    await screen.findByRole('group', { name: 'Agent look, runs in its own container' });
    expect(saveButton()).toBeDisabled();
  });

  it('keeps undecodable YAML in the YAML view with the problems shown', async () => {
    const { user } = open({ 'POST /v1/workflows/validate': () => ({ problems: [{ path: '', message: 'line 2: did not find expected key' }], warnings: [] }) });
    await user.click(await yamlTab());
    const text = await screen.findByRole('textbox', { name: 'Workflow definition (YAML)' });
    await user.type(text, ': : :');
    await user.click(await designerTab());
    expect(await screen.findByText(/The YAML cannot be read yet/)).toBeInTheDocument();
    expect(screen.getByRole('list', { name: 'Problems' })).toHaveTextContent('did not find expected key');
    expect(screen.getByRole('textbox', { name: 'Workflow definition (YAML)' })).toHaveValue(`${YAML}: : :`);
    expect(await yamlTab()).toHaveAttribute('aria-selected', 'true');
  });

  it('stays in the view it is in when the backend answers without a definition or a yaml', async () => {
    const { user } = open({ 'POST /v1/workflows/validate': () => ({ problems: [], warnings: [] }) });
    await rename(user, 'Renamed');
    await user.click(await yamlTab());
    expect(await screen.findByText(/could not write this workflow as YAML/)).toBeInTheDocument();
    expect(await designerTab()).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('Renamed');

    await user.click(await yamlTab());
    await screen.findByText(/could not write this workflow as YAML/);
  });

  it('keeps the draft on a conflict, says so, and offers the newer version', async () => {
    let latest = current();
    const { user } = open({
      'GET /v1/workflows/w2': () => latest,
      'POST /v1/workflows/validate': () => ({ problems: [], warnings: [] }),
      'PUT /v1/workflows/w2': () => {
        latest = { ...current(), version: 5 };
        return json({ error: { code: 'conflict', message: 'The workflow is at version 5 now.' } }, { status: 409 });
      },
    });
    await rename(user, 'Mine');
    await user.click(saveButton());
    expect(await screen.findByText('Someone saved a newer version')).toBeInTheDocument();
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('Mine');
    await user.click(screen.getByRole('button', { name: /Load the newer version and discard your changes/ }));
    await waitFor(() => expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('Review'));
  });

  it('is read-only for someone who is not an administrator, and asks the server nothing', async () => {
    const { calls } = open({}, { admin: false });
    expect(await screen.findByRole('group', { name: 'Agent look, runs in its own container' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^Add a step/ })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Save as a new version' })).toBeNull();
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveAttribute('readonly');
    expect(calls('POST', '/v1/workflows/validate')).toHaveLength(0);
  });

  it('survives a look at another tab with its draft, and mounts the canvas only while visible', async () => {
    const { user } = open();
    await rename(user, 'Kept');
    await user.click(await screen.findByRole('tab', { name: /^Runs/ }));
    expect(screen.queryByRole('group', { name: 'Agent look, runs in its own container' })).toBeNull();
    await user.click(await screen.findByRole('tab', { name: /^Workflow/ }));
    expect(await screen.findByRole('textbox', { name: 'Name' })).toHaveValue('Kept');
  });
});

describe('the editor frame', () => {
  const row = () => ['Undo', 'Redo', 'Validate', 'Save as a new version', 'Discard changes'].map((name) => screen.getByRole('button', { name }));

  it('keeps the same row, tabs and boxes in every view, with the side panel named for what it shows', async () => {
    const { user } = open({ 'POST /v1/workflows/validate': () => ({ problems: [], warnings: [] }) });
    await screen.findByRole('group', { name: 'Agent look, runs in its own container' });
    const views: [string, string][] = [
      ['Designer', 'Details'],
      ['YAML', 'Check'],
      ['Assistant', 'Assistant'],
      ['Designer', 'Details'],
    ];
    for (const [tab, side] of views) {
      await user.click(screen.getByRole('tab', { name: tab }));
      expect(await screen.findByRole('complementary', { name: side })).toBeInTheDocument();
      expect(within(screen.getByRole('tablist', { name: 'Editor view' })).getAllByRole('tab').map((t) => t.textContent?.trim())).toEqual(['Designer', 'YAML', 'Assistant']);
      expect(row()).toHaveLength(5);
    }
    // Undo and Redo stay in the row, off where they do not apply.
    await user.click(screen.getByRole('tab', { name: 'YAML' }));
    expect(screen.getByRole('button', { name: 'Undo' })).toBeDisabled();
  });

  it('shows what Validate found beside the text and not again under it', async () => {
    const { user } = open({ 'POST /v1/workflows/validate': () => ({ problems: [], warnings: [] }) });
    await user.click(await yamlTab());
    const check = await screen.findByRole('complementary', { name: 'Check' });
    expect(check).toHaveTextContent('Validate checks the text on the server without saving it.');
    await user.click(screen.getByRole('button', { name: 'Validate' }));
    expect(await within(check).findByText(/No problems\. Nothing was saved yet\./)).toBeInTheDocument();
    expect(screen.queryByRole('heading', { name: 'No problems' })).toBeNull();
  });

  it('has no Test run on the canvas: the page header starts runs', async () => {
    open();
    expect(await screen.findByRole('toolbar', { name: 'Designer actions' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Test run/ })).toBeNull();
  });
});

describe('checking while editing', () => {
  it('asks the server after a pause, puts the problem on its node and at its field', async () => {
    const { user, calls } = open({
      'POST /v1/workflows/validate': () => ({ problems: [{ path: 'steps[1].with.text', message: 'must not be empty' }, { path: 'name', message: 'is taken' }], warnings: [] }),
    });
    await pick('Send a message tell');
    await user.type(screen.getByRole('textbox', { name: /^Text/ }), '!');
    const badge = await screen.findByRole('img', { name: '1 problem' }, { timeout: 3000 });
    expect(badge).toBeInTheDocument();
    const edited = base();
    edited.steps[1] = { id: 'tell', uses: 'notify.send', with: { text: 'Hi!' } };
    await waitFor(() => expect(calls('POST', '/v1/workflows/validate').at(-1)?.body).toEqual({ definition: edited }), { timeout: 3000 });
    expect(screen.getAllByText('must not be empty')).toHaveLength(1);
    // The background check never opens the list, which would cover what is being edited.
    expect(screen.queryByRole('list', { name: 'Where the problems are' })).toBeNull();
    await user.click(screen.getByRole('button', { name: '2 problems' }));
    const list = screen.getByRole('list', { name: 'Where the problems are' });
    expect(within(list).getAllByRole('button')).toHaveLength(2);
  });

  it('ignores an answer about an older edit', async () => {
    const first = deferred<{ problems: { path: string; message: string }[]; warnings: string[] }>();
    let n = 0;
    const { user } = open({
      'POST /v1/workflows/validate': () => (++n === 1 ? first.promise : { problems: [{ path: 'steps[0].with.prompt', message: 'new problem' }], warnings: [] }),
    });
    await rename(user, 'A');
    await waitFor(() => expect(n).toBe(1), { timeout: 3000 });
    await user.type(screen.getByRole('textbox', { name: 'Name' }), 'B');
    await user.click(await screen.findByRole('button', { name: '1 problem' }, { timeout: 3000 }));
    expect(screen.getByText('new problem')).toBeInTheDocument();
    first.resolve({ problems: [{ path: 'steps[0].with.prompt', message: 'old problem' }], warnings: [] });
    await new Promise((r) => setTimeout(r, 50));
    expect(screen.queryByText('old problem')).toBeNull();
    expect(screen.getByText('new problem')).toBeInTheDocument();
  }, 15000);
});

describe('a click that finds problems', () => {
  const problems = [{ path: 'steps[1].with.text', message: 'must not be empty' }, { path: 'name', message: 'is taken' }];
  const refused = () => json({ error: { code: 'unprocessable', message: 'The definition has problems.', details: { problems } } }, { status: 422 });

  it('says what a refused save and Validate found, and moves the focus there', async () => {
    const { user } = open({ 'POST /v1/workflows/validate': () => ({ problems, warnings: [] }), 'PUT /v1/workflows/w2': refused });
    await rename(user, 'Mine');
    await user.click(saveButton());
    const found = await screen.findByRole('group', { name: 'Not saved: 2 problems to fix' });
    expect(within(found).getByRole('list', { name: 'Where the problems are' })).toHaveTextContent('must not be empty');
    await waitFor(() => expect(found).toHaveFocus());
    await user.click(within(found).getByRole('button', { name: 'Hide the problems' }));
    await user.click(screen.getByRole('button', { name: 'Validate' }));
    await waitFor(() => expect(screen.getByRole('group', { name: 'Found 2 problems' })).toHaveFocus());
  });

  it('does the same beside the YAML', async () => {
    const { user } = open({ 'PUT /v1/workflows/w2': refused });
    await user.click(await yamlTab());
    await user.type(await screen.findByRole('textbox', { name: 'Workflow definition (YAML)' }), '# x');
    await user.click(saveButton());
    const check = screen.getByRole('complementary', { name: 'Check' });
    await waitFor(() => expect(within(check).getByRole('group', { name: 'Not saved: 2 problems to fix' })).toHaveFocus());
  });
});

describe('the step that is open', () => {
  it('stays open over a save and a look at the YAML', async () => {
    let latest = current();
    const { user } = open({
      'GET /v1/workflows/w2': () => latest,
      'POST /v1/workflows/validate': () => ({ problems: [], warnings: [], yaml: YAML }),
      'PUT /v1/workflows/w2': ({ body }) => {
        latest = { ...current(), version: 5, definition: (body as { definition: WorkflowDefinition }).definition };
        return json({ ...latest, warnings: [] });
      },
    });
    await pick('Send a message tell');
    await user.type(screen.getByRole('textbox', { name: /^Text/ }), '!');
    await user.click(saveButton());
    await waitFor(() => expect(saveButton()).toBeDisabled());
    expect(await screen.findByRole('textbox', { name: 'Id' })).toHaveValue('tell');
    await user.click(await yamlTab());
    await screen.findByRole('textbox', { name: 'Workflow definition (YAML)' });
    await user.click(await designerTab());
    expect(await screen.findByRole('textbox', { name: 'Id' })).toHaveValue('tell');
  });
});

describe('edits while the server answers', () => {
  it('holds the designer read-only during the conversion, and drops the answer if the draft moved anyway', async () => {
    const answer = deferred<{ problems: []; warnings: []; yaml: string }>();
    const { user } = open({ 'POST /v1/workflows/validate': (req) => ((req.body as { definition?: unknown }).definition ? answer.promise : { problems: [], warnings: [] }) });
    await rename(user, 'Edited');
    await user.click(await yamlTab());
    const name = screen.getByRole('textbox', { name: 'Name' });
    expect(name).toHaveAttribute('readonly');
    fireEvent.change(name, { target: { value: 'Edited again' } });
    answer.resolve({ problems: [], warnings: [], yaml: 'name: Edited\n' });
    expect(await screen.findByText(/The draft changed while the server was answering/)).toBeInTheDocument();
    expect(await designerTab()).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('Edited again');
  });

  it('holds the YAML read-only while it is read, and keeps the text if it changed anyway', async () => {
    const answer = deferred<{ problems: []; warnings: []; definition: WorkflowDefinition }>();
    const { user } = open({ 'POST /v1/workflows/validate': (req) => ((req.body as { yaml?: string }).yaml ? answer.promise : { problems: [], warnings: [], yaml: 'x' }) });
    await user.click(await yamlTab());
    const text = await screen.findByRole('textbox', { name: 'Workflow definition (YAML)' });
    await user.type(text, '# edit');
    await user.click(await designerTab());
    expect(text).toHaveAttribute('readonly');
    fireEvent.change(text, { target: { value: `${YAML}# later` } });
    answer.resolve({ problems: [], warnings: [], definition: { ...base(), name: 'Old read' } });
    expect(await screen.findByText(/The draft changed while the server was answering/)).toBeInTheDocument();
    expect(screen.getByRole('textbox', { name: 'Workflow definition (YAML)' })).toHaveValue(`${YAML}# later`);
  });

  it('ignores a Validate answer that arrives after a newer edit', async () => {
    const answer = deferred<{ problems: []; warnings: string[] }>();
    let n = 0;
    const { user } = open({ 'POST /v1/workflows/validate': () => (++n, answer.promise) });
    await rename(user, 'A');
    await user.click(screen.getByRole('button', { name: 'Validate' }));
    await waitFor(() => expect(n).toBeGreaterThan(0));
    await user.type(screen.getByRole('textbox', { name: 'Name' }), 'B');
    answer.resolve({ problems: [], warnings: ['a stale warning'] });
    await new Promise((r) => setTimeout(r, 60));
    expect(screen.queryByText('a stale warning')).toBeNull();
    expect(screen.queryByText('No problems')).toBeNull();
  });
});

describe('the real templates', () => {
  it.each(['review', 'triage', 'enrichment', 'fix-with-approval'])('loads %s and saves the same definition with one edit', async (id) => {
    const def = templateDefinition(id);
    const w = workflow({ id: 'w2', name: 'T', version: 4, definition: def });
    const { user, calls } = open({
      'GET /v1/workflows/w2': () => w,
      'PUT /v1/workflows/w2': () => json({ ...w, version: 5, warnings: [] }),
      'POST /v1/workflows/validate': () => ({ problems: [], warnings: [] }),
    });
    await rename(user, 'Edited');
    await user.click(saveButton());
    await waitFor(() => expect(calls('PUT', '/v1/workflows/w2')).toHaveLength(1));
    expect(calls('PUT', '/v1/workflows/w2')[0]?.body).toEqual({ definition: { ...def, name: 'Edited' }, base_version: 4 });
  }, 15_000);
});
