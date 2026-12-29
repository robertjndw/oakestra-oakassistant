import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { adminMe, connection, memberMe, repository } from '../../test/fixtures';
import { Harness, pick, render, stubFlowDom } from '../../test/designer-harness';
import type { Match, Problem, WorkflowDefinition } from '../api/types';
import { optionsSummary } from './inspector/repository-trigger-form';

stubFlowDom();

const empty = (): WorkflowDefinition => ({ name: 'New', triggers: [], steps: [] });
const withRepository = (repositories: string[] = [], events: Match[] = []): WorkflowDefinition => ({
  name: 'Repo',
  triggers: [{ repository: { repositories, events } }],
  steps: [{ id: 'look', uses: 'agent.run', with: { prompt: 'Look' } }],
});

const sync = () => ({
  accounts: ['oakestra'],
  repositories: [
    { full_name: 'oakestra/oakestra', private: false, added: true, repository_id: 'r1' },
    { full_name: 'oakestra/secret', private: true, added: false },
  ],
});

const noRoutes: Parameters<typeof render>[1] = {};

function open(def: WorkflowDefinition, { admin = true, connections = [connection()], problems = [] as Problem[], readOnly = false, routes = noRoutes } = {}) {
  const seen: WorkflowDefinition[] = [];
  const host = render(<Harness initial={def} readOnly={readOnly} problems={problems} onChange={(d) => seen.push(d)} />, {
    'GET /v1/me': admin ? adminMe : memberMe,
    'GET /v1/connections': () => connections,
    'POST /v1/connections/c1/sync': sync,
    ...routes,
  });
  return { ...host, seen, last: () => seen[seen.length - 1]!, user: userEvent.setup() };
}

describe('the trigger picker', () => {
  it('offers Repository, Webhook, Schedule and Form, and adds a Repository node that asks for a repository', async () => {
    const { user, last } = open(empty());
    await user.click(within(await screen.findByRole('toolbar')).getByRole('button', { name: 'Add a trigger' }));
    const dialog = await screen.findByRole('dialog', { name: 'Add a trigger' });
    const repository = await within(dialog).findByRole('option', { name: /^Repository/ });
    await waitFor(() => expect(repository).not.toHaveAttribute('aria-disabled'));
    expect(within(dialog).getByRole('option', { name: /^Webhook/ })).not.toHaveAttribute('aria-disabled');
    expect(within(dialog).getByRole('option', { name: /^Schedule/ })).not.toHaveAttribute('aria-disabled');
    await user.click(repository);
    expect(last().triggers).toEqual([{ repository: { repositories: [], events: [] } }]);
    expect(await screen.findByRole('heading', { name: 'Repository trigger' })).toBeInTheDocument();
    expect(screen.getAllByText('Choose a repository').length).toBeGreaterThan(0);
  });

  it('disables Repository without an account and links to Integrations', async () => {
    const { user } = open(empty(), { connections: [] });
    await user.click(within(await screen.findByRole('toolbar')).getByRole('button', { name: 'Add a trigger' }));
    const dialog = await screen.findByRole('dialog', { name: 'Add a trigger' });
    await waitFor(() => expect(within(dialog).getByRole('option', { name: /^Repository/ })).toHaveAttribute('aria-disabled', 'true'));
    expect(within(dialog).getByText(/Needs an account/)).toBeInTheDocument();
    expect(within(dialog).getByRole('link', { name: 'Set up an account under Integrations' })).toHaveAttribute('href', expect.stringContaining('integrations'));
    expect(within(dialog).getByRole('option', { name: /^Webhook/ })).not.toHaveAttribute('aria-disabled');
  });
});

describe('the Repository trigger', () => {
  it('chooses a repository the account can see and ticks events, writing the contract shape', async () => {
    const { user, last } = open(withRepository());
    await pick('Repository trigger');
    await user.type(await screen.findByPlaceholderText('Search, or type owner/name'), 'secret');
    const secret = await screen.findByRole('option', { name: /oakestra\/secret/ });
    expect(secret).toHaveTextContent('private');
    await user.click(secret);
    expect(last().triggers).toEqual([{ repository: { repositories: ['GitHub App:oakestra/secret'], events: [] } }]);
    await user.click(screen.getByRole('checkbox', { name: 'Issue opened' }));
    await user.click(screen.getByRole('checkbox', { name: 'Pull request opened' }));
    expect(last().triggers).toEqual([{ repository: { repositories: ['GitHub App:oakestra/secret'], events: [{ event: 'issue.opened' }, { event: 'pull.opened' }] } }]);
    await user.click(screen.getByRole('checkbox', { name: 'Issue opened' }));
    expect(last().triggers[0]?.repository?.events).toEqual([{ event: 'pull.opened' }]);
    await user.click(screen.getByRole('button', { name: 'Remove oakestra/secret' }));
    expect(last().triggers[0]?.repository?.repositories).toEqual([]);
  });

  it('takes a typed owner/name that is not listed', async () => {
    const { user, last } = open(withRepository());
    await pick('Repository trigger');
    await user.type(await screen.findByPlaceholderText('Search, or type owner/name'), 'other/thing');
    await user.click(await screen.findByRole('option', { name: 'Use other/thing' }));
    expect(last().triggers[0]?.repository?.repositories).toEqual(['GitHub App:other/thing']);
  });

  it('shows suggestions only while someone types or browses, and closes them after a choice', async () => {
    const { user, last } = open(withRepository());
    await pick('Repository trigger');
    const search = await screen.findByPlaceholderText('Search, or type owner/name');
    expect(screen.queryByRole('option', { name: /oakestra\/oakestra/ })).toBeNull();
    await user.type(search, 'oak');
    await user.click(await screen.findByRole('option', { name: /oakestra\/oakestra/ }));
    expect(last().triggers[0]?.repository?.repositories).toEqual(['GitHub App:oakestra/oakestra']);
    expect(search).toHaveValue('');
    expect(search).toHaveFocus();
    expect(screen.queryByRole('option', { name: /oakestra\/secret/ })).toBeNull();
    await user.keyboard('{ArrowDown}');
    expect(await screen.findByRole('option', { name: /oakestra\/secret/ })).toBeInTheDocument();
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('option', { name: /oakestra\/secret/ })).toBeNull();
    await user.type(search, 'oak');
    await screen.findByRole('option', { name: /oakestra\/secret/ });
    await user.click(screen.getByRole('heading', { name: 'Repository trigger' }));
    expect(screen.queryByRole('option', { name: /oakestra\/secret/ })).toBeNull();
  });

  it('lists the repositories on a click into the empty field, not when it only gets the focus', async () => {
    const { user } = open(withRepository());
    await pick('Repository trigger');
    const search = await screen.findByPlaceholderText('Search, or type owner/name');
    act(() => search.focus());
    expect(screen.queryByRole('listbox')).toBeNull();
    await user.click(search);
    expect(await screen.findByRole('option', { name: /oakestra\/secret/ })).toBeInTheDocument();
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('option', { name: /oakestra\/secret/ })).toBeNull();
  });

  it('shows no row before every account has answered, then highlights the first one', async () => {
    let answer!: () => void;
    const slow = new Promise<void>((resolve) => (answer = resolve));
    const { user, last } = open(withRepository(), {
      connections: [connection(), connection({ id: 'c2', name: 'Second' })],
      routes: {
        'GET /v1/repositories': () => [repository({ full_name: 'oakestra/zebra', name: 'zebra' })],
        'POST /v1/connections/c1/sync': async () => {
          await slow;
          return sync();
        },
        'POST /v1/connections/c2/sync': () => ({ accounts: ['second'], repositories: [{ full_name: 'second/one', private: false, added: false }] }),
      },
    });
    await pick('Repository trigger');
    await user.click(await screen.findByPlaceholderText('Search, or type owner/name'));
    expect(await screen.findByRole('status', { name: 'Loading the repositories' })).toBeInTheDocument();
    // Gives the fast account time to answer, so only the slow one is missing.
    await act(() => new Promise((resolve) => setTimeout(resolve, 100)));
    expect(screen.queryAllByRole('option')).toEqual([]);
    expect(screen.queryByText(/No repository matches/)).toBeNull();
    answer();
    const first = await screen.findByRole('option', { name: /oakestra\/oakestra/ });
    expect(screen.getAllByRole('option').map((o) => o.textContent)).toEqual(['oakestra/oakestra', 'oakestra/secretprivate', 'oakestra/zebra', 'second/one']);
    expect(first).toHaveAttribute('aria-selected', 'true');
    await user.keyboard('{Enter}');
    expect(last().triggers[0]?.repository?.repositories).toEqual(['GitHub App:oakestra/oakestra']);
  });

  it('still offers the added repositories when the listing fails', async () => {
    const { user } = open(withRepository(), {
      routes: {
        'GET /v1/repositories': () => [repository({ full_name: 'oakestra/zebra', name: 'zebra' })],
        'POST /v1/connections/c1/sync': () => Promise.reject(new Error('down')),
      },
    });
    await pick('Repository trigger');
    await user.click(await screen.findByPlaceholderText('Search, or type owner/name'));
    expect(await screen.findByRole('option', { name: /oakestra\/zebra/ })).toBeInTheDocument();
    expect(screen.getByText(/Could not list the repositories of GitHub App/)).toBeInTheDocument();
  });

  it('adds comment commands next to the events', async () => {
    const { user, last } = open(withRepository(['GitHub App:oakestra/oakestra']));
    await pick('Repository trigger');
    await user.click(await screen.findByRole('button', { name: 'Add a command' }));
    expect(last().triggers[0]?.repository?.events).toEqual([{ command: 'run', on: 'issue', once_per: 'event' }]);
    const name = screen.getByRole('textbox', { name: 'Command' });
    await user.clear(name);
    await user.type(name, 'triage');
    expect(last().triggers[0]?.repository?.events).toEqual([{ command: 'triage', on: 'issue', once_per: 'event' }]);
  });

  it('keeps the options of an event folded with a summary, and edits them when opened', async () => {
    const { user, last } = open(withRepository(['GitHub App:oakestra/oakestra'], [{ event: 'issue.opened', from: ['alice'] }]));
    await pick('Repository trigger');
    const fold = await screen.findByRole('button', { name: /Options for Issue opened/ });
    expect(fold).toHaveAttribute('aria-expanded', 'false');
    expect(fold).toHaveTextContent('only from alice');
    expect(screen.queryByRole('group', { name: /login/ })).toBeNull();
    await user.click(fold);
    await user.click(screen.getByRole('combobox', { name: 'Runs' }));
    await user.click(await screen.findByRole('option', { name: 'A run for every event' }));
    expect(last().triggers[0]?.repository?.events).toEqual([{ event: 'issue.opened', from: ['alice'], once_per: 'event' }]);
  });

  it('opens the fold of the event a problem points into and shows it there', async () => {
    open(withRepository(['GitHub App:oakestra/oakestra'], [{ event: 'issue.opened' }, { event: 'pull.opened', from: ['ghost'] }]), {
      problems: [{ path: 'triggers[0].repository.events[1].from', message: 'ghost is not a person of this repository.' }],
    });
    expect(await screen.findByRole('img', { name: '1 problem' })).toBeInTheDocument();
    await pick('Repository trigger');
    expect(screen.getByRole('button', { name: /Options for Pull request opened/ })).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByRole('button', { name: /Options for Issue opened/ })).toHaveAttribute('aria-expanded', 'false');
    expect(within(screen.getByRole('complementary', { name: 'Details' })).getByText('ghost is not a person of this repository.')).toBeInTheDocument();
  });

  it('shows a reader the chosen names only', async () => {
    open(withRepository(['GitHub App:oakestra/oakestra'], [{ event: 'issue.opened' }]), { admin: false, readOnly: true });
    await pick('Repository trigger');
    expect(within(await screen.findByRole('list', { name: 'Chosen repositories' })).getByText('oakestra/oakestra')).toBeInTheDocument();
    expect(screen.queryByPlaceholderText('Search, or type owner/name')).toBeNull();
    expect(screen.getByRole('checkbox', { name: 'Issue opened' })).toBeDisabled();
  });
});

describe('optionsSummary', () => {
  it('is empty without options and short with them', () => {
    expect(optionsSummary({ event: 'issue.opened' })).toBe('');
    expect(optionsSummary({ command: 'x', on: 'pull', once_per: 'head' })).toBe('pull requests only; one run per new commit');
  });
});
