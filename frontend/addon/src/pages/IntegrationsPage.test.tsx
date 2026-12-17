import { createFakeBackend, type FakeRoutes, json, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { screen, waitFor } from '@testing-library/react';
import { TooltipProvider } from '@oakestra/ui';
import userEvent from '@testing-library/user-event';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

import { adminMe, githubPlatform, memberMe, setupFixture } from '../../test/fixtures';
import type { Integration } from '../api';
import { IntegrationsPage } from './IntegrationsPage';

const render = (routes: FakeRoutes) => {
  const backend = createFakeBackend(routes);
  renderInHost(
    <TooltipProvider>
      <IntegrationsPage />
    </TooltipProvider>,
    { addon: { addonId: ADDON_ID }, backend },
  );
  return backend.calls;
};

const common = (admin = true) => ({
  'GET /v1/me': () => (admin ? adminMe() : memberMe()),
  'GET /v1/platforms': () => [githubPlatform()],
  'GET /v1/setup': () => setupFixture({}),
});

const integration = (over: Partial<Integration> = {}): Integration => ({
  id: 'i1',
  name: 'tickets',
  kind: 'http',
  base_url: 'https://api.example.com/v1',
  auth: 'bearer',
  username: '',
  header_name: '',
  has_secret: true,
  allow_private_network: false,
  created_at: 1,
  updated_at: 1,
  ...over,
});

const chat = (over: Partial<Integration> = {}) =>
  integration({ id: 'i2', name: 'team-chat', kind: 'slack', base_url: 'https://hooks.slack.com', auth: 'none', ...over });

const errorResponse = (status: number, code: string, message: string, field?: string) =>
  json({ error: { code, message, ...(field ? { field } : {}) } }, { status });

const sent = (calls: readonly { method: string; path: string; body?: unknown }[], method: string, path: string) =>
  calls.filter((c) => c.method === method && c.path === path);

describe('IntegrationsPage', () => {
  it('lists integrations with kind, address and whether a secret is stored', async () => {
    render({ ...common(), 'GET /v1/integrations': () => [integration(), chat({ has_secret: false })] });
    expect(await screen.findByText('tickets')).toBeTruthy();
    expect(screen.getByText('HTTP service')).toBeTruthy();
    expect(screen.getByText('https://api.example.com/v1')).toBeTruthy();
    expect(screen.getByText('Secret stored')).toBeTruthy();
    expect(screen.getByText('Slack')).toBeTruthy();
    expect(screen.getByText('No secret')).toBeTruthy();
  });

  it('explains what integrations are for when there are none', async () => {
    render({ ...common(), 'GET /v1/integrations': () => [] });
    expect(await screen.findByText('No integrations yet')).toBeTruthy();
    expect(screen.getByText(/post to Slack, Mattermost or Discord/)).toBeTruthy();
  });

  it('shows the 503 sentence when integrations are not available', async () => {
    render({ ...common(), 'GET /v1/integrations': () => errorResponse(503, 'unavailable', 'integrations are not available') });
    expect(await screen.findByText(/integrations are not available/)).toBeTruthy();
  });

  it('creates an HTTP integration with bearer authentication', async () => {
    const calls = render({
      ...common(),
      'GET /v1/integrations': () => [],
      'POST /v1/integrations': () => integration(),
    });
    const user = userEvent.setup();
    await user.click((await screen.findAllByRole('button', { name: 'Add integration' }))[0]!);
    await user.type(await screen.findByLabelText('Name'), 'tickets');
    await user.type(screen.getByLabelText('Base URL'), 'https://api.example.com/v1');
    await user.click(screen.getByRole('combobox', { name: 'Authentication' }));
    await user.click(await screen.findByRole('option', { name: 'Bearer token' }));
    await user.type(screen.getByLabelText('Token'), 's3cret');
    await user.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(sent(calls, 'POST', '/v1/integrations')).toHaveLength(1));
    expect(sent(calls, 'POST', '/v1/integrations')[0]?.body).toEqual({
      name: 'tickets',
      kind: 'http',
      base_url: 'https://api.example.com/v1',
      auth: 'bearer',
      username: '',
      header_name: '',
      allow_private_network: false,
      secret: 's3cret',
    });
  });

  it('creates a Slack integration from the webhook URL alone, without the private network option', async () => {
    const calls = render({
      ...common(),
      'GET /v1/integrations': () => [],
      'POST /v1/integrations': () => chat(),
    });
    const user = userEvent.setup();
    await user.click((await screen.findAllByRole('button', { name: 'Add integration' }))[0]!);
    await user.click(await screen.findByRole('combobox', { name: 'Type' }));
    await user.click(await screen.findByRole('option', { name: 'Slack' }));
    expect(screen.queryByLabelText('Base URL')).toBeNull();
    expect(screen.queryByLabelText('Allow private network addresses')).toBeNull();
    await user.type(screen.getByLabelText('Name'), 'team-chat');
    await user.type(screen.getByLabelText('Webhook URL'), 'https://hooks.slack.com/services/T/B/X');
    await user.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(sent(calls, 'POST', '/v1/integrations')).toHaveLength(1));
    expect(sent(calls, 'POST', '/v1/integrations')[0]?.body).toEqual({
      name: 'team-chat',
      kind: 'slack',
      secret: 'https://hooks.slack.com/services/T/B/X',
    });
  });

  it('lets a self-hosted Mattermost sit on a private network', async () => {
    const calls = render({
      ...common(),
      'GET /v1/integrations': () => [],
      'POST /v1/integrations': () => chat(),
    });
    const user = userEvent.setup();
    await user.click((await screen.findAllByRole('button', { name: 'Add integration' }))[0]!);
    await user.click(await screen.findByRole('combobox', { name: 'Type' }));
    await user.click(await screen.findByRole('option', { name: 'Mattermost' }));
    await user.type(screen.getByLabelText('Name'), 'team-chat');
    await user.type(screen.getByLabelText('Webhook URL'), 'http://10.0.0.5/hooks/abc');
    await user.click(screen.getByLabelText('Allow private network addresses'));
    await user.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(sent(calls, 'POST', '/v1/integrations')).toHaveLength(1));
    expect(sent(calls, 'POST', '/v1/integrations')[0]?.body).toEqual({
      name: 'team-chat',
      kind: 'mattermost',
      allow_private_network: true,
      secret: 'http://10.0.0.5/hooks/abc',
    });
  });

  it('warns clearly when private network addresses are allowed', async () => {
    render({ ...common(), 'GET /v1/integrations': () => [] });
    const user = userEvent.setup();
    await user.click((await screen.findAllByRole('button', { name: 'Add integration' }))[0]!);
    await user.click(await screen.findByLabelText('Allow private network addresses'));
    expect(await screen.findByText('Reaches into your network')).toBeTruthy();
  });

  it('keeps the stored secret when editing leaves it empty, and asks again when the host changes', async () => {
    const calls = render({
      ...common(),
      'GET /v1/integrations': () => [integration()],
      'PATCH /v1/integrations/i1': () => integration({ name: 'tickets2' }),
    });
    const user = userEvent.setup();
    await user.click(await screen.findByRole('button', { name: 'Actions for tickets' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Edit' }));
    expect(screen.getByRole('combobox', { name: 'Type' }).hasAttribute('disabled') || screen.getByRole('combobox', { name: 'Type' }).getAttribute('aria-disabled') === 'true').toBe(true);
    expect(screen.getByPlaceholderText('Leave empty to keep the stored secret')).toBeTruthy();
    const name = screen.getByLabelText('Name');
    await user.clear(name);
    await user.type(name, 'tickets2');
    await user.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(sent(calls, 'PATCH', '/v1/integrations/i1')).toHaveLength(1));
    const body = sent(calls, 'PATCH', '/v1/integrations/i1')[0]?.body as Record<string, unknown>;
    expect(body.name).toBe('tickets2');
    expect('secret' in body).toBe(false);
    expect('kind' in body).toBe(false);

    // A new host: the secret is needed again and the form says so before anything is sent.
    await user.click(await screen.findByRole('button', { name: 'Actions for tickets' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Edit' }));
    const url = screen.getByLabelText('Base URL');
    await user.clear(url);
    await user.type(url, 'https://other.example.com/v1');
    expect(await screen.findByText(/Enter it again/)).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Save' }));
    expect(await screen.findByText(/Enter the secret/)).toBeTruthy();
    expect(sent(calls, 'PATCH', '/v1/integrations/i1')).toHaveLength(1);
  });

  it('puts the server field errors on the fields', async () => {
    render({
      ...common(),
      'GET /v1/integrations': () => [],
      'POST /v1/integrations': () => errorResponse(422, 'invalid', 'base_url: must be an http(s) URL such as https://api.example.com/v1', 'base_url'),
    });
    const user = userEvent.setup();
    await user.click((await screen.findAllByRole('button', { name: 'Add integration' }))[0]!);
    await user.type(await screen.findByLabelText('Name'), 'tickets');
    await user.type(screen.getByLabelText('Base URL'), 'https://api.example.com/v1');
    await user.click(screen.getByRole('button', { name: 'Save' }));
    const message = await screen.findByText(/must be an http\(s\) URL/);
    expect(screen.getByLabelText('Base URL').getAttribute('aria-invalid')).toBe('true');
    expect(message.closest('[data-invalid="true"]')).toBeTruthy();
    // It is shown at the field, not as a form-level alert.
    expect(screen.queryByText('Could not save the integration')).toBeNull();
  });

  it('shows the sentence naming the workflows when a delete is refused', async () => {
    const calls = render({
      ...common(),
      'GET /v1/integrations': () => [integration()],
      'DELETE /v1/integrations/i1': () =>
        errorResponse(409, 'conflict', 'workflows still use the integration "tickets": triage, review; change them first'),
    });
    const user = userEvent.setup();
    await user.click(await screen.findByRole('button', { name: 'Actions for tickets' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Delete' }));
    await user.click(await screen.findByRole('button', { name: 'Delete integration' }));
    expect(await screen.findByText(/workflows still use the integration "tickets": triage, review/)).toBeTruthy();
    expect(sent(calls, 'DELETE', '/v1/integrations/i1')).toHaveLength(1);
  });

  it('tests an HTTP integration with a path and shows the result', async () => {
    const calls = render({
      ...common(),
      'GET /v1/integrations': () => [integration()],
      'POST /v1/integrations/i1/test': () => ({ ok: true, status: 200, message: 'The service answered with 200 OK.' }),
    });
    const user = userEvent.setup();
    await user.click(await screen.findByRole('button', { name: 'Actions for tickets' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Test' }));
    await user.type(await screen.findByLabelText('Path'), '/health');
    await user.click(screen.getByRole('button', { name: 'Run test' }));
    expect(await screen.findByText('The service answered with 200 OK.')).toBeTruthy();
    expect(sent(calls, 'POST', '/v1/integrations/i1/test')[0]?.body).toEqual({ path: '/health' });
  });

  it('says before the click that a chat test posts a real message, and shows a failed result', async () => {
    render({
      ...common(),
      'GET /v1/integrations': () => [chat()],
      'POST /v1/integrations/i2/test': () => ({ ok: false, status: 404, message: 'The service answered with 404.' }),
    });
    const user = userEvent.setup();
    await user.click(await screen.findByRole('button', { name: 'Actions for team-chat' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Test' }));
    expect(await screen.findByText(/A real message is posted to the Slack channel/)).toBeTruthy();
    expect(screen.queryByLabelText('Path')).toBeNull();
    await user.click(screen.getByRole('button', { name: 'Post a test message' }));
    expect(await screen.findByText('The service answered with 404.')).toBeTruthy();
    expect(screen.getByRole('status').getAttribute('data-ok')).toBe('false');
  });

  it('is read-only for members', async () => {
    render({ ...common(false), 'GET /v1/integrations': () => [integration()] });
    expect(await screen.findByText('tickets')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Actions for tickets' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Add integration' })).toBeNull();
  });
});
