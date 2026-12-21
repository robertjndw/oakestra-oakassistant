import { createFakeBackend, type FakeRoutes, json, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it, vi } from 'vitest';

import type { WorkflowTemplate } from '../api';
import { catalogFixture } from '../../test/designer';
import { workflowTemplates } from '../../test/fixtures';
import { NewWorkflowDialog, newWorkflowQuery, templateTabs } from './new-workflow-dialog';

const withCategories = (categories: (string | undefined)[]): WorkflowTemplate[] => workflowTemplates().map((t, i) => ({ ...t, category: categories[i] }));
// review, triage, enrichment, plan-fix, fix-with-approval, fix-now, alert-to-issue, weekly-docs, question-to-chat, pull-summary, docs-after-merge, task-to-pull, pull-labeler,
// needs-info-reminder, scheduled-check, webhook-to-chat, note-to-issue, issue-digest, stale-pulls, alert-to-issue-approved
const categorized = () => withCategories(['Code', 'Issues', 'Issues', 'Code', 'Code', 'Code', 'Messages and alerts', 'Code', 'Messages and alerts', 'Code', 'Code', 'Code', 'Code', 'Issues', 'Messages and alerts', 'Messages and alerts', 'Issues', 'Issues', 'Code', 'Messages and alerts']);

function open(templates: WorkflowTemplate[], routes: FakeRoutes = {}) {
  const onChoose = vi.fn();
  const backend = createFakeBackend({ 'GET /v1/workflow-templates': () => templates, 'GET /v1/workflow-catalog': () => catalogFixture(), ...routes });
  renderInHost(<NewWorkflowDialog open onOpenChange={() => {}} onChoose={onChoose} />, { addon: { addonId: ADDON_ID }, backend, user: { username: 'admin' } });
  return { onChoose, user: userEvent.setup() };
}

const selected = (dialog: HTMLElement) => within(dialog).getAllByRole('option').find((o) => o.getAttribute('aria-selected') === 'true');
const names = (dialog: HTMLElement) => within(dialog).getAllByRole('option').map((o) => o.getAttribute('aria-label'));

describe('templateTabs', () => {
  it('orders Code, Issues, Messages and alerts, then the rest alphabetically, and Other last', () => {
    const t = withCategories(['Zeta', undefined, 'Issues', 'Alpha', 'Messages and alerts', 'Code', 'Issues']);
    expect(templateTabs(t).map(([c]) => c)).toEqual(['Code', 'Issues', 'Messages and alerts', 'Alpha', 'Zeta', 'Other']);
  });
});

describe('NewWorkflowDialog', () => {
  it('shows no rail without categories and describes every template', async () => {
    open(workflowTemplates());
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    await within(dialog).findByRole('option', { name: /^Issue triage/ });
    expect(within(dialog).queryByRole('tab')).toBeNull();
    const triage = workflowTemplates().find((t) => t.id === 'triage')!;
    expect(within(dialog).getByText(triage.description)).toBeInTheDocument();
  });

  it('opens on all choices with the first template highlighted and the start choices listed first', async () => {
    open(categorized());
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    await within(dialog).findByRole('option', { name: 'Issue triage' });
    expect(within(dialog).getAllByRole('tab').map((t) => t.getAttribute('aria-label'))).toEqual(['All', 'Code', 'Issues', 'Messages and alerts']);
    expect(within(dialog).getByRole('tab', { name: 'All' })).toHaveAttribute('aria-selected', 'true');
    expect(names(dialog).slice(0, 3)).toEqual(['Blank workflow', 'Describe it to the assistant', 'Pull request review']);
    expect(selected(dialog)).toHaveAccessibleName('Pull request review');
    expect(within(dialog).getByRole('textbox', { name: 'Search templates' })).toHaveFocus();
  });

  it('counts only templates in All, so the rail adds up to it', async () => {
    open(categorized());
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    await within(dialog).findByRole('option', { name: 'Issue triage' });
    const count = (name: string) => Number(within(dialog).getByRole('tab', { name: name }).textContent?.replace(name, ''));
    expect(count('All')).toBe(20);
    expect(count('Code') + count('Issues') + count('Messages and alerts')).toBe(20);
  });

  it('calls a manual trigger a form, and shows one description per start choice', async () => {
    const templates = categorized().map((t, i) => (i === 0 ? { ...t, definition: { ...t.definition, triggers: [{ event: 'manual.started' }] } } : t));
    open(templates);
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    expect(await within(dialog).findByRole('option', { name: 'Pull request review' })).toHaveTextContent('Form');
    const blank = within(dialog).getByRole('option', { name: 'Blank workflow' });
    await userEvent.setup().click(blank);
    const details = within(dialog).getByLabelText('Details');
    expect(within(details).getByText('Start from scratch')).toBeInTheDocument();
    expect(within(details).getByText(/An empty canvas/)).toBeInTheDocument();
    expect(within(dialog).getAllByText(/An empty canvas/)).toHaveLength(2);
  });

  it('lists only a category from the rail', async () => {
    const { user } = open(categorized());
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    await user.click(await within(dialog).findByRole('tab', { name: 'Issues' }));
    expect(names(dialog)).toEqual(['Issue triage', 'Bug enrichment', 'Needs-info reminder', 'Note to issue', 'Issue digest']);
    expect(selected(dialog)).toHaveAccessibleName('Issue triage');
  });

  it('searches names and the titles of the steps a template holds', async () => {
    const { user } = open(categorized());
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    // The step titles come from the catalog, so it has to be there before they can be searched.
    await within(dialog).findByRole('region', { name: 'Steps' });
    const search = within(dialog).getByRole('textbox', { name: 'Search templates' });
    await user.type(search, 'triage');
    expect(names(dialog)[0]).toBe('Issue triage');
    await user.clear(search);
    // Only the step type's title says this; no template's name or description does.
    await user.type(search, 'open pull request');
    expect(names(dialog)).toContain('Fix right away');
    expect(names(dialog)).not.toContain('Issue triage');
    await user.clear(search);
    await user.type(search, 'nothing like this');
    expect(within(dialog).queryByRole('option')).toBeNull();
    await user.click(within(dialog).getByRole('button', { name: 'Clear search' }));
    expect(within(dialog).getAllByRole('option').length).toBeGreaterThan(2);
  });

  it('moves the highlight with the arrows and opens it with Enter', async () => {
    const { user, onChoose } = open(workflowTemplates());
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    await within(dialog).findByRole('option', { name: 'Issue triage' });
    await user.keyboard('{ArrowDown}');
    expect(selected(dialog)).toHaveAccessibleName('Issue triage');
    await user.keyboard('{ArrowUp}{ArrowUp}{ArrowUp}');
    expect(selected(dialog)).toHaveAccessibleName('Blank workflow');
    await user.keyboard('{ArrowDown}{ArrowDown}{ArrowDown}{Enter}');
    expect(onChoose).toHaveBeenCalledWith('triage');
  });

  it('highlights on a click and opens on a double click', async () => {
    const { user, onChoose } = open(workflowTemplates());
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    await user.click(await within(dialog).findByRole('option', { name: 'Bug enrichment' }));
    expect(selected(dialog)).toHaveAccessibleName('Bug enrichment');
    expect(onChoose).not.toHaveBeenCalled();
    await user.dblClick(within(dialog).getByRole('option', { name: 'Issue triage' }));
    expect(onChoose).toHaveBeenCalledWith('triage');
  });

  it('offers to describe the workflow to the assistant, which opens a blank draft in it', async () => {
    const { user, onChoose } = open(workflowTemplates());
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    await user.click(await within(dialog).findByRole('option', { name: 'Describe it to the assistant' }));
    await user.click(within(dialog).getByRole('button', { name: 'Open the assistant' }));
    expect(onChoose).toHaveBeenCalledWith('assistant');
    expect(newWorkflowQuery('assistant')).toBe('template=blank&view=assistant');
    expect(newWorkflowQuery('triage')).toBe('template=triage');
  });

  it('lists the highlighted template in full: what starts it, what it leaves to you and its steps', async () => {
    open(workflowTemplates());
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    const details = within(dialog).getByLabelText('Details');
    const steps = await within(details).findByRole('region', { name: 'Steps' });
    expect(within(steps).getAllByRole('listitem').map((li) => li.textContent)).toEqual(['Review pull request', 'Post review']);
    expect(within(steps).getByRole('img', { name: 'Runs in its own container' })).toBeInTheDocument();
    expect(within(details).getByRole('region', { name: 'Starts on' })).toHaveTextContent('Repository');
    expect(within(details).getByRole('region', { name: 'You choose' })).toHaveTextContent('Which repositories to watch');
    expect(within(details).getByRole('region', { name: 'Writes' })).toHaveTextContent('Writes comments only.');
  });

  it('keeps the frame and the start choices while the templates load', async () => {
    open([], { 'GET /v1/workflow-templates': () => new Promise(() => {}) });
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    expect(within(dialog).getByLabelText('Loading templates')).toBeInTheDocument();
    expect(within(dialog).getByRole('option', { name: 'Blank workflow' })).toBeInTheDocument();
  });

  it('still starts blank when the templates cannot be loaded', async () => {
    const { user, onChoose } = open([], { 'GET /v1/workflow-templates': () => json({ error: { code: 'internal', message: 'database is locked' } }, { status: 500 }) });
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    expect(await within(dialog).findByText('Could not load the templates')).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Open the designer' }));
    expect(onChoose).toHaveBeenCalledWith('blank');
  });

  it('lets a template be chosen when the catalog cannot be loaded', async () => {
    const { user, onChoose } = open(workflowTemplates(), { 'GET /v1/workflow-catalog': () => json({ error: { code: 'internal', message: 'down' } }, { status: 500 }) });
    const dialog = await screen.findByRole('dialog', { name: 'New workflow' });
    await user.click(await within(dialog).findByRole('option', { name: 'Issue triage' }));
    const details = within(dialog).getByLabelText('Details');
    expect(within(details).queryByRole('region', { name: 'Steps' })).toBeNull();
    await user.click(within(dialog).getByRole('button', { name: 'Open the designer' }));
    expect(onChoose).toHaveBeenCalledWith('triage');
  });
});
