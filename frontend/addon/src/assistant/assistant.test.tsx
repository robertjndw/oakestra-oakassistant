import { createFakeBackend, deferred, type FakeRoutes, json, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { PageChromeProvider, TooltipProvider } from '@oakestra/ui';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ComponentProps } from 'react';
import { NavLink, Route, Routes } from 'react-router';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

import { catalogFixture } from '../../test/designer';
import { stubFlowDom } from '../../test/designer-harness';
import { adminMe, connection, githubPlatform, memberMe, repository, setupFixture, workflow } from '../../test/fixtures';
import type { AssistReply, WorkflowDefinition } from '../api';
import { NewWorkflowPage } from '../pages/WorkflowNewPage';
import { WorkflowPage } from '../pages/WorkflowPage';

stubFlowDom();

function RouterLink({ href, ...props }: ComponentProps<'a'> & { href: string; end?: boolean }) {
  return <NavLink to={href} {...props} />;
}

const base = (): WorkflowDefinition => ({ name: 'Review', triggers: [{ repository: { repositories: [], events: [{ command: 'review', on: 'pull' }] } }], steps: [{ id: 'look', uses: 'agent.run', with: { prompt: 'Look' } }] });
const proposed = (): WorkflowDefinition => ({ name: 'Bug report', triggers: [{ id: 'hook', event: 'webhook.received' }], steps: [{ id: 'tell', uses: 'notify.send', with: { text: 'Hi' } }] });
const reply = (over: Partial<AssistReply> = {}): AssistReply => ({ message: 'Here is a draft.', questions: [], problems: [], warnings: [], attempts: 1, model: 'local-model', ...over });
const current = () => workflow({ id: 'w2', name: 'Review', version: 4, definition: base() });

type Assist = (body: { messages: { role: string; content: string }[]; definition?: WorkflowDefinition }) => unknown;

function backendFor(routes: FakeRoutes, admin: boolean) {
  return createFakeBackend({
    'GET /v1/me': () => (admin ? adminMe() : memberMe()),
    'GET /v1/platforms': () => [githubPlatform()],
    'GET /v1/connections': () => [connection()],
    'GET /v1/setup': () => setupFixture({ oakestra: 'done' }),
    'GET /v1/repositories': () => [repository()],
    'GET /v1/workflow-catalog': () => catalogFixture(),
    'GET /v1/workflows': () => [current()],
    'GET /v1/workflows/w2': current,
    'GET /v1/workflows/w2/export': () => new Response('name: Review\n'),
    'GET /v1/workflow-templates': () => [],
    'GET /v1/runs': () => [],
    'POST /v1/workflows/validate': () => ({ problems: [], warnings: [] }),
    ...routes,
  });
}

function open(assist: Assist, { admin = true, route = `workflows/w2?tab=workflow` }: { admin?: boolean; route?: string } = {}) {
  const backend = backendFor({ 'POST /v1/workflows/assist': ({ body }) => assist(body as Parameters<Assist>[0]) }, admin);
  const host = renderInHost(
    <TooltipProvider>
      <PageChromeProvider Link={RouterLink}>
        <Routes>
          <Route path={`/addons/${ADDON_ID}/workflows/new`} element={<NewWorkflowPage />} />
          <Route path={`/addons/${ADDON_ID}/workflows/:workflowId`} element={<WorkflowPage />} />
        </Routes>
      </PageChromeProvider>
    </TooltipProvider>,
    { addon: { addonId: ADDON_ID }, backend, path: '*', route: `/addons/${ADDON_ID}/${route}` },
  );
  const asks = () => backend.calls.filter((c) => c.method === 'POST' && c.path === '/v1/workflows/assist').map((c) => c.body as Parameters<Assist>[0]);
  return { ...host, backend, asks, user: userEvent.setup() };
}

const assistantTab = () => screen.findByRole('tab', { name: 'Assistant' });
const composer = () => screen.findByRole('textbox', { name: 'Message to the assistant' });

async function ask(user: ReturnType<typeof userEvent.setup>, text: string) {
  await user.type(await composer(), text);
  await user.click(screen.getByRole('button', { name: 'Send' }));
}

describe('the Assistant view of a workflow', () => {
  it('shows the pending state, then the reply with its proposal line and model', async () => {
    const answer = deferred<AssistReply>();
    const { user, asks } = open(() => answer.promise);
    await user.click(await assistantTab());
    await ask(user, 'Tell the team about bugs');
    expect(await screen.findByText(/Writing the workflow/)).toBeInTheDocument();
    expect(screen.getByRole('textbox', { name: 'Message to the assistant' })).toBeDisabled();
    answer.resolve(reply({ definition: proposed(), attempts: 2 }));
    expect(await screen.findByText('Here is a draft.')).toBeInTheDocument();
    expect(screen.getByText('Proposed a workflow with 1 trigger and 1 step')).toBeInTheDocument();
    expect(screen.getByText('Written by local-model, 2 tries')).toBeInTheDocument();
    const bar = screen.getByRole('region', { name: 'Proposal' });
    expect(bar).toHaveTextContent('Proposal: 1 trigger, 1 step');
    expect(bar).toHaveTextContent('1 added, 1 changed, 1 removed');
    expect(bar).toHaveTextContent('1 step removed: look');
    expect(asks()[0]).toEqual({ messages: [{ role: 'user', content: 'Tell the team about bugs' }], definition: base() });
  });

  it('speaks of changes on a workflow that has steps, shows the proposal warnings and holds Validate and Save while a proposal is open', async () => {
    const { user } = open(() => reply({ definition: proposed(), warnings: ['The webhook has no secret yet.'] }));
    await user.click(await assistantTab());
    expect(await screen.findByRole('heading', { name: 'Change this workflow' })).toBeInTheDocument();
    await ask(user, 'Tell the team about bugs');
    const bar = await screen.findByRole('region', { name: 'Proposal' });
    expect(within(bar).getByRole('list', { name: 'Warnings about the proposal' })).toHaveTextContent('The webhook has no secret yet.');
    expect(screen.getByRole('button', { name: 'Validate' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Save as a new version' })).toBeDisabled();
    await user.click(within(bar).getByRole('button', { name: 'Discard' }));
    expect(screen.getByRole('button', { name: 'Validate' })).toBeEnabled();
  });

  it('keeps the conversation through a save', async () => {
    const { user, backend } = open(() => reply({ definition: proposed() }));
    backend.use({ 'PUT /v1/workflows/w2': () => json({ ...current(), version: 5, definition: proposed(), warnings: [] }) });
    await user.click(await assistantTab());
    await ask(user, 'Tell the team about bugs');
    await user.click(within(await screen.findByRole('region', { name: 'Proposal' })).getByRole('button', { name: 'Use this' }));
    await user.click(screen.getByRole('button', { name: 'Save as a new version' }));
    await waitFor(() => expect(backend.calls.some((c) => c.method === 'PUT' && c.path === '/v1/workflows/w2')).toBe(true));
    await user.click(await assistantTab());
    expect(await screen.findByText('Tell the team about bugs')).toBeInTheDocument();
  });

  it('answers a questions-only reply with the formatted text and the history', async () => {
    let n = 0;
    const { user, asks } = open(() =>
      ++n === 1 ? reply({ message: 'Two things.', questions: [{ topic: 'Label', question: 'Which label?', options: ['bug', 'defect'] }, { question: 'Which channel?', assumption: 'team chat' }] }) : reply({ definition: proposed() }),
    );
    await user.click(await assistantTab());
    await ask(user, 'Handle bugs');
    const form = await screen.findByRole('form', { name: 'Questions from the assistant' });
    await user.click(within(form).getByRole('radio', { name: 'bug' }));
    await user.click(within(form).getByRole('button', { name: /^Send answers/ }));
    expect(await screen.findByText('Proposed a workflow with 1 trigger and 1 step')).toBeInTheDocument();
    const second = asks()[1]!;
    expect(second.messages).toEqual([
      { role: 'user', content: 'Handle bugs' },
      { role: 'assistant', content: 'Two things.\n\nQuestions:\n1. [Label] Which label? (options: bug, defect)\n2. Which channel? (assumed: team chat)' },
      { role: 'user', content: '1. bug\n2. Keep the assumption: team chat' },
    ]);
    // The first turn's questions are a record, not a form.
    expect(screen.queryByRole('form', { name: 'Questions from the assistant' })).not.toBeInTheDocument();
  });

  it('puts the proposal into the draft with one undoable step and opens the Designer', async () => {
    const { user } = open(() => reply({ definition: proposed() }));
    await user.click(await assistantTab());
    await ask(user, 'Tell the team');
    await user.click(await screen.findByRole('button', { name: 'Use this' }));
    expect(await screen.findByRole('textbox', { name: 'Name' })).toHaveValue('Bug report');
    expect(screen.getByRole('tab', { name: 'Designer' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByRole('button', { name: 'Undo' })).toBeEnabled();
    expect(screen.getByRole('button', { name: 'Save as a new version' })).toBeEnabled();
  });

  it('offers "Use it anyway" and lists the problems when the proposal has some', async () => {
    const { user } = open(() => reply({ definition: proposed(), problems: [{ path: 'steps[0].with.text', message: 'is empty' }] }));
    await user.click(await assistantTab());
    await ask(user, 'x');
    expect(await screen.findByRole('button', { name: 'Use it anyway' })).toBeInTheDocument();
    expect(screen.getByText('It still has 1 problem', { exact: false })).toBeInTheDocument();
    expect(screen.getByRole('region', { name: 'Proposal' })).toHaveTextContent('1 problem');
    await user.click(await screen.findByRole('button', { name: '1 problem' }));
    expect(screen.getByRole('list', { name: 'Where the problems are' })).toHaveTextContent('is empty');
    expect(await screen.findByRole('img', { name: '1 problem' })).toBeInTheDocument();
  });

  it('shows the error sentence and puts the text back after a failed turn', async () => {
    const { user } = open(() => json({ error: { code: 'unavailable', message: 'The model did not answer.' } }, { status: 502 }));
    await user.click(await assistantTab());
    await ask(user, 'Do something');
    expect(await screen.findByText(/The model did not answer/)).toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole('textbox', { name: 'Message to the assistant' })).toHaveValue('Do something'));
  });

  it('ignores the late answer after "Stop waiting" and restores the text', async () => {
    const answer = deferred<AssistReply>();
    const { user } = open(() => answer.promise);
    await user.click(await assistantTab());
    await ask(user, 'Slow one');
    await user.click(await screen.findByRole('button', { name: 'Stop waiting' }));
    expect(screen.getByRole('textbox', { name: 'Message to the assistant' })).toHaveValue('Slow one');
    answer.resolve(reply({ message: 'Too late.', definition: proposed() }));
    await new Promise((r) => setTimeout(r, 50));
    expect(screen.queryByText('Too late.')).not.toBeInTheDocument();
    expect(screen.queryByRole('region', { name: 'Proposal' })).not.toBeInTheDocument();
    expect(screen.getByRole('group', { name: 'Agent look, runs in its own container' })).toBeInTheDocument();
  });

  it('keeps the canvas in its place with the chat beside it, without the tool set, and shows the proposal marked', async () => {
    const { user } = open(() => reply({ definition: proposed() }));
    expect(await screen.findByRole('toolbar', { name: 'Designer actions' })).toBeInTheDocument();
    const flow = screen.getByLabelText('Flow');
    await user.click(await assistantTab());
    expect(screen.getByLabelText('Flow')).toBe(flow);
    const side = screen.getByRole('complementary', { name: 'Assistant' });
    expect(within(side).getByRole('textbox', { name: 'Message to the assistant' })).toBeInTheDocument();
    expect(screen.queryByRole('complementary', { name: 'Details' })).not.toBeInTheDocument();
    expect(screen.queryByRole('toolbar', { name: 'Designer actions' })).not.toBeInTheDocument();
    expect(within(flow).queryByRole('button', { name: /^Add a step/ })).not.toBeInTheDocument();
    expect(within(flow).getByRole('group', { name: 'Agent look, runs in its own container' })).toBeInTheDocument();
    await ask(user, 'Tell the team');
    expect(await within(flow).findByRole('group', { name: 'Send a message tell, added by the assistant' })).toBeInTheDocument();
    expect(within(flow).getByRole('group', { name: 'Webhook trigger, changed by the assistant' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Undo' })).toBeDisabled();
  });

  it('keeps the marks on the Designer canvas after "Use this" until the draft is edited', async () => {
    const { user } = open(() => reply({ definition: proposed() }));
    await user.click(await assistantTab());
    await ask(user, 'Tell the team');
    await user.click(await screen.findByRole('button', { name: 'Use this' }));
    const note = await screen.findByText('1 added, 1 changed, 1 removed by the assistant');
    expect(note).toBeInTheDocument();
    expect(screen.getByRole('group', { name: 'Send a message tell, added by the assistant' })).toBeInTheDocument();
    expect(screen.getByRole('toolbar', { name: 'Designer actions' })).toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole('region', { name: 'Workflow designer' })).toHaveFocus());
    await user.type(screen.getByRole('textbox', { name: 'Name' }), '!');
    expect(screen.queryByText(/by the assistant$/)).not.toBeInTheDocument();
    expect(screen.getByRole('group', { name: 'Send a message tell' })).toBeInTheDocument();
  });

  it('puts the marks away with the dismiss button, and undo clears them too', async () => {
    let n = 0;
    const { user } = open(() => reply({ definition: ++n === 1 ? proposed() : { ...proposed(), steps: [...proposed().steps, { id: 'more', uses: 'agent.run' }] } }));
    await user.click(await assistantTab());
    await ask(user, 'Tell the team');
    await user.click(await screen.findByRole('button', { name: 'Use this' }));
    await user.click(await screen.findByRole('button', { name: "Hide the assistant's marks" }));
    expect(screen.queryByText(/by the assistant$/)).not.toBeInTheDocument();
    expect(screen.getByRole('group', { name: 'Send a message tell' })).toBeInTheDocument();

    await user.click(await assistantTab());
    await ask(user, 'Again');
    await user.click(await screen.findByRole('button', { name: 'Use this' }));
    expect(await screen.findByRole('button', { name: "Hide the assistant's marks" })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Undo' }));
    expect(screen.queryByRole('button', { name: "Hide the assistant's marks" })).not.toBeInTheDocument();
  });

  it('keeps the conversation when switching to the Designer and back', async () => {
    const { user } = open(() => reply({ definition: proposed() }));
    await user.click(await assistantTab());
    await ask(user, 'Keep me');
    await screen.findByText('Here is a draft.');
    await user.click(screen.getByRole('tab', { name: 'Designer' }));
    await user.click(await assistantTab());
    expect(await screen.findByText('Here is a draft.')).toBeInTheDocument();
  });

  it('is not offered to people who are not administrators', async () => {
    open(() => reply(), { admin: false });
    expect(await screen.findByRole('tab', { name: 'Designer' })).toBeInTheDocument();
    expect(screen.queryByRole('tab', { name: 'Assistant' })).not.toBeInTheDocument();
  });
});

describe('the Assistant view of a new workflow', () => {
  it('opens with ?view=assistant and takes the proposal into the unsaved draft', async () => {
    const { user } = open(() => reply({ definition: proposed() }), { route: 'workflows/new?template=blank&view=assistant' });
    expect(await composer()).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Assistant' })).toHaveAttribute('aria-selected', 'true');
    await ask(user, 'Tell the team');
    await user.click(await screen.findByRole('button', { name: 'Use this' }));
    expect(await screen.findByRole('textbox', { name: 'Name' })).toHaveValue('Bug report');
    expect(screen.getByRole('tab', { name: 'Designer' })).toHaveAttribute('aria-selected', 'true');
  });

  it('starts in the Designer without the parameter', async () => {
    open(() => reply(), { route: 'workflows/new?template=blank' });
    expect(await screen.findByRole('tab', { name: 'Designer' })).toHaveAttribute('aria-selected', 'true');
  });
});
