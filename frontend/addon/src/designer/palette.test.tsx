import { createFakeBackend, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it, vi } from 'vitest';

import { catalogFixture, sample } from '../../test/designer';
import type { WorkflowDefinition } from '../api/types';
import { paletteEntries, triggerEntries } from './catalog';
import { Palette, type PickerEntry } from './palette';

const catalog = () => {
  const c = catalogFixture();
  c.groups = [
    { id: 'ai', title: 'AI', categories: ['AI'] },
    { id: 'flow', title: 'Flow control', categories: ['Flow control'] },
    { id: 'code', title: 'Code and repositories', categories: ['Repository', 'Issues', 'Code review'] },
    { id: 'messages', title: 'Messages and HTTP', categories: ['Messages and HTTP'] },
  ];
  c.steps.find((s) => s.id === 'agent')!.presets = [{ id: 'summarize', title: 'Summarize', description: 'Summarize the text.', with: { prompt: 'Summarize' } }];
  return c;
};

const itemless = (): WorkflowDefinition => ({ ...sample(), triggers: [{ event: 'manual.started' }] });
const issues = (): WorkflowDefinition => ({ ...sample(), triggers: [{ repository: { repositories: [], events: [{ event: 'issue.opened' }] } }] });

function show(entries: readonly PickerEntry[], title = 'Add a step') {
  const onPick = vi.fn();
  renderInHost(<Palette open onOpenChange={() => {}} title={title} entries={entries} onPick={onPick} />, { addon: { addonId: ADDON_ID }, backend: createFakeBackend({}), user: { username: 'admin' } });
  return { onPick, user: userEvent.setup() };
}

const open = (def = itemless()) => show(paletteEntries(def, catalog(), 'steps'));

describe('Palette', () => {
  it('opens on Suggested with the search focused, then a rail of All and one group each, Other for a category no group names', async () => {
    const { user } = open(issues());
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    expect(within(dialog).getByRole('textbox', { name: 'Search' })).toHaveFocus();
    expect(within(dialog).getAllByRole('tab').map((t) => t.getAttribute('aria-label'))).toEqual(['Suggested', 'All', 'AI', 'Flow control', 'Code and repositories', 'Messages and HTTP', 'Other']);
    expect(within(dialog).getByRole('tab', { name: 'Suggested' })).toHaveAttribute('aria-selected', 'true');
    expect(within(within(dialog).getByRole('region', { name: 'Suggested' })).getAllByRole('button').map((b) => b.getAttribute('aria-label'))).toEqual(['Triage issue', 'Comment', 'Add labels', 'Agent', 'If / else']);
    await user.click(within(dialog).getByRole('tab', { name: 'Flow control' }));
    expect(within(dialog).getByRole('region', { name: 'Flow control' })).toBeInTheDocument();
    expect(within(dialog).queryByRole('button', { name: /Send a message/ })).toBeNull();
    await user.click(within(dialog).getByRole('tab', { name: 'AI' }));
    expect(within(dialog).getByRole('button', { name: 'Agent' })).toBeInTheDocument();
    // Agent step types of other categories are listed here too, tagged, and named as running in a container.
    const triage = within(dialog).getByRole('button', { name: 'Triage issue' });
    expect(triage).toHaveTextContent('AI');
    expect(within(triage).getByRole('img', { name: 'Runs in a container' })).toBeInTheDocument();
  });

  it('searches across every group from any group, and counts per group only what can be added', async () => {
    const { user } = open();
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    await user.click(within(dialog).getByRole('tab', { name: 'Messages and HTTP' }));
    await user.type(within(dialog).getByRole('textbox', { name: 'Search' }), 'branch');
    expect(within(dialog).getByRole('button', { name: 'If / else' })).toBeEnabled();
    expect(within(dialog).getByRole('tab', { name: 'All' })).toHaveAttribute('aria-selected', 'true');
    expect(within(dialog).getByRole('tab', { name: 'Flow control' })).toHaveTextContent('1');
    expect(within(dialog).getByRole('tab', { name: 'Messages and HTTP' })).toHaveTextContent('0');
  });

  it('moves with the arrows and adds the highlighted entry with Enter', async () => {
    const { user, onPick } = open();
    await screen.findByRole('dialog', { name: 'Add a step' });
    await user.keyboard('{ArrowDown}{Enter}');
    expect(onPick).toHaveBeenCalledWith('step:notify.send');
    onPick.mockClear();
    await user.keyboard('{ArrowUp}{ArrowUp}{Enter}');
    expect(onPick).toHaveBeenCalledWith('step:http.request');
  });

  it('shows what cannot be added in its place with the reason, last, and never picks it', async () => {
    const { user, onPick } = open();
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    await user.click(within(dialog).getByRole('tab', { name: 'Code and repositories' }));
    const comment = within(dialog).getByRole('button', { name: 'Comment' });
    expect(comment).toBeDisabled();
    expect(comment).toHaveAccessibleDescription(/Needs an issue or pull request/);
    const rows = within(within(dialog).getByRole('region', { name: 'Repository' })).getAllByRole('button');
    expect(rows.findIndex((b) => (b as HTMLButtonElement).disabled)).toBeGreaterThan(rows.findIndex((b) => b.getAttribute('aria-label') === 'Open an issue'));
    await user.click(comment);
    await user.keyboard('{Enter}');
    expect(onPick).not.toHaveBeenCalledWith('step:forge.comment');
    expect(within(dialog).getByRole('tab', { name: 'Code and repositories' })).toHaveTextContent(String(rows.filter((b) => !(b as HTMLButtonElement).disabled).length));
  });

  it('sends typing anywhere in the dialog to the search, and moves between rail and search with the arrows', async () => {
    const { user } = open();
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    const search = within(dialog).getByRole('textbox', { name: 'Search' });
    await user.keyboard('{ArrowLeft}');
    expect(within(dialog).getByRole('tab', { name: 'Suggested' })).toHaveFocus();
    await user.keyboard('{ArrowDown}');
    expect(within(dialog).getByRole('tab', { name: 'All' })).toHaveFocus();
    expect(within(dialog).getByRole('tab', { name: 'All' })).toHaveAttribute('aria-selected', 'true');
    await user.keyboard('{ArrowRight}');
    expect(search).toHaveFocus();
    within(dialog).getByRole('tab', { name: 'AI' }).focus();
    await user.keyboard('wait');
    expect(search).toHaveValue('wait');
  });

  it('says when nothing matches and clears the search', async () => {
    const { user } = open();
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    await user.type(within(dialog).getByRole('textbox', { name: 'Search' }), 'zzz');
    expect(within(dialog).getByText('No step matches "zzz".')).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Clear search' }));
    expect(within(dialog).getByRole('textbox', { name: 'Search' })).toHaveValue('');
    expect(within(dialog).getByRole('button', { name: 'Agent' })).toBeInTheDocument();
  });

  it('picks a preset by its own id', async () => {
    const { user, onPick } = open();
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    await user.type(within(dialog).getByRole('textbox', { name: 'Search' }), 'summ');
    await user.click(within(dialog).getByRole('button', { name: 'Summarize' }));
    expect(onPick).toHaveBeenCalledWith('preset:agent:summarize');
  });

  it('lists the triggers as one plain list without a rail, with the way to an account', async () => {
    const { user, onPick } = show(triggerEntries(catalog(), undefined, { hasConnection: false }), 'Add a trigger');
    const dialog = await screen.findByRole('dialog', { name: 'Add a trigger' });
    expect(within(dialog).queryByRole('tablist')).toBeNull();
    expect(within(dialog).getByRole('textbox', { name: 'Search' })).toHaveAttribute('placeholder', 'Search triggers');
    expect(within(dialog).getByRole('button', { name: 'Repository' })).toBeDisabled();
    expect(within(dialog).getByRole('link', { name: 'Set up an account under Integrations' })).toBeInTheDocument();
    await user.keyboard('{Enter}');
    expect(onPick).toHaveBeenCalledWith(expect.stringMatching(/^trigger:/));
    expect(onPick).not.toHaveBeenCalledWith('trigger:repository');
  });
});
