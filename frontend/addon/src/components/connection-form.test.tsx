import { createFakeBackend, json, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it, vi } from 'vitest';

import type { Platform } from '../api';
import { connection, githubPlatform, PEM, tokenPlatform } from '../../test/fixtures';
import { ConnectionForm } from './connection-form';

function setup(platforms: Platform[], props: Partial<React.ComponentProps<typeof ConnectionForm>> = {}, routes = {}) {
  const backend = createFakeBackend({
    'GET /v1/platforms': () => platforms,
    'POST /v1/connections': () => json(connection({ id: 'c9' }), { status: 201 }),
    'PATCH /v1/connections/c1': () => connection(),
    ...routes,
  });
  const onSaved = vi.fn();
  renderInHost(<ConnectionForm idPrefix="t" onSaved={onSaved} submitLabel="Save and check" {...props} />, { addon: { addonId: ADDON_ID }, backend });
  const bodies = () => backend.calls.filter((c) => c.method === 'POST' && c.path === '/v1/connections').map((c) => c.body);
  return { backend, onSaved, bodies, user: userEvent.setup() };
}

describe('ConnectionForm with the GitHub descriptor', () => {
  it('asks for the App ID and a key file, hides the address behind the Enterprise Server disclosure and sends the contract payload', async () => {
    const { user, bodies, onSaved } = setup([githubPlatform()]);
    await user.type(await screen.findByLabelText('App ID'), ' 12345 ');
    await user.upload(screen.getByLabelText('Private key'), new File([PEM], 'app.pem'));
    // The only platform needs no picker, and the handle belongs to GitHub.
    expect(screen.queryByLabelText('Platform')).toBeNull();
    expect(screen.getByLabelText('Assistant account (optional)')).toBeTruthy();
    expect(screen.getByText('Using GitHub Enterprise Server?')).toBeTruthy();
    await user.type(screen.getByLabelText('Assistant account (optional)'), 'oak-bot');
    await user.click(screen.getByRole('button', { name: 'Save and check' }));

    await waitFor(() => expect(onSaved).toHaveBeenCalled());
    expect(bodies()).toEqual([{ kind: 'github', name: 'GitHub App', config: { app_id: '12345' }, secret: PEM.trim(), handle: 'oak-bot' }]);
  });

  it('refuses a secret that is no private key and puts a server error at the field of the descriptor', async () => {
    const { user, bodies } = setup([githubPlatform()], {}, {
      'POST /v1/connections': () => json({ error: { code: 'invalid', message: 'private_key: The private key is not a valid RSA key.' } }, { status: 422 }),
    });
    await user.type(await screen.findByLabelText('App ID'), '1');
    await user.type(screen.getByLabelText('Or paste the content of the file'), 'nope');
    await user.click(screen.getByRole('button', { name: 'Save and check' }));
    expect(await screen.findByText(/does not look like a private key/)).toBeTruthy();
    expect(bodies()).toHaveLength(0);

    await user.clear(screen.getByLabelText('Or paste the content of the file'));
    await user.type(screen.getByLabelText('Or paste the content of the file'), PEM);
    await user.click(screen.getByRole('button', { name: 'Save and check' }));
    expect(await screen.findByText(/not a valid RSA key/)).toBeTruthy();
  });

  it('keeps the stored key on an edit and sends the config, not the secret', async () => {
    const stored = connection();
    const { user, backend, onSaved } = setup([githubPlatform()], { connection: stored });
    expect(await screen.findByDisplayValue('12345')).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Save and check' }));
    await waitFor(() => expect(onSaved).toHaveBeenCalled());
    const patch = backend.calls.find((c) => c.method === 'PATCH');
    expect(patch?.body).toEqual({ name: 'GitHub App', base_url: 'https://api.github.com', config: { app_id: '12345' }, handle: '' });
  });
});

describe('ConnectionForm with a token-style descriptor', () => {
  it('shows only the name and a password input, and sends no config fields and no handle', async () => {
    const { user, bodies, onSaved } = setup([tokenPlatform()]);
    const token = await screen.findByLabelText('Access token');
    expect(token.getAttribute('type')).toBe('password');
    expect(screen.queryByLabelText('Private key')).toBeNull();
    expect(screen.queryByLabelText('Assistant account (optional)')).toBeNull();
    // No default address: the field is plain, not a disclosure.
    expect(screen.getByLabelText('API address')).toBeTruthy();
    expect(screen.queryByText(/Enterprise Server/)).toBeNull();

    await user.type(token, 'secret-token');
    await user.click(screen.getByRole('button', { name: 'Save and check' }));
    await waitFor(() => expect(onSaved).toHaveBeenCalled());
    expect(bodies()).toEqual([{ kind: 'faketoken', name: 'Access token', config: {}, secret: 'secret-token' }]);
  });

  it('asks for the token when none is stored', async () => {
    const { user, bodies } = setup([tokenPlatform()]);
    await user.click(await screen.findByRole('button', { name: 'Save and check' }));
    expect(await screen.findByText('Enter the access token.')).toBeTruthy();
    expect(bodies()).toHaveLength(0);
  });

  it('offers a picker when several platforms exist and starts the form again on a switch', async () => {
    const { user, bodies } = setup([githubPlatform(), tokenPlatform()], { kind: 'faketoken' });
    expect(await screen.findByLabelText('Access token')).toBeTruthy();
    await user.click(screen.getByRole('combobox', { name: 'Platform' }));
    await user.click(await screen.findByRole('option', { name: 'GitHub' }));
    expect(await screen.findByLabelText('App ID')).toBeTruthy();
    expect(screen.queryByLabelText('Access token')).toBeNull();
    expect(bodies()).toHaveLength(0);
  });
});
