import { createFakeBackend, json, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { TooltipProvider } from '@oakestra/ui';
import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

import { adminMe, endpoint, setupFixture } from '../../test/fixtures';
import { LLMEndpointsPage } from './LLMEndpointsPage';

describe('LLMEndpointsPage, saving a model server whose check cannot run', () => {
  it('keeps the saved model server, says so, and checks it again without saving twice', async () => {
    let verifies = 0;
    const backend = createFakeBackend({
      'GET /v1/me': () => adminMe(),
      'GET /v1/setup': () => setupFixture({ oakestra: 'done' }),
      'GET /v1/llm-endpoints': () => [],
      'POST /v1/llm-endpoints': () => json(endpoint({ id: 'e9', name: 'My language model' }), { status: 201 }),
      'POST /v1/llm-endpoints/e9/verify': () => {
        verifies++;
        return verifies === 1
          ? json({ error: { code: 'unavailable', message: 'The model server did not answer in time.' } }, { status: 504 })
          : { checks: [{ id: 'chat', ok: true, message: 'The model answered.' }] };
      },
    });
    renderInHost(
      <TooltipProvider>
        <LLMEndpointsPage />
      </TooltipProvider>,
      { addon: { addonId: ADDON_ID }, backend },
    );
    const user = userEvent.setup();
    await user.click(await screen.findByRole('button', { name: 'Add model server' }));
    const dialog = within(await screen.findByRole('dialog'));
    await user.type(dialog.getByLabelText('Address'), 'http://10.0.0.1:8095/v1');
    await user.type(dialog.getByLabelText('Model'), 'qwen-7b');
    await user.click(dialog.getByRole('button', { name: 'Save and check' }));

    expect(await dialog.findByText('My language model is saved, but the check did not run.')).toBeTruthy();
    expect(dialog.getByText('The model server did not answer in time.')).toBeTruthy();
    expect(dialog.queryByLabelText('Address')).toBeNull();
    await user.click(dialog.getByRole('button', { name: 'Check again' }));
    expect(await dialog.findByText('The model answered.')).toBeTruthy();
    expect(backend.calls.filter((c) => c.method === 'POST' && c.path === '/v1/llm-endpoints')).toHaveLength(1);
    expect(backend.calls.filter((c) => c.path === '/v1/llm-endpoints/e9/verify')).toHaveLength(2);
  });
});
