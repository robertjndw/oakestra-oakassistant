import { createMemoryPreferenceStore, type PreferenceStore } from '@oakestra/dashboard-sdk';
import { createFakeBackend, type FakeBackend, type FakeRoutes, json, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { PageChromeProvider, TooltipProvider } from '@oakestra/ui';
import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ComponentProps } from 'react';
import { NavLink, useLocation } from 'react-router';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

import { catalogFixture } from '../../test/designer';
import { stubFlowDom } from '../../test/designer-harness';
import { adminMe, connection, githubPlatform, jobDetail, memberMe, repository, run, runDetail, runStep, setupFixture, workflow } from '../../test/fixtures';
import type { RunDetail, WorkflowDefinition } from '../api';
import { RunPage } from './RunPage';
import { RunsPage } from './RunsPage';

stubFlowDom();

function RouterLink({ href, ...props }: ComponentProps<'a'> & { href: string; end?: boolean }) {
  return <NavLink to={href} {...props} />;
}

function Search() {
  return <output aria-label="Search">{useLocation().search}</output>;
}

const base = (admin: boolean): FakeRoutes => ({
  'GET /v1/me': () => (admin ? adminMe() : memberMe()),
  'GET /v1/platforms': () => [githubPlatform()],
  'GET /v1/connections': () => [connection()],
  'GET /v1/setup': () => setupFixture({ oakestra: 'done' }),
  'GET /v1/repositories': () => [repository(), repository({ id: 'r2', full_name: 'oakestra/docs' })],
  'GET /v1/workflows': () => [workflow(), workflow({ id: 'w2', name: 'Issue triage' })],
});

const renderRuns = (routes: FakeRoutes = {}, { admin = true, search = '', preferences }: { admin?: boolean; search?: string; preferences?: PreferenceStore } = {}) => {
  const backend = createFakeBackend({ ...base(admin), ...routes });
  const host = renderInHost(
    <TooltipProvider>
      <PageChromeProvider Link={RouterLink}>
        <RunsPage />
        <Search />
      </PageChromeProvider>
    </TooltipProvider>,
    { addon: { addonId: ADDON_ID }, backend, preferences, route: `/addons/${ADDON_ID}/runs${search}` },
  );
  return { ...host, backend, user: userEvent.setup() };
};

const renderRun = (routes: FakeRoutes = {}, { admin = true, id = 'run1' } = {}) => {
  const backend: FakeBackend = createFakeBackend({ ...base(admin), ...routes });
  const host = renderInHost(
    <TooltipProvider>
      <PageChromeProvider Link={RouterLink}>
        <RunPage />
      </PageChromeProvider>
    </TooltipProvider>,
    { addon: { addonId: ADDON_ID }, backend, path: `/addons/${ADDON_ID}/runs/:runId`, route: `/addons/${ADDON_ID}/runs/${id}` },
  );
  const calls = (method: string, path: string) => backend.calls.filter((c) => c.method === method && c.path.split('?')[0] === path);
  return { ...host, backend, calls, user: userEvent.setup() };
};

describe('RunsPage', () => {
  it('shows the empty state and asks for runs without a filter', async () => {
    const { backend } = renderRuns({ 'GET /v1/runs': () => [] });
    expect(await screen.findByText('No runs yet')).toBeInTheDocument();
    expect(backend.calls.find((c) => c.path.startsWith('/v1/runs'))?.path).toBe('/v1/runs');
  });

  it('shows the backend message when the call fails', async () => {
    renderRuns({ 'GET /v1/runs': () => json({ error: { code: 'internal', message: 'database is locked' } }, { status: 500 }) });
    expect(await screen.findByText(/database is locked/)).toBeInTheDocument();
  });

  it('lists runs by item with the workflow, the state and why a failed or skipped one ended', async () => {
    renderRuns({
      'GET /v1/runs': () => [
        run(),
        run({ id: 'run2', state: 'failed', reason: 'The model did not answer.', workflow_name: 'Issue triage', item: { kind: 'issue', number: 7, title: 'Crash on start', url: '' } }),
        run({ id: 'run3', state: 'skipped', reason: 'The issue is not a bug.', item: { kind: 'issue', number: 8, title: 'Question', url: '' } }),
        run({ id: 'run4', state: 'waiting', dry_run: true, item: { kind: 'issue', number: 9, title: 'Waiting one', url: '' } }),
      ],
    });
    expect(await screen.findByRole('link', { name: '#42 Fix the scheduler' })).toHaveAttribute('href', `/addons/${ADDON_ID}/runs/run1`);
    expect(screen.getByText('The model did not answer.')).toBeInTheDocument();
    expect(screen.getByText('The issue is not a bug.')).toBeInTheDocument();
    expect(screen.getByText('Failed')).toBeInTheDocument();
    expect(screen.getByText('Skipped')).toBeInTheDocument();
    expect(screen.getByText('Waiting')).toBeInTheDocument();
    expect(screen.getByText('Dry run')).toBeInTheDocument();
  });

  it('says what holds a live run up, who has to act, and that a done one did nothing', async () => {
    const at = Date.now() + 86_400_000;
    const { unmount } = renderRuns({
      'GET /v1/runs': () => [
        run({ id: 'a', state: 'waiting', waiting: { kind: 'dashboard', deadline: at } }),
        run({ id: 'b', state: 'waiting', waiting: { kind: 'event', deadline: at } }),
        run({ id: 'c', state: 'running', waiting: { kind: 'delay', deadline: at } }),
        run({ id: 'd', nothing_done: true }),
        run({ id: 'e', started_with: 'Version: 1.2' }),
      ],
    });
    expect(await screen.findByText(/^Needs your answer until /)).toBeInTheDocument();
    expect(screen.getByText(/^Waiting for an event until /)).toBeInTheDocument();
    expect(screen.getByText(/^Paused until /)).toBeInTheDocument();
    expect(screen.getByText('Nothing was done: every step was skipped.')).toBeInTheDocument();
    expect(screen.getByText('Version: 1.2')).toBeInTheDocument();
    unmount();
    renderRuns({ 'GET /v1/runs': () => [run({ state: 'waiting', waiting: { kind: 'dashboard' } })] }, { admin: false });
    expect(await screen.findByText('Needs an answer from an admin')).toBeInTheDocument();
  });

  it('notes triggers a limit skipped until someone dismisses it, and again after newer ones', async () => {
    const preferences = createMemoryPreferenceStore();
    let at = Date.now() - 60_000;
    const routes = {
      'GET /v1/runs': () => [run()],
      'GET /v1/repositories': () => [repository({ cap_skips: { at, count: 40, text: '40 triggers were skipped by a limit.' } })],
    };
    const { user, unmount } = renderRuns(routes, { preferences });
    // The title is cut off after one line, so where and when are below it.
    expect(await screen.findByText('Automatic runs were skipped')).toBeInTheDocument();
    expect(screen.getByText(/^oakestra\/oakestra, .*\d/)).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'automation settings' })).toHaveAttribute('href', `/addons/${ADDON_ID}/settings/automation`);
    await user.click(screen.getByRole('button', { name: /^Dismiss/ }));
    expect(screen.queryByText(/^Automatic runs were skipped/)).toBeNull();
    unmount();
    const second = renderRuns(routes, { preferences });
    await screen.findByRole('link', { name: '#42 Fix the scheduler' });
    expect(screen.queryByText(/^Automatic runs were skipped/)).toBeNull();
    second.unmount();
    at += 1000;
    renderRuns(routes, { preferences });
    expect(await screen.findByText(/^Automatic runs were skipped/)).toBeInTheDocument();
  }, 15_000);

  it('offers no retry for a run whose workflow was deleted', async () => {
    const { user } = renderRuns({ 'GET /v1/runs': () => [run({ state: 'failed', workflow_id: 'gone' })] });
    await screen.findByRole('link', { name: '#42 Fix the scheduler' });
    await user.click(screen.getByRole('button', { name: 'Actions for #42 Fix the scheduler' }));
    expect(await screen.findByRole('menuitem', { name: 'Retry run (its workflow was deleted)' })).toHaveAttribute('aria-disabled', 'true');
  });

  it('filters by repository, workflow and state through the query', async () => {
    const { user, backend } = renderRuns({ 'GET /v1/runs': () => [run()] });
    await screen.findByRole('link', { name: '#42 Fix the scheduler' });
    await user.click(screen.getByRole('combobox', { name: 'Filter by repository' }));
    await user.click(await screen.findByRole('option', { name: 'oakestra/docs' }));
    await user.click(screen.getByRole('combobox', { name: 'Filter by workflow' }));
    await user.click(await screen.findByRole('option', { name: 'Issue triage' }));
    await user.click(screen.getByRole('combobox', { name: 'Filter by state' }));
    await user.click(await screen.findByRole('option', { name: 'Failed' }));
    await waitFor(() => expect(backend.calls.some((c) => c.path === '/v1/runs?repository_id=r2&workflow_id=w2&state=failed')).toBe(true));
  });

  it('keeps the filters in the address', async () => {
    const { user } = renderRuns({ 'GET /v1/runs': () => [run()] }, { search: '?workflow=w1' });
    await screen.findByRole('link', { name: '#42 Fix the scheduler' });
    await user.click(screen.getByRole('combobox', { name: 'Filter by state' }));
    await user.click(await screen.findByRole('option', { name: 'Failed' }));
    await waitFor(() => expect(screen.getByLabelText('Search').textContent).toBe('?workflow=w1&state=failed'));
    await user.click(screen.getByRole('combobox', { name: 'Filter by workflow' }));
    await user.click(await screen.findByRole('option', { name: 'All workflows' }));
    await waitFor(() => expect(screen.getByLabelText('Search').textContent).toBe('?state=failed'));
  });

  it('says when the list stops at the newest runs the server returns', async () => {
    const many = Array.from({ length: 200 }, (_, i) => run({ id: `run${i}`, item: { kind: 'issue', number: i + 1, title: `Item ${i + 1}`, url: '' } }));
    const { unmount } = renderRuns({ 'GET /v1/runs': () => many });
    expect(await screen.findByText(/Showing the newest 200 runs/)).toBeInTheDocument();
    unmount();
    renderRuns({ 'GET /v1/runs': () => many.slice(0, 3) });
    await screen.findByRole('link', { name: '#1 Item 1' });
    expect(screen.queryByText(/Showing the newest/)).toBeNull();
  });

  it('names the repository on each row only while the list mixes repositories', async () => {
    const { unmount } = renderRuns({ 'GET /v1/runs': () => [run(), run({ id: 'run2', repository_id: 'r2', item: { kind: 'issue', number: 7, title: 'Docs', url: '' } })] });
    expect(await screen.findByText('oakestra/docs')).toBeInTheDocument();
    unmount();
    renderRuns({ 'GET /v1/runs': () => [run()] }, { search: '?repository=r1' });
    const row = (await screen.findByRole('link', { name: '#42 Fix the scheduler' })).closest('[data-slot="item"]') as HTMLElement;
    expect(within(row).queryByText('oakestra/oakestra')).toBeNull();
  });

  it('starts filtered when linked from a repository or a workflow', async () => {
    const { backend } = renderRuns({ 'GET /v1/runs': () => [] }, { search: '?repository=r2&workflow=w1' });
    await screen.findByText('No runs match these filters');
    expect(backend.calls.some((c) => c.path === '/v1/runs?repository_id=r2&workflow_id=w1')).toBe(true);
  });

  it('cancels a live run and retries a failed one from the menu, for an administrator only', async () => {
    const { user, backend } = renderRuns({
      'GET /v1/runs': () => [run({ id: 'live', state: 'running' }), run({ id: 'bad', state: 'failed', item: { kind: 'issue', number: 7, title: 'Crash on start', url: '' } })],
      'POST /v1/runs/live/cancel': () => run({ id: 'live', state: 'cancelled' }),
      'POST /v1/runs/bad/retry': () => run({ id: 'bad', state: 'running' }),
    });
    await user.click(await screen.findByRole('button', { name: 'Actions for #42 Fix the scheduler' }));
    expect(screen.queryByRole('menuitem', { name: /Retry run/ })).toBeNull();
    await user.click(await screen.findByRole('menuitem', { name: /Cancel run/ }));
    // A cancel is asked first: one click on a menu item must not stop a run.
    expect(backend.calls.filter((c) => c.path === '/v1/runs/live/cancel')).toHaveLength(0);
    await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel run' }));
    await waitFor(() => expect(backend.calls.filter((c) => c.path === '/v1/runs/live/cancel')).toHaveLength(1));
    await user.click(screen.getByRole('button', { name: 'Actions for #7 Crash on start' }));
    expect(screen.queryByRole('menuitem', { name: /Cancel run/ })).toBeNull();
    await user.click(await screen.findByRole('menuitem', { name: /Retry run/ }));
    await waitFor(() => expect(backend.calls.filter((c) => c.path === '/v1/runs/bad/retry')).toHaveLength(1));
  });

  it('offers no cancel or retry to someone who is not an administrator', async () => {
    const { user } = renderRuns({ 'GET /v1/runs': () => [run({ state: 'running' })] }, { admin: false });
    await user.click(await screen.findByRole('button', { name: 'Actions for #42 Fix the scheduler' }));
    expect(await screen.findByRole('menuitem', { name: /Open run/ })).toBeInTheDocument();
    expect(screen.queryByRole('menuitem', { name: /Cancel run/ })).toBeNull();
    expect(screen.queryByRole('menuitem', { name: /Retry run/ })).toBeNull();
  });
});

describe('RunPage', () => {
  it('names the item, its workflow and state, and lists the steps', async () => {
    renderRun({ 'GET /v1/runs/run1': () => runDetail() });
    expect(await screen.findByRole('heading', { level: 1, name: '#42 Fix the scheduler' })).toBeInTheDocument();
    expect(screen.getByText('Pull request review, started by the command /oak review')).toBeInTheDocument();
    expect(screen.getByText('2 steps')).toBeInTheDocument();
    const steps = await screen.findByRole('list', { name: 'Steps' });
    expect(within(steps).getByText('review')).toBeInTheDocument();
    expect(within(steps).getByText('post')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Pull request review' })).toHaveAttribute('href', `/addons/${ADDON_ID}/workflows/w1`);
  });

  it('says so when the run does not exist', async () => {
    renderRun({ 'GET /v1/runs/gone': () => json({ error: { code: 'not_found', message: 'No such run.' } }, { status: 404 }) }, { id: 'gone' });
    expect(await screen.findByText('Run not found')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Back to runs' })).toHaveAttribute('href', `/addons/${ADDON_ID}/runs`);
  });

  it('nests the steps of a repeat by round and puts the finally steps after the run', async () => {
    renderRun({
      'GET /v1/runs/run1': () =>
        runDetail({
          steps: [
            runStep({ id: 'a', path: 'steps[0]', step_id: 'plan', uses: 'fix.plan' }),
            runStep({ id: 'b', path: 'steps[1]', step_id: 'rounds', kind: 'repeat', uses: undefined }),
            runStep({ id: 'c', path: 'steps[1].repeat.steps[0]', iteration: '0', step_id: 'wait_feedback', kind: 'wait', uses: undefined }),
            runStep({ id: 'd', path: 'steps[1].repeat.steps[0]', iteration: '1', step_id: 'wait_feedback', kind: 'wait', uses: undefined }),
            runStep({ id: 'e', path: 'finally[0]', step_id: 'status', uses: 'fix.post_status' }),
          ],
        }),
    });
    const rounds = await screen.findByRole('list', { name: 'Rounds of rounds' });
    expect(within(rounds).getByText(/^Round 1/)).toBeInTheDocument();
    expect(within(rounds).getByText(/^Round 2/)).toBeInTheDocument();
    expect(within(rounds).getAllByText('wait_feedback')).toHaveLength(2);
    const after = screen.getByRole('list', { name: 'Steps after the run' });
    expect(within(after).getByText('status')).toBeInTheDocument();
    // The step of the finally list is not among the main steps.
    expect(within(screen.getByRole('list', { name: 'Steps' })).queryByText('status')).toBeNull();
  });

  it('says what an open wait waits for and until when', async () => {
    renderRun({
      'GET /v1/runs/run1': () =>
        runDetail({
          state: 'waiting',
          steps: [
            runStep({
              state: 'waiting',
              kind: 'wait',
              step_id: 'approval',
              uses: undefined,
              deadline: Date.now() + 86_400_000,
              waits_for: {
                cases: { approved: [{ command: 'approve', from: ['alice'] }, { event: 'comment.thumbs_up' }], cancelled: [{ command: 'stop' }] },
                timeout: '14d',
                on_timeout: 'expired',
              },
            }),
          ],
        }),
    });
    const wait = await screen.findByLabelText('What approval waits for');
    expect(wait).toHaveTextContent(/^Waiting until .* for:/);
    expect(wait).toHaveTextContent('14 days');
    expect(wait).toHaveTextContent('approved: the "/oak approve" command by alice or a thumbs-up');
    expect(wait).toHaveTextContent('cancelled: the "/oak stop" command');
  });

  it('says until when a delay pauses the run', async () => {
    renderRun({
      'GET /v1/runs/run1': () =>
        runDetail({ state: 'waiting', steps: [runStep({ state: 'waiting', kind: 'delay', step_id: 'cool_down', uses: undefined, deadline: Date.now() + 7_200_000 })] }),
    });
    const pause = await screen.findByLabelText(/^How long .* pauses$/);
    expect(pause).toHaveTextContent(/^Paused until .*, then the run goes on\.$/);
  });

  it('says at the top what an open wait or a delay holds up, with the comment to react to', async () => {
    const deadline = Date.now() + 86_400_000;
    const { unmount } = renderRun({
      'GET /v1/runs/run1': () =>
        runDetail({
          state: 'waiting',
          steps: [
            runStep({ step_id: 'post', preview: { kind: 'plan', body: 'Plan', posted: true, url: 'https://github.com/o/r/issues/1#c' } }),
            runStep({ id: 'w', path: 'steps[1]', state: 'waiting', kind: 'wait', step_id: 'approval', uses: undefined, deadline, waits_for: { cases: { approved: [{ event: 'comment.thumbs_up', of: 'post' }] }, timeout: '1d', on_timeout: 'end' } }),
          ],
        }),
    });
    const callout = (await screen.findByText(/^Waiting for an event until /)).closest('[role="alert"], [role="status"], [data-slot="alert"]') as HTMLElement;
    expect(callout).toHaveTextContent('approved: a thumbs-up on the comment of the step post by anyone with write access');
    expect(within(callout).getByRole('link', { name: /^Open the comment on/ })).toHaveAttribute('href', 'https://github.com/o/r/issues/1#c');
    unmount();
    renderRun({ 'GET /v1/runs/run1': () => runDetail({ state: 'running', steps: [runStep({ state: 'waiting', kind: 'delay', step_id: 'cool', uses: undefined, deadline })] }) });
    expect(await screen.findByText('The run continues on its own after that.')).toBeInTheDocument();
  });

  it('says that an agent step waits for a slot or is tried again', async () => {
    const at = (job: NonNullable<RunDetail['steps'][number]['job']>) => ({ 'GET /v1/runs/run1': () => runDetail({ state: 'running', steps: [runStep({ state: 'running', job_id: 'j1', job })] }) });
    const { unmount } = renderRun(at({ state: 'queued', attempt: 0 }));
    expect(await screen.findByText('Waiting for a free slot.')).toBeInTheDocument();
    unmount();
    renderRun(at({ state: 'queued', attempt: 1, error: 'The model server kept failing. It will be retried.' }));
    expect(await screen.findByText('The model server kept failing. It will be retried. Try 2 starts when a slot is free.')).toBeInTheDocument();
  });

  it('shows what a form or webhook sent as plain text, a form open and a body folded', async () => {
    const { unmount } = renderRun({ 'GET /v1/runs/run1': () => runDetail({ event: { name: 'manual.started', data: { by: 'dev', inputs: { version: '<b>1.2</b>' } }, truncated: false } }) });
    expect(await screen.findByText('Started with')).toBeInTheDocument();
    expect(screen.getByText('<b>1.2</b>')).toBeInTheDocument();
    unmount();
    const { user } = renderRun({ 'GET /v1/runs/run1': () => runDetail({ event: { name: 'webhook.received', data: { body: { level: 'high' } }, truncated: true } }) });
    await user.click(await screen.findByRole('button', { name: /^Event data/ }));
    expect(screen.getByText('high')).toBeInTheDocument();
    expect(screen.getByText(/too large to show here/)).toBeInTheDocument();
  });

  it('links the run that started this one and leaves out the internal event', async () => {
    renderRun({
      'GET /v1/runs/run1': () => runDetail({ parent_run_id: 'run0', started_by: { kind: 'workflow', name: 'workflow.call' } }),
      'GET /v1/runs/run0': () => runDetail({ id: 'run0', workflow_name: 'Release train' }),
    });
    expect(await screen.findByRole('link', { name: 'A run of Release train' })).toHaveAttribute('href', `/addons/${ADDON_ID}/runs/run0`);
    expect(screen.getByText('Pull request review, started by another workflow')).toBeInTheDocument();
  });

  it('says so when a done run skipped every step, and mentions finally steps that did run', async () => {
    const skipped = { state: 'skipped' as const, error: 'The review needs a pull request.' };
    const { unmount } = renderRun({ 'GET /v1/runs/run1': () => runDetail({ steps: [runStep(skipped), runStep({ ...skipped, id: 'f', path: 'finally[0]', step_id: 'tell' })] }) });
    expect(await screen.findByText('Nothing was done: every step was skipped')).toBeInTheDocument();
    unmount();
    const after = renderRun({ 'GET /v1/runs/run1': () => runDetail({ steps: [runStep(skipped), runStep({ id: 'f', path: 'finally[0]', step_id: 'tell' })] }) });
    expect(await screen.findByText('Every main step was skipped, only the finally steps ran')).toBeInTheDocument();
    expect(screen.queryByText(/^Nothing was done/)).toBeNull();
    after.unmount();
    renderRun({ 'GET /v1/runs/run1': () => runDetail({ steps: [runStep(skipped), runStep({ id: 'b', path: 'steps[1]', step_id: 'post' })] }) });
    await screen.findByRole('list', { name: 'Steps' });
    expect(screen.queryByText('Nothing was done: every step was skipped')).toBeNull();
  });

  it('lets a long run ID wrap in its card, so the card beside it never covers the copy button', async () => {
    renderRun({ 'GET /v1/runs/run1': () => runDetail() });
    const button = await screen.findByRole('button', { name: 'Copy run ID' });
    expect(button).toHaveClass('oas:shrink-0');
    expect(button.parentElement).toHaveClass('oas:max-w-full');
    expect(within(button.parentElement!).getByText('run1')).toHaveClass('oas:break-all', 'oas:min-w-0');
  });

  it('says once how a dry run ended at a wait that is the first step', async () => {
    const note = 'This dry run ends at the wait ask.';
    renderRun({ 'GET /v1/runs/run1': () => runDetail({ dry_run: true, outcome: 'dry_run', reason: note, note, steps: [] }) });
    expect(await screen.findByText('The wait is the first step, so nothing ran before it.')).toBeInTheDocument();
    expect(screen.getAllByText(note)).toHaveLength(1);
  });

  it('calls the text of an agent step a draft in a real run', async () => {
    renderRun({ 'GET /v1/runs/run1': () => runDetail({ steps: [runStep({ job_id: 'j1', preview: { kind: 'comment', body: 'Analysis', posted: false } })] }) });
    expect(await screen.findByText('What it drafted')).toBeInTheDocument();
    expect(screen.queryByText('Nothing was posted')).toBeNull();
  });

  it('offers no retry and no link for a run whose workflow was deleted', async () => {
    renderRun({ 'GET /v1/runs/run1': () => runDetail({ state: 'failed', workflow_id: 'gone' }) });
    expect(await screen.findByText(/Pull request review \(deleted\)/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Retry run/ })).toBeDisabled();
    expect(screen.queryByRole('link', { name: 'Pull request review' })).toBeNull();
  });

  describe('answering a wait on the page', () => {
    const waiting = (over: Partial<RunDetail> = {}) =>
      runDetail({
        state: 'waiting',
        steps: [
          runStep({
            state: 'waiting',
            kind: 'wait',
            step_id: 'approval',
            uses: undefined,
            deadline: Date.now() + 86_400_000,
            waits_for: {
              cases: { approved: [{ event: 'dashboard.answered' }], rejected: [{ event: 'dashboard.answered' }], stopped: [{ command: 'stop' }] },
              timeout: '1d',
              on_timeout: 'end',
              message: '<b>Ship</b> the fix?\nThe model wrote this.',
              answers: ['approved', 'rejected'],
            },
          }),
        ],
        ...over,
      });

    it('shows the message as plain text and one button per answer, and posts the chosen case with the note', async () => {
      let answered = false;
      const { calls, user } = renderRun({
        'GET /v1/runs/run1': () => (answered ? runDetail({ state: 'running' }) : waiting()),
        'POST /v1/runs/run1/answer': () => {
          answered = true;
          return runDetail({ state: 'running' });
        },
      });
      const panel = await screen.findByRole('group', { name: 'Answer approval' });
      const message = within(panel).getByTestId('wait-message');
      expect(message.textContent).toBe('<b>Ship</b> the fix?\nThe model wrote this.');
      expect(message.querySelector('b')).toBeNull();
      expect(within(panel).getAllByRole('button').map((b) => b.textContent)).toEqual(['approved', 'rejected']);
      await user.type(within(panel).getByRole('textbox', { name: 'Note (optional)' }), '  Looks fine  ');
      await user.click(within(panel).getByRole('button', { name: 'rejected' }));
      await waitFor(() => expect(calls('POST', '/v1/runs/run1/answer')).toHaveLength(1));
      expect(calls('POST', '/v1/runs/run1/answer')[0]?.body).toEqual({ step: 'approval', case: 'rejected', note: 'Looks fine' });
      await waitFor(() => expect(screen.queryByRole('group', { name: 'Answer approval' })).toBeNull());
    });

    it('leaves the note out when there is none', async () => {
      const { calls, user } = renderRun({ 'GET /v1/runs/run1': () => waiting(), 'POST /v1/runs/run1/answer': () => runDetail({ state: 'running' }) });
      await user.click(await screen.findByRole('button', { name: 'approved' }));
      await waitFor(() => expect(calls('POST', '/v1/runs/run1/answer')).toHaveLength(1));
      expect(calls('POST', '/v1/runs/run1/answer')[0]?.body).toEqual({ step: 'approval', case: 'approved' });
    });

    it('fetches the run again and says so when the run no longer waits there', async () => {
      const { calls, user } = renderRun({
        'GET /v1/runs/run1': () => waiting(),
        'POST /v1/runs/run1/answer': () => json({ error: { code: 'invalid_state', message: 'The run no longer waits at approval.' } }, { status: 409 }),
      });
      await user.click(await screen.findByRole('button', { name: 'approved' }));
      expect(await screen.findByText(/The run no longer waits here/)).toBeInTheDocument();
      await waitFor(() => expect(calls('GET', '/v1/runs/run1').length).toBeGreaterThan(1));
    });

    it('shows the error of any other refusal', async () => {
      const { user } = renderRun({
        'GET /v1/runs/run1': () => waiting(),
        'POST /v1/runs/run1/answer': () => json({ error: { code: 'invalid', message: 'rejected is not answered on the run page.' } }, { status: 422 }),
      });
      await user.click(await screen.findByRole('button', { name: 'rejected' }));
      expect(await screen.findByText(/rejected is not answered on the run page\./)).toBeInTheDocument();
    });

    it('shows the message without buttons to someone who is not an admin', async () => {
      renderRun({ 'GET /v1/runs/run1': () => waiting() }, { admin: false });
      const panel = await screen.findByRole('group', { name: 'Answer approval' });
      expect(within(panel).getByTestId('wait-message')).toBeInTheDocument();
      expect(within(panel).queryByRole('button')).toBeNull();
      expect(panel).toHaveTextContent('An admin answers here with one of: approved, rejected.');
    });

    it('shows no panel for a wait without buttons', async () => {
      renderRun({ 'GET /v1/runs/run1': () => waiting({ steps: [runStep({ state: 'waiting', kind: 'wait', step_id: 'approval', uses: undefined, waits_for: { cases: { go: [{ command: 'go' }] }, timeout: '1d', on_timeout: 'end' } })] }) });
      expect(await screen.findByLabelText('What approval waits for')).toBeInTheDocument();
      expect(screen.queryByRole('group', { name: 'Answer approval' })).toBeNull();
    });
  });

  it('shows why a skipped or failed run ended, and the problem of a stuck one', async () => {
    const { unmount } = renderRun({ 'GET /v1/runs/run1': () => runDetail({ state: 'skipped', reason: 'The issue is not a bug.' }) });
    expect(await screen.findByText('This run was skipped')).toBeInTheDocument();
    expect(screen.getByText(/The issue is not a bug\./)).toBeInTheDocument();
    unmount();

    renderRun({ 'GET /v1/runs/run1': () => runDetail({ state: 'running', problem: 'GitHub is rate limiting the token.', problem_since: Date.now() - 3_600_000 }) });
    expect(await screen.findByText('The run is stuck on a problem')).toBeInTheDocument();
    expect(screen.getByText(/GitHub is rate limiting the token\./)).toBeInTheDocument();
  });

  it('shows the decisions with the question, the answer, how sure and which model', async () => {
    renderRun({
      'GET /v1/runs/run1': () =>
        runDetail({
          decisions: {
            'Is this a bug report?': { yes: true, probability: 0.93, model: 'judge', source: 'decision' },
            'Is it about the scheduler?': { yes: false, probability: 0, reason: 'It mentions the dashboard.', model: 'qwen-7b', source: 'language', fallback: true },
          },
        }),
    });
    const list = await screen.findByRole('list', { name: 'Decisions' });
    const first = within(list).getByText('Is this a bug report?').closest('li') as HTMLElement;
    expect(first).toHaveTextContent('Yes (93% sure)');
    expect(first).toHaveTextContent('answered by the decision model judge');
    const second = within(list).getByText('Is it about the scheduler?').closest('li') as HTMLElement;
    expect(second).toHaveTextContent('No');
    expect(second).toHaveTextContent('answered by the language model qwen-7b, since the decision model did not answer');
    expect(second).toHaveTextContent('It mentions the dashboard.');
  });

  it('links a step to its detail under the run and shows what it wrote as text, with only http links clickable', async () => {
    renderRun({
      'GET /v1/runs/run1': () =>
        runDetail({
          steps: [
            runStep({
              job_id: 'j1',
              note: 'Posted <b>nothing</b>',
              preview: { kind: 'comment', body: '<script>alert(1)</script> hello', posted: true, url: 'javascript:alert(1)' },
            }),
          ],
        }),
      'GET /v1/jobs/j1': () => jobDetail(),
    });
    expect(await screen.findByRole('link', { name: /Details and log/ })).toHaveAttribute('href', `/addons/${ADDON_ID}/runs/run1/jobs/j1`);
    expect(screen.getByText('Posted <b>nothing</b>')).toBeInTheDocument();
    expect(screen.getByText(/<script>alert\(1\)<\/script> hello/)).toBeInTheDocument();
    expect(document.querySelector('a[href^="javascript:"]')).toBeNull();
  });

  it('shows what an agent step cost, the duration, tokens and models, so the run needs no job list', async () => {
    renderRun({
      'GET /v1/runs/run1': () => runDetail({
          steps: [
            runStep({ job_id: 'j1', usage: { model: 'qwen-7b', decision_model: 'judge', tokens_used: 2300, token_ceiling: 0, turns_used: 5, max_turns: 0, duration_ms: 90_000 } }),
            runStep({ id: 'rs2', path: 'steps[1]', step_id: 'post' }),
          ],
        }),
    });
    const usage = await screen.findByText(/2\.3K tokens/);
    expect(usage).toHaveTextContent('took 1 min 30 s');
    expect(usage).toHaveTextContent('model qwen-7b');
    expect(usage).toHaveTextContent('decision model judge');
    // A step that ran no agent has nothing to show.
    expect(screen.getAllByText(/tokens/)).toHaveLength(1);
  });

  it('names steps and events by their catalog titles, with the step id beside the title', async () => {
    renderRun({
      'GET /v1/runs/run1': () =>
        runDetail({
          state: 'waiting',
          started_by: { kind: 'event', name: 'pull.opened' },
          author: 'alice',
          steps: [
            runStep(),
            runStep({ id: 'w', path: 'steps[1]', step_id: 'approval', kind: 'wait', uses: undefined, state: 'waiting', waits_for: { cases: { closed: [{ event: 'issue.opened' }] }, timeout: '1d', on_timeout: 'expired' } }),
          ],
        }),
      'GET /v1/workflow-catalog': () => catalogFixture(),
    });
    const steps = await screen.findByRole('list', { name: 'Steps' });
    const review = catalogFixture().steps.find((s) => s.id === 'review.run')?.title ?? '';
    const opened = catalogFixture().events.find((e) => e.name === 'pull.opened')?.title ?? '';
    const issueOpened = catalogFixture().events.find((e) => e.name === 'issue.opened')?.title ?? '';
    expect(await within(steps).findByText(review)).toBeInTheDocument();
    expect(within(steps).getByText('review', { selector: 'code' })).toBeInTheDocument();
    expect(within(steps).getByText('Wait')).toBeInTheDocument();
    expect(screen.getByLabelText('What Wait waits for')).toHaveTextContent(`closed: ${issueOpened}`);
    expect(screen.getByText(`Pull request review, started by the event ${opened} from alice`)).toBeInTheDocument();
    expect(screen.getByText('2 steps so far')).toBeInTheDocument();
  });

  it('reads the label colours of a step for an administrator only', async () => {
    const routes = {
      'GET /v1/runs/run1': () => runDetail({ steps: [runStep({ uses: 'forge.add_labels', step_id: 'label', preview: { kind: 'comment', body: '', posted: true, labels: ['bug'] } })] }),
      'GET /v1/repositories/r1/labels': () => ({ labels: [{ name: 'bug', color: 'd73a4a', description: '' }] }),
    };
    const member = renderRun(routes, { admin: false });
    expect(await screen.findByText('bug')).toBeInTheDocument();
    expect(member.calls('GET', '/v1/repositories/r1/labels')).toHaveLength(0);
    member.unmount();
    const admin = renderRun(routes);
    await screen.findByText('bug');
    await waitFor(() => expect(admin.calls('GET', '/v1/repositories/r1/labels')).toHaveLength(1));
  });

  it('shows a dry run notice once per step', async () => {
    renderRun({
      'GET /v1/runs/run1': () =>
        runDetail({
          dry_run: true,
          steps: [runStep({ uses: 'forge.comment', step_id: 'say', note: 'Dry run: rendered the comment, nothing was posted.', preview: { kind: 'comment', body: 'Hello', posted: false, notes: ['Dry run: the comment is only shown, nothing was posted.', 'Clipped to 64 KiB.'] } })],
        }),
    });
    expect(await screen.findByText('Nothing was posted')).toBeInTheDocument();
    expect(screen.queryByText(/^Dry run:/)).toBeNull();
    expect(screen.getByText('Clipped to 64 KiB.')).toBeInTheDocument();
  });

  it('links the repository of the run to its settings under Integrations', async () => {
    renderRun({ 'GET /v1/runs/run1': () => runDetail() });
    expect(await screen.findByRole('link', { name: 'oakestra/oakestra' })).toHaveAttribute('href', `/addons/${ADDON_ID}/integrations/repositories/r1`);
  });

  it('retries a failed run and cancels a live one, only in the states the backend allows', async () => {
    const { user, calls, unmount } = renderRun({
      'GET /v1/runs/run1': () => runDetail({ state: 'failed', reason: 'The model did not answer.' }),
      'POST /v1/runs/run1/retry': () => run({ state: 'running' }),
    });
    expect(screen.queryByRole('button', { name: /Cancel run/ })).toBeNull();
    await user.click(await screen.findByRole('button', { name: /Retry run/ }));
    await waitFor(() => expect(calls('POST', '/v1/runs/run1/retry')).toHaveLength(1));
    unmount();

    const live = renderRun({
      'GET /v1/runs/run1': () => runDetail({ state: 'running' }),
      'POST /v1/runs/run1/cancel': () => run({ state: 'cancelled' }),
    });
    expect(screen.queryByRole('button', { name: /Retry run/ })).toBeNull();
    await live.user.click(await screen.findByRole('button', { name: /Cancel run/ }));
    expect(live.calls('POST', '/v1/runs/run1/cancel')).toHaveLength(0);
    await live.user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel run' }));
    await waitFor(() => expect(live.calls('POST', '/v1/runs/run1/cancel')).toHaveLength(1));
  });

  it('offers neither to someone who is not an administrator', async () => {
    renderRun({ 'GET /v1/runs/run1': () => runDetail({ state: 'failed' }) }, { admin: false });
    await screen.findByText('This run failed');
    expect(screen.queryByRole('button', { name: /Retry run/ })).toBeNull();
    expect(screen.queryByRole('button', { name: /Cancel run/ })).toBeNull();
  });
});

const pinned = (): WorkflowDefinition => ({
  name: 'Pull request review',
  repositories: [],
  triggers: [{ command: 'review', on: 'pull' }],
  steps: [
    { id: 'plan', uses: 'agent.run', with: { prompt: 'Plan', output: { summary: 'string', risky: 'boolean' } } },
    { id: 'loop', repeat: { max: 3, steps: [{ id: 'attempt', uses: 'agent.run', with: { prompt: 'Try' } }] } },
    { id: 'fork', branch: { cases: [{ name: 'big', if: { field: 'item.state', is: 'open' }, steps: [{ id: 'inside', uses: 'agent.run', with: { prompt: 'Big' } }] }], else: [{ id: 'other', uses: 'agent.run', with: { prompt: 'Other' } }] } },
  ],
});

const diagramSteps = () => [
  runStep({ id: 'a', path: 'steps[0]', step_id: 'plan', uses: 'agent.run', inputs: { prompt: 'Plan the work for #7' }, outputs: { output: { summary: 'First line of the plan.\nSecond line, <b>not markup</b>.', risky: false } } }),
  runStep({ id: 'b', path: 'steps[1]', step_id: 'loop', kind: 'repeat', uses: undefined }),
  runStep({ id: 'c', path: 'steps[1].repeat.steps[0]', iteration: '0', step_id: 'attempt', uses: 'agent.run', note: 'The first round went fine.' }),
  runStep({ id: 'd', path: 'steps[1].repeat.steps[0]', iteration: '1', step_id: 'attempt', uses: 'agent.run', state: 'failed', error: 'The model gave up.' }),
  runStep({ id: 'e', path: 'steps[2]', step_id: 'fork', kind: 'branch', uses: undefined, outcome: 'else' }),
  runStep({ id: 'f', path: 'steps[2].branch.else[0]', step_id: 'other', uses: 'agent.run', state: 'running' }),
];

describe('RunPage diagram', () => {
  const open = () =>
    renderRun({
      'GET /v1/runs/run1': () => runDetail({ steps: diagramSteps() }),
      'GET /v1/workflows/w1/versions/3': () => ({ version: 3, definition: pinned(), created_by: 'a', created_at: 1 }),
      'GET /v1/workflow-catalog': () => catalogFixture(),
    });

  it('keeps the timeline as the default and shows the same rows on the pinned version, each state by icon and word', async () => {
    const { user, calls } = open();
    expect(await screen.findByRole('list', { name: 'Steps' })).toBeInTheDocument();
    // The timeline reads the pinned version too, for the names of branch cases; the diagram shares the query.
    expect(calls('GET', '/v1/workflows/w1/versions/3')).toHaveLength(1);
    await user.click(screen.getByRole('tab', { name: 'Diagram' }));
    expect(await screen.findByRole('group', { name: 'Agent plan, runs in its own container, Done' })).toHaveTextContent('Done');
    // The last round of the repeat is shown first.
    expect(screen.getByRole('group', { name: 'Agent attempt, runs in its own container, Failed' })).toHaveTextContent('Failed');
    expect(screen.getByRole('group', { name: 'Agent other, runs in its own container, Running' })).toHaveTextContent('Running');
    expect(screen.getByRole('group', { name: 'Agent inside, runs in its own container, Not reached' })).toHaveTextContent('Not reached');
    expect(screen.getByRole('group', { name: 'Repeat loop, Done' })).toHaveTextContent('2x');
    expect(calls('GET', '/v1/workflows/w1/versions/3')).toHaveLength(1);
  });

  it('looks at another round of a repeat and shows the details of the selected step', async () => {
    const { user } = open();
    await user.click(await screen.findByRole('tab', { name: 'Diagram' }));
    const failed = await screen.findByRole('group', { name: 'Agent attempt, runs in its own container, Failed' });
    fireEvent.click(failed);
    expect(await screen.findByText('The model gave up.')).toBeInTheDocument();
    await user.click(screen.getByRole('combobox', { name: 'Round of loop' }));
    await user.click(await screen.findByRole('option', { name: 'Round 1 of 2' }));
    expect(await screen.findByRole('group', { name: 'Agent attempt, runs in its own container, Done' })).toBeInTheDocument();
    expect(await screen.findByText('The first round went fine.')).toBeInTheDocument();
  });

  it('shows the inputs and outputs of the selected step as plain text', async () => {
    const { user } = open();
    await user.click(await screen.findByRole('tab', { name: 'Diagram' }));
    fireEvent.click(await screen.findByRole('group', { name: 'Agent plan, runs in its own container, Done' }));
    const data = await screen.findByRole('group', { name: /^Data of / });
    const summary = within(data).getByText(/First line of the plan\./);
    expect(summary.textContent).toBe('First line of the plan.\nSecond line, <b>not markup</b>.');
    expect(within(data).getByText('false')).toBeInTheDocument();
    expect(within(data).queryByText('Plan the work for #7')).toBeNull();
    await user.click(within(data).getByRole('button', { name: /^Inputs/ }));
    expect(within(data).getByText('Plan the work for #7')).toBeInTheDocument();
  });

  it('opens the output of a step from the edge below it', async () => {
    const { user } = open();
    await user.click(await screen.findByRole('tab', { name: 'Diagram' }));
    await user.click(await screen.findByRole('button', { name: /^Data from .*\(plan\)/ }));
    const pop = await screen.findByRole('dialog', { name: /^Data from .*\(plan\)/ });
    expect(within(pop).getByText(/^Output of /)).toBeInTheDocument();
    expect(within(pop).getByText(/Second line/)).toBeInTheDocument();
    expect(within(pop).queryByRole('textbox', { name: 'Search fields' })).toBeNull();
  });

  it('says which arm a branch took', async () => {
    const { user } = open();
    await user.click(await screen.findByRole('tab', { name: 'Diagram' }));
    fireEvent.click(await screen.findByRole('group', { name: 'If / else fork, Done' }));
    expect(await screen.findByText('Took the else arm')).toBeInTheDocument();
  });
});

describe('a run without a repository or item', () => {
  const bare = (over = {}) => ({ repository_id: '', item: null, ...over });

  it('is listed by its workflow', async () => {
    renderRuns({ 'GET /v1/runs': () => [run(bare({ automatic: true }))] });
    expect(await screen.findByRole('link', { name: 'Pull request review' })).toHaveAttribute('href', `/addons/${ADDON_ID}/runs/run1`);
  });

  it('opens with the workflow and what started it', async () => {
    renderRun({ 'GET /v1/runs/run1': () => runDetail(bare({ automatic: true, started_by: { kind: 'schedule', name: 'schedule.due', trigger: 'nightly' }, steps: [runStep()] })) });
    expect(await screen.findByRole('heading', { level: 1, name: 'Pull request review' })).toBeInTheDocument();
    expect(screen.getByText('Pull request review, started by a schedule (nightly)')).toBeInTheDocument();
    expect(screen.getByText('No issue or pull request')).toBeInTheDocument();
    expect(screen.getByText('None')).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: /Open on/ })).toBeNull();
  });
});
