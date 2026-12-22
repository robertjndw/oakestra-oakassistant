import { createFakeBackend, json, renderInHost, type FakeRoutes } from '@oakestra/dashboard-sdk/testing';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ReactElement } from 'react';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

import { adminMe, memberMe, setupFixture } from '../../../test/fixtures';
import { kitLabel } from '../../lib';
import { AdvancedPage, AutomationPage, CapacityPage, LimitsPage } from './pages';
import { SPECS } from './specs';

function renderSettings(page: ReactElement, stored: Record<string, string>, routes: FakeRoutes = {}, admin = true) {
  const backend = createFakeBackend({
    'GET /v1/me': () => (admin ? adminMe() : memberMe()),
    'GET /v1/setup': () => setupFixture({ oakestra: 'done' }),
    'GET /v1/settings': () => stored,
    'PATCH /v1/settings': ({ body }) => ({ ...stored, ...(body as object) }),
    ...routes,
  });
  const host = renderInHost(page, { addon: { addonId: ADDON_ID }, backend });
  const patches = () => backend.calls.filter((c) => c.method === 'PATCH' && c.path === '/v1/settings');
  return { ...host, backend, patches, user: userEvent.setup() };
}

const save = () => screen.getByRole('button', { name: 'Save changes' });
/** The label of a step type's turns counter, from the kit labels the page itself uses. */
const turns = (kit: string) => `Turns for ${kitLabel(kit).toLowerCase()}`;
/** A segment of a preset field, found inside the field so equal labels ("30 min") stay apart. */
const segment = (field: string, name: string) => within(screen.getByRole('radiogroup', { name: field })).getByRole('radio', { name });
const customInput = (field: string) => screen.queryByRole<HTMLInputElement>('textbox', { name: `${field}: custom value` });

describe('Settings', () => {
  it('links the settings pages as tabs', async () => {
    renderSettings(<CapacityPage />, { max_concurrent_jobs: '2' });
    const tabs = within(await screen.findByRole('navigation', { name: 'Settings sections' }));
    expect(tabs.getByRole('link', { name: 'Capacity' }).getAttribute('href')).toMatch(/\/settings$/);
    expect(tabs.getByRole('link', { name: 'Automation' }).getAttribute('href')).toMatch(/\/settings\/automation$/);
    expect(tabs.getByRole('link', { name: 'Job limits' }).getAttribute('href')).toMatch(/\/settings\/limits$/);
    expect(tabs.getByRole('link', { name: 'Advanced' }).getAttribute('href')).toMatch(/\/settings\/advanced$/);
  });

  it('saves only what changed on its own page', async () => {
    const stored = { max_concurrent_jobs: '2', job_memory_mb: '2048', job_timeout: '30m', job_token_budget: '', job_max_steps: '{}', new_backend_key: 'x' };
    const { user, patches, notify } = renderSettings(<CapacityPage />, stored);
    const jobs = await screen.findByLabelText<HTMLInputElement>('Jobs at the same time');
    expect(screen.getByRole('region', { name: 'Concurrency' })).toContainElement(jobs);
    expect(screen.getByRole('region', { name: 'Resources' })).toContainElement(screen.getByRole('slider', { name: 'Memory per job' }));
    // Other pages' settings, unknown keys included, are not on this one.
    expect(screen.queryByLabelText('New backend key')).toBeNull();
    expect(screen.queryByRole('slider', { name: 'Longest a job may run' })).toBeNull();
    await user.clear(jobs);
    await user.type(jobs, '3');
    expect(screen.getByText(/ask Oakestra for 6 GB of memory together/)).toBeInTheDocument();
    expect(screen.getByText('1 unsaved change')).toBeInTheDocument();
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({ max_concurrent_jobs: '3' });
    await waitFor(() => expect(notify.calls).toEqual([{ level: 'success', message: 'Settings saved' }]));
  });

  it('does not ask for a feature list on any page', async () => {
    const { backend } = renderSettings(<AutomationPage />, { default_poll_interval: '1m0s', max_auto_runs_per_repo: '20', max_auto_runs_per_author_hour: '10' });
    const poll = await screen.findByRole('slider', { name: 'Default time between checks' });
    expect(screen.getByRole('region', { name: 'Polling' })).toContainElement(poll);
    expect(screen.getByRole('region', { name: 'Automatic runs' })).toContainElement(screen.getByLabelText('Automatic runs per person and hour'));
    expect(backend.calls.some((c) => c.path === '/v1/features')).toBe(false);
  });

  it('names the automatic caps by the runs the engine counts, and says what a job is', async () => {
    renderSettings(<AutomationPage />, { max_auto_runs_per_repo: '20', max_auto_runs_per_author_hour: '10' });
    expect(await screen.findByRole('slider', { name: 'Automatic runs at once per repository' })).toBeInTheDocument();
    expect(screen.getByText(/Runs waiting for something do not count/)).toBeInTheDocument();
    expect(screen.queryByText(/Automatic jobs/)).toBeNull();
    expect(screen.getByText(/A job is the container one agent step runs in/)).toBeInTheDocument();
    expect(SPECS.max_auto_runs_per_repo).toMatchObject({ min: 1, max: 1000, def: 20, unit: 'runs' });
    expect(SPECS.max_auto_runs_per_author_hour).toMatchObject({ min: 1, max: 1000, def: 10, unit: 'runs' });
  });

  it('offers a cap on automatic runs per workflow, from 1 to 1000, default 10', async () => {
    const { user, patches } = renderSettings(<AutomationPage />, { max_auto_runs_per_workflow: '10' });
    const field = await screen.findByLabelText<HTMLInputElement>('Automatic runs at once per workflow');
    expect(screen.getByRole('region', { name: 'Automatic runs' })).toContainElement(field);
    expect(field.value).toBe('10');
    await user.clear(field);
    await user.type(field, '25');
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({ max_auto_runs_per_workflow: '25' });
    // The backend's bounds are the spec's, so a counter cannot offer more.
    expect(SPECS.max_auto_runs_per_workflow).toMatchObject({ min: 1, max: 1000, def: 10 });
  });

  it('offers a turns counter for agent steps with its default of 80', async () => {
    renderSettings(<LimitsPage />, { job_max_steps: '{}' });
    const agent = await screen.findByLabelText<HTMLInputElement>(turns('agent'));
    expect(agent.value).toBe('80');
    expect(screen.getByLabelText<HTMLInputElement>(turns('fix')).value).toBe('100');
  });

  it('keeps the job image and keys it does not know on the advanced page', async () => {
    const { user, patches } = renderSettings(<AdvancedPage />, { max_concurrent_jobs: '2', runner_image: 'ghcr.io/x/runner:1', runner_image_overrides: '{}', new_backend_key: 'x' });
    const image = await screen.findByLabelText<HTMLInputElement>('Job container image');
    expect(screen.getByRole('region', { name: 'Job container' })).toContainElement(image);
    const unknown = screen.getByLabelText<HTMLInputElement>('New backend key');
    expect(screen.getByRole('region', { name: 'Other' })).toContainElement(unknown);
    expect(unknown.value).toBe('x');
    expect(screen.queryByLabelText('Jobs at the same time')).toBeNull();
    await user.clear(unknown);
    await user.type(unknown, 'y');
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({ new_backend_key: 'y' });
  });

  it('says so when the backend has none of the settings of a page', async () => {
    renderSettings(<AdvancedPage />, { max_concurrent_jobs: '2' });
    expect(await screen.findByText('Nothing to set here')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Save changes' })).toBeNull();
  });

  it('offers one turns counter per step type and sends only the values off their default', async () => {
    const { user, patches } = renderSettings(<LimitsPage />, { job_max_steps: '{"triage":40}', job_token_budget: '' });
    const review = await screen.findByLabelText<HTMLInputElement>(turns('review'));
    const triage = screen.getByLabelText<HTMLInputElement>(turns('triage'));
    expect(review.value).toBe('80');
    expect(triage.value).toBe('40');
    expect(screen.getByRole('region', { name: 'Turns and tokens' })).toContainElement(review);
    // At its default a value offers no reset.
    expect(screen.queryByRole('button', { name: 'Reset to default (80 turns)' })).toBeNull();

    await user.clear(review);
    await user.type(review, '120');
    await user.click(screen.getByRole('button', { name: 'Reset to default (25 turns)' }));
    expect(triage.value).toBe('25');
    expect(screen.getByText('2 unsaved changes')).toBeInTheDocument();
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({ job_max_steps: '{"review":120}' });
  });

  it('sends an empty map when every counter is back at its default', async () => {
    const { user, patches } = renderSettings(<LimitsPage />, { job_max_steps: '{"review":120}' });
    const review = await screen.findByLabelText<HTMLInputElement>(turns('review'));
    await user.click(screen.getByRole('button', { name: 'Reset to default (80 turns)' }));
    expect(review.value).toBe('80');
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({ job_max_steps: '{}' });
  });

  it('keeps the values within the bounds of the backend before sending anything', async () => {
    const capacity = renderSettings(<CapacityPage />, { max_concurrent_jobs: '2' });
    const jobs = await screen.findByLabelText('Jobs at the same time');
    await capacity.user.clear(jobs);
    await capacity.user.type(jobs, '0');
    await capacity.user.click(save());
    expect(await screen.findByText('At least 1 job.')).toBeInTheDocument();
    expect(jobs).toHaveAttribute('aria-invalid', 'true');
    expect(capacity.patches()).toHaveLength(0);
    capacity.unmount();

    const limits = renderSettings(<LimitsPage />, { job_max_steps: '{}' });
    const review = await screen.findByLabelText(turns('review'));
    await limits.user.clear(review);
    await limits.user.type(review, '501');
    await limits.user.click(save());
    expect(await screen.findByText('At most 500 turns.')).toBeInTheDocument();
    expect(limits.patches()).toHaveLength(0);
  });

  it('offers the usual token ceilings with Automatic first, and sends "" to go back to it', async () => {
    const { user, patches } = renderSettings(<LimitsPage />, { job_token_budget: '250000', job_max_steps: '{}' });
    expect(await screen.findByRole('radiogroup', { name: 'Token ceiling' })).toBeInTheDocument();
    // A stored value that is no preset opens on Custom.
    expect(segment('Token ceiling', 'Custom')).toBeChecked();
    expect(customInput('Token ceiling')?.value).toBe('250,000');
    await user.click(segment('Token ceiling', 'Automatic'));
    expect(customInput('Token ceiling')).toBeNull();
    expect(screen.getByText('1 unsaved change')).toBeInTheDocument();
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({ job_token_budget: '' });
  });

  it('sets an exact token ceiling from automatic, in the short form people type', async () => {
    const { user, patches } = renderSettings(<LimitsPage />, { job_token_budget: '', job_max_steps: '{}' });
    expect(await screen.findByRole('radiogroup', { name: 'Token ceiling' })).toBeInTheDocument();
    expect(segment('Token ceiling', 'Automatic')).toBeChecked();
    expect(screen.getByText('No unsaved changes')).toBeInTheDocument();
    await user.click(segment('Token ceiling', 'Custom'));
    // Nothing to start from yet, so an empty Custom is refused rather than saved as Automatic.
    await user.click(save());
    expect(await screen.findByText('Enter a number of tokens, such as 2M.')).toBeInTheDocument();
    expect(patches()).toHaveLength(0);
    await user.type(customInput('Token ceiling')!, '2.5M');
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({ job_token_budget: '2500000' });
  });

  it('saves a preset with one click', async () => {
    const { user, patches } = renderSettings(<LimitsPage />, { job_token_budget: '', job_max_steps: '{}' });
    await user.click(await screen.findByRole('radio', { name: '10M' }));
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({ job_token_budget: '10000000' });
  });

  it('counts "1m0s" as the stored default and names the default the stops do not mark', async () => {
    renderSettings(<AutomationPage />, { default_poll_interval: '1m0s' });
    const poll = await screen.findByRole('slider', { name: 'Default time between checks' });
    expect(poll).toHaveAttribute('aria-valuetext', '1 min');
    expect(screen.getByText(/The default is 1 min\./)).toBeInTheDocument();
    expect(screen.getByText('No unsaved changes')).toBeInTheDocument();
  });

  it('keeps a stored value between two stops until the thumb moves', async () => {
    const { user, patches } = renderSettings(<CapacityPage />, { job_memory_mb: '3000' });
    const memory = await screen.findByRole('slider', { name: 'Memory per job' });
    expect(memory).toHaveAttribute('aria-valuetext', '3,000 MB');
    expect(screen.getByText('No unsaved changes')).toBeInTheDocument();
    memory.focus();
    await user.keyboard('{ArrowLeft}');
    expect(memory).toHaveAttribute('aria-valuetext', '1 GB');
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({ job_memory_mb: '1024' });
  });

  it('moves durations along their stops and sends only its own keys', async () => {
    const { user, patches } = renderSettings(<LimitsPage />, { max_concurrent_jobs: '2', default_poll_interval: '1m', job_timeout: '30m', job_launch_timeout: '10m0s' });
    const timeout = await screen.findByRole('slider', { name: 'Longest a job may run' });
    expect(screen.getByRole('region', { name: 'Time' })).toContainElement(timeout);
    expect(timeout).toHaveAttribute('aria-valuetext', '30 min');
    timeout.focus();
    await user.keyboard('{ArrowRight}{ArrowRight}');
    expect(timeout).toHaveAttribute('aria-valuetext', '2 h');
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({ job_timeout: '2h' });
  });

  it('discards unsaved edits', async () => {
    const { user, patches } = renderSettings(<LimitsPage />, { job_timeout: '30m', job_max_steps: '{}' });
    const timeout = await screen.findByRole('slider', { name: 'Longest a job may run' });
    timeout.focus();
    await user.keyboard('{ArrowRight}');
    expect(screen.getByText('1 unsaved change')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Discard' }));
    await waitFor(() => expect(timeout).toHaveAttribute('aria-valuetext', '30 min'));
    expect(save()).toBeDisabled();
    expect(patches()).toHaveLength(0);
  });

  it('puts a backend validation error at its field and toasts nothing', async () => {
    const { user, notify } = renderSettings(
      <CapacityPage />,
      { max_concurrent_jobs: '2' },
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

  it('puts a turns error at the first counter and any other failure above the form', async () => {
    const { user, backend } = renderSettings(
      <LimitsPage />,
      { job_max_steps: '{}' },
      { 'PATCH /v1/settings': () => json({ error: { code: 'unprocessable', message: 'job_max_steps: review must be at least 5' } }, { status: 422 }) },
    );
    const review = await screen.findByLabelText(turns('review'));
    await user.clear(review);
    await user.type(review, '90');
    await user.click(save());
    expect(await screen.findByText('review must be at least 5')).toBeInTheDocument();
    expect(review).toHaveAttribute('aria-invalid', 'true');

    backend.use({ 'PATCH /v1/settings': () => json({ error: { code: 'internal', message: 'database is locked' } }, { status: 500 }) });
    await user.click(save());
    const alert = await screen.findByText('Could not save the settings');
    expect(within(alert.closest('[role="alert"]') as HTMLElement).getByText('database is locked')).toBeInTheDocument();
  });

  it('shows the values as text to someone who is not an administrator', async () => {
    renderSettings(<CapacityPage />, { max_concurrent_jobs: '2' }, {}, false);
    expect(await screen.findByText('Only an administrator can change the settings.')).toBeInTheDocument();
    expect(screen.getByText('2 jobs')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Save changes' })).toBeNull();
  });
});
