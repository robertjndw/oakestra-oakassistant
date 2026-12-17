import { createFakeBackend, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it, vi } from 'vitest';

import { catalogFixture, sample } from '../../test/designer';
import { paletteEntries } from './catalog';
import { Palette } from './palette';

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

function open(onPick = vi.fn()) {
  const def = { ...sample(), triggers: [{ event: 'manual.started' }] };
  const entries = paletteEntries(def, catalog(), 'steps');
  renderInHost(<Palette open onOpenChange={() => {}} title="Add a step" entries={entries} onPick={onPick} />, { addon: { addonId: ADDON_ID }, backend: createFakeBackend({}), user: { username: 'admin' } });
  return { onPick, user: userEvent.setup() };
}

describe('Palette tabs', () => {
  it('has All, one tab per group and Other for a category no group names, listing entries by category inside', async () => {
    const { user } = open();
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    await user.click(within(dialog).getByRole('switch', { name: /Only steps that fit/ }));
    expect(within(dialog).getAllByRole('tab').map((t) => t.textContent)).toEqual(['All', 'AI', 'Flow control', 'Code and repositories', 'Messages and HTTP', 'Other']);
    await user.click(within(dialog).getByRole('tab', { name: 'Flow control' }));
    expect(within(dialog).getByRole('region', { name: 'Flow control' })).toBeInTheDocument();
    expect(within(dialog).queryByRole('button', { name: /Send a message/ })).toBeNull();
    await user.click(within(dialog).getByRole('tab', { name: 'AI' }));
    expect(within(dialog).getByRole('button', { name: /^Agent/ })).toBeInTheDocument();
    // Agent step types of other categories are listed here too, tagged.
    expect(within(dialog).getByRole('button', { name: /Issue triage|Triage/ })).toHaveTextContent('Agent');
  });

  it('searches across all tabs, keeps Branch findable and shows the reason of a disabled entry', async () => {
    const { user } = open();
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    await user.click(within(dialog).getByRole('tab', { name: 'Messages and HTTP' }));
    await user.type(within(dialog).getByRole('textbox', { name: 'Search' }), 'branch');
    expect(within(dialog).getByRole('button', { name: /If \/ else/ })).toBeEnabled();
    expect(within(dialog).queryByRole('tab')).toBeNull();
    await user.clear(within(dialog).getByRole('textbox', { name: 'Search' }));
    await user.type(within(dialog).getByRole('textbox', { name: 'Search' }), 'comment');
    expect(within(dialog).queryByRole('button', { name: /Comment/ })).toBeNull();
    await user.click(within(dialog).getByRole('switch', { name: /Only steps that fit/ }));
    expect(within(dialog).getByRole('button', { name: /Comment/ })).toBeDisabled();
  });

  it('hides what does not fit until told otherwise, and says how many that are', async () => {
    const { user } = open();
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    const fits = within(dialog).getByRole('switch', { name: /Only steps that fit/ });
    expect(fits).toBeChecked();
    expect(within(dialog).getByText(/\d+ hidden/)).toBeInTheDocument();
    for (const b of within(dialog).getAllByRole('button')) expect(b).toBeEnabled();
    await user.click(fits);
    expect(within(dialog).getAllByRole('button').some((b) => (b as HTMLButtonElement).disabled)).toBe(true);
  });

  it('picks a preset by its own id', async () => {
    const { user, onPick } = open();
    const dialog = await screen.findByRole('dialog', { name: 'Add a step' });
    await user.click(within(dialog).getByRole('button', { name: /Summarize/ }));
    expect(onPick).toHaveBeenCalledWith('preset:agent:summarize');
  });
});
