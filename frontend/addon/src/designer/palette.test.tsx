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
    { id: 'code', title: 'Code', categories: ['Repository', 'Issues', 'Code review'] },
    { id: 'messages', title: 'Messages and alerts', categories: ['Messages and alerts'] },
  ];
  c.steps.find((s) => s.id === 'agent.run')!.presets = [{ id: 'summarize', title: 'Summarize', description: 'Summarize the text.', with: { prompt: 'Summarize' } }];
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
    expect(within(dialog).getAllByRole('tab').map((t) => t.getAttribute('aria-label'))).toEqual(['Suggested', 'All', 'AI', 'Flow control', 'Code', 'Messages and alerts', 'Other']);
    expect(within(dialog).getByRole('tab', { name: 'Suggested' })).toHaveAttribute('aria-selected', 'true');
    expect(within(within(dialog).getByRole('group', { name: 'Suggested' })).getAllByRole('option').map((b) => b.getAttribute('aria-label'))).toEqual(['Triage issue', 'Post comment', 'Add labels', 'Agent', 'If / else']);
    await user.click(within(dialog).getByRole('tab', { name: 'Flow control' }));
    expect(within(dialog).getByRole('group', { name: 'Flow control' })).toBeInTheDocument();
    expect(within(dialog).queryByRole('option', { name: /Send a message/ })).toBeNull();
    await user.click(within(dialog).getByRole('tab', { name: 'AI' }));
    expect(within(dialog).getByRole('option', { name: 'Agent' })).toBeInTheDocument();
    // Agent step types of other categories are listed here too, tagged, and named as running in a container.
    const triage = within(dialog).getByRole('option', { name: 'Triage issue' });
    expect(triage).toHaveTextContent('AI');
    expect(within(triage).getByRole('img', { name: 'Runs in its own container' })).toBeInTheDocument();
  });

  it('points the search at the highlighted option of a listbox', async () => {
    const { user } = open();
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    const search = within(dialog).getByRole('textbox', { name: 'Search' });
    const listbox = within(dialog).getByRole('listbox');
    expect(listbox).toHaveAttribute('id', search.getAttribute('aria-controls'));
    const highlighted = () => within(listbox).getAllByRole('option').find((o) => o.getAttribute('aria-selected') === 'true')!;
    expect(search).toHaveAttribute('aria-activedescendant', highlighted().id);
    const first = highlighted().id;
    await user.keyboard('{ArrowDown}');
    expect(highlighted().id).not.toBe(first);
    expect(search).toHaveAttribute('aria-activedescendant', highlighted().id);
  });

  it('searches across every group from any group, and counts per group only what can be added', async () => {
    const { user } = open();
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    await user.click(within(dialog).getByRole('tab', { name: 'Messages and alerts' }));
    await user.type(within(dialog).getByRole('textbox', { name: 'Search' }), 'branch');
    expect(within(dialog).getByRole('option', { name: 'If / else' })).not.toHaveAttribute('aria-disabled');
    expect(within(dialog).getByRole('tab', { name: 'All' })).toHaveAttribute('aria-selected', 'true');
    expect(within(dialog).getByRole('tab', { name: 'Flow control' })).toHaveTextContent('1');
    expect(within(dialog).getByRole('tab', { name: 'Messages and alerts' })).toHaveTextContent('0');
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
    await user.click(within(dialog).getByRole('tab', { name: 'Code' }));
    const comment = within(dialog).getByRole('option', { name: 'Post comment' });
    expect(comment).toHaveAttribute('aria-disabled', 'true');
    expect(comment).toHaveAccessibleDescription(/Needs an issue or pull request/);
    const rows = within(within(dialog).getByRole('group', { name: 'Repository' })).getAllByRole('option');
    expect(rows.findIndex((b) => b.getAttribute('aria-disabled') === 'true')).toBeGreaterThan(rows.findIndex((b) => b.getAttribute('aria-label') === 'Open an issue'));
    await user.click(comment);
    await user.keyboard('{Enter}');
    expect(onPick).not.toHaveBeenCalledWith('step:forge.comment');
    expect(within(dialog).getByRole('tab', { name: 'Code' })).toHaveTextContent(String(rows.filter((b) => b.getAttribute('aria-disabled') !== 'true').length));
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
    expect(within(dialog).getByRole('option', { name: 'Agent' })).toBeInTheDocument();
  });

  it('picks a preset by its own id', async () => {
    const { user, onPick } = open();
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    await user.type(within(dialog).getByRole('textbox', { name: 'Search' }), 'summ');
    await user.click(within(dialog).getByRole('option', { name: 'Summarize' }));
    expect(onPick).toHaveBeenCalledWith('preset:agent.run:summarize');
  });

  it('lists the triggers as one plain list without a rail, with the way to an account', async () => {
    const { user, onPick } = show(triggerEntries(catalog(), undefined, { hasConnection: false }), 'Add a trigger');
    const dialog = await screen.findByRole('dialog', { name: 'Add a trigger' });
    expect(within(dialog).queryByRole('tablist')).toBeNull();
    expect(within(dialog).getByRole('listbox', { name: 'Add a trigger' })).toBeInTheDocument();
    expect(within(dialog).getByRole('textbox', { name: 'Search' })).toHaveAttribute('placeholder', 'Search triggers');
    expect(within(dialog).getByRole('option', { name: 'Repository' })).toHaveAttribute('aria-disabled', 'true');
    expect(within(dialog).getByRole('link', { name: 'Set up an account under Integrations' })).toBeInTheDocument();
    await user.keyboard('{Enter}');
    expect(onPick).toHaveBeenCalledWith(expect.stringMatching(/^trigger:/));
    expect(onPick).not.toHaveBeenCalledWith('trigger:repository');
  });
});
