import { createFakeBackend, json, type FakeRoutes, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { catalogFixture } from '../../test/designer';
import { adminMe, backfillPlan, connection, githubPlatform, repository, run, runDetail, templateDefinition, workflow } from '../../test/fixtures';
import type { Repository, Workflow } from '../api';
import { RunItemLessDialog } from './run-itemless-form';
import { RunNowDialog } from './run-now-dialog';

const SWITCHED_OFF = 'The workflow is switched off, so only a dry run can start.';
const NOTHING_WRITTEN = 'Nothing is written. You only see what would have been done.';

const triage = (over: Partial<Workflow> = {}) => workflow({ id: 'w2', name: 'Issue triage', definition: templateDefinition('triage'), ...over });

function renderDialog(ui: React.ReactElement, routes: FakeRoutes = {}) {
  const backend = createFakeBackend({
    'GET /v1/me': adminMe,
    'GET /v1/platforms': () => [githubPlatform()],
    'GET /v1/connections': () => [connection()],
    'GET /v1/repositories': () => [repository()],
    'GET /v1/workflows': () => [triage()],
    'GET /v1/settings': () => ({}),
    'GET /v1/workflow-catalog': catalogFixture,
    ...routes,
  });
  const host = renderInHost(
    ui,
    { backend, path: '/addons/test-addon/x', route: '/addons/test-addon/x' },
  );
  const calls = (method: string, path: string) => backend.calls.filter((c) => c.method === method && c.path.split('?')[0] === path);
  return { ...host, backend, calls, user: userEvent.setup() };
}

const noop = () => undefined;
const runNow = (enabled: boolean) => <RunNowDialog open onOpenChange={noop} workflowId="w2" enabled={enabled} onStarted={noop} onViewRuns={noop} />;

describe('RunNowDialog', () => {
  it('is titled after the workflow and has no workflow picker on the open issues', async () => {
    renderDialog(runNow(true), { 'GET /v1/workflows/w2/backfill': () => backfillPlan({ workflow_id: 'w2' }) });
    const dialog = await screen.findByRole('dialog');
    expect(await within(dialog).findByRole('heading', { name: 'Run Issue triage now' })).toBeInTheDocument();
    await within(dialog).findByRole('list', { name: 'Open issues' });
    expect(within(dialog).queryByLabelText('Workflow')).toBeNull();
  });

  it('puts Cancel before the primary button, with the dry run switch on by default for the open issues', async () => {
    const { user, calls } = renderDialog(runNow(true), {
      'GET /v1/workflows/w2/backfill': () => backfillPlan({ workflow_id: 'w2' }),
      'POST /v1/workflows/w2/backfill': () => json({ started: [run({ id: 'a' })], skipped: [] }, { status: 201 }),
    });
    const dialog = await screen.findByRole('dialog');
    const list = await within(dialog).findByRole('list', { name: 'Open issues' });
    const dry = within(dialog).getByRole('switch', { name: 'Dry run' });
    expect(dry).toBeChecked();
    expect(dry).toBeEnabled();
    expect(within(dialog).getByText(NOTHING_WRITTEN)).toBeInTheDocument();
    const buttons = within(dialog).getAllByRole('button').map((b) => b.textContent);
    expect(buttons.indexOf('Cancel')).toBeLessThan(buttons.indexOf('Dry-run issues'));
    await user.click(within(list).getByRole('checkbox', { name: /#12 Crash on start/ }));
    await user.click(within(dialog).getByRole('button', { name: 'Dry-run 1 issue' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows/w2/backfill')[0]?.body).toEqual({ repository_id: 'r1', kind: 'issue', numbers: [12], dry_run: true }));
  });

  it('keeps the dry run on and locked for the open issues of a switched-off workflow', async () => {
    const { user, calls } = renderDialog(runNow(false), {
      'GET /v1/workflows/w2/backfill': () => backfillPlan({ workflow_id: 'w2' }),
      'POST /v1/workflows/w2/backfill': () => json({ started: [run({ id: 'a' })], skipped: [] }, { status: 201 }),
    });
    const dialog = await screen.findByRole('dialog');
    const list = await within(dialog).findByRole('list', { name: 'Open issues' });
    const dry = within(dialog).getByRole('switch', { name: 'Dry run' });
    expect(dry).toBeChecked();
    expect(dry).toBeDisabled();
    expect(within(dialog).getAllByText(SWITCHED_OFF).length).toBeGreaterThan(0);
    await user.click(within(list).getByRole('checkbox', { name: /#12 Crash on start/ }));
    await user.click(within(dialog).getByRole('button', { name: 'Dry-run 1 issue' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows/w2/backfill')[0]?.body).toMatchObject({ dry_run: true }));
  });

  it('can switch the open issues to a real run when the workflow is on', async () => {
    const { user, calls } = renderDialog(runNow(true), {
      'GET /v1/workflows/w2/backfill': () => backfillPlan({ workflow_id: 'w2' }),
      'POST /v1/workflows/w2/backfill': () => json({ started: [run({ id: 'a' })], skipped: [] }, { status: 201 }),
    });
    const dialog = await screen.findByRole('dialog');
    const list = await within(dialog).findByRole('list', { name: 'Open issues' });
    await user.click(within(dialog).getByRole('switch', { name: 'Dry run' }));
    await user.click(within(list).getByRole('checkbox', { name: /#12 Crash on start/ }));
    await user.click(within(dialog).getByRole('button', { name: 'Run on 1 issue' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows/w2/backfill')[0]?.body).toMatchObject({ dry_run: false }));
  });

  it('has one Close button, the dialog\'s own, when the open issues cannot be read', async () => {
    renderDialog(runNow(true), { 'GET /v1/workflows/w2/backfill': () => json({ error: { code: 'bad_gateway', message: 'GitHub did not answer.' } }, { status: 502 }) });
    const dialog = await screen.findByRole('dialog');
    await within(dialog).findByText('Could not read the open issues from GitHub');
    expect(within(dialog).getAllByRole('button', { name: 'Close' })).toHaveLength(1);
    expect(within(dialog).getByRole('button', { name: 'Cancel' })).toBeInTheDocument();
  });

  it('still lists the issues when all were handled, and runs on one again as a dry run', async () => {
    const plan = backfillPlan({ workflow_id: 'w2' });
    const { user, calls } = renderDialog(runNow(true), {
      'GET /v1/workflows/w2/backfill': () => ({ ...plan, items: plan.items.map((i) => ({ ...i, status: 'done' })) }),
      'POST /v1/workflows/w2/runs': () => json(runDetail({ id: 'run8' }), { status: 201 }),
    });
    const dialog = await screen.findByRole('dialog');
    const list = await within(dialog).findByRole('list', { name: 'Open issues' });
    expect(within(dialog).getByText('Every open issue was handled')).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: 'Run on one issue again' })).toBeInTheDocument();
    // A batch still refuses handled issues.
    expect(within(list).getByRole('checkbox', { name: /#20/ })).toBeDisabled();
    await user.click(within(list).getByRole('button', { name: 'Run again on #20' }));
    expect(await within(dialog).findByLabelText('Issue number')).toHaveValue('20');
    await user.click(within(dialog).getByRole('button', { name: 'Start run' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows/w2/runs')[0]?.body).toEqual({ repository_id: 'r1', kind: 'issue', number: 20, dry_run: true }));
  });

  const pulls = () =>
    backfillPlan({
      workflow_id: 'w2',
      kind: 'pull',
      items: [
        { number: 41, title: 'Add a scheduler', url: 'https://github.com/o/r/pull/41', author: 'alice', labels: [], created_at: Date.now(), status: 'new' },
        { number: 40, title: 'Try a cache', url: 'https://github.com/o/r/pull/40', author: 'bob', labels: [], created_at: Date.now(), draft: true, status: 'new' },
        { number: 38, title: 'Fix the docs', url: 'https://github.com/o/r/pull/38', author: 'carol', labels: [], created_at: Date.now(), status: 'done', run_id: 'run3' },
      ],
    });

  it('lists the open pull requests of a review workflow, marks drafts and runs on the picked one', async () => {
    const { user, calls, backend } = renderDialog(runNow(true), {
      'GET /v1/workflows': () => [triage({ name: 'Review', definition: templateDefinition('review') })],
      'GET /v1/workflows/w2/backfill': pulls,
      'POST /v1/workflows/w2/backfill': () => json({ started: [run({ id: 'a' })], skipped: [] }, { status: 201 }),
      'POST /v1/workflows/w2/runs': () => json(runDetail({ id: 'run8' }), { status: 201 }),
    });
    const dialog = await screen.findByRole('dialog');
    const list = await within(dialog).findByRole('list', { name: 'Open pull requests' });
    expect(backend.calls.some((c) => c.path.includes('/backfill?') && c.path.includes('kind=pull'))).toBe(true);
    expect(within(dialog).queryByRole('radio', { name: 'Issues' })).toBeNull();
    expect(within(list).getByText('Draft')).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: /Without drafts/ }));
    expect(within(list).queryByText('Draft')).toBeNull();
    await user.click(within(list).getByRole('checkbox', { name: /#41 Add a scheduler/ }));
    await user.click(within(dialog).getByRole('button', { name: 'Dry-run 1 pull request' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows/w2/backfill')[0]?.body).toEqual({ repository_id: 'r1', kind: 'pull', numbers: [41], dry_run: true }));
  });

  it('runs on a handled pull request again as a pull request', async () => {
    const { user, calls } = renderDialog(runNow(true), {
      'GET /v1/workflows': () => [triage({ name: 'Review', definition: templateDefinition('review') })],
      'GET /v1/workflows/w2/backfill': pulls,
      'POST /v1/workflows/w2/runs': () => json(runDetail({ id: 'run8' }), { status: 201 }),
    });
    const dialog = await screen.findByRole('dialog');
    await within(dialog).findByRole('list', { name: 'Open pull requests' });
    await user.click(within(dialog).getByRole('button', { name: /^All open/ }));
    await user.click(within(dialog).getByRole('button', { name: 'Run again on #38' }));
    expect(await within(dialog).findByLabelText('Pull request number')).toHaveValue('38');
    await user.click(within(dialog).getByRole('button', { name: 'Start run' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows/w2/runs')[0]?.body).toEqual({ repository_id: 'r1', kind: 'pull', number: 38, dry_run: true }));
  });

  it('switches between issues and pull requests for a workflow about both, also for a number', async () => {
    const definition = templateDefinition('triage');
    definition.triggers = [{ repository: { repositories: ['github.com:oakestra/oakestra'], events: [{ event: 'issue.opened' }, { event: 'pull.opened' }] } }];
    const { user } = renderDialog(runNow(true), {
      'GET /v1/workflows': () => [triage({ definition })],
      'GET /v1/workflows/w2/backfill': ({ query }) => (query.get('kind') === 'pull' ? pulls() : backfillPlan({ workflow_id: 'w2' })),
    });
    const dialog = await screen.findByRole('dialog');
    await within(dialog).findByRole('list', { name: 'Open issues' });
    await user.click(within(dialog).getByRole('radio', { name: 'Pull requests' }));
    const list = await within(dialog).findByRole('list', { name: 'Open pull requests' });
    expect(within(list).getByText('Add a scheduler')).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Run on an issue or pull request by its number instead' }));
    expect(await within(dialog).findByRole('radio', { name: 'Pull request' })).toBeChecked();
  });

  it('has one Close button when there are no open issues', async () => {
    renderDialog(runNow(true), { 'GET /v1/workflows/w2/backfill': () => backfillPlan({ workflow_id: 'w2', items: [] }) });
    const dialog = await screen.findByRole('dialog');
    await within(dialog).findByText('No open issues');
    expect(within(dialog).getAllByRole('button', { name: 'Close' })).toHaveLength(1);
  });

  it('locks the dry run for a number of a switched-off workflow, puts Cancel first and says what is wrong when no repository is on', async () => {
    const { user, calls } = renderDialog(runNow(false), {
      'GET /v1/workflows/w2/backfill': () => backfillPlan({ workflow_id: 'w2' }),
      'POST /v1/workflows/w2/runs': () => json(runDetail({ id: 'run8' }), { status: 201 }),
    });
    const dialog = await screen.findByRole('dialog');
    await user.click(await within(dialog).findByRole('button', { name: 'Run on an issue by its number instead' }));
    const dry = within(dialog).getByRole('switch', { name: 'Dry run' });
    expect(dry).toBeChecked();
    expect(dry).toBeDisabled();
    expect(within(dialog).getAllByText(SWITCHED_OFF).length).toBeGreaterThan(0);
    const buttons = within(dialog).getAllByRole('button').map((b) => b.textContent);
    expect(buttons.indexOf('Cancel')).toBeLessThan(buttons.indexOf('Start run'));
    await user.type(within(dialog).getByLabelText('Issue number'), '7');
    await user.click(within(dialog).getByRole('button', { name: 'Start run' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows/w2/runs')[0]?.body).toMatchObject({ number: 7, dry_run: true }));
  });

  it('shows the wording of the dry run once, the same, for a number', async () => {
    const { user } = renderDialog(runNow(true), { 'GET /v1/workflows/w2/backfill': () => backfillPlan({ workflow_id: 'w2' }) });
    const dialog = await screen.findByRole('dialog');
    await user.click(await within(dialog).findByRole('button', { name: 'Run on an issue by its number instead' }));
    expect(within(dialog).getByText(NOTHING_WRITTEN)).toBeInTheDocument();
  });

  it('explains the disabled Start run when every repository of the workflow is paused', async () => {
    const off: Repository[] = [repository({ enabled: false })];
    const { user } = renderDialog(runNow(true), { 'GET /v1/repositories': () => off, 'GET /v1/workflows/w2/backfill': () => backfillPlan({ workflow_id: 'w2' }) });
    const dialog = await screen.findByRole('dialog');
    await user.click(await within(dialog).findByRole('button', { name: 'Run on an issue by its number instead' }));
    expect(within(dialog).getByRole('button', { name: 'Start run' })).toBeDisabled();
    expect(within(dialog).getAllByText('Every repository of this workflow is paused. Resume one on its page under Integrations to run here.').length).toBeGreaterThan(0);
  });
});

const itemless = (over: Partial<Workflow> = {}): Workflow =>
  workflow({
    id: 'w9',
    name: 'Alert handler',
    definition: {
      name: 'Alert handler',
      triggers: [
        { id: 'alerts', event: 'webhook.received' },
        { id: 'by_hand', event: 'manual.started', with: { fields: { reason: { type: 'text', label: 'Reason', required: true } } } },
        { id: 'second', event: 'webhook.received' },
      ],
      steps: [{ id: 'think', uses: 'agent.run', with: { workspace: 'none', prompt: 'x' } }],
    },
    repository_ids: [],
    triggers: [
      { key: 'alerts', event: 'webhook.received', has_secret: true, needs_secret: true },
      { key: 'by_hand', event: 'manual.started', has_secret: false, needs_secret: false },
      { key: 'second', event: 'webhook.received', has_secret: true, needs_secret: true },
    ],
    ...over,
  });

const itemlessDialog = (w: Workflow, enabled: boolean) => <RunItemLessDialog open onOpenChange={noop} workflow={w} enabled={enabled} onStarted={noop} />;

describe('RunItemLessDialog', () => {
  it('names the triggers as the designer does, numbers equal titles and never shows the key', async () => {
    const { user } = renderDialog(itemlessDialog(itemless(), true));
    const dialog = await screen.findByRole('dialog');
    await user.click(within(dialog).getByRole('combobox', { name: 'Start it as' }));
    const options = (await screen.findAllByRole('option')).map((o) => o.textContent);
    expect(options).toEqual(['Webhook 1', 'Form', 'Webhook 2']);
  });

  it('marks a required field for assistive technology and puts Cancel before Start run', async () => {
    const w = itemless({ triggers: [{ key: 'by_hand', event: 'manual.started', has_secret: false, needs_secret: false }] });
    renderDialog(itemlessDialog(w, true));
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByLabelText(/Reason/)).toHaveAttribute('aria-required', 'true');
    const buttons = within(dialog).getAllByRole('button').map((b) => b.textContent);
    expect(buttons.indexOf('Cancel')).toBeLessThan(buttons.indexOf('Start run'));
  });

  it('forces and locks the dry run of a switched-off workflow and sends it', async () => {
    const w = itemless({ triggers: [{ key: 'by_hand', event: 'manual.started', has_secret: false, needs_secret: false }] });
    const { user, calls } = renderDialog(itemlessDialog(w, false), { 'POST /v1/workflows/w9/runs': () => json(runDetail({ id: 'run9' }), { status: 201 }) });
    const dialog = await screen.findByRole('dialog');
    const dry = within(dialog).getByRole('switch', { name: 'Dry run' });
    expect(dry).toBeChecked();
    expect(dry).toBeDisabled();
    expect(within(dialog).getAllByText(SWITCHED_OFF).length).toBeGreaterThan(0);
    await user.type(within(dialog).getByLabelText(/Reason/), 'because');
    await user.click(within(dialog).getByRole('button', { name: 'Start run' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows/w9/runs')[0]?.body).toMatchObject({ dry_run: true }));
  });

  it('starts a schedule once by hand, as a dry run by default', async () => {
    const w = itemless({ triggers: [{ key: 'nightly', event: 'schedule.due', has_secret: false, needs_secret: false }] });
    const { user, calls } = renderDialog(itemlessDialog(w, true), { 'POST /v1/workflows/w9/runs': () => json(runDetail({ id: 'run9' }), { status: 201 }) });
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText('Runs once now. The schedule does not change.')).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Start run' }));
    await waitFor(() => expect(calls('POST', '/v1/workflows/w9/runs')[0]?.body).toEqual({ inputs: {}, dry_run: true }));
  });

  it('starts on the form when there are several triggers', async () => {
    renderDialog(itemlessDialog(itemless(), true));
    const dialog = await screen.findByRole('dialog');
    await waitFor(() => expect(within(dialog).getByRole('combobox', { name: 'Start it as' })).toHaveTextContent('Form'));
    expect(within(dialog).getByLabelText(/Reason/)).toBeInTheDocument();
  });

  it('asks for the required fields first, since the names come back sorted', async () => {
    const w = itemless({ triggers: [{ key: 'by_hand', event: 'manual.started', has_secret: false, needs_secret: false }] });
    w.definition.triggers = [{ id: 'by_hand', event: 'manual.started', with: { fields: { channel: { type: 'text' }, count: { type: 'integer' }, version: { type: 'text', required: true } } } }];
    renderDialog(itemlessDialog(w, true));
    const dialog = await screen.findByRole('dialog');
    const names = within(dialog).getAllByRole('textbox').concat(within(dialog).getAllByRole('spinbutton'));
    expect(within(dialog).getByLabelText(/version/).compareDocumentPosition(within(dialog).getByLabelText('channel'))).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    expect(names).toHaveLength(3);
  });

  it('says that a run takes the saved version while the page has edits', async () => {
    renderDialog(<RunItemLessDialog open onOpenChange={noop} workflow={itemless({ version: 4 })} enabled unsaved onStarted={noop} />);
    expect(await screen.findByText('You have unsaved changes. This runs the saved version 4.')).toBeInTheDocument();
  });
});
