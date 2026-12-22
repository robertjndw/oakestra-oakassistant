import { createFakeBackend, type FakeRoutes, json, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { useLocation } from 'react-router';
import { screen, waitFor, within } from '@testing-library/react';
import { TooltipProvider } from '@oakestra/ui';
import userEvent from '@testing-library/user-event';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it, vi } from 'vitest';

import { adminMe, connection, githubPlatform, memberMe, repository, setupFixture, tokenPlatform } from '../../test/fixtures';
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
  'GET /v1/connections': () => [],
  'GET /v1/repositories': () => [],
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

  it('has the sections Accounts and Services, and says what each one makes possible', async () => {
    render({ ...common(), 'GET /v1/integrations': () => [] });
    const accounts = await screen.findByRole('region', { name: 'Accounts' });
    expect(within(accounts).getByText(/Repository trigger/)).toBeTruthy();
    const services = screen.getByRole('region', { name: 'Services' });
    expect(within(services).getByText(/steps of a workflow send to/)).toBeTruthy();
  });

  it('lists an account with its state and the repositories in use, linked to its page', async () => {
    render({
      ...common(),
      'GET /v1/connections': () => [connection(), connection({ id: 'c2', name: 'Other', last_error: 'GitHub rejected the key.' })],
      'GET /v1/repositories': () => [repository(), repository({ id: 'r2', full_name: 'oakestra/other' })],
      'GET /v1/integrations': () => [],
    });
    const accounts = within(await screen.findByRole('region', { name: 'Accounts' }));
    expect(await accounts.findByRole('link', { name: 'GitHub App' })).toHaveAttribute('href', `/addons/${ADDON_ID}/integrations/accounts/c1`);
    expect(accounts.getByText('2 repositories in use')).toBeTruthy();
    expect(accounts.getByText('0 repositories in use')).toBeTruthy();
    expect(accounts.getByText('No problem reported')).toBeTruthy();
    expect(accounts.getByText('GitHub rejected the key.')).toBeTruthy();
  });

  it('says that an account enables the Repository trigger when there is none', async () => {
    render({ ...common(), 'GET /v1/integrations': () => [] });
    const accounts = within(await screen.findByRole('region', { name: 'Accounts' }));
    expect(await accounts.findByText('No accounts yet')).toBeTruthy();
    expect(accounts.getByText(/Repository trigger is not available/)).toBeTruthy();
    expect(accounts.getByRole('button', { name: 'Add account' })).toBeTruthy();
  });

  it('checks an account and lists what it can see as in use or not', async () => {
    render({
      ...common(),
      'GET /v1/connections': () => [connection()],
      'GET /v1/integrations': () => [],
      'POST /v1/connections/c1/sync': () => ({ accounts: ['oakestra'], repositories: [{ full_name: 'oakestra/a', private: false, added: true }, { full_name: 'oakestra/b', private: true, added: false }], truncated: false }),
    });
    const user = userEvent.setup();
    await user.click(await screen.findByRole('button', { name: 'Actions for GitHub App' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Repositories it can see' }));
    expect(await screen.findByText('In use')).toBeTruthy();
    expect(screen.getByText('Not used yet')).toBeTruthy();
    expect(screen.getByText('(private)')).toBeTruthy();
  });

  it('explains what services are for when there are none', async () => {
    render({ ...common(), 'GET /v1/integrations': () => [] });
    expect(await screen.findByText('No services yet')).toBeTruthy();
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
    await user.click((await screen.findAllByRole('button', { name: 'Add service' }))[0]!);
    await user.type(await screen.findByLabelText('Name'), 'tickets');
    await user.type(screen.getByLabelText('Address'), 'https://api.example.com/v1');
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
    await user.click((await screen.findAllByRole('button', { name: 'Add service' }))[0]!);
    await user.click(await screen.findByRole('combobox', { name: 'Type' }));
    await user.click(await screen.findByRole('option', { name: 'Slack' }));
    expect(screen.queryByLabelText('Address')).toBeNull();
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
    await user.click((await screen.findAllByRole('button', { name: 'Add service' }))[0]!);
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
    await user.click((await screen.findAllByRole('button', { name: 'Add service' }))[0]!);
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
    expect(screen.getByText(/Leave empty to keep it/)).toBeTruthy();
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
    const url = screen.getByLabelText('Address');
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
    await user.click((await screen.findAllByRole('button', { name: 'Add service' }))[0]!);
    await user.type(await screen.findByLabelText('Name'), 'tickets');
    await user.type(screen.getByLabelText('Address'), 'https://api.example.com/v1');
    await user.click(screen.getByRole('button', { name: 'Save' }));
    const message = await screen.findByText(/must be an http\(s\) URL/);
    expect(screen.getByLabelText('Address').getAttribute('aria-invalid')).toBe('true');
    expect(message.closest('[data-invalid="true"]')).toBeTruthy();
    // It is shown at the field, not as a form-level alert.
    expect(screen.queryByText('Could not save the service')).toBeNull();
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
    await user.click(await screen.findByRole('button', { name: 'Delete service' }));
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
    expect(screen.queryByRole('button', { name: 'Add service' })).toBeNull();
  });
});

describe('adding a GitHub account from Integrations', () => {
  const guided = (over: FakeRoutes = {}): FakeRoutes => ({
    ...common(),
    'GET /v1/integrations': () => [],
    'GET /v1/connections': () => [],
    ...over,
  });

  it('offers the guided path and sends GitHub back to Integrations, with the manual form as the alternative', async () => {
    const posted: { action: string; manifest: string }[] = [];
    const submit = vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(function (this: HTMLFormElement) {
      posted.push({ action: this.action, manifest: new FormData(this).get('manifest') as string });
    });
    try {
      const calls = render(
        guided({ 'POST /v1/connections/registration': () => ({ url: 'https://github.com/organizations/acme/settings/apps/new?state=s1', manifest: '{"name":"acme-oakassistant"}' }) }),
      );
      const user = userEvent.setup();
      await user.click(await screen.findByRole('button', { name: 'Add account' }));
      const dialog = await screen.findByRole('dialog');
      await user.type(await within(dialog).findByLabelText('Organization'), 'acme');
      expect(within(dialog).getByText(/Have an App already, or prefer to enter the App ID and key by hand/)).toBeTruthy();
      await user.click(within(dialog).getByRole('button', { name: 'Create the GitHub App on GitHub' }));
      await waitFor(() => expect(posted).toHaveLength(1));
      expect(sent(calls, 'POST', '/v1/connections/registration')[0]?.body).toMatchObject({
        org: 'acme',
        redirect_url: `${window.location.origin}${window.location.pathname}`,
      });
    } finally {
      submit.mockRestore();
    }
  });

  it('adds a second account without replacing the App of the first', async () => {
    const posted: string[] = [];
    const submit = vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(function (this: HTMLFormElement) {
      posted.push(this.action);
    });
    try {
      const calls = render(
        guided({
          'GET /v1/connections': () => [connection()],
          'POST /v1/connections/registration': () => ({ url: 'https://github.com/organizations/acme/settings/apps/new?state=s2', manifest: '{}' }),
        }),
      );
      const user = userEvent.setup();
      await user.click(await screen.findByRole('button', { name: 'Add account' }));
      const dialog = await screen.findByRole('dialog');
      await user.type(await within(dialog).findByLabelText('Organization'), 'acme');
      expect(within(dialog).queryByText(/already uses the App/)).toBeNull();
      await user.click(within(dialog).getByRole('button', { name: 'Create the GitHub App on GitHub' }));
      await waitFor(() => expect(posted).toHaveLength(1));
      const body = sent(calls, 'POST', '/v1/connections/registration')[0]?.body as Record<string, unknown>;
      expect(body.org).toBe('acme');
      expect('connection_id' in body && body.connection_id !== undefined).toBe(false);
    } finally {
      submit.mockRestore();
    }
  });

  const returned = (state: string, over: FakeRoutes) => {
    function Search() {
      return <output aria-label="Search">{useLocation().search}</output>;
    }
    const backend = createFakeBackend(guided(over));
    renderInHost(
      <TooltipProvider>
        <IntegrationsPage />
        <Search />
      </TooltipProvider>,
      { addon: { addonId: ADDON_ID }, backend, path: `/addons/${ADDON_ID}/integrations`, route: `/addons/${ADDON_ID}/integrations?code=c0de&state=${state}` },
    );
    return backend.calls;
  };

  it('finishes the registration on return and shows the new account with its install link', async () => {
    let done = false;
    const calls = returned('return-int-1', {
      'GET /v1/connections': () => (done ? [connection({ name: 'acme-oakassistant', accounts: [], install_url: 'https://github.com/apps/acme/installations/new' })] : []),
      'POST /v1/connections/registration/complete': () => {
        done = true;
        return new Response(JSON.stringify(connection({ name: 'acme-oakassistant' })), { status: 201 });
      },
    });
    const accounts = within(await screen.findByRole('region', { name: 'Accounts' }));
    expect(await accounts.findByRole('link', { name: 'acme-oakassistant' })).toBeTruthy();
    expect(accounts.getByText('Not installed yet')).toBeTruthy();
    expect((await accounts.findByRole('link', { name: /Install on GitHub/ })).getAttribute('href')).toBe('https://github.com/apps/acme/installations/new');
    expect(sent(calls, 'POST', '/v1/connections/registration/complete')[0]?.body).toEqual({ code: 'c0de', state: 'return-int-1' });
    await waitFor(() => expect(screen.getByLabelText('Search').textContent).toBe(''));
  });

  it('shows a failed return on Integrations and keeps the code for a retry', async () => {
    returned('return-int-2', {
      'POST /v1/connections/registration/complete': () =>
        json({ error: { code: 'unavailable', message: 'GitHub created the App, but OakAssistant could not fetch its key from GitHub.' } }, { status: 502 }),
    });
    expect(await screen.findByText(/could not fetch its key/)).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy();
    expect(screen.getByLabelText('Search').textContent).toBe('?code=c0de&state=return-int-2');
  });
});

describe('saving an account whose check cannot run', () => {
  it('keeps the saved account, says so, and checks it again without saving twice', async () => {
    let verifies = 0;
    const calls = render({
      ...common(),
      // Two platforms, so the dialog offers the generic form.
      'GET /v1/platforms': () => [githubPlatform(), tokenPlatform()],
      'GET /v1/integrations': () => [],
      'POST /v1/connections': () => json(connection({ id: 'c9', kind: 'faketoken', name: 'Access token' }), { status: 201 }),
      'POST /v1/connections/c9/verify': () => {
        verifies++;
        return verifies === 1 ? errorResponse(502, 'unavailable', 'The code host did not answer.') : { checks: [{ id: 'auth', ok: true, message: 'The token works.' }] };
      },
    });
    const user = userEvent.setup();
    await user.click(await screen.findByRole('button', { name: 'Add account' }));
    const dialog = within(await screen.findByRole('dialog'));
    await user.click(dialog.getByRole('combobox', { name: 'Platform' }));
    await user.click(await screen.findByRole('option', { name: 'Fake' }));
    await user.type(await dialog.findByLabelText('Access token'), 'secret-token');
    await user.click(dialog.getByRole('button', { name: 'Save and check' }));
    expect(await dialog.findByText('Access token is saved, but the check did not run.')).toBeTruthy();
    expect(dialog.getByText('The code host did not answer.')).toBeTruthy();
    expect(dialog.queryByLabelText('Access token')).toBeNull();
    await user.click(dialog.getByRole('button', { name: 'Check again' }));
    expect(await dialog.findByText('The token works.')).toBeTruthy();
    expect(sent(calls, 'POST', '/v1/connections')).toHaveLength(1);
    expect(sent(calls, 'POST', '/v1/connections/c9/verify')).toHaveLength(2);
  });
});
