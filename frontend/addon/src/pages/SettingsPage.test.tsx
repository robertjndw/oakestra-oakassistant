import { createFakeBackend, json, renderInHost, type FakeRoutes } from '@oakestra/dashboard-sdk/testing';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

import { adminMe, features, memberMe, setupFixture } from '../../test/fixtures';
import { SettingsPage } from './SettingsPage';

function renderSettings(stored: Record<string, string>, routes: FakeRoutes = {}, admin = true) {
  const backend = createFakeBackend({
    'GET /v1/me': () => (admin ? adminMe() : memberMe()),
    'GET /v1/features': features,
    'GET /v1/setup': () => setupFixture({ oakestra: 'done' }),
    'GET /v1/settings': () => stored,
    'PATCH /v1/settings': ({ body }) => ({ ...stored, ...(body as object) }),
    ...routes,
  });
  const host = renderInHost(<SettingsPage />, { addon: { addonId: ADDON_ID }, backend });
  const patches = () => backend.calls.filter((c) => c.method === 'PATCH' && c.path === '/v1/settings');
  return { ...host, backend, patches, user: userEvent.setup() };
}

const save = () => screen.getByRole('button', { name: 'Save changes' });

describe('SettingsPage', () => {
  it('saves only what changed, and keeps keys it does not know editable', async () => {
    const { user, patches, notify } = renderSettings({ max_concurrent_jobs: '2', job_memory_mb: '2048', job_token_budget: '', job_max_steps: '{}', new_backend_key: 'x' });
    expect((await screen.findByLabelText<HTMLInputElement>('New backend key')).value).toBe('x');
    const jobs = screen.getByLabelText<HTMLInputElement>('Jobs at the same time');
    await user.clear(jobs);
    await user.type(jobs, '3');
    expect(screen.getByText(/ask Oakestra for 6 GB of memory together/)).toBeInTheDocument();
    expect(screen.getByText('1 unsaved change')).toBeInTheDocument();
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({ max_concurrent_jobs: '3' });
    await waitFor(() => expect(notify.calls).toEqual([{ level: 'success', message: 'Settings saved' }]));
  });

  it('groups the settings into sections and keeps the rare ones collapsed', async () => {
    renderSettings({ max_concurrent_jobs: '2', job_timeout: '30m', runner_image: 'ghcr.io/x/runner:1', new_backend_key: 'x' });
    const jobs = await screen.findByLabelText('Jobs at the same time');
    expect(screen.getByRole('region', { name: 'Capacity' })).toContainElement(jobs);
    expect(screen.getByRole('region', { name: 'Limits per job' })).toContainElement(screen.getByLabelText('Longest a job may run'));
    expect(screen.getByRole('region', { name: 'Other' })).toContainElement(screen.getByLabelText('New backend key'));
    // The image section says what it holds while it is closed.
    expect(screen.getByRole('button', { name: /Job container/ })).toHaveAttribute('aria-expanded', 'false');
    expect(screen.getByText('Custom image')).toBeInTheDocument();
  });

  it('offers one steps counter per feature and sends only the values off their default', async () => {
    const { user, patches } = renderSettings({ job_max_steps: '{"issue_triage":40}', job_token_budget: '' });
    const review = await screen.findByLabelText<HTMLInputElement>('Steps for pull request review');
    const triage = screen.getByLabelText<HTMLInputElement>('Steps for issue triage');
    expect(review.value).toBe('80');
    expect(triage.value).toBe('40');
    expect(screen.getByRole('region', { name: 'Limits per job' })).toContainElement(review);
    // At its default a value offers no reset.
    expect(screen.queryByRole('button', { name: 'Reset to default (80 steps)' })).toBeNull();

    await user.clear(review);
    await user.type(review, '120');
    await user.click(screen.getByRole('button', { name: 'Reset to default (25 steps)' }));
    expect(triage.value).toBe('25');
    expect(screen.getByText('2 unsaved changes')).toBeInTheDocument();
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({ job_max_steps: '{"pr_review":120}' });
  });

  it('sends an empty map when every counter is back at its default', async () => {
    const { user, patches } = renderSettings({ job_max_steps: '{"pr_review":120}' });
    const review = await screen.findByLabelText<HTMLInputElement>('Steps for pull request review');
    await user.click(screen.getByRole('button', { name: 'Reset to default (80 steps)' }));
    expect(review.value).toBe('80');
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({ job_max_steps: '{}' });
  });

  it('keeps the values within the bounds of the backend before sending anything', async () => {
    const { user, patches } = renderSettings({ max_concurrent_jobs: '2', job_max_steps: '{}' });
    const jobs = await screen.findByLabelText('Jobs at the same time');
    await user.clear(jobs);
    await user.type(jobs, '0');
    const review = screen.getByLabelText('Steps for pull request review');
    await user.clear(review);
    await user.type(review, '501');
    await user.click(save());
    expect(await screen.findByText('At least 1 job.')).toBeInTheDocument();
    expect(screen.getByText('At most 500 steps.')).toBeInTheDocument();
    expect(jobs).toHaveAttribute('aria-invalid', 'true');
    expect(patches()).toHaveLength(0);
  });

  it('shows an empty token ceiling as automatic and sends "" to go back to it', async () => {
    const { user, patches } = renderSettings({ job_token_budget: '250000', job_max_steps: '{}' });
    const ceiling = await screen.findByLabelText<HTMLInputElement>('Token ceiling');
    expect(ceiling.value).toBe('250000');
    await user.click(screen.getByRole('button', { name: 'Reset to default (Automatic)' }));
    expect(ceiling.value).toBe('');
    expect(ceiling.placeholder).toBe('Automatic');
    expect(screen.getByText('1 unsaved change')).toBeInTheDocument();
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({ job_token_budget: '' });
  });

  it('sets an exact token ceiling from automatic', async () => {
    const { user, patches } = renderSettings({ job_token_budget: '', job_max_steps: '{}' });
    const ceiling = await screen.findByLabelText('Token ceiling');
    expect(screen.getByText('No unsaved changes')).toBeInTheDocument();
    await user.type(ceiling, '2000000');
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({ job_token_budget: '2000000' });
  });

  it('edits durations in seconds and minutes, and counts "1m0s" as the stored default', async () => {
    const { user, patches } = renderSettings({ job_memory_mb: '3000', default_poll_interval: '1m0s', job_timeout: '30m' });
    expect((await screen.findByLabelText<HTMLInputElement>('Default time between checks')).value).toBe('60');
    expect(screen.queryByRole('button', { name: 'Reset to default (60 seconds)' })).toBeNull();
    const timeout = screen.getByLabelText<HTMLInputElement>('Longest a job may run');
    expect(timeout.value).toBe('30');
    await user.clear(timeout);
    await user.type(timeout, '90');
    await user.click(screen.getByRole('button', { name: 'Reset to default (2,048 MB)' }));
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({ job_memory_mb: '2048', job_timeout: '1h30m' });
  });

  it('discards unsaved edits', async () => {
    const { user, patches } = renderSettings({ max_concurrent_jobs: '2', job_timeout: '30m' });
    const field = await screen.findByLabelText<HTMLInputElement>('Longest a job may run');
    await user.clear(field);
    await user.type(field, '120');
    expect(screen.getByText('1 unsaved change')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Discard' }));
    expect(field.value).toBe('30');
    expect(save()).toBeDisabled();
    expect(patches()).toHaveLength(0);
  });

  it('puts a backend validation error at its field and toasts nothing', async () => {
    const { user, notify } = renderSettings(
      { max_concurrent_jobs: '2', job_max_steps: '{}' },
      {
        'PATCH /v1/settings': () =>
          json({ error: { code: 'unprocessable', message: 'max_concurrent_jobs: must be a whole number between 1 and 64' } }, { status: 422 }),
      },
    );
    const field = await screen.findByLabelText('Jobs at the same time');
    await user.clear(field);
    await user.type(field, '9');
    await user.click(save());
    expect(await screen.findByText('must be a whole number between 1 and 64')).toBeInTheDocument();
    expect(field).toHaveAttribute('aria-invalid', 'true');
    expect(screen.queryByText('Could not save the settings')).toBeNull();
    expect(notify.calls).toEqual([]);
  });

  it('puts a steps error at the first counter and any other failure above the form', async () => {
    const { user, backend } = renderSettings(
      { job_max_steps: '{}' },
      { 'PATCH /v1/settings': () => json({ error: { code: 'unprocessable', message: 'job_max_steps: pr_review must be at least 5' } }, { status: 422 }) },
    );
    const review = await screen.findByLabelText('Steps for pull request review');
    await user.clear(review);
    await user.type(review, '90');
    await user.click(save());
    expect(await screen.findByText('pr_review must be at least 5')).toBeInTheDocument();
    expect(review).toHaveAttribute('aria-invalid', 'true');

    backend.use({ 'PATCH /v1/settings': () => json({ error: { code: 'internal', message: 'database is locked' } }, { status: 500 }) });
    await user.click(save());
    const alert = await screen.findByText('Could not save the settings');
    expect(within(alert.closest('[role="alert"]') as HTMLElement).getByText('database is locked')).toBeInTheDocument();
  });

  it('shows the values as text to someone who is not an administrator', async () => {
    renderSettings({ max_concurrent_jobs: '2' }, {}, false);
    expect(await screen.findByText('Only an administrator can change the settings.')).toBeInTheDocument();
    expect(screen.getByText('2 jobs')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Save changes' })).toBeNull();
  });
});
