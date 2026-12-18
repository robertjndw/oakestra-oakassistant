import { createFakeBackend, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it, vi } from 'vitest';

import type { WorkflowTemplate } from '../api';
import { catalogFixture } from '../../test/designer';
import { workflowTemplates } from '../../test/fixtures';
import { NewWorkflowDialog, newWorkflowQuery, templateTabs } from './new-workflow-dialog';

const withCategories = (categories: (string | undefined)[]): WorkflowTemplate[] => workflowTemplates().map((t, i) => ({ ...t, category: categories[i] }));

function open(templates: WorkflowTemplate[]) {
  const onChoose = vi.fn();
  const backend = createFakeBackend({ 'GET /v1/workflow-templates': () => templates, 'GET /v1/workflow-catalog': () => catalogFixture() });
  renderInHost(<NewWorkflowDialog open onOpenChange={() => {}} onChoose={onChoose} />, { addon: { addonId: ADDON_ID }, backend, user: { username: 'admin' } });
  return { onChoose, user: userEvent.setup() };
}

describe('templateTabs', () => {
  it('orders Code, Issues, Messages and alerts, then the rest alphabetically, and Other last', () => {
    const t = withCategories(['Zeta', undefined, 'Issues', 'Alpha', 'Messages and alerts', 'Code', 'Issues']);
    expect(templateTabs(t).map(([c]) => c)).toEqual(['Code', 'Issues', 'Messages and alerts', 'Alpha', 'Zeta', 'Other']);
  });
});

describe('NewWorkflowDialog', () => {
  it('shows no tabs without categories and describes every template', async () => {
    open(workflowTemplates());
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    await within(dialog).findByRole('radio', { name: /^Issue triage/ });
    expect(within(dialog).queryByRole('tab')).toBeNull();
    const triage = workflowTemplates().find((t) => t.id === 'triage')!;
    expect(within(dialog).getByText(triage.description)).toBeInTheDocument();
  });

  it('keeps the choice across tabs and names it in the footer', async () => {
    const { user, onChoose } = open(withCategories(['Code', 'Issues', 'Issues', 'Code', 'Code', 'Code', 'Messages and alerts', 'Code', 'Messages and alerts']));
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    expect(await within(dialog).findByRole('radio', { name: /^Blank workflow/ })).toBeInTheDocument();
    expect(within(dialog).getAllByRole('tab').map((t) => t.textContent)).toEqual(['Code', 'Issues', 'Messages and alerts']);
    await user.click(within(dialog).getByRole('tab', { name: 'Issues' }));
    await user.click(within(dialog).getAllByRole('radio')[2]!);
    const chosen = within(dialog).getByText(/^Selected:/).textContent;
    await user.click(within(dialog).getByRole('tab', { name: 'Messages and alerts' }));
    expect(within(dialog).getByText(/^Selected:/).textContent).toBe(chosen);
    expect(within(dialog).getAllByRole('radio').every((r) => r.getAttribute('aria-checked') === 'false')).toBe(true);
    await user.click(within(dialog).getByRole('radio', { name: /^Blank workflow/ }));
    expect(within(dialog).getByText(/^Selected:/)).toHaveTextContent('Selected: Blank workflow');
    await user.click(within(dialog).getByRole('button', { name: 'Continue' }));
    expect(onChoose).toHaveBeenCalledWith('blank');
  });

  it('offers to describe the workflow to the assistant, which opens a blank draft in it', async () => {
    const { user, onChoose } = open(workflowTemplates());
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    await user.click(await within(dialog).findByRole('radio', { name: /^Describe it to the assistant/ }));
    await user.click(within(dialog).getByRole('button', { name: 'Continue' }));
    expect(onChoose).toHaveBeenCalledWith('assistant');
    expect(newWorkflowQuery('assistant')).toBe('template=blank&view=assistant');
    expect(newWorkflowQuery('triage')).toBe('template=triage');
  });
});
