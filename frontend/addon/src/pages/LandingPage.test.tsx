import { createFakeBackend, json, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { screen, waitFor } from '@testing-library/react';
import { Route, Routes, useLocation } from 'react-router';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

import { adminMe, setupFixture } from '../../test/fixtures';
import { SetupBanner } from '../components/setup-banner';
import { LandingPage } from './LandingPage';

const base = `/addons/${ADDON_ID}`;

function Where() {
  const { pathname } = useLocation();
  return (
    <>
      <output aria-label="Where">{pathname}</output>
      {/* The pages the landing sends to carry the banner, which reads the same checklist. */}
      <SetupBanner />
    </>
  );
}

function open(setup: () => unknown) {
  const backend = createFakeBackend({ 'GET /v1/me': () => adminMe(), 'GET /v1/setup': setup });
  renderInHost(
    <Routes>
      <Route path={base} element={<LandingPage />} />
      <Route path="*" element={<Where />} />
    </Routes>,
    { addon: { addonId: ADDON_ID }, backend, route: base },
  );
  return backend;
}

const complete = () => setupFixture(Object.fromEntries(['oakestra', 'public_url', 'llm_endpoint', 'workflow', 'test_run'].map((id) => [id, 'done' as const])));

describe('the first address', () => {
  it('goes to the workflows once setup is complete', async () => {
    open(complete);
    expect((await screen.findByLabelText('Where')).textContent).toBe(`${base}/workflows`);
  });

  it('goes to the checklist while setup is incomplete, and stays there when the checklist changes', async () => {
    let calls = 0;
    const backend = open(() => (++calls === 1 ? setupFixture({ oakestra: 'done' }) : complete()));
    expect((await screen.findByLabelText('Where')).textContent).toBe(`${base}/setup`);
    await waitFor(() => expect(backend.calls.filter((c) => c.path === '/v1/setup').length).toBeGreaterThan(0));
    expect(screen.getByLabelText('Where').textContent).toBe(`${base}/setup`);
  });

  it('names the step that needs attention in the banner', async () => {
    open(() => setupFixture({ oakestra: 'done', public_url: 'failing', llm_endpoint: 'done' }));
    expect(await screen.findByText(/^Setup: 2\/5 steps done\. ".+" needs attention\.$/)).toBeInTheDocument();
  });

  it('goes to the workflows when the checklist cannot be read, and asks for it only a few times', async () => {
    const backend = open(() => json({ error: { code: 'not_found', message: 'Not found.' } }, { status: 404 }));
    expect((await screen.findByLabelText('Where', {}, { timeout: 10_000 })).textContent).toBe(`${base}/workflows`);
    await new Promise((resolve) => setTimeout(resolve, 300));
    expect(backend.calls.filter((c) => c.path === '/v1/setup').length).toBeLessThanOrEqual(4);
  }, 15_000);
});
