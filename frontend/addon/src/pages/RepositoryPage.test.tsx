import { PageChromeProvider, TooltipProvider } from '@oakestra/ui';
import { createFakeBackend, json, renderInHost, type FakeRouteHandler, type FakeRoutes } from '@oakestra/dashboard-sdk/testing';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ComponentProps } from 'react';
import { NavLink } from 'react-router';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

import type { Repository } from '../api';
import { adminMe, backfillPlan, decisionModel, endpoint, features, job, memberMe, repository, setupFixture, triageOutcomes } from '../../test/fixtures';
import { RepositoryPage } from './RepositoryPage';

// The test host lends no router link to page components (the shell does), so page links get one here.
function RouterLink({ href, ...props }: ComponentProps<'a'> & { href: string; end?: boolean }) {
  return <NavLink to={href} {...props} />;
}

function renderRepository(routes: FakeRoutes, { tab, admin = true }: { tab?: string; admin?: boolean } = {}) {
  const backend = createFakeBackend({
    'GET /v1/me': () => (admin ? adminMe() : memberMe()),
    'GET /v1/features': features,
    'GET /v1/setup': () => setupFixture({ oakestra: 'done' }, {}),
    'GET /v1/llm-endpoints': () => [endpoint()],
    'GET /v1/jobs': () => [],
    'PATCH /v1/repositories/r1': () => repository(),
    ...routes,
  });
  const host = renderInHost(
    // The shell provides the tooltip provider; the test host does not.
    <TooltipProvider>
      <PageChromeProvider Link={RouterLink}>
        <RepositoryPage />
      </PageChromeProvider>
    </TooltipProvider>,
    {
      addon: { addonId: ADDON_ID },
      backend,
      path: `/addons/${ADDON_ID}/repositories/:repositoryId`,
      route: `/addons/${ADDON_ID}/repositories/r1${tab ? `?tab=${tab}` : ''}`,
    },
  );
  const patches = () => backend.calls.filter((c) => c.method === 'PATCH' && c.path === '/v1/repositories/r1');
  return { ...host, backend, patches, user: userEvent.setup() };
}

const withRepository = (over: Partial<Repository> = {}): FakeRoutes => ({ 'GET /v1/repositories': () => [repository(over)] });
const save = () => screen.getByRole('button', { name: 'Save changes' });
const section = (name: string) => screen.findByRole('region', { name });
/** Opens a collapsed group of options, whose header also carries its summary. */
const openGroup = async (user: ReturnType<typeof userEvent.setup>, scope: HTMLElement, title: string) => {
  const trigger = within(scope).getByRole('button', { name: new RegExp(`^${title}`) });
  if (trigger.getAttribute('aria-expanded') !== 'true') await user.click(trigger);
  return trigger;
};

describe('RepositoryPage', () => {
  it('names the repository, its state and its last problem', async () => {
    renderRepository(withRepository({ last_error: 'GitHub rejected the token.' }));
    expect(await screen.findByRole('heading', { level: 1, name: 'oakestra/oakestra' })).toBeInTheDocument();
    expect(screen.getByText('Problem')).toBeInTheDocument();
    expect(screen.getByText('GitHub rejected the token.')).toBeInTheDocument();
  });

  it('says so when there is no repository with this id', async () => {
    renderRepository({ 'GET /v1/repositories': () => [] });
    expect(await screen.findByText('Repository not found')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Back to repositories' })).toHaveAttribute('href', `/addons/${ADDON_ID}/repositories`);
  });

  it('keeps every feature option collapsed below its mode until asked for', async () => {
    renderRepository(withRepository());
    const review = await section('Pull request review');
    expect(within(review).getByRole('radio', { name: 'Suggest' })).toHaveAttribute('aria-checked', 'true');
    expect(within(review).getByRole('button', { name: /^Review/ })).toHaveAttribute('aria-expanded', 'false');
    expect(within(review).getByRole('button', { name: /^Templates/ })).toHaveAttribute('aria-expanded', 'false');
    expect(screen.getByRole('button', { name: /^Placement/ })).toHaveAttribute('aria-expanded', 'false');
    expect(screen.getByText('Oakestra chooses')).toBeInTheDocument();
    // Reproduction commands only appear once reproducing is switched on.
    expect(screen.queryByLabelText('Setup command')).toBeNull();
  });

  it('shows the activity on its own tab, and keeps a draft while looking at it', async () => {
    const { user } = renderRepository({
      ...withRepository(),
      'GET /v1/jobs': () => [],
    });
    const notes = await screen.findByLabelText('Notes for the assistant');
    await user.type(notes, 'x');
    await user.click(screen.getByRole('tab', { name: 'Activity' }));
    expect(await screen.findByText('No jobs yet')).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Activity' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByRole('tab', { name: 'Settings' })).toHaveAttribute('aria-selected', 'false');
    await user.click(screen.getByRole('tab', { name: 'Settings' }));
    expect(screen.getByLabelText('Notes for the assistant')).toHaveValue('x');
  });

  it('shows the settings as text to someone who is not an administrator', async () => {
    renderRepository(withRepository(), { admin: false });
    expect(await screen.findByText('Only an administrator can change these settings.')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Save changes' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Run now' })).toBeNull();
  });
});

describe('triage depth', () => {
  const openTriage = async (endpoints: unknown[]) => {
    const host = renderRepository({
      'GET /v1/llm-endpoints': () => endpoints,
      ...withRepository({ features: { pr_review: { mode: 'suggest', options: {} }, issue_triage: { mode: 'suggest', options: {} } } }),
    });
    return { ...host, triage: await section('Issue triage') };
  };

  it('disables Fast without a decision model and says what runs instead', async () => {
    const { triage } = await openTriage([endpoint()]);
    expect(within(triage).getByRole('radio', { name: 'Fast' })).toBeDisabled();
    expect(within(triage).getByRole('radio', { name: 'Thorough' })).toHaveAttribute('aria-checked', 'true');
    expect(within(triage).getByTestId('depth-engine').textContent).toContain('Runs: Thorough. No decision model is set up, so Fast is not available yet. Set one up');
    expect(within(triage).getByRole('link', { name: 'Set one up' })).toBeInTheDocument();
    expect(within(triage).getByText(/Your language model reads the code/)).toBeInTheDocument();
  });

  it('runs Fast with the decision model and sends depth only when it differs from the default', async () => {
    const { triage, user, patches } = await openTriage([endpoint(), decisionModel()]);
    await waitFor(() => expect(within(triage).getByTestId('depth-engine').textContent).toBe('Runs: Fast, with decision model judge.'));
    await user.click(within(triage).getByRole('radio', { name: 'Thorough' }));
    expect(within(triage).getByTestId('depth-engine').textContent).toBe('Runs: Thorough. Labels and type still come from judge first.');
    // Depth is a choice next to the mode, not a text box among the options.
    expect(within(triage).queryByRole('textbox', { name: 'Depth' })).toBeNull();
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    const body = patches()[0]?.body as { features: Record<string, unknown> };
    expect(body.features.issue_triage).toEqual({ mode: 'suggest', options: { depth: 'thorough' } });
  });
});

describe('feature options', () => {
  const open = async (routes: FakeRoutes = {}) => {
    const host = renderRepository({
      ...withRepository({
        features: { pr_review: { mode: 'suggest', options: {} }, issue_triage: { mode: 'apply', options: { min_confidence: 0.9 } } },
      }),
      ...routes,
    });
    const triage = await section('Issue triage');
    return { ...host, triage, review: await section('Pull request review') };
  };

  it('shows the stored value or else the default, and says in the closed header what differs', async () => {
    const { user, triage, review } = await open();
    expect(within(triage).getByRole('button', { name: /^Changes in Apply mode/ })).toHaveTextContent('1 change from the defaults');
    expect(within(triage).getByRole('button', { name: /^Labels/ })).toHaveTextContent('Defaults');
    await openGroup(user, triage, 'Changes in Apply mode');
    await openGroup(user, triage, 'Labels');
    expect(within(triage).getByLabelText('Minimum confidence')).toHaveValue(0.9);
    expect(within(triage).getByLabelText('Most labels per issue')).toHaveValue(3);
    expect(within(triage).getByText(/0\.7 means 70 percent/)).toBeInTheDocument();
    await openGroup(user, review, 'Review');
    expect(within(review).getByRole('switch', { name: 'Allow "Request changes"' })).toHaveAttribute('aria-checked', 'true');
  });

  it('sends the options of the changed feature only, and only the keys off their default', async () => {
    const { user, triage, patches } = await open();
    await openGroup(user, triage, 'Labels');
    const max = within(triage).getByLabelText('Most labels per issue');
    await user.clear(max);
    await user.type(max, '5');
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toEqual({
      features: {
        pr_review: { mode: 'suggest' },
        issue_triage: { mode: 'apply', options: { max_labels: 5, min_confidence: 0.9 } },
      },
      poll_interval_seconds: null,
      llm_endpoint_id: '',
      model: '',
      reproduction_enabled: false,
      setup_command: '',
      test_command: '',
      agent_notes: '',
      placement_cluster: '',
      placement_node: '',
    });
  });

  it('edits label instructions as rows and sends the map', async () => {
    const { user, triage, patches } = await open();
    await openGroup(user, triage, 'Labels');
    await user.click(within(triage).getByRole('button', { name: 'Add label' }));
    await user.type(within(triage).getByLabelText('Label name 1'), 'docs');
    await user.type(within(triage).getByLabelText('Instruction for label 1'), 'Only for README changes');
    await user.click(within(triage).getByRole('button', { name: 'Add label' }));
    await user.type(within(triage).getByLabelText('Label name 2'), 'perf');
    await user.click(within(triage).getByRole('button', { name: 'Remove label 2' }));
    expect(within(triage).queryByLabelText('Label name 2')).toBeNull();
    await openGroup(user, triage, 'Changes in Apply mode');
    await user.type(within(triage).getByLabelText('Label for bugs that lack information'), 'needs-info');
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    const body = patches()[0]?.body as { features: Record<string, unknown> };
    expect(body.features.issue_triage).toEqual({
      mode: 'apply',
      options: { label_instructions: { docs: 'Only for README changes' }, needs_info_label: 'needs-info', min_confidence: 0.9 },
    });
  });

  it('refuses both an allow list and a deny list before sending anything', async () => {
    const { user, triage, patches } = await open();
    await openGroup(user, triage, 'Labels');
    const row = (label: string) => within(within(triage).getByText(label).closest('[data-slot="setting-row"]') as HTMLElement);
    await user.click(row('Only these labels').getByText('Add label'));
    await user.type(row('Only these labels').getByLabelText('label 1'), 'bug');
    await user.click(row('Never these labels').getByText('Add label'));
    await user.type(row('Never these labels').getByLabelText('label 1'), 'wontfix');
    await user.click(save());
    expect(await within(triage).findByText('Use either the allow list or the deny list, not both.')).toBeInTheDocument();
    expect(patches()).toHaveLength(0);
  });

  it('sends the triage comment setting when it is off its default', async () => {
    const { user, triage, patches } = await open();
    await openGroup(user, triage, 'Changes in Apply mode');
    expect(within(triage).getByText(/Only when needed posts it for duplicates/)).toBeInTheDocument();
    await user.click(within(triage).getByRole('combobox', { name: 'Triage comment' }));
    await user.click(await screen.findByRole('option', { name: 'Only when needed' }));
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    const body = patches()[0]?.body as { features: Record<string, unknown> };
    expect(body.features.issue_triage).toEqual({ mode: 'apply', options: { comment: 'when_needed', min_confidence: 0.9 } });
  });

  it('shows stored label instructions and stops adding rows at the limit', async () => {
    const many = Object.fromEntries(Array.from({ length: 100 }, (_, i) => [`l${i}`, 'x']));
    const { user, triage } = await open(withRepository({ features: { issue_triage: { mode: 'apply', options: { label_instructions: many } } } }));
    expect(within(triage).getByRole('button', { name: /^Labels/ })).toHaveTextContent('1 change from the defaults');
    await openGroup(user, triage, 'Labels');
    expect(within(triage).getByLabelText('Label name 1')).toHaveValue('l0');
    expect(within(triage).getByRole('button', { name: 'Add label' })).toBeDisabled();
  });

  it('resets to the defaults with null', async () => {
    const { user, triage, patches } = await open();
    await user.click(within(triage).getByRole('button', { name: 'Reset to defaults' }));
    await openGroup(user, triage, 'Changes in Apply mode');
    expect(within(triage).getByLabelText('Minimum confidence')).toHaveValue(0.7);
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    const body = patches()[0]?.body as { features: Record<string, unknown> };
    expect(body.features.issue_triage).toEqual({ mode: 'apply', options: null });
    expect(body.features.pr_review).toEqual({ mode: 'suggest' });
  });

  it('sends review instructions and severity only while they differ from the defaults', async () => {
    const { user, review, patches } = await open();
    await openGroup(user, review, 'Review');
    await user.type(within(review).getByLabelText('Review instructions'), 'Answer in German');
    await user.click(within(review).getByRole('combobox', { name: 'Inline comments from severity' }));
    await user.click(await screen.findByRole('option', { name: 'Major' }));
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    const body = patches()[0]?.body as { features: Record<string, unknown> };
    expect(body.features.pr_review).toEqual({ mode: 'suggest', options: { instructions: 'Answer in German', inline_min_severity: 'major' } });
  });

  it('stops sending review instructions and severity once they are back at the defaults', async () => {
    const { user, review, patches } = await open(
      withRepository({ features: { pr_review: { mode: 'suggest', options: { instructions: 'Be brief', inline_min_severity: 'major' } } } }),
    );
    await openGroup(user, review, 'Review');
    await user.clear(within(review).getByLabelText('Review instructions'));
    await user.click(within(review).getByRole('combobox', { name: 'Inline comments from severity' }));
    await user.click(await screen.findByRole('option', { name: 'Minor' }));
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    const body = patches()[0]?.body as { features: Record<string, unknown> };
    expect(body.features.pr_review).toEqual({ mode: 'suggest', options: null });
  });

  it('shows a 422 about the options at that feature, not above the form, and toasts nothing', async () => {
    const { user, triage, review, notify } = await open({
      'PATCH /v1/repositories/r1': () =>
        json(
          { error: { code: 'invalid', message: 'features.issue_triage.options: label_allowlist and label_denylist cannot both be set; use one of them' } },
          { status: 422 },
        ),
    });
    await user.type(screen.getByLabelText('Notes for the assistant'), 'x');
    await user.click(save());
    expect(await within(triage).findByText(/cannot both be set/)).toBeInTheDocument();
    expect(within(review).queryByText(/cannot both be set/)).toBeNull();
    expect(screen.queryByText('Could not save the repository')).toBeNull();
    expect(notify.calls).toEqual([]);
  });

  it('puts a field error at its field, and any other failure above the form', async () => {
    const { user, backend } = await open({
      'PATCH /v1/repositories/r1': () => json({ error: { code: 'invalid', message: 'model: unknown model "gpt-9"' } }, { status: 422 }),
    });
    const model = screen.getByLabelText('Model');
    await user.type(model, 'gpt-9');
    await user.click(save());
    expect(await screen.findByText('unknown model "gpt-9"')).toBeInTheDocument();
    expect(model).toHaveAttribute('aria-invalid', 'true');

    backend.use({ 'PATCH /v1/repositories/r1': () => json({ error: { code: 'internal', message: 'database is locked' } }, { status: 500 }) });
    await user.click(save());
    expect(await screen.findByText('Could not save the repository')).toBeInTheDocument();
    expect(screen.getByText('database is locked')).toBeInTheDocument();
  });

  it('checks the polling interval before sending', async () => {
    const { user, patches } = await open();
    const group = screen.getByRole('radiogroup', { name: 'Time between checks' });
    expect(within(group).getByRole('radio', { name: 'Default' })).toBeChecked();
    await user.click(within(group).getByRole('radio', { name: 'Custom' }));
    await user.type(screen.getByRole('textbox', { name: 'Time between checks: custom value' }), '5');
    await user.click(save());
    expect(await screen.findByText('At least 15 seconds. Choose Default to use the one from the settings.')).toBeInTheDocument();
    expect(patches()).toHaveLength(0);

    await user.click(within(group).getByRole('radio', { name: '5 min' }));
    await user.click(save());
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]?.body).toMatchObject({ poll_interval_seconds: 300 });
  });

  it('counts unsaved changes, and Discard puts the stored values back', async () => {
    const { user, triage } = await open();
    expect(save()).toBeDisabled();
    expect(screen.getByText('No unsaved changes')).toBeInTheDocument();
    await openGroup(user, triage, 'Changes in Apply mode');
    const confidence = within(triage).getByLabelText('Minimum confidence');
    await user.clear(confidence);
    await user.type(confidence, '0.8');
    await user.type(screen.getByLabelText('Notes for the assistant'), 'x');
    expect(screen.getByText('2 unsaved changes')).toBeInTheDocument();
    expect(save()).toBeEnabled();
    await user.click(screen.getByRole('button', { name: 'Discard' }));
    expect(within(triage).getByLabelText('Minimum confidence')).toHaveValue(0.9);
    expect(screen.getByText('No unsaved changes')).toBeInTheDocument();
  });
});

describe('triage results on the Activity tab', () => {
  const triageOn = (mode: 'apply' | 'suggest') =>
    repository({ features: { pr_review: { mode: 'suggest', options: {} }, issue_triage: { mode, options: {} } } });
  const open = async (outcomes: FakeRouteHandler, repo = triageOn('apply')) => {
    const host = renderRepository(
      { 'GET /v1/repositories': () => [repo], 'GET /v1/repositories/r1/outcomes/issue_triage': outcomes },
      { tab: 'activity' },
    );
    return { ...host, section: await section('How triage did') };
  };
  const outcomeCalls = (calls: readonly { method: string; path: string }[]) =>
    calls.filter((c) => c.method === 'GET' && c.path.startsWith('/v1/repositories/r1/outcomes/issue_triage'));

  it('shows the headline numbers, the worst labels and Fast against Thorough', async () => {
    const { section: found } = await open(() => triageOutcomes());
    const headlines = await within(found).findByLabelText('Headline numbers');
    const text = headlines.textContent ?? '';
    expect(text).toContain('Labels kept75%30/40 labels it set');
    expect(text).toContain('Suggestions adopted40%4/10');
    expect(text).toContain('Labels it missed7');
    expect(text).toContain('6 up, 1 down');
    expect(text).toContain('Assignee kept4/5');
    expect(text).toContain('Issue type kept8/8');
    expect(text).toContain('Duplicates confirmed2/6');
    const table = within(found).getByRole('table', { name: 'Labels people corrected most' });
    expect(within(table).getByText('area/ui')).toBeInTheDocument();
    // A label nobody corrected is not a candidate for an instruction.
    expect(within(table).queryByText('bug')).toBeNull();
    expect(within(found).getByText(/label instruction in the triage options on the Settings tab/)).toBeInTheDocument();
    const depths = within(found).getByLabelText('Labels kept, Fast and Thorough');
    expect(depths.textContent).toContain('90% kept');
    expect(depths.textContent).toContain('60% kept');
  });

  it('leaves out the kept share when triage only suggested', async () => {
    const summary = triageOutcomes().summary!;
    const { section: found } = await open(
      () =>
        triageOutcomes({
          summary: {
            ...summary,
            labels: { ...summary.labels, set: 0, kept: 0, removed: 0 },
            assignee: { set: 0, kept: 0, changed: 0 },
            issue_type: { set: 0, kept: 0, changed: 0 },
            by_depth: {},
          },
        }),
      triageOn('suggest'),
    );
    const headlines = await within(found).findByLabelText('Headline numbers');
    expect(headlines.textContent).toContain('Suggestions adopted40%');
    expect(headlines.textContent).not.toContain('Labels kept');
    expect(headlines.textContent).not.toContain('Assignee kept');
    expect(within(found).queryByLabelText('Labels kept, Fast and Thorough')).toBeNull();
  });

  it('explains the delay and counts the waiting triages while nothing is checked', async () => {
    const { section: found } = await open(() => triageOutcomes({ summary: null, pending: 3 }));
    const empty = await within(found).findByTestId('outcomes-empty');
    expect(empty.textContent).toContain('Each triage is checked once, 7 days after it was posted');
    expect(empty.textContent).toContain('3 triages are waiting to be checked.');
  });

  it('asks for 30 days first and again for 90 when switched', async () => {
    const { section: found, user, backend } = await open(({ query }) => triageOutcomes({ days: Number(query.get('days')) }));
    await within(found).findByLabelText('Headline numbers');
    expect(outcomeCalls(backend.calls)[0]?.path).toBe('/v1/repositories/r1/outcomes/issue_triage?days=30');
    await user.click(within(found).getByRole('radio', { name: '90 days' }));
    await waitFor(() =>
      expect(outcomeCalls(backend.calls).map((c) => new URLSearchParams(c.path.split('?')[1]).get('days'))).toEqual(['30', '90']),
    );
  });

  it('stays out of the way when triage is off and nothing was ever checked', async () => {
    const { backend } = renderRepository(
      { ...withRepository(), 'GET /v1/repositories/r1/outcomes/issue_triage': () => triageOutcomes({ summary: null }) },
      { tab: 'activity' },
    );
    await screen.findByText('Recent jobs');
    await waitFor(() => expect(outcomeCalls(backend.calls)).toHaveLength(1));
    expect(screen.queryByText('How triage did')).toBeNull();
  });
});

describe('triage existing issues', () => {
  const PLAN = 'GET /v1/repositories/r1/backfill/issue_triage';
  const QUEUE = 'POST /v1/repositories/r1/backfill/issue_triage';
  const openDialog = async (routes: FakeRoutes = {}) => {
    const host = renderRepository({
      ...withRepository(),
      [PLAN]: () => backfillPlan(),
      'GET /v1/settings': () => ({ max_concurrent_jobs: '4' }),
      ...routes,
    });
    await host.user.click(await screen.findByRole('button', { name: 'More actions' }));
    await host.user.click(await screen.findByRole('menuitem', { name: 'Triage existing issues' }));
    return { ...host, dialog: await screen.findByRole('dialog', { name: 'Triage existing issues' }) };
  };

  it('lists the issues not triaged yet and queues the picked ones newest first', async () => {
    const { user, dialog, backend } = await openDialog({
      [QUEUE]: () =>
        json(
          {
            queued: [job({ id: 'j9', feature: 'issue_triage', state: 'queued' }), job({ id: 'j10', feature: 'issue_triage', state: 'queued' })],
            skipped: [{ number: 27, reason: 'A job is already waiting or running on it.' }],
          },
          { status: 201 },
        ),
    });
    const list = await within(dialog).findByRole('list', { name: 'Open issues' });
    expect(within(dialog).getByText(/4 open issues/)).toHaveTextContent('4 open issues: 3 not triaged, 1 triaged.');
    // The triaged one is out of view until "All open" is chosen, and can never be picked.
    expect(within(list).queryByText('Docs for the CLI')).toBeNull();
    expect(within(list).getByText('Last run failed')).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: 'Triage issues' })).toBeDisabled();

    await user.click(within(list).getByRole('checkbox', { name: /#12 Crash on start/ }));
    await user.click(within(list).getByRole('checkbox', { name: /#31 Dashboard shows stale nodes/ }));
    expect(within(dialog).getByText('One job per issue, up to 4 at a time.')).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Triage 2 issues' }));

    expect(await within(dialog).findByText('2 triages queued')).toBeInTheDocument();
    const call = backend.calls.find((c) => c.method === 'POST' && c.path === '/v1/repositories/r1/backfill/issue_triage');
    expect(call?.body).toEqual({ numbers: [31, 12], dry_run: false });
    await user.click(within(dialog).getByRole('button', { name: '1 issue skipped' }));
    expect(within(dialog).getByText('A job is already waiting or running on it.')).toBeInTheDocument();
    expect(within(dialog).getByRole('link', { name: 'View the jobs' })).toHaveAttribute('href', `/addons/${ADDON_ID}/jobs?repository=r1`);
  });

  it('narrows to issues without labels and picks all of them at once', async () => {
    const { user, dialog } = await openDialog();
    await user.click(await within(dialog).findByRole('button', { name: /Without labels/ }));
    const list = within(dialog).getByRole('list', { name: 'Open issues' });
    expect(within(list).queryByText('Scheduler ignores memory')).toBeNull();
    await user.click(within(dialog).getByRole('button', { name: 'all' }));
    expect(within(dialog).getByRole('button', { name: 'Triage 2 issues' })).toBeEnabled();
    await user.click(within(dialog).getByRole('button', { name: 'none' }));
    expect(within(dialog).getByRole('button', { name: 'Triage issues' })).toBeDisabled();
  });

  it('only offers a dry run while triage is off', async () => {
    const { user, dialog, backend } = await openDialog({
      [PLAN]: () => backfillPlan({ mode: 'off' }),
      [QUEUE]: () => json({ queued: [job({ feature: 'issue_triage', dry_run: true })], skipped: [] }, { status: 201 }),
    });
    expect(await within(dialog).findByText('Issue triage is off for this repository')).toBeInTheDocument();
    const dry = within(dialog).getByRole('switch', { name: 'Dry run' });
    expect(dry).toBeChecked();
    expect(dry).toBeDisabled();
    await user.click(within(dialog).getByRole('checkbox', { name: /#12 Crash on start/ }));
    await user.click(within(dialog).getByRole('button', { name: 'Dry-run 1 issue' }));
    expect(await within(dialog).findByText('1 dry run queued')).toBeInTheDocument();
    expect(backend.calls.find((c) => c.method === 'POST')?.body).toEqual({ numbers: [12], dry_run: true });
  });

  it('says when GitHub could not be read and tries again', async () => {
    let fail = true;
    const { user, dialog } = await openDialog({
      [PLAN]: () => (fail ? json({ error: { code: 'bad_gateway', message: 'GitHub did not answer.' } }, { status: 502 }) : backfillPlan()),
    });
    expect(await within(dialog).findByText('Could not read the open issues from GitHub')).toBeInTheDocument();
    fail = false;
    await user.click(within(dialog).getByRole('button', { name: 'Try again' }));
    expect(await within(dialog).findByRole('list', { name: 'Open issues' })).toBeInTheDocument();
  });

  const outcomes: FakeRoutes = { 'GET /v1/repositories/r1/outcomes/issue_triage': () => triageOutcomes() };

  it('points to it on the activity tab until the repository has a triage', async () => {
    renderRepository({ ...withRepository({ features: { issue_triage: { mode: 'suggest', options: {} } } }), ...outcomes }, { tab: 'activity' });
    expect(await screen.findByText('Issues opened before this repository was added are not triaged')).toBeInTheDocument();
  });

  it('drops the pointer once a triage ran', async () => {
    renderRepository(
      { ...withRepository({ features: { issue_triage: { mode: 'suggest', options: {} } } }), ...outcomes, 'GET /v1/jobs': () => [job({ feature: 'issue_triage' })] },
      { tab: 'activity' },
    );
    await screen.findByText('Recent jobs');
    expect(screen.queryByText('Issues opened before this repository was added are not triaged')).toBeNull();
  });

  it('is not offered to people who are not administrators', async () => {
    renderRepository({ ...withRepository(), ...outcomes }, { admin: false, tab: 'activity' });
    await screen.findByText('Recent jobs');
    expect(screen.queryByText('Issues opened before this repository was added are not triaged')).toBeNull();
    expect(screen.queryByRole('button', { name: 'More actions' })).toBeNull();
  });
});
